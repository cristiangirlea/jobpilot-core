package store

import (
	"testing"

	"jobpilot/core/api/internal/models"
)

func outcome(key, status, on string) models.ExternalOutcomeInput {
	kind := map[string]string{"rejected": "rejection", "withdrawn": "user_confirmation"}[status]
	if kind == "" {
		kind = status
	}
	return models.ExternalOutcomeInput{EventKey: key, Status: status, OccurredAt: on, Source: "synthetic archive", EvidenceRef: "archive:" + key, EvidenceKind: kind}
}

func TestTheLatestOutcomeFollowsTheEvidence(t *testing.T) {
	applied := models.ExternalApplicationInput{Status: "applied", AppliedAt: "2026-01-05"}
	rejected := models.ExternalApplicationInput{Status: "rejected", OutcomeAt: "2026-03-01"}
	for name, c := range map[string]struct {
		record   models.ExternalApplicationInput
		outcomes []models.ExternalOutcomeInput
		latest   string // empty when the import's own outcome stands
		on       string
		unclear  bool
	}{
		"nothing recorded later":           {record: rejected},
		"a receipt, then a rejection":      {applied, []models.ExternalOutcomeInput{outcome("a", "rejected", "2026-02-01")}, "rejected", "2026-02-01", false},
		"a receipt, then an undated one":   {applied, []models.ExternalOutcomeInput{outcome("a", "interview", "")}, "interview", "", false},
		"recorded out of order":            {applied, []models.ExternalOutcomeInput{outcome("a", "rejected", "2026-03-01"), outcome("b", "interview", "2026-02-01")}, "rejected", "2026-03-01", false},
		"older than the import's outcome":  {record: rejected, outcomes: []models.ExternalOutcomeInput{outcome("a", "interview", "2026-02-01")}},
		"an interview after a rejection":   {rejected, []models.ExternalOutcomeInput{outcome("a", "interview", "2026-04-01")}, "interview", "2026-04-01", false},
		"undated interview, then decision": {applied, []models.ExternalOutcomeInput{outcome("a", "rejected", "2026-03-01"), outcome("b", "interview", "")}, "rejected", "2026-03-01", false},
		"an offer nobody can place":        {record: rejected, outcomes: []models.ExternalOutcomeInput{outcome("a", "offer", "")}, unclear: true},
		"two decisions on one day":         {applied, []models.ExternalOutcomeInput{outcome("a", "offer", "2026-03-01"), outcome("b", "withdrawn", "2026-03-01")}, "offer", "2026-03-01", true},
		"a later one settles it":           {applied, []models.ExternalOutcomeInput{outcome("a", "offer", "2026-03-01"), outcome("b", "withdrawn", "2026-03-01"), outcome("c", "withdrawn", "2026-03-20")}, "withdrawn", "2026-03-20", false},
		"the same outcome with its date":   {applied, []models.ExternalOutcomeInput{outcome("a", "rejected", ""), outcome("b", "rejected", "2026-03-01")}, "rejected", "2026-03-01", false},
		"a record that proved nothing":     {models.ExternalApplicationInput{Status: "unknown"}, []models.ExternalOutcomeInput{outcome("a", "rejected", "")}, "rejected", "", false},
		"a day beside a time of that day":  {applied, []models.ExternalOutcomeInput{outcome("a", "interview", "2026-03-01T09:00:00Z"), outcome("b", "rejected", "2026-03-01")}, "rejected", "2026-03-01", false},
		"days and times that overlap": {applied, []models.ExternalOutcomeInput{outcome("a", "offer", "2026-03-01"), outcome("b", "interview", "2026-03-02"),
			outcome("c", "rejected", "2026-03-01T12:00:00Z"), outcome("d", "interview", "2026-03-01T13:00:00Z")}, "interview", "2026-03-02", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, unclear := latestOutcome(c.record, c.outcomes)
			if (got == nil) != (c.latest == "") || unclear != c.unclear {
				t.Fatalf("latest %+v, unclear %t", got, unclear)
			}
			if got != nil && (got.Status != c.latest || got.OccurredAt != c.on) {
				t.Errorf("latest %s on %q, want %s on %q", got.Status, got.OccurredAt, c.latest, c.on)
			}
		})
	}
}

// Whatever dates are stated, in whatever order they are recorded, something is
// the latest, and it is the same status each time.
func TestSomethingIsAlwaysTheLatestOutcome(t *testing.T) {
	dates := []string{"", "2026-03-01", "2026-03-02", "2026-03-01T12:00:00Z", "2026-03-01T13:00:00Z", "2026-03-03T11:00:00Z"}
	statuses := []string{"interview", "rejected", "offer"}
	pick := func(n int) models.ExternalOutcomeInput {
		return outcome("k", statuses[n%len(statuses)], dates[n/len(statuses)%len(dates)])
	}
	total := len(dates) * len(statuses)
	for _, record := range []models.ExternalApplicationInput{{Status: "applied"}, {Status: "unknown"}} {
		for a := range total {
			for b := range total {
				for c := range total {
					three := []models.ExternalOutcomeInput{pick(a), pick(b), pick(c)}
					got, unclear := latestOutcome(record, three)
					back, backUnclear := latestOutcome(record, []models.ExternalOutcomeInput{three[2], three[1], three[0]})
					if got == nil || back == nil || unclear != backUnclear || !unclear && got.Status != back.Status {
						t.Fatalf("%s then %+v: %+v (unclear %t), backwards %+v (unclear %t)", record.Status, three, got, unclear, back, backUnclear)
					}
				}
			}
		}
	}
}

func TestValidateOutcome(t *testing.T) {
	good := outcome("a", "rejected", "2026-02-01")
	with := func(change func(*models.ExternalOutcomeInput)) models.ExternalOutcomeInput {
		x := good
		change(&x)
		return x
	}
	for _, x := range []models.ExternalOutcomeInput{good, outcome("a", "interview", ""), outcome("a", "withdrawn", "2026-02-01T10:00:00+02:00"),
		with(func(x *models.ExternalOutcomeInput) { x.EvidenceKind = "user_confirmation" })} {
		if err := ValidateOutcome(x); err != nil {
			t.Errorf("%+v: %v", x, err)
		}
	}
	for name, x := range map[string]models.ExternalOutcomeInput{
		"no key":                       with(func(x *models.ExternalOutcomeInput) { x.EventKey = " " }),
		"no evidence":                  with(func(x *models.ExternalOutcomeInput) { x.EvidenceRef = "" }),
		"a body as reference":          with(func(x *models.ExternalOutcomeInput) { x.EvidenceRef = "Dear applicant,\nwe regret" }),
		"a vague date":                 with(func(x *models.ExternalOutcomeInput) { x.OccurredAt = "last week" }),
		"applied is no outcome":        with(func(x *models.ExternalOutcomeInput) { x.Status, x.EvidenceKind = "applied", "application_receipt" }),
		"unknown is no outcome":        with(func(x *models.ExternalOutcomeInput) { x.Status, x.EvidenceKind = "unknown", "user_confirmation" }),
		"a receipt proves nothing":     with(func(x *models.ExternalOutcomeInput) { x.EvidenceKind = "generic_receipt" }),
		"an alert proves nothing":      with(func(x *models.ExternalOutcomeInput) { x.EvidenceKind = "alert" }),
		"evidence of something else":   with(func(x *models.ExternalOutcomeInput) { x.EvidenceKind = "interview" }),
		"withdrawal needs the user":    with(func(x *models.ExternalOutcomeInput) { x.Status, x.EvidenceKind = "withdrawn", "rejection" }),
		"an application receipt later": with(func(x *models.ExternalOutcomeInput) { x.EvidenceKind = "application_receipt" }),
	} {
		if err := ValidateOutcome(x); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
