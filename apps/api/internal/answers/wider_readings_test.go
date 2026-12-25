package answers

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"jobpilot/core/api/internal/models"
)

// oracleRules reads a question by any part of it, each rule as wide as it has
// ever been. Classify may give a question the key this table gives it, or
// none: a rule narrowed to whole questions must not hand what it no longer
// reads to a rule further down.
var oracleRules = []rule{
	{KeyLocatedIn, regexp.MustCompile(`(are|do) you\s+(currently\s+)?(located|based|living|residing|reside|live|work(ing)?)\s*(in|from|out of)\s`)},
	{KeyCountryTimezone, regexp.MustCompile(`country and time ?zone|time ?zone and country|what country and`)},
	{KeyCurrentEmployer, regexp.MustCompile(`^current employer|who is your current employer|name of your current employer|present employer|^current company( name)?( organi[sz]ation( name)?)?$|^((who is|what is|(what is )?(the )?name of) )?your current company( name)?$`)},
	{KeyCurrentTitle, regexp.MustCompile(`^current (job )?title|current role|your present (job )?title`)},
	{KeySpokenLanguages, regexp.MustCompile(`languages you speak|which languages|languages? (do you|you) speak|select all the languages`)},
	{KeyWorkedHere, regexp.MustCompile(`previously worked (at|for)|worked at or consulted for|(been|were you) employed (at|by)|former (employee|contractor) of|worked (here|with us) before`)},
	{KeyWhyRole, regexp.MustCompile(`why (do you want|would you like) (this|the) (role|position|job|opportunity)|why (do you want to |would you like to )?(work|apply) (at|for|in|to) (this|the) (role|position|job|opportunity)`)},
	{KeyWhyCompany, regexp.MustCompile(`why (do you want to |would you like to )?(work|join|apply).*(at|for|with) (us|our|this comp|the comp)|why (us|our company|this company)|what (interests|excites|attracts) you about (us|our|this comp)|why (do you want to |would you like to )?(work (at|for) |join )[a-z0-9]|why (do you want to |would you like to )?work here`)},
	{KeyWhyRole, regexp.MustCompile(`why (are you |do you )?(interested|excited|applying).*(role|position|job|opportunity)|what (interests|attracts|excites) you about (this|the) (role|position)|why (this|the) (role|position)`)},
	{KeyWhyFit, regexp.MustCompile(`why (are you |do you think you are |would you be )?(a )?(good |great |strong |the right )?(fit|match|candidate)|what makes you (a )?(good|great|strong|the right)|why should we (hire|consider)`)},
	{KeyAboutYou, regexp.MustCompile(`tell (us|me) (a bit |something )?about (yourself|you)|introduce yourself|who are you|describe yourself|your background`)},
	{KeySalary, regexp.MustCompile(`salary|compensation|remuneration|day rate|hourly rate|rate expectation|expected pay`)},
	{KeyNotice, regexp.MustCompile(`notice period|how much notice|availability to start|earliest start`)},
	{KeyStartDate, regexp.MustCompile(`start date|available from|when would you be available|when can you start`)},
	{KeySponsorship, regexp.MustCompile(`sponsor|sponsorship|require a visa|need a visa|visa support`)},
	{KeyAuthorization, regexp.MustCompile(`(legally )?(authori[sz]ed|eligible|permitted|right) to work|work permit|work authori[sz]ation|citizenship status`)},
	{KeyRelocation, regexp.MustCompile(`relocat|willing to move|open to moving`)},
	{KeyRemotePreference, regexp.MustCompile(`remote|hybrid|onsite|on site|in office|work from home|working arrangement|time ?zone`)},
	{KeyYearsExperience, regexp.MustCompile(`how many years|years of (professional )?experience|total experience`)},
	{KeyTechExperience, regexp.MustCompile(`experience (with|in|using)|describe your experience|rate your (skill|proficiency|experience)|(strong |solid |practical |hands.on )?(proficiency|fluency|expertise|familiarity) (with|in|across)|have you (used|worked with)|familiar with|comfortable with|do you know`)},
	{KeyEnglishLevel, regexp.MustCompile(`english (level|proficiency|fluency)|level of english|do you speak english|language proficiency`)},
	{KeyReferralSource, regexp.MustCompile(`how did you (hear|find out|learn) about|where did you (hear|find)|referred by|referral source`)},
	{KeyConsent, regexp.MustCompile(`consent|gdpr|privacy policy|store your data|process your (personal )?data|agree to the terms`)},
	{KeyStrengths, regexp.MustCompile(`(greatest |biggest |key )?strength|what are you (best|good) at|proudest (achievement|accomplishment)|biggest achievement`)},
	{KeyChallenge, regexp.MustCompile(`describe a (time|situation|project)|tell (us|me) about a (time|challenge|project)|most challenging|difficult (problem|situation)|example of`)},
	{KeyLinkedIn, regexp.MustCompile(`linkedin\s*(profile|url|link|handle|username)|^(your )?linkedin\b`)},
	{KeyGitHub, regexp.MustCompile(`(github|gitlab|bitbucket)\s*(profile|url|link|handle|username|repo)|^(your )?(github|gitlab|bitbucket)\b`)},
	{KeyPortfolio, regexp.MustCompile(`portfolio|personal (website|site)|your website|^website$|^website url|personal url`)},
	{KeyPreferredName, regexp.MustCompile(`preferred (first |given )?name|name you.{0,20}prefer|prefer (us|we) to (use|call)|what should we call you|goes by`)},
	{KeyFirstName, regexp.MustCompile(`^first name|^given name|^forename|^legal first name`)},
	{KeyLastName, regexp.MustCompile(`^last name|^surname|^family name|^legal last name`)},
	{KeyFullName, regexp.MustCompile(`^(your |full |first and last )?name$|^full name|^legal name`)},
	{KeyEmail, regexp.MustCompile(`^(your )?e ?mail|email address`)},
	{KeyPhone, regexp.MustCompile(`phone|mobile number|telephone`)},
	{KeyCountry, regexp.MustCompile(`country of (residence|origin|employment)|which country|what country|country (in which|where) you|country you (are |re )?(currently )?(located|based|living|residing)`)},
	{KeyCity, regexp.MustCompile(`which city|what city|city of residence|city you (are |re )?(currently )?(located|based|living)`)},
	{KeyLocation, regexp.MustCompile(`^(your )?(current )?(location|city|country)|where (are|do) you (based|live|located)`)},
	{KeyAdditionalContext, regexp.MustCompile(`anything else|additional (information|context|comments)|further comments|cover letter|message to (the )?(hiring|recruiter|team)`)},
}

func oracleClassify(question string) string {
	normalized := Normalize(question)
	if normalized == "" {
		return ""
	}
	for _, r := range oracleRules {
		if r.pattern.MatchString(normalized) {
			return r.key
		}
	}
	return ""
}

// oracleLocationGate reads a location gate place by place: Yes when any place
// named holds the candidate, No when every place is a known one elsewhere.
// LocationGate may answer only what this reading answers too.
var (
	oracleLocatedIn     = regexp.MustCompile(`(?i)(?:are you|do you)\s+(?:currently\s+)?(?:located|based|living|residing|reside|live|work(?:ing)?)\s*(?:in|from|out of)\s+(.+)`)
	oraclePlaceSplitter = regexp.MustCompile(`(?i)\s*(?:,|/|\bor\b|\band\b)\s*`)
	oracleGroupingWords = []string{
		"nordic", "benelux", "dach", "balkan", "baltic", "iberia", "scandinavia",
		"middle east", "latam", "latin america", "oceania", "caribbean", "sub-saharan",
		"central europe", "western europe", "eastern europe", "southern europe", "northern europe",
		"southeast asia", "south asia", "east asia", "north africa", "anywhere", "worldwide",
		"global", "continent", "union", "commonwealth", "schengen",
	}
)

func oracleLocationGate(question, location string) (yes bool, ok bool) {
	match := oracleLocatedIn.FindStringSubmatch(question)
	if len(match) != 2 {
		return false, false
	}
	city, country := SplitLocation(location)
	city, country = strings.ToLower(strings.TrimSpace(city)), strings.ToLower(strings.TrimSpace(country))
	if city == "" && country == "" {
		return false, false
	}
	places := oraclePlaceSplitter.Split(strings.TrimRight(strings.TrimSpace(match[1]), "?. "), -1)
	recognised, named := 0, 0
	for _, place := range places {
		place = oraclePlace(place)
		if place == "" {
			continue
		}
		named++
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
		for _, word := range oracleGroupingWords {
			if strings.Contains(place, word) {
				return false, false
			}
		}
		recognised++
	}
	return false, recognised > 0 && recognised == named
}

func oraclePlace(place string) string {
	place = strings.ToLower(strings.TrimSpace(place))
	place = strings.Trim(place, " .?!,:;()")
	place = strings.TrimSpace(strings.TrimPrefix(place, "the "))
	for _, suffix := range []string{" region", " area", " zone"} {
		place = strings.TrimSuffix(place, suffix)
	}
	return strings.TrimSpace(place)
}

// wordings lists texts a pattern matches: every alternative of every part at
// least once, and every combination of them while those stay under limit.
func wordings(t *testing.T, pattern string, limit int) []string {
	t.Helper()
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		t.Fatalf("%q: %v", pattern, err)
	}
	return distinct(expand(t, re, limit))
}

func distinct(texts []string) []string {
	seen, out := map[string]bool{}, []string{}
	for _, text := range texts {
		if !seen[text] {
			seen[text] = true
			out = append(out, text)
		}
	}
	return out
}

func expand(t *testing.T, re *syntax.Regexp, limit int) []string {
	t.Helper()
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return []string{""}
	case syntax.OpLiteral:
		return []string{strings.ToLower(string(re.Rune))}
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return []string{"x"}
	case syntax.OpCharClass:
		var out []string
		for i := 0; i+1 < len(re.Rune); i += 2 {
			low, high := re.Rune[i], re.Rune[i+1]
			if low <= '\t' && '\t' <= high {
				// A class of spaces: one space says it all.
				return []string{" "}
			}
			if high-low > 3 {
				high = low
			}
			for r := low; r <= high; r++ {
				out = append(out, strings.ToLower(string(r)))
			}
		}
		return out
	case syntax.OpCapture, syntax.OpPlus:
		return expand(t, re.Sub[0], limit)
	case syntax.OpQuest:
		return append([]string{""}, expand(t, re.Sub[0], limit)...)
	case syntax.OpStar:
		once := expand(t, re.Sub[0], limit)
		return append(append([]string{""}, once...), once[0]+once[len(once)-1])
	case syntax.OpRepeat:
		once := expand(t, re.Sub[0], limit)
		if re.Min == 0 {
			return append([]string{""}, once...)
		}
		out := make([]string, len(once))
		for i, text := range once {
			out[i] = strings.Repeat(text, re.Min)
		}
		return out
	case syntax.OpAlternate:
		var out []string
		for _, sub := range re.Sub {
			out = append(out, expand(t, sub, limit)...)
		}
		return out
	case syntax.OpConcat:
		parts, combinations := make([][]string, len(re.Sub)), 1
		for i, sub := range re.Sub {
			parts[i] = expand(t, sub, limit)
			if combinations <= limit {
				combinations *= len(parts[i])
			}
		}
		out := []string{""}
		if combinations <= limit {
			for _, part := range parts {
				var next []string
				for _, head := range out {
					for _, tail := range part {
						next = append(next, head+tail)
					}
				}
				out = next
			}
			return out
		}
		// Too many to list: each part's wordings in turn, the others at their first.
		out = nil
		for i := range parts {
			for _, choice := range parts[i] {
				var text strings.Builder
				for j, part := range parts {
					if j == i {
						text.WriteString(choice)
					} else {
						text.WriteString(part[0])
					}
				}
				out = append(out, text.String())
			}
		}
		return out
	}
	t.Fatalf("a pattern part this test cannot list: %v", re.Op)
	return nil
}

// sideBySide checks every item, spread over the processors: one after another,
// the largest lists bring the package close to go test's time limit under the
// race detector.
func sideBySide[T any](t *testing.T, items []T, check func(t *testing.T, item T)) {
	t.Helper()
	parts := runtime.GOMAXPROCS(0)
	t.Run("part", func(t *testing.T) {
		for part := range parts {
			t.Run(strconv.Itoa(part), func(t *testing.T) {
				t.Parallel()
				for i := part; i < len(items); i += parts {
					check(t, items[i])
				}
			})
		}
	})
}

func TestSideBySideChecksEveryItemOnce(t *testing.T) {
	parts := runtime.GOMAXPROCS(0)
	for _, n := range []int{0, 1, parts - 1, parts, parts + 1, 10*parts + 3} {
		items, visits := make([]int, n), make([]atomic.Int64, n)
		for i := range items {
			items[i] = i
		}
		sideBySide(t, items, func(_ *testing.T, i int) { visits[i].Add(1) })
		for i := range visits {
			if got := visits[i].Load(); got != 1 {
				t.Errorf("item %d of %d checked %d times", i, n, got)
			}
		}
	}
}

// testLiterals is every text written in this package's tests: the corpora,
// and each question a test asks.
func testLiterals(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files to read: %v", err)
	}
	var texts []string
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if literal, ok := n.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				if text, err := strconv.Unquote(literal.Value); err == nil && strings.TrimSpace(text) != "" {
					texts = append(texts, text)
				}
			}
			return true
		})
	}
	return distinct(texts)
}

// Every wording a narrowed rule or a template admits is one the wide table
// reads the same way, and no text of the tests is read another way than the
// wide table reads it. Unread is the only other outcome.
func TestClassifyReadsNoQuestionAnotherWayThanTheWideRules(t *testing.T) {
	texts := testLiterals(t)
	literals := len(texts)
	for key, whole := range narrowed {
		admitted := wordings(t, whole.String(), 100000)
		if len(admitted) < 2 {
			t.Fatalf("%s: only %d wordings listed", key, len(admitted))
		}
		for _, text := range admitted {
			want := key
			// One way of working alone is no whole remote preference question.
			if key == KeyRemotePreference && slices.Contains([]string{"remote", "hybrid", "onsite", "on site", "in office", "work from home"}, text) {
				want = ""
			}
			if got, wide := Classify(text), oracleClassify(text); got != want || wide != key {
				t.Errorf("%s admits %q, which Classify reads as %q and the wide rules as %q; want %q", key, text, got, wide, want)
			}
		}
		texts = append(texts, admitted...)
	}
	for i, template := range provenTemplates {
		want := KeyAuthorization
		if strings.Contains(template, "sponsorship") {
			want = KeySponsorship
		}
		admitted := wordings(t, template, 4000)
		if len(admitted) < 3 {
			t.Fatalf("template %d: only %d wordings listed", i, len(admitted))
		}
		for _, text := range admitted {
			if got, wide := Classify(text), oracleClassify(text); got != want || wide != want {
				t.Errorf("template %d admits %q, which Classify reads as %q and the wide rules as %q; want %q", i, text, got, wide, want)
			}
			if !namesNoPlace(text, nil) || !namesNoPlace(text+"?", yesNo) {
				t.Errorf("template %d: %q is listed from it and not proven", i, text)
			}
		}
		texts = append(texts, admitted...)
	}
	for _, gate := range wordings(t, locatedIn+` x$`, 100000) {
		if got, wide := Classify(gate), oracleClassify(gate); got != KeyLocatedIn || wide != KeyLocatedIn {
			t.Errorf("the location gate admits %q, which Classify reads as %q and the wide rules as %q", gate, got, wide)
		}
		texts = append(texts, gate)
	}
	t.Logf("%d texts from the tests, %d listed wordings", literals, len(texts)-literals)
	if literals < 1500 || len(texts)-literals < 2500 {
		t.Fatalf("%d texts from the tests and %d listed wordings: too few to say anything", literals, len(texts)-literals)
	}
	var variants []string
	for i, text := range texts {
		variants = append(variants, text)
		if i < literals || i%10 == 0 {
			// Inside another question, before one and after one.
			variants = append(variants, text+"?", "What is your notice period and "+text, text+" and where are you based?")
		}
	}
	sideBySide(t, variants, func(t *testing.T, asked string) {
		// The wide rules are English and know no German question.
		if got, wide := Classify(asked), oracleClassify(asked); got != "" && got != wide && got != germanAsked[asked] && got != germanAsked[strings.TrimSuffix(asked, "?")] {
			t.Errorf("Classify(%q) = %q; the wide rules read it as %q", asked, got, wide)
		}
	})
	// Wordings the wide table reads and Classify leaves unread on purpose.
	for text, wide := range map[string]string{
		"Citizenship status": KeyAuthorization, "What time zone are you in?": KeyRemotePreference,
		"Are you working in Berlin?": KeyLocatedIn, "Do you work from Lisbon?": KeyLocatedIn, "Do you currently work out of Portugal?": KeyLocatedIn,
	} {
		if got, was := Classify(text), oracleClassify(text); got != "" || was != wide {
			t.Errorf("Classify(%q) = %q (the wide rules: %q); want it unread, and %q there", text, got, was, wide)
		}
	}
}

// A question one rule reads in part is not handed to the next rule that
// finds a word of its own in it.
func TestAQuestionReadInPartIsNotHandedToALaterRule(t *testing.T) {
	service, _ := withProvider(&fakeBank{})
	for _, question := range []string{
		"Do you work in a hybrid setup?",
		"Are you working from home or on site?",
		"Do you work in an office with a notice period?",
		"What is your current role and experience with Go?",
		"What country and salary do you expect?",
		"Which country is your phone number from?",
		"Which city is your personal website hosted in?",
		"What time zone is your salary paid in?",
		"Country of origin and notice period",
		"Where are you currently based and what is your phone number?",
	} {
		wide := oracleClassify(question)
		if wide == "" {
			t.Fatalf("the wide rules do not read %q: the row tests nothing", question)
		}
		if got := Classify(question); got != "" && got != wide {
			t.Errorf("Classify(%q) = %q; the first rule to read it gives %q", question, got, wide)
		}
		for _, options := range [][]string{nil, yesNo} {
			r := resolveOne(t, service, asked(question, options), placeSubject())
			if (r.Approved || r.Source == SourceProfile) && r.QuestionKey != wide {
				t.Errorf("%q (options %q): answered %q from %q as %q", question, options, r.Answer, r.Source, r.QuestionKey)
			}
		}
	}
}

// "Allowed to work" and "entitled to work" are wordings no rule reads, and
// both are trigger words: such a question is the user's own, with no profile
// fact and no answer approved for another question.
func TestAllowedAndEntitledToWorkAreTheUsersOwn(t *testing.T) {
	bank := &fakeBank{}
	for _, key := range []string{KeyAuthorization, KeySponsorship, KeyRemotePreference, ""} {
		bank.entries = append(bank.entries, models.AnswerEntry{ID: "similar-" + key, QuestionKey: key, QuestionText: "Are you authorized to work in Portugal?",
			QuestionNormalized: "are you authorized to work in portugal " + key, Answer: "Yes", RoleFamily: "backend", Scope: models.AnswerScopeGlobal,
			Technologies: []string{"go", "kubernetes"}, Approved: true})
	}
	partTime := placeSubject()
	partTime.Profile.WorkAuthorization = "Authorized to work part-time only"
	var rows []ownRow
	for _, question := range []string{
		"Are you allowed to work here?",
		"Are you entitled to work here?",
		"Are you allowed to work?",
		"Are you entitled to work in the location?",
		"Are you allowed to work in your country?",
		"Are you legally allowed to work in the country where this job is based?",
		"Are you allowed to work full-time here?",
		"Are you entitled to work full time in your country of residence?",
		"Will you be entitled to work in this country?",
		"Are you currently allowed to work legally in the country to which you are applying?",
	} {
		if key, wide := Classify(question), oracleClassify(question); (key != "" && key != wide) || isAuthorizationKey(key) {
			t.Errorf("Classify(%q) = %q; the wide rules read it as %q, and no authorization rule reads the wording", question, key, wide)
		}
		for _, options := range [][]string{nil, yesNo} {
			if namesNoPlace(question, options) || !OwnAnswerOnly(question, options) {
				t.Errorf("%q (options %q) is proven, or is not the user's own", question, options)
			}
			for _, s := range []Subject{placeSubject(), partTime} {
				for _, answer := range []string{"Yes", "No"} {
					if ProfileGives(question, options, asked(question, options).Kind, answer, s) {
						t.Errorf("ProfileGives takes %q for %q (options %q)", answer, question, options)
					}
				}
			}
			rows = append(rows, ownRow{question, options})
		}
	}
	allLeftForReview(t, bank, placeSubject(), rows)
	allLeftForReview(t, bank, partTime, rows)
	if regexp.MustCompile(`allowed|entitled`).MatchString(strings.Join(provenTemplates, " ")) {
		t.Error("a template holds \"allowed\" or \"entitled\"")
	}
}

// The stored title answers the wordings the wide title rule reads, asked as
// a whole label or question, and no other wording for a title.
func TestCurrentTitleRuleReadsNoWordingOfItsOwn(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, text := range []string{
		"Current title", "Current job title", "Current role", "Your current role", "What is your current role?", "What's your current role?",
		"Your present title", "Your present job title", "What is your present job title?", "Current Title (optional)",
	} {
		r := resolveOne(t, service, asked(text, nil), placeSubject())
		if oracleClassify(text) != KeyCurrentTitle || r.QuestionKey != KeyCurrentTitle || r.Answer != "Senior Backend Engineer" || r.Source != SourceProfile || !r.Approved {
			t.Errorf("%q: want the stored title from the profile, got %q as %q from %q", text, r.Answer, r.QuestionKey, r.Source)
		}
	}
	for _, text := range []string{
		"Current position", "Current job position", "Current job role", "Present role", "Present title", "Present position", "Present job title",
		"Your current title", "Your current job title", "Your current position", "Your present role", "Your present position",
		"What is your current job title?", "What's your current title?", "What is your current title?", "What is your current position?",
		"What is your present role?", "What is current title?",
	} {
		if wide := oracleClassify(text); wide == KeyCurrentTitle {
			t.Fatalf("the wide rules read %q as the title: the row tests nothing", text)
		}
		r := resolveOne(t, service, asked(text, nil), placeSubject())
		if r.QuestionKey == KeyCurrentTitle {
			t.Errorf("%q classified as the current title", text)
		}
		leftForReview(t, r, nil)
	}
}

// gateLocations are invented: two parts, three parts, one part, a country
// whose name holds "and", and names that may mean two places.
var gateLocations = []string{
	"Lisbon, Portugal", "Portland, Maine, United States", "Portland, Oregon, United States", "Portland, United States",
	"Paris, Texas, United States", "Paris, France", "Sarajevo, Bosnia and Herzegovina", "Tbilisi, Georgia",
	"Atlanta, Georgia, United States", "Leeds, England, United Kingdom", "Leeds, United Kingdom", "Union City, New Jersey, United States",
	"Georgia", "Portugal", "Lisbon", "Remote, Europe", "Lisbon, Lisboa, Portugal", "Portugal, Lisbon", "",
	"Capital Region, Denmark", "Capital, Denmark",
}

// gateQuestions asks about each place a location names, alone and beside
// other places, joined every way a list is.
func gateQuestions(t *testing.T) []string {
	t.Helper()
	places := []string{"Germany", "Spain", "the UK", "the EU", "Europe", "North America", "the Nordics", "Bangalore", "Georgia", "England",
		"Bosnia and Herzegovina", "OR", "ME", "the United States", "USA", "France", "Portugal", "Texas", "Maine", "Paris", "Portland", "Lisbon", "", "Lisbon area",
		"Capital REG\u0130ON", "Capital region", "the Capital REG\u0130ON", "TH\u0130 Capital", "the U\u212a", "L\u0130SBON ZONE"}
	for _, location := range gateLocations {
		for _, part := range strings.Split(location, ",") {
			if part = strings.TrimSpace(part); part != "" {
				places = append(places, part)
			}
		}
	}
	places = distinct(places)
	var questions []string
	for _, a := range places {
		questions = append(questions, "Are you based in "+a+"?", "Do you live in "+a, "ARE YOU CURRENTLY LOCATED IN "+strings.ToUpper(a)+"?")
		for _, b := range places {
			for _, joint := range []string{", ", " or ", " / ", " and ", ", or ", "\nor ", "; or ", " or the "} {
				questions = append(questions, "Are you based in "+a+joint+b+"?")
			}
			questions = append(questions, "Are you based in "+a+", "+b+" or Spain?", "Are you based in Germany, "+a+" or "+b+"?", "Are you based in "+a+", "+b+", United States?")
		}
	}
	for _, text := range testLiterals(t) {
		if oracleLocatedIn.MatchString(text) {
			questions = append(questions, text)
		}
	}
	return distinct(questions)
}

// LocationGate gives no answer the place-by-place reading does not give too:
// a Yes only where a place named is the candidate's city or country as the
// stored location splits, or a region their country lies in.
func TestLocationGateAnswersNothingThePlaceByPlaceReadingDoesNot(t *testing.T) {
	var answered, checked atomic.Int64
	sideBySide(t, gateQuestions(t), func(t *testing.T, question string) {
		for _, location := range gateLocations {
			checked.Add(1)
			// The reading kept from before is the one this file copies.
			if one, answered := anyPlace(question, location); true {
				if was, wasOK := oracleLocationGate(question, location); one != was || answered != wasOK {
					t.Errorf("anyPlace(%q, %q) = %v, %v; read place by place it is %v, %v", question, location, one, answered, was, wasOK)
				}
			}
			yes, ok := LocationGate(question, location)
			if !ok {
				if yes {
					t.Errorf("LocationGate(%q, %q) = true without an answer", question, location)
				}
				continue
			}
			answered.Add(1)
			if was, wasOK := oracleLocationGate(question, location); !wasOK || was != yes {
				t.Errorf("LocationGate(%q, %q) = %v; read place by place it is %v, %v", question, location, yes, was, wasOK)
			}
		}
	})
	if checked.Load() < 100000 || answered.Load() < 5000 {
		t.Fatalf("%d gates checked, %d answered: too few to say anything", checked.Load(), answered.Load())
	}
}

// A list of places with nothing where a place should stand is no list: the
// "OR" of "Portland, OR" is a state, and what a cut list left out is unknown.
func TestAPlaceListWithAnEmptyPartIsNoList(t *testing.T) {
	const maine, oregon = "Portland, Maine, United States", "Portland, Oregon, United States"
	service := withoutProvider(&fakeBank{})
	for _, question := range []string{
		"Are you based in Portland, OR?",
		"Are you based in Portland, OR",
		"Are you based in Portland, or?",
		"Are you based in Portland OR?",
		"Are you based in Portland, OR or Lisbon?",
		"Are you based in Portland, OR, United States?",
		"Are you based in Portugal or?",
		"Are you based in Portugal or ?",
		"Are you based in or Portugal?",
		"Are you based in , Portugal?",
		"Are you based in Portugal,?",
		"Are you based in Portugal, ?",
		"Are you based in Portugal,, Spain?",
		"Are you based in Lisbon, , Portugal?",
		"Are you based in Lisbon, (), Portugal?",
		"Are you based in Portugal or or Spain?",
		"Are you based in Portugal, or Spain?",
		"Are you based in Portugal / ?",
		"Are you based in / Portugal?",
		"Are you based in Portugal // Spain?",
		"Are you based in Portugal or / Spain?",
		"Are you based in the United States or?",
		"Are you based in United States, ?",
	} {
		if list, ok := placeList(question); ok {
			t.Errorf("placeList(%q) = %q; a part of it is empty", question, list)
		}
		for _, location := range []string{maine, oregon, "Portland, United States", "Portland", "Lisbon, Portugal", "Madrid, Spain", "Portugal"} {
			if yes, ok := LocationGate(question, location); yes || ok {
				t.Errorf("LocationGate(%q, %q) = %v, %v; a part of the list is empty", question, location, yes, ok)
			}
			s := placeSubject()
			s.Profile.Location = location
			for _, options := range [][]string{nil, yesNo} {
				r := resolveOne(t, service, asked(question, options), s)
				if r.QuestionKey != KeyLocatedIn {
					t.Errorf("%q classified as %q, want a location gate", question, r.QuestionKey)
				}
				leftForReview(t, r, options)
				for _, answer := range []string{"Yes", "No"} {
					if ProfileGives(question, options, asked(question, options).Kind, answer, s) {
						t.Errorf("ProfileGives takes %q for %q with the location %q", answer, question, location)
					}
				}
			}
		}
	}

	// The state of a qualified city is not known from the stored location's
	// split, so neither Portland answers for a state; the country still does.
	for _, c := range []struct {
		question, location string
		yes, ok            bool
	}{
		{"Are you based in Portland, Oregon?", maine, false, false},
		{"Are you based in Portland, Maine?", oregon, false, false},
		{"Are you based in Portland, Oregon?", oregon, false, false},
		{"Are you based in Portland, Maine?", maine, false, false},
		{"Are you based in Portland, ME?", maine, false, false},
		{"Are you based in Portland?", maine, false, false},
		{"Are you based in Maine?", maine, false, false},
		{"Are you based in Portland, United States?", maine, true, true},
		{"Are you based in Portland, Maine, United States?", maine, true, true},
		{"Are you based in the United States?", oregon, true, true},
		{"Are you based in Portland?", "Portland, United States", true, true},
		{"Are you based in Germany, Spain or the UK?", maine, false, true},
		{"Are you based in Germany, Portugal or Spain?", "Lisbon, Portugal", true, true},
		// The two readings take a country with "and" in its name apart differently.
		{"Are you based in Bosnia and Herzegovina?", "Sarajevo, Bosnia and Herzegovina", false, false},
		{"Are you based in Sarajevo?", "Sarajevo, Bosnia and Herzegovina", true, true},
	} {
		if yes, ok := LocationGate(c.question, c.location); yes != c.yes || ok != c.ok {
			t.Errorf("LocationGate(%q, %q) = %v, %v; want %v, %v", c.question, c.location, yes, ok, c.yes, c.ok)
		}
	}
}

// A capital that lowercases to a shorter letter moves where a trailing
// "region" is cut: read place by place the name is lowercased first, and the
// two readings no longer agree, so the gate has no answer.
func TestAPlaceIsLowercasedBeforeItIsTrimmed(t *testing.T) {
	const question, location = "Are you based in Capital REG\u0130ON?", "Capital Region, Denmark"
	if yes, ok := oracleLocationGate(question, location); yes || !ok {
		t.Fatalf("read place by place, %q for %q is %v, %v: the row tests nothing", question, location, yes, ok)
	}
	if yes, ok := anyPlace(question, location); yes || !ok {
		t.Errorf("anyPlace(%q, %q) = %v, %v; lowercased first, the place is \"capital\" and elsewhere", question, location, yes, ok)
	}
	if got := normalizePlace("the Capital REG\u0130ON."); got != "capital" {
		t.Errorf("normalizePlace = %q, want \"capital\"", got)
	}
	service := withoutProvider(&fakeBank{})
	for _, asks := range []string{question, "Are you based in Capital REG\u0130ON", "Are you currently located in the Capital REG\u0130ON?",
		"Are you based in Capital REG\u0130ON or Spain?", "Are you based in Capital REG\u0130ON / Germany?"} {
		if yes, ok := LocationGate(asks, location); yes && ok {
			t.Errorf("LocationGate(%q, %q) = Yes; read place by place it is not", asks, location)
		}
	}
	if yes, ok := LocationGate(question, location); yes || ok {
		t.Errorf("LocationGate(%q, %q) = %v, %v; the two readings disagree, so there is no answer", question, location, yes, ok)
	}
	s := placeSubject()
	s.Profile.Location = location
	for _, options := range [][]string{nil, yesNo} {
		r := resolveOne(t, service, asked(question, options), s)
		if r.QuestionKey != KeyLocatedIn {
			t.Errorf("%q classified as %q, want a location gate", question, r.QuestionKey)
		}
		leftForReview(t, r, options)
		for _, answer := range []string{"Yes", "No"} {
			if ProfileGives(question, options, asked(question, options).Kind, answer, s) {
				t.Errorf("ProfileGives takes %q for %q with the location %q", answer, question, location)
			}
		}
	}
	// The same place in plain letters is the candidate's own.
	if yes, ok := LocationGate("Are you based in Capital Region?", "Capital, Denmark"); !yes || !ok {
		t.Errorf("LocationGate for the plain name = %v, %v; want Yes", yes, ok)
	}
}

// A question a rule reads only in part has no key, so the profile does not
// answer it before the bank is asked. It takes the answer the user saved for
// its very text, as they wrote it, and no other: not one saved with other
// text around it, and not one fitted onto an option that says more.
func TestAQuestionReadInPartTakesOnlyTheAnswerSavedForItsVeryText(t *testing.T) {
	saved := func(text, answer string) *fakeBank {
		return &fakeBank{entries: []models.AnswerEntry{{ID: "own", QuestionText: text, QuestionNormalized: Normalize(text),
			QuestionKey: oracleClassify(text), Answer: answer, RoleFamily: "backend", Scope: models.AnswerScopeGlobal,
			Technologies: []string{"go", "kubernetes"}, Source: "human", Approved: true}}}
	}
	hybrid := []string{"Yes, four days on site", "No, fully remote"}
	countries := []string{"Germany", "Portugal", "Spain"}
	for _, c := range []struct {
		question          string
		options           []string
		savedFor, written string
	}{
		{"Do you work in a hybrid setup?", hybrid, "Do you work in a hybrid setup? (optional)", "Yes"},
		{"Do you work in a hybrid setup?", hybrid, "Do you work in a hybrid setup?", "Yes"},
		{"Do you work in a hybrid setup?", hybrid, "Do you work in a hybrid setup? (optional)", "No, fully remote"},
		{"Do you work in a hybrid setup?", yesNo, "Do you work in a hybrid setup? (optional)", "Yes"},
		{"Do you work in a hybrid setup?", nil, "Do you work in a hybrid setup? *", "Yes"},
		{"Which country did you get your degree in?", countries, "Which country did you get your degree in? (optional)", "Spain"},
		{"Which country did you get your degree in?", nil, "Which country did you get your degree in (optional)?", "Spain"},
		{"Are you working in Berlin?", yesNo, "Are you working in: Berlin?", "Yes"},
		{"In which country do you currently work?", countries, "In which country do you currently work? *", "Spain"},
		{"What is your notice period in your current role?", nil, "What is your notice period in your current role? (optional)", "Two weeks"},
		{"What is your citizenship status and country?", nil, "What is your citizenship status and country? *", "A citizen"},
	} {
		if oracleClassify(c.question) == "" || Classify(c.question) != "" || !ReadInPart(c.question) {
			t.Fatalf("%q is not a question a rule reads in part (wide key %q, key %q): the row tests nothing", c.question, oracleClassify(c.question), Classify(c.question))
		}
		if Normalize(c.savedFor) != Normalize(c.question) {
			t.Fatalf("%q is not found under %q: the row tests nothing", c.savedFor, c.question)
		}
		if TakesSimilar(c.question) {
			t.Errorf("TakesSimilar(%q): a question read in part takes only the answer to its very text", c.question)
		}
		for _, provider := range []bool{false, true} {
			service := withoutProvider(saved(c.savedFor, c.written))
			if provider {
				service, _ = withProvider(saved(c.savedFor, c.written))
			}
			r := resolveOne(t, service, asked(c.question, c.options), placeSubject())
			if r.Approved || r.Reused || r.EntryID == "own" || r.Source == SourceBank || r.Source == SourceBankSimilar || r.Source == SourceProfile {
				t.Errorf("%q (options %q) with %q saved for %q: got %q from %q (approved %v, entry %q)",
					c.question, c.options, c.written, c.savedFor, r.Answer, r.Source, r.Approved, r.EntryID)
			}
		}
	}

	// The user's own answer to the very text, as they wrote it.
	for _, c := range []struct {
		question          string
		options           []string
		savedFor, written string
		want              string
	}{
		{"Do you work in a hybrid setup?", hybrid, "do you work in a  hybrid setup?", "no, fully remote", "No, fully remote"},
		{"Do you work in a hybrid setup?", yesNo, "Do you work in a hybrid setup?", "Yes", "Yes"},
		{"Which country did you get your degree in?", countries, "Which country did you get your degree in?", "Spain", "Spain"},
		{"What is your notice period in your current role?", nil, "What is your notice period in your current role?", "Two weeks", "Two weeks"},
	} {
		r := resolveOne(t, withoutProvider(saved(c.savedFor, c.written)), asked(c.question, c.options), placeSubject())
		if r.Answer != c.want || r.Source != SourceBank || !r.Approved || r.EntryID != "own" {
			t.Errorf("%q (options %q): want the user's own %q, got %q from %q (approved %v)", c.question, c.options, c.want, r.Answer, r.Source, r.Approved)
		}
	}

	// A whole question, and one no rule reads, are not read in part.
	for _, question := range []string{"", "Country of residence", "Which country do you live in?", "What is your notice period?", "Current title",
		"Remote work preference", "Why do you want this role?", "Favourite colour", "Are you authorized to work in Canada?"} {
		if ReadInPart(question) {
			t.Errorf("ReadInPart(%q): no rule reads a part of it and drops it", question)
		}
	}
	for _, question := range []string{"Remote work preference", "What is your notice period?", "Why do you want this role?"} {
		if !TakesSimilar(question) {
			t.Errorf("TakesSimilar(%q) = false; it is read whole", question)
		}
	}
}

// A draft saved for a question stands under that question's text in the bank,
// beside or in place of what the user approved for other text. So a question
// that takes only the answer saved for its very text is given no draft.
func TestAQuestionThatTakesOnlyItsOwnAnswerIsGivenNoDraft(t *testing.T) {
	drafts := Subject{
		Profile: placeSubject().Profile,
		Job:     placeSubject().Job,
		Documents: models.Documents{Answers: map[string]string{
			"Tell us about yourself.": "template answer", "Work authorization.": "template authorization wording",
			"Remote work preference.": "template remote wording",
		}},
	}
	for _, question := range []string{
		"Do you work in a hybrid setup?",
		"Which country did you get your degree in?",
		"Are you working in Berlin?",
		"What is your notice period in your current role?",
		"Are you based in Bangalore?",
		"Do you live in Lisboa?",
		"Are you based in Lisbon or the Nordics?",
		"Are you based in Capital REG\u0130ON?",
	} {
		if TakesSimilar(question) {
			t.Fatalf("%q takes a similar answer: the row tests nothing", question)
		}
		for _, options := range [][]string{nil, yesNo} {
			kept := models.AnswerEntry{ID: "kept", QuestionText: question + " (optional)", QuestionNormalized: Normalize(question),
				Answer: "Yes", RoleFamily: "backend", Scope: models.AnswerScopeJob, Source: "human", Approved: true}
			for _, entries := range [][]models.AnswerEntry{nil, {kept}} {
				bank := &fakeBank{entries: entries}
				service, provider := withProvider(bank)
				r := resolveOne(t, service, asked(question, options), drafts)
				if r.Answer != "" || r.Source != SourceUnanswered || !r.NeedsReview || r.Approved || r.EntryID != "" {
					t.Errorf("%q (options %q, %d saved): want it left unanswered, got %q from %q (approved %v, entry %q)",
						question, options, len(entries), r.Answer, r.Source, r.Approved, r.EntryID)
				}
				if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 0 {
					t.Errorf("%q (options %q, %d saved): provider called %d times, saved %v, touched %v",
						question, options, len(entries), provider.calls, bank.saved, bank.touched)
				}
			}
		}
	}
	// A question read whole, which nothing stored answers, is still drafted.
	bank := &fakeBank{}
	service, provider := withProvider(bank)
	r := resolveOne(t, service, asked("What would you change about our product?", nil), drafts)
	if r.Answer != "generated answer" || r.Approved || !r.NeedsReview || provider.calls != 1 || len(bank.saved) != 1 {
		t.Errorf("a question read whole: want a draft held for review, got %q from %q (approved %v), provider called %d times, saved %v",
			r.Answer, r.Source, r.Approved, provider.calls, bank.saved)
	}
}
