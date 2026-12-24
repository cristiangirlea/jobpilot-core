package httpapi

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/config"
	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/store"
)

type privacyAnswer struct {
	Operator   string `json:"operator"`
	Contact    string `json:"contact"`
	Retention  string `json:"retention"`
	Backups    string `json:"backups"`
	MinimumAge string `json:"minimum_age"`
	Stored     []struct {
		Key         string `json:"key"`
		Description string `json:"description"`
	} `json:"stored"`
	Recipients []struct {
		Name     string `json:"name"`
		Receives string `json:"receives"`
	} `json:"recipients"`
	Others []string `json:"other_recipients"`
}

func privacyOf(t *testing.T, s *Server) (privacyAnswer, string) {
	t.Helper()
	w := call(t, s.Handler(), "GET", "/api/privacy", "", "")
	var got privacyAnswer
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("GET /api/privacy without a session: %d %s", w.Code, w.Body.String())
	}
	return got, w.Body.String()
}

func (a privacyAnswer) receives(name string) string {
	for _, r := range a.Recipients {
		if r.Name == name {
			return r.Receives
		}
	}
	return ""
}

// What the operator has not said stays empty: a value made up here would be a
// promise nobody gave.
func TestPrivacyMakesUpNoOperatorValue(t *testing.T) {
	got, raw := privacyOf(t, &Server{Secret: "privacy-test"})
	if got.Operator+got.Contact+got.Retention+got.Backups+got.MinimumAge != "" {
		t.Errorf("unset values came out as %+v", got)
	}
	for _, field := range []string{`"operator":""`, `"contact":""`, `"retention":""`, `"backups":""`, `"minimum_age":""`, `"other_recipients":[]`} {
		if !strings.Contains(raw, field) {
			t.Errorf("the answer lacks %s", field)
		}
	}
	names := []string{}
	for _, r := range got.Recipients {
		names = append(names, r.Name)
	}
	if !slices.Equal(names, []string{"The sites of job postings", "Job boards"}) {
		t.Errorf("a server with nothing configured sends data to %q", names)
	}
	stored := []string{}
	for _, x := range got.Stored {
		stored = append(stored, x.Key)
		if x.Description == "" {
			t.Errorf("section %s has no description", x.Key)
		}
	}
	want := []string{}
	for _, x := range store.AccountSections() {
		want = append(want, x.Key)
	}
	if len(want) == 0 || !slices.Equal(stored, want) {
		t.Errorf("stored = %q, want the export's sections %q", stored, want)
	}
	if strings.Contains(raw, "user_id") || strings.Contains(raw, "cv_documents") {
		t.Error("the public page tells how the rows are read")
	}
}

func TestPrivacyShowsOperatorValuesAsGiven(t *testing.T) {
	given := config.PrivacyConfig{Operator: "Example <b>Operator</b>", Contact: "privacy@example.com", Retention: "Until you delete it.", Backups: "30 days", MinimumAge: "18", Recipients: []string{"Example Hosting"}}
	got, _ := privacyOf(t, &Server{Secret: "privacy-test", Privacy: given})
	if got.Operator != given.Operator || got.Contact != given.Contact || got.Retention != given.Retention || got.Backups != given.Backups || got.MinimumAge != given.MinimumAge || !slices.Equal(got.Others, given.Recipients) {
		t.Errorf("got %+v, want %+v", got, given)
	}
}

// Each thing that is switched on adds who receives data for it, and none of
// them tells an address, a path, a model or an argument.
func TestPrivacyNamesWhoReceivesData(t *testing.T) {
	ai, err := llm.Build(llm.Options{Provider: "cli", CLICommand: "/opt/secret-tools/claude", CLIArgs: []string{"--secret-argument"}, CLIDir: "/var/secret-folder", Model: "secret-model",
		BackupProvider: "ollama", BackupModel: "secret-backup", OllamaURL: "http://secret-ollama:11434"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const aiName, backupName, googleName, emailName, employersName = "Claude, the command-line tool by Anthropic", "Ollama", "Google", "The email service this server sends through", "The employers you apply to"
	for name, c := range map[string]struct {
		s    *Server
		want map[string]string
	}{
		"AI":     {&Server{AIRecipients: ai.Recipients()}, map[string]string{aiName: "is given to the Claude command-line tool on this server, which sends it to Anthropic, or to another service the operator set that tool up to use.", backupName: "only when that one fails. The text goes to the Ollama server the operator set up."}},
		"admins": {&Server{AIRecipients: ai.Recipients(), AdminEmails: []string{"secret-admin@example.test"}}, map[string]string{aiName: "Only admins' accounts use it.", backupName: "Only admins' accounts use it."}},
		"Google": {&Server{Google: &auth.OIDC{}}, map[string]string{googleName: "sign in"}},
		"email":  {&Server{Mailer: newFakeMail()}, map[string]string{emailName: "Your email address"}},
		"sender": {&Server{Sender: idleSender{}}, map[string]string{employersName: "The application you approved"}},
	} {
		c.s.Secret, c.s.FrontendURL = "secret-key", "https://secret-frontend.example.com"
		got, raw := privacyOf(t, c.s)
		if len(got.Recipients) != len(c.want)+2 {
			t.Errorf("%s: recipients %+v, want %d, the postings' sites and the job boards", name, got.Recipients, len(c.want))
		}
		for recipient, part := range c.want {
			if text := got.receives(recipient); !strings.Contains(text, part) {
				t.Errorf("%s: %s receives %q, want %q in it", name, recipient, text, part)
			}
		}
		if strings.Contains(raw, "secret") || strings.Contains(raw, "://") {
			t.Errorf("%s: the public answer tells how the server is set up: %s", name, raw)
		}
	}
}

// An operator whose tool uses another service names that service; the page then
// claims nowhere that the tool's maker is the one that gets the text.
func TestPrivacyNamesTheServiceBehindTheTool(t *testing.T) {
	for command, name := range map[string]string{"claude": "Claude, the command-line tool by Anthropic", "codex": "Codex, the command-line tool by OpenAI"} {
		ai, err := llm.Build(llm.Options{Provider: "cli", CLICommand: command}, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := privacyOf(t, &Server{Secret: "privacy-test", AIRecipients: ai.Recipients(), Privacy: config.PrivacyConfig{Recipients: []string{"Example Cloud"}}})
		if text := got.receives(name); !strings.Contains(text, "or to another service the operator set that tool up to use") || !slices.Equal(got.Others, []string{"Example Cloud"}) {
			t.Errorf("%s: %q, with the others %q", command, text, got.Others)
		}
	}
}

// Every kind of draft that calls the AI is named, with what goes along, and the
// page tells that a posting is opened before anything is approved.
func TestPrivacySaysWhatIsSent(t *testing.T) {
	ai, err := llm.Build(llm.Options{Provider: "ollama"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := privacyOf(t, &Server{Secret: "privacy-test", AIRecipients: ai.Recipients()})
	for recipient, parts := range map[string][]string{
		"Ollama":                    {"cover letter", "an answer", "tailored CV", "follow-up", "your name and facts from your profile", "the text of your CV, your cover letter and your answers"},
		"The sites of job postings": {"Before you approve an application, this server opens a posting's public page and form", "nothing about you beyond the address of the posting you pasted"},
	} {
		for _, part := range parts {
			if text := got.receives(recipient); !strings.Contains(text, part) {
				t.Errorf("%s receives %q, want %q in it", recipient, text, part)
			}
		}
	}
}

type idleSender struct{}

func (idleSender) Kick() {}

func TestPrivacyWarning(t *testing.T) {
	both := config.PrivacyConfig{Operator: "Example Operator", Contact: "privacy@example.com"}
	for _, c := range []struct {
		mode    string
		privacy config.PrivacyConfig
		want    bool
	}{
		{config.RegistrationOpen, config.PrivacyConfig{}, true},
		{"", config.PrivacyConfig{}, true},
		{config.RegistrationInvite, config.PrivacyConfig{Operator: both.Operator}, true},
		{config.RegistrationInvite, config.PrivacyConfig{Contact: both.Contact}, true},
		{config.RegistrationOpen, both, false},
		{config.RegistrationClosed, config.PrivacyConfig{}, false},
	} {
		if got := (&Server{Registration: c.mode, Privacy: c.privacy}).PrivacyWarning(); (got != "") != c.want {
			t.Errorf("sign-up %q, %+v: %q, want a warning: %v", c.mode, c.privacy, got, c.want)
		}
	}
}
