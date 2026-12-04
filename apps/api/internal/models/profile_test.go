package models

import (
	"math"
	"testing"
)

// Found in early use: answers carried "48000 EUR" with no period and
// a notice period of "0". Matching compares the salary with job salary
// ranges, which are yearly, so that is the period it has; a rate is per day.
func TestSalaryTextStatesTheAmountAndItsPeriod(t *testing.T) {
	for _, c := range []struct {
		p    Profile
		want string
	}{
		{Profile{SalaryExpectation: 48000, Currency: "EUR"}, "48,000 EUR per year"},
		{Profile{SalaryExpectation: 1250000, Currency: "RON"}, "1,250,000 RON per year"},
		{Profile{SalaryExpectation: 950}, "950 per year"},
		{Profile{RateExpectation: 600, Currency: "EUR"}, "600 EUR per day"},
		{Profile{}, ""},
	} {
		if got := c.p.SalaryText(); got != c.want {
			t.Errorf("SalaryText(%+v) = %q, want %q", c.p, got, c.want)
		}
	}
}

// A notice period of zero is being available at once. A bare number has no
// unit, so it stays as written and the caller holds it for review.
func TestNoticeTextSaysWhatZeroMeans(t *testing.T) {
	for _, c := range []struct {
		notice, want string
		unitless     bool
	}{
		{"0", "Available immediately", false},
		{" 0 ", "Available immediately", false},
		{"30 days", "30 days", false},
		{"30", "30", true},
		{"", "", false},
	} {
		p := Profile{NoticePeriod: c.notice}
		if got, unitless := p.NoticeText(); got != c.want || unitless != c.unitless {
			t.Errorf("NoticeText(%q) = %q, %v; want %q, %v", c.notice, got, unitless, c.want, c.unitless)
		}
	}
}

// Years are stated as the documents print them: %.0f rounds half to even, so
// a value that rounds to zero is unknown, never "0 years".
func TestYearsTextStatesOnlyYearsThatRoundToOneOrMore(t *testing.T) {
	for _, c := range []struct {
		years float64
		n     int
		ok    bool
		text  string
	}{
		{0, 0, false, ""},
		{-3, 0, false, ""},
		{0.4, 0, false, ""},
		{0.5, 0, false, ""},
		{0.6, 1, true, "1 year"},
		{1, 1, true, "1 year"},
		{1.5, 2, true, "2 years"},
		{2.5, 2, true, "2 years"},
		{12, 12, true, "12 years"},
		{100, 100, true, "100 years"},
		{120, 0, false, ""},
		{1e300, 0, false, ""},
		{math.Inf(1), 0, false, ""},
		{math.NaN(), 0, false, ""},
	} {
		p := Profile{YearsExperience: c.years}
		if n, ok := p.Years(); n != c.n || ok != c.ok {
			t.Errorf("Years(%v) = %d, %v; want %d, %v", c.years, n, ok, c.n, c.ok)
		}
		if got := p.YearsText(); got != c.text {
			t.Errorf("YearsText(%v) = %q, want %q", c.years, got, c.text)
		}
	}
}

// A skill's years follow the overall years: a value that rounds to zero is
// left out of the label, never written as "(0y)".
func TestSkillLabelStatesOnlyYearsThatRoundToOneOrMore(t *testing.T) {
	for years, want := range map[float64]string{
		0:           "Go",
		-2:          "Go",
		0.3:         "Go",
		0.5:         "Go",
		0.6:         "Go (1y)",
		2.5:         "Go (2y)",
		7:           "Go (7y)",
		10:          "Go (10y)",
		250:         "Go",
		math.Inf(1): "Go",
	} {
		if got := (Skill{Name: "Go", Years: years}).Label(); got != want {
			t.Errorf("Label(%v) = %q, want %q", years, got, want)
		}
	}
	if got := (Skill{Name: "Go", Years: math.NaN()}).Label(); got != "Go" {
		t.Errorf("Label(NaN) = %q", got)
	}
}
