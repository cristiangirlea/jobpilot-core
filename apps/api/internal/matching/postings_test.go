package matching

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/models"
)

// Unedited data.jsonl from datagen's examples/postings.json, seed 42,
// gpt-oss-20b. All profiles below are invented. The matcher sees only the
// title and description as skill evidence, never the generated skill list.
func TestGeneratedPostings(t *testing.T) {
	data, err := os.ReadFile("testdata/postings.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	type occupation struct {
		company, city string
		skills        []string
	}
	roles := map[string]occupation{
		"Welder":        {"Example Fabrication Ltd", "Northbridge", []string{"MIG welding", "TIG welding"}},
		"Pastry Chef":   {"Example Bakery Ltd", "Eastmere", []string{"baking"}},
		"Payroll Clerk": {"Example Accounts Ltd", "Westhaven", []string{"data entry"}},
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	counts := map[string]int{}
	// Each profile sees the same six jobs. Keep both sets of scores to check
	// the ordering across postings as well as across profiles.
	relevant, unrelated := map[string][]int{}, map[string][]int{}
	seen := map[string]bool{}
	for i, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var p struct {
			Title, Employer, City, Contract, Description string
			SalaryMin                                    float64 `json:"salary_min"`
			SalaryMax                                    float64 `json:"salary_max"`
			Skills                                       []string
		}
		if err := json.Unmarshal(line, &p); err != nil {
			t.Fatalf("posting %d: %v", i+1, err)
		}
		role, ok := roles[p.Title]
		if !ok || p.Employer != role.company || p.City != role.city || p.Contract != "full-time" ||
			p.SalaryMin <= 0 || p.SalaryMax <= p.SalaryMin || len(p.Skills) != 3 || seen[p.Description] {
			t.Fatalf("unexpected or repeated fixture at line %d", i+1)
		}
		seen[p.Description] = true
		for _, s := range p.Skills {
			if strings.TrimSpace(s) == "" || !strings.Contains(strings.ToLower(p.Description), strings.ToLower(s)) {
				t.Fatalf("line %d missing skill %q in description", i+1, s)
			}
		}
		counts[p.Title]++
		// Collect the complete ranking even if -run selects just one subtest.
		job := models.JobInput{
			Title: p.Title, Company: p.Employer, Location: p.City, EmploymentType: p.Contract,
			SalaryMin: p.SalaryMin, SalaryMax: p.SalaryMax, Description: p.Description,
		}
		scores := map[string]int{}
		evaluations := map[string]models.Evaluation{}
		var candidate models.Profile
		for title, r := range roles {
			profile := models.Profile{DesiredTitles: []string{title}}
			for _, skill := range r.skills {
				profile.Skills = append(profile.Skills, models.Skill{Name: skill})
			}
			got := Evaluate(profile, nil, nil, job, now)
			scores[title] = got.Score
			evaluations[title] = got
			if title == p.Title {
				relevant[title] = append(relevant[title], got.Score)
				candidate = profile
			} else {
				unrelated[title] = append(unrelated[title], got.Score)
			}
		}
		t.Run(p.Title, func(t *testing.T) {
			for title, got := range evaluations {
				if got.Rejected {
					t.Fatalf("unfiltered %s rejected: %v", title, got.RejectionReasons)
				}
				if title == p.Title {
					checkPostingReasons(t, got, true, role.skills)
					if got.Breakdown["title_match"] == 0 || !slices.Equal(got.MatchedSkills, role.skills) {
						t.Errorf("expected a title match and %v, got %+v", role.skills, got)
					}
				} else {
					checkPostingReasons(t, got, false, nil)
					if len(got.MatchedSkills) != 0 || got.Breakdown["title_match"] != 0 {
						t.Errorf("unexpected overlap for %s: %+v", title, got)
					}
				}
			}
			t.Logf("scores %v", scores)
			// Holding the title fixed, the same posting must reward the relevant skills.
			titleOnly := Evaluate(models.Profile{DesiredTitles: candidate.DesiredTitles}, nil, nil, job, now)
			checkPostingReasons(t, titleOnly, true, nil)
			t.Logf("title only %d", titleOnly.Score)
			if titleOnly.Rejected || scores[p.Title] <= titleOnly.Score {
				t.Errorf("the relevant skills must add to the score: %d vs %+v", scores[p.Title], titleOnly)
			}
			// A skill the posting no longer names must stop counting, whatever the title.
			for _, skill := range role.skills {
				without := job
				without.Description = strings.ReplaceAll(job.Description, skill, "other work")
				if without.Description == job.Description {
					t.Fatalf("the posting does not name %q as the profile does", skill)
				}
				rest := slices.DeleteFunc(slices.Clone(role.skills), func(s string) bool { return s == skill })
				if got := Evaluate(candidate, nil, nil, without, now); !slices.Equal(got.MatchedSkills, rest) {
					t.Errorf("without %q in the posting: matched %v, want %v", skill, got.MatchedSkills, rest)
				}
			}
			for title, score := range scores {
				if title != p.Title && score >= titleOnly.Score {
					t.Errorf("%s scored %d, want less than title alone (%d)", title, score, titleOnly.Score)
				}
			}
			for _, rule := range []struct {
				reason  string
				current bool
			}{{"current employer", true}, {"previous employer", false}, {"company blacklist", false}} {
				profile := candidate
				var list []models.BlacklistEntry
				if rule.reason == "company blacklist" {
					list = []models.BlacklistEntry{{CompanyName: role.company}}
				} else {
					profile.Experiences = []models.WorkExperience{{Company: role.company, Current: rule.current}}
				}
				denied := Evaluate(profile, list, nil, job, now)
				if !denied.Rejected || denied.Score != scores[p.Title] || !slices.Contains(denied.RejectionReasons, "Company matches "+rule.reason+": "+role.company) {
					t.Errorf("%s must override the same score: %+v", rule.reason, denied)
				}
			}
			filter := models.FilterPreset{MinSalary: p.SalaryMax}
			if got := Evaluate(candidate, nil, &filter, job, now); got.Rejected {
				t.Errorf("at maximum: %v", got.RejectionReasons)
			}
			filter.MinSalary++
			if got := Evaluate(candidate, nil, &filter, job, now); !got.Rejected || !slices.Contains(got.RejectionReasons, "Known salary is below the minimum") {
				t.Errorf("above maximum: %+v", got)
			}
		})
	}
	for title := range roles {
		if counts[title] != 2 || len(relevant[title]) != 2 || len(unrelated[title]) != 4 ||
			slices.Min(relevant[title]) <= slices.Max(unrelated[title]) {
			t.Errorf("%s: both relevant postings %v must outrank all four unrelated postings %v", title, relevant[title], unrelated[title])
		}
	}
}

func checkPostingReasons(t *testing.T, got models.Evaluation, title bool, skills []string) {
	t.Helper()
	var want []string
	if title {
		want = append(want, "The job title aligns with a desired role.")
	}
	if len(skills) > 0 {
		want = append(want, fmt.Sprintf("Matched %d profile skill(s): %s.", len(skills), strings.Join(skills, ", ")))
	}
	if len(want) == 0 {
		want = []string{"The role has limited explicit overlap with the profile."}
	}
	if !slices.Equal(got.Reasons, want) {
		t.Errorf("reasons %q, want %q", got.Reasons, want)
	}
}
