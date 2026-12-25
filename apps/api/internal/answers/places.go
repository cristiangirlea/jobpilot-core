package answers

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Location-gated questions are extremely common on remote postings: "Are you
// currently located in Bangalore?", "Are you based in Germany, Spain, Sweden,
// Ireland or the UK?". Each one is answerable from a stored location, and each
// one otherwise blocks an application until a human clears it.
//
// The rule is deliberately asymmetric, because the two mistakes are not equally
// bad. Claiming to be somewhere the candidate is not would be a false statement
// to an employer; failing to answer merely costs a click. So:
//
//   - A place the candidate is in resolves to Yes.
//   - A specific place that is plainly not where the candidate lives resolves to
//     No. Being wrong there costs an application; claiming to live somewhere
//     they do not would be a false statement.
//   - A place this file does not know - "the Nordics", a city other than the
//     candidate's - is left unanswered, because it might well contain the
//     candidate.

// europeanUnion is used to answer region-scoped questions for EU residents.
var europeanUnion = map[string]bool{
	"austria": true, "belgium": true, "bulgaria": true, "croatia": true, "cyprus": true,
	"czechia": true, "czech republic": true, "denmark": true, "estonia": true, "finland": true,
	"france": true, "germany": true, "greece": true, "hungary": true, "ireland": true,
	"italy": true, "latvia": true, "lithuania": true, "luxembourg": true, "malta": true,
	"netherlands": true, "poland": true, "portugal": true, "romania": true, "slovakia": true,
	"slovenia": true, "spain": true, "sweden": true,
}

// europeNonEU covers the rest of geographic Europe, for questions phrased about
// Europe or EMEA rather than the EU.
var europeNonEU = map[string]bool{
	"united kingdom": true, "switzerland": true, "norway": true, "iceland": true,
	"serbia": true, "ukraine": true, "moldova": true, "albania": true, "bosnia and herzegovina": true,
	"north macedonia": true, "montenegro": true, "turkey": true, "georgia": true, "armenia": true,
}

// knownCountries is the set this file is willing to reason about. A place
// outside it yields no answer rather than a guess.
var knownCountries = buildKnownCountries()

func buildKnownCountries() map[string]bool {
	out := map[string]bool{}
	for country := range europeanUnion {
		out[country] = true
	}
	for country := range europeNonEU {
		out[country] = true
	}
	for _, country := range []string{
		"united states", "canada", "mexico", "brazil", "argentina", "chile", "colombia",
		"india", "china", "japan", "singapore", "australia", "new zealand", "south korea",
		"israel", "united arab emirates", "south africa", "nigeria", "kenya", "egypt",
		"philippines", "indonesia", "vietnam", "thailand", "malaysia", "pakistan", "bangladesh",
	} {
		out[country] = true
	}
	return out
}

// regions maps a region name onto a test for whether a country lies in it.
var regions = map[string]func(country string) bool{
	"eu":             func(c string) bool { return europeanUnion[c] },
	"european union": func(c string) bool { return europeanUnion[c] },
	"eea":            func(c string) bool { return europeanUnion[c] || c == "norway" || c == "iceland" },
	"europe":         func(c string) bool { return europeanUnion[c] || europeNonEU[c] },
	"emea":           func(c string) bool { return europeanUnion[c] || europeNonEU[c] },
	"north america":  func(c string) bool { return c == "united states" || c == "canada" || c == "mexico" },
	"americas":       func(c string) bool { return northOrSouthAmerica(c) },
	"apac":           func(c string) bool { return asiaPacific(c) },
	"asia":           func(c string) bool { return asiaPacific(c) },
}

func northOrSouthAmerica(country string) bool {
	switch country {
	case "united states", "canada", "mexico", "brazil", "argentina", "chile", "colombia":
		return true
	}
	return false
}

func asiaPacific(country string) bool {
	switch country {
	case "india", "china", "japan", "singapore", "australia", "new zealand", "south korea",
		"philippines", "indonesia", "vietnam", "thailand", "malaysia", "pakistan", "bangladesh":
		return true
	}
	return false
}

// locatedInStart begins a location gate, its spaces collapsed, whatever
// follows; locatedInPattern reads a whole one and captures the place list.
const locatedIn = `(?i)^(?:are you|do you) (?:currently )?(?:located|based|living|residing|reside|live) ?(?:in|from|out of)\b`

var (
	locatedInStart   = regexp.MustCompile(locatedIn)
	locatedInPattern = regexp.MustCompile(locatedIn + ` (.+)$`)
)

// alternativeSplitter breaks "Germany, Spain or the UK" into its alternatives.
var alternativeSplitter = regexp.MustCompile(`(?i)\s*(?:/|\bor\b)\s*`)

// LocationGate answers "are you in X?" from a stored location. The second
// return value reports whether an answer could be determined at all: only
// when two readings of the question give the same answer. One takes the
// places named one by one, the other reads the whole question as a list of
// alternatives. Either alone answers questions the other shows it should not.
func LocationGate(question, location string) (yes bool, ok bool) {
	question, location = englishGate(question, location)
	yes, ok = listedPlaces(question, location)
	if one, answered := anyPlace(question, location); !ok || !answered || one != yes {
		return false, false
	}
	return yes, true
}

// listedPlaces answers only a question that is a list of places and nothing
// else, each of them a place this file knows or one the candidate wrote as
// their own, and none of them open to two readings.
func listedPlaces(question, location string) (yes bool, ok bool) {
	alternatives, listed := placeList(question)
	city, country := SplitLocation(location)
	city, country = strings.ToLower(strings.TrimSpace(city)), strings.ToLower(strings.TrimSpace(country))
	if !listed || (city == "" && country == "") {
		return false, false
	}
	// written holds the location as the candidate wrote it, part by part.
	var written []string
	for _, part := range strings.Split(strings.ToLower(location), ",") {
		if part = strings.TrimSpace(part); part != "" {
			written = append(written, part)
		}
	}
	unsure := false
	for _, parts := range alternatives {
		// Countries and regions alone are a list to choose from. Beside any
		// other name each part narrows the others: "Paris, France".
		narrowing := false
		var count [3]int
		for _, place := range parts {
			_, isRegion := regions[place]
			narrowing = narrowing || !(isRegion || knownCountries[canonicalPlace(place)])
			count[standing(place, city, country, written)]++
		}
		switch {
		case narrowing && (count[placeUnsure] > 0 || count[placeOther] > 0):
			// A name this file does not know, or a city that matches beside
			// a country that does not, or may not.
			return false, false
		case narrowing, count[placeTheirs] > 0:
			yes = true
		case count[placeUnsure] > 0:
			unsure = true
		}
	}
	// A No needs every name to mean one place, and a country this file
	// knows: one it does not may be a listed country under another spelling,
	// or lie in a listed region.
	return yes, yes || (!unsure && knownCountries[country])
}

const (
	placeOther = iota
	placeUnsure
	placeTheirs
)

// canonicalPlace is the name this file knows a country by.
func canonicalPlace(place string) string {
	if alias, aliased := countryAliases[place]; aliased {
		return strings.ToLower(alias)
	}
	return place
}

// standing says whether a named place holds the candidate, may mean two
// places (unsure), or neither: a place elsewhere, or a name this file does
// not know, which is never a country or a region.
func standing(place, city, country string, written []string) int {
	canonical := canonicalPlace(place)
	test, isRegion := regions[place]
	own := place == city || slices.Contains(written, place)
	switch {
	case own && (knownCountries[canonical] || isRegion) && place != written[len(written)-1]:
		// A country's or a region's name, written as a place inside a country.
		return placeUnsure
	case own:
		return placeTheirs
	case sharedNames[place], partNames[place] && canonical == country:
		// It may mean a place the candidate is in, or one they are not.
		return placeUnsure
	case canonical == country:
		return placeTheirs
	case isRegion && test(country):
		return placeTheirs
	}
	return placeOther
}

// partNames name one part of the country their alias stands for.
var partNames = map[string]bool{"england": true, "scotland": true, "wales": true, "northern ireland": true}

// sharedNames are countries whose name is also a place inside another one.
var sharedNames = map[string]bool{"georgia": true}

// anyPlacePattern captures what follows "based in", wherever it stands, and
// anyPlaceSplitter takes it apart at every comma, slash, "or" and "and".
var (
	anyPlacePattern  = regexp.MustCompile(`(?i)(?:are you|do you)\s+(?:currently\s+)?(?:located|based|living|residing|reside|live|work(?:ing)?)\s*(?:in|from|out of)\s+(.+)`)
	anyPlaceSplitter = regexp.MustCompile(`(?i)\s*(?:,|/|\bor\b|\band\b)\s*`)
)

// anyPlace reads a location gate place by place, as it was read before the
// list reading: Yes when one of the places is the candidate's country, their
// city as the stored location splits, or a region their country lies in; No
// when every place is one elsewhere. Its steps and their order are kept as
// they were, lowercasing before trimming included: LocationGate answers
// nothing this reading does not.
func anyPlace(question, location string) (yes bool, ok bool) {
	match := anyPlacePattern.FindStringSubmatch(question)
	if len(match) != 2 {
		return false, false
	}
	city, country := SplitLocation(location)
	city, country = strings.ToLower(strings.TrimSpace(city)), strings.ToLower(strings.TrimSpace(country))
	if city == "" && country == "" {
		return false, false
	}

	places := anyPlaceSplitter.Split(strings.TrimRight(strings.TrimSpace(match[1]), "?. "), -1)
	recognised := 0
	for _, place := range places {
		place = normalizePlace(place)
		if place == "" {
			continue
		}
		if place == country || (city != "" && place == city) {
			return true, true
		}
		if canonical, aliased := countryAliases[place]; aliased && strings.ToLower(canonical) == country {
			return true, true
		}
		if test, isRegion := regions[place]; isRegion {
			if country != "" && test(country) {
				return true, true
			}
			recognised++
			continue
		}
		if knownCountries[place] {
			recognised++
			continue
		}
		if canonical, aliased := countryAliases[place]; aliased && knownCountries[strings.ToLower(canonical)] {
			recognised++
			continue
		}
		// An unrecognised grouping may still contain the candidate, so it stops
		// the question from being answered at all.
		if looksLikeGrouping(place) {
			return false, false
		}
		// An unrecognised specific place - a city, usually - is somewhere the
		// candidate is not, since it matched neither their city nor country.
		recognised++
	}
	if recognised > 0 && recognised == countPlaces(places) && (country != "" || city != "") {
		return false, true
	}
	return false, false
}

// groupingWords name collections of places this file has no membership test
// for. A question about one cannot be answered from a city and a country alone.
var groupingWords = []string{
	"nordic", "benelux", "dach", "balkan", "baltic", "iberia", "scandinavia",
	"middle east", "latam", "latin america", "oceania", "caribbean", "sub-saharan",
	"central europe", "western europe", "eastern europe", "southern europe", "northern europe",
	"southeast asia", "south asia", "east asia", "north africa", "anywhere", "worldwide",
	"global", "continent", "union", "commonwealth", "schengen",
}

func looksLikeGrouping(place string) bool {
	for _, word := range groupingWords {
		if strings.Contains(place, word) {
			return true
		}
	}
	return false
}

func countPlaces(places []string) int {
	count := 0
	for _, place := range places {
		if normalizePlace(place) != "" {
			count++
		}
	}
	return count
}

// normalizePlace is the place name anyPlace compares: lowercased first, then
// without the article, punctuation and trailing qualifier around it.
func normalizePlace(place string) string {
	place = strings.ToLower(strings.TrimSpace(place))
	place = strings.Trim(place, " .?!,:;()")
	place = strings.TrimPrefix(place, "the ")
	place = strings.TrimSpace(place)
	// Trailing qualifiers such as "region" or "area" add nothing.
	for _, suffix := range []string{" region", " area", " zone"} {
		place = strings.TrimSuffix(place, suffix)
	}
	return strings.TrimSpace(place)
}

// placeList returns the alternatives a location gate asks about, each with
// its comma-separated parts, and false unless the whole question, its spaces
// collapsed, is such a gate with a place in every part.
func placeList(question string) (alternatives [][]string, ok bool) {
	match := locatedInPattern.FindStringSubmatch(strings.Join(strings.Fields(question), " "))
	if len(match) != 2 {
		return nil, false
	}
	for _, alternative := range alternativeSplitter.Split(match[1], -1) {
		var parts []string
		for _, part := range strings.Split(alternative, ",") {
			place := strings.ToLower(trimPlace(part))
			if place == "" {
				// Something stood here, or was cut: the "OR" of "Portland, OR".
				return nil, false
			}
			parts = append(parts, place)
		}
		alternatives = append(alternatives, parts)
	}
	return alternatives, true
}

// plainDecision reports whether an option says yes or no and nothing more.
func plainDecision(option string) bool {
	_, ok := booleanGroupExact(strings.ToLower(strings.Trim(strings.TrimSpace(option), ".")))
	return ok
}

// trimPlace strips the articles and punctuation a question wraps around a
// place name: "the UK" and "the United States" both reduce to the bare name.
func trimPlace(place string) string {
	place = strings.Trim(strings.TrimSpace(place), " .?!,:;()")
	if len(place) > 4 && strings.EqualFold(place[:4], "the ") {
		place = place[4:]
	}
	place = strings.TrimSpace(place)
	// Trailing qualifiers such as "region" or "area" add nothing.
	for _, suffix := range []string{" region", " area", " zone"} {
		if cut := len(place) - len(suffix); cut > 0 && strings.EqualFold(place[cut:], suffix) {
			place = place[:cut]
		}
	}
	return strings.TrimSpace(place)
}

// An authorization or sponsorship question is answered from the profile only
// when the whole of it is one of a closed set of questions, written below as
// templates built from a few parts. A list of allowed words is no proof: a
// second question or a country code can be built from allowed words. Nothing
// may stand before, inside or after a template. A wording outside the set
// costs the user a click; a place or a second question this code failed to
// recognise would be a false statement to an employer.
const (
	// placePart is a place that names none: where the job is, or the candidate.
	placePart = `(?:here|in (?:the|this) (?:country|location)` +
		`|in the (?:country|location) (?:where|in which) (?:this|the) (?:job|role|position) is (?:based|located)` +
		`|in the country to which you are applying` +
		`|in your (?:current )?(?:country|location)|in your country of residence)`

	// timePart says when. "Now or in the future" is one time, not two questions.
	timePart = `(?:now|currently|in the future|now or in the future|now or in future|currently or in the future)`

	// Authorization, asked as a state or as a right.
	statePart = `(?:are you|will you be)(?: legally| currently| lawfully)? (?:authorized|authorised|eligible|permitted) to work` +
		`(?: legally| lawfully)?(?: full[ -]time)?(?: ` + placePart + `)?`
	rightPart = `do you(?: currently)? have (?:the )?(?:legal )?right to work(?: ` + placePart + `)?`

	// Sponsorship, asked as a need: for what, and to do what where.
	needPart = `(?:require|need)(?: visa| employment| work)? sponsorship` +
		`(?: for a visa| for an employment visa| for employment visa status| for a work visa)?` +
		`(?: (?:to work|to continue working|to remain) ` + placePart + `)?`
)

// provenTemplates are the whole questions that ask about authorization or
// sponsorship alone and name no place, in lowercase with single spaces. A
// sponsorship question says when once at most, before the need or after it.
var provenTemplates = []string{
	statePart,
	rightPart,
	`work authori[sz]ation(?: status)?`,
	`(?:will|do|would) you ` + timePart + ` ` + needPart,
	`(?:will|do|would) you ` + needPart + `(?: ` + timePart + `)?`,
}

var provenQuestion = regexp.MustCompile(`^(?:` + strings.Join(provenTemplates, `|`) + `)\??$`)

// namesNoPlace reports whether a question and its options are proven to ask
// about authorization or sponsorship alone and to name no place: the options
// say yes or no and nothing else, and the whole question is one template.
func namesNoPlace(question string, options []string) bool {
	for _, option := range options {
		if said := strings.ToLower(strings.TrimSpace(option)); said != "yes" && said != "no" {
			return false
		}
	}
	capitals := 0
	for _, r := range question {
		switch {
		case r > unicode.MaxASCII:
			return false
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			capitals = 0
		case r >= 'A' && r <= 'Z':
			// A word in capitals may be a country code.
			if capitals++; capitals > 1 {
				return false
			}
		}
	}
	return provenQuestion.MatchString(strings.ToLower(strings.Join(strings.Fields(question), " ")))
}

// triggerStems start the words, and triggerPhrases the phrases, that make a
// question the user's own: work authorization, sponsorship, citizenship.
var triggerStems = strings.Fields("authoriz authoris sponsor visa permit eligib entitle allowed legally lawfully citizen nationalit immigra")
var triggerPhrases = []string{"right to work", "permanent residen", "green card", "work status"}

// holdsTrigger reports whether a word of text starts with a trigger stem, or
// its words hold a trigger phrase. Marks no reader sees, a hyphen inside a
// word and full-width letters do not hide one, and a word that mixes Latin
// letters with look-alikes from another script counts as one.
func holdsTrigger(text string) bool {
	text = readable(text)
	hyphen := func(r rune) bool { return unicode.Is(unicode.Pd, r) }
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) })
	joined := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !hyphen(r) })
	for _, word := range joined {
		words = append(words, strings.Map(func(r rune) rune {
			if hyphen(r) {
				return -1
			}
			return r
		}, word))
	}
	for _, word := range words {
		latin, other := false, false
		for _, r := range word {
			latin = latin || unicode.Is(unicode.Latin, r)
			other = other || !unicode.Is(unicode.Latin, r)
		}
		if latin && other {
			return true
		}
		for _, stem := range triggerStems {
			if strings.HasPrefix(word, stem) {
				return true
			}
		}
		// A phrase written as one word.
		for _, phrase := range triggerPhrases {
			if strings.HasPrefix(word, strings.ReplaceAll(phrase, " ", "")) {
				return true
			}
		}
	}
	phrases := " " + strings.Join(words, " ")
	for _, phrase := range triggerPhrases {
		if strings.Contains(phrases, " "+phrase) {
			return true
		}
	}
	return false
}

// readable lowers text, without the marks no reader sees and with full-width
// letters as plain ones.
func readable(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.In(r, unicode.Cf, unicode.Mn):
			return -1
		case r >= 0xFF21 && r <= 0xFF5A:
			r -= 0xFEE0
		}
		return unicode.ToLower(r)
	}, text)
}

// OwnAnswerOnly reports whether only the user's approved answer to this exact
// question may answer it. A question the authorization or sponsorship rule
// reads is theirs unless it is proven to ask that alone and name no place; any
// other question is theirs when it holds a trigger, or a wording those rules
// read.
func OwnAnswerOnly(question string, options []string) bool {
	if key := Classify(question); key == KeyAuthorization || key == KeySponsorship {
		return !namesNoPlace(question, options)
	}
	return holdsTrigger(question) || asksAuthorization(Normalize(question))
}

// SameQuestion reports whether stored, the question an answer was saved for,
// is the question asked: the same text, whatever its case and spacing.
func SameQuestion(stored, asked string) bool {
	return strings.TrimSpace(stored) != "" && sameText(stored, asked)
}

// SameAnswer reports whether two answers are the same text, whatever their
// case and spacing: an option that adds a word to the answer says more.
func SameAnswer(a, b string) bool { return sameText(a, b) }

// SaysSaved reports whether what a saved answer was fitted to says that answer
// and no more: the same text, or "Ja" for a saved "Yes". It is for decisions; a
// name takes SameAnswer, since "Ja" may be a company.
func SaysSaved(fitted, saved string) bool {
	english := func(text string) string {
		switch text = strings.ToLower(strings.TrimSpace(text)); text {
		case "ja":
			return "yes"
		case "nein":
			return "no"
		}
		return text
	}
	return sameText(english(fitted), english(saved))
}

func sameText(a, b string) bool {
	fold := func(text string) string { return strings.ToLower(strings.Join(strings.Fields(text), " ")) }
	return fold(a) == fold(b)
}

// ownWording asks what the authorization rule's wordings ask, and no rule
// reads it: inside any word ("disallowed to work") it makes a question the
// user's own.
var ownWording = regexp.MustCompile(`(allowed|entitled) to work`)

// asksAuthorization reports whether a question holds a wording the
// authorization or sponsorship rule reads, whichever rule classified it, or
// one that asks the same.
func asksAuthorization(normalized string) bool {
	if ownWording.MatchString(normalized) {
		return true
	}
	for _, r := range rules {
		if (r.key == KeyAuthorization || r.key == KeySponsorship) && r.pattern.MatchString(normalized) {
			return true
		}
	}
	return false
}
