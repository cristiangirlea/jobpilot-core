package answers

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

func TestNamesNoPlace(t *testing.T) {
	for _, question := range []string{
		"Work authorization",
		"Are you authorized to work?",
		"Are you legally authorized to work in the country where this job is based?",
		"Are you authorised to work in your country of residence?",
		"Will you in the future require visa sponsorship?",
		"Will you now or in the future require visa sponsorship?",
		"  Are you eligible to work here?  ",
	} {
		if !namesNoPlace(question, nil) {
			t.Errorf("namesNoPlace(%q) = false; it is one template", question)
		}
	}
	for _, question := range []string{
		"", "   ", "?", "...", "(optional)",
		"Do you have the right to work in this region?",
		// A conjunction, a second sentence, or text that is not plain words.
		"Will you now or later require visa sponsorship?",
		"Do you need sponsorship? (required)",
		"  Are you eligible to work here?*  ",
		"Work authorization. Are you authorized to work?",
		"Do you have the right to work in this region &amp; country?",
		"Are you authorized to work in the US?",
		"Are you authorized to work in the U.S.?",
		"Are you authorized to work for us?",
		"Are you authorized to work in Peru?",
		"Do you hold a Canadian work permit?",
		"Are you authorized to work in Bosnia and Herzegovina?",
		"Are you eligible to work without sponsorship?",
		"Are you not authorized to work?",
		"Are you authorized to work in the following countries?",
		"Are you a citizen or permanent resident?",
		"Do you require H-1B sponsorship?",
		// A country code that is also a generic word.
		"Are you authorized to work in IN?",
		"Do you have the right to work in IT?",
		"Work authorization for CAN",
		"WORK AUTHORIZATION FOR CAN",
		"ARE YOU AUTHORIZED TO WORK IN CAN?",
		"are you authorized to work in it?",
		"Do you need sponsorship for BE?",
		"Are you authorized to work AT the company?",
		"WORK AUTHORIZATION (CAN)",
		"work authorization (can)",
		"ARE YOU ELIGIBLE TO WORK HERE?",
		"Are you authorized to work IN the country where this job is based?",
		"Which country are you authorized to work in?",
		"Are you authorized to work in?",
		"Do you have a work permit for it",
		"Do you have a work permit for it now?",
		"Are you authorized to work in can now?",
		"Are you eligible to work where we are",
		"Can",
		// What Normalize would drop may have been a place.
		"Are you authorized to work in 日本?",
		"Are you authorized to work in България?",
		"Are you authorized to work in <Canada>?",
		"<p>Work authorization</p>",
		"Are you authorized to work in &#26085;&#26412;?",
		// A flag, a symbol or a typographic mark is no word either.
		"Are you authorized to work in 🇨🇦?",
		"Are you authorized to work → here?",
		"Are you authorized to work in your country’s capital?",
	} {
		if namesNoPlace(question, nil) {
			t.Errorf("namesNoPlace(%q) = true; it may name a place, or says nothing", question)
		}
	}
}

func TestNamesNoPlaceReadsTheOptions(t *testing.T) {
	const question = "Are you authorized to work in the country where this job is based?"
	for _, options := range [][]string{
		nil, {}, {"Yes", "No"}, {"No", "Yes"}, {"YES", "NO"}, {"Yes", "NO"}, {" yes ", "No\n"}, {"Yes"}, {"Yes", "No", "no"},
		{"No"}, {"yes", "no", "Yes", "No"}, {"Yes\u00a0", "\tNo"},
	} {
		if !namesNoPlace(question, options) {
			t.Errorf("namesNoPlace with options %q = false; they name no place", options)
		}
	}
	for _, options := range [][]string{
		{"Yes - US citizen", "No"},
		// More than the bare word, even where it only says the question again.
		{"Yes", "No", ""},
		{"Yes, I am authorized to work", "No, I am not"},
		{"No, I am not authorized to work", "Yes, I am eligible to work"},
		{"Yes.", "No."}, {"Yes!", "No"}, {"Y", "N"}, {"True", "False"}, {"Yes", "No", "N/A"}, {"Yes", "No", "Prefer not to say"},
		{"Yes", "No", "Yes\tNo"}, {"Yes", "No", "Yes/No"}, {"Yes", "No", "No?"}, {"Yes", "No", "Not"}, {"Yes", "Non"}, {"Oui", "Non"},
		{"Yes", "No", "0"}, {"Yes", "No", "Yes " + "No"},
		{"Yes ", "No", "-"}, {"Yes Yes", "No"}, {"Yes", "N o"}, {"Yes", "No", "Yes or No"}, {"Ｙes", "No"}, {"Yes​", "No"},
		// Sponsorship is another question than the authorization asked about.
		{"No, I will not require sponsorship", "Yes, I will require sponsorship"},
		{"Yes", "No", "Only in Canada"},
		{"No", "Yes, EU Blue Card"},
		{"Yes", "No", "日本"},
		{"Yes", "No", "<i>Peru</i>"},
		{"Yes", "Yes, without sponsorship", "No"},
		{"YES, IN IT", "NO"},
		{"Yes, in it", "No"},
		{"Yes, for it", "No"},
		{"Yes, in it now", "No"},
		{"Yes", "No, not for be now"},
		{"Yes, I am", "No, I am not"},
		{"Yes, I can", "No"},
		{"Yes 🇨🇦", "No"},
		{"Yes ✓", "No"},
	} {
		if namesNoPlace(question, options) {
			t.Errorf("namesNoPlace with options %q = true; one of them may name a place", options)
		}
	}
	// The words an option may add do not make a question generic.
	if namesNoPlace("Are you not authorized to work?", []string{"Yes", "No"}) {
		t.Error("a negated question is not proven generic by its options")
	}
}

// The set stays closed: none of these words may ever stand in a proven
// question, or be an option of one.
func TestTemplatesHoldNoPlaceNegationOrCitizenship(t *testing.T) {
	for _, word := range strings.Fields("us no not without unless except other outside than " +
		"following above below listed citizen citizenship resident national " +
		"eu uk usa states union kingdom europe european american canadian office " +
		"and or but nor plus also if as any all every ever had has did was were live living reside residing can it by") {
		for _, question := range []string{
			word, "Work authorization " + word, word + " work authorization",
			"Are you authorized to work " + word + "?", "Are you authorized to work in " + word + "?",
			"Are you " + word + " authorized to work?", "Are you authorized " + word + " to work?",
			"Do you have the " + word + " right to work?", "Do you have the right to work " + word + " here?",
			"Will you " + word + " require sponsorship?", "Will you require " + word + " sponsorship?",
			"Will you require sponsorship " + word + "?", "Will you require sponsorship to work in " + word + "?",
			"Will you require sponsorship to work here " + word + " in the future?",
		} {
			if namesNoPlace(question, nil) {
				t.Errorf("namesNoPlace(%q) = true", question)
			}
		}
		if word != "no" && namesNoPlace("Are you authorized to work?", []string{"Yes", "No", word}) {
			t.Errorf("the option %q is taken for yes or no", word)
		}
	}
}

// groupings name collections of places the location rules have no membership
// test for.
var groupings = []string{
	"nordic", "benelux", "dach", "balkan", "baltic", "iberia", "scandinavia",
	"middle east", "latam", "latin america", "oceania", "caribbean", "sub-saharan",
	"central europe", "western europe", "eastern europe", "southern europe", "northern europe",
	"southeast asia", "south asia", "east asia", "north africa", "anywhere", "worldwide",
	"global", "continent", "union", "commonwealth", "schengen",
	"nordics", "balkans", "baltics", "schengen area",
}

// Every place the location rules know, asked about by name, is a place.
func TestNoKnownPlaceReadsAsGeneric(t *testing.T) {
	var places []string
	for place := range knownCountries {
		places = append(places, place)
	}
	for alias, country := range countryAliases {
		places = append(places, alias, country)
	}
	for region := range regions {
		places = append(places, region)
	}
	places = append(places, groupings...)
	if len(places) < 150 {
		t.Fatalf("only %d places to check", len(places))
	}
	for _, place := range places {
		for _, question := range []string{
			"Are you authorized to work in " + place + "?",
			"Are you authorized to work in the " + strings.ToUpper(place) + "?",
			"Will you require sponsorship to work in " + place + " now or in the future?",
		} {
			if namesNoPlace(question, nil) {
				t.Errorf("namesNoPlace(%q) = true", question)
			}
		}
		if namesNoPlace("Are you authorized to work?", []string{"No", "Yes, in " + place}) {
			t.Errorf("namesNoPlace with the option %q = true", "Yes, in "+place)
		}
		if namesNoPlace("Are you authorized to work?", []string{"No", place}) {
			t.Errorf("namesNoPlace with the option %q = true", place)
		}
	}
	// No grouping is a place the location gate knows either.
	for _, place := range groupings {
		if yes, ok := LocationGate("Are you based in the "+place+"?", "Lisbon, Portugal"); yes || ok {
			t.Errorf("LocationGate answers for %q: %v, %v", place, yes, ok)
		}
	}
}

func TestOwnAnswerOnly(t *testing.T) {
	yesNo := []string{"Yes", "No"}
	for _, c := range []struct {
		question string
		options  []string
		want     bool
	}{
		{"Are you authorized to work in Canada?", yesNo, true},
		{"Will you require visa sponsorship to work in the U.S.?", nil, true},
		{"Are you authorized to work in the country where this job is based?", []string{"Yes - US citizen", "No"}, true},
		{"Are you based in Portugal and authorized to work in the US?", yesNo, true},
		{"Are you authorized to work in the country where this job is based?", yesNo, false},
		{"Will you in the future require visa sponsorship?", nil, false},
		{"Are you based in Portugal?", yesNo, false},
		{"Why do you want to work in Canada?", nil, false},
		{"First name", nil, false},
		{"", nil, false},
	} {
		if got := OwnAnswerOnly(c.question, c.options); got != c.want {
			t.Errorf("OwnAnswerOnly(%q, %q) = %v, want %v", c.question, c.options, got, c.want)
		}
	}
}

// A question is the user's own when it asks about authorization at all and
// either asks something else too or may name a place.
func TestOwnAnswerOnlyWhicheverRuleReadsTheQuestion(t *testing.T) {
	yesNo := []string{"Yes", "No"}
	for _, c := range []struct {
		question string
		options  []string
		winner   string
		want     bool
	}{
		{"What is your notice period and are you authorized to work in Canada?", nil, KeyNotice, true},
		{"What is your notice period, and are you authorized to work?", nil, KeyNotice, true},
		{"What are your salary expectations, and will you require sponsorship?", nil, KeySalary, true},
		{"Current employer, and whether you need a work permit", nil, KeyCurrentEmployer, true},
		{"Are you based in Portugal and legally allowed to work in the US?", yesNo, KeyLocatedIn, true},
		{"Do you live in the country where this job is based and are you authorized to work?", yesNo, KeyLocatedIn, true},
		{"Are you authorized to work in Canada in your current role?", nil, "", true},
		{"Are you legally allowed to work remotely in Canada?", yesNo, KeyRemotePreference, true},
		{"Are you entitled to work in Canada?", yesNo, "", true},
		{"Are you legally allowed to work in the country where this job is based?", yesNo, "", true},
		{"Are you entitled to work here?", yesNo, "", true},
		{"Are you authorized to work in Canada for this role?", nil, KeyAuthorization, true},
		{"Are you legally authorized to work in the country where this job is based?", yesNo, KeyAuthorization, false},
		{"Will you require sponsorship?", yesNo, KeySponsorship, false},
		{"What is your notice period?", nil, KeyNotice, false},
		{"What are your salary expectations?", nil, KeySalary, false},
	} {
		if key := Classify(c.question); key != c.winner {
			t.Errorf("Classify(%q) = %q, want %q", c.question, key, c.winner)
		}
		if got := OwnAnswerOnly(c.question, c.options); got != c.want {
			t.Errorf("OwnAnswerOnly(%q, %q) = %v, want %v", c.question, c.options, got, c.want)
		}
	}
}

func TestSameQuestion(t *testing.T) {
	for _, c := range []struct {
		stored, asked string
		want          bool
	}{
		{"Are you authorized to work in Canada?", "Are you authorized to work in Canada?", true},
		{"Are you authorized to work in Canada?", "are you authorized  to work in CANADA?", true},
		{"Are you authorized to work in Canada?", "are you authorized to work in canada (required)", false},
		{"Are you authorized to work in 日本?", "ARE YOU AUTHORIZED TO WORK IN 日本?", true},
		{"Are you authorized to work in Türkiye?", "Are you authorized to work in TÜRKIYE?", true},
		{"Are you authorized to work in <Canada>?", "Are you authorized to work in <canada>?", true},
		{"Are you authorized to work in Canada?", "Are you authorized to work in Peru?", false},
		{"Are you authorized to work in 日本?", "Are you authorized to work in 中国?", false},
		{"Are you authorized to work in 日本?", "Are you authorized to work in?", false},
		{"Are you authorized to work in?", "Are you authorized to work in 日本?", false},
		{"Are you authorized to work in 日本?", "Are you authorized to work in 本日?", false},
		{"Are you authorized to work in Türkiye?", "Are you authorized to work in Tørkiye?", false},
		{"Are you authorized to work in <Canada>?", "Are you authorized to work in <Peru>?", false},
		{"Are you authorized to work in <Canada>?", "Are you authorized to work in?", false},
		{"", "Are you authorized to work in Canada?", false},
	} {
		if got := SameQuestion(c.stored, c.asked); got != c.want {
			t.Errorf("SameQuestion(%q, %q) = %v, want %v", c.stored, c.asked, got, c.want)
		}
	}
}

func TestSameAnswer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Yes", "Yes", true},
		{"Yes", " yes\n", true},
		{"Yes - US citizen", "yes  -  us CITIZEN", true},
		{"Yes - US citizen", "Yes", false},
		{"No, I would need a permit", "No", false},
		{"Yes", "No", false},
		{"Yes", "", false},
	} {
		if got := SameAnswer(c.a, c.b); got != c.want {
			t.Errorf("SameAnswer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestPlaceList(t *testing.T) {
	for _, c := range []struct {
		question string
		want     [][]string
	}{
		{"Are you based in Germany?", [][]string{{"germany"}}},
		{"Are you based in Germany, Spain, Sweden, Ireland or the UK?", [][]string{{"germany", "spain", "sweden", "ireland"}, {"uk"}}},
		{"Do you live in The Netherlands / Belgium?", [][]string{{"netherlands"}, {"belgium"}}},
		{"Are you currently located in Bangalore?", [][]string{{"bangalore"}}},
		{"Are you based in Rio de Janeiro or Porto?", [][]string{{"rio de janeiro"}, {"porto"}}},
		{"Are you based in the Isle of Man?", [][]string{{"isle of man"}}},
		{"Are you located in the Lisbon area?", [][]string{{"lisbon"}}},
		{"Are you based in St. John's or Winston-Salem?", [][]string{{"st. john's"}, {"winston-salem"}}},
		{"Are you based in the Nordics?", [][]string{{"nordics"}}},
		// A known place needs no capital, and no sentence around it.
		{"ARE YOU BASED IN GERMANY OR THE UK?", [][]string{{"germany"}, {"uk"}}},
		{"are you based in the eu?", [][]string{{"eu"}}},
		{"Are You Based In North America?", [][]string{{"north america"}}},
		// A comma keeps the parts of one alternative together; "and" joins nothing.
		{"Are you based in Paris, France?", [][]string{{"paris", "france"}}},
		{"Are you based in Paris, France or Lisbon, Portugal?", [][]string{{"paris", "france"}, {"lisbon", "portugal"}}},
		{"Are you based in Germany and Spain?", [][]string{{"germany and spain"}}},
	} {
		got, ok := placeList(c.question)
		if !ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("placeList(%q) = %q, %v; want %q", c.question, got, ok, c.want)
		}
	}
	// Whatever follows is a part: the location gate knows a place from the rest.
	if got, _ := placeList("Are you based in\nPortugal and a US citizen?"); !reflect.DeepEqual(got, [][]string{{"portugal and a us citizen"}}) {
		t.Errorf("placeList read %q", got)
	}
	for _, question := range []string{
		"", "Country of residence", "Are you based in?", "Are you based in ?", "Are you based in , / ?",
		"Why are you based in Portugal?", "Please confirm: are you based in Portugal?", "Are you based near Portugal?",
		"First: Are you based in Portugal?", "Are you based in: Portugal?",
		// A part with no place in it.
		"Are you based in Germany, or Spain?", "Are you based in Portugal or?",
	} {
		if got, ok := placeList(question); ok {
			t.Errorf("placeList(%q) = %q; it is not a location gate from start to end", question, got)
		}
	}
}

// What is not a list of places and nothing else has no answer, for a
// candidate in one of the places named or in none.
func TestWhatIsNotAListOfKnownPlacesHasNoAnswer(t *testing.T) {
	for _, question := range []string{
		"Are you based in Portugal and a US citizen?",
		"Are you based in Portugal or willing to relocate?",
		"Are you living in Portugal at the moment?",
		"Are you based in Germany? (optional)",
		"Are you based in Germany?*",
		"Are you based in Bangalore (India)?",
		"Are you based in one of these countries?",
		"Are you based in Portugal or 2 hours away?",
		"Are you based in Portugal or Area 51?",
		"Are you based in Portugal or the?",
		"Are you based in New York City Metro Area North?",
		"Are you based in <b>Germany</b>?",
		"Are you based in Rio de Janeiro or Porto?",
		"Are you based in the Isle of Man?",
		"Are you based in St. John's or Winston-Salem?",
		"Are you based in New York City or Porto?",
		"Are you based in Trinidad and Tobago?",
		"Are you based in Korea, Republic of?",
		"Are you based in Portugal (EU)?",
		"Are you based in EU (Portugal)?",
		"Are you based in the Lisbon zone, Spain area?",
		"Are you based in Portugal/Spain/Lisbon, Germany?",
		"Are you based in or near Portugal?",
		"Do you reside in Lisbon;Portugal?",
		"Are you located in Lisbon. Portugal?",
		"Are you based in Lisbon! Portugal?",
		"Are you based in Not Portugal?",
		"Are you based in Lisbon:Portugal?",
		// No capital, or capitals that say nothing.
		"are you based in bangalore?",
		"Are you based in bangalore?",
		"ARE YOU BASED IN BANGALORE?",
		"Are You Based In Bangalore?",
		"Are You Based In Portugal And Willing To Relocate?",
	} {
		for _, location := range []string{"Lisbon, Portugal", "Leeds, United Kingdom"} {
			if yes, ok := LocationGate(question, location); yes || ok {
				t.Errorf("LocationGate(%q, %q) = %v, %v; it is not a list of places and nothing else", question, location, yes, ok)
			}
		}
	}
}

// Whatever the stored location, a gate that asks more than a place list has
// no answer, and one that lists only places elsewhere is a No.
func TestLocationGateNeedsAPlaceListAndALocation(t *testing.T) {
	for _, c := range []struct {
		question, location string
		yes, ok            bool
	}{
		{"Are you based in Lisbon?", "Lisbon, Portugal", true, true},
		{"Are you based in Portugal?", "Lisbon, Portugal", true, true},
		{"Are you based in the UK?", "Leeds, United Kingdom", true, true},
		{"Are you based in the EU?", "Lisbon, Portugal", true, true},
		{"Are you based in Germany or the EU?", "Lisbon, Portugal", true, true},
		{"Are you based in the Nordics or Portugal?", "Lisbon, Portugal", false, false},
		{"Are you based in Germany or Spain?", "Lisbon, Portugal", false, true},
		{"Are you based in North America?", "Lisbon, Portugal", false, true},
		{"Are you based in the European Union?", "Leeds, United Kingdom", false, true},
		{"Are you based in Germany or the Nordics?", "Lisbon, Portugal", false, false},
		{"Are you based in Portugal?", "", false, false},
		{"Are you based in Portugal and a US citizen?", "Lisbon, Portugal", false, false},
		{"Are you based in Germany and a US citizen?", "Lisbon, Portugal", false, false},
		{"are you based in lisbon?", "Lisbon, Portugal", true, true},
		{"Where are you based?", "Lisbon, Portugal", false, false},
	} {
		if yes, ok := LocationGate(c.question, c.location); yes != c.yes || ok != c.ok {
			t.Errorf("LocationGate(%q, %q) = %v, %v; want %v, %v", c.question, c.location, yes, ok, c.yes, c.ok)
		}
	}
}

func TestProfileGives(t *testing.T) {
	yesNo := []string{"Yes", "No"}
	subject := placeSubject()
	for _, c := range []struct {
		label   string
		options []string
		answer  string
		want    bool
	}{
		{"First name", nil, "Jane", true},
		{"First name", nil, " jane", true},
		{"First name", nil, "Someone Else", false},
		{"First name", nil, "Jane Example", false},
		{"Country of residence", nil, "Spain", false},
		{"Current title", nil, "Staff Engineer", false},
		{"How many years of experience do you have with Go?", nil, "9", false},
		{"How many years of experience do you have with Kubernetes?", nil, "7", false},
		{"Have you previously worked at Acme?", yesNo, "Yes", false},
		{"Have you previously worked at Harbourline?", yesNo, "Yes", true},
		{"Have you previously worked at Harbourline?", yesNo, "No", false},
		{"What is your notice period in your current role?", nil, "Senior Backend Engineer", false},
		{"What is your notice period in your current role?", nil, "30 days", false},
		{"What is your notice period?", nil, "30 days", true},
		{"What is your notice period?", nil, "Senior Backend Engineer", false},
		{"Country of residence", nil, "Portugal", true},
		{"Current title", nil, "Senior Backend Engineer", true},
		{"How many years of experience do you have with Go?", nil, "7", true},
		{"Have you previously worked at Acme?", yesNo, "No", true},
		{"Are you based in Germany or the UK?", yesNo, "No", true},
		{"Are you based in Portugal?", yesNo, "Yes", true},
		{"Are you based in Portugal?", nil, "Yes", true},
		{"are you based in lisbon?", []string{"yes", "no"}, "yes", true},
		{"Are you authorized to work in the country where this job is based?", yesNo, "Yes", true},
		{"Are you authorized to work here?", nil, "Yes", true},
		{"Do you need visa sponsorship?", yesNo, "No", true},
		// A question the profile is no longer asked.
		{"Which country did you get your degree in?", nil, "Portugal", false},
		{"Are you working in Berlin?", yesNo, "No", false},
		{"Why are you leaving your current role?", nil, "Senior Backend Engineer", false},
		{"What time zone are you in?", nil, "WET", false},
		{"", nil, "", false},
		// A question the resolver reads, but never answers from the profile.
		{"Why do you want this role?", nil, "Yes", false},
		{"Tell us about yourself", nil, "Yes", false},
		{"Are you willing to relocate?", yesNo, "Yes", false},
		// A question that is the user's own.
		{"Are you authorized to work in Canada?", yesNo, "Yes", false},
		{"Are you authorized to work?", []string{"Yes - US citizen", "No"}, "No", false},
		{"What is your notice period and are you authorized to work?", nil, "30 days", false},
		{"Are you a US citizen?", yesNo, "No", false},
		{"Nationality", nil, "Portugal", false},
		{"Legal status and current title", nil, "Senior Backend Engineer", false},
		// A location gate that asks more, or that the location answers otherwise.
		{"Are you based in Portugal and a US Citizen?", yesNo, "Yes", false},
		{"Are you based in Germany at the moment?", yesNo, "No", false},
		{"Are you currently located in Bangalore?", yesNo, "No", false},
		{"Are you based in Portugal?", yesNo, "No", false},
		{"Are you based in Germany or the UK?", yesNo, "Yes", false},
		{"Are you based in Portugal?", []string{"Yes, as a resident", "No"}, "Yes, as a resident", false},
		{"Are you based in Portugal?", nil, "Lisbon", false},
		// An authorization or sponsorship answer that is not the one given today.
		{"Are you authorized to work here?", nil, "Senior Backend Engineer", false},
		{"Are you authorized to work in your current role?", nil, "Senior Backend Engineer", false},
		{"Are you authorized to work here?", yesNo, "No", false},
		{"Are you authorized to work here?", nil, "", false},
		{"Do you need visa sponsorship?", yesNo, "Yes", false},
		{"Do you need visa sponsorship?", nil, "30 days", false},
	} {
		kind := ""
		if len(c.options) > 0 {
			kind = "select"
		}
		if got := ProfileGives(c.label, c.options, kind, c.answer, subject); got != c.want {
			t.Errorf("ProfileGives(%q, %q, %q) = %v, want %v", c.label, c.options, c.answer, got, c.want)
		}
	}
	// With no statement or location stored, the profile gives neither answer.
	empty := subject
	empty.Profile.WorkAuthorization, empty.Profile.Location = "", ""
	for _, label := range []string{"Are you authorized to work here?", "Do you need visa sponsorship?", "Are you based in Portugal?"} {
		for _, answer := range []string{"Yes", "No"} {
			if ProfileGives(label, yesNo, "select", answer, empty) {
				t.Errorf("ProfileGives(%q, %q) = true with nothing stored", label, answer)
			}
		}
		if ProfileGives(label, nil, "", "", empty) {
			t.Errorf("ProfileGives(%q) takes an empty answer as given with nothing stored", label)
		}
	}
	// What the profile gives is read onto the options of the question.
	for _, c := range []struct {
		label, answer string
		options       []string
		want          bool
	}{
		{"Country of residence", "Portugal", nil, true},
		{"Country of residence", "Portugal", []string{"Portugal", "Spain"}, true},
		{"Country of residence", "Portugal", []string{"Germany", "Spain"}, false},
		{"Country of residence", "Spain", []string{"Germany", "Spain"}, false},
		{"Are you based in Portugal?", "Yes", yesNo, true},
		{"Are you based in Portugal?", "Yes", []string{"Yes, in Lisbon", "No"}, false},
		{"Are you based in Portugal?", "Yes, in Lisbon", []string{"Yes, in Lisbon", "No"}, false},
	} {
		if got := ProfileGives(c.label, c.options, "", c.answer, subject); got != c.want {
			t.Errorf("ProfileGives(%q, %q, %q) = %v, want %v", c.label, c.options, c.answer, got, c.want)
		}
	}
	// A name split out of the full name is the profile's answer too.
	unsplit := subject
	unsplit.Profile.GivenName, unsplit.Profile.FamilyName = "", ""
	for _, c := range []struct {
		label, answer string
		want          bool
	}{
		{"First name", "Jane", true}, {"Last name", "Example", true}, {"Preferred name", "jane", true},
		{"First name", "Example", false}, {"Last name", "Jane", false}, {"First name", "Someone Else", false}, {"Last name", "", false},
	} {
		if got := ProfileGives(c.label, nil, "", c.answer, unsplit); got != c.want {
			t.Errorf("with the full name alone, ProfileGives(%q, %q) = %v, want %v", c.label, c.answer, got, c.want)
		}
	}
	// A statement that says neither yes nor no is given as it stands.
	stated := subject
	stated.Profile.WorkAuthorization = "Portuguese passport holder"
	if !ProfileGives("Work authorization", nil, "", "Portuguese passport holder", stated) || ProfileGives("Work authorization", nil, "", "Yes", stated) {
		t.Error("a statement is given as stored, and nothing else is")
	}
}

// profileQuestions asks one question for every key the profile answers, with
// a profile edit that changes the answer.
var profileQuestions = []struct {
	question string
	options  []string
	edit     func(*models.Profile)
}{
	{"Current employer", nil, func(p *models.Profile) { p.Experiences[0].Company = "Northgate Labs" }},
	{"Are you based in Portugal?", yesNo, func(p *models.Profile) { p.Location = "Leeds, United Kingdom" }},
	{"Have you previously worked at Acme?", yesNo, func(p *models.Profile) {
		p.Experiences = append(p.Experiences, models.WorkExperience{Title: "Engineer", Company: "Acme", StartDate: "Jan 2018", EndDate: "Dec 2019"})
	}},
	{"Full name", nil, func(p *models.Profile) { p.Name = "Joan Sample" }},
	{"First name", nil, func(p *models.Profile) { p.GivenName = "Joan" }},
	{"Preferred name", nil, func(p *models.Profile) { p.GivenName = "Joan" }},
	{"Last name", nil, func(p *models.Profile) { p.FamilyName = "Sample" }},
	{"Do you need visa sponsorship?", yesNo, func(p *models.Profile) { p.WorkAuthorization = "Sponsorship required" }},
	{"Are you authorized to work here?", yesNo, func(p *models.Profile) { p.WorkAuthorization = "" }},
	{"Email", nil, func(p *models.Profile) { p.Email = "joan@example.org" }},
	{"Phone", nil, func(p *models.Profile) { p.Phone = "+351 000 000 001" }},
	{"Current location", nil, func(p *models.Profile) { p.Location = "Leeds, United Kingdom" }},
	{"Country of residence", nil, func(p *models.Profile) { p.Location = "Leeds, United Kingdom" }},
	{"City of residence", nil, func(p *models.Profile) { p.Location = "Porto, Portugal" }},
	{"Country and time zone", nil, func(p *models.Profile) { p.PreferredTimezones = []string{"CET"} }},
	{"Current title", nil, func(p *models.Profile) { p.CurrentTitle = "Staff Engineer" }},
	{"Which languages do you speak?", nil, func(p *models.Profile) { p.Languages = []string{"English"} }},
	{"LinkedIn profile", nil, func(p *models.Profile) { p.LinkedIn = "https://linkedin.example/in/joan-sample" }},
	{"GitHub profile", nil, func(p *models.Profile) { p.GitHub = "https://code.example/joan-sample" }},
	{"Portfolio", nil, func(p *models.Profile) { p.Portfolio = "https://joan.example" }},
	{"How many years of experience do you have?", nil, func(p *models.Profile) { p.YearsExperience = 12 }},
	{"How many years of experience do you have with Go?", nil, func(p *models.Profile) { p.Skills[0].Years = 9 }},
	{"What is your notice period?", nil, func(p *models.Profile) { p.NoticePeriod = "60 days" }},
	{"What is your notice period?", nil, func(p *models.Profile) { p.NoticePeriod = "" }},
	{"What are your salary expectations?", nil, func(p *models.Profile) { p.SalaryExpectation = 95000 }},
	{"Remote work preference", nil, func(p *models.Profile) { p.WorkPreference = []string{"hybrid"} }},
}

// For every key the profile answers, ProfileGives takes today's answer and no
// other: not another profile's, not this profile's before an edit.
func TestProfileGivesOnlyTodaysAnswerForEveryProfileKey(t *testing.T) {
	fresh := func() Subject {
		s := placeSubject()
		s.Profile.GitHub = "https://code.example/jane-example"
		return s
	}
	service := withoutProvider(&fakeBank{})
	covered := map[string]bool{}
	for _, c := range profileQuestions {
		s, kind := fresh(), asked(c.question, c.options).Kind
		r := resolveOne(t, service, asked(c.question, c.options), s)
		if r.Source != SourceProfile || r.Answer == "" {
			t.Errorf("%q: want an answer from the profile, got %q from %q", c.question, r.Answer, r.Source)
			continue
		}
		covered[r.QuestionKey] = true
		for _, same := range []string{r.Answer, "  " + strings.ToUpper(r.Answer) + "\n", strings.ToLower(r.Answer)} {
			if !ProfileGives(c.question, c.options, kind, same, s) {
				t.Errorf("%q: ProfileGives refuses %q, the answer given today", c.question, same)
			}
		}
		for _, stale := range []string{"Someone Else", "Senior Backend Engineer!", r.Answer + " or so", "x" + r.Answer, ""} {
			if ProfileGives(c.question, c.options, kind, stale, s) {
				t.Errorf("%q: ProfileGives takes %q; today's answer is %q", c.question, stale, r.Answer)
			}
		}
		edited := fresh()
		c.edit(&edited.Profile)
		if after := resolveOne(t, service, asked(c.question, c.options), edited); after.Source == SourceProfile && sameText(after.Answer, r.Answer) {
			t.Errorf("%q: the edit leaves the answer %q as it was", c.question, r.Answer)
		}
		if ProfileGives(c.question, c.options, kind, r.Answer, edited) {
			t.Errorf("%q: ProfileGives takes %q after the profile changed", c.question, r.Answer)
		}
	}
	// Every key a lookup answers has a question above.
	full := fresh()
	full.Question = "Are you based in Lisbon?"
	seen := map[string]bool{}
	for _, r := range rules {
		if seen[r.key] {
			continue
		}
		seen[r.key] = true
		_, fromSubject := subjectAnswer(r.key, full)
		_, fromProfile := profileAnswer(r.key, full.Profile)
		_, fromName := splitName(r.key, full.Profile.Name)
		if answered := fromSubject || fromProfile || fromName || r.key == KeyYearsExperience; answered != covered[r.key] {
			t.Errorf("key %q: the lookups answer it = %v, a question above covers it = %v", r.key, answered, covered[r.key])
		}
	}
}

// Whatever the resolver answers from the profile, approval must accept as a
// profile answer; otherwise a fresh application could never be approved.
func TestEveryProfileAnswerPassesProfileGives(t *testing.T) {
	service := &Service{Bank: &fakeBank{}, LLM: llm.New(nil, nil, 0, 0)}
	fromProfile := 0
	check := func(text string, options []string, s Subject) {
		r, err := service.Resolve(context.Background(), "u1", asked(text, options), s)
		if err != nil {
			t.Fatal(err)
		}
		if r.Source != SourceProfile {
			return
		}
		fromProfile++
		if !ProfileGives(text, options, asked(text, options).Kind, r.Answer, s) {
			t.Errorf("%q (options %q) is answered %q from the profile, but ProfileGives is false", text, options, r.Answer)
		}
	}
	for _, c := range corpus {
		check(c.label, c.options, corpusSubject())
	}
	for _, c := range genericAuthorization {
		check(c.question, yesNo, placeSubject())
	}
	for _, text := range append(placeQuestions,
		"Are you based in Lisbon?", "ARE YOU BASED IN PORTUGAL?", "are you based in lisbon?", "Are you based in Lisbon or the Nordics?",
		"Are you currently located in Bangalore?", "Are you based in Portugal and a US citizen?", "Current title",
		"What country are you in?", "Where are you based? (City, Country)", "First name", "Last name",
		"How many years of experience do you have with Go?", "Have you previously worked at Harbourline?") {
		check(text, nil, placeSubject())
		check(text, yesNo, placeSubject())
	}
	if fromProfile < 40 {
		t.Fatalf("only %d questions were answered from the profile", fromProfile)
	}
}
