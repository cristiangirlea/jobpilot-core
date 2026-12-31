package cv

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"jobpilot/core/api/internal/technology"
)

// introduction reads an unheaded summary: prose between the identity and
// contact lines and the first section. It starts at a sentence-length line and
// never crosses a heading, a dated role, a bullet or a labelled skills list.
func introduction(lines []string, p Parsed, headlinePlace bool) []string {
	if p.Name == "" {
		return nil
	}
	var body []string
	seenName, seenTitle := false, false
	for _, line := range lines[:min(len(lines), 40)] {
		if !seenName {
			seenName = strings.EqualFold(titleCaseName(line), p.Name)
			continue
		}
		if section, ok := headingFor(line); ok {
			if section == "contact" && len(body) == 0 {
				continue
			}
			break
		}
		if datePeriod.MatchString(line) || skillsPrefix.MatchString(line) || bulletMarker(line) != "" || strings.HasPrefix(line, "-") {
			break
		}
		compact := spacedCompound.ReplaceAllString(line, "$1-$2")
		title := !seenTitle && p.CurrentTitle != "" && strings.HasPrefix(compact, p.CurrentTitle)
		// A place-shaped headline that was read as the place, written again, does not start the summary.
		repeated := headlinePlace && len(body) == 0 && compact == p.CurrentTitle && isPlaceLine(line)
		if title || repeated || isContactLine(line, p) {
			seenTitle = seenTitle || title
			if len(body) > 0 {
				break
			}
			continue
		}
		if looksLikeList(line) {
			if len(body) > 0 {
				break
			}
			continue
		}
		if len(body) == 0 && len(strings.Fields(line)) < 6 {
			continue
		}
		// After a full sentence, "Golang 5 years" starts a sidebar, not more prose.
		if len(body) > 0 {
			last := body[len(body)-1]
			if _, _, ok := skillWithYears(line); ok && strings.LastIndexAny(last, ".!?") == len(last)-1 {
				break
			}
		}
		body = append(body, line)
	}
	return body
}

// headline is the top of the CV before its first section, dated role or
// bullet: the name, title and contact lines, where "Platform Engineer | 12+
// years of experience" states overall years.
func headline(lines []string) string {
	var out []string
	for _, line := range lines[:min(len(lines), 40)] {
		if section, ok := headingFor(line); ok && section != "contact" {
			break
		}
		if datePeriod.MatchString(line) || bulletMarker(line) != "" || strings.HasPrefix(line, "-") ||
			skillsPrefix.MatchString(line) || looksLikeList(line) {
			break
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// isContactLine reports a way to reach the candidate or where they are. A
// place or a phone number on its own is a short line; prose with a comma is not.
func isContactLine(line string, p Parsed) bool {
	if strings.Contains(line, "@") || strings.Contains(strings.ToLower(line), "http") || len(contactSegments(line)) > 1 ||
		linkedInPattern.MatchString(line) || gitHubPattern.MatchString(line) ||
		(p.Location != "" && line == p.Location) || (p.Phone != "" && strings.Contains(line, p.Phone)) {
		return true
	}
	return len(strings.Fields(line)) <= 4 && (locationPattern.MatchString(line) || phonePattern.MatchString(line))
}

var sentenceWord = regexp.MustCompile(`\b\p{Ll}{4,}\b`)

// looksLikeList tells an unlabelled keyword line ("Go, Python, Rust, SQL")
// from prose: several commas, and either no ordinary lowercase word or short
// items with a technology in at least half of them.
func looksLikeList(line string) bool {
	items := strings.Split(line, ",")
	if len(items) < 4 {
		return false
	}
	if !sentenceWord.MatchString(line) {
		return true
	}
	named := 0
	for _, item := range items {
		if len(strings.Fields(item)) > 3 {
			return false
		}
		if namesTechnology(item) {
			named++
		}
	}
	return named*2 >= len(items)
}

var (
	// "9 years overall experience", "9.5 years of total experience".
	overallYears = regexp.MustCompile(`(?i)` + yearsNumber + `\s*\+?\s*years?\s+(?:of\s+)?(?:overall|total)\s+(?:professional\s+)?experience\b`)
	// "12+ years of experience", "10 years' experience", "8 years of backend
	// experience"; the words before "experience" may name a technology instead.
	experienceYears = regexp.MustCompile(`(?i)` + yearsNumber + `\s*\+?\s*years?['’]?\s+(?:of\s+)?((?:[\p{L}/+#\-]+(?:\.\p{L}+)*\s+){0,3}?)experience\b`)
	// "11+ years building ...", where "of experience" is implied.
	impliedYears = regexp.MustCompile(`(?i)` + yearsNumber + `\s*\+?\s*years?\s+` + impliedWork + `\b`)
	// "... experience in Go" may name a technology: the words up to the next
	// preposition or clause end decide, so "in software using Go" is general.
	scopedTenure  = regexp.MustCompile(`(?i)^(?:in|with|using|on)\s+([^.;,]{1,60})`)
	scopeEnd      = regexp.MustCompile(`(?i)\s+(?:using|with|in|on|for|across|including|working|at|and)\b`)
	generalTenure = regexp.MustCompile(`(?i)^in\s+(?:the\s+)?(?:software|it|tech|technology|industry|engineering|development|programming)\b`)
)

// yearsNumber is a count of years with its decimals, "4.9" or "4,9", and never
// the end of a longer number.
const yearsNumber = `(?:^|[^\w.,]|[^\d][.,])(\d{1,3}(?:[.,]\d+)?)`

func readYears(number string) (float64, error) {
	return strconv.ParseFloat(strings.Replace(number, ",", ".", 1), 64)
}

// impliedWork follows a length of time that is one of experience.
const impliedWork = `(?:building|developing|delivering|designing|leading|shipping)`

// namesTechnology reports a technology from the vocabulary in text; a
// practice such as "agile" is a way of working, not a technology.
func namesTechnology(text string) bool {
	for term := range technology.Mentions(text) {
		if !technology.IsPractice(term) {
			return true
		}
	}
	return false
}

// bracketsTechnology reports a duration in brackets after a technology on the
// same line, as in "Go (5 years experience)"; after a role, as in "Senior Go
// Engineer (12 years of experience)", it is overall.
func bracketsTechnology(before string) bool {
	head, ok := strings.CutSuffix(before, "(")
	if !ok {
		return false
	}
	if at := strings.LastIndex(head, "\n"); at >= 0 {
		head = head[at+1:]
	}
	words := strings.Fields(head)
	if len(words) == 0 {
		return false
	}
	// "Kubernetes, DevOps (" ends a list of technologies, not a role.
	listed := len(words) > 1 && (strings.HasSuffix(words[len(words)-2], ",") || slices.Contains([]string{"and", "&", "/"}, strings.ToLower(words[len(words)-2])))
	if !listed && roleWords.MatchString(words[len(words)-1]) {
		return false
	}
	return namesTechnology(strings.Join(words[max(0, len(words)-3):], " "))
}

// overallExperience reads the overall years the summary states. It is a claim
// in the summary, never the sum of overlapping roles or a technology's years:
// explicit overall wording wins, and a duration scoped to a technology from
// the vocabulary ("in Go", not "in distributed systems"), or none at all,
// leaves it unknown.
func overallExperience(summary string) *float64 {
	for _, pattern := range []*regexp.Regexp{overallYears, experienceYears, impliedYears} {
		for _, at := range pattern.FindAllStringSubmatchIndex(summary, -1) {
			before := strings.TrimSpace(summary[:at[2]])
			after := strings.TrimSpace(summary[at[1]:])
			head := ""
			if scope := scopedTenure.FindStringSubmatch(after); scope != nil {
				head = scope[1]
				if end := scopeEnd.FindStringIndex(head); end != nil {
					head = head[:end[0]]
				}
			}
			qualifier := ""
			if len(at) >= 6 && at[4] >= 0 {
				qualifier = summary[at[4]:at[5]]
			}
			if pattern != overallYears && (strings.HasSuffix(before, ":") || timePassed(qualifier) || namesTechnology(qualifier) || bracketsTechnology(before) ||
				(head != "" && !generalTenure.MatchString(after) && namesTechnology(head))) {
				continue
			}
			years, err := readYears(summary[at[2]:at[3]])
			if err != nil {
				continue
			}
			return &years
		}
	}
	return nil
}

var (
	pageLabel    = regexp.MustCompile(`(?i)^page\s+\d{1,3}(?:\s*(?:of|/)\s*\d{1,3})?$`)
	pageNumber   = regexp.MustCompile(`^[1-9]\d{0,2}$`)
	pageFraction = regexp.MustCompile(`^([1-9]\d{0,2})\s*/\s*([1-9]\d{0,2})$`)
)

// withoutPageFurniture drops "Page 2 of 3" labels and page numbers. A bare
// number is dropped only when every bare number in the text runs 1, 2, 3 (or
// 2, 3 when the first page is unnumbered), or when a one-page text ends with
// "1"; an "n / m" line only when every such line runs 1/m, 2/m and so on. A
// lone "5", "4 / 5" or "2020" belongs to the content.
func withoutPageFurniture(lines []string) []string {
	var numbers, fractions []int
	denominator := 0
	sameDenominator := true
	for _, line := range lines {
		if pageNumber.MatchString(line) {
			n, _ := strconv.Atoi(line)
			numbers = append(numbers, n)
		}
		if match := pageFraction.FindStringSubmatch(line); match != nil {
			n, _ := strconv.Atoi(match[1])
			m, _ := strconv.Atoi(match[2])
			if denominator != 0 && m != denominator {
				sameDenominator = false
			}
			denominator = m
			fractions = append(fractions, n)
		}
	}
	sequence := consecutivePages(numbers)
	fractionSequence := sameDenominator && consecutivePages(fractions) && fractions[len(fractions)-1] <= denominator
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		lone := len(numbers) == 1 && i == len(lines)-1 && line == "1"
		if pageLabel.MatchString(line) || (pageNumber.MatchString(line) && (sequence || lone)) ||
			(fractionSequence && pageFraction.MatchString(line)) {
			continue
		}
		out = append(out, line)
	}
	return out
}

// consecutivePages reports at least two numbers running up by one from the
// first or second page.
func consecutivePages(numbers []int) bool {
	if len(numbers) < 2 || numbers[0] > 2 {
		return false
	}
	for i := 1; i < len(numbers); i++ {
		if numbers[i] != numbers[i-1]+1 {
			return false
		}
	}
	return true
}

var (
	languagesLabel = regexp.MustCompile(`(?i)^languages?\s*(?::\s*(.*))?$`)
	// "German - B2", "English (fluent)", "Spanish: native speaker": a language
	// and its level, and nothing after it.
	// A second level may follow: "English – C1 (Advanced)", "English (C1,
	// Advanced)", "English: C2 / native".
	languageLevel = regexp.MustCompile(`^\p{Lu}\p{Ll}+(?:\s\p{Lu}\p{Ll}+)?\s*(?:[-:–—]\s*` + levelWords + `(?:\s*(?:[/–—-]\s*|\(\s*)` + levelWords + `\s*\)?)?|\(\s*` + levelWords + `(?:\s*[,/–—-]\s*` + levelWords + `)?\s*\))$`)
)

const levelWords = `(?i:(?:native|fluent|bilingual|proficient|professional|conversational|intermediate|basic|beginner|advanced|elementary|[ABC][12]|mother tongue|working proficiency)(?:\s+(?:speaker|level|proficiency))?)`

// isLanguageLine reports a line that is only languages with their levels,
// such as "German - B2" or "English (fluent), Portuguese (native)".
func isLanguageLine(line string) bool {
	for _, item := range splitOutsideBrackets(line) {
		if !languageLevel.MatchString(strings.TrimSpace(item)) {
			return false
		}
	}
	return true
}

// splitEducationLanguages separates a combined EDUCATION & LANGUAGES section.
// Only a "Languages" label, the lines under a label that stands alone, or
// languages with their levels are languages; every other line stays with
// education, so nothing is guessed.
func splitEducationLanguages(lines []string) (education, languages []string) {
	inLanguages := false
	for _, line := range lines {
		if section, ok := headingFor(line); ok && section == "education" {
			inLanguages = false
			continue
		}
		if match := languagesLabel.FindStringSubmatch(line); match != nil {
			inLanguages = match[1] == ""
			if match[1] != "" {
				languages = append(languages, match[1])
			}
			continue
		}
		if isLanguageLine(line) {
			languages = append(languages, line)
			continue
		}
		if inLanguages && isAcademic(line) {
			inLanguages = false
		}
		if inLanguages {
			languages = append(languages, line)
		} else {
			education = append(education, line)
		}
	}
	return education, languages
}
