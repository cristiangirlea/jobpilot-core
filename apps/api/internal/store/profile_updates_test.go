package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"jobpilot/core/api/internal/models"
)

func updateFixture() ProfileSnapshot {
	return ProfileSnapshot{Blacklist: []models.BlacklistEntry{}, Profile: models.Profile{
		Name: "Example Applicant", CurrentTitle: "Engineer", Languages: []string{"English"}, Seniority: "senior", Seniorities: []string{"senior"},
		Experiences: []models.WorkExperience{
			{ID: "r1", Company: "First Example", Title: "Engineer", StartDate: "2020-01", Current: true, Description: "Built things."},
			{ID: "r2", Title: "Contractor"},
		},
		Skills:   []models.Skill{{ID: "s1", Name: "Go", Level: "advanced", Years: 5}, {ID: "s2", Name: "Docker"}},
		Projects: []models.Project{{ID: "p1", Name: "Tool", Skills: []string{"Go"}}},
	}}
}

func rawChanges(t *testing.T, body string) (out map[string]json.RawMessage) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestUpdateCandidateChangesOnlyWhatIsNamed(t *testing.T) {
	before := updateFixture()
	after, err := updateCandidate(before, rawChanges(t, `{"current_title":"Staff engineer","languages":["English","German"],"seniorities":["lead"],
		"experiences":[{"id":"r1","end_date":"2024-06","current":false},{"company":"Second Example","title":"Lead"}],
		"skills":[{"name":"go","years":7},{"id":"s2","remove":true},{"name":"Helm"}],
		"projects":[{"id":"p1","description":"A tool."},{"name":"Other"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := updateFixture()
	p := &want.Profile
	p.CurrentTitle, p.Languages, p.Seniority, p.Seniorities = "Staff engineer", []string{"English", "German"}, "", []string{"lead"}
	p.Experiences[0].EndDate, p.Experiences[0].Current = "2024-06", false
	p.Experiences = append(p.Experiences, models.WorkExperience{Company: "Second Example", Title: "Lead"})
	p.Skills = []models.Skill{{ID: "s1", Name: "go", Level: "advanced", Years: 7}, {Name: "Helm"}}
	p.Projects[0].Description = "A tool."
	p.Projects = append(p.Projects, models.Project{Name: "Other", Skills: []string{}})
	if !reflect.DeepEqual(after, want) {
		t.Errorf("got  %+v\nwant %+v", after, want)
	}
	if !reflect.DeepEqual(before, updateFixture()) {
		t.Error("the profile as it was has changed too")
	}
}

func TestUpdateCandidateRefusals(t *testing.T) {
	for body, says := range map[string]string{
		`{"nationality":"x"}`:                          `"nationality" is not a profile field`,
		`{"seniority":"lead"}`:                         "not a profile field",
		`{"blacklist":[]}`:                             "not a profile field",
		`{"summary":null}`:                             "summary has a null in it",
		`{"summary":3}`:                                "value for summary",
		`{"languages":"German"}`:                       "value for languages",
		`{"years_experience":"many"}`:                  "value for years_experience",
		`{"skills":[]}`:                                "skills takes a list",
		`{"skills":null}`:                              "skills has a null in it",
		`{"skills":"Go"}`:                              "skills takes a list",
		`{"skills":[{"name":"Go","rating":5}]}`:        "skills takes a list",
		`{"skills":[{"id":"s1","remove":"yes"}]}`:      "skills takes a list",
		`{"skills":[{"id":"nobody","years":1}]}`:       "not in the profile",
		`{"skills":[{"name":"Rust","remove":true}]}`:   "not in the profile",
		`{"skills":[{"name":" "}]}`:                    "needs a name",
		`{"skills":[{"id":"s1","years":-1}]}`:          "cannot be negative",
		`{"skills":[{"id":"s2","name":"Go"}]}`:         "name of its own",
		`{"experiences":[{"company":"Example"}]}`:      "needs a title",
		`{"experiences":[{"title":"Engineer"}]}`:       "its company too",
		`{"experiences":[{"id":"r1","title":""}]}`:     "needs a title",
		`{"projects":[{"description":"No name"}]}`:     "project needs a name",
		`{"projects":[{"id":"r1","name":"A role's"}]}`: "not in the profile",
	} {
		_, err := updateCandidate(updateFixture(), rawChanges(t, body))
		if !errors.Is(err, ErrRepairInvalid) || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: got %v, want %q", body, err, says)
		}
	}
}

func proposed(t *testing.T, body string) ProfileRepair {
	t.Helper()
	r := ProfileRepair{Before: updateFixture()}
	var err error
	if r.After, err = updateCandidate(r.Before, rawChanges(t, body)); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAcceptedSnapshotTakesOnlyTheNamedChanges(t *testing.T) {
	r := proposed(t, `{"current_title":"Lead","seniorities":["lead"],"experiences":[{"id":"r1","remove":true}]}`)
	r.After.Profile.Seniority = "lead"
	r.After.Blacklist = []models.BlacklistEntry{{CompanyName: "First Example"}}
	var err error
	if r.Changes, err = repairChanges(r.Before, r.After); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, c := range r.Changes {
		names = append(names, c.Field)
	}
	if strings.Join(names, " ") != "blacklist current_title experiences seniorities" {
		t.Errorf("changes %v", names)
	}
	some, err := acceptedSnapshot(r, []string{"seniorities"})
	want := updateFixture()
	want.Profile.Seniority, want.Profile.Seniorities = "lead", []string{"lead"}
	if err != nil || !reflect.DeepEqual(some, want) {
		t.Errorf("one change: %+v, %v", some, err)
	}
	// A removed employer stays excluded, so the exclusion comes with the roles.
	some, err = acceptedSnapshot(r, []string{"experiences"})
	if err != nil || len(some.Blacklist) != 1 || len(some.Profile.Experiences) != 1 || some.Profile.CurrentTitle != "Engineer" {
		t.Errorf("the roles: %+v, %v", some, err)
	}
	for _, fields := range [][]string{{}, {"blacklist"}, {"summary"}, {"current_title", "nothing"}} {
		if _, err = acceptedSnapshot(r, fields); !errors.Is(err, ErrRepairInvalid) {
			t.Errorf("%v accepted: %v", fields, err)
		}
	}
}

func TestReplacedFacts(t *testing.T) {
	for body, want := range map[string]string{
		`{"summary":"The first one"}`:                                   "",
		`{"languages":["English","German"]}`:                            "",
		`{"skills":[{"name":"Helm"}]}`:                                  "",
		`{"desired_titles":["Lead"],"industry_preferences":["Energy"]}`: "",
		`{"preferred_countries":["Exampleland"]}`:                       "",
		`{"languages":["German"]}`:                                      "languages",
		`{"current_title":""}`:                                          "current_title",
		`{"skills":[{"id":"s1","years":6}],"name":"Another Applicant"}`: "name skills",
		`{"experiences":[{"id":"r2","remove":true}]}`:                   "experiences",
		`{"projects":[{"id":"p1","skills":["Rust"]}]}`:                  "projects",
		`{"seniorities":["lead"]}`:                                      "seniorities",
	} {
		r := proposed(t, body)
		got, err := replacedFacts(r.Before.Profile, r.After.Profile)
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%s: %v, %v, want %q", body, got, err, want)
		}
	}
	// The same rows under new ids say the same.
	same := updateFixture()
	same.Profile.Skills[0].ID, same.Profile.Experiences[0].ID = "new", "newer"
	if got, err := replacedFacts(updateFixture().Profile, same.Profile); err != nil || len(got) != 0 {
		t.Errorf("new ids count as replaced: %v, %v", got, err)
	}
}
