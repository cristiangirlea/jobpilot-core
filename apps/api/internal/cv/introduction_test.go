package cv

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"jobpilot/core/api/internal/models"
)

// Invented person and companies.
const introHeader = "JANE EXAMPLE\nPlatform Engineer\nLisbon, Portugal\njane@example.com | +351 912 345 678\n"
const introProse = "Platform engineer with 9 years overall experience building distributed systems.\nI deliver reliable services across product teams."
const introRoles = "\nPROFESSIONAL EXPERIENCE\nAcme | Platform Engineer | 2020 - Present\n- Deployed reliable services on\nAWS EKS.\n- Moved the object store to\nS3.\n- Added monitoring and alerts.\nGlobex | Backend Engineer | 2018 - 2020\n- Built the billing service.\n"

func TestParseReadsHeadedAndUnheadedSummaries(t *testing.T) {
	for _, heading := range []string{"", "SUMMARY\n", "Professional Summary\n"} {
		t.Run(strings.TrimSpace(heading), func(t *testing.T) {
			p := Parse(introHeader + heading + introProse + introRoles)
			if p.Summary != strings.ReplaceAll(introProse, "\n", " ") {
				t.Errorf("summary = %q", p.Summary)
			}
			if p.YearsExperience == nil || *p.YearsExperience != 9 {
				t.Errorf("overall years = %v, want 9", p.YearsExperience)
			}
			for _, w := range p.Warnings {
				if strings.Contains(w, "summary") || strings.Contains(w, "Overall years") {
					t.Errorf("unexpected warning %q", w)
				}
			}
			if len(p.Experiences) != 2 || !strings.Contains(p.Experiences[0].Description, "on AWS EKS.") ||
				!strings.Contains(p.Experiences[0].Description, "to S3.") {
				t.Fatalf("wrapped prose lost: %+v", p.Experiences)
			}
		})
	}
}

func TestParseOverallYearsAreNotTechnologyYearsOrRoleSums(t *testing.T) {
	for _, tc := range []struct {
		name, summary string
		want          *float64
	}{
		{"overall", "I have 9 years overall experience and 5 years of experience in Go.", floatPointer(9)},
		{"overall wins", "I have 5 years of experience in Go and 9 years of overall experience.", floatPointer(9)},
		{"total", "Engineer with 9.5 years of total experience across product teams.", floatPointer(9.5)},
		{"standard", "I have 12+ years of experience building reliable systems.", floatPointer(12)},
		{"implied", "Platform engineer with 11+ years building reliable systems.", floatPointer(11)},
		{"zero", "I have 0 years of experience and I am keen to learn.", floatPointer(0)},
		{"no of", "Engineer with 10 years experience across product teams.", floatPointer(10)},
		{"apostrophe", "Engineer with 10 years' experience across product teams.", floatPointer(10)},
		{"curly apostrophe", "Engineer with 10 years’ experience across product teams.", floatPointer(10)},
		{"across a sentence end", "Spent 3 years at Example Corp. Experience leading teams is my strength.", nil},
		{"dotted technology", "I have 4 years of Node.js experience.", nil},
		{"field before experience", "I have 12 years of software engineering experience.", floatPointer(12)},
		{"area before experience", "I have 8 years of backend experience.", floatPointer(8)},
		{"technology before experience", "I have 5 years of Go experience.", nil},
		{"general domain", "I have 12+ years of experience with distributed systems.", floatPointer(12)},
		{"general field", "I have 10 years of experience in backend development, mostly in Go.", floatPointer(10)},
		{"general field using a technology", "I have 12 years of experience in software engineering using Go and Kubernetes.", floatPointer(12)},
		{"industry working with a technology", "Developer with 15 years of experience in the IT industry working with Java.", floatPointer(15)},
		{"practice", "I have 10 years of experience in agile teams.", floatPointer(10)},
		{"technology", "I have 5 years of experience in Go.", nil},
		{"listed discipline in brackets", "Backend engineer working with Go, Kubernetes, DevOps (4 years experience).", nil},
		{"listed with and", "I work with Terraform and SRE (5 years experience).", nil},
		{"technology then context", "I have 5 years of experience with Kubernetes in production.", nil},
		{"long technology clause", "I have 5 years of experience in Go building high throughput event driven payment processing services daily.", nil},
		{"general then technology", "I have 9 years of experience with distributed systems and Go.", floatPointer(9)},
		{"technology list", "I have 6 years of experience using Python and Django.", nil},
		{"professional technology", "I have 5 years of professional experience with Kubernetes.", nil},
		{"labelled technology", "Go: 5 years of experience.", nil},
		{"technology before years", "I have Go experience spanning 5 years.", nil},
		{"unknown with overlapping roles", "I build reliable distributed systems for product teams.", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The skills carry longer durations than any summary claim, and the
			// roles overlap: neither may stand in for overall experience.
			p := Parse(introHeader + "SUMMARY\n" + tc.summary + introRoles + "SKILLS\nPython 15 years\n")
			if (p.YearsExperience == nil) != (tc.want == nil) || (tc.want != nil && *p.YearsExperience != *tc.want) {
				t.Fatalf("years = %v, want %v", deref(p.YearsExperience), deref(tc.want))
			}
			data, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			warned := strings.Contains(strings.Join(p.Warnings, " "), "Overall years")
			if tc.want == nil && (!strings.Contains(string(data), `"years_experience":null`) || !warned) {
				t.Fatalf("unknown overall years must be null and warn: %s", data)
			}
			if tc.want != nil && warned {
				t.Fatalf("stated overall years must not warn: %v", p.Warnings)
			}
		})
	}
}

// The summary is the only place an overall claim is read from; a phrase deep
// in a role is about that role.
func TestParseDoesNotReadOverallYearsFromARole(t *testing.T) {
	p := Parse(introHeader + "PROFESSIONAL EXPERIENCE\nAcme | Platform Engineer | 2020 - Present\n- Led a team with 10 years of experience in payments.\n")
	if p.YearsExperience != nil {
		t.Fatalf("years = %v, want unknown", *p.YearsExperience)
	}
}

// A headline that states overall years counts when the summary does not.
func TestParseReadsOverallYearsFromTheHeadline(t *testing.T) {
	p := Parse("JANE EXAMPLE\nPlatform Engineer | 12+ years of experience\njane@example.com\nSUMMARY\nI build reliable systems.\n" + introRoles)
	if p.YearsExperience == nil || *p.YearsExperience != 12 {
		t.Fatalf("years = %v, want 12", deref(p.YearsExperience))
	}
	for _, top := range []string{"JANE EXAMPLE\nPlatform Engineer (12+ years of experience)\n",
		"JANE EXAMPLE\nSenior Go Engineer (12+ years of experience)\n",
		"JANE RUBY\nEngineer (12 years of experience)\n",
		"JANE RUBY\nBuilding reliable platforms (12 years of experience)\n"} {
		p = Parse(top + "jane@example.com\n" + introRoles)
		if p.YearsExperience == nil || *p.YearsExperience != 12 {
			t.Errorf("%q: bracketed headline years = %v, want 12", top, deref(p.YearsExperience))
		}
	}
	// A short keyword line ends the headline before any years it holds.
	if p := Parse("JANE EXAMPLE\nPlatform Engineer\nGo, Kubernetes, Terraform, PostgreSQL, 5 years experience\n" + introRoles); p.YearsExperience != nil {
		t.Errorf("keyword line years = %v, want unknown", *p.YearsExperience)
	}
	for _, top := range []string{"Go Engineer | 5 years of experience in Go\njane@example.com\n",
		"Platform Engineer\njane@example.com\nSkills: Go (5 years experience), Kubernetes\n",
		"Platform Engineer\njane@example.com\nGo (5 years experience), Kubernetes, Terraform, PostgreSQL\n"} {
		if p := Parse("JANE EXAMPLE\n" + top + introRoles); p.YearsExperience != nil {
			t.Errorf("%q: years = %v, want unknown", top, *p.YearsExperience)
		}
	}
}

func floatPointer(n float64) *float64 { return &n }

func deref(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func TestParseIntroductionDoesNotSwallowOtherSections(t *testing.T) {
	for _, suffix := range []string{
		"SKILLS\nLanguages: Go, Python, TypeScript, Rust, SQL, Java\n",
		"EXPERIENCE\nAcme | Backend Engineer | 2020 - Present\n- Built reliable distributed systems for product teams.\n",
		"Skills: Go, Python, TypeScript, Rust, SQL, Java\n",
		"Acme | Backend Engineer | 2020 - Present\n- Built reliable distributed systems for product teams.\n",
	} {
		p := Parse(introHeader + suffix)
		if p.Summary != "" || p.YearsExperience != nil {
			t.Fatalf("non-summary became an introduction: %q -> %q", suffix, p.Summary)
		}
	}
}

func TestParseIntroductionAfterAContactHeadingAndALongTitle(t *testing.T) {
	p := Parse("JANE EXAMPLE\nSenior Payments & Backend Engineer - Contractor\nCONTACT\njane@example.com\n+351 912 345 678\n" +
		introProse + introRoles)
	if p.CurrentTitle != "Senior Payments & Backend Engineer - Contractor" || p.Summary != strings.ReplaceAll(introProse, "\n", " ") {
		t.Fatalf("title %q, summary %q", p.CurrentTitle, p.Summary)
	}
	// Without a name to anchor on, nothing is read as an introduction.
	if p := Parse("jane@example.com\n" + introProse + introRoles); p.Summary != "" {
		t.Fatalf("introduction without identity: %q", p.Summary)
	}
}

func TestParseIntroductionKeepsCommaProseAndSkipsSeparatedLines(t *testing.T) {
	prose := "Backend engineer focused on payments, data and reliability.\nI deliver reliable services, mostly for product teams."
	for _, header := range []string{
		introHeader,
		"JANE EXAMPLE\nPlatform Engineer\nLisbon, Portugal · Remote · Open to relocation\njane@example.com\n",
		"JANE EXAMPLE\nPlatform Engineer\nGo, Python, TypeScript, Rust, SQL, Java, Kafka\njane@example.com\n",
		"JANE EXAMPLE\nPlatform Engineer\nGo • Kubernetes • AWS • PostgreSQL • Kafka • gRPC\n",
		"JANE EXAMPLE\nPlatform Engineer\nGolang, Python, microservices, Kubernetes, Terraform, PostgreSQL\n",
		"JANE EXAMPLE\nPlatform Engineer\nReact, Node.js, Express, MongoDB, docker, kubernetes\n",
		"JANE EXAMPLE\nPlatform Engineer\nLisbon, Portugal\n",
	} {
		p := Parse(header + prose + introRoles)
		if p.Summary != strings.ReplaceAll(prose, "\n", " ") {
			t.Errorf("%q: summary = %q", header, p.Summary)
		}
	}
	// A sentence that lists technologies is prose, first or in the middle.
	techProse := "Backend engineer with Go, Python, Kafka, PostgreSQL and Kubernetes experience.\nI deliver reliable services for product teams.\nI mentor engineers in Go, Python, Kafka, PostgreSQL and Kubernetes.\nI run the on-call rotation."
	if p := Parse(introHeader + techProse + introRoles); p.Summary != strings.ReplaceAll(techProse, "\n", " ") {
		t.Errorf("technology prose: summary = %q", p.Summary)
	}
	// A keyword line with no prose below it is not an introduction either.
	if p := Parse("JANE EXAMPLE\nPlatform Engineer\nGo, Python, TypeScript, Rust, SQL, Java, Kafka\n" + introRoles); p.Summary != "" {
		t.Errorf("keyword line became the summary: %q", p.Summary)
	}
}

func TestParseCombinedSectionHeadingVariants(t *testing.T) {
	for _, heading := range []string{"LANGUAGES & EDUCATION", "Languages and Education", "EDUCATION & LANGUAGE", "EDUCATION, LANGUAGES",
		"EDUCATION & LANGUAGES / CERTIFICATES"} {
		for i := 0; i < 20; i++ { // map order must not decide it
			p := Parse(introHeader + heading + "\nExample College\nB.Sc. Physics\nSpanish - C1\n")
			if strings.Join(p.Education, "|") != "Example College|B.Sc. Physics" || strings.Join(p.Languages, "|") != "Spanish - C1" {
				t.Fatalf("%s: education %q, languages %q", heading, p.Education, p.Languages)
			}
		}
	}
}

func TestParseCombinedSectionWithALanguagesLabelOnItsOwnLine(t *testing.T) {
	p := Parse(introHeader + "EDUCATION & LANGUAGES\nExample University\nB.Sc. Mathematics\nLanguages\nEnglish, Portuguese\n")
	if strings.Join(p.Education, "|") != "Example University|B.Sc. Mathematics" || strings.Join(p.Languages, "|") != "English|Portuguese" {
		t.Fatalf("education %q, languages %q", p.Education, p.Languages)
	}
	for _, tc := range []struct{ text, education, languages string }{
		// Languages first, with the list on the label's line.
		{"LANGUAGES & EDUCATION\nLanguages: English (fluent), German - B2\nExample University\nB.Sc. Physics\n",
			"Example University|B.Sc. Physics", "English (fluent)|German - B2"},
		// Languages first under a bare label, then the degree.
		{"LANGUAGES & EDUCATION\nLanguages\nEnglish, Portuguese\nExample University\nB.Sc. Physics\n",
			"Example University|B.Sc. Physics", "English|Portuguese"},
		// Levels with a second level or a bracketed note, no label.
		{"EDUCATION & LANGUAGES\nExample University\nEnglish – C1 (Advanced)\nGerman (B2, Intermediate)\nFrench: C2 / native\n",
			"Example University", "English – C1 (Advanced)|German (B2, Intermediate)|French: C2 / native"},
		// A level with a certificate note is not classified: it stays where it is.
		{"EDUCATION & LANGUAGES\nExample University\nGerman - B2 (Goethe certificate)\n",
			"Example University|German - B2 (Goethe certificate)", ""},
		// Labelled parts, languages first, then an Education label.
		{"LANGUAGES & EDUCATION\nLanguages\nEnglish\nPortuguese\nEducation\nExample Institute of Arts\nDiploma in Design\n",
			"Example Institute of Arts|Diploma in Design", "English|Portuguese"},
		// Education lines with a level word stay education.
		{"EDUCATION & LANGUAGES\nExample University\nThesis: Advanced methods in distributed systems\nCourse - Advanced Algorithms\nDegree: Professional Doctorate\nSpanish: native speaker\n",
			"Example University|Thesis: Advanced methods in distributed systems|Course - Advanced Algorithms|Degree: Professional Doctorate", "Spanish: native speaker"},
	} {
		p := Parse(introHeader + tc.text)
		if strings.Join(p.Education, "|") != tc.education || strings.Join(p.Languages, "|") != tc.languages {
			t.Errorf("%q: education %q, languages %q", tc.text, p.Education, p.Languages)
		}
	}
	// A line that merely starts with the word stays where it is.
	if !strings.Contains(strings.Join(Parse(introHeader+"EDUCATION & LANGUAGES\nLanguage and Literature, Example College\n").Education, "|"), "Language and Literature") {
		t.Fatal("a degree starting with Language was read as a languages label")
	}
}

func TestTailorWithUnknownYearsKeepsTheProfileValue(t *testing.T) {
	merged, _ := withCV(models.Profile{Name: "Jane Example"}, introHeader+"SUMMARY\nI build reliable systems.\n"+introRoles)
	if merged.YearsExperience != 0 {
		t.Fatalf("years = %v, want 0 (unknown)", merged.YearsExperience)
	}
	merged, _ = withCV(models.Profile{Name: "Jane Example"}, introHeader+introProse+introRoles)
	if merged.YearsExperience != 9 {
		t.Fatalf("years = %v, want 9", merged.YearsExperience)
	}
}

func TestParseKeepsShortUppercaseTechnicalLinesOutOfHeadings(t *testing.T) {
	for _, line := range []string{"AWS EKS.", "S3.", "HTTP/2", "SQL", "GCP AND AWS", "CI/CD", "EKS, ECS AND S3.",
		"EXPERIENCE WITH AWS EKS.", "ABOUT 40 SERVICES ON AWS", "SKILLS IN GO AND RUST"} {
		if section, ok := headingFor(line); ok {
			t.Errorf("technical line %q became heading %q", line, section)
		}
	}
	// Headings that run on past their keyword still count.
	for line, want := range map[string]string{"PROFESSIONAL EXPERIENCE - CONTINUED": "experience",
		"SELECTED PROJECTS & OPEN SOURCE (github.com/someone)": "projects", "TECHNICAL SKILLS & TOOLS": "skills"} {
		if section, ok := headingFor(line); !ok || section != want {
			t.Errorf("heading %q = %q, want %q", line, section, want)
		}
	}
	p0 := Parse(introHeader + "PROFESSIONAL EXPERIENCE\nAcme | Platform Engineer | 2020 - Present\n- Ran forty services with\nEXPERIENCE WITH AWS EKS.\n- Added alerts.\n")
	if len(p0.Experiences) != 1 || p0.Experiences[0].Description != "- Ran forty services with EXPERIENCE WITH AWS EKS.\n- Added alerts." {
		t.Errorf("capitalised wrap ended the role: %+v", p0.Experiences)
	}
	p := Parse(introHeader + "PROFESSIONAL EXPERIENCE\nAcme | Platform Engineer | 2020 - Present\n- Served traffic over\nHTTP/2 AND GRPC.\n- Kept the edge on\nGCP AND AWS.\n")
	want := "- Served traffic over HTTP/2 AND GRPC.\n- Kept the edge on GCP AND AWS."
	if len(p.Experiences) != 1 || p.Experiences[0].Description != want {
		t.Fatalf("roles = %+v", p.Experiences)
	}
}

func TestParseCombinedEducationLanguagesAndPageFurniture(t *testing.T) {
	text := introHeader + introProse + introRoles + "1\nEDUCATION & LANGUAGES\nExample University\nM.Sc. Computer Science\n2016 - 2018\n2\n" +
		"Languages: English (fluent), Portuguese (native)\nGerman - B2\nPage 3 of 3"
	p := Parse(text)
	if strings.Join(p.Education, "|") != "Example University|M.Sc. Computer Science|2016 - 2018" {
		t.Errorf("education = %q", p.Education)
	}
	if strings.Join(p.Languages, "|") != "English (fluent)|Portuguese (native)|German - B2" {
		t.Errorf("languages = %q", p.Languages)
	}
	if p.Text != text {
		t.Fatal("the extracted text must stay as it was, for review")
	}
	for _, heading := range []string{"EDUCATION AND LANGUAGES", "Education & Languages", "EDUCATION & LANGUAGES:"} {
		p := Parse(introHeader + heading + "\nExample College\nB.Sc. Physics\nSpanish - C1\n")
		if strings.Join(p.Education, "|") != "Example College|B.Sc. Physics" || strings.Join(p.Languages, "|") != "Spanish - C1" {
			t.Errorf("%s: education %q, languages %q", heading, p.Education, p.Languages)
		}
	}
}

// Bare numbers are dropped only as an ascending page sequence or a final
// one-digit footer; numbers that belong to the text stay.
func TestWithoutPageFurniture(t *testing.T) {
	for _, tc := range []struct{ in, want []string }{
		{[]string{"Education", "Course 3", "101", "2020", "Page 2 of 3", "Page 3"}, []string{"Education", "Course 3", "101", "2020"}},
		{[]string{"Body", "1"}, []string{"Body"}},
		{[]string{"Body", "5"}, []string{"Body", "5"}},
		{[]string{"Intro", "1 / 3", "Body", "2 / 3", "More", "3 / 3"}, []string{"Intro", "Body", "More"}},
		{[]string{"Go", "4 / 5", "Rust", "3 / 5"}, []string{"Go", "4 / 5", "Rust", "3 / 5"}},
		{[]string{"Rating", "4 / 5"}, []string{"Rating", "4 / 5"}},
		// One content number breaks the run, so nothing is dropped: conservative.
		{[]string{"Intro", "1", "Team of", "12", "Body", "2"}, []string{"Intro", "1", "Team of", "12", "Body", "2"}},
		{[]string{"Intro", "1", "Body", "2", "More", "3"}, []string{"Intro", "Body", "More"}},
		{[]string{"Skills", "Go", "5", "SQL", "12"}, []string{"Skills", "Go", "5", "SQL", "12"}},
		{[]string{"Body", "2", "More", "3"}, []string{"Body", "More"}},
		{[]string{"Header", "42"}, []string{"Header", "42"}},
	} {
		if got := withoutPageFurniture(tc.in); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("withoutPageFurniture(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A generated three-page PDF: the extracted text must carry every glyph, so
// the fixes belong to classification and grouping, not to extraction.
func TestParseGeneratedThreePageCV(t *testing.T) {
	pageLines := []string{
		introHeader + introProse + "\nPROFESSIONAL EXPERIENCE\nAcme | Platform Engineer | 2020 - Present\n- Deployed reliable services on\nAWS EKS.",
		"- Moved the object store to\nS3.\nGlobex | Backend Engineer | 2018 - 2020\n- Built the billing service.\nTECHNICAL SKILLS\nCloud: AWS (EKS, S3), GCP\nINDEPENDENT ENGINEERING & OPEN SOURCE\n- Wrote a retry library with usage budgets.",
		"EDUCATION & LANGUAGES\nExample University\nM.Sc. Computer Science\n2016 - 2018\nLanguages: English (fluent), Portuguese (native)",
	}
	var pages []string
	for i, body := range pageLines {
		var b strings.Builder
		for j, line := range splitLines(body) {
			wordLine(&b, 40, 780-float64(j)*16, line)
		}
		wordLine(&b, 290, 30, fmt.Sprint(i+1))
		pages = append(pages, b.String())
	}
	text, format, err := ExtractText("synthetic.pdf", buildPDFPages(pages...))
	if err != nil || format != FormatPDF {
		t.Fatalf("extract: %q, %v", format, err)
	}
	for _, want := range []string{"9 years overall experience", "AWS EKS.", "S3.", "EDUCATION & LANGUAGES", "\n3"} {
		if !strings.Contains(text, want) {
			t.Fatalf("extraction lost %q: %s", want, text)
		}
	}
	p := Parse(text)
	if p.Summary != strings.ReplaceAll(introProse, "\n", " ") || p.YearsExperience == nil || *p.YearsExperience != 9 {
		t.Errorf("summary %q, years %v", p.Summary, deref(p.YearsExperience))
	}
	if len(p.Experiences) != 2 || p.Experiences[0].Description != "- Deployed reliable services on AWS EKS.\n- Moved the object store to S3." ||
		p.Experiences[1].Description != "- Built the billing service." {
		t.Errorf("roles = %+v", p.Experiences)
	}
	if strings.Join(p.Education, "|") != "Example University|M.Sc. Computer Science|2016 - 2018" ||
		strings.Join(p.Languages, "|") != "English (fluent)|Portuguese (native)" {
		t.Errorf("education %q, languages %q", p.Education, p.Languages)
	}
	for _, skill := range p.Skills {
		if strings.Contains(strings.ToLower(skill.Name), "retry") || strings.Contains(skill.Name, "budget") {
			t.Errorf("project prose became a skill: %q", skill.Name)
		}
	}
}
