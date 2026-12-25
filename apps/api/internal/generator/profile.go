package generator

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"jobpilot/core/api/internal/cv"
	"jobpilot/core/api/internal/models"
)

// runs are the words and the numbers of a text, also where nothing parts them,
// as PDF text has "Jan2020".
var runs = regexp.MustCompile(`\p{L}+|\d+`)

var dateWord = regexp.MustCompile(`(?i)^(?:jan|feb|mar|apr|may|jun|jul|aug|sept?|oct|nov|dec|january|february|march|april|june|july|august|september|october|november|december|present|current|now|today|since|from|until|till|to|\d+)$`)

// onlyDates reports whether value is a date or a period and nothing else.
func onlyDates(value string) bool {
	return strings.ContainsFunc(value, unicode.IsDigit) &&
		!slices.ContainsFunc(runs.FindAllString(value, -1), func(run string) bool { return !dateWord.MatchString(run) })
}

// ProfileProblems are the facts a letter would state that cannot be right: a
// CV section heading read as a name or a title, dates, or no text at all. Each
// says what the user can do. Nothing is written from such a profile.
func ProfileProblems(p models.Profile) []string {
	out := []string{}
	check := func(what, value string, headings bool) {
		value = strings.TrimSpace(value)
		why := ""
		switch {
		case value == "":
		case headings && cv.IsSectionHeading(value):
			why = "is the heading of a CV section"
		case !strings.ContainsFunc(value, unicode.IsLetter):
			why = "holds no words"
		case onlyDates(value):
			why = "holds only dates"
		case strings.ContainsAny(value, "\r\n") || strings.Contains(value, "://") || strings.Contains(value, "@") && strings.Contains(value, "."):
			why = "holds text that belongs elsewhere"
		}
		if why != "" {
			out = append(out, fmt.Sprintf("%s, %q, %s, so no cover letter was written. Correct it in your profile, then prepare this application again.", what, value, why))
		}
	}
	check("The name in your profile", p.Name, true)
	check("The current title in your profile", p.CurrentTitle, true)
	if len(p.Experiences) > 0 {
		check("The title of your latest role", p.Experiences[0].Title, true)
		// Many a heading is also a company's name.
		check("The employer of your latest role", p.Experiences[0].Company, false)
	}
	return out
}
