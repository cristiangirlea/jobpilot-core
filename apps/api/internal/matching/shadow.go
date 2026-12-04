package matching

import (
	"time"

	"jobpilot/core/api/internal/extraction"
	"jobpilot/core/api/internal/models"
)

// Shadow compares the extraction with the rules only when the answer was accepted for this text.
func Shadow(profile models.Profile, blacklist []models.BlacklistEntry, filter *models.FilterPreset, job models.JobInput, rules models.Evaluation, x models.JobExtraction, now time.Time) *models.ShadowEvaluation {
	if x.Status != "ok" || x.Extraction == nil || x.TextHash != extraction.Hash(job.Title, job.Description) {
		return nil
	}
	return &models.ShadowEvaluation{
		ExtractionID:  x.ID,
		TextHash:      x.TextHash,
		AnsweredAt:    x.CreatedAt.UTC(),
		RulesScore:    rules.Score,
		RulesRejected: rules.Rejected,
		RulesParts: &models.RulesParts{
			Skill: rules.Breakdown["skill_match"], Seniority: rules.Breakdown["seniority_match"], MatchedSkills: len(rules.MatchedSkills),
		},
		Evaluation: EvaluateWith(profile, blacklist, filter, job, x.Extraction, now),
	}
}

// Visible is the evaluation a user sees: the extraction's when scoring with it is on and the answer is current, else the rules'.
// Rejections belong to the rules, so an evaluation that disagrees with them on rejection is never shown.
// It marks the comparison Shown when it picks the extraction's, so a reader knows which one the match holds.
func Visible(rules models.Evaluation, shadow *models.ShadowEvaluation, on bool) models.Evaluation {
	if !on || shadow == nil || shadow.Evaluation.Rejected != rules.Rejected {
		return rules
	}
	shadow.Shown = true
	return shadow.Evaluation
}
