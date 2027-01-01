// Package answers resolves application questions to reusable answers.
//
// Everything in this file is deterministic: normalisation, canonical question
// keys, role families, and technology signatures never call a model. They are
// what makes the answer bank cheap - an unseen question is classified locally,
// and only a genuine miss reaches a provider.
package answers

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"jobpilot/core/api/internal/technology"

	"golang.org/x/net/html"
)

// Canonical question keys. A key groups differently-worded questions that want
// the same answer, which is what lets one stored answer serve many postings.
const (
	KeyFullName          = "full_name"
	KeyFirstName         = "first_name"
	KeyLastName          = "last_name"
	KeyPreferredName     = "preferred_name"
	KeyWorkedHere        = "worked_here_before"
	KeyLocatedIn         = "located_in"
	KeyCurrentEmployer   = "current_employer"
	KeyCurrentTitle      = "current_title"
	KeyCountryTimezone   = "country_and_timezone"
	KeySpokenLanguages   = "spoken_languages"
	KeyEmail             = "email"
	KeyPhone             = "phone"
	KeyLocation          = "location"
	KeyCountry           = "country"
	KeyCity              = "city"
	KeyLinkedIn          = "linkedin_url"
	KeyGitHub            = "github_url"
	KeyPortfolio         = "portfolio_url"
	KeyAboutYou          = "about_you"
	KeyWhyRole           = "why_role"
	KeyWhyCompany        = "why_company"
	KeyWhyFit            = "why_fit"
	KeySalary            = "salary_expectation"
	KeyNotice            = "notice_period"
	KeyStartDate         = "start_date"
	KeyAuthorization     = "work_authorization"
	KeySponsorship       = "visa_sponsorship"
	KeyRemotePreference  = "remote_preference"
	KeyRelocation        = "relocation"
	KeyYearsExperience   = "years_experience"
	KeyTechExperience    = "technology_experience"
	KeyEnglishLevel      = "english_level"
	KeyLanguageLevel     = "language_level"
	KeyReferralSource    = "referral_source"
	KeyConsent           = "data_consent"
	KeyStrengths         = "strengths"
	KeyChallenge         = "challenge_example"
	KeyAdditionalContext = "additional_context"
)

var tagStripper = regexp.MustCompile(`<[^>]*>`)
var nonWord = regexp.MustCompile(`[^a-z0-9+#. ]+`)
var spaces = regexp.MustCompile(`\s+`)
var noise = regexp.MustCompile(`\b(optional|required|please|kindly|briefly|if applicable|if any)\b`)

// Normalize reduces a question to a stable comparison key so that "Why do you
// want to work here?*" and "why do you want to work here (optional)" collapse to
// the same string.
func Normalize(question string) string {
	v := strings.ToLower(tagStripper.ReplaceAllString(question, " "))
	v = strings.NewReplacer("&amp;", "&", "&nbsp;", " ", "’", "'", "‘", "'").Replace(v)
	v = nonWord.ReplaceAllString(v, " ")
	v = noise.ReplaceAllString(v, " ")
	v = spaces.ReplaceAllString(v, " ")
	return strings.TrimSpace(strings.Trim(v, ". "))
}

type rule struct {
	key     string
	pattern *regexp.Regexp
}

// Order matters: the most specific reading of a question wins. "why do you want
// to work at acme" is a company question, not a generic role question.
var rules = []rule{
	{KeyLocatedIn, regexp.MustCompile(`(are|do) you\s+(currently\s+)?(located|based|living|residing|reside|live|work(ing)?)\s*(in|from|out of)\s`)},
	{KeyCountryTimezone, regexp.MustCompile(`country and time ?zone|time ?zone and country|what country and`)},
	// Lever's standard org field says "Current company". The company forms match
	// only a whole label ("current company", "/ organisation", "(name)", which
	// Normalize has reduced to words) or a question that ends asking for the
	// name, so "current company notice period" or "why leave your current
	// company" is not a lookup.
	{KeyCurrentEmployer, regexp.MustCompile(`^current employer|who is your current employer|name of your current employer|present employer|^current company( name)?( organi[sz]ation( name)?)?$|^((who is|what is|(what is )?(the )?name of) )?your current company( name)?$`)},
	{KeyCurrentTitle, regexp.MustCompile(`^current (job )?title|current role|your present (job )?title`)},
	{KeySpokenLanguages, regexp.MustCompile(`languages you speak|which languages|languages? (do you|you) speak|select all the languages`)},
	{KeyWorkedHere, regexp.MustCompile(`previously worked (at|for)|worked at or consulted for|(been|were you) employed (at|by)|former (employee|contractor) of|worked (here|with us) before`)},
	// Wanting the role outranks the broader company rule below, which would
	// otherwise read "apply for this role" as the company.
	{KeyWhyRole, regexp.MustCompile(`why (do you want|would you like) (this|the) (role|position|job|opportunity)|why (do you want to |would you like to )?(work|apply) (at|for|in|to) (this|the) (role|position|job|opportunity)`)},
	// A named employer counts ("work at Larchmont", "join Grafana Labs"), and
	// so does "here"; "work with", "remotely" or "in fintech" name none.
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

// own is how a label says the value asked for is the candidate's.
const own = `(?:(?:what is|what s|enter|provide) )?(?:your )?`

// mode is one way of working, and modes a list of them.
const (
	mode  = `(?:fully remote|remote|remotely|hybrid|onsite|on site|in office|in the office|from home)`
	modes = mode + `(?:(?: or| and)? ` + mode + `)*`
)

// whole matches a question only when one alternative is all of it.
func whole(alternatives ...string) *regexp.Regexp {
	return regexp.MustCompile(`^(?:` + strings.Join(alternatives, `|`) + `)$`)
}

// wholeForms holds the keys a stored fact can answer, but for those in
// wholeElsewhere. A fragment of such a question proves nothing: "Phone number
// of your manager" holds "phone" and asks for someone else's. So the key
// stands only when the whole question is a label for the fact or asks for the
// candidate's own value. A form ends in free text only where the question
// names an employer or a skill.
var wholeForms = map[string]*regexp.Regexp{
	KeyFullName:  whole(own+`(?:full |legal |first and last )?name`, `legal name as on your passport`),
	KeyFirstName: whole(own+`(?:legal )?(?:first|given) name`, own+`forename`),
	KeyLastName:  whole(own+`(?:legal )?(?:last|family) name`, own+`surname`),
	KeyPreferredName: whole(
		own+`preferred (?:first |given )?name`,
		`what(?: s| is)? (?:the )?name (?:would |do )?you(?: d| would)? prefer us to use(?: (?:throughout|during|in|for) (?:the|our|this) (?:interview|hiring|recruitment|application) process)?`,
		`what should we call you`,
	),
	KeyWorkedHere: whole(
		`have you (?:ever |previously )?(?:worked (?:at|for)|worked at or consulted for|been employed (?:at|by)) .+`,
		`were you (?:ever |previously )?employed (?:at|by) .+`,
		`are you a former (?:employee|contractor) of .+`,
		`have you (?:ever |previously )?worked (?:here|with us)(?: before)?`,
	),
	KeyCurrentEmployer: whole(
		`(?:(?:who is|what is|(?:what is )?(?:the )?name of) )?(?:your )?(?:current|present) (?:employer|company)(?: name)?(?: organi[sz]ation(?: name)?)?`,
	),
	KeySpokenLanguages: whole(
		`select (?:all )?(?:of )?(?:the )?languages (?:that )?you speak(?: fluently)?`,
		`(?:which|what) languages do you speak(?: fluently)?`,
		`languages you speak(?: fluently)?`,
	),
	KeyEmail:    whole(own + `e ?mail(?: address)?`),
	KeyPhone:    whole(own+`(?:mobile |cell |contact )?(?:tele)?phone(?: number)?`, own+`mobile number`),
	KeyLinkedIn: whole(own + `(?:link to (?:your )?)?linkedin(?: (?:profile|url|link|handle|username|profile url|profile link))?`),
	KeyGitHub:   whole(own + `(?:link to (?:your )?)?github(?: (?:profile|url|link|handle|username|profile url|profile link))?`),
	KeyPortfolio: whole(
		own+`(?:link to (?:your )?)?(?:personal )?(?:website|site|portfolio)(?: (?:url|link))?`,
		own+`portfolio (?:website|site)(?: (?:url|link))?`,
		own+`personal url`,
	),
	KeySalary: whole(
		`(?:what (?:is|are) )?(?:your )?(?:(?:expected|desired|annual|gross|yearly|base) )*(?:salary|compensation|remuneration|pay|day rate|hourly rate|rate)(?: (?:expectations?|requirements?|range))?`,
	),
	KeyNotice: whole(
		own+`(?:current (?:company|employer|job|role) )?notice period(?: (?:at|with|in) your current (?:company|employer|job|role))?`,
		`how much notice (?:do you (?:need|have) to give|are you required to give)(?: (?:to )?your current employer)?`,
		own+`(?:earliest (?:possible )?start date|availability to start)`,
	),
	KeyRemotePreference: whole(
		own+`(?:preferred )?(?:remote )?work(?:ing)? (?:preference|arrangement|model|mode|setup|style)s?(?: `+modes+`)?`,
		`(?:do|would) you prefer (?:to work |working )?`+modes+`(?: work| working)?`,
		mode+`(?:(?: or| and)? `+mode+`)+(?: work| working)?(?: preference)?`,
	),
	KeyYearsExperience: whole(
		`how many years of (?:.+ )?experience do you have(?: .+)?`,
		`how many years have you (?:used|worked with|been using|been working with) .+`,
		own+`(?:total )?years of (?:professional |total |relevant |work )?experience`,
		own+`total (?:years of )?experience`,
	),
}

// A stored fact also answers these keys. narrowed says what the whole question
// must be for the first group, and the closed templates of namesNoPlace for
// work authorization and sponsorship, whose rules keep their key.
var (
	wholeInNarrowed = map[string]bool{
		KeyLocatedIn: true, KeyCountryTimezone: true, KeyCurrentTitle: true,
		KeyLocation: true, KeyCountry: true, KeyCity: true,
	}
	wholeInTemplates = map[string]bool{KeyAuthorization: true, KeySponsorship: true}
)

// AnswersFromProfile reports whether the resolver may fill a question with
// this label from a stored fact.
func AnswersFromProfile(label string) bool {
	key := Classify(label)
	_, ok := wholeForms[key]
	return ok || wholeInNarrowed[key] || wholeInTemplates[key] || key == KeyLanguageLevel
}

// LosesKey reports whether the fragment rules give the label a key that its
// whole form or narrowed takes away, so an answer reused by that key was for
// another question.
func LosesKey(label string) bool {
	return looseKey(label) != "" && Classify(label) == ""
}

// narrowed holds what a question must be as a whole to get the key its rule
// gives a part of it: a degree's country, "are you working in Berlin" or "in
// your current role" inside another question is not the candidate's. Such a
// question is left unread, never handed to a later rule to answer from another fact.
var narrowed = map[string]*regexp.Regexp{
	KeyLocatedIn:        regexp.MustCompile(`^(are|do) you\s+(currently\s+)?(located|based|living|residing|reside|live)\s*(in|from|out of)\s.+$`),
	KeyCountryTimezone:  regexp.MustCompile(`^(what is |what s )?(your )?(current )?(country and time ?zone|time ?zone and country)$|^(in )?(what|which) (country and time ?zone|time ?zone and country) (are|do) you (currently )?(located|based|living|residing|reside|live)( in)?$`),
	KeyCurrentTitle:     regexp.MustCompile(`^current (job )?title$|^(what is |what s )?(your )?current role$|^(what is |what s )?your present (job )?title$`),
	KeyAuthorization:    regexp.MustCompile(`(legally )?(authori[sz]ed|eligible|permitted|right) to work|work permit|work authori[sz]ation`),
	KeyRemotePreference: regexp.MustCompile(`remote|hybrid|onsite|on site|in office|work from home|working arrangement`),
	KeyCountry:          regexp.MustCompile(`^(what is |what s )?(your )?(current )?country of residence( (select|choose) one)?$|^(in )?(which|what) country (are|do) you (currently )?(located|based|living|residing|reside|live)( in)?$|^(in )?(which|what) country are you (currently )?in$|^(choose |select )?(the )?country (in which|where) you (are |re )?(currently )?(located|based|living|residing|reside|live)$|^(the )?country you (are |re )?(currently )?(located|based|living|residing)( in)?$`),
	KeyCity:             regexp.MustCompile(`^(what is |what s )?(your )?(current )?city of residence$|^(in )?(which|what) city (are|do) you (currently )?(located|based|living|residing|reside|live)( in)?$|^(the )?city you (are |re )?(currently )?(located|based|living)( in)?$`),
	KeyLocation:         regexp.MustCompile(`^(your )?(current )?(location|city|country)( (and|or|city|town|state|province|region|country))*$|^where (are|do) you (based|live|located)( (and|or|city|town|state|province|region|country))*$`),
}

// Classify maps a question to a canonical key, or "" when nothing matches or
// the first rule to match reads only a part of it. An unclassified question is
// not a failure: it still goes through the bank on its normalized text before
// any provider is consulted. A key a stored fact answers needs the whole
// question, so it never falls through to a later rule.
func Classify(question string) string {
	key, _ := classify(question)
	return key
}

// ReadInPart reports whether a rule reads a part of the question and not the
// whole of it, or the question mentions the current employer and asks neither
// its name nor the notice period. It has no key, and no rule after that one
// read it, so a stored answer is taken only for its very text.
func ReadInPart(question string) bool {
	_, inPart := classify(question)
	return inPart
}

// classify gives the first matching rule's key when the question as a whole
// is what that key needs: its pattern in narrowed, and its whole form. What
// Normalize would drop counts as text of the question, so a question holding
// such text is no whole question; a location gate reads its place names
// itself. inPart reports a key narrowed took away, or a mention of the current
// employer: only its name and the notice period are read past one.
func classify(question string) (key string, inPart bool) {
	key, inPart = classifyWhole(question)
	if key != KeyCurrentEmployer && key != KeyNotice && AboutCurrentEmployer(question) {
		return "", true
	}
	return key, inPart
}

func classifyWhole(question string) (key string, inPart bool) {
	if key = germanKey(question); key != "" {
		return key, false
	}
	if germanInPart(question) {
		return "", true
	}
	normalized := Normalize(question)
	key = firstKey(normalized)
	if whole, ok := narrowed[key]; ok && !whole.MatchString(normalized) {
		return "", true
	}
	if wholeInNarrowed[key] && key != KeyLocatedIn && dropsText(question) {
		return "", true
	}
	if form, factual := wholeForms[key]; factual && (dropsText(question) || !form.MatchString(normalized)) {
		return "", false
	}
	return key, false
}

var (
	employerWord = regexp.MustCompile(` (?:company|companies|employers?|organi[sz]ations?) `)
	currentWord  = regexp.MustCompile(` (?:current|currently|present|presently) `)
	yourEmployer = regexp.MustCompile(` your (?:company|employer|organi[sz]ation) `)

	employerLetters     = regexp.MustCompile(`company|companies|employer|organi[sz]ation`)
	currentLetters      = regexp.MustCompile(`current|present`)
	yourEmployerLetters = regexp.MustCompile(`your(?:company|employer|organi[sz]ation)`)
)

// AboutCurrentEmployer reports whether a question mentions the current
// company, employer or organisation: both words anywhere in it, or "your
// employer". What it asks about them is not read, so a wording that only
// looks like a mention costs the user a click, never a wrong answer. A tag may
// stand between two words or inside one, and so may a mark no reader sees or
// another script, so a question that holds any is also read as its letters
// alone, in several ways, and each word may be found in another of them.
func AboutCurrentEmployer(question string) bool {
	decoded := html.UnescapeString(question)
	text := " " + strings.Join(strings.FieldsFunc(readable(decoded), notLetter), " ") + " "
	current, employer, yours := currentWord.MatchString(text), employerWord.MatchString(text), yourEmployer.MatchString(text)
	read := func(letters string) {
		current = current || currentLetters.MatchString(letters)
		employer = employer || employerLetters.MatchString(letters)
		yours = yours || yourEmployerLetters.MatchString(letters)
	}
	joined := strings.ContainsFunc(decoded, func(r rune) bool {
		return unicode.In(r, unicode.Cf, unicode.Mn) || r > unicode.MaxASCII && unicode.IsLetter(r)
	})
	for _, markup := range []string{question, decoded} {
		if letters, tagged := shownLetters(markup); tagged || joined {
			read(letters)
		}
	}
	// Words in angle brackets are text of the question, and comparing drops them.
	// Whether some of it is a tag can be in doubt, so it is read both ways.
	strict := wordBreak.ReplaceAllString(realTag.ReplaceAllString(decoded, ""), "")
	for _, kept := range []string{strict, looseTag.ReplaceAllString(decoded, "")} {
		if joined || kept != decoded {
			read(strings.Join(strings.FieldsFunc(readable(kept), notLetter), ""))
		}
	}
	return yours || current && employer
}

// shownLetters is the text a browser shows for markup, letters alone, and
// whether it holds any tag or comment.
func shownLetters(markup string) (letters string, tagged bool) {
	var text strings.Builder
	tokens := html.NewTokenizer(strings.NewReader(markup))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return strings.Join(strings.FieldsFunc(readable(text.String()), notLetter), ""), tagged
		case html.TextToken:
			text.WriteString(tokens.Token().Data)
		default:
			tagged = true
		}
	}
}

func notLetter(r rune) bool { return !unicode.IsLetter(r) }

// EmployerQuestion reports a question that mentions the current employer and
// asks neither its name nor the notice period. Only the user's approved answer
// to its very text answers it, and that answer is for no other question.
func EmployerQuestion(question string) bool {
	return AboutCurrentEmployer(question) && ReadInPart(question)
}

// NamesEmployer reports a question for the current employer's name. An option
// that only holds the name is another company: "Northstar" is not "Star".
func NamesEmployer(question string) bool { return Classify(question) == KeyCurrentEmployer }

// FitsEmployer reports whether what a name was fitted to is that very name and,
// where there are options, one of them: "Smith, Jones" is not two companies.
func FitsEmployer(fitted, name string, options []string) bool {
	same := func(option string) bool { return SameAnswer(option, name) }
	return same(fitted) && (len(options) == 0 || slices.ContainsFunc(options, same))
}

// DroppedTextOnly reports a label that narrowed takes for a whole question
// and that holds text comparing drops: the whole-label rule leaves it unread.
func DroppedTextOnly(label string) bool {
	normalized := Normalize(label)
	key := firstKey(normalized)
	return wholeInNarrowed[key] && key != KeyLocatedIn && narrowed[key].MatchString(normalized) && dropsText(label)
}

// looseKey is the key of a German wording, or of the first rule a fragment of
// the question matches.
func looseKey(question string) string {
	if key := germanKey(question); key != "" || germanInPart(question) {
		return key
	}
	return firstKey(Normalize(question))
}

func firstKey(normalized string) string {
	if normalized == "" {
		return ""
	}
	for _, r := range rules {
		if r.pattern.MatchString(normalized) {
			return r.key
		}
	}
	return ""
}

// tagPattern is a tag a label is written with. Anything else in angle brackets
// is text of the question.
const tagPattern = tagNames + `(?:\s+[a-z-]+=(?:"[^"]*"|'[^']*'|[^\s"'>]+))*\s*/?>`

const tagNames = `</?(?:a|abbr|b|br|code|div|em|font|h[1-6]|i|label|li|ol|p|small|span|strong|sub|sup|u|ul)`

// looseEnd ends a tag whatever stands in it: "<b hidden>", but also "<a friend>".
const looseEnd = `(?:[\s/](?:"[^"]*"|'[^']*'|[^<>])*)?>`

var (
	markup  = regexp.MustCompile(`^` + tagPattern + `$`)
	realTag = regexp.MustCompile(`(?is)<!--.*?-->|` + tagPattern)
	// wordBreak may stand inside a word, and comparing does not know it.
	wordBreak = regexp.MustCompile(`(?i)</?wbr` + looseEnd)
	looseTag  = regexp.MustCompile(`(?is)<!--.*?-->|` + tagNames + looseEnd + `|</?wbr` + looseEnd)
)

// dropsText reports whether Normalize would drop words of the question, which
// no whole form may lose: "Email 日本語" and "Email <referee>" are not "Email".
func dropsText(question string) bool {
	for _, tag := range tagStripper.FindAllString(question, -1) {
		if !markup.MatchString(strings.ToLower(tag)) {
			return true
		}
	}
	for _, r := range tagStripper.ReplaceAllString(question, " ") {
		if r > unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r)) {
			return true
		}
	}
	return false
}

// roleFamilies are ordered so a compound title resolves to its dominant family;
// "senior devops engineer" is devops, not a generic engineering role.
var roleFamilies = []struct {
	family string
	terms  []string
}{
	{"devops", []string{"devops", "sre", "site reliability", "platform engineer", "infrastructure", "cloud engineer", "kubernetes"}},
	{"data", []string{"data engineer", "data scientist", "machine learning", "ml engineer", "analytics", "data analyst", "ai engineer"}},
	{"mobile", []string{"android", "ios", "mobile", "react native", "flutter"}},
	{"qa", []string{"qa", "quality assurance", "test engineer", "sdet", "automation tester"}},
	{"security", []string{"security", "appsec", "penetration", "infosec"}},
	{"management", []string{"engineering manager", "team lead", "tech lead", "head of", "director", "cto", "vp of"}},
	{"fullstack", []string{"full stack", "fullstack", "full-stack"}},
	{"frontend", []string{"frontend", "front end", "front-end", "ui engineer", "react developer", "angular", "vue"}},
	{"backend", []string{"backend", "back end", "back-end", "server side", "api engineer"}},
	{"engineering", []string{"software engineer", "developer", "programmer", "architect"}},
	{"product", []string{"product manager", "product owner", "business analyst"}},
	{"design", []string{"designer", "ux", "ui designer"}},
}

// RoleGeneral is the role family of a title no family's terms match.
const RoleGeneral = "general"

// RoleFamily buckets a job title so an answer written for one backend role can
// be reused for the next one. Returns RoleGeneral when nothing matches.
func RoleFamily(title string) string {
	v := strings.ToLower(strings.TrimSpace(title))
	if v == "" {
		return RoleGeneral
	}
	// Word boundaries are required, not optional: plain substring matching reads
	// "Contractor" as "cto" and files a backend engineer under management.
	haystack := " " + spaces.ReplaceAllString(v, " ") + " "
	for _, candidate := range roleFamilies {
		for _, term := range candidate.terms {
			if containsTerm(haystack, term) {
				return candidate.family
			}
		}
	}
	return RoleGeneral
}

// TechnologySignature extracts a sorted, de-duplicated technology list from job
// text, capped at limit. Sorting is what makes it comparable across postings.
func TechnologySignature(limit int, texts ...string) []string {
	return technology.Signature(limit, texts...)
}

// containsTerm reports whether a term appears as a whole word.
func containsTerm(haystack, term string) bool { return technology.Count(haystack, term) > 0 }

// Overlap scores how similar two technology signatures are, from 0 to 1. It is
// the ranking signal for reusing an answer written for a "similar" role.
func Overlap(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	set := make(map[string]bool, len(a))
	for _, v := range a {
		set[v] = true
	}
	shared := 0
	for _, v := range b {
		if set[v] {
			shared++
		}
	}
	smaller := len(a)
	if len(b) < smaller {
		smaller = len(b)
	}
	return float64(shared) / float64(smaller)
}
