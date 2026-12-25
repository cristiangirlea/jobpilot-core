package cv

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"jobpilot/core/api/internal/models"
)

// Where a line of a tailored CV comes from.
const (
	SourceCV      = "cv"
	SourceProfile = "profile"
)

// Evidence is a text of the candidate's own that a line rests on, and where it
// stands.
type Evidence struct {
	Source string `json:"source"`
	Text   string `json:"text"`
}

// evidence is what a summary may state: the candidate's own sentences and
// bullets, and the title, years and skills that hold for them as a whole.
type evidence struct {
	lines  map[string]Evidence
	titles []Evidence
	years  []Evidence
	skills []Evidence
}

func newEvidence(profile, fromCV models.Profile) evidence {
	e := evidence{lines: map[string]Evidence{}}
	add := func(p models.Profile, source string) {
		lines := sentences(p.Summary)
		if title := strings.TrimSpace(p.CurrentTitle); title != "" {
			e.titles = append(e.titles, Evidence{source, title})
		}
		if years := p.YearsText(); years != "" {
			e.years = append(e.years, Evidence{source, years + " of experience"})
		}
		for _, skill := range p.Skills {
			if name := strings.TrimSpace(skill.Name); name != "" {
				e.skills = append(e.skills, Evidence{source, name})
			}
		}
		for _, role := range p.Experiences {
			context, bullets := splitRole(role.Description)
			lines = append(append(lines, sentences(context)...), bullets...)
		}
		for _, line := range lines {
			if key := claim(line); key != "" && e.lines[key].Text == "" {
				e.lines[key] = Evidence{source, line}
			}
		}
	}
	add(fromCV, SourceCV)
	add(profile, SourceProfile)
	for _, list := range [][]Evidence{e.titles, e.skills} {
		slices.SortStableFunc(list, func(a, b Evidence) int { return len(claim(b.Text)) - len(claim(a.Text)) })
	}
	return e
}

// backs finds what a sentence rests on. It must be one line of the
// candidate's, which may gain an "I" in front, or nothing but the title with
// the years or with skills. Rewording is never read: whether other words still
// say the same is not something to infer.
func (e evidence) backs(sentence string) ([]Evidence, bool) {
	said := claim(sentence)
	if line, ok := e.lines[said]; ok {
		return []Evidence{line}, true
	}
	if line, ok := e.lines[strings.TrimPrefix(said, "i ")]; ok {
		return []Evidence{line}, true
	}
	return e.identity(sentence)
}

var (
	identityStart = regexp.MustCompile(`^(?:i am )?(?:an? )?`)
	skillsStart   = regexp.MustCompile(`^(?:with experience in|experienced in|experienced with|skilled in) `)
	skillsBetween = regexp.MustCompile(`^(?:, and|,|and) `)
)

// identity reads the title with either the overall years or skills. Both at
// once would claim the years for the skills, and any other word a claim of its
// own: "I work at Oracle" is no skill.
func (e evidence) identity(sentence string) ([]Evidence, bool) {
	said := claim(sentence)
	for _, years := range e.years {
		if said == claim(years.Text) {
			return []Evidence{years}, true
		}
	}
	for _, title := range e.titles {
		rest, ok := after(said, claim(title.Text))
		if !ok {
			// "I am a", after a title that itself starts with "A" was looked for.
			rest, ok = after(strings.TrimPrefix(said, identityStart.FindString(said)), claim(title.Text))
		}
		if !ok {
			continue
		}
		if rest == "" {
			return []Evidence{title}, true
		}
		for _, years := range e.years {
			if rest == "with "+claim(years.Text) {
				return []Evidence{title, years}, true
			}
		}
		if start := skillsStart.FindString(rest); start != "" {
			if named, ok := e.listed(strings.TrimPrefix(rest, start)); ok {
				return append([]Evidence{title}, named...), true
			}
		}
	}
	return nil, false
}

// listed reads a text that is a list of the candidate's skills and no more. A
// comma or an "and" stands between two: "Azure DevOps" is a skill of its own,
// not Azure and DevOps.
func (e evidence) listed(rest string) ([]Evidence, bool) {
	var named []Evidence
	for {
		at := slices.IndexFunc(e.skills, func(skill Evidence) bool { _, ok := after(rest, claim(skill.Text)); return ok })
		if at < 0 {
			return nil, false
		}
		named = append(named, e.skills[at])
		if rest, _ = after(rest, claim(e.skills[at].Text)); rest == "" {
			return named, true
		}
		between := skillsBetween.FindString(rest)
		if between == "" {
			return nil, false
		}
		rest = rest[len(between):]
	}
}

// after is what follows the words start in text.
func after(text, start string) (string, bool) {
	rest, ok := strings.CutPrefix(text, start)
	if !ok || start == "" || rest != "" && rest[0] != ' ' {
		return "", false
	}
	return strings.TrimPrefix(rest, " "), true
}

// normal is a text as compared: one form for each character, typographic
// signs as their plain ones, and single spaces.
func normal(text string) string {
	return strings.Join(strings.Fields(norm.NFC.String(Clean(text))), " ")
}

// folded is a name as compared, a title or an employer: normal without case and
// without the marks that divide or quote.
func folded(text string) string {
	words := strings.Fields(strings.Map(func(r rune) rune {
		if strings.ContainsRune(`,;:!?"()[]|。！？，、；：`, r) {
			return ' '
		}
		return unicode.ToLower(r)
	}, normal(text)))
	words = slices.DeleteFunc(words, func(word string) bool { return strings.Trim(word, "-.") == "" })
	for i, word := range words {
		words[i] = strings.TrimRight(word, ".")
	}
	return strings.Join(words, " ")
}

// claimMarks sets the marks that divide a text apart from its words, and drops
// those that only quote.
var claimMarks = strings.NewReplacer(`"`, " ", "。", " ",
	",", " , ", ";", " ; ", ":", " : ", "?", " ? ", "|", " | ", "(", " ( ", ")", " ) ", "[", " [ ", "]", " ] ",
	"，", " , ", "、", " , ", "；", " ; ", "：", " : ", "？", " ? ")

// claim is what a line says, as compared: normal without case, quotes and the
// final stop or "!". Any other sign stays: "<100" and ">100" are not one claim, nor
// are "= 0" and "!= 0",
// "- 20%" and "20%", nor "Azure, DevOps" and "Azure DevOps".
func claim(text string) string {
	text = strings.TrimRight(strings.ToLower(normal(text)), `.!。！" `)
	words := strings.Fields(claimMarks.Replace(text))
	if len(words) > 1 && words[0] == "-" && !startsNumber(words[1]) {
		words = words[1:] // a bullet's
	}
	kept := words[:0]
	for _, word := range words {
		if word = strings.TrimRight(word, "."); word != "" {
			kept = append(kept, word)
		}
	}
	return strings.Join(kept, " ")
}

// startsNumber reports a word that a minus sign before it would change.
func startsNumber(word string) bool {
	return strings.IndexAny(strings.TrimLeft(word, "$€£."), "0123456789") == 0
}

// abbreviation is a word whose full stop ends no sentence.
var abbreviation = regexp.MustCompile(`(?i)(?:^|[\s(])(?:sr|jr|dr|mr|mrs|ms|prof|st|inc|ltd|corp|co|dept|approx|vs|no|e\.g|i\.e)\.$`)

// sentences splits prose at its sentence ends.
func sentences(text string) []string {
	var out []string
	text = normal(text)
	start := 0
	for i, r := range text {
		end := i + utf8.RuneLen(r)
		stop := strings.ContainsRune(".!?", r) && end < len(text) && text[end] == ' ' && !abbreviation.MatchString(text[start:end])
		if stop || strings.ContainsRune("。！？", r) || end == len(text) {
			if sentence := strings.TrimSpace(text[start:end]); strings.ContainsFunc(sentence, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
				out = append(out, sentence)
			}
			start = end
		}
	}
	return out
}

// statedYears finds a statement of years of experience, with its decimals. As
// for the parser, "12 years building ..." is one. Up to three words name what
// it is in, "Node.js" and "K8s" too, but no number: a second count is read by itself.
// The second group is all that follows the years.
var statedYears = regexp.MustCompile(`(?i)` + yearsNumber + `\s*\+?\s*(?:years?|yrs?)'?\s+((?:of\s+)?(?:\.?[\pL/+#-][\pL\d/+#-]*(?:\.[\pL\d]+)*,?\s+){0,3}?experience|` + impliedWork + `)\b`)

var (
	passedWord   = regexp.MustCompile(`(?i)^(?:ago|later|earlier|before|after|since)\b`)
	afterEffects = regexp.MustCompile(`(?i)^after effects\b`)
)

// timePassed reports that the words after a number of years make them say when
// something was, not how long it took.
func timePassed(words string) bool {
	return passedWord.MatchString(words) && !afterEffects.MatchString(words)
}

// years is a number of years as written: "5" may round, "5.0" does not.
type years struct {
	count float64
	whole bool
}

// yearsIn lists the years of experience a sentence states.
func yearsIn(sentence string) []years {
	var out []years
	sentence = normal(sentence)
	for _, match := range statedYears.FindAllStringSubmatch(sentence, -1) {
		if count, err := readYears(match[1]); err == nil && !timePassed(match[2]) {
			out = append(out, years{count, !strings.ContainsAny(match[1], ".,")})
		}
	}
	return out
}

// overstated lists the years a sentence states over the known ones. A whole
// number may be theirs as every document rounds them; a decimal says more.
func overstated(sentence string, known float64) []years {
	var out []years
	rounded, _ := models.Profile{YearsExperience: known}.Years()
	for _, said := range yearsIn(sentence) {
		if said.count > known && !(said.whole && said.count == float64(rounded)) {
			out = append(out, said)
		}
	}
	return out
}

// contradict reports whether the profile and the CV cannot both be right about
// a count of years: they differ by more than rounding and, where the profile's
// is the higher, by more than the years since the CV was stored.
func contradict(profile, fromCV, since float64) bool {
	return profile > 0 && fromCV > 0 && (profile > fromCV+since+1 || fromCV > profile+1)
}
