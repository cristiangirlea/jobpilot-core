package generator

import (
	"strings"
	"testing"

	"jobpilot/core/api/internal/models"
)

func TestProfileProblems(t *testing.T) {
	role := func(title, company string) []models.WorkExperience {
		return []models.WorkExperience{{Title: title, Company: company}}
	}
	for name, x := range map[string]struct {
		p    models.Profile
		says string
	}{
		"nothing stored":       {models.Profile{}, ""},
		"a plain profile":      {models.Profile{Name: "Ana Example", CurrentTitle: "Backend Engineer", Experiences: role("Engineer", "Education")}, ""},
		"another script":       {models.Profile{Name: "Мария Пример", CurrentTitle: "R&D / QA"}, ""},
		"a heading as name":    {models.Profile{Name: "Work Experience:"}, "The name in your profile"},
		"an address as name":   {models.Profile{Name: "ana@example.test"}, "The name in your profile"},
		"a link as title":      {models.Profile{CurrentTitle: "https://example.test/cv"}, "The current title"},
		"dates as role":        {models.Profile{Experiences: role("2020 - 2024", "Example Works")}, "The title of your latest role"},
		"months as role":       {models.Profile{Experiences: role("Jan 2020 – Mar 2024", "Example Works")}, "The title of your latest role"},
		"joined dates as role": {models.Profile{Experiences: role("Jan2020\u00a0–\u202fMar2024", "Education")}, "The title of your latest role"},
		"until now as title":   {models.Profile{CurrentTitle: "June 2021 to present"}, "The current title"},
		"a month as a name":    {models.Profile{Name: "April May", CurrentTitle: "Engineer 2"}, ""},
		"a heading as role":    {models.Profile{Experiences: role("Education", "Example Works")}, "The title of your latest role"},
		"two lines as company": {models.Profile{Experiences: role("Engineer", "Example\nWorks")}, "The employer of your latest role"},
	} {
		got := ProfileProblems(x.p)
		if (x.says == "") != (len(got) == 0) || x.says != "" && !strings.HasPrefix(got[0], x.says) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// Nothing generated states a name or title that cannot be right; what does
// not state them is answered as before.
func TestNothingIsWrittenFromAHeading(t *testing.T) {
	good := models.Profile{Name: "Ana Example", CurrentTitle: "Backend Engineer", WorkAuthorization: "Invented permit"}
	was := Generate(good, models.Job{}, models.Evaluation{})
	if was.CoverLetter == "" || len(was.Answers) != 7 {
		t.Fatalf("from a plain profile: %+v", was)
	}
	for _, title := range []string{"SKILLS", "Jan2020 – Mar2024", "Jan2020\u00a0–\u00a0Mar2024", "(Jan. 2020 | present)", "2020Jan → 2024"} {
		bad := good
		bad.CurrentTitle = title
		if now := Generate(bad, models.Job{}, models.Evaluation{}); now.CoverLetter != "" || now.RecruiterMessage != "" || now.CandidateSummary != "" || len(now.Answers) != 4 || now.Answers["Work authorization."] != "Invented permit" {
			t.Errorf("from %q: %+v", title, now)
		}
	}
}
