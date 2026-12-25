package discovery

import (
	"context"
	"errors"
	"time"

	"jobpilot/core/api/internal/extraction"
	"jobpilot/core/api/internal/matching"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// saveRunMatch scores one job of a run. It reads the rules and saves under the matching lock, since a run takes minutes: a change saved meanwhile is either read here, or re-scored after this write. A known job is also scored from its stored extraction when shadow scoring is on.
func (s *Service) saveRunMatch(ctx context.Context, userID string, job models.Job, duplicate bool) (models.Evaluation, error) {
	unlock, err := s.lockMatching(ctx, userID)
	if err != nil {
		return models.Evaluation{}, err
	}
	defer unlock()
	profile, err := s.Store.Profile(ctx, userID)
	if err != nil {
		return models.Evaluation{}, err
	}
	blacklist, err := s.Store.Blacklist(ctx, userID)
	if err != nil {
		return models.Evaluation{}, err
	}
	filter, err := s.Store.ActiveFilter(ctx, userID)
	if err != nil {
		return models.Evaluation{}, err
	}
	filterID := ""
	if filter != nil {
		filterID = filter.ID
	}
	now := time.Now()
	evaluation := matching.Evaluate(profile, blacklist, filter, job.JobInput, now)
	item := store.JobEvaluation{JobID: job.ID, Evaluation: evaluation}
	if duplicate && s.ShadowScoring {
		answers, err := s.CurrentExtractions(ctx, job.ID)
		if err != nil {
			return evaluation, err
		}
		item.Shadow = matching.Shadow(profile, blacklist, filter, job.JobInput, evaluation, answers[job.ID], now)
		evaluation = matching.Visible(evaluation, item.Shadow, s.UseExtraction)
		item.Evaluation = evaluation
	}
	_, err = s.Store.SaveJobEvaluation(ctx, userID, filterID, item)
	return evaluation, err
}

// CurrentExtractions reads accepted answers for the current text only when shadow scoring is on.
func (s *Service) CurrentExtractions(ctx context.Context, jobIDs ...string) (map[string]models.JobExtraction, error) {
	if s == nil || !s.ShadowScoring {
		return nil, nil
	}
	return s.Store.CurrentExtractions(ctx, s.ExtractionModel, extraction.PromptVersion, jobIDs)
}

// RescoreShadow refreshes comparisons after an answer is stored. The visible match changes only when scoring uses the extraction.
func (s *Service) RescoreShadow(ctx context.Context, jobID string) error {
	if s == nil || !s.ShadowScoring {
		return nil
	}
	return s.rescoreShadow(ctx, jobID, s.LockMatching)
}

func (s *Service) rescoreShadow(ctx context.Context, jobID string, lock func(userID string) func()) error {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	users, err := s.Store.MatchUsers(readCtx, jobID)
	cancel()
	if err != nil {
		return err
	}
	var failures []error
	for _, userID := range users {
		err := func() error {
			defer lock(userID)()
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()

			job, err := s.Store.CatalogJob(ctx, jobID)
			if err != nil {
				return err
			}
			answers, err := s.CurrentExtractions(ctx, jobID)
			if err != nil {
				return err
			}
			profile, err := s.Store.Profile(ctx, userID)
			if err != nil {
				return err
			}
			blacklist, err := s.Store.Blacklist(ctx, userID)
			if err != nil {
				return err
			}
			filter, err := s.Store.ActiveFilter(ctx, userID)
			if err != nil {
				return err
			}
			now := time.Now()
			rules := matching.Evaluate(profile, blacklist, filter, job.JobInput, now)
			shadow := matching.Shadow(profile, blacklist, filter, job.JobInput, rules, answers[jobID], now)
			if !s.UseExtraction {
				return s.Store.SaveShadowEvaluation(ctx, userID, jobID, shadow)
			}
			filterID := ""
			if filter != nil {
				filterID = filter.ID
			}
			_, err = s.Store.SaveJobEvaluation(ctx, userID, filterID, store.JobEvaluation{
				JobID: jobID, Evaluation: matching.Visible(rules, shadow, true), Shadow: shadow,
			})
			return err
		}()
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
