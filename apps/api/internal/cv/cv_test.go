package cv

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

const sampleCV = `OCTAVIAN EXAMPLE
Senior Backend Engineer - Contractor

Contact
+40 700 000 000
someone@example.com
Bucharest, Romania
in/ someone-example
Github.com/ someoneexample

ABOUT ME
I am a Senior Backend Engineer with 12+ years of experience building distributed
systems in fully remote environments.

Languages
Golang 5-6 years
Python 7 years
SQL 12 years

WORK EXPERIENCE
Senior Platform Engineer Dec 2022 - Present
Distributed Indexing Systems | Brightloom
- Developed and maintained distributed ingestion pipelines for large-scale work.
Skills: Node.js, Golang, TypeScript

Senior Engineer Jan 2022 - Jul 2022
Stock Planning Platform | Retail Company | NORDVIK DATA
- Modernized backend systems for inventory forecasts and warehouse simulations.

EDUCATION
University of Lowmoor
M.A. Computer engineering
2009 - 2012
`

func TestExtractTextReadsPlainText(t *testing.T) {
	text, format, err := ExtractText("cv.txt", []byte(sampleCV))
	if err != nil {
		t.Fatal(err)
	}
	if format != FormatText {
		t.Fatalf("format = %q, want %q", format, FormatText)
	}
	if !strings.Contains(text, "Senior Platform Engineer") {
		t.Fatal("extraction lost content")
	}
}

func TestExtractTextReadsDOCX(t *testing.T) {
	document := `<?xml version="1.0"?><w:document xmlns:w="x"><w:body>` +
		`<w:p><w:r><w:t>Jane Example</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>Senior Backend</w:t></w:r><w:tab/><w:r><w:t>Engineer</w:t></w:r></w:p>` +
		`</w:body></w:document>`
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	writer, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = writer.Write([]byte(document)); err != nil {
		t.Fatal(err)
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}

	text, format, err := ExtractText("cv.docx", buffer.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if format != FormatDOCX {
		t.Fatalf("format = %q, want %q", format, FormatDOCX)
	}
	if !strings.Contains(text, "Jane Example") || !strings.Contains(text, "Senior Backend Engineer") {
		t.Fatalf("unexpected DOCX text: %q", text)
	}
}

func TestDetectFormatPrefersContentOverExtension(t *testing.T) {
	// A PDF saved with the wrong extension must still be read as a PDF.
	if got := DetectFormat("cv.docx", []byte("%PDF-1.7\n...")); got != FormatPDF {
		t.Fatalf("DetectFormat = %q, want %q", got, FormatPDF)
	}
	if got := DetectFormat("cv.bin", []byte{0x00, 0x01, 0x02, 0xff}); got != "" {
		t.Fatalf("DetectFormat = %q, want an unsupported result", got)
	}
}

func TestExtractTextRejectsEmptyAndUnknown(t *testing.T) {
	if _, _, err := ExtractText("cv.pdf", nil); err != ErrEmptyFile {
		t.Fatalf("err = %v, want ErrEmptyFile", err)
	}
	if _, _, err := ExtractText("cv.bin", []byte{0x00, 0x01, 0x02, 0xff}); err != ErrUnknownFormat {
		t.Fatalf("err = %v, want ErrUnknownFormat", err)
	}
}

func TestParseReadsContactDetails(t *testing.T) {
	parsed := Parse(sampleCV)
	cases := map[string]string{
		"name":     "Octavian Example",
		"email":    "someone@example.com",
		"phone":    "+40 700 000 000",
		"location": "Bucharest, Romania",
		"linkedin": "https://www.linkedin.com/in/someone-example",
		"github":   "https://github.com/someoneexample",
		"title":    "Senior Backend Engineer - Contractor",
	}
	got := map[string]string{
		"name": parsed.Name, "email": parsed.Email, "phone": parsed.Phone,
		"location": parsed.Location, "linkedin": parsed.LinkedIn,
		"github": parsed.GitHub, "title": parsed.CurrentTitle,
	}
	for field, want := range cases {
		if got[field] != want {
			t.Errorf("%s = %q, want %q", field, got[field], want)
		}
	}
	if parsed.YearsExperience == nil || *parsed.YearsExperience != 12 {
		t.Errorf("years = %v, want 12", parsed.YearsExperience)
	}
}

func TestParseReadsSkillsWithDurations(t *testing.T) {
	parsed := Parse(sampleCV)
	years := map[string]float64{}
	for _, skill := range parsed.Skills {
		years[skill.Name] = skill.Years
	}
	// "Golang 5-6 years" claims up to six.
	if years["Golang"] != 6 {
		t.Errorf("Golang years = %v, want 6", years["Golang"])
	}
	if years["SQL"] != 12 {
		t.Errorf("SQL years = %v, want 12", years["SQL"])
	}
	// Skills listed on a "Skills:" line have no duration but must still appear.
	if _, ok := years["TypeScript"]; !ok {
		t.Errorf("expected TypeScript from the Skills line, got %v", parsed.Skills)
	}
}

func TestParseReadsRolesAndEmployers(t *testing.T) {
	parsed := Parse(sampleCV)
	if len(parsed.Experiences) != 2 {
		t.Fatalf("expected 2 roles, got %d: %+v", len(parsed.Experiences), parsed.Experiences)
	}
	first := parsed.Experiences[0]
	if first.Title != "Senior Platform Engineer" || first.Company != "Brightloom" {
		t.Errorf("first role = %q at %q", first.Title, first.Company)
	}
	if !first.Current || first.EndDate != "" {
		t.Errorf("a role ending in Present must be current, got %+v", first)
	}
	// "Project | Client | Employer" names the employer last, and the employer is
	// what gets excluded from future matches.
	if parsed.Experiences[1].Company != "NORDVIK DATA" {
		t.Errorf("second employer = %q, want NORDVIK DATA", parsed.Experiences[1].Company)
	}
}

func TestParseDoesNotTreatEducationDatesAsRoles(t *testing.T) {
	parsed := Parse(sampleCV)
	for _, experience := range parsed.Experiences {
		if strings.Contains(strings.ToLower(experience.Title), "university") {
			t.Fatalf("an education entry became a role: %+v", experience)
		}
	}
	if len(parsed.Education) == 0 || !strings.Contains(parsed.Education[0], "Lowmoor") {
		t.Fatalf("education = %v", parsed.Education)
	}
}

func TestParseWarnsAboutMissingFacts(t *testing.T) {
	parsed := Parse("Just some prose with no structure at all.")
	if len(parsed.Warnings) == 0 {
		t.Fatal("a CV this poor must produce warnings rather than a confident empty profile")
	}
	joined := strings.Join(parsed.Warnings, " ")
	for _, want := range []string{"name", "email", "experience", "skills"} {
		if !strings.Contains(strings.ToLower(joined), want) {
			t.Errorf("warnings should mention %q: %v", want, parsed.Warnings)
		}
	}
}

func TestParseInventsNothing(t *testing.T) {
	parsed := Parse("OCTAVIAN EXAMPLE\nSenior Backend Engineer\n")
	if parsed.Email != "" || parsed.Phone != "" || len(parsed.Experiences) != 0 || parsed.YearsExperience != nil {
		t.Fatalf("absent facts must stay absent, got %+v", parsed)
	}
}

func TestCleanNormalisesLigaturesAndBlankRuns(t *testing.T) {
	got := Clean("o\ufb03ce\r\n\n\n\nwork\u200b\ufeff")
	if !strings.Contains(got, "office") {
		t.Errorf("ligature not expanded: %q", got)
	}
	if strings.Contains(got, "\n\n\n") {
		t.Errorf("blank runs not collapsed: %q", got)
	}
	if strings.ContainsRune(got, '\u200b') || strings.ContainsRune(got, '\ufeff') {
		t.Errorf("zero-width characters survived: %q", got)
	}
}

func TestTidySpacingRepairsSplitsWithoutBreakingWords(t *testing.T) {
	cases := map[string]string{
		"Dec 202 2 - Present":         "Dec 2022 - Present",
		"workflows .":                 "workflows.",
		"cloud - native":              "cloud-native",
		"Node .js":                    "Node.js",
		"S enior Platform":            "Senior Platform",
		"(S enior Platform)":          "(Senior Platform)",
		"USB Type-C cables":           "USB Type-C cables",
		"Role:\u00a0S enior Platform": "Role:\u00a0Senior Platform",
		"Header\nS enior P latform":   "Header\nSenior Platform",
		"[S enior Platform]":          "[Senior Platform]",
		"\u2022 S enior Platform":     "\u2022 Senior Platform",
		// Any Unicode space or line break may precede the letter.
		"Header\u2028S enior Platform": "Header\u2028Senior Platform",
		"Header\u2029S enior Platform": "Header\u2029Senior Platform",
		"Header\u0085S enior Platform": "Header\u0085Senior Platform",
		"Header\u000bS enior Platform": "Header\u000bSenior Platform",
		"Role:\u2003S enior Platform":  "Role:\u2003Senior Platform",
		"Role:\u202fS enior Platform":  "Role:\u202fSenior Platform",
		"Role:\u3000S enior Platform":  "Role:\u3000Senior Platform",
		// The letter must follow a separator, not a quote or slash.
		"\"S enior Platform": "\"S enior Platform",
		"/S enior Platform":  "/S enior Platform",
		// A bullet glued to the letter is no separator either.
		"•S enior Platform": "•S enior Platform",
		// Any initial, not only S, at the start of a line.
		"Header\nE xperience": "Header\nExperience",
		// Single-letter English words must survive.
		"I focus on building": "I focus on building",
		"A quick summary":     "A quick summary",
	}
	for input, want := range cases {
		if got := tidySpacing(input); got != want {
			t.Errorf("tidySpacing(%q) = %q, want %q", input, got, want)
		}
	}
}

// A one-letter word that stands on its own is not the first letter of a split
// heading: the repair joins only where a heading starts.
func TestTidySpacingKeepsOneLetterWords(t *testing.T) {
	cases := map[string]string{
		"C programming":                     "C programming",
		"R scripts":                         "R scripts",
		"Plan B testing":                    "Plan B testing",
		"Vitamin D supplements":             "Vitamin D supplements",
		"Skills: C programming, R scripts":  "Skills: C programming, R scripts",
		"- C programming and R scripts":     "- C programming and R scripts",
		"Wrote the drivers in C\nservices":  "Wrote the drivers in C\nservices",
		"Header S\nenior Platform":          "Header S\nenior Platform",
		"Embedded C developer, R scripting": "Embedded C developer, R scripting",
		// Only the line-break rule keeps these apart.
		"S\nenior":                  "S\nenior",
		"Header\nS\nenior Platform": "Header\nS\nenior Platform",
		// With a word before it on the line, a letter may be a word itself.
		"Acme Ltd S enior Engineer": "Acme Ltd S enior Engineer",
		// Split headings are still repaired, C and R ones included.
		"S enior C loud E ngineer":      "Senior Cloud Engineer",
		"C loud E ngineer":              "C loud E ngineer",
		"1. P rofessional E xperience":  "1. Professional Experience",
		"2019 - 2021 S enior E ngineer": "2019 - 2021 Senior Engineer",
		"Acme Ltd | S enior Engineer":   "Acme Ltd | Senior Engineer",
		"Acme (S enior Engineer)":       "Acme (Senior Engineer)",
		"R elevant E xperience":         "Relevant Experience",
		"P rofessional E xperience":     "Professional Experience",
		"SKILLS\nC ertifications":       "SKILLS\nCertifications",
		"R eferences":                   "References",
		"• C ore C ompetencies":         "• Core Competencies",
		"S enior P latform E ngineer":   "Senior Platform Engineer",
		"Role: S enior P latform":       "Role: Senior Platform",
	}
	for input, want := range cases {
		if got := tidySpacing(input); got != want {
			t.Errorf("tidySpacing(%q) = %q, want %q", input, got, want)
		}
	}
}

// A line break is never a stray space: punctuation that starts a line stays
// on its own line.
func TestTidySpacingKeepsLineBreaksBeforePunctuation(t *testing.T) {
	cases := map[string]string{
		"Go\n.NET":                 "Go\n.NET",
		"Node\n.js":                "Node\n.js",
		"Go\r\n.NET":               "Go\r\n.NET",
		"Kubernetes \n, Terraform": "Kubernetes \n, Terraform",
		"Uptime\n99 %":             "Uptime\n99%",
		"workflows \t.":            "workflows.",
		"Node  .js, Go ; Rust":     "Node.js, Go; Rust",
	}
	for input, want := range cases {
		if got := tidySpacing(input); got != want {
			t.Errorf("tidySpacing(%q) = %q, want %q", input, got, want)
		}
	}
}

// The bracket and split-year repairs work within a line: a line break is
// never a stray space.
func TestTidySpacingKeepsLineBreaksAfterBracketsAndInYears(t *testing.T) {
	cases := map[string]string{
		"Backend (\n.NET, Go)": "Backend (\n.NET, Go)",
		"Backend [\r\nGo]":     "Backend [\r\nGo]",
		"Room 101\n5 years":    "Room 101\n5 years",
		"Since 202\r\n2 teams": "Since 202\r\n2 teams",
		// On one line both are still repaired.
		"Backend (  Go, Rust)": "Backend (Go, Rust)",
		"Backend [ \tGo]":      "Backend [Go]",
		"Dec 202 2 - Present":  "Dec 2022 - Present",
		"Dec 202\t2 - Present": "Dec 2022 - Present",
	}
	for input, want := range cases {
		if got := tidySpacing(input); got != want {
			t.Errorf("tidySpacing(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestParseDoesNotTakeAPlaceFromADatedRoleLine(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"the issue's CV": {`JANE EXAMPLE
Platform Engineer
Lisbon, Portugal
jane@example.com | +351 912 345 678
PROFESSIONAL EXPERIENCE
Acme | Platform Engineer | 2020 - Present
Globex | Backend Engineer | 2018 - 2023`, "Lisbon, Portugal"},
		"no location line": {`JANE EXAMPLE
Platform Engineer
jane@example.com
PROFESSIONAL EXPERIENCE
Globex | Backend Engineer | 2018 - 2023`, ""},
		"a sentence with a comma is not a place": {`JANE EXAMPLE
Platform Engineer
jane@example.com
Backend engineer focused on payments, data and reliability.
PROFESSIONAL EXPERIENCE
Globex | Backend Engineer | 2018 - 2023`, ""},
		"a longer place name": {`JANE EXAMPLE
Platform Engineer
Rio de Janeiro, Brazil
jane@example.com`, "Rio de Janeiro, Brazil"},
		"an abbreviated place name": {`JANE EXAMPLE
Platform Engineer
St. Petersburg, Russia
jane@example.com`, "St. Petersburg, Russia"},
		"an abbreviated region": {`JANE EXAMPLE
Platform Engineer
Washington, D.C.
jane@example.com`, "Washington, D.C."},
		"a labelled phone with no email": {`JANE EXAMPLE
Platform Engineer
Portugal | Phone: +351 912 345 678`, "Portugal"},
		"a phone with a note and no email": {`JANE EXAMPLE
Platform Engineer
Portugal | +351 912 345 678 (mobile)`, "Portugal"},
		"a phone with a note naming two channels": {`JANE EXAMPLE
Platform Engineer
Portugal | +351 912 345 678 (mobile/WhatsApp)`, "Portugal"},
		"a year beside an email": {`JANE EXAMPLE
Platform Engineer
Lisbon | Available from 2025 | jane@example.com`, "Lisbon"},
		"a role dated with months and dots": {`JANE EXAMPLE
Platform Engineer
jane@example.com
Globex | Backend Engineer | 01.2018 - 12.2023`, ""},
		"a role dated year first": {`JANE EXAMPLE
Platform Engineer
jane@example.com
Globex | Backend Engineer | 2018-01 - 2023-12`, ""},
		"a hyphenated phone still marks the contact line": {`JANE EXAMPLE
Platform Engineer
Portugal | +40-7249-82214 | Remote`, "Portugal"},
		"a phone whose groups look like years": {`JANE EXAMPLE
Platform Engineer
Portugal | +44 20 1999 2001`, "Portugal"},
		"a spaced phone with no email": {`JANE EXAMPLE
Platform Engineer
Portugal | +351 912 345 678`, "Portugal"},
	} {
		if got := Parse(tc.text).Location; got != tc.want {
			t.Errorf("%s: location %q, want %q", name, got, tc.want)
		}
	}
	issueCV := `JANE EXAMPLE
Platform Engineer
Lisbon, Portugal
jane@example.com | +351 912 345 678
PROFESSIONAL EXPERIENCE
Globex | Backend Engineer | 01.2018 - 12.2023`
	if got := Parse(issueCV).Phone; got != "+351 912 345 678" {
		t.Errorf("phone %q", got)
	}
	if got := Parse(`JANE EXAMPLE
Platform Engineer
jane@example.com
Globex | Backend Engineer | 01.2018 - 12.2023`).Phone; got != "" {
		t.Errorf("a date range read as the phone: %q", got)
	}
}

func TestParseReadsALabelledPhone(t *testing.T) {
	for _, line := range []string{
		"Phone: +351 912 345 678",
		"Tel. +351 912 345 678",
		"Portugal | Mobile: +351 912 345 678",
		"+351 912 345 678 (mobile)",
		"M: +351 912 345 678 | jane@example.com",
		"T. +351 912 345 678",
		"+351 912 345 678 (mobile/WhatsApp)",
		"+351 912 345 678 (WhatsApp & Signal)",
	} {
		if got := Parse("JANE EXAMPLE\nPlatform Engineer\n" + line).Phone; got != "+351 912 345 678" {
			t.Errorf("%q: phone %q", line, got)
		}
	}
	for _, line := range []string{
		"Globex | Backend Engineer | Phone: 01.2018 - 12.2023",
		"Tel. 2018.01 - 2023.12",
		"120 000 000 (requests a day)",
		"Lisbon | 1.200.000.000 (monthly events)",
	} {
		if got := Parse("JANE EXAMPLE\nPlatform Engineer\n" + line).Phone; got != "" {
			t.Errorf("%q: phone %q, want none", line, got)
		}
	}
}
