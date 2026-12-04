package models

import (
	"math"
	"strconv"
	"strings"
)

// Years is the profile's overall years as every document states them, rounded
// half to even; ok is false when they round to zero, so an unknown value is
// never stated as "0".
func (p Profile) Years() (years int, ok bool) {
	return wholeYears(p.YearsExperience)
}

// wholeYears rounds years half to even; ok is false unless they are 1 to 100.
func wholeYears(value float64) (years int, ok bool) {
	// Compared before converting: a value past int's range (or NaN) converts
	// differently on each platform, and none past a working life is a fact.
	r := math.RoundToEven(value)
	if !(r >= 1 && r <= 100) {
		return 0, false
	}
	return int(r), true
}

// Label names the skill as documents list it, with its years when they are
// known: "Go (7y)", or "Go" when the years round to zero.
func (s Skill) Label() string {
	if years, ok := wholeYears(s.Years); ok {
		return s.Name + " (" + strconv.Itoa(years) + "y)"
	}
	return s.Name
}

// YearsText says the overall years: "1 year", "7 years", or "" when unknown.
func (p Profile) YearsText() string {
	switch n, ok := p.Years(); {
	case !ok:
		return ""
	case n == 1:
		return "1 year"
	default:
		return strconv.Itoa(n) + " years"
	}
}

// SalaryText states the profile's pay expectation as an employer reads it:
// "48,000 EUR per year", or a contract rate per day. The salary is yearly
// because that is how matching compares it with job salary ranges. It is empty
// when the profile states neither.
func (p Profile) SalaryText() string {
	amount, period := p.SalaryExpectation, "per year"
	if amount <= 0 {
		amount, period = p.RateExpectation, "per day"
	}
	if amount <= 0 {
		return ""
	}
	return strings.Join(strings.Fields(groupThousands(amount)+" "+p.Currency+" "+period), " ")
}

// NoticeText states the notice period in words where the stored value is
// only a number: zero is being available at once. Any other bare number has
// no unit, so it is returned as written and unitless reports that.
func (p Profile) NoticeText() (text string, unitless bool) {
	text = strings.TrimSpace(p.NoticePeriod)
	n, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return text, false
	}
	if n == 0 {
		return "Available immediately", false
	}
	return text, true
}

// groupThousands writes a whole amount with comma thousands separators.
func groupThousands(amount float64) string {
	digits := strconv.FormatFloat(amount, 'f', 0, 64)
	var out strings.Builder
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(digit)
	}
	return out.String()
}
