package cv

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/technology"
)

// What became of one line. Added is in the profile but not in the CV; dropped
// is the candidate's and not in the proposal; unsupported is in neither the
// profile nor the CV and blocks approval.
const (
	LineKept        = "kept"
	LineMoved       = "moved"
	LineAdded       = "added"
	LineReworded    = "reworded"
	LineUnsupported = "unsupported"
	LineDropped     = "dropped"
)

// What became of one section.
const (
	SectionUnchanged = "unchanged"
	SectionReordered = "reordered"
	SectionChanged   = "changed"
	SectionLeftOut   = "left_out"
)

// Changes is what a tailored CV says differently from its source, line by
// line, and the fact or CV text each line rests on. It is a comparison of
// text: no model reads it, and it never sees the posting, whose words prove
// nothing about the candidate.
type Changes struct {
	Base     ChangesVersion  `json:"base"`
	Proposed ChangesVersion  `json:"proposed"`
	Sections []SectionChange `json:"sections"`
	// Blockers prevent approval. They are apart from the checks of the PDF.
	Blockers []string `json:"blockers"`
	Warnings []string `json:"warnings"`
	// Stale says what changed at the source since the proposal was written.
	Stale []string `json:"stale"`
}

// ChangesVersion names a compared document. The base is the profile when no
// CV was uploaded, and then has no ID.
type ChangesVersion struct {
	Kind        string `json:"kind"`
	ID          string `json:"id,omitempty"`
	Label       string `json:"label,omitempty"`
	Filename    string `json:"filename,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

type SectionChange struct {
	Title  string       `json:"title"`
	Status string       `json:"status"`
	Lines  []LineChange `json:"lines"`
}

type LineChange struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	// Before is the CV's wording where the proposal has another.
	Before string `json:"before,omitempty"`
	// Evidence is the exact text the line rests on.
	Evidence []Evidence `json:"evidence,omitempty"`
}

// Compare sets a tailored CV against the profile and the text of the uploaded
// CV as they are now. stored is when that CV was uploaded: years counted in the
// profile may have grown since.
func Compare(proposed Tailored, profile models.Profile, baseText string, stored time.Time) Changes {
	c := Changes{Sections: []SectionChange{}, Blockers: []string{}, Warnings: []string{}, Stale: []string{}}
	c.Base.Kind = SourceProfile
	base, fromCV, education := profile, models.Profile{}, []string(nil)
	if strings.TrimSpace(baseText) != "" {
		c.Base.Kind = SourceCV
		fromCV, education = withCV(models.Profile{}, baseText)
		fromCV.Skills = inTextOrder(fromCV.Skills, baseText)
		base = fromCV
	}
	since := 0.0
	if !stored.IsZero() {
		since = max(0, time.Since(stored).Hours()/(365*24))
	}
	lists := func(pick func(models.Profile) []string) []Evidence {
		return append(facts(pick(fromCV), SourceCV), facts(pick(profile), SourceProfile)...)
	}
	list := func(title string, lines []string, own func(models.Profile) []string) {
		c.section(title, compareLines(lines, lists(own), own(base), claim))
	}

	list("Name", []string{proposed.Name}, func(p models.Profile) []string { return []string{p.Name} })
	list("Headline", []string{proposed.Headline}, func(p models.Profile) []string { return []string{p.CurrentTitle} })
	years := profile.YearsExperience
	if years == 0 {
		years = fromCV.YearsExperience
	}
	total := totals{years, profile.YearsExperience, fromCV.YearsExperience, since}
	c.years("Headline", []string{proposed.Headline}, total, false)
	list("Contact", proposed.Contact, contactLines)
	c.summary(proposed.Summary, profile, fromCV, base, total)
	c.skills(proposed.Skills, lists(skillLabels), profile, fromCV, base, since)
	c.roles(proposed.Experiences, profile.Experiences, fromCV.Experiences, base.Experiences, total)
	c.section("Education", compareLines(proposed.Education, facts(education, SourceCV), education, claim))
	list("Certifications", proposed.Certifications, func(p models.Profile) []string { return p.Certifications })
	list("Languages", proposed.Languages, func(p models.Profile) []string { return p.Languages })
	return c
}

func facts(lines []string, source string) []Evidence {
	var out []Evidence
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			out = append(out, Evidence{source, strings.TrimSpace(line)})
		}
	}
	return out
}

// section adds a section that says anything, with its status, and a blocker
// for each line nothing supports.
func (c *Changes) section(title string, lines []LineChange) {
	if len(lines) == 0 {
		return
	}
	status := SectionUnchanged
	for _, line := range lines {
		switch line.Kind {
		case LineKept:
		case LineMoved:
			if status == SectionUnchanged {
				status = SectionReordered
			}
		default:
			status = SectionChanged
		}
		if line.Kind == LineUnsupported {
			c.Blockers = append(c.Blockers, fmt.Sprintf("%s: nothing in your profile or CV says %q.", title, line.Text))
		}
	}
	c.Sections = append(c.Sections, SectionChange{Title: title, Status: status, Lines: lines})
}

// compareLines sets the proposal's lines of one list against the facts. Lines
// are the same when key reads them alike.
func compareLines(proposed []string, own []Evidence, base []string, key func(string) string) []LineChange {
	var out []LineChange
	var placed []int
	exact, alike, positions := map[string]int{}, map[string]int{}, map[string]int{}
	first := func(at map[string]int, text string, i int) {
		if _, seen := at[text]; !seen {
			at[text] = i
		}
	}
	ownKeys := make([]string, len(own))
	for i, f := range own {
		ownKeys[i] = key(f.Text)
		first(exact, normal(f.Text), i)
		first(alike, claim(f.Text), i)
	}
	for i, line := range base {
		first(positions, key(line), i)
	}
	used := map[string]bool{}
	for _, text := range proposed {
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		used[key(text)] = true
		at, ok := exact[normal(text)]
		if !ok {
			at, ok = alike[claim(text)]
		}
		line := LineChange{Kind: LineUnsupported, Text: text}
		position := -1
		if ok {
			line.Evidence = []Evidence{own[at]}
			found, inBase := positions[key(text)]
			switch {
			case !inBase:
				line.Kind = LineAdded
			case normal(base[found]) == normal(text):
				line.Kind, position = LineKept, found
			default:
				line.Kind, line.Before = LineReworded, strings.TrimSpace(base[found])
			}
		}
		out, placed = append(out, line), append(placed, position)
	}
	for i, kept := range inOrder(placed) {
		if !kept && placed[i] >= 0 {
			out[i].Kind = LineMoved
		}
	}
	for i, f := range own {
		if !used[ownKeys[i]] {
			used[ownKeys[i]] = true
			out = append(out, LineChange{Kind: LineDropped, Text: f.Text, Evidence: []Evidence{f}})
		}
	}
	return out
}

// inOrder marks a longest run of positions that still stand in their order,
// so that one line brought forward does not count every line behind it.
func inOrder(positions []int) []bool {
	// ends[n] is where the run of n+1 positions with the lowest end stops.
	var ends []int
	previous := make([]int, len(positions))
	for i, p := range positions {
		previous[i] = -1
		if p < 0 {
			continue
		}
		n, _ := slices.BinarySearchFunc(ends, p, func(at, p int) int { return positions[at] - p })
		if n > 0 {
			previous[i] = ends[n-1]
		}
		if n == len(ends) {
			ends = append(ends, i)
		} else {
			ends[n] = i
		}
	}
	out := make([]bool, len(positions))
	if len(ends) > 0 {
		for last := ends[len(ends)-1]; last >= 0; last = previous[last] {
			out[last] = true
		}
	}
	return out
}

func (c *Changes) summary(proposed string, profile, fromCV, base models.Profile, total totals) {
	own := append(facts(sentences(fromCV.Summary), SourceCV), facts(sentences(profile.Summary), SourceProfile)...)
	known := newEvidence(profile, fromCV)
	said := sentences(proposed)
	// A title may hold a full stop, so the whole is read before its sentences.
	if _, ok := known.identity(proposed); ok {
		said = []string{normal(proposed)}
	}
	lines := compareLines(said, own, sentences(base.Summary), claim)
	// Only a whole summary cut by the rule that cuts it may end in half a sentence.
	for _, whole := range []models.Profile{fromCV, profile} {
		if from := sentences(whole.Summary); len(said) > 0 && len(said) <= len(from) && strings.HasSuffix(proposed, goesOn) &&
			normal(proposed) == normal(deterministicSummary(models.Profile{Summary: whole.Summary})) {
			source := map[bool]string{true: SourceCV, false: SourceProfile}[whole.Summary == fromCV.Summary]
			lines[len(said)-1].Kind, lines[len(said)-1].Evidence = LineReworded, []Evidence{{source, from[len(said)-1]}}
		}
	}
	var texts []string
	for i, line := range lines {
		if line.Kind == LineDropped {
			continue
		}
		if line.Kind == LineUnsupported {
			if found, ok := known.backs(line.Text); ok {
				lines[i].Kind, lines[i].Evidence = LineReworded, found
			}
		}
		texts = append(texts, line.Text)
	}
	c.years("Summary", texts, total, false)
	c.section("Summary", lines)
}

// totals are the years of experience a tailored CV is held to, the profile's
// and the uploaded CV's own, and the years since that upload.
type totals struct{ known, profile, fromCV, since float64 }

// years holds the lines of a section to the years of experience that are known,
// and says when the sources of those differ. In the headline and the summary a
// count is the candidate's, so either blocks. A role may count the years of
// somebody else, or of a part of the career: whose they are is the user's to
// tell, so there it is a warning.
func (c *Changes) years(title string, lines []string, total totals, role bool) {
	stated := false
	for _, line := range lines {
		stated = stated || len(yearsIn(line)) > 0
		if total.known <= 0 {
			continue
		}
		// One count of a line is enough to have the line read again.
		switch said := overstated(line, total.known); {
		case len(said) == 0:
		case role:
			c.Warnings = append(c.Warnings, fmt.Sprintf("%s: %q names %s of experience, and your profile or CV gives %s. Check whose they are.", title, line, count(said[0].count), count(total.known)))
		default:
			c.Blockers = append(c.Blockers, fmt.Sprintf("%s, %q: it states %s of experience, and your profile or CV gives %s.", title, line, count(said[0].count), count(total.known)))
		}
	}
	if stated && contradict(total.profile, total.fromCV, total.since) {
		told := &c.Blockers
		if role {
			told = &c.Warnings
		}
		*told = append(*told, fmt.Sprintf("%s: your profile gives %s of experience, and your CV %s.", title, count(total.profile), count(total.fromCV)))
	}
}

func count(years float64) string {
	if years == 1 {
		return "1 year"
	}
	return strconv.FormatFloat(years, 'f', -1, 64) + " years"
}

// skillYears is the "(7y)" a skill's label ends in.
var skillYears = regexp.MustCompile(`\s\(\d+y\)$`)

func skillLabels(p models.Profile) []string {
	var out []string
	for _, skill := range p.Skills {
		if strings.TrimSpace(skill.Name) != "" {
			out = append(out, models.Skill{Name: strings.TrimSpace(skill.Name), Years: skill.Years}.Label())
		}
	}
	return out
}

// skillName is the skill a label names, however it is written.
func skillName(label string) string {
	return technology.Canonical(normal(skillYears.ReplaceAllString(label, "")))
}

func (c *Changes) skills(proposed []string, own []Evidence, profile, fromCV, base models.Profile, since float64) {
	lines := compareLines(proposed, own, skillLabels(base), skillName)
	c.section("Skills", lines)
	// One skill may be listed twice, "Golang" beside "Go 2 years".
	yearsOf := func(skills []models.Skill) map[string]float64 {
		out := map[string]float64{}
		for _, skill := range skills {
			out[skillName(skill.Name)] = max(out[skillName(skill.Name)], skill.Years)
		}
		return out
	}
	inCV, inProfile := yearsOf(fromCV.Skills), yearsOf(profile.Skills)
	var left []string
	for _, line := range lines {
		if line.Kind == LineDropped {
			left = append(left, line.Text)
			continue
		}
		name := skillName(line.Text)
		if skillYears.MatchString(line.Text) && contradict(inProfile[name], inCV[name], since) {
			c.Blockers = append(c.Blockers, fmt.Sprintf("Skills: your profile gives %s of %s, and your CV %s.", count(inProfile[name]), strings.TrimSpace(skillYears.ReplaceAllString(line.Text, "")), count(inCV[name])))
		}
	}
	if len(left) > 0 {
		c.Warnings = append(c.Warnings, "Skills left out: "+strings.Join(left, ", ")+".")
	}
}

// inTextOrder puts skills in the order the CV lists them. The parser sorts
// them, and a comparison of order needs the CV's own.
func inTextOrder(skills []models.Skill, text string) []models.Skill {
	lines := withoutPageFurniture(splitLines(text))
	section := groupSections(lines)["skills"]
	within, all := strings.ToLower(strings.Join(section, " ")), strings.ToLower(strings.Join(lines, " "))
	// The parser reads the entries in their order, so each is looked for behind
	// the one before: "SQL" is that entry, not a word of "SQL Server" or a note.
	// One the parser writes in its own way, "CI-CD" for "CI - CD", is not found
	// and keeps its place among the entries.
	type position struct{ at, entry int }
	listed, behind := map[string]position{}, 0
	for i, name := range categorisedSkills(section) {
		name = strings.ToLower(name)
		at := behind
		if found := wordAt(within[behind:], name); found >= 0 {
			at += found
			behind = at + len(name)
		}
		if _, seen := listed[name]; !seen {
			listed[name] = position{at, i}
		}
	}
	place := make(map[string]position, len(skills))
	for _, skill := range skills {
		name := strings.ToLower(skill.Name)
		if entry, ok := listed[name]; ok {
			place[skill.Name] = entry
			continue
		}
		at := wordAt(within, name)
		if at < 0 {
			if at = wordAt(all, name); at < 0 {
				at = len(all)
			}
			at += len(within)
		}
		place[skill.Name] = position{at, 0}
	}
	out := slices.Clone(skills)
	slices.SortStableFunc(out, func(a, b models.Skill) int {
		x, y := place[a.Name], place[b.Name]
		return cmp.Or(x.at-y.at, x.entry-y.entry)
	})
	return out
}

// wordAt finds name in text where no letter, digit or sign of a longer name
// stands beside it, or returns -1.
func wordAt(text, name string) int {
	part := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' || r == '#' }
	for from := 0; name != "" && from < len(text); {
		at := strings.Index(text[from:], name)
		if at < 0 {
			return -1
		}
		at += from
		before, _ := utf8.DecodeLastRuneInString(text[:at])
		behind, _ := utf8.DecodeRuneInString(text[at+len(name):])
		if !part(before) && !part(behind) {
			return at
		}
		from = at + len(name)
	}
	return -1
}

func (c *Changes) roles(proposed []TailoredRole, profile, fromCV, base []models.WorkExperience, total totals) {
	endAlone := map[job]bool{} // with the one date that such a role is written with
	for _, list := range [][]models.WorkExperience{fromCV, profile} {
		for _, role := range list {
			if yearOf(role.StartDate) == "" && yearOf(role.EndDate) != "" {
				endAlone[jobOf(role, claim(period(role)))] = true
			}
		}
	}
	asked := make([]models.WorkExperience, len(proposed))
	for i, role := range proposed {
		start, end, both := strings.Cut(role.Period, " - ")
		asked[i] = models.WorkExperience{Title: role.Title, Company: role.Company, StartDate: start, EndDate: end}
		if !both && endAlone[jobOf(asked[i], claim(start))] {
			asked[i].StartDate, asked[i].EndDate = "", start
		}
	}
	inCV, inProfile, inBase := matchRoles(asked, fromCV), matchRoles(asked, profile), matchRoles(asked, base)
	stands := inOrder(inBase)
	given := contractsIn(asked, fromCV, profile)
	for i, role := range proposed {
		title := roleTitle(asked[i])
		var cvRole, profileRole, baseRole *models.WorkExperience
		for _, x := range []struct {
			into *(*models.WorkExperience)
			from []models.WorkExperience
			at   int
		}{{&cvRole, fromCV, inCV[i]}, {&profileRole, profile, inProfile[i]}, {&baseRole, base, inBase[i]}} {
			if x.at >= 0 {
				*x.into = &x.from[x.at]
			}
		}
		var lines []LineChange
		for _, part := range []struct {
			text string
			of   func(models.WorkExperience) []string
		}{
			{role.Title, func(r models.WorkExperience) []string { return []string{r.Title} }},
			{role.Company, func(r models.WorkExperience) []string { return []string{r.Company} }},
			{role.Period, func(r models.WorkExperience) []string { return []string{period(r)} }},
			{role.Context, func(r models.WorkExperience) []string {
				context, _ := splitRole(r.Description)
				return []string{context}
			}},
		} {
			lines = append(lines, compareOne(part.text, part.of, cvRole, profileRole, baseRole)...)
		}
		bullets := func(r *models.WorkExperience) []string {
			if r == nil {
				return nil
			}
			_, out := splitRole(r.Description)
			return out
		}
		achievements := compareLines(role.Bullets, append(facts(bullets(cvRole), SourceCV), facts(bullets(profileRole), SourceProfile)...), bullets(baseRole), claim)
		dropped := 0
		for _, line := range achievements {
			if line.Kind == LineDropped {
				dropped++
			}
		}
		if dropped == 1 {
			c.Warnings = append(c.Warnings, title+": 1 line was left out.")
		} else if dropped > 1 {
			c.Warnings = append(c.Warnings, fmt.Sprintf("%s: %d lines were left out.", title, dropped))
		}
		lines = append(lines, achievements...)
		told := &c.Blockers
		for _, x := range []*models.WorkExperience{&asked[i], cvRole, profileRole} {
			if x == nil {
				continue
			}
			near, several := given.near(*x, yearOf(asked[i].StartDate))
			if !several {
				continue
			}
			told = &c.Warnings
			for _, texts := range near {
				for at, line := range lines {
					if found, ok := texts[claim(line.Text)]; ok && line.Kind == LineUnsupported {
						lines[at].Kind, lines[at].Evidence = LineMoved, []Evidence{found}
						c.Warnings = append(c.Warnings, fmt.Sprintf("%s: %q is given for another contract of the same title. Check that it belongs here.", title, line.Text))
					}
				}
			}
		}
		c.section(title, lines)
		c.years(title, append(sentences(role.Context), role.Bullets...), total, true)
		if section := &c.Sections[len(c.Sections)-1]; !stands[i] && inBase[i] >= 0 && section.Status == SectionUnchanged {
			section.Status = SectionReordered
		}
		if cvRole != nil && profileRole != nil {
			dates(told, title, *profileRole, *cvRole)
		}
	}
	for _, source := range []struct {
		roles []models.WorkExperience
		used  map[int]bool
		name  string
	}{{fromCV, matched(inCV), SourceCV}, {profile, matched(inProfile), SourceProfile}} {
		for i, role := range source.roles {
			if source.used[i] || roleTitle(role) == "" {
				continue
			}
			text := strings.TrimSpace(roleTitle(role) + " " + period(role))
			c.Sections = append(c.Sections, SectionChange{Title: roleTitle(role), Status: SectionLeftOut,
				Lines: []LineChange{{Kind: LineDropped, Text: text, Evidence: []Evidence{{source.name, text}}}}})
			c.Warnings = append(c.Warnings, "Experience left out: "+text+".")
		}
	}
}

// job is a title at an employer in the year it began.
type job struct{ title, employer, year string }

func jobOf(role models.WorkExperience, year string) job {
	return job{folded(role.Title), folded(role.Company), year}
}

// contracts is what the profile and the CV give for jobs that a list names more
// than once.
type contracts struct {
	repeated map[job]bool                // within the year, or in any year where the job has none
	undated  map[job]bool                // a list gives one of them without its year
	texts    map[job]map[string]Evidence // by year, "" for those without
	any      map[job]map[string]Evidence // of every year
}

func contractsIn(proposed, fromCV, profile []models.WorkExperience) contracts {
	c := contracts{map[job]bool{}, map[job]bool{}, map[job]map[string]Evidence{}, map[job]map[string]Evidence{}}
	for _, list := range [][]models.WorkExperience{proposed, fromCV, profile} {
		seen := map[job]bool{}
		for _, role := range list {
			whole, year := jobOf(role, ""), yearOf(role.StartDate)
			c.undated[whole] = c.undated[whole] || year == ""
			if seen[whole] {
				c.repeated[whole] = true
			}
			seen[whole] = true
			if year != "" {
				c.repeated[jobOf(role, year)] = c.repeated[jobOf(role, year)] || seen[jobOf(role, year)]
				seen[jobOf(role, year)] = true
			}
		}
	}
	at := func(in map[job]map[string]Evidence, key job) map[string]Evidence {
		if in[key] == nil {
			in[key] = map[string]Evidence{}
		}
		return in[key]
	}
	for _, x := range []struct {
		roles  []models.WorkExperience
		source string
	}{{fromCV, SourceCV}, {profile, SourceProfile}} {
		for _, role := range x.roles {
			if whole := jobOf(role, ""); c.repeated[whole] {
				ofYear, ofAny := at(c.texts, jobOf(role, yearOf(role.StartDate))), at(c.any, whole)
				context, bullets := splitRole(role.Description)
				for _, text := range append(bullets, context, period(role), role.Title, role.Company) {
					said := claim(text)
					for _, texts := range []map[string]Evidence{ofYear, ofAny} {
						if _, ok := texts[said]; !ok {
							texts[said] = Evidence{x.source, text}
						}
					}
				}
			}
		}
	}
	return c
}

// near is what is given for the contracts that a role of a year can be, and
// whether there are several. Which one it is can then stay a guess, so no
// difference between them is certain enough to block.
func (c contracts) near(role models.WorkExperience, year string) ([]map[string]Evidence, bool) {
	whole, dated := jobOf(role, ""), jobOf(role, year)
	switch {
	case whole.title == "" && whole.employer == "":
		return nil, false
	case year == "":
		return []map[string]Evidence{c.any[whole]}, c.repeated[whole]
	case c.undated[whole]:
		return []map[string]Evidence{c.texts[dated], c.texts[whole]}, c.repeated[whole]
	}
	return []map[string]Evidence{c.texts[dated]}, c.repeated[dated]
}

func roleTitle(role models.WorkExperience) string {
	return strings.Trim(strings.TrimSpace(role.Title)+" — "+strings.TrimSpace(role.Company), " —")
}

// compareOne is compareLines for a role's single values, where the CV's value
// is what the proposal's replaced and not a line left out.
func compareOne(text string, of func(models.WorkExperience) []string, cvRole, profileRole, baseRole *models.WorkExperience) []LineChange {
	var own []Evidence
	var base []string
	if cvRole != nil {
		own = facts(of(*cvRole), SourceCV)
	}
	if profileRole != nil {
		own = append(own, facts(of(*profileRole), SourceProfile)...)
	}
	if baseRole != nil {
		base = of(*baseRole)
	}
	lines := compareLines([]string{text}, own, base, claim)
	if strings.TrimSpace(text) == "" {
		return lines
	}
	if len(base) == 1 && strings.TrimSpace(base[0]) != "" && lines[0].Kind == LineAdded {
		lines[0].Kind, lines[0].Before = LineReworded, strings.TrimSpace(base[0])
	}
	return lines[:1]
}

// yearPattern finds the year in every date the parser takes, "Jan2020" too.
var yearPattern = regexp.MustCompile(`(?:^|\D)(\d{4})(?:\D|$)`)

func yearOf(date string) string {
	if match := yearPattern.FindStringSubmatch(date); match != nil {
		return match[1]
	}
	return ""
}

var (
	namedMonth  = regexp.MustCompile(`(?i)\b(` + monthNames + `)`)
	numberMonth = regexp.MustCompile(`\b(0?[1-9]|1[0-2])[/.-](?:19|20)\d{2}\b|\b(?:19|20)\d{2}[/.-](0[1-9]|1[0-2])\b`)
)

// monthOf is the month a date names, "" when it names none that is read.
func monthOf(date string) string {
	if match := namedMonth.FindStringSubmatch(date); match != nil {
		at := strings.Index(strings.ToLower(monthNames), strings.ToLower(match[1])) / len("jan|")
		return strconv.Itoa(at + 1)
	}
	if match := numberMonth.FindStringSubmatch(date); match != nil {
		return strings.TrimPrefix(match[1]+match[2], "0")
	}
	return ""
}

// differ reports two dates that cannot be one. What either leaves out settles
// nothing.
func differ(a, b string) bool {
	year, other := yearOf(a), yearOf(b)
	month, otherMonth := monthOf(a), monthOf(b)
	return year != "" && other != "" && (year != other || month != "" && otherMonth != "" && month != otherMonth)
}

// over reports a date that has passed: its month, or its year where it names no
// month, is before the present one.
func over(date string) bool {
	year, _ := strconv.Atoi(yearOf(date))
	month, _ := strconv.Atoi(monthOf(date))
	now := time.Now()
	return year > 0 && (year < now.Year() || year == now.Year() && month > 0 && month < int(now.Month()))
}

// dates tells of a role whose dates the profile and the CV give differently. A
// CV that calls the role current was only written before it ended; a role that
// was over when the CV was written is not current.
func dates(told *[]string, title string, profile, fromCV models.WorkExperience) {
	end := !profile.Current && !fromCV.Current && differ(profile.EndDate, fromCV.EndDate) || profile.Current && !fromCV.Current && over(fromCV.EndDate)
	if differ(profile.StartDate, fromCV.StartDate) || end {
		*told = append(*told, fmt.Sprintf("%s: your profile gives the dates %s, and your CV %s.", title, period(profile), period(fromCV)))
	}
}

// matchRoles pairs each role with the one in others that is the same job, or
// -1: by title, employer and dates with their months, then where the dates share
// the first year and do not say otherwise, then with the first month or year
// alone, then by title and employer, then by employer and the same months, then
// by employer and years where the months do not say otherwise. An employer alone
// is not enough: people hold several jobs at one, even within one year. Where
// dates only do not say otherwise, as many roles are paired as fit: one that
// fits two jobs leaves the job that is all another role can be.
func matchRoles(roles, others []models.WorkExperience) []int {
	out, taken := make([]int, len(roles)), make([]bool, len(others))
	for i := range out {
		out[i] = -1
	}
	type parts struct{ title, employer, start, startMonth, end, endMonth string }
	read := func(list []models.WorkExperience) []parts {
		read := make([]parts, len(list))
		for i, role := range list {
			read[i] = parts{folded(role.Title), folded(role.Company), yearOf(role.StartDate), monthOf(role.StartDate),
				yearOf(role.EndDate), monthOf(role.EndDate)}
			if role.Current || isPresent(role.EndDate) {
				read[i].end, read[i].endMonth = "now", ""
			}
		}
		return read
	}
	mine, theirs := read(roles), read(others)
	holds := map[int]int{} // pairs by the same months, which may be none, so not settled yet
	for step, by := range []func(parts) (parts, bool){
		func(p parts) (parts, bool) { return p, p.startMonth != "" && (p.endMonth != "" || p.end == "now") },
		func(p parts) (parts, bool) {
			return parts{title: p.title, employer: p.employer, start: p.start, startMonth: p.startMonth}, p.startMonth != ""
		},
		func(p parts) (parts, bool) { return parts{title: p.title, employer: p.employer, start: p.start}, true },
		func(p parts) (parts, bool) { return parts{title: p.title, employer: p.employer}, true },
		func(p parts) (parts, bool) {
			p.title = ""
			return p, p.employer != "" && p.start != "" && p.end != "" && (p.start != p.end || p.startMonth != "" && p.endMonth != "")
		},
	} {
		if step == 1 {
			one := func(p parts) parts { return parts{title: p.title, employer: p.employer, start: p.start} }
			left, free := map[parts][]int{}, map[parts][]int{}
			for i, p := range mine {
				if out[i] < 0 {
					left[one(p)] = append(left[one(p)], i)
				}
			}
			for j, p := range theirs {
				if !taken[j] {
					free[one(p)] = append(free[one(p)], j)
				}
			}
			dates := func(list []parts, of []int) []roleDates {
				named := make([]roleDates, len(of))
				for n, at := range of {
					named[n] = roleDates{list[at].startMonth, list[at].end, list[at].endMonth}
				}
				return named
			}
			for key, of := range left {
				for n, at := range pairDates(dates(mine, of), dates(theirs, free[key])) {
					if at >= 0 {
						out[of[n]], taken[free[key][at]] = free[key][at], true
					}
				}
			}
		}
		waiting := map[parts][]int{}
		for j, p := range theirs {
			if key, ok := by(p); ok && !taken[j] {
				waiting[key] = append(waiting[key], j)
			}
		}
		for i, p := range mine {
			key, ok := by(p)
			if next := waiting[key]; ok && out[i] < 0 && len(next) > 0 {
				out[i], taken[next[0]], waiting[key] = next[0], true, next[1:]
				if step == 4 {
					holds[next[0]] = i
				}
			}
		}
	}
	// A month that either leaves out settles nothing. The roles that name the
	// most months choose first. Two jobs may fit into one year.
	type span struct{ employer, start, end string }
	fits := func(a, b string) bool { return a == "" || b == "" || a == b }
	open := map[span][]int{}
	for j, p := range theirs {
		_, held := holds[j]
		if p.employer != "" && p.start != "" && p.end != "" && p.start != p.end && (held || !taken[j]) {
			key := span{p.employer, p.start, p.end}
			open[key] = append(open[key], j)
		}
	}
	seen := map[int]bool{}
	var place func(i int) bool
	place = func(i int) bool {
		var held []int
		for _, j := range open[span{mine[i].employer, mine[i].start, mine[i].end}] {
			if seen[j] || !fits(mine[i].startMonth, theirs[j].startMonth) || !fits(mine[i].endMonth, theirs[j].endMonth) {
				continue
			}
			if _, ok := holds[j]; !ok {
				out[i], holds[j] = j, i
				return true
			}
			held = append(held, j)
		}
		for _, j := range held {
			if seen[j] {
				continue
			}
			seen[j] = true
			if place(holds[j]) {
				out[i], holds[j] = j, i
				return true
			}
		}
		return false
	}
	for named := 2; named >= 0 && len(open) > 0; named-- {
		for i, p := range mine {
			if out[i] < 0 && min(len(p.startMonth), 1)+min(len(p.endMonth), 1) == named && place(i) {
				clear(seen) // what a failed search saw leads nowhere later either
			}
		}
	}
	return out
}

// roleDates is what a role's dates name beside its first year.
type roleDates struct{ startMonth, end, endMonth string }

// agree counts what both name alike, or is -1 where they say otherwise.
func (d roleDates) agree(other roleDates) int {
	alike := 0
	for _, x := range [][2]string{{d.startMonth, other.startMonth}, {d.end, other.end}, {d.endMonth, other.endMonth}} {
		if x[0] == "" || x[1] == "" {
			continue
		}
		if x[0] != x[1] {
			return -1
		}
		alike++
	}
	return alike
}

// pairDates pairs as many of roles as fit with others, those that name the most
// alike first: the place in others of each, or -1. Dates given many times are
// looked at once.
func pairDates(roles, others []roleDates) []int {
	out := make([]int, len(roles))
	free, held := map[roleDates][]int{}, map[roleDates]map[roleDates][]int{}
	var asked, offered []roleDates
	known := map[roleDates]bool{}
	for i, d := range roles {
		out[i] = -1
		if !known[d] {
			known[d], asked = true, append(asked, d)
		}
	}
	for j, d := range others {
		if free[d] == nil {
			offered, held[d] = append(offered, d), map[roleDates][]int{}
		}
		free[d] = append(free[d], j)
	}
	seen := map[roleDates]bool{}
	var place func(i, least int) bool
	place = func(i, least int) bool {
		for _, d := range offered {
			if !seen[d] && len(free[d]) > 0 && roles[i].agree(d) >= least {
				out[i], free[d] = free[d][0], free[d][1:]
				held[d][roles[i]] = append(held[d][roles[i]], i)
				return true
			}
		}
		for _, d := range offered {
			if seen[d] || roles[i].agree(d) < least {
				continue
			}
			seen[d] = true
			for _, own := range asked {
				holders := held[d][own]
				if len(holders) == 0 {
					continue
				}
				last := holders[len(holders)-1]
				if at := out[last]; place(last, least) {
					held[d][own] = holders[:len(holders)-1]
					out[i], held[d][roles[i]] = at, append(held[d][roles[i]], i)
					return true
				}
			}
		}
		return false
	}
	for least := 3; least >= 0; least-- {
		clear(seen)
		for i := range roles {
			if out[i] < 0 && place(i, least) {
				clear(seen) // what a failed search saw leads nowhere later either
			}
		}
	}
	return out
}

// matched is the roles of the other list that matchRoles paired.
func matched(pairs []int) map[int]bool {
	out := make(map[int]bool, len(pairs))
	for _, at := range pairs {
		out[at] = true
	}
	return out
}
