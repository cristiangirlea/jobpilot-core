package store

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"jobpilot/core/api/internal/cv"
	"jobpilot/core/api/internal/models"
)

// Every item read from a CV says what importing it would do, before anything
// is written; a value the CV lacks is no item.
func TestImportItemsAreSetAgainstTheProfile(t *testing.T) {
	years := 0.0
	profile := models.Profile{Name: "Alex Example", Email: "old@example.test", Languages: []string{"English"},
		Experiences: []models.WorkExperience{
			{ID: "r1", Company: "Example Works", CompanyDomain: "works.example", Title: "Engineer", StartDate: "2020", Current: true, Description: "By hand."},
			{ID: "r2", Company: "Sample GmbH", Title: "Developer", StartDate: "2015", EndDate: "2020"},
		},
		Skills: []models.Skill{{ID: "s1", Name: "Go", Level: "advanced", Years: 3}, {ID: "s2", Name: "Node.js "}, {ID: "s3", Name: "C"}},
	}
	parsed := cv.Parsed{Name: "Alex Example", Email: "new@example.test", Phone: "555-0100", Location: " ", YearsExperience: &years, Languages: []string{"English"}, Certifications: []string{"Invented Certificate"},
		Experiences: []models.WorkExperience{
			{Company: "example works", Title: "ENGINEER", StartDate: "2020", EndDate: "2024"},
			{Company: "Sample", Title: "Developer", StartDate: "Mar 2015"},
			{Company: "Sample GmbH", Title: "Developer", StartDate: "2015"},
			{Company: "Other Example", Title: "Engineer", StartDate: "2024"},
			{Company: "Other Example", Title: "Engineer", StartDate: "2024", Description: "Again."},
			{Company: "No Title"},
		},
		Skills: []models.Skill{{Name: "go", Years: 5}, {Name: "Golang"}, {Name: "NodeJS"}, {Name: "C++"}, {Name: "C#"}, {Name: "Node.js"}, {Name: "Rust"}, {Name: "rust", Years: 2}, {Name: " "}},
	}
	want := []string{
		"field:name same", "field:email change", "field:phone new", "field:languages same", "field:certifications new",
		"experience:0 change", "experience:1 similar", "experience:2 same", "experience:3 new",
		"skill:0 change", "skill:1 similar", "skill:2 similar", "skill:3 new", "skill:4 new", "skill:5 same", "skill:6 new",
	}
	items, got := importItems(profile, parsed), []string{}
	byKey := map[string]CVImportItem{}
	for _, item := range items {
		got = append(got, item.Key+" "+item.Status)
		byKey[item.Key] = item
		if (item.Status == ImportNew) != (item.Before == nil) {
			t.Errorf("%s is %s against %v", item.Key, item.Status, item.Before)
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A change keeps what the CV leaves out.
	if role := byKey["experience:0"].After.(models.WorkExperience); role != (models.WorkExperience{ID: "r1", Company: "Example Works", CompanyDomain: "works.example", Title: "Engineer", StartDate: "2020", EndDate: "2024", Description: "By hand."}) {
		t.Errorf("the changed role: %+v", role)
	}
	if skill := byKey["skill:0"].After.(models.Skill); skill != (models.Skill{ID: "s1", Name: "Go", Level: "advanced", Years: 5}) {
		t.Errorf("the changed skill: %+v", skill)
	}
	// What the CV lists twice is one item, with what both say.
	if role := byKey["experience:3"].After.(models.WorkExperience); role.Description != "Again." {
		t.Errorf("the role listed twice: %+v", role)
	}
	if skill := byKey["skill:6"].After.(models.Skill); skill != (models.Skill{Name: "Rust", Years: 2}) {
		t.Errorf("the skill listed twice: %+v", skill)
	}
	if none := importItems(models.Profile{}, cv.Parsed{}); none == nil || len(none) != 0 {
		t.Errorf("an empty CV has %v", none)
	}
}

// A role listed twice has one result, whether the profile has it or not.
func TestARoleListedTwiceIsOneItem(t *testing.T) {
	role := models.WorkExperience{Company: "Example Works", Title: "Engineer", StartDate: "2020"}
	stored, first, later := role, role, role
	stored.ID, stored.Description = "r1", "Original."
	first.Description, later.Description, later.EndDate = "Updated.", "Also this.", "2024"
	for status, profile := range map[string]models.Profile{ImportNew: {}, ImportChange: {Experiences: []models.WorkExperience{stored}}} {
		for name, read := range map[string][]models.WorkExperience{"in order": {first, later}, "repeated word for word": {first, later, first, later}} {
			items := importItems(profile, cv.Parsed{Experiences: read})
			if len(items) != 1 || items[0].Status != status {
				t.Fatalf("%s: %+v, want one %s item", name, items, status)
			}
			if got := items[0].After.(models.WorkExperience); got.Description != "Updated.\nAlso this." || got.EndDate != "2024" || got.Current {
				t.Errorf("%s, %s: %+v", name, status, got)
			}
		}
	}
}

// The reader leaves an employer it does not recognise in the title.
func TestARoleWithItsEmployerInTheTitleIsLikelyTheSame(t *testing.T) {
	apart := models.WorkExperience{Company: "Example Works", Title: "Engineer", StartDate: "2020"}
	for title, want := range map[string]string{"Senior Engineer at EXAMPLE Works": ImportSimilar, "Engineer, Example-Works (remote)": ImportSimilar, "Engineer at Another Example": ImportNew, "Engineer at Example Worksoft": ImportNew, "Reengineer at Example Works": ImportNew, "Example Works": ImportNew, "Engineer": ImportNew} {
		joined := models.WorkExperience{Title: title, StartDate: "Jan 2020"}
		for _, x := range [][2]models.WorkExperience{{apart, joined}, {joined, apart}} {
			items := importItems(models.Profile{Experiences: x[:1]}, cv.Parsed{Experiences: x[1:]})
			if len(items) != 1 || items[0].Status != want {
				t.Errorf("%q against %q: %+v, want %s", x[1].Title, x[0].Title, items, want)
			}
		}
	}
	cpp, sharp := models.WorkExperience{Company: "Example Works", Title: "C++ Engineer"}, models.WorkExperience{Title: "C# Engineer at Example Works"}
	if likelySameRole(cpp, sharp) || likelySameRole(sharp, cpp) {
		t.Error("a C++ role is likely the same as a C# one")
	}
	unknown := models.WorkExperience{Title: "Engineer"}
	if items := importItems(models.Profile{Experiences: []models.WorkExperience{unknown}}, cv.Parsed{Experiences: []models.WorkExperience{{Title: "Engineer at Example Works"}}}); items[0].Status != ImportNew {
		t.Errorf("a stored role without an employer matches %+v", items)
	}
}

func TestLinesOfARoleListedTwiceAreKept(t *testing.T) {
	for _, c := range [][3]string{
		{"- Used C++", "- Used C", "- Used C++\n- Used C"},
		{"- Used C", "- Used C++", "- Used C\n- Used C++"},
		{"- One\n- Two", " - Two\n- Three", "- One\n- Two\n- Three"},
		{"", "- One", "- One"}, {"- One", "", "- One"},
	} {
		role := func(text string) models.WorkExperience {
			return models.WorkExperience{Title: "Engineer", Description: text}
		}
		if got := joinRoles(role(c[0]), role(c[1])).Description; got != c[2] {
			t.Errorf("%q and %q: %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

// Letters that are the same but for case count as the same everywhere.
func TestSkillsSpelledWithOtherLettersOfTheSameCase(t *testing.T) {
	micro, mu := models.Skill{Name: "\u00b5Vision", Years: 2}, models.Skill{Name: "\u03bcVision", Years: 3}
	items := importItems(models.Profile{}, cv.Parsed{Skills: []models.Skill{micro, mu}})
	if len(items) != 1 || items[0].Status != ImportNew {
		t.Errorf("into an empty profile: %+v", items)
	}
	stored := micro
	stored.ID = "s1"
	items = importItems(models.Profile{Skills: []models.Skill{stored}}, cv.Parsed{Skills: []models.Skill{mu, micro}})
	if len(items) != 1 || items[0].Status != ImportChange || items[0].After.(models.Skill).ID != "s1" {
		t.Errorf("against a stored one: %+v", items)
	}
}

func TestImportFieldsAreTheProfilesOwn(t *testing.T) {
	years := 7.0
	parsed := cv.Parsed{Name: "N", Email: "E", Phone: "P", Location: "L", LinkedIn: "Li", GitHub: "G", Portfolio: "Po", CurrentTitle: "T", Summary: "S", YearsExperience: &years, Languages: []string{"La"}, Certifications: []string{"C"}}
	want := models.Profile{Name: "N", Email: "E", Phone: "P", Location: "L", LinkedIn: "Li", GitHub: "G", Portfolio: "Po", CurrentTitle: "T", Summary: "S", YearsExperience: 7, Languages: []string{"La"}, Certifications: []string{"C"}}
	var got models.Profile
	for _, item := range importFields(&got, parsed) {
		setImportField(&got, item.Name, item.After)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("imported %+v, want %+v", got, want)
	}
}

func TestEveryImportFieldIsWrittenWhereItIsRead(t *testing.T) {
	var p models.Profile
	for i, field := range importFields(&p, cv.Parsed{}) {
		var value any = fmt.Sprint("value ", i)
		switch field.After.(type) {
		case float64:
			value = float64(i)
		case []string:
			value = []string{fmt.Sprint("value ", i)}
		}
		setImportField(&p, field.Name, value)
		if after := importFields(&p, cv.Parsed{})[i].Before; !sameValue(value, after) {
			t.Errorf("%s: wrote %v, reads %v", field.Name, value, after)
		}
	}
}
