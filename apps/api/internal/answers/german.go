package answers

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// German wordings of three questions: a language level, where the candidate
// lives, and how they found the employer. As with a whole form, the wording
// must be all of the question; any other German text stays unread, and with
// it unanswered. Only a language and a place are free text, and a place is a
// few words, so that no second question passes for one.
var (
	germanLevelAsk = regexp.MustCompile(`^(?:(?:sprichst du|sprechen sie) (\pL+)|(?:hast du|haben sie|verfügst du über|verfügen sie über) (\pL+?)-?kenntnisse)` +
		`(?: (?:mindestens )?auf (?:mindestens )?(?:dem )?(?:niveau )?([abc][12])(?: ?(?:/|-|oder|bis) ?([abc][12]))?(?:[ -]?niveau)?(?: oder (?:höher|besser))?)?$`)
	germanPlaceAsk = regexp.MustCompile(`^(?:(?:(?:hast du|haben sie)` + germanNow + ` (?:einen|deinen|ihren)|(?:ist|liegt|befindet sich) (?:dein|ihr))` +
		`(?: (?:festen?|fester|ständigen?|ständiger))? (?:haupt)?(?:wohnsitz|wohnort)` + germanNow +
		`|(?:wohnst du|wohnen sie|lebst du|leben sie)` + germanNow + `) in (` + germanPlace + `(?:(?:,| ?/| oder) ?` + germanPlace + `)*)$`)
	germanSourceAsk = regexp.MustCompile(`^(?:(?:wo|wie|wodurch|woher) (?:bist du|sind sie) auf ` + germanVacancy + ` aufmerksam geworden` +
		`|(?:wo|wie|woher|wodurch) (?:hast du|haben sie) (?:von|über) ` + germanVacancy + ` (?:erfahren|gehört)` +
		`|woher (?:kennst du|kennen sie) uns)$`)
	// germanSourceFrame is in the letters of every question of that kind, also
	// of one that says more, is numbered or names another employer. A mark a tag
	// parts from its letter is not among them.
	germanSourceFrame = regexp.MustCompile(`(?:wo|wie).*(?:aufmerksamgeworden|erfahren|geh(?:ö|oe?)rt|kennstdu|kennensie)`)
)

const (
	germanNow     = `(?: (?:aktuell|derzeit|zurzeit|momentan))?`
	germanPlace   = `[\pL.'-]+(?: [\pL.'-]+){0,3}`
	germanVacancy = `(?:uns|unser(?:e|em|en|er)? (?:unternehmen|firma|team|` + germanPosting + `)|(?:die|der|das|dem|diese|dieser|dieses|diesem) ` + germanPosting + `)`
	germanPosting = `(?:stelle|position|rolle|stellenanzeige|stellenausschreibung|ausschreibung|stellenangebot|jobangebot)`
)

// umlauts joins a letter and the mark that some forms write apart.
var umlauts = strings.NewReplacer("a\u0308", "ä", "o\u0308", "ö", "u\u0308", "ü")

// germanText is a question as the German wordings are written: in lowercase
// with single spaces, without markup and the marks at its end. Everything
// else in it stays, so a question that says more matches none of them.
func germanText(question string) string {
	text := strings.ToLower(realTag.ReplaceAllString(question, " "))
	text = umlauts.Replace(strings.Join(strings.Fields(text), " "))
	return strings.TrimRight(text, " ?*:.")
}

// germanKey is the key of a question in one of the German wordings, or "". A
// question with a comment in its markup may hold more than is shown, so it is
// only read in part.
func germanKey(question string) string {
	if strings.Contains(question, "<!--") {
		return ""
	}
	return germanWording(question)
}

func germanWording(question string) string {
	text := germanText(question)
	switch {
	case germanPlaceAsk.MatchString(text):
		return KeyLocatedIn
	case germanSourceAsk.MatchString(text):
		return KeyReferralSource
	}
	if _, _, asked := askedLevel(text); asked {
		return KeyLanguageLevel
	}
	return ""
}

// germanInPart reports a German question that is no more than read in part: no
// other rule may read words inside it, and only the answer saved for its very
// text is an answer to it, as that answer is to no other question. However its
// spaces and letters are written, "wie&nbsp;bist du" too, it is one, and so it
// is with a tag between two words or inside one. Whether something in angle
// brackets is a tag can be in doubt, so it is read both ways.
func germanInPart(question string) bool {
	if germanKey(question) != "" {
		return false
	}
	shown := umlauts.Replace(strings.ToLower(decoded(question)))
	if germanWording(shown) != "" {
		return true
	}
	letters, _ := shownLetters(shown)
	read := []string{letters}
	for _, kept := range []string{shown, realTag.ReplaceAllString(shown, ""), looseTag.ReplaceAllString(shown, "")} {
		read = append(read, strings.Join(strings.FieldsFunc(readable(kept), notLetter), ""))
	}
	return slices.ContainsFunc(read, germanSourceFrame.MatchString)
}

var unseen = regexp.MustCompile(`\p{Cf}+`)

// decoded is a text as a page shows it: its entities read, also where they are
// written twice, and without characters that show nothing.
func decoded(text string) string {
	for range 3 {
		text = html.UnescapeString(text)
	}
	return unseen.ReplaceAllString(text, "")
}

// Carries reports whether an answer saved for one question may answer another
// when either is in a German wording or read in part; it leaves all others to their own rules.
// Between two texts it does so only where both ask how the candidate found the
// employer, and from one language to the other only where the form offers the
// answer as an option. What is sent says what was saved and no more (says).
func Carries(savedFor, asked, saved, fitted string, options []string) (kind, says bool) {
	from, to := germanKey(savedFor) != "", germanKey(asked) != ""
	if !from && !to && !germanInPart(savedFor) && !germanInPart(asked) {
		return true, true
	}
	kind = SameQuestion(savedFor, asked) ||
		asksSource(savedFor) && asksSource(asked) && (from == to || len(options) > 0)
	return kind, SaysSaved(fitted, saved)
}

func asksSource(question string) bool { return Classify(question) == KeyReferralSource }

// decision words a stored yes or no in the question's own language.
func decision(question string, yes bool) string {
	switch german := germanKey(question) != ""; {
	case german && yes:
		return "Ja"
	case german:
		return "Nein"
	case yes:
		return "Yes"
	}
	return "No"
}

// languageNames maps the German name of a language onto the English one.
var languageNames = map[string]string{
	"deutsch": "german", "englisch": "english", "französisch": "french", "spanisch": "spanish", "italienisch": "italian",
	"portugiesisch": "portuguese", "niederländisch": "dutch", "polnisch": "polish", "rumänisch": "romanian",
	"tschechisch": "czech", "ungarisch": "hungarian", "dänisch": "danish", "schwedisch": "swedish",
	"türkisch": "turkish", "russisch": "russian", "ukrainisch": "ukrainian",
}

const nativeLevel = "native"

// askedLevel reads the language a question asks about and the lowest level
// that will do, "" when it names none.
func askedLevel(text string) (language, level string, ok bool) {
	match := germanLevelAsk.FindStringSubmatch(text)
	if match == nil {
		return "", "", false
	}
	language, ok = languageNames[match[1]+match[2]]
	level = match[3]
	if match[4] != "" {
		level = min(level, match[4])
	}
	return language, level, ok
}

// levelWords may stand beside a language and its level and change neither.
var levelWords = map[string]bool{
	"cefr": true, "level": true, "niveau": true, "ger": true, "fluent": true, "fließend": true, "advanced": true,
	"intermediate": true, "upper": true, "proficient": true, "native": true, "speaker": true, "mother": true, "tongue": true,
	"muttersprache": true, "muttersprachler": true, "certified": true, "zertifiziert": true,
}

// speaksAt compares the levels a profile states for a language with the one a
// question asks for. An entry that says anything else ("learning", "non-native",
// two languages, "<B2", "C1?") or levels on both sides of the one asked for settle nothing.
func speaksAt(question string, languages []string) (yes, ok bool) {
	language, asked, found := askedLevel(germanText(question))
	if !found || asked == "" {
		return false, false
	}
	var stated []string
	for _, entry := range languages {
		words := strings.FieldsFunc(umlauts.Replace(strings.ToLower(entry)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		named := func(word string) bool { return word == language || languageNames[word] == language }
		if !slices.ContainsFunc(words, named) {
			continue
		}
		if !plainEntry.MatchString(entry) {
			return false, false
		}
		for _, word := range words {
			switch {
			case named(word):
			case levelCode.MatchString(word):
				stated = append(stated, word)
			case levelWords[word]:
				// "Native" sorts after every level, "c2" included.
				if word == nativeLevel || strings.HasPrefix(word, "muttersprach") {
					stated = append(stated, nativeLevel)
				}
			default:
				return false, false
			}
		}
	}
	if len(stated) == 0 {
		return false, false
	}
	yes = slices.Min(stated) >= asked
	return yes, yes || slices.Max(stated) < asked
}

var (
	levelCode = regexp.MustCompile(`^[abc][12]$`)
	// plainEntry holds no sign that changes what a level says.
	plainEntry = regexp.MustCompile(`^[\pL\pM\pN\s().,:/–—-]+$`)
)

// germanPlaces are the names German gives places that places.go knows.
// "Georgien" is left out, since the profile's "Georgia" may be the state, and
// "Großbritannien", which is not all of the United Kingdom.
var germanPlaces = map[string]string{
	"deutschland": "germany", "österreich": "austria", "schweiz": "switzerland", "frankreich": "france",
	"italien": "italy", "spanien": "spain", "niederlande": "netherlands", "niederlanden": "netherlands", "belgien": "belgium",
	"luxemburg": "luxembourg", "polen": "poland", "tschechien": "czechia", "slowakei": "slovakia", "slowenien": "slovenia",
	"ungarn": "hungary", "rumänien": "romania", "bulgarien": "bulgaria", "kroatien": "croatia", "griechenland": "greece",
	"dänemark": "denmark", "schweden": "sweden", "finnland": "finland", "norwegen": "norway", "irland": "ireland",
	"estland": "estonia", "lettland": "latvia", "litauen": "lithuania",
	"vereinigtes königreich": "united kingdom", "vereinigten königreich": "united kingdom", "türkei": "turkey",
	"vereinigte staaten": "united states", "vereinigten staaten": "united states",
	"europa": "europe", "europäische union": "european union", "europäischen union": "european union", "ewr": "eea",
}

var (
	germanArticle = regexp.MustCompile(`^(?:in )?(?:(?:der|dem|den|die|das) )?`)
	germanOr      = regexp.MustCompile(`\s*(?:/|\boder\b)\s*`)
)

// englishGate is a German location gate, and the location it is asked of, as
// the English readings take them. A name with no English one keeps its own.
func englishGate(question, location string) (string, string) {
	match := germanPlaceAsk.FindStringSubmatch(germanText(question))
	if match == nil {
		return question, location
	}
	english := func(place string) string {
		place = strings.TrimSpace(place)
		if name, known := germanPlaces[strings.ToLower(umlauts.Replace(place))]; known {
			return name
		}
		return place
	}
	var alternatives []string
	for _, alternative := range germanOr.Split(match[1], -1) {
		parts := strings.Split(alternative, ",")
		for i, part := range parts {
			parts[i] = english(germanArticle.ReplaceAllString(strings.TrimSpace(part), ""))
		}
		alternatives = append(alternatives, strings.Join(parts, ", "))
	}
	written := strings.Split(location, ",")
	written[len(written)-1] = english(written[len(written)-1])
	return "Are you based in " + strings.Join(alternatives, " or ") + "?", strings.Join(written, ",")
}
