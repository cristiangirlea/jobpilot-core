package cv

import "testing"

// A line that ends in years names one skill only when nothing else is listed
// before them; a duration on its own is never a skill.
func TestParseReadsYearsOnlyForALoneSkill(t *testing.T) {
	head := "JANE EXAMPLE\nPlatform Engineer\njane@example.com\n"
	for name, tc := range map[string]struct {
		text  string
		years map[string]float64
		not   []string
	}{
		"a categorised line that ends in years": {
			head + "SKILLS\nBackend: Go, Rust, 5 years\n",
			map[string]float64{"Go": 0, "Rust": 0},
			[]string{"Backend: Go, Rust", "Backend: Go, Rust,", "5 years"},
		},
		"a list that ends in years": {
			head + "Go, Rust, Kafka 3 years\n",
			map[string]float64{},
			[]string{"Go, Rust, Kafka", "Go, Rust", "Kafka"},
		},
		"durations in a skills section": {
			head + "SKILLS\nCloud: AWS, 3+ years, 2-4 yrs, 10 years\n",
			map[string]float64{"AWS": 0},
			[]string{"3+ years", "2-4 yrs", "10 years"},
		},
		"a lone skill still takes its years": {
			head + "Golang 5-6 years\nKubernetes: 4 years\nSQL - 12 years\nC++, 5 years\nNode.js: 3 years\n",
			map[string]float64{"Golang": 6, "Kubernetes": 4, "SQL": 12, "C++": 5, "Node.js": 3},
			nil,
		},
		"other ways of writing the years": {
			head + "Terraform 4–6 years\nAnsible 5+ years\nHelm 3 yrs\n",
			map[string]float64{"Terraform": 6, "Ansible": 5, "Helm": 3},
			[]string{"Terraform 4", "Ansible 5+ years", "Helm 3 yrs"},
		},
		"a skill with a bracketed list keeps its years": {
			head + "AWS (EC2, S3) 5 years\n",
			map[string]float64{"AWS (EC2, S3)": 5},
			nil,
		},
		"a skills line that ends in years": {
			head + "Skills: Go, Rust, 5 years\nTools: Docker, 3+ years\nTech: Kotlin, 5 YEARS.\nSkills: 5 years\n",
			map[string]float64{"Go": 0, "Rust": 0, "Docker": 0, "Kotlin": 0},
			[]string{"5 years", "3+ years", "5 YEARS", "5 YEARS.", "Skills", "Tech"},
		},
		"spaces that do not break": {
			head + "Skills: Scala 5 yrs\nElixir 5 yrs\nSenior Engineer with 10 years\n",
			map[string]float64{"Scala": 0, "Elixir": 5},
			[]string{"Scala 5 yrs", "Scala 5 yrs", "Senior Engineer with"},
		},
		"a headline or a date line is no skill": {
			head + "Senior Software Engineer with 10+ years\nBackend Engineer | 8+ years\nFull-time · 3 yrs\nJan 2020 – Present · 4 yrs\nMar 2018 - Dec 2021 3 years\n2018 - now 3 years\n",
			map[string]float64{},
			[]string{"2018 - now", "Senior Software Engineer with", "Backend Engineer |", "Backend Engineer", "Full-time ·", "Full-time", "Jan 2020 – Present ·", "Jan 2020 – Present", "Mar 2018 - Dec 2021"},
		},
		"a version in a skill's name survives": {
			head + "Python 3 5 years\nES6 4 years\nExcel Add-in 4 years\nOutlook Add In 2 years\nWindows Server 2012-2019 6 years\nSKILLS\nLanguages: Python 3, ES6, Windows 10\n",
			map[string]float64{"Python 3": 5, "ES6": 4, "Excel Add-in": 4, "Outlook Add In": 2, "Windows Server 2012-2019": 6, "Windows 10": 0},
			[]string{"Python"},
		},
		"a range on a line of its own": {
			head + "Golang\n2-4 years\n10-15 years\n5 - 6 years\n",
			map[string]float64{},
			[]string{"2", "10", "5", "2-4 years"},
		},
		"years after the last skill of a category": {
			head + "SKILLS\nBackend: Go, Rust 5 years\nData: Kafka, Spark 3 yrs\nDatabases: PostgreSQL 6 years\n",
			map[string]float64{"Go": 0, "Rust": 0, "Kafka": 0, "Spark": 0, "PostgreSQL": 0},
			[]string{"Rust 5 years", "Spark 3 yrs", "PostgreSQL 6 years", "Databases: PostgreSQL"},
		},
	} {
		have := map[string]float64{}
		for _, s := range Parse(tc.text).Skills {
			have[s.Name] = s.Years
		}
		for skill, years := range tc.years {
			if got, ok := have[skill]; !ok || got != years {
				t.Errorf("%s: skill %q years = %v (present %v), want %v; got %v", name, skill, got, ok, years, have)
			}
		}
		for skill, years := range have {
			if _, ok := tc.years[skill]; !ok {
				t.Errorf("%s: unexpected skill %q with %v years; got %v", name, skill, years, have)
			}
		}
		for _, skill := range tc.not {
			if _, ok := have[skill]; ok {
				t.Errorf("%s: %q is not a skill, got %v", name, skill, have)
			}
		}
	}
}
