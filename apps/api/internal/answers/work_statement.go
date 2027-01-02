package answers

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"jobpilot/core/api/internal/models"
)

// The phrases that answer an authorization question with a yes, and a
// sponsorship question with a no.
var (
	authorizedPhrases = phrasesOf("authorized to work", "authorised to work", "eligible to work", "right to work",
		"no sponsorship", "no visa required", "no work permit required")
	unsponsoredPhrases = phrasesOf("no sponsorship", "without sponsorship", "not require sponsorship", "no visa required", "no work permit required").lasting()
)

// deniedNeed is what a statement may deny without taking anything back: a
// need for sponsorship, a visa or a permit, and restrictions. A residence card
// or permit is no doubt either.
var deniedNeed = func() *regexp.Regexp {
	const (
		always  = `(?:now|currently|today|at present) (?:or|and) in (?:the )?future`
		filler  = `(?:(?:` + always + `|in (?:the )?future|any|a|the|for|of|visa|work|employment|employer|further) )*`
		paper   = `(?:sponsorship|visas?|(?:work )?permits?)`
		papers  = filler + paper + `(?:(?:, | or | and |/)` + filler + paper + `)*`
		never   = `(?:not (?:and|or|nor) (?:do |does |will |would )?)?(?:not|never|no longer)`
		unasked = `(?: is| are)? (?:required|needed|necessary)`
	)
	return regexp.MustCompile(`(?i)\b(?:` + strings.Join([]string{
		`(?:will |would )?` + never + ` ` + filler + `(?:need|require)(?:ing)? ` + papers,
		papers + `:?(?: is| are)? ` + never + ` (?:required|needed|necessary)`,
		`(?:needs?|needing|requires?|requiring) no ` + papers,
		`without (?:(?:the )?need |needing |requiring )?` + papers,
		`no (?:need )?` + papers + unasked,
		`no (?:need )?` + filler + `sponsorship`,
		`(?:no|without)(?: any)? (?:time )?(?:restrictions?|limitations?|limits?)`,
		`residen(?:ce|cy) (?:card|permit)`,
	}, "|") + `)(?: ` + always + `)?\b`)
}()

// denied stands where deniedNeed was.
const denied = "§"

// presentNeed is a denied need called a current one right beside it.
var presentNeed = regexp.MustCompile(`(?i)\bcurrently\P{L}*` + denied + `|` + denied + `\P{L}*currently\b`)

// A statement about the present says nothing of the future that a sponsorship
// question may ask about, unless it opens with where the candidate is or may
// work today and goes on to something else.
var (
	present = regexp.MustCompile(`(?i)\bcurrently\b`)
	opening = regexp.MustCompile(`(?i)^(?:i am |i'm )?currently (?:(?:based|living|located|resident|authori[sz]ed to work|eligible to work) )?in [\p{L} ]+[,;] `)
)

// harmless is what limits nothing as a whole, though a word of it alone could:
// "for any employer" is open, "for my employer" is not.
var harmless = regexp.MustCompile(`(?i)\b(?:` + strings.Join([]string{
	`(?:can|(?:able|free) to)(?: (?:legally|lawfully|already|also))? work`,
	`(?:for|at|with) (?:any |all |every )?(?:employers?|compan(?:y|ies)|jobs?|roles?|positions?)`,
	`(?:for|in) (?:me|work|employment|any employment)`,
	`(?:eligible|entitled) for (?:work|employment)`,
	`currently (?:(?:legally|lawfully|fully) )?(?:authori[sz]ed|eligible|entitled|permitted|allowed|based|living|located|working in|resident|in|an?)`,
	`currently (?:have|hold) (?:the|a|full) (?:full )?(?:legal )?right`,
	`employment (?:authori[sz]ation|eligibility)`,
	`full[- ]time|green card`,
	`(?:the rest|the whole|all|this part) of (?:the )?(?:eu|eea|european union|europe|uk|country|world)`,
}, "|") + `)\b`)

// heldCitizenship is a nationality the software does not know by name, where
// its place says that it is one: "Swiss citizen", "British/Irish passport".
var heldCitizenship = regexp.MustCompile(`\p{Lu}[\p{L}\p{M}]*(?:(?: and | or |/|-)\p{Lu}[\p{L}\p{M}]*)*(?i:(?: dual)? (?:citizen(?:s|ship)?|nationals?|nationality|passport)\b)`)

// doubt is a word that denies, limits or postpones what stands beside it,
// however it is capitalised. Which phrase it is about is not read: any of them
// leaves the statement to the candidate.
var doubt = regexp.MustCompile(`(?i)\?|\b(?:` + strings.Join([]string{
	`no|not|nor|never|neither|none|nobody|nothing|without|cannot|unable|impossible|illegal(?:ly)?`,
	`(?:ca|wo|do|does|did|is|are|have|has)nt`,
	`(?:un|non)[- ]?authori[sz]ed|ineligible|(?:un|in|non)[- ]eligible`,
	`lost|lose|lacks?|lacking|denied|refused|rejected|revoked|withdrawn|cancell?ed|suspended|paused|on hold|invalid|prohibited|forbidden|barred`,
	`restrict(?:ed|ions?)|limit(?:s|ed|ations?)?|conditions?|conditional(?:ly)?|provisional(?:ly)?|subject|provided|only|except|excluding`,
	`expire[sd]?|expiring|end(?:s|ed|ing)|pending|await(?:ing)?|waiting|applied|applying`,
	`until|till|unless|if|once|when|while|after|before|later|yet|soon|start(?:s|ing)?|temporar(?:y|ily)|interim|part[- ]time|(?:hour|day|week|month|year)s?`,
	`(?:for|at) (?:now|present|the (?:moment|present|time being))|(?:from|in|as of|on|by) (?:\d+|` + dates + `)`,
	`will|would|could|might|should|was|were|had|former(?:ly)?|previously`,
	`under|appeal\w*|reviews?|disputed?|contested|doubt\w*|progress|process\w*`,
	`needs?|needed|needing|requires?|required|requiring|requirements?|sponsor\w*|visas?|permits?|unclear|unsure|unknown|maybe|perhaps|possibly`,
}, "|") + `)\b`)

const dates = `spring|summer|autumn|winter|easter|christmas|jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?`

// plainWords are the words a statement may hold beside the phrase and still
// decide, with the countries the software knows and names where a name stands.
// No list of doubts is complete, so any other word leaves it to the candidate,
// and so do "for", "currently", "employer" and the like outside harmless: they
// set a limit.
var plainWords = func() map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.Fields(`
		yes i m ve am is are have has hold holds holder do does and or also both as well by with on to of the a an any all every it my this that
		in within across throughout inside anywhere everywhere wherever where here there live based living located born from at
		authorized authorised authorization authorisation eligible eligibility entitled allowed permitted right rights status work working
		legal legally full fully lawful lawfully valid already permanent permanently unrestricted unlimited indefinite indefinitely
		citizen citizens citizenship national nationality dual passport resident residence residency card born settled leave remain
		country countries state states member region area location whole european economic eu eea non u s k e`) {
		out[word] = true
	}
	for country := range knownCountries {
		for _, word := range strings.Fields(country) {
			out[word] = true
		}
	}
	for alias := range countryAliases {
		for _, word := range strings.Fields(alias) {
			out[word] = true
		}
	}
	return out
}()

var anyWord = regexp.MustCompile(`[\p{L}\p{M}\p{N}]+`)

// placeBefore are the words a place follows, and placeStarts those its name
// may begin with.
var (
	placeBefore = map[string]bool{"in": true, "within": true, "across": true, "throughout": true}
	placeStarts = map[string]bool{"New": true, "North": true, "South": true, "Northern": true}
)

// plain reports whether text holds only plainWords and, where names can be
// told by their capitals, names of places: right after a word a place follows,
// or joined to one by "and" or "or".
func plain(text string, named bool) bool {
	place, listed, end := false, false, 0
	for _, at := range anyWord.FindAllStringIndex(text, -1) {
		word, gap := text[at[0]:at[1]], text[end:at[0]]
		end = at[1]
		if gap != " " && gap != "-" {
			place, listed = false, false
		}
		first, _ := utf8.DecodeRuneInString(word)
		capital := unicode.IsUpper(first)
		switch {
		case !plainWords[strings.ToLower(word)]:
			if !named || !capital || !place {
				return false
			}
			listed = true
		case capital:
			place, listed = place && placeStarts[word], place
		case word == "and" || word == "or":
			place, listed = listed, false
		case word != "the":
			place, listed = placeBefore[word], false
		}
	}
	return true
}

var apostrophes = strings.NewReplacer("’", "'", "‘", "'", "`", "'", "´", "'")
var contracted = regexp.MustCompile(`(?i)n't\b`)

// phrases are what a statement is searched for.
type phrases struct {
	all   []string
	whole *regexp.Regexp
	// later is set when the question may ask about the future too.
	later bool
}

func phrasesOf(all ...string) phrases {
	return phrases{all: all, whole: regexp.MustCompile(`(?i)\b(?:` + strings.Join(all, "|") + `)\b`)}
}

func (p phrases) lasting() phrases {
	p.later = true
	return p
}

// says reports whether the stored work authorization statement says one of the
// phrases outright: as it stands, in whole words, with nothing else in it that
// denies or limits it. doubted says that it holds one, however spaced, and
// does not say it outright, or holds none and is not plain.
func (p phrases) says(statement string) (outright, doubted bool) {
	holds := func(text string) bool {
		return slices.ContainsFunc(p.all, func(phrase string) bool { return strings.Contains(strings.ToLower(text), phrase) })
	}
	spaced := strings.Join(strings.Fields(statement), " ")
	text := contracted.ReplaceAllString(apostrophes.Replace(spaced), " not")
	rest := deniedNeed.ReplaceAllString(text, denied)
	if presentNeed.MatchString(rest) || p.later && strings.Contains(rest, denied) && present.MatchString(opening.ReplaceAllString(rest, "")) {
		return false, true
	}
	rest = harmless.ReplaceAllString(rest, "·")
	said := p.whole.FindAllString(text, -1)
	// In a heading or in capitals, every word looks like a name.
	named := !slices.ContainsFunc(said, func(phrase string) bool { return strings.ToLower(phrase[1:]) != phrase[1:] })
	if doubt.MatchString(rest) || !plain(heldCitizenship.ReplaceAllString(rest, "·"), named) {
		return false, true
	}
	return len(said) > 0 && holds(statement), len(said) == 0 && holds(spaced)
}

// StatementLeavesOpen reports a question whose answer the profile's work
// authorization statement leaves to the candidate: only their answer to that
// very question stands.
func StatementLeavesOpen(question string, p models.Profile) bool {
	return statementUnsettled(Classify(question), p)
}

// AsksWorkStatement reports a question the work authorization statement is
// about.
func AsksWorkStatement(question string) bool {
	key := Classify(question)
	return key == KeyAuthorization || key == KeySponsorship
}

// statementUnsettled reports an authorization or sponsorship question whose
// answer the statement speaks of or against without giving it outright. Only
// the candidate can settle it.
func statementUnsettled(key string, p models.Profile) bool {
	doubted := false
	switch key {
	case KeyAuthorization:
		_, doubted = authorizedPhrases.says(p.WorkAuthorization)
	case KeySponsorship:
		_, doubted = unsponsoredPhrases.says(p.WorkAuthorization)
	}
	return doubted
}
