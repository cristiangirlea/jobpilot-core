package matching

import (
	"crypto/md5"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"jobpilot/core/api/internal/company"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/technology"
)

// splitWords returns the words of s, which callers lowercase first: runs of
// [a-z0-9+#.] and accented Latin letters, without trailing dots. ASCII is
// read by the byte, since every evaluation tokenises a whole job description.
// Other scripts separate words, so a name inside text written without spaces
// ("熟悉go和python") is still found.
func splitWords(s string) []string {
	var out []string
	eachWord(s, func(start, end int) { out = append(out, s[start:end]) })
	return out
}

// eachWord calls f with the byte span of each word of s, as splitWords reads
// them. A word's trailing dots are dropped, which are a sentence's full stop
// or an ellipsis: "aws." at the end of a sentence is the word "aws". Dots
// inside a word stay, as in "node.js", and so do leading ones, because ".NET"
// is a name and "net" is a word postings use for pay.
func eachWord(s string, f func(start, end int)) {
	word := func(start, end int) {
		for end > start && s[end-1] == '.' {
			end--
		}
		if end > start {
			f(start, end)
		}
	}
	start := -1
	for i := 0; i < len(s); {
		c, size := s[i], 1
		inWord := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '#' || c == '.'
		if c >= utf8.RuneSelf {
			var r rune
			r, size = utf8.DecodeRuneInString(s[i:])
			// A combining accent belongs to the letter before it; a variation
			// selector, also a nonspacing mark, belongs to an emoji.
			inWord = unicode.Is(unicode.Latin, r) || start >= 0 && unicode.Is(unicode.Mn, r) && !unicode.Is(unicode.Variation_Selector, r)
		}
		if inWord && start < 0 {
			start = i
		} else if !inWord && start >= 0 {
			word(start, i)
			start = -1
		}
		i += size
	}
	if start >= 0 {
		word(start, len(s))
	}
}

func Evaluate(profile models.Profile, blacklist []models.BlacklistEntry, filter *models.FilterPreset, job models.JobInput, now time.Time) models.Evaluation {
	return EvaluateWith(profile, blacklist, filter, job, nil, now)
}

func EvaluateWith(profile models.Profile, blacklist []models.BlacklistEntry, filter *models.FilterPreset, job models.JobInput, extraction *models.Extraction, now time.Time) models.Evaluation {
	e := models.Evaluation{Breakdown: map[string]int{}, RejectionReasons: []string{}, Warnings: []string{}, Reasons: []string{}, MatchedSkills: []string{}, MissingSkills: []string{}, RedFlags: []string{}, PostedAt: job.PostedAt, TextKey: fmt.Sprintf("%x", md5.Sum([]byte(job.Description)))}
	checkCompany(&e, profile, blacklist, job)
	if filter != nil {
		applyHardFilters(&e, *filter, job, now)
	}
	checkPostingGates(&e, profile, filter, job)
	if extraction != nil {
		addExtractedWarnings(&e, profile, *extraction)
	}

	title := scoreTitle(profile.DesiredTitles, job.Title)
	e.Breakdown["title_match"] = title
	extractedSkills := extraction != nil && (len(extraction.Required) > 0 || len(extraction.NiceToHave) > 0)
	var skill int
	var matched, missing []string
	if extractedSkills {
		skill, matched, missing = scoreExtractedSkills(profile.Skills, *extraction)
	} else {
		skill, matched, missing = scoreSkills(profile.Skills, requiredSkills(filter), job.Title, job.Description)
	}
	e.Breakdown["skill_match"], e.MatchedSkills, e.MissingSkills = skill, matched, missing
	wantedSeniorities := profile.Seniorities
	if len(wantedSeniorities) == 0 && profile.Seniority != "" {
		wantedSeniorities = []string{profile.Seniority}
	}
	if extraction != nil {
		e.Breakdown["seniority_match"] = scoreExtractedSeniority(wantedSeniorities, extraction.Seniority.Level)
	} else {
		e.Breakdown["seniority_match"] = scoreSeniority(wantedSeniorities, job.Title+" "+job.Description)
	}
	e.Breakdown["location_remote_match"] = scoreLocation(profile, job)
	e.Breakdown["salary_match"] = scoreSalary(profile, job)
	e.Breakdown["domain_industry_match"] = scoreIndustry(profile, job)
	e.Breakdown["freshness"] = scoreFreshness(job.PostedAt, now)
	for _, v := range e.Breakdown {
		e.Score += v
	}
	if e.Score > 100 {
		e.Score = 100
	}
	if title >= 18 {
		e.Reasons = append(e.Reasons, "The job title aligns with a desired role.")
	}
	if len(matched) > 0 {
		e.Reasons = append(e.Reasons, fmt.Sprintf("Matched %d profile skill(s): %s.", len(matched), strings.Join(matched, ", ")))
	}
	if e.Breakdown["location_remote_match"] >= 8 {
		e.Reasons = append(e.Reasons, "The location and work arrangement fit your preferences.")
	}
	if e.Breakdown["salary_match"] == 10 && job.SalaryMax > 0 {
		e.Reasons = append(e.Reasons, "The stated compensation meets your expectation.")
	}
	if len(e.Reasons) == 0 {
		e.Reasons = append(e.Reasons, "The role has limited explicit overlap with the profile.")
	}
	if len(e.MissingSkills) > 0 {
		// The rules can pick up skills mentioned in passing.
		prefix := "The job mentions skills your profile does not list: "
		if extractedSkills {
			prefix = "The job requires skills your profile does not list: "
		}
		e.RedFlags = append(e.RedFlags, prefix+strings.Join(e.MissingSkills, ", "))
	}
	if job.SalaryMin == 0 && job.SalaryMax == 0 {
		e.RedFlags = append(e.RedFlags, "No salary or rate was provided.")
	}
	if job.PostedAt == nil {
		e.RedFlags = append(e.RedFlags, "The posting date is unknown.")
	}
	e.Rejected = len(e.RejectionReasons) > 0
	return e
}

// knownCompany is a company the user never applies to: an employer of theirs,
// or one they excluded.
type knownCompany struct {
	name, domain, reason string
	aliases              []string
}

func knownCompanies(roles []models.WorkExperience, list []models.BlacklistEntry) []knownCompany {
	var out []knownCompany
	add := func(name, domain, reason string) {
		out = append(out, knownCompany{name, company.NormalizeDomain(domain), reason, company.Aliases(name)})
	}
	for _, x := range roles {
		reason := "previous employer"
		if x.Current {
			reason = "current employer"
		}
		add(x.Company, x.CompanyDomain, reason)
	}
	for _, x := range list {
		add(x.CompanyName, x.CompanyDomain, "company blacklist")
	}
	return out
}

// rejects is why a job at this company is refused, or "".
func (k knownCompany) rejects(aliases []string, domain string) string {
	if slices.ContainsFunc(k.aliases, func(n string) bool { return slices.Contains(aliases, n) }) {
		return "Company matches " + k.reason + ": " + k.name
	}
	if domain != "" && k.domain == domain {
		return "Company domain matches " + k.reason + ": " + k.domain
	}
	return ""
}

// CompanyRule returns the part of Evaluate that refuses a job for its company:
// the reasons, none when the company is neither an employer nor excluded.
func CompanyRule(roles []models.WorkExperience, list []models.BlacklistEntry) func(name, domain string) []string {
	known := knownCompanies(roles, list)
	return func(name, domain string) []string {
		var reasons []string
		aliases, domain := company.Aliases(name), company.NormalizeDomain(domain)
		for _, k := range known {
			if reason := k.rejects(aliases, domain); reason != "" {
				reasons = appendUnique(reasons, reason)
			}
		}
		return reasons
	}
}

func checkCompany(e *models.Evaluation, p models.Profile, list []models.BlacklistEntry, job models.JobInput) {
	targetAliases, domain := company.Aliases(job.Company), company.NormalizeDomain(job.CompanyDomain)
	for _, x := range knownCompanies(p.Experiences, list) {
		if reason := x.rejects(targetAliases, domain); reason != "" {
			e.RejectionReasons = appendUnique(e.RejectionReasons, reason)
			continue
		}
		for _, n := range x.aliases {
			for _, target := range targetAliases {
				if len(n) >= 4 && company.Similarity(n, target) >= .88 {
					e.Warnings = appendUnique(e.Warnings, "Company name is very similar to "+x.reason+": "+x.name)
				}
			}
		}
	}
}

func applyHardFilters(e *models.Evaluation, f models.FilterPreset, j models.JobInput, now time.Time) {
	title := strings.ToLower(j.Title)
	for _, x := range f.ExcludedTitleWords {
		if containsPhrase(title, x) {
			e.RejectionReasons = appendUnique(e.RejectionReasons, "Job title contains excluded words: "+x)
		}
	}
	if len(f.IncludedTitles) > 0 && !anyContains(title, f.IncludedTitles) && scoreTitle(f.IncludedTitles, j.Title) < 12 {
		e.RejectionReasons = appendUnique(e.RejectionReasons, "Job title does not match included titles")
	}
	if len(f.Locations) > 0 && !anyContains(strings.ToLower(j.Location), f.Locations) {
		if strings.TrimSpace(j.Location) == "" {
			e.Warnings = appendUnique(e.Warnings, "Location is not stated; verify it manually")
		} else if strings.EqualFold(strings.TrimSpace(j.RemoteType), "remote") && equalFoldAny("remote", f.RemoteTypes) {
			e.Warnings = appendUnique(e.Warnings, "The role is remote but its geographic eligibility does not match the allowed locations; verify it manually")
		} else {
			e.RejectionReasons = appendUnique(e.RejectionReasons, "Location is incompatible with the active filter")
		}
	}
	if len(f.RemoteTypes) > 0 && !equalFoldAny(j.RemoteType, f.RemoteTypes) {
		if strings.TrimSpace(j.RemoteType) == "" {
			e.Warnings = appendUnique(e.Warnings, "Remote policy is not stated; verify it manually")
		} else {
			e.RejectionReasons = appendUnique(e.RejectionReasons, "Remote policy is incompatible with the active filter")
		}
	}
	knownPay := j.SalaryMax
	if knownPay == 0 {
		knownPay = j.SalaryMin
	}
	if f.MinSalary > 0 && knownPay > 0 {
		if f.Currency != "" && j.Currency != "" && !strings.EqualFold(f.Currency, j.Currency) {
			e.Warnings = appendUnique(e.Warnings, "Compensation currency differs from the active filter; compare it manually")
		} else if knownPay < f.MinSalary {
			e.RejectionReasons = appendUnique(e.RejectionReasons, "Known salary is below the minimum")
		}
	}
	if len(f.EmploymentTypes) > 0 && !equalFoldAny(j.EmploymentType, f.EmploymentTypes) {
		if strings.TrimSpace(j.EmploymentType) == "" {
			e.Warnings = appendUnique(e.Warnings, "Employment type is not stated; verify it manually")
		} else {
			e.RejectionReasons = appendUnique(e.RejectionReasons, "Employment type is incompatible")
		}
	}
	if equalFoldAny(j.Industry, f.ExcludedIndustries) {
		e.RejectionReasons = appendUnique(e.RejectionReasons, "Industry is excluded")
	}
	fields := &postingFields{texts: [2]string{j.Title, j.Description}}
	if len(f.IncludedTechnologies) > 0 && !anyTechnology(fields, f.IncludedTechnologies) {
		e.RejectionReasons = appendUnique(e.RejectionReasons, "Job does not mention any required technology: "+strings.Join(f.IncludedTechnologies, ", "))
	}
	for _, technology := range f.ExcludedTechnologies {
		// Title and description are read apart, so no phrase starts in one and ends in the other.
		if fields.names(technology, containsPhrase) {
			e.RejectionReasons = appendUnique(e.RejectionReasons, "Job mentions an excluded technology: "+technology)
		}
	}
	if f.MaxAgeDays > 0 && j.PostedAt != nil && now.Sub(*j.PostedAt) > time.Duration(f.MaxAgeDays)*24*time.Hour {
		e.RejectionReasons = appendUnique(e.RejectionReasons, "Job is older than the allowed posting age")
	}
}

func scoreTitle(desired []string, title string) int {
	if len(desired) == 0 {
		return 12
	}
	best := 0.0
	for _, d := range desired {
		n, t := strings.ToLower(strings.TrimSpace(d)), strings.ToLower(title)
		if n == t {
			best = 1
			break
		}
		if containsPhrase(t, n) || containsPhrase(n, t) {
			best = math.Max(best, .85)
			continue
		}
		best = math.Max(best, jaccard(words(n), words(t)))
	}
	return int(math.Round(25 * best))
}

// scoreSkills scores, out of 30, how much of what a job asks for the profile
// holds. What it asks for is the vocabulary technologies it mentions, each
// weighted by how often, with any skill the filter lists or the profile holds
// that it names; ways of working such as agile are not counted. Only skills
// the profile or filter named used to count, so a technology the candidate
// lacks was never seen and nearly every job scored the full 30. A job that
// names nothing to go on scores a neutral 15. Matched skills keep the
// profile's own spelling, since generated text quotes them.
func scoreSkills(profile []models.Skill, required []string, title, description string) (int, []string, []string) {
	titleWords, descriptionWords := splitWords(strings.ToLower(title)), splitWords(strings.ToLower(description))
	jobWords := map[string]bool{}
	for _, word := range titleWords {
		jobWords[word] = true
	}
	for _, word := range descriptionWords {
		jobWords[word] = true
	}
	// Two spaces keep title and description apart, so no phrase is read across them.
	jobText := " " + strings.Join(titleWords, " ") + "  " + strings.Join(descriptionWords, " ") + " "
	held := map[string]string{}
	for _, s := range profile {
		if name := strings.TrimSpace(s.Name); name != "" {
			held[technology.Canonical(name)] = name
		}
	}
	type ask struct {
		name   string
		weight int
	}
	asked := map[string]ask{}
	for term, mentions := range technology.Mentions(title, description) {
		if !technology.IsPractice(term) {
			asked[term] = ask{technology.Name(term), mentions}
		}
	}
	// Skills outside the vocabulary count where the job names them: the
	// filter's, which say what matters to the user, and the profile's own.
	// A technology that is also an everyday word is asked for only where
	// the vocabulary finds it.
	named := append([]string(nil), required...)
	for _, name := range held {
		named = append(named, name)
	}
	for _, name := range named {
		name = strings.TrimSpace(name)
		key := technology.Canonical(name)
		if _, ok := asked[key]; ok || name == "" || technology.IsPractice(key) || technology.HasEverydayUses(key) || !namesPhrase(name, jobWords, jobText) {
			continue
		}
		asked[key] = ask{name, 1}
	}
	if len(asked) == 0 {
		return 15, []string{}, []string{}
	}
	// Empty rather than nil: a nil slice is stored and served as JSON null.
	matched, missing := []string{}, []string{}
	heldWeight, totalWeight := 0, 0
	for key, a := range asked {
		totalWeight += a.weight
		if own, ok := held[key]; ok {
			heldWeight += a.weight
			matched = append(matched, own)
		} else if a.name != "" {
			missing = append(missing, a.name)
		} else {
			missing = append(missing, key)
		}
	}
	sort.Strings(matched)
	sort.Strings(missing)
	return int(math.Round(30 * float64(heldWeight) / float64(totalWeight))), matched, missing
}

var seniority = map[string]int{"intern": 0, "junior": 1, "entry": 1, "mid": 2, "middle": 2, "senior": 3, "lead": 4, "staff": 4, "principal": 5, "manager": 4, "director": 5}

func scoreSeniority(wants []string, text string) int {
	// Tokenising a whole description is most of what an evaluation costs, so it
	// happens once here rather than once per seniority word.
	normalized := phraseText(text)
	found, ok := 0, false
	for token, level := range seniority {
		if strings.Contains(normalized, " "+token+" ") && (!ok || level > found) {
			found = level
			ok = true
		}
	}
	return seniorityPoints(wants, found, ok)
}

func seniorityPoints(wants []string, found int, ok bool) int {
	if !ok || len(wants) == 0 {
		return 10
	}
	best := 2
	for _, want := range wants {
		level, known := seniority[strings.ToLower(strings.TrimSpace(want))]
		if !known {
			continue
		}
		d := abs(level - found)
		if d == 0 {
			return 15
		}
		if d == 1 && best < 9 {
			best = 9
		}
	}
	return best
}
func scoreLocation(p models.Profile, j models.JobInput) int {
	if len(p.WorkPreference) == 0 {
		return 6
	}
	if equalFoldAny(j.RemoteType, p.WorkPreference) {
		return 10
	}
	if anyContains(strings.ToLower(j.Location), p.PreferredCountries) {
		return 7
	}
	return 1
}
func scoreSalary(p models.Profile, j models.JobInput) int {
	expected := p.SalaryExpectation
	if expected == 0 {
		expected = p.RateExpectation
	}
	if expected == 0 || (j.SalaryMin == 0 && j.SalaryMax == 0) {
		return 5
	}
	if p.Currency != "" && j.Currency != "" && !strings.EqualFold(p.Currency, j.Currency) {
		return 3
	}
	max := j.SalaryMax
	if max == 0 {
		max = j.SalaryMin
	}
	if max >= expected {
		return 10
	}
	if max >= expected*.9 {
		return 6
	}
	return 1
}
func scoreIndustry(p models.Profile, j models.JobInput) int {
	if len(p.IndustryPreferences) == 0 || j.Industry == "" {
		return 3
	}
	if equalFoldAny(j.Industry, p.IndustryPreferences) {
		return 5
	}
	return 0
}
func scoreFreshness(posted *time.Time, now time.Time) int {
	if posted == nil {
		return 2
	}
	days := now.Sub(*posted).Hours() / 24
	if days <= 7 {
		return 5
	}
	if days <= 30 {
		return 3
	}
	if days <= 60 {
		return 1
	}
	return 0
}
func requiredSkills(f *models.FilterPreset) []string {
	if f == nil {
		return nil
	}
	return f.RequiredSkills
}
func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, x := range splitWords(strings.ToLower(s)) {
		out[x] = true
	}
	return out
}

// namesPhrase reports whether a job names phrase: its words next to each other
// in text, the job's words joined by spaces. The word set is asked first, so
// a skill the job lacks costs no scan of the text.
func namesPhrase(phrase string, jobWords map[string]bool, text string) bool {
	parts := splitWords(strings.ToLower(phrase))
	if len(parts) == 0 {
		return false
	}
	for _, x := range parts {
		if !jobWords[x] {
			return false
		}
	}
	return len(parts) == 1 || strings.Contains(text, " "+strings.Join(parts, " ")+" ")
}
func jaccard(a, b map[string]bool) float64 {
	inter := 0
	union := map[string]bool{}
	for x := range a {
		union[x] = true
		if b[x] {
			inter++
		}
	}
	for x := range b {
		union[x] = true
	}
	if len(union) == 0 {
		return 0
	}
	return float64(inter) / float64(len(union))
}

// phraseText lowercases text and joins its words with single spaces, padded at
// both ends, so a whole phrase can be found with one strings.Contains.
func phraseText(text string) string {
	return " " + strings.Join(splitWords(strings.ToLower(text)), " ") + " "
}
func containsPhrase(text, phrase string) bool {
	phrase = strings.Join(splitWords(strings.ToLower(phrase)), " ")
	return phrase != "" && strings.Contains(phraseText(text), " "+phrase+" ")
}

// postingFields reads a posting's title and description apart, each through
// the vocabulary at most once.
type postingFields struct {
	texts  [2]string
	counts [2]map[string]int
}

// names reports whether one field names a technology: found by contains and
// read as the technology by the vocabulary in that same field, or, for a
// technology the vocabulary knows, counted there under any of its spellings
// ("Golang" for Go).
func (p *postingFields) names(technologyName string, contains func(string, string) bool) bool {
	key := technology.Canonical(technologyName)
	everyday, known := technology.HasEverydayUses(key), technology.Name(key) != ""
	for i, text := range p.texts {
		// The literal check as mentionsTechnology does it, from the same counts.
		if contains(text, technologyName) && (!everyday || p.counted(i, key)) {
			return true
		}
		if known && p.counted(i, key) {
			return true
		}
	}
	return false
}

func (p *postingFields) counted(i int, key string) bool {
	if p.counts[i] == nil {
		p.counts[i] = technology.Mentions(p.texts[i])
	}
	return p.counts[i][key] > 0
}

func anyTechnology(p *postingFields, list []string) bool {
	anyOne := func(text, x string) bool { return anyContains(text, []string{x}) }
	for _, x := range list {
		if p.names(x, anyOne) {
			return true
		}
	}
	return false
}
func anyContains(text string, list []string) bool {
	for _, x := range list {
		if containsPhrase(text, x) || strings.Contains(strings.ToLower(text), strings.ToLower(x)) {
			return true
		}
	}
	return false
}
func equalFoldAny(value string, list []string) bool {
	for _, x := range list {
		if strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(x)) {
			return true
		}
	}
	return false
}
func appendUnique(in []string, v string) []string {
	for _, x := range in {
		if x == v {
			return in
		}
	}
	return append(in, v)
}
func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
