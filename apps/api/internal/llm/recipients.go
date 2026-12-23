package llm

import "strings"

// Recipient says in words who gets the text of a request: nothing of the
// command, its arguments, an address or a model, which anyone may read.
type Recipient struct {
	Name string
	// Where completes "The text ..." for that recipient.
	Where  string
	Backup bool
}

// Recipients lists who the configured providers send text to.
func (c *Client) Recipients() []Recipient {
	if !c.Enabled() {
		return nil
	}
	out := []Recipient{recipientOf(c.provider)}
	if c.backup != nil {
		backup := recipientOf(c.backup)
		backup.Backup = true
		out = append(out, backup)
	}
	return out
}

func recipientOf(p Provider) Recipient {
	switch p := p.(type) {
	case *CLI:
		// The tool's own settings can name another service, which its command does not show.
		command := strings.ToLower(p.Command[strings.LastIndexAny(p.Command, `/\`)+1:])
		command, _, _ = strings.Cut(command, ".")
		switch command {
		case "claude":
			return Recipient{Name: "Claude, the command-line tool by Anthropic", Where: "is given to the Claude command-line tool on this server, which sends it to Anthropic, or to another service the operator set that tool up to use"}
		case "codex":
			return Recipient{Name: "Codex, the command-line tool by OpenAI", Where: "is given to the Codex command-line tool on this server, which sends it to OpenAI, or to another service the operator set that tool up to use"}
		}
		return Recipient{Name: "An AI tool the operator chose", Where: "is given to that command-line tool on this server, which can send it on to the company behind it"}
	case *Ollama:
		// Where that server is, and who runs it, cannot be told from its address.
		where := "goes to the Ollama server the operator set up"
		if _, tag, _ := strings.Cut(p.Model(), ":"); tag == "cloud" || strings.HasSuffix(tag, "-cloud") {
			where += ". The AI chosen there is marked as one that runs in Ollama's own cloud, so that server can pass the text on to Ollama"
		}
		return Recipient{Name: "Ollama", Where: where}
	}
	return Recipient{Name: "An AI provider the operator chose", Where: "goes to that provider"}
}
