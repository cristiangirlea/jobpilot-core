package discovery

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
	"time"

	"jobpilot/core/api/internal/matching"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// scoredParts is what a test compares of a visible match: the parts the extraction can change.
func scoredParts(e models.Evaluation) string {
	data, _ := json.Marshal(struct {
		Score     int
		Rejected  bool
		Breakdown map[string]int
		Matched   []string
		Missing   []string
		RedFlags  []string
	}{e.Score, e.Rejected, e.Breakdown, e.MatchedSkills, e.MissingSkills, e.RedFlags})
	return string(data)
}

// catalogJob reads a fixture back as scoring reads it, posting date included.
func catalogJob(t *testing.T, ctx context.Context, st *store.Store, id string) models.Job {
	t.Helper()
	job, err := st.CatalogJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestScoreCatalogWithExtractionAgainstPostgres(t *testing.T) {
	ctx, st := shadowFixtureStore(t)
	userID := shadowFixtureUser(t, ctx, st, "scoring-on")
	marker := "on" + strconv.FormatInt(time.Now().UnixNano(), 10)
	answered := shadowFixtureJob(t, ctx, st, "Backend Engineer "+marker, false)
	unanswered := shadowFixtureJob(t, ctx, st, "Platform Engineer "+marker, false)
	model := "catalog-on-" + answered.ID
	answer := shadowFixtureAnswer(answered, model)
	answered = catalogJob(t, ctx, st, answered.ID)
	unanswered = catalogJob(t, ctx, st, unanswered.ID)
	saveFixtureAnswer(t, ctx, st, answer)
	profile, err := st.Profile(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	rules := matching.Evaluate(profile, nil, nil, answered.JobInput, now)
	withExtraction := matching.EvaluateWith(profile, nil, nil, answered.JobInput, answer.Extraction, now)
	if scoredParts(rules) == scoredParts(withExtraction) {
		t.Fatal("the fixture needs an extraction that changes the score")
	}

	svc := &Service{Store: st, ExtractionModel: model, ShadowScoring: true, UseExtraction: true}
	if _, err := svc.ScoreCatalog(ctx, userID); err != nil {
		t.Fatal(err)
	}
	got, err := st.Job(ctx, userID, answered.ID)
	if err != nil || scoredParts(got.Match) != scoredParts(withExtraction) {
		t.Fatalf("answered job = %s, %v, want the extraction's evaluation %s", scoredParts(got.Match), err, scoredParts(withExtraction))
	}
	row, err := readShadowMatch(ctx, st, userID, answered.ID)
	if err != nil {
		t.Fatal(err)
	}
	var shadow models.ShadowEvaluation
	if err := json.Unmarshal([]byte(row.shadow), &shadow); err != nil || shadow.RulesScore != rules.Score || shadow.Evaluation.Score != withExtraction.Score {
		t.Fatalf("stored comparison = %s, %v, want rules %d and extraction %d", row.shadow, err, rules.Score, withExtraction.Score)
	}
	plain, err := st.Job(ctx, userID, unanswered.ID)
	if want := matching.Evaluate(profile, nil, nil, unanswered.JobInput, now); err != nil || scoredParts(plain.Match) != scoredParts(want) {
		t.Fatalf("job without an answer = %s, %v, want the rules' %s", scoredParts(plain.Match), err, scoredParts(want))
	}
}

func TestSaveRunMatchWithExtractionAgainstPostgres(t *testing.T) {
	ctx, st := shadowFixtureStore(t)
	job := shadowFixtureJob(t, ctx, st, "Backend Engineer", true)
	model := "run-match-on-" + job.ID
	answer := shadowFixtureAnswer(job, model)
	saveFixtureAnswer(t, ctx, st, answer)
	for _, tc := range []struct {
		name           string
		duplicate, use bool
		wantExtraction bool
	}{
		{name: "known", duplicate: true, use: true, wantExtraction: true},
		{name: "new", use: true},
		{name: "shadow only", duplicate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := shadowFixtureUser(t, ctx, st, "run-match-on")
			profile, err := st.Profile(ctx, userID)
			if err != nil {
				t.Fatal(err)
			}
			svc := &Service{Store: st, ExtractionModel: model, ShadowScoring: true, UseExtraction: tc.use}
			got, err := svc.saveRunMatch(ctx, userID, job, tc.duplicate)
			want := matching.Evaluate(profile, nil, nil, job.JobInput, time.Now())
			if tc.wantExtraction {
				want = matching.EvaluateWith(profile, nil, nil, job.JobInput, answer.Extraction, time.Now())
			}
			if err != nil || scoredParts(got) != scoredParts(want) {
				t.Fatalf("saveRunMatch() = %s, %v, want %s", scoredParts(got), err, scoredParts(want))
			}
			stored, err := st.Job(ctx, userID, job.ID)
			if err != nil || scoredParts(stored.Match) != scoredParts(want) {
				t.Fatalf("stored match = %s, %v, want %s", scoredParts(stored.Match), err, scoredParts(want))
			}
		})
	}
}

func TestRescoreWithExtractionAgainstPostgres(t *testing.T) {
	ctx, st := shadowFixtureStore(t)
	userID := shadowFixtureUser(t, ctx, st, "rescore-on")
	job := shadowFixtureJob(t, ctx, st, "Backend Engineer", true)
	job = catalogJob(t, ctx, st, job.ID)
	model := "rescore-on-" + job.ID
	svc := &Service{Store: st, ExtractionModel: model, ShadowScoring: true, UseExtraction: true}
	profile, err := st.Profile(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	rules := matching.Evaluate(profile, nil, nil, job.JobInput, now)
	if _, err := st.SaveJobEvaluation(ctx, userID, "", store.JobEvaluation{JobID: job.ID, Evaluation: rules}); err != nil {
		t.Fatal(err)
	}
	answer := shadowFixtureAnswer(job, model)
	saveFixtureAnswer(t, ctx, st, answer)
	if err := svc.RescoreShadow(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	want := matching.EvaluateWith(profile, nil, nil, job.JobInput, answer.Extraction, now)
	got, err := st.Job(ctx, userID, job.ID)
	if err != nil || scoredParts(got.Match) != scoredParts(want) {
		t.Fatalf("after an answer, match = %s, %v, want the extraction's %s", scoredParts(got.Match), err, scoredParts(want))
	}

	answer.Status, answer.Reason, answer.Extraction = "rejected", "not_json", nil
	saveFixtureAnswer(t, ctx, st, answer)
	if err := svc.RescoreShadow(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	got, err = st.Job(ctx, userID, job.ID)
	if err != nil || scoredParts(got.Match) != scoredParts(want) {
		t.Fatalf("after a rejected answer over an accepted one, match = %s, %v, want the extraction's %s", scoredParts(got.Match), err, scoredParts(want))
	}

	deleteFixtureAnswer(t, ctx, st, job.ID)
	saveFixtureAnswer(t, ctx, st, answer)
	if err := svc.RescoreShadow(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	got, err = st.Job(ctx, userID, job.ID)
	if err != nil || scoredParts(got.Match) != scoredParts(rules) {
		t.Fatalf("after a rejected answer, match = %s, %v, want the rules' %s", scoredParts(got.Match), err, scoredParts(rules))
	}
	row, err := readShadowMatch(ctx, st, userID, job.ID)
	if err != nil || row.shadow != "" {
		t.Fatalf("after a rejected answer, comparison = %q, %v, want SQL NULL", row.shadow, err)
	}
	if !reflect.DeepEqual(got.Match.RejectionReasons, rules.RejectionReasons) {
		t.Fatalf("rejection reasons = %v, want %v", got.Match.RejectionReasons, rules.RejectionReasons)
	}
}
