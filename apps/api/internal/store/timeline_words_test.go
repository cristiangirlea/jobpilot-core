package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jobpilot/core/api/internal/models"
)

func TestATimelineReasonIsJobPilotsOwn(t *testing.T) {
	for reason, want := range map[string]string{
		`The employer's form no longer has the question "Your code 482913 \"QWERTY\"", so nothing was sent.`: "The employer's form no longer has the question “…”, so nothing was sent.",
		`The form asks for "a" and "b\\", which this application does not carry.`:                            "The form asks for “…” and “…”, which this application does not carry.",
		"The employer's form answered 403, so nothing was sent.":                                             "The employer's form answered 403, so nothing was sent.",
		sendStoppedReason + ": This posting has closed: code 482913. It can no longer be applied to.":        sendStoppedReason + ".",
		SendInterrupted: SendInterrupted,
		"":              "",
	} {
		if got := sendReason(reason); got != want {
			t.Errorf("%s\n got %s\nwant %s", reason, got, want)
		}
	}
	for refusal, want := range map[string]string{SendUnverified: SendUnverified, SendAttemptedBefore: SendAttemptedBefore,
		`The answer to "Your code 482913" was drafted for you.`: changedSinceApproval, "This posting has closed: 482913.": changedSinceApproval} {
		if got := refusalReason(refusal); got != want {
			t.Errorf("%s\n got %s\nwant %s", refusal, got, want)
		}
	}
	for reason, want := range map[string]string{CVWithdrawnNotice: CVWithdrawnNotice, "The CV was changed: it was code 482913.pdf.": "", "": ""} {
		if got := describeEvent(models.TimelineEvent{Kind: eventWithdrawn}, "", "", eventData{Reason: reason}); got.Detail != want {
			t.Errorf("a withdrawal for %q says %q", reason, got.Detail)
		}
	}
}

// parsed is every string constant of a package's own files by name, and the
// arguments of each call to one of the named functions.
func parsed(t *testing.T, dir string, calls ...string) (consts map[string]string, args [][]ast.Expr) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatal(len(files), err)
	}
	consts = map[string]string{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, value := range n.Values {
					if lit, ok := value.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						consts[n.Names[i].Name], _ = strconv.Unquote(lit.Value)
					}
				}
			case *ast.CallExpr:
				if f, ok := n.Fun.(*ast.Ident); ok && slices.Contains(calls, f.Name) {
					args = append(args, n.Args)
				}
			}
			return true
		})
	}
	return consts, args
}

// A notice added later is known here too, or the timeline would drop it.
func TestEveryNoticeIsKnownToTheTimeline(t *testing.T) {
	consts, _ := parsed(t, ".")
	known, found := strings.Join(ownNotices, "\n"), 0
	for name, text := range consts {
		if strings.HasSuffix(name, "Notice") {
			found++
			if !strings.Contains(known, text) {
				t.Errorf("%s is not one of ownNotices", name)
			}
		}
	}
	if found < 9 {
		t.Errorf("found %d notices only", found)
	}
}

// What the sender takes from the employer's form it quotes, so sendReason can
// leave it out.
func TestTheSenderQuotesWhatIsNotItsOwn(t *testing.T) {
	consts, calls := parsed(t, "../sender", "HandBack", "Unknown")
	if len(calls) < 27 {
		t.Fatalf("found %d reasons only", len(calls))
	}
	verb := regexp.MustCompile(`%[^qd]`)
	for _, args := range calls {
		text := ""
		switch arg := args[0].(type) {
		case *ast.BasicLit:
			continue
		case *ast.Ident:
			if consts[arg.Name] == "" {
				t.Errorf("%s is no sentence of the sender", arg.Name)
			}
		case *ast.BinaryExpr:
			if lit, ok := arg.X.(*ast.BasicLit); ok {
				text, _ = strconv.Unquote(lit.Value)
			}
			if !strings.HasPrefix(text, sendStoppedReason) {
				t.Errorf("%q goes on with text that is not quoted", text)
			}
		case *ast.CallExpr:
			if lit, ok := arg.Args[0].(*ast.BasicLit); ok {
				text, _ = strconv.Unquote(lit.Value)
			}
			// The name of a provider is one of JobPilot's own.
			if text == "" || verb.MatchString(strings.Replace(text, "JobPilot cannot send %s forms yet", "", 1)) {
				t.Errorf("%q holds a value that is not quoted", text)
			}
		default:
			t.Errorf("a reason of the kind %T", arg)
		}
	}
}
