// Package answers resolves application questions to reusable answers.
//
// Everything in this file is deterministic: normalisation, canonical question
// keys, role families, and technology signatures never call a model. They are
// what makes the answer bank cheap - an unseen question is classified locally,
// and only a genuine miss reaches a provider.
package answers

import (
	"regexp"
	"strings"
	"unicode"

	"jobpilot/core/api/internal/technology"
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

// wholeForms holds every key a stored fact can answer. A fragment of such a
// question proves nothing: "Phone number of your manager" holds "phone" and
// asks for someone else's. So the key stands only when the whole question is a
// label for the fact or asks for the candidate's own value. A form ends in
// free text only where the question names a place, an employer or a skill.
var wholeForms = map[string]*regexp.Regexp{
	KeyFullName:  whole(own + `(?:full |legal |first and last )?name`),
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
	KeyLocatedIn: whole(`(?:are|do) you (?:currently )?(?:located|based|living|residing|reside|live|work(?:ing)?) ?(?:in|from|out of) .+`),
	KeyCurrentEmployer: whole(
		`(?:(?:who is|what is|(?:what is )?(?:the )?name of) )?(?:your )?(?:current|present) (?:employer|company)(?: name)?(?: organi[sz]ation(?: name)?)?`,
	),
	KeyCurrentTitle: whole(own + `(?:current|present) (?:job )?(?:title|role)`),
	KeyCountryTimezone: whole(
		`(?:` + own + `|what |which )(?:country and time ?zone|time ?zone and country)(?: (?:are|do) you (?:currently )?(?:based|located|living|live|work|working)(?: in)?)?`,
	),
	KeySpokenLanguages: whole(
		`select (?:all )?(?:of )?(?:the )?languages (?:that )?you speak(?: fluently)?`,
		`(?:which|what) languages do you speak(?: fluently)?`,
		`languages you speak(?: fluently)?`,
	),
	KeyEmail: whole(own + `e ?mail(?: address)?`),
	KeyPhone: whole(own+`(?:mobile |cell |contact )?(?:tele)?phone(?: number)?`, own+`mobile number`),
	KeyLocation: whole(
		own+`(?:current )?(?:location|city|country|city (?:and )?country|location city(?: (?:and )?country)?)`,
		`where (?:are|do) you (?:based|live|located)`,
	),
	KeyCountry: whole(
		own+`(?:current )?country of residence`,
		`(?:(?:choose|select|indicate) (?:the|your) )?country (?:in which|where) you (?:are |re )?(?:currently )?(?:located|based|living|residing|live|reside|work)`,
		`(?:in )?(?:which|what) country (?:do you (?:currently )?(?:live|reside|work)|are you (?:currently )?(?:located|based|living|residing))(?: in)?`,
	),
	KeyCity: whole(
		own+`(?:current )?city of residence`,
		`(?:in )?(?:which|what) city (?:do you (?:currently )?(?:live|reside|work)|are you (?:currently )?(?:located|based|living))(?: in)?`,
	),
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
	KeySponsorship: whole(
		`(?:will|do|would) you (?:(?:now or in (?:the )?future|currently) )?(?:require|need) (?:(?:a )?(?:work )?visa sponsorship|sponsorship(?: for (?:a |an )?(?:employment |work )?visa)?)` +
			`(?: (?:now or in (?:the )?future|in (?:the )?future))?` +
			`(?: to (?:remain|stay|work|continue working|continue to work) in (?:your (?:current )?(?:location|country)|your country of residence))?`,
	),
	KeyAuthorization: whole(
		`are you (?:(?:currently|legally|lawfully) )*(?:authori[sz]ed|eligible|permitted) to work(?: (?:lawfully|legally|full time))* (?:here|in .+)`,
		`do you have (?:the |a )?(?:legal )?right to work (?:here|in .+)`,
		`(?:`+own+`|which (?:best )?describes your )work authori[sz]ation(?: status)?`,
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

// AnswersFromProfile reports whether the resolver may fill a question with
// this label from a stored fact.
func AnswersFromProfile(label string) bool {
	_, ok := wholeForms[Classify(label)]
	return ok
}

// LosesKey reports whether a whole form takes away the key the fragment rules
// give the label, so an answer reused by that key was for another question.
func LosesKey(label string) bool {
	return looseKey(label) != "" && Classify(label) == ""
}

// Classify maps a question to a canonical key, or "" when nothing matches. An
// unclassified question is not a failure: it still goes through the bank on its
// normalized text before any provider is consulted. A key a stored fact
// answers needs the whole question, so it never falls through to a later rule.
func Classify(question string) string {
	key := looseKey(question)
	form, factual := wholeForms[key]
	if !factual {
		return key
	}
	if !dropsText(question) && form.MatchString(Normalize(question)) {
		return key
	}
	return ""
}

// looseKey is the key of the first rule a fragment of the question matches.
func looseKey(question string) string {
	normalized := Normalize(question)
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

// markup is a tag a label is written with. Anything else in angle brackets
// is text of the question.
var markup = regexp.MustCompile(`^</?(?:a|abbr|b|br|code|div|em|font|h[1-6]|i|label|li|ol|p|small|span|strong|sub|sup|u|ul)(?:\s+[a-z-]+=(?:"[^"]*"|'[^']*'|[^\s"'>]+))*\s*/?>$`)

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

// RoleFamily buckets a job title so an answer written for one backend role can
// be reused for the next one. Returns "general" when nothing matches.
func RoleFamily(title string) string {
	v := strings.ToLower(strings.TrimSpace(title))
	if v == "" {
		return "general"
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
	return "general"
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
