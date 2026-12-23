package llm

import (
	"strings"
	"testing"
)

// The privacy page tells everyone who gets the text of a request, so it must
// name the right one, and nothing of how the server is set up.
func TestRecipientsNameWhoGetsTheText(t *testing.T) {
	for name, c := range map[string]struct {
		options Options
		want    []string
	}{
		"off":                       {Options{Provider: "none"}, nil},
		"claude":                    {Options{Provider: "cli", CLICommand: "claude"}, []string{"Claude, the command-line tool by Anthropic: is given to the Claude command-line tool on this server, which sends it to Anthropic, or to another service the operator set that tool up to use"}},
		"codex by path":             {Options{Provider: "cli", CLICommand: "/opt/secret-tools/codex"}, []string{"Codex, the command-line tool by OpenAI: is given to the Codex command-line tool on this server, which sends it to OpenAI, or to another service the operator set that tool up to use"}},
		"claude by a Windows path":  {Options{Provider: "cli", CLICommand: `C:\secret-tools\Claude.CMD`}, []string{"Claude, the command-line tool by Anthropic: is given to the Claude command-line tool on this server, which sends it to Anthropic, or to another service the operator set that tool up to use"}},
		"another CLI":               {Options{Provider: "cli", CLICommand: "/opt/secret-tools/writer"}, []string{"An AI tool the operator chose: is given to that command-line tool on this server, which can send it on to the company behind it"}},
		"ollama by default":         {Options{Provider: "ollama"}, []string{"Ollama: goes to the Ollama server the operator set up"}},
		"ollama in Compose":         {Options{Provider: "ollama", OllamaURL: "http://secret-host:11434"}, []string{"Ollama: goes to the Ollama server the operator set up"}},
		"ollama on the Docker host": {Options{Provider: "ollama", OllamaURL: "http://host.docker.internal:11434"}, []string{"Ollama: goes to the Ollama server the operator set up"}},
		"ollama on the network":     {Options{Provider: "ollama", OllamaURL: "http://192.168.7.7:11434"}, []string{"Ollama: goes to the Ollama server the operator set up"}},
		"ollama elsewhere":          {Options{Provider: "ollama", OllamaURL: "https://secret-host.example.com"}, []string{"Ollama: goes to the Ollama server the operator set up"}},
		"ollama at a public IP":     {Options{Provider: "ollama", OllamaURL: "http://203.0.113.9:11434"}, []string{"Ollama: goes to the Ollama server the operator set up"}},
		"a model named cloudy":      {Options{Provider: "ollama", Model: "secret-cloud:8b"}, []string{"Ollama: goes to the Ollama server the operator set up"}},
		"ollama's cloud models":     {Options{Provider: "ollama", Model: "secret-model:20b-cloud"}, []string{"Ollama: goes to the Ollama server the operator set up. The AI chosen there is marked as one that runs in Ollama's own cloud, so that server can pass the text on to Ollama"}},
		"a backup": {Options{Provider: "cli", CLICommand: "claude", CLIArgs: []string{"--secret-flag"}, Model: "secret-model", BackupProvider: "ollama", BackupModel: "secret-model"},
			[]string{"Claude, the command-line tool by Anthropic: is given to the Claude command-line tool on this server, which sends it to Anthropic, or to another service the operator set that tool up to use", "backup Ollama: goes to the Ollama server the operator set up"}},
	} {
		client, err := Build(c.options, nil)
		if err != nil {
			t.Fatal(name, err)
		}
		var got []string
		for _, r := range client.Recipients() {
			line := r.Name + ": " + r.Where
			if r.Backup {
				line = "backup " + line
			}
			got = append(got, line)
		}
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if strings.Contains(strings.Join(got, "\n"), "secret") {
			t.Errorf("%s: %q tells how the server is set up", name, got)
		}
	}
	if got := (*Client)(nil).Recipients(); got != nil {
		t.Errorf("no client: %v", got)
	}
}
