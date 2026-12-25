package cv

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"jobpilot/core/api/internal/models"
)

// Parsed is everything a CV yielded, plus an honest account of what it did not.
//
// Warnings matter as much as the fields: a CV that parses badly must say so
// rather than hand back a confident-looking half-profile. Nothing here is
// written to the profile without the user confirming it.
type Parsed struct {
	Name            string                  `json:"name"`
	Email           string                  `json:"email"`
	Phone           string                  `json:"phone"`
	Location        string                  `json:"location"`
	LinkedIn        string                  `json:"linkedin"`
	GitHub          string                  `json:"github"`
	Portfolio       string                  `json:"portfolio"`
	CurrentTitle    string                  `json:"current_title"`
	Summary         string                  `json:"summary"`
	YearsExperience *float64                `json:"years_experience"`
	Skills          []models.Skill          `json:"skills"`
	Experiences     []models.WorkExperience `json:"experiences"`
	Education       []string                `json:"education"`
	Languages       []string                `json:"languages"`
	Certifications  []string                `json:"certifications"`
	Warnings        []string                `json:"warnings"`
	Text            string                  `json:"text"`
}

var (
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	phonePattern = regexp.MustCompile(`\+?\d[\d\s().\-]{7,}\d`)
	// The \s* after the slash matters: reconstructed PDF text frequently leaves
	// a space there, and without it the handle is never captured.
	linkedInPattern = regexp.MustCompile(`(?i)(?:linkedin\.com/in/|\bin/)\s*([A-Za-z0-9\-_%.]+)`)
	gitHubPattern   = regexp.MustCompile(`(?i)github\.com/\s*([A-Za-z0-9\-_.]+)`)
	sitePattern     = regexp.MustCompile(`(?i)\bhttps?://[A-Za-z0-9.\-]+\.[A-Za-z]{2,}(?:/\S*)?`)
	// "Golang 5-6 years", "SQL 12 years", "CI/CD 8 years"
	skillYearsPattern = regexp.MustCompile(`(?i)^(.{2,40}?)[\s\p{Zs}]*(\d{1,2})\+?[\s\p{Zs}]*(?:[-–][\s\p{Zs}]*(\d{1,2})\+?)?[\s\p{Zs}]*(?:years?|yrs?)$`)
	locationPattern   = regexp.MustCompile(`^[\p{L}][\p{L} .'\-]{1,40},\s*[\p{L}][\p{L} .'\-]{1,40}$`)

	monthNames   = `Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec`
	datePeriod   = regexp.MustCompile(`(?i)((?:` + monthNames + `)[a-z]*\.?\s*\d{4}|\d{4})\s*[-–—]\s*(present|current|now|(?:` + monthNames + `)[a-z]*\.?\s*\d{4}|\d{4})`)
	skillsPrefix = regexp.MustCompile(`(?i)^(?:skills|tech(?:nologies)?|stack|tools)\s*[:\-]\s*`)
	// "Backend & APIs: FastAPI, Flask" starts a categorised skills entry.
	skillCategory = regexp.MustCompile(`^([A-Z][^:]{1,40}):\s*(.*)$`)
	// PDF text puts spaces round the hyphen in "Full-Stack". A real dash, as in
	// "Engineer - Contractor", must survive, so only known compounds are joined.
	spacedCompound = regexp.MustCompile(`(?i)\b(full|front|back)\s+-\s+(stack|end)\b`)
)

// sectionHeadings map a CV's own headings onto the sections this parser knows
// how to read. Anything unrecognised simply stays in the section it follows.
var sectionHeadings = map[string]string{
	"about me": "summary", "about": "summary", "summary": "summary", "profile": "summary",
	"professional summary": "summary", "personal statement": "summary", "objective": "summary",
	"work experience": "experience", "experience": "experience", "employment": "experience",
	"employment history": "experience", "professional experience": "experience",
	"career history": "experience", "work history": "experience",
	"education": "education", "academic background": "education",
	"skills": "skills", "technical skills": "skills", "core skills": "skills", "expertise": "skills",
	// Not "Tools" or "Technologies" alone: a role often labels its stack that way.
	"key skills": "skills", "technical expertise": "skills", "core competencies": "skills",
	"tools & technologies": "skills", "programming languages": "skills",
	"languages": "languages", "education & languages": "education_languages",
	"education and languages": "education_languages", "education & language": "education_languages",
	"education and language": "education_languages", "education, languages": "education_languages",
	"languages & education": "education_languages", "languages and education": "education_languages",
	"certifications": "certifications", "certificates": "certifications",
	"contact": "contact", "contact details": "contact",
	"projects": "projects", "personal projects": "projects",
	"independent engineering & open source": "projects",
	"selected projects":                     "projects", "key projects": "projects", "open source": "projects", "publications": "projects",
}

// Parse turns extracted CV text into candidate facts. It is deterministic and
// never invents a value: a field it cannot find stays empty and, where the
// absence is surprising, earns a warning.
func Parse(text string) Parsed {
	parsed := Parsed{Text: text, Skills: []models.Skill{}, Experiences: []models.WorkExperience{}, Warnings: []string{}}
	lines := withoutPageFurniture(splitLines(text))
	if len(lines) == 0 {
		parsed.Warnings = append(parsed.Warnings, "The CV contained no readable text.")
		return parsed
	}

	sections := groupSections(lines)
	parsed.parseContacts(text, lines)
	parsed.parseIdentity(lines, sections)
	// The place on a contact line beats a "City, Country" line elsewhere near
	// the top, which can be a wrapped list ("CloudWatch, QuickSight"). After
	// the identity, so a contact line that opens with the name or the title
	// does not report either as the place.
	// A "City, Country" line that spells out the contact line's place ("Lisbon,
	// Portugal" over "Portugal") is the same place, given in full.
	top := lines[:min(len(lines), 25)]
	if place := contactLinePlace(top, parsed.Name, ""); place != "" && !namesPlace(parsed.Location, place) {
		parsed.Location = place
	}
	// The headline is never the place ("VP Engineering, Payments"), as a line
	// or on the contact line: the contact line's other place is, or with none
	// the first other place line ("Acme Ltd, Berlin" lower down is an employer
	// in Berlin). Any other location stands as found.
	headlinePlace := parsed.isHeadline(parsed.Location)
	if headlinePlace {
		parsed.Location = contactLinePlace(top, parsed.Name, parsed.CurrentTitle)
		if parsed.Location == "" {
			parsed.Location = parsed.placeBesideHeadline(lines)
		}
	}
	if len(sections["summary"]) == 0 {
		sections["summary"] = introduction(lines, parsed, headlinePlace)
	}
	parsed.parseSummary(sections)
	parsed.parseSkills(lines, sections)
	parsed.parseExperience(lines)
	education, languages := splitEducationLanguages(sections["education_languages"])
	parsed.Education = parseEducation(append(sections["education"], education...))
	parsed.Languages = parseLanguageList(append(sections["languages"], languages...))
	parsed.Certifications = compact(sections["certifications"], 12)

	parsed.YearsExperience = overallExperience(parsed.Summary)
	if parsed.YearsExperience == nil {
		parsed.YearsExperience = overallExperience(headline(lines))
	}
	parsed.addWarnings()
	return parsed
}

func splitLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// groupSections buckets lines under the heading that precedes them.
func groupSections(lines []string) map[string][]string {
	sections := map[string][]string{}
	current := "header"
	for _, line := range lines {
		if section, ok := headingFor(line); ok {
			// "Languages" or "Education" inside a combined section labels its
			// part; the split below reads it.
			if current == "education_languages" && (section == "languages" || section == "education") {
				sections[current] = append(sections[current], line)
				continue
			}
			current = section
			continue
		}
		sections[current] = append(sections[current], line)
	}
	return sections
}

// headingFor recognises a section heading. Headings are short and stand alone,
// so a long line that merely contains the word "experience" is not one.
func headingFor(line string) (string, bool) {
	candidate := strings.ToLower(strings.Trim(line, " :-—–"))
	if section, ok := sectionHeadings[candidate]; ok {
		return section, true
	}
	// "SELECTED PROJECTS & OPEN SOURCE (github.com/someone)": a heading set in
	// capitals may run on past its keyword, so its start is matched instead.
	// Capitals are what keep an ordinary sentence starting "Projects" out.
	text, _, _ := strings.Cut(line, "(")
	text = strings.TrimSpace(text)
	if len(text) < 4 || len(text) > 48 || text != strings.ToUpper(text) {
		return "", false
	}
	lower := strings.ToLower(text)
	// The longest heading wins, so "EDUCATION & LANGUAGES / ..." is not read
	// as EDUCATION in whatever order the map happens to range.
	best, found := "", ""
	for heading, section := range sectionHeadings {
		if strings.HasPrefix(lower, heading+" ") && len(heading) > len(best) {
			best, found = heading, section
		}
	}
	if found == "" || runsOnAsProse(lower[len(best)+1:]) {
		return "", false
	}
	return found, true
}

// IsSectionHeading reports a text that is a CV section's own heading and
// nothing else, which is never a person's name or title.
func IsSectionHeading(text string) bool {
	_, ok := sectionHeadings[strings.ToLower(strings.Trim(text, " \t:-—–#*"))]
	return ok
}

var proseRunOn = regexp.MustCompile(`^(?:\d|(?:with|in|on|of|for|to|at|using|across|over)\b)`)

// runsOnAsProse tells a wrapped bullet tail set in capitals ("EXPERIENCE WITH
// AWS EKS.", "ABOUT 40 SERVICES") from a heading that runs on ("PROJECTS &
// OPEN SOURCE", "EXPERIENCE - CONTINUED"): a sentence's ending or a number or
// preposition straight after the heading word.
func runsOnAsProse(rest string) bool {
	rest = strings.TrimSpace(rest)
	return strings.HasSuffix(rest, ".") || strings.HasSuffix(rest, ",") || strings.HasSuffix(rest, ";") || proseRunOn.MatchString(rest)
}

func (p *Parsed) parseContacts(text string, lines []string) {
	if match := emailPattern.FindString(text); match != "" {
		p.Email = match
	}
phone:
	for _, line := range lines {
		// A contact line such as "Country | +40 700 000 000 | me@example.com"
		// is judged one segment at a time.
		for _, segment := range contactSegments(line) {
			if number := phoneOf(segment); number != "" {
				p.Phone = number
				break phone
			}
		}
	}
	if match := linkedInPattern.FindStringSubmatch(text); len(match) == 2 {
		p.LinkedIn = "https://www.linkedin.com/in/" + strings.Trim(match[1], "/.")
	}
	if match := gitHubPattern.FindStringSubmatch(text); len(match) == 2 {
		p.GitHub = "https://github.com/" + strings.Trim(match[1], "/.")
	}
	for _, candidate := range sitePattern.FindAllString(text, -1) {
		lower := strings.ToLower(candidate)
		if strings.Contains(lower, "linkedin.") || strings.Contains(lower, "github.") {
			continue
		}
		p.Portfolio = candidate
		break
	}
	for _, line := range lines[:min(len(lines), 25)] {
		if isPlaceLine(line) {
			p.Location = line
			break
		}
	}
}

// isHeadline reports the text read as the headline.
func (p *Parsed) isHeadline(text string) bool {
	return p.CurrentTitle != "" && spacedCompound.ReplaceAllString(text, "$1-$2") == p.CurrentTitle
}

// placeBesideHeadline is the first place line that is not the headline, above
// the first heading other than a contact one, or "".
func (p *Parsed) placeBesideHeadline(lines []string) string {
	for _, line := range lines[:min(len(lines), 25)] {
		if section, heading := headingFor(line); heading && section != "contact" {
			return "" // below it such a line is an employer and its city
		}
		if isPlaceLine(line) && !p.isHeadline(line) {
			return line
		}
	}
	return ""
}

// isPlaceLine reports a "City, Country" line: up to four words on each side of
// the comma, as for a contact line's place, and no full stop after a lowercase
// word, so a sentence with one comma is not one ("Washington, D.C." is; a rare
// place name over four words is not).
func isPlaceLine(line string) bool {
	if !locationPattern.MatchString(line) {
		return false
	}
	if words := strings.Fields(line); strings.HasSuffix(line, ".") && unicode.IsLower([]rune(words[len(words)-1])[0]) {
		return false
	}
	for _, part := range strings.Split(line, ",") {
		if len(strings.Fields(part)) > 4 {
			return false
		}
	}
	return true
}

// contactSegments splits a line on the separators contact lines use.
func contactSegments(line string) []string {
	parts := strings.FieldsFunc(line, func(r rune) bool { return r == '|' || r == '•' || r == '·' })
	out := parts[:0]
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// phoneIn returns the phone number a contact segment holds. A date range or a
// metric can look like one, so the segment must be mostly a number of 9 to 15
// digits.
func phoneIn(segment string) string {
	match := strings.TrimSpace(phonePattern.FindString(segment))
	if digits := countDigits(match); digits < 9 || digits > 15 || len(match) < len(segment)-2 || isYearRange(match) {
		return ""
	}
	return match
}

var digitGroup = regexp.MustCompile(`\d+`)

// isYearRange reports two dates such as "01.2018 - 12.2023" or "2018-01 -
// 2023-12": two years, and day or month numbers of one or two digits. A
// number with a country code ("+44 20 1999 2001") is a phone.
func isYearRange(text string) bool {
	if strings.HasPrefix(text, "+") {
		return false
	}
	years := 0
	for _, group := range digitGroup.FindAllString(text, -1) {
		switch {
		case len(group) == 4 && (strings.HasPrefix(group, "19") || strings.HasPrefix(group, "20")):
			years++
		case len(group) > 2:
			return false
		}
	}
	return years == 2
}

// phoneLabel and phoneNote are the words around a number on a contact line,
// as in "Phone: +351 ...", "M: +351 ..." or "+351 ... (mobile)". A one-letter
// label stands alone, so "Portugal" keeps its "P"; a note names a kind of
// phone, so "150 000 000 (requests a day)" stays a metric.
var (
	phoneLabel = regexp.MustCompile(`(?i)^(?:phone|tel(?:ephone)?|mobile|mob|cell|[mtp]\b)\.?\s*:?\s*`)
	phoneNote  = regexp.MustCompile(`(?i)\s*\(\s*` + phoneWord + `(?:\s*(?:/|,|&|\band\b|\bor\b)\s*` + phoneWord + `)*\s*\)$`)
)

// phoneWord names a kind of phone in a note: "(mobile)", "(mobile/WhatsApp)".
const phoneWord = `(?:mobile|mob|cell(?:ular)?|phone|tel|home|work|office|private|personal|whatsapp|signal|telegram|landline)`

// phoneOf returns the phone number a contact segment holds, label and note
// set aside.
func phoneOf(segment string) string {
	return phoneIn(phoneNote.ReplaceAllString(phoneLabel.ReplaceAllString(segment, ""), ""))
}

// contactLinePlace reads the place from a separated contact line, such as
// "Portugal" in "Portugal | Remote (EU) | +351 ... | me@example.com": the first
// segment that reads as a place rather than a way to reach the candidate.
func contactLinePlace(lines []string, name, title string) string {
	for _, line := range lines {
		segments := contactSegments(line)
		if len(segments) < 2 || !(strings.Contains(line, "@") || slices.ContainsFunc(segments, func(s string) bool {
			return phoneOf(s) != ""
		})) {
			continue
		}
		for _, segment := range segments {
			if looksLikePlace(segment) && !strings.EqualFold(segment, name) && !roleWords.MatchString(segment) &&
				(title == "" || spacedCompound.ReplaceAllString(segment, "$1-$2") != title) {
				return segment
			}
		}
	}
	return ""
}

func looksLikePlace(segment string) bool {
	if segment == "" || !isUpperRune([]rune(segment)[0]) || strings.ContainsAny(segment, "@/.:0123456789") {
		return false
	}
	if rest := labelPlace.FindStringSubmatch(segment); rest != nil {
		// "Mobile, AL" is a place; "LinkedIn, GitHub" and "Mobile, WhatsApp" are labels.
		return !notAPlace.MatchString(rest[1]) && !phoneKind.MatchString(rest[1]) && len(strings.Fields(segment)) <= 4
	}
	return !notAPlace.MatchString(segment) && len(strings.Fields(segment)) <= 4
}

// notAPlace matches the other capitalised words a contact line carries: link
// labels standing in for a URL, and how or where the candidate will work.
// labelPlace is the exception: a label word and a comma start a place, as in
// "Mobile, AL".
var (
	notAPlace  = regexp.MustCompile(`(?i)^(remote|hybrid|on-?site|open to|willing to|available|full-?time|part-?time|contract|freelance|` + contactLabels + `)\b`)
	labelPlace = regexp.MustCompile(`(?i)^(?:` + contactLabels + `)\s*,\s*(\pL.*)$`)
)

// phoneKind matches a kind of phone at the start of a segment, as in "WhatsApp".
var phoneKind = regexp.MustCompile(`(?i)^` + phoneWord + `\b`)

const contactLabels = `linkedin|github|gitlab|portfolio|website|web|blog|twitter|x|email|e-mail|phone|mobile|cv|resume`

// namesPlace reports whether a "City, Country" line names the given place as
// one of its parts.
func namesPlace(line, place string) bool {
	for _, part := range strings.Split(line, ",") {
		if strings.EqualFold(strings.TrimSpace(part), place) {
			return true
		}
	}
	return false
}

// parseIdentity reads the name and headline from the top of the CV, which is
// where essentially every template puts them.
func (p *Parsed) parseIdentity(lines []string, sections map[string][]string) {
	// A two-column CV reaches this parser sidebar-first, so the name is not
	// necessarily near the top of the text. Candidates are collected across a
	// wider window and the one styled as a name wins: templates set the name in
	// full capitals far more often than they do any other short line.
	candidates := lines
	if len(candidates) > 80 {
		candidates = candidates[:80]
	}
	best, bestIndex := "", -1
	for i, line := range candidates {
		if !looksLikeName(line) {
			continue
		}
		if bestIndex < 0 {
			best, bestIndex = line, i
		}
		if line == strings.ToUpper(line) {
			best, bestIndex = line, i
			break
		}
	}
	if bestIndex < 0 {
		return
	}
	p.Name = titleCaseName(best)
	// The headline is normally the line immediately below the name.
	passedContact := false
	rest := lines[bestIndex+1:]
	for i, next := range rest {
		// "Lead Engineer | Python | Go | ..." puts the title first and the stack
		// after it; the stack is not part of the title.
		candidate := next
		if strings.Contains(next, "|") {
			candidate = strings.TrimSpace(strings.Split(next, "|")[0])
		}
		if section, ok := headingFor(next); isContactDetail(next, *p) || (ok && section == "contact") {
			// Stricter rules follow only a line that was once taken as the title.
			passedContact = passedContact || looksLikeTitle(candidate)
			continue
		}
		if passedContact && strings.IndexFunc(next, unicode.IsLetter) < 0 {
			continue // a second phone number or a rule
		}
		// Below such a line only a short headline is taken; anything else means there is none.
		if passedContact {
			following := ""
			if i+1 < len(rest) {
				following = rest[i+1]
			}
			// A long line continued in lowercase is a wrapped sentence.
			wrapped := len(strings.Fields(candidate)) >= 5 && continuesInLowercase(following, *p)
			if headlineBelowContacts(candidate) && !wrapped {
				p.CurrentTitle = spacedCompound.ReplaceAllString(strings.TrimSpace(candidate), "$1-$2")
			}
			break
		}
		if looksLikeTitle(candidate) {
			p.CurrentTitle = spacedCompound.ReplaceAllString(strings.TrimSpace(candidate), "$1-$2")
			break
		}
	}
}

var (
	// labelledHandle is a contact label, a colon and a value: "LinkedIn: jane-example".
	labelledHandle = regexp.MustCompile(`^(?i:` + contactLabels + `)\s*:\s*\S`)
	// contactLabel is a label on its own: "LinkedIn · GitHub", or "Phone" above the number.
	contactLabel = regexp.MustCompile(`^(?i:` + contactLabels + `)$`)
	// trailingNote is "(Remote)" after a place.
	trailingNote = regexp.MustCompile(`\s*\([^()]*\)$`)
	// titleWords name a headline that roleWords does not: "VP Engineering, Payments".
	titleWords = regexp.MustCompile(`(?i)\b(vp|vice president|chief|principal|staff|leader|engineering)\b`)
	// firstPerson opens a summary, never a headline: "I build payment platforms".
	firstPerson = regexp.MustCompile(`^(?:I|I'm|I've|My)\b`)
)

// isContactDetail reports a line under the name whose first segment is certainly
// a contact detail: the phone, an email or a link, a contact label, or a place
// that names no role ("Backend Engineer, Payments" is a title).
func isContactDetail(line string, p Parsed) bool {
	segments := contactSegments(line)
	if len(segments) == 0 {
		return false
	}
	lead := segments[0]
	place := trailingNote.ReplaceAllString(lead, "")
	// "Web · Mobile Developer" starts with a label word but is not all labels.
	labels := true
	for _, segment := range segments {
		labels = labels && contactLabel.MatchString(segment)
	}
	return strings.Contains(lead, "@") || linkedInPattern.MatchString(lead) || gitHubPattern.MatchString(lead) ||
		sitePattern.MatchString(lead) || labelledHandle.MatchString(lead) || labels ||
		(p.Phone != "" && strings.Contains(lead, p.Phone)) ||
		(isPlaceLine(place) && !roleWords.MatchString(lead) && !titleWords.MatchString(lead))
}

// continuesInLowercase reports a line that carries on the one above it, as a
// wrapped sentence does; a headline is never continued.
func continuesInLowercase(following string, p Parsed) bool {
	r := []rune(strings.TrimSpace(following))
	return len(r) > 0 && unicode.IsLower(r[0]) && !isContactDetail(following, p)
}

// headlineBelowContacts reports a line below the contact lines that reads as a
// headline: short, not a sentence or a summary's opening, and not a heading, a
// skills line or a dated role ("EXPERIENCE DESIGNER" names a role).
func headlineBelowContacts(candidate string) bool {
	if !looksLikeTitle(candidate) || len(strings.Fields(candidate)) > 8 || firstPerson.MatchString(candidate) ||
		strings.LastIndexAny(candidate, ".!?,;") == len(candidate)-1 || datePeriod.MatchString(candidate) {
		return false
	}
	if _, exact := sectionHeadings[strings.ToLower(strings.Trim(candidate, " :-—–"))]; exact {
		return false
	}
	if _, ok := headingFor(candidate); ok || skillsPrefix.MatchString(candidate) {
		return roleWords.MatchString(candidate)
	}
	return true
}

func looksLikeName(line string) bool {
	// Commas and slashes rule out the two things that most resemble a name in a
	// CV sidebar: a "City, Country" line and a profile handle.
	if strings.ContainsAny(line, "@0123456789|:/,()") || len(line) > 48 {
		return false
	}
	words := strings.Fields(line)
	if len(words) < 2 || len(words) > 4 {
		return false
	}
	for _, word := range words {
		runes := []rune(word)
		if len(runes) < 2 || !isUpperRune(runes[0]) {
			return false
		}
	}
	return true
}

// looksLikeTitle accepts a headline such as "Senior Payments & Backend Engineer
// - Contractor" while rejecting contact lines and bullets.
func looksLikeTitle(line string) bool {
	if strings.ContainsAny(line, "@/") || strings.HasPrefix(line, "-") {
		return false
	}
	words := strings.Fields(line)
	return len(words) >= 2 && len(words) <= 14 && len(line) <= 90
}

func (p *Parsed) parseSummary(sections map[string][]string) {
	body := sections["summary"]
	if len(body) == 0 {
		return
	}
	joined := strings.Join(body, " ")
	joined = closeHyphens(strings.Join(strings.Fields(joined), " "))
	if len(joined) > 1200 {
		joined = strings.TrimSpace(joined[:1200])
	}
	p.Summary = joined
}

// parseSkills reads the "<skill> <n> years" entries CV sidebars use, the
// "Skills: a, b" lines, and the "Category: a, b, c" entries of a skills section.
func (p *Parsed) parseSkills(lines []string, sections map[string][]string) {
	seen := map[string]models.Skill{}
	for _, line := range p.skillYearsLines(sections) {
		name, years, ok := skillWithYears(line)
		if !ok {
			continue
		}
		key := strings.ToLower(name)
		if existing, ok := seen[key]; !ok || years > existing.Years {
			seen[key] = models.Skill{Name: name, Years: years}
		}
	}
	// Skills named on "Skills: ..." lines, which carry no duration.
	for _, line := range lines {
		if !skillsPrefix.MatchString(line) {
			continue
		}
		for _, item := range strings.Split(skillsPrefix.ReplaceAllString(line, ""), ",") {
			name := strings.TrimSpace(trimSkillName(withoutDuration(strings.TrimSpace(item)), " .;"))
			if name == "" || len(name) > 40 || looksLikeSentence(name) {
				continue
			}
			key := strings.ToLower(name)
			if _, ok := seen[key]; !ok {
				seen[key] = models.Skill{Name: name}
			}
		}
	}
	for _, name := range categorisedSkills(sections["skills"]) {
		key := strings.ToLower(name)
		if _, ok := seen[key]; !ok {
			seen[key] = models.Skill{Name: name}
		}
	}
	for _, skill := range seen {
		p.Skills = append(p.Skills, skill)
	}
	sort.SliceStable(p.Skills, func(i, j int) bool {
		if p.Skills[i].Years != p.Skills[j].Years {
			return p.Skills[i].Years > p.Skills[j].Years
		}
		return strings.ToLower(p.Skills[i].Name) < strings.ToLower(p.Skills[j].Name)
	})
	if len(p.Skills) > 120 {
		p.Skills = p.Skills[:120]
	}
}

// skillWithYears reads "Golang 5-6 years" as one skill and the upper bound of its years.
func skillWithYears(line string) (string, float64, bool) {
	match := skillYearsPattern.FindStringSubmatch(line)
	if len(match) == 0 {
		return "", 0, false
	}
	name := strings.TrimSpace(strings.Trim(match[1], ":-–—,"))
	if skillsPrefix.MatchString(match[1]) || !namesOneSkill(name) {
		return "", 0, false
	}
	years, _ := strconv.ParseFloat(match[2], 64)
	if upper, err := strconv.ParseFloat(match[3], 64); err == nil && upper > years {
		years = upper
	}
	return name, years, true
}

// skillYearsLines are where a skill with years may be: the skills section and a
// sidebar before the first heading or under Contact or Languages (sidebar-first PDFs).
func (p *Parsed) skillYearsLines(sections map[string][]string) []string {
	introduction := map[string]bool{}
	for _, line := range sections["summary"] {
		introduction[line] = true
	}
	var out []string
	for _, section := range []string{"header", "contact", "languages", "skills"} {
		for _, line := range sections[section] {
			// The headline is only ever above the first section of its own.
			headline := (section == "header" || section == "contact") && p.CurrentTitle != "" &&
				spacedCompound.ReplaceAllString(line, "$1-$2") == p.CurrentTitle
			if introduction[line] || headline {
				continue
			}
			out = append(out, line)
		}
	}
	return out
}

// categorisedSkills reads "Category: a, b (c, d), e / f" entries. PDF text
// wraps them, so a line that does not start a new category continues the one
// before. A note in brackets is dropped unless it is itself a list, "a / b"
// names two skills, and anything longer than a few words is prose, not a
// skill.
func categorisedSkills(section []string) []string {
	var entries []string
	for _, line := range section {
		if match := skillCategory.FindStringSubmatch(line); match != nil && !strings.Contains(match[1], ",") {
			entries = append(entries, match[2])
		} else if len(entries) > 0 {
			entries[len(entries)-1] += " " + line
		}
	}
	var out []string
	for _, entry := range entries {
		for _, item := range splitOutsideBrackets(entry) {
			for _, alternative := range strings.Split(withoutDuration(item), " / ") {
				head, inner := alternative, ""
				if open := strings.Index(alternative, "("); open >= 0 {
					head = alternative[:open]
					inner = strings.TrimSuffix(strings.TrimSpace(alternative[open+1:]), ")")
				}
				// "RBAC and ABAC" names two skills.
				if pair := skillPair.FindStringSubmatch(strings.TrimSpace(head)); pair != nil {
					out = appendSkillName(appendSkillName(out, pair[1]), pair[2])
				} else {
					out = appendSkillName(out, head)
				}
				if parts := strings.Split(inner, ","); len(parts) >= 2 {
					for _, part := range parts {
						out = appendSkillName(out, part)
					}
				}
			}
		}
	}
	return out
}

// skillQualifiers are words a CV puts before a skill that are not its name.
var skillQualifiers = []string{"legacy ", "basic ", "some "}

var (
	skillPair = regexp.MustCompile(`^([A-Z][\w.#+]*) and ([A-Z][\w.#+]*)$`)
	// PDF text spaces the hyphen in "fault-injection" and "JSON-RPC"; inside a
	// skill name a hyphen never stands apart.
	spacedHyphen = regexp.MustCompile(`(\w)\s*-\s*(\w)`)
)

// trimSkillName trims the punctuation around a skill name, keeping a full stop
// that starts it: ".NET". An ellipsis is punctuation.
func trimSkillName(name, cutset string) string {
	name = strings.TrimRight(name, cutset)
	trimmed := strings.TrimLeft(name, cutset)
	cut := name[:len(name)-len(trimmed)]
	if first, _ := utf8.DecodeRuneInString(trimmed); strings.HasSuffix(cut, ".") && !strings.HasSuffix(cut, "..") && unicode.IsLetter(first) {
		return "." + trimmed
	}
	return trimmed
}

func appendSkillName(out []string, name string) []string {
	name = strings.Join(strings.Fields(trimSkillName(withoutDuration(name), " .;:-")), " ")
	name = spacedHyphen.ReplaceAllString(name, "$1-$2")
	for _, qualifier := range skillQualifiers {
		name = strings.TrimPrefix(name, qualifier)
	}
	if name == "" || len(name) > 40 || looksLikeSentence(name) || strings.ContainsAny(name, ":()") {
		return out
	}
	return append(out, name)
}

var (
	// trailingDuration is a length of time at the end of a skills entry: "Rust 5 years", "3+ yrs".
	trailingDuration = regexp.MustCompile(`(?i)(?:^|[\s\p{Zs},;:–—-])\d{1,2}\+?(?:[\s\p{Zs}]*[-–][\s\p{Zs}]*\d{1,2}\+?)?[\s\p{Zs}]*(?:years?|yrs?)[\s\p{Zs}.;]*$`)
	bracketed        = regexp.MustCompile(`\([^()]*\)`)
)

// namesOneSkill says whether the text before "N years" is one skill, not a list, a headline or a date line.
func namesOneSkill(name string) bool {
	return name != "" && len(name) <= 40 && !looksLikeSentence(name) &&
		!strings.ContainsAny(bracketed.ReplaceAllString(name, ""), ":,;|·") &&
		strings.IndexFunc(name, unicode.IsLetter) >= 0 &&
		!datedName.MatchString(name) && !joiningWordEnd.MatchString(name)
}

var (
	// joiningWordEnd is a name that ends mid-phrase: "Senior Engineer with", not "Excel Add-in".
	joiningWordEnd = regexp.MustCompile(`(?i)[\s\p{Zs}](?:with|of|for|and|over|than)$`)
	// datedName is an employment period, "Mar 2018 - Dec 2021", not a version range "2012-2019".
	datedName = regexp.MustCompile(`(?i)\b(?:` + monthNames + `)[a-z]*\.?\s*\d{4}\s*[-–—]|[-–—]\s*(?:present|current|now)\b`)
)

// withoutDuration drops a trailing length of time, which is never part of a skill's name.
func withoutDuration(v string) string {
	return trailingDuration.ReplaceAllString(v, "")
}

// splitOutsideBrackets splits on commas and semicolons outside brackets, so
// "AWS (EKS, EC2), Docker" is two items.
func splitOutsideBrackets(v string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range v {
		switch r {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',', ';':
			if depth == 0 {
				out = append(out, v[start:i])
				start = i + 1
			}
		}
	}
	return append(out, v[start:])
}

// PDF text breaks "AI-assisted" into "AI - assisted", "dataset -generation" or
// "LLM- ready". A dash in prose has spaces on both sides and, as in "Engineer -
// Contractor", usually a capital after it, so only these shapes are closed up.
var (
	hyphenSpacedBoth  = regexp.MustCompile(`(\p{L}) - (\p{Ll})`)
	hyphenSpacedLeft  = regexp.MustCompile(`(\p{L}) -(\p{L})`)
	hyphenSpacedRight = regexp.MustCompile(`(\p{L})- (\p{Ll})`)
)

// closeHyphens rejoins words that PDF text split around a hyphen.
func closeHyphens(s string) string {
	for _, pattern := range []*regexp.Regexp{hyphenSpacedBoth, hyphenSpacedLeft, hyphenSpacedRight} {
		s = pattern.ReplaceAllString(s, "$1-$2")
	}
	return s
}

func looksLikeSentence(v string) bool {
	return len(strings.Fields(v)) > 5
}

func normalizeEnd(v string) string {
	if isPresent(v) {
		return ""
	}
	return v
}

func isPresent(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "present", "current", "now":
		return true
	}
	return false
}

func parseLanguageList(lines []string) []string {
	var out []string
	for _, line := range lines {
		// "English (C1, Advanced)" is one language.
		for _, item := range splitOutsideBrackets(line) {
			name := strings.TrimSpace(item)
			if name != "" && len(name) <= 40 && !looksLikeSentence(name) {
				out = append(out, name)
			}
		}
	}
	return compact(out, 12)
}

func compact(lines []string, limit int) []string {
	out := []string{}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, line)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// addWarnings names what a review should look at. Silence here would be worse
// than a long list: an unnoticed empty field becomes a wrong application.
func (p *Parsed) addWarnings() {
	if p.Name == "" {
		p.Warnings = append(p.Warnings, "No name was found. Enter it manually.")
	}
	if p.Email == "" {
		p.Warnings = append(p.Warnings, "No email address was found. Applications need one.")
	}
	if p.Phone == "" {
		p.Warnings = append(p.Warnings, "No phone number was found.")
	}
	if p.Location == "" {
		p.Warnings = append(p.Warnings, "No location was found. Location affects matching and eligibility answers.")
	}
	if len(p.Experiences) == 0 {
		p.Warnings = append(p.Warnings, "No dated work experience was found. Add roles manually so current and previous employers are excluded from matches.")
	}
	if len(p.Skills) == 0 {
		p.Warnings = append(p.Warnings, "No skills were found. Skills drive most of the match score.")
	}
	if p.Summary == "" {
		p.Warnings = append(p.Warnings, "No summary section was found.")
	}
	if p.YearsExperience == nil {
		p.Warnings = append(p.Warnings, "Overall years of experience could not be determined. Review it manually.")
	}
}

func countDigits(v string) int {
	count := 0
	for _, r := range v {
		if r >= '0' && r <= '9' {
			count++
		}
	}
	return count
}

func isUpperRune(r rune) bool {
	return strings.ToUpper(string(r)) == string(r) && strings.ToLower(string(r)) != string(r)
}

// titleCaseName normalises an all-caps heading such as "OCTAVIAN PIRVAN" while
// leaving a normally-cased name untouched.
func titleCaseName(line string) string {
	if line != strings.ToUpper(line) {
		return strings.TrimSpace(line)
	}
	words := strings.Fields(strings.ToLower(line))
	for i, word := range words {
		runes := []rune(word)
		words[i] = strings.ToUpper(string(runes[0])) + string(runes[1:])
	}
	return strings.Join(words, " ")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
