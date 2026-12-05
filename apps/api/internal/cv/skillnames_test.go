package cv

import "testing"

// A full stop that starts a skill name is part of it; one that ends an entry
// is punctuation.
func TestParseKeepsAFullStopThatStartsASkillName(t *testing.T) {
	head := "JANE EXAMPLE\nPlatform Engineer\njane@example.com\n"
	for name, tc := range map[string]struct {
		text string
		want []string
		not  []string
	}{
		"a categorised entry": {
			head + "SKILLS\nLanguages: Go, .NET\n",
			[]string{"Go", ".NET"}, []string{"NET"},
		},
		"first in a categorised entry": {
			head + "SKILLS\nBackend: .NET, Node.js, Go.\n",
			[]string{".NET", "Node.js", "Go"}, []string{"NET", "Go."},
		},
		"a wrapped categorised entry": {
			head + "SKILLS\nLanguages: C#,\n.NET, Go\n",
			[]string{"C#", ".NET", "Go"}, []string{"NET"},
		},
		"inside brackets": {
			head + "SKILLS\nBackend: Microsoft stack (.NET, C#), Go\n",
			[]string{".NET", "C#", "Go"}, []string{"NET"},
		},
		"a skills line": {
			head + "Skills: .NET, Go,.NET Core, Rust.\n",
			[]string{".NET", "Go", ".NET Core", "Rust"}, []string{"NET", "NET Core", "Rust."},
		},
		"a full stop and a space": {
			head + "SKILLS\nLanguages: Go, . Rust, .5 years\n",
			[]string{"Go", "Rust"}, []string{". Rust", ".Rust", ".5 years"},
		},
		"an ellipsis": {
			head + "SKILLS\nLanguages: Go, ...Rust\nSkills: Perl, ...Ruby\n",
			[]string{"Go", "Rust", "Perl", "Ruby"}, []string{".Rust", ".Ruby"},
		},
		"a thin space on a skills line": {
			head + "Skills: Go,\u2009Rust\u2009., \u2009.NET\n",
			[]string{"Go", "Rust", ".NET"}, []string{"NET"},
		},
		"punctuation alone is no skill": {
			head + "SKILLS\nLanguages: Go, ., - , .;\n",
			[]string{"Go"}, []string{".", "", "-", ".;"},
		},
	} {
		have := map[string]bool{}
		for _, s := range Parse(tc.text).Skills {
			have[s.Name] = true
		}
		for _, skill := range tc.want {
			if !have[skill] {
				t.Errorf("%s: missing skill %q in %v", name, skill, have)
			}
		}
		for _, skill := range tc.not {
			if have[skill] {
				t.Errorf("%s: %q is not a skill, got %v", name, skill, have)
			}
		}
	}
}
