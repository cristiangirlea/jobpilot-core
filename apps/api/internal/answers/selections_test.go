package answers

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

func TestSelectionsAreWholeOptionsByTheirExactText(t *testing.T) {
	for _, c := range []struct {
		text    string
		options []string
		want    []string // nil: the user decides
	}{
		{"English, Romanian", []string{"English", "Romanian", "French"}, []string{"English", "Romanian"}},
		{"romanian,  ENGLISH", []string{"English", "Romanian"}, []string{"Romanian", "English"}},
		{"English, Klingon", []string{"English", "French"}, nil},
		{"Klingon, English", []string{"English", "French"}, nil},
		{"Eng", []string{"English"}, nil},
		{"Malay", []string{"Malayalam", "Tamil"}, nil},
		{"English", []string{"English (fluent)"}, nil},
		{"English (fluent)", []string{"English"}, nil},
		{"USA", []string{"United States"}, nil},
		{"C", []string{"C++", "C#"}, nil},
		{"C++, C#", []string{"C", "C++", "C#"}, []string{"C++", "C#"}},
		{"> 1 year", []string{"< 1 year"}, nil},
		{"日本語", []string{"中文", "日本語"}, []string{"日本語"}},
		{"English, 日本語", []string{"English", "中文"}, nil},
		{"日本語 (fluent)", []string{"中文 (fluent)"}, nil},
		{"United States, Canada", []string{"United States / Canada"}, nil},
		{"United States, Canada / Mexico", []string{"United States / Canada, Mexico"}, nil},
		{"English, fluent", []string{"English, fluent", "Romanian"}, []string{"English, fluent"}},
		{"English, fluent", []string{"English", "Romanian"}, nil},
		{"English, fluent", []string{"English", "fluent", "English, fluent"}, nil},
		{"English,Romanian", []string{"English", "Romanian"}, nil},
		{"English", []string{"English", "english"}, nil},
		{"English, English", []string{"English"}, []string{"English"}},
		{"Go, Python", []string{"Go", "go", "Python", "Go, Python"}, nil},
		{"Go, Python", []string{"Go", "Python", "Go, Python", "go,  python"}, nil},
		{"Python, Ruby", []string{"Go", "go", "Python", "Ruby"}, []string{"Python", "Ruby"}},
		{"Go", nil, nil},
		{"\u00b5, \u03bc", []string{"\u00b5", "\u03bc"}, []string{"\u00b5", "\u03bc"}},
		{"\u03bc", []string{"\u00b5"}, nil},
		{"\u0130zmir", []string{"izmir"}, nil},
		{"\u00c9COLE", []string{"\u00e9cole"}, []string{"\u00e9cole"}},
		{"", []string{"English"}, nil},
		{" , ", []string{"English", ""}, nil},
	} {
		fitted, got, ok := fitToQuestion(c.text, c.options, multiSelect)
		if ok != (c.want != nil) || !slices.Equal(got, c.want) || ok && fitted != strings.Join(c.want, ", ") {
			t.Errorf("%q onto %q: got %q as %q (%v), want %q", c.text, c.options, fitted, got, ok, c.want)
		}
	}
}

// The search is bounded: many readings that agree spend the budget, and the
// user decides.
func TestReadingSelectionsIsBounded(t *testing.T) {
	options := []string{"a", "c", "a, b", "b, c"}
	began := time.Now()
	if got, ok := selectionsIn("a, c, b, c, a, b, a, c"+strings.Repeat(", a, b, c", 400), options); ok {
		t.Errorf("got %q, want it left to the user", got)
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("took %v", took)
	}
}

// A long text with one reading is read without keeping a copy of the path at
// every step.
func TestReadingALongAnswerKeepsLittleMemory(t *testing.T) {
	text := strings.Repeat("a, ", 4000) + "a"
	result := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if got, ok := selectionsIn(text, []string{"a"}); !ok || !slices.Equal(got, []string{"a"}) {
				b.Fatalf("got %q (%v)", got, ok)
			}
		}
	})
	if perRun := result.AllocedBytesPerOp(); perRun == 0 || perRun > 8<<20 {
		t.Errorf("reading %d bytes took %d bytes of memory", len(text), perRun)
	}
}

// A stored list goes to the form item by item, so an item that holds a comma
// is never read as two, and an item the form lacks is never left out.
func TestAProfileListIsSelectedItemByItem(t *testing.T) {
	for _, c := range []struct {
		question  string
		languages []string
		workPlace []string
		options   []string
		want      []string // nil: the user decides
	}{
		{"Which languages do you speak?", []string{"English", "Romanian"}, nil, []string{"English", "Romanian", "German"}, []string{"English", "Romanian"}},
		{"Which languages do you speak?", []string{"english", "English"}, nil, []string{"English", "German"}, []string{"English"}},
		{"Which languages do you speak?", []string{"English, fluent"}, nil, []string{"English", "fluent", "English, fluent"}, []string{"English, fluent"}},
		{"Which languages do you speak?", []string{"English", "fluent"}, nil, []string{"English", "fluent", "English, fluent"}, []string{"English", "fluent"}},
		{"Which languages do you speak?", []string{"English", "Klingon"}, nil, []string{"English", "German"}, nil},
		{"Which languages do you speak?", []string{"English", ""}, nil, []string{"English", "German"}, nil},
		{"Which languages do you speak?", []string{"English", " "}, nil, []string{"English", ""}, nil},
		{"Which languages do you speak?", []string{"English, German"}, nil, []string{"English", "German"}, nil},
		{"Working arrangement", nil, []string{"Remote", "Hybrid"}, []string{"Remote", "Hybrid", "On-site"}, []string{"Remote", "Hybrid"}},
		{"Working arrangement", nil, []string{"Remote", "Hybrid"}, []string{"Remote", "On-site"}, nil},
	} {
		s := subject()
		s.Profile.Languages, s.Profile.WorkPreference = c.languages, c.workPlace
		service := &Service{Bank: &fakeBank{}, LLM: llm.New(nil, nil, 0, 0)}
		got, err := service.Resolve(context.Background(), "u1", Question{Text: c.question, Kind: multiSelect, Options: c.options}, s)
		if err != nil {
			t.Fatal(err)
		}
		if c.want == nil {
			if got.Answer != "" || got.Selections != nil || !got.NeedsReview {
				t.Errorf("%s %q%q onto %q: want it left to the user, got %+v", c.question, c.languages, c.workPlace, c.options, got)
			}
			continue
		}
		if got.Source != SourceProfile || !slices.Equal(got.Selections, c.want) || got.Answer != strings.Join(c.want, ", ") {
			t.Errorf("%s %q%q onto %q: got %+v, want %q", c.question, c.languages, c.workPlace, c.options, got, c.want)
		}
		if !ProfileGives(c.question, c.options, multiSelect, got.Answer, s, got.Selections...) {
			t.Errorf("%s: the profile must still give what it gave", c.question)
		}
		// The same text selecting something else is another answer.
		if ProfileGives(c.question, c.options, multiSelect, got.Answer, s, "Something else") {
			t.Errorf("%s: other options with the same text must not pass", c.question)
		}
	}
}

// Every source hands its answer on as the list, and one that names an option
// the form lacks goes to the user whole.
func TestEverySourceListsWhatItSelects(t *testing.T) {
	const question = "Which tools have you used?"
	options := []string{"Go", "Python", "Queues, topics"}
	saved := func(text, answer string) *fakeBank {
		return &fakeBank{entries: []models.AnswerEntry{{ID: "e1", QuestionKey: Classify(text), QuestionText: text,
			QuestionNormalized: Normalize(text), Answer: answer, Approved: true, Scope: models.AnswerScopeGlobal}}}
	}
	for _, c := range []struct {
		name, question string
		bank           *fakeBank
		provider       llm.Provider
		source         string
		want           []string
	}{
		{"the bank", question, saved(question, "go, queues, topics"), nil, SourceBank, []string{"Go", "Queues, topics"}},
		{"the bank, one the form lacks", question, saved(question, "Go, Rust"), nil, SourceUnanswered, nil},
		{"a provider", question, &fakeBank{}, says("Python, Go"), SourceAI, []string{"Python", "Go"}},
		{"a provider, one the form lacks", question, &fakeBank{}, says("Python, Rust"), SourceUnanswered, nil},
	} {
		service := &Service{Bank: c.bank, LLM: llm.New(c.provider, nil, 0, 0)}
		got, err := service.Resolve(context.Background(), "u1", Question{Text: c.question, Kind: multiSelect, Options: options}, subject())
		if err != nil {
			t.Fatal(err)
		}
		if got.Source != c.source || !slices.Equal(got.Selections, c.want) || got.Answer != strings.Join(c.want, ", ") {
			t.Errorf("%s: got %+v, want %q from %s", c.name, got, c.want, c.source)
		}
	}
	// An answer reused by kind is fitted the same way.
	const saves, asks = "Preferred working arrangement", "Working arrangement"
	kind := saved(saves, "remote, hybrid")
	kind.entries[0].RoleFamily = RoleFamily(subject().Job.Title)
	for _, c := range []struct{ options, want []string }{
		{[]string{"On-site", "Hybrid", "Remote"}, []string{"Remote", "Hybrid"}},
		{[]string{"On-site", "Remote"}, nil},
	} {
		s := subject()
		s.Profile.WorkPreference = nil
		got, err := (&Service{Bank: kind, LLM: llm.New(nil, nil, 0, 0)}).Resolve(context.Background(), "u1", Question{Text: asks, Kind: multiSelect, Options: c.options}, s)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Selections, c.want) || (got.Source == SourceBankSimilar) != (c.want != nil) || got.Answer != strings.Join(c.want, ", ") {
			t.Errorf("reused by kind onto %q: got %+v, want %q", c.options, got, c.want)
		}
	}
	// One saved for another question that does not fit leaves a provider to
	// draft, for the user to review.
	s := subject()
	s.Profile.WorkPreference = nil
	drafted, err := (&Service{Bank: kind, LLM: llm.New(says("Remote"), nil, 0, 0)}).Resolve(context.Background(), "u1",
		Question{Text: asks, Kind: multiSelect, Options: []string{"On-site", "Remote"}}, s)
	if err != nil {
		t.Fatal(err)
	}
	if drafted.Source != SourceAI || drafted.Approved || !drafted.NeedsReview || !slices.Equal(drafted.Selections, []string{"Remote"}) {
		t.Errorf("an unfit similar answer: want a draft held for review, got %+v", drafted)
	}
	// An answer the user stored or approved for this question is not replaced
	// by one saved for another, nor drafted over, for not fitting.
	both := saved(asks, "Remote, Hybrid")
	both.entries = append(both.entries, saved(saves, "Remote").entries...)
	both.entries[0].QuestionKey, both.entries[1].RoleFamily = "", RoleFamily(subject().Job.Title)
	for _, c := range []struct {
		name   string
		stored []string
		bank   *fakeBank
	}{
		{"an approved answer read two ways", nil, both},
		{"a stored list with an item the form lacks", []string{"Remote", "Nomad"}, kind},
	} {
		s := subject()
		s.Profile.WorkPreference = c.stored
		got, err := (&Service{Bank: c.bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}).Resolve(context.Background(), "u1",
			Question{Text: asks, Kind: multiSelect, Options: []string{"Remote", "Hybrid", "Remote, Hybrid"}}, s)
		if err != nil {
			t.Fatal(err)
		}
		if got.Answer != "" || got.Selections != nil || got.Source != SourceUnanswered || !got.NeedsReview {
			t.Errorf("%s: want it left to the user, got %+v", c.name, got)
		}
	}
	// Nor is one skill's years, whether the profile has them or only a total.
	for _, c := range []struct{ total, skill float64 }{{0, 6}, {8, 6}, {8, 0}, {0, 0}} {
		skilled := subject()
		skilled.Profile.YearsExperience = c.total
		skilled.Profile.Skills = []models.Skill{{Name: "Go", Years: c.skill}}
		drafts := &fakeBank{}
		got, err := (&Service{Bank: drafts, LLM: llm.New(failingProvider{t}, nil, 0, 0)}).Resolve(context.Background(), "u1",
			Question{Text: "How many years have you used Go?", Kind: multiSelect, Options: []string{"3", "8"}}, skilled)
		if err != nil {
			t.Fatal(err)
		}
		if got.Answer != "" || got.Selections != nil || got.Source != SourceUnanswered || !got.NeedsReview || len(drafts.saved) != 0 {
			t.Errorf("%+v years: got %+v, saved %+v", c, got, drafts.saved)
		}
	}
	// With no options known, nothing can be selected from any source.
	for _, text := range []string{"Which languages do you speak?", question} {
		got, err := (&Service{Bank: saved(question, "Go"), LLM: llm.New(failingProvider{t}, nil, 0, 0)}).Resolve(context.Background(), "u1", Question{Text: text, Kind: multiSelect}, subject())
		if err != nil {
			t.Fatal(err)
		}
		if got.Answer != "" || got.Source != SourceUnanswered {
			t.Errorf("%s with no options: got %+v", text, got)
		}
	}
	// The split name and the template wording are listed too, held for review.
	split, written := subject(), subject()
	split.Profile.Name = "Jane Example"
	written.Documents.Answers = map[string]string{"Tell us about yourself.": "Go, Python"}
	for _, c := range []struct {
		question, source string
		options, want    []string
		subject          Subject
	}{
		{"First name", SourceProfile, []string{"John", "Jane"}, []string{"Jane"}, split},
		{"Tell us about yourself", SourceTemplate, []string{"Python", "Go", "Rust"}, []string{"Go", "Python"}, written},
	} {
		got, err := (&Service{Bank: &fakeBank{}, LLM: llm.New(nil, nil, 0, 0)}).Resolve(context.Background(), "u1", Question{Text: c.question, Kind: multiSelect, Options: c.options}, c.subject)
		if err != nil {
			t.Fatal(err)
		}
		if got.Source != c.source || !got.NeedsReview || !slices.Equal(got.Selections, c.want) {
			t.Errorf("%s: got %+v, want %q from %s", c.question, got, c.want, c.source)
		}
	}
	// A question that takes one answer has no list.
	service := &Service{Bank: saved(question, "Go"), LLM: llm.New(nil, nil, 0, 0)}
	got, err := service.Resolve(context.Background(), "u1", Question{Text: question, Kind: "select", Options: options}, subject())
	if err != nil {
		t.Fatal(err)
	}
	if got.Answer != "Go" || got.Selections != nil {
		t.Errorf("a single select: got %+v", got)
	}
}

type says string

func (s says) Name() string                                          { return "says" }
func (s says) Model() string                                         { return "test" }
func (s says) Complete(context.Context, llm.Request) (string, error) { return string(s), nil }

func TestSameSelectionsComparesListsInAnyOrder(t *testing.T) {
	for _, c := range []struct {
		a, b []string
		want bool
	}{
		{nil, nil, true},
		{[]string{"A", "B"}, []string{"B", "A"}, true},
		{[]string{"A, B"}, []string{"A", "B"}, false},
		{[]string{"A, B", "C"}, []string{"A", "B, C"}, false},
		{[]string{"A", "A"}, []string{"A", "B"}, false},
		{[]string{"A", "B"}, []string{"A", "A"}, false},
		{[]string{"A"}, []string{"a"}, false},
		{[]string{"A"}, nil, false},
	} {
		if got := SameSelections(c.a, c.b); got != c.want {
			t.Errorf("%s: got %v", fmt.Sprintf("%q and %q", c.a, c.b), got)
		}
	}
}
