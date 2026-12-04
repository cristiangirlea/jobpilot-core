package matching

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/technology"
)

// scoreExtractedSkills scores, out of 30, the share of a posting's asks the
// profile holds: required entries weigh two, nice-to-have and the team's stack
// one, the same weight the rules give any technology a posting names.
func scoreExtractedSkills(profile []models.Skill, x models.Extraction) (int, []string, []string) {
	matched, missing := []string{}, []string{}
	heldWeight, totalWeight := 0, 0
	split := splitLists(x)
	for _, group := range []struct {
		entries  []models.ExtractedSkills
		weight   int
		required bool
	}{
		{x.Required, 2, true},
		{x.NiceToHave, 1, false},
		{x.Stack, 1, false},
	} {
		for _, entry := range group.entries {
			options := make([]postingOption, 0, len(entry.Skills))
			for _, option := range entry.Skills {
				// A quote is cut from a sentence, so its first word does not open one.
				if containsPhrase(entry.Quote, option) && mentionsTechnology(option, "and "+entry.Quote) {
					options = append(options, readOption(option))
				}
			}
			if onlyPractices(options) {
				continue
			}
			held := false
			for _, skill := range profile {
				name := strings.TrimSpace(skill.Name)
				for _, option := range options {
					if option.sameSkill(name) {
						matched = appendUnique(matched, name)
						held = true
						break
					}
				}
			}
			// A general ask ("cloud providers such as AWS") is met by any
			// technology the posting gives as its example.
			examples := false
			if !namesTechnology(options) {
				if terms := exampleTechnologies(exampleTail(entry.Quote, options), split[quoteKey(entry.Quote)]); len(terms) > 0 {
					examples = true
					for _, skill := range profile {
						if name := strings.TrimSpace(skill.Name); name != "" && terms[technology.Canonical(name)] {
							matched = appendUnique(matched, name)
							held = true
						}
					}
				}
			}
			// Like the rules, the share counts technologies and the profile's own
			// skills; any other requirement is listed but cannot lower the score.
			if held || examples || namesTechnology(options) {
				totalWeight += group.weight
			}
			if held {
				heldWeight += group.weight
			} else if group.required {
				names := make([]string, len(options))
				for i, option := range options {
					names[i] = option.skill
				}
				missing = appendUnique(missing, strings.Join(names, " or "))
			}
		}
	}
	if totalWeight == 0 {
		return 15, matched, missing
	}
	sort.Strings(matched)
	sort.Strings(missing)
	return int(math.Round(30 * float64(heldWeight) / float64(totalWeight))), matched, missing
}

// postingOption is one alternative of an extracted entry with what matching
// reads from it. Every profile skill is compared with it, so its technologies
// are read once here, not once per profile skill.
type postingOption struct {
	skill    string
	key      string
	mentions map[string]int
	words    map[string]bool
	text     string
}

func readOption(skill string) postingOption {
	return postingOption{skill, technology.Canonical(skill), technology.Mentions(skill), words(skill), phraseText(skill)}
}

func onlyPractices(options []postingOption) bool {
	for _, option := range options {
		if !technology.IsPractice(option.key) {
			return false
		}
	}
	return true
}

// namesTechnology reports whether an option names a vocabulary technology
// that is not a way of working.
func namesTechnology(options []postingOption) bool {
	for _, option := range options {
		if technology.Name(option.key) != "" && !technology.IsPractice(option.key) {
			return true
		}
		for term := range option.mentions {
			if !technology.IsPractice(term) {
				return true
			}
		}
	}
	return false
}

// mentionsTechnology reports whether texts can name skill: a technology that
// is also an everyday word only where the vocabulary finds it, any other
// skill always. Each text is read on its own.
func mentionsTechnology(skill string, texts ...string) bool {
	key := technology.Canonical(skill)
	if !technology.HasEverydayUses(key) {
		return true
	}
	_, ok := technology.Mentions(texts...)[key]
	return ok
}

func (o postingOption) sameSkill(profileName string) bool {
	if strings.TrimSpace(profileName) == "" {
		return false
	}
	key := technology.Canonical(profileName)
	if technology.IsPractice(key) {
		return false
	}
	if key == o.key {
		return true
	}
	if _, ok := o.mentions[key]; ok {
		return true
	}
	if technology.HasEverydayUses(key) {
		return false
	}
	return namesPhrase(profileName, o.words, o.text)
}

func scoreExtractedSeniority(wants []string, level string) int {
	found, ok := seniority[level]
	return seniorityPoints(wants, found, ok && level != "unspecified")
}

const (
	extractedEligibilityPrefix       = "Posting requires eligibility: "
	extractedWorkAuthorizationPrefix = "Posting states work authorization or sponsorship: "
)

func addExtractedWarnings(e *models.Evaluation, p models.Profile, x models.Extraction) {
	if x.MinYears != nil && p.YearsExperience > 0 && float64(*x.MinYears) > p.YearsExperience {
		unit := "years"
		if *x.MinYears == 1 {
			unit = "year"
		}
		years := strconv.FormatFloat(p.YearsExperience, 'f', -1, 64)
		e.Warnings = appendUnique(e.Warnings, fmt.Sprintf("Posting asks for %d %s of experience; the profile lists %s", *x.MinYears, unit, years))
	}
	if len(x.Constraints) == 0 {
		return
	}
	listed, _ := profileLanguages(p.Languages)
	for _, constraint := range x.Constraints {
		if !constraint.Hard {
			continue
		}
		quoted := `"` + constraint.Quote + `"`
		switch constraint.Kind {
		case "citizenship", "clearance", "work_authorization":
			if hasEligibilityWarning(e.Warnings, constraint.Quote) {
				continue
			}
			prefix := extractedEligibilityPrefix
			if constraint.Kind == "work_authorization" {
				prefix = extractedWorkAuthorizationPrefix
			}
			e.Warnings = appendUnique(e.Warnings, prefix+quoted)
		case "language":
			addExtractedLanguageWarnings(e, listed, constraint, quoted)
		default:
			addExtractedCondition(e, constraint.Kind, quoted)
		}
	}
}

func hasEligibilityWarning(warnings []string, quote string) bool {
	quote = strings.Join(strings.Fields(quote), " ")
	for _, warning := range warnings {
		if !strings.HasPrefix(warning, extractedEligibilityPrefix) && !strings.HasPrefix(warning, extractedWorkAuthorizationPrefix) {
			continue
		}
		first, last := strings.IndexByte(warning, '"'), strings.LastIndexByte(warning, '"')
		if first < 0 || last <= first {
			continue
		}
		existing := strings.Join(strings.Fields(warning[first+1:last]), " ")
		if strings.Contains(existing, quote) {
			return true
		}
	}
	return false
}

func addExtractedLanguageWarnings(e *models.Evaluation, listed map[*languagePattern]profileLanguage, constraint models.ExtractedConstraint, quoted string) {
	hits := findLanguages(constraint.Value, false)
	if len(hits) == 0 {
		addExtractedCondition(e, constraint.Kind, quoted)
		return
	}
	if len(listed) == 0 {
		return
	}
	alternative := requirementAlternative.MatchString(constraint.Value)
	anyListed := false
	for _, hit := range hits {
		anyListed = anyListed || listed[hit.pattern].listed
	}
	seen := make(map[*languagePattern]bool)
	for _, hit := range hits {
		if seen[hit.pattern] {
			continue
		}
		seen[hit.pattern] = true
		language := listed[hit.pattern]
		required := languageLevel(languageContext(constraint.Value, hit.start, hit.end))
		if language.listed && (language.level == 0 || language.level >= required) {
			continue
		}
		if alternative && anyListed {
			continue
		}
		prefix := "Posting requires " + hit.pattern.name + " beyond"
		if !hasWarningPrefix(e.Warnings, prefix) {
			e.Warnings = append(e.Warnings, prefix+" the listed profile languages or level: "+quoted)
		}
	}
}

func hasWarningPrefix(warnings []string, prefix string) bool {
	for _, warning := range warnings {
		if strings.HasPrefix(warning, prefix) {
			return true
		}
	}
	return false
}

func addExtractedCondition(e *models.Evaluation, kind, quoted string) {
	e.Warnings = appendUnique(e.Warnings, "Posting states a condition ("+strings.ReplaceAll(kind, "_", " ")+"): "+quoted)
}

// splitLists maps each quote to the technologies its entries name: entries
// that share a quote are one list the model split into entries.
func splitLists(x models.Extraction) map[string]map[string]bool {
	lists := map[string]map[string]bool{}
	for _, entries := range [][]models.ExtractedSkills{x.Required, x.NiceToHave, x.Stack} {
		for _, entry := range entries {
			key := quoteKey(entry.Quote)
			if lists[key] == nil {
				lists[key] = map[string]bool{}
			}
			for _, option := range entry.Skills {
				lists[key][technology.Canonical(option)] = true
				for term := range technology.Mentions(option) {
					lists[key][term] = true
				}
			}
		}
	}
	return lists
}

func quoteKey(quote string) string { return strings.Join(strings.Fields(quote), " ") }

// exampleTechnologies lists the vocabulary technologies tail names. It names
// none when another entry with the same quote names one of them: the model
// split that list into entries, so its items are asks, not examples.
func exampleTechnologies(tail string, own map[string]bool) map[string]bool {
	terms := map[string]bool{}
	for term := range technology.Mentions(tail) {
		if technology.Name(term) == "" || technology.IsPractice(term) {
			continue
		}
		if own[term] {
			return nil
		}
		terms[term] = true
	}
	return terms
}

var exampleMarkers = []string{"such as", "e.g.", "for example", "for instance", "including", "like", "("}

// exampleTail is the part of quote that gives examples of the entry's own
// words: from the first marker after them to the end of the clause or of the
// parentheses it is in.
func exampleTail(quote string, options []postingOption) string {
	lower := asciiLower(quote)
	type span struct{ start, end int }
	var spans []span
	eachWord(lower, func(start, end int) { spans = append(spans, span{start, end}) })
	// The entry's words end where the last of its options does, read word by
	// word as containsPhrase reads them.
	start := -1
	for _, option := range options {
		phrase := splitWords(strings.ToLower(option.skill))
		if len(phrase) == 0 {
			continue
		}
	next:
		for i := 0; i+len(phrase) <= len(spans); i++ {
			for j, w := range phrase {
				if strings.ToLower(lower[spans[i+j].start:spans[i+j].end]) != w {
					continue next
				}
			}
			start = max(start, spans[i+len(phrase)-1].end)
			break
		}
	}
	if start < 0 {
		return ""
	}
	at, end := -1, -1
	for _, marker := range exampleMarkers {
		for from := start; from < len(lower); {
			i := strings.Index(lower[from:], marker)
			if i < 0 {
				break
			}
			i += from
			after := i + len(marker)
			if marker == "(" || (i == 0 || !isLetter(lower[i-1])) && (after >= len(lower) || !isLetter(lower[after])) {
				if at < 0 || i < at {
					at, end = i, after
				}
				break
			}
			from = after
		}
	}
	if at < 0 {
		return ""
	}
	// Examples of a later item in a list are not examples of this one.
	gap := strings.TrimRight(lower[start:at], ", ")
	if strings.ContainsAny(gap, ",;\n") || slices.Contains(splitWords(gap), "and") || slices.Contains(splitWords(gap), "or") {
		return ""
	}
	return clause(quote[end:])
}

// clause cuts tail where its clause ends: a semicolon, a line break, a full
// stop that ends a sentence, or a closing parenthesis it did not open.
func clause(tail string) string {
	depth := 0
	for i := 0; i < len(tail); i++ {
		switch tail[i] {
		case ';', '\n':
			return tail[:i]
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return tail[:i]
			}
			depth--
		case '.':
			ends := i+1 == len(tail) || tail[i+1] == ' ' || tail[i+1] == '\n' || tail[i+1] == '\t'
			abbreviation := i >= 3 && (asciiLower(tail[i-3:i]) == "e.g" || asciiLower(tail[i-3:i]) == "i.e")
			if ends && !abbreviation {
				return tail[:i]
			}
		}
	}
	return tail
}

// asciiLower lowers ASCII letters only, so offsets stay valid in the original.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' }
