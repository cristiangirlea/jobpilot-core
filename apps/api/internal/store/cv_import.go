package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"jobpilot/core/api/internal/company"
	"jobpilot/core/api/internal/cv"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/technology"
)

type CVImportRequest struct {
	// Items are the keys the user ticked in the review with this Fingerprint,
	// and nothing else is written. Left out, the three below choose instead.
	Items       importKeys `json:"items"`
	Fingerprint string     `json:"fingerprint"`
	// Fields names which parsed values to copy. Empty means all of them.
	Fields []string `json:"fields"`
	// Importing experience also excludes those employers from job matches,
	// which is a safety rule, so it is opt-in and reported back explicitly.
	ImportExperiences bool `json:"import_experiences"`
	ImportSkills      bool `json:"import_skills"`
}

// importKeys is nil only when the request has none: a client that sends null
// for an empty selection must not get everything imported.
type importKeys []string

func (k *importKeys) UnmarshalJSON(raw []byte) error {
	var keys []string
	if err := json.Unmarshal(raw, &keys); err != nil {
		return err
	}
	if keys == nil {
		return errors.New("items must be a list")
	}
	*k = keys
	return nil
}

type CVImportResponse struct {
	// Unchanged is a reviewed import that had nothing to write.
	Unchanged          bool           `json:"-"`
	Profile            models.Profile `json:"profile"`
	ImportedFields     []string       `json:"imported_fields"`
	AddedExperiences   int            `json:"added_experiences"`
	UpdatedExperiences int            `json:"updated_experiences"`
	AddedSkills        int            `json:"added_skills"`
	UpdatedSkills      int            `json:"updated_skills"`
	ExcludedEmployers  []string       `json:"excluded_employers"`
	SkippedEmptyFields []string       `json:"skipped_empty_fields"`
}

// What importing an item would do to the profile.
const (
	ImportNew     = "new"
	ImportChange  = "change"  // replaces Before
	ImportSimilar = "similar" // adds beside Before, which is likely the same
	ImportSame    = "same"    // is there already; nothing to write
)

// CVImportItem is one thing read from a CV, set against the profile.
type CVImportItem struct {
	Key    string `json:"key"`
	Kind   string `json:"kind"` // field, experience or skill
	Name   string `json:"name"`
	Status string `json:"status"`
	Before any    `json:"before,omitempty"`
	After  any    `json:"after"`
}

type CVImportReview struct {
	Fingerprint string         `json:"fingerprint"`
	Items       []CVImportItem `json:"items"`
}

var (
	ErrImportChanged = errors.New("Your profile or this CV changed since you opened this review. Open it again.")
	ErrImportUnknown = errors.New("The selection names something this review does not have.")
)

// CVImportReview lists what importing a CV would write, without writing it.
func (s *Store) CVImportReview(ctx context.Context, uid, id string) (CVImportReview, error) {
	ctx, tx, cleanup, err := repairTx(ctx, s, uid)
	if err != nil {
		return CVImportReview{}, err
	}
	defer cleanup()
	review, _, _, err := importReview(ctx, tx, uid, id)
	return review, err
}

func importReview(ctx context.Context, tx profileDB, uid, id string) (CVImportReview, models.Profile, cv.Parsed, error) {
	var parsed cv.Parsed
	document, err := scanCV(tx.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 AND id=$2 FOR UPDATE`, uid, id))
	if err != nil {
		return CVImportReview{}, models.Profile{}, parsed, err
	}
	if raw, marshalErr := json.Marshal(document.Parsed); marshalErr == nil {
		_ = json.Unmarshal(raw, &parsed)
	}
	profile, err := (&profileStore{tx}).Profile(ctx, uid)
	if err != nil {
		return CVImportReview{}, profile, parsed, err
	}
	return CVImportReview{Fingerprint: repairHash([]any{sourceFingerprint(document), profile}), Items: importItems(profile, parsed)}, profile, parsed, nil
}

// importFields are the profile's own values a CV can fill, as they are and as
// the CV has them. A value the CV does not have is empty.
func importFields(p *models.Profile, parsed cv.Parsed) []CVImportItem {
	years := 0.0
	if parsed.YearsExperience != nil {
		years = max(0, *parsed.YearsExperience)
	}
	return []CVImportItem{
		{Name: "name", Before: p.Name, After: parsed.Name},
		{Name: "email", Before: p.Email, After: parsed.Email},
		{Name: "phone", Before: p.Phone, After: parsed.Phone},
		{Name: "location", Before: p.Location, After: parsed.Location},
		{Name: "linkedin", Before: p.LinkedIn, After: parsed.LinkedIn},
		{Name: "github", Before: p.GitHub, After: parsed.GitHub},
		{Name: "portfolio", Before: p.Portfolio, After: parsed.Portfolio},
		{Name: "current_title", Before: p.CurrentTitle, After: parsed.CurrentTitle},
		{Name: "summary", Before: p.Summary, After: parsed.Summary},
		{Name: "years_experience", Before: p.YearsExperience, After: years},
		{Name: "languages", Before: p.Languages, After: parsed.Languages},
		{Name: "certifications", Before: p.Certifications, After: parsed.Certifications},
	}
}

func setImportField(p *models.Profile, name string, value any) {
	switch name {
	case "years_experience":
		p.YearsExperience = value.(float64)
	case "languages":
		p.Languages = value.([]string)
	case "certifications":
		p.Certifications = value.([]string)
	default:
		*map[string]*string{"name": &p.Name, "email": &p.Email, "phone": &p.Phone, "location": &p.Location, "linkedin": &p.LinkedIn, "github": &p.GitHub,
			"portfolio": &p.Portfolio, "current_title": &p.CurrentTitle, "summary": &p.Summary}[name] = value.(string)
	}
}

func emptyValue(v any) bool {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v) == ""
	case []string:
		return len(v) == 0
	}
	return v == 0.0
}

func sameValue(a, b any) bool {
	if a, ok := a.([]string); ok {
		return slices.Equal(a, b.([]string))
	}
	return a == b
}

// importItems sets what was read from a CV against the profile. An empty value
// is no item, so it can never blank out something entered by hand.
func importItems(profile models.Profile, parsed cv.Parsed) []CVImportItem {
	items := []CVImportItem{}
	for _, item := range importFields(&profile, parsed) {
		if emptyValue(item.After) {
			continue
		}
		item.Key, item.Kind, item.Status = "field:"+item.Name, "field", ImportChange
		if emptyValue(item.Before) {
			item.Before, item.Status = nil, ImportNew
		} else if sameValue(item.Before, item.After) {
			item.Status = ImportSame
		}
		items = append(items, item)
	}
	// Likely duplicates within the CV are marked as well.
	roles := slices.Clone(profile.Experiences)
	for i, role := range onceEach(parsed.Experiences, sameRole, joinRoles) {
		if role.Title == "" {
			continue
		}
		role.ID = ""
		item := CVImportItem{Key: fmt.Sprintf("experience:%d", i), Kind: "experience", Name: role.Title, Status: ImportNew, After: role}
		if at := slices.IndexFunc(roles, func(x models.WorkExperience) bool { return sameRole(x, role) }); at >= 0 {
			merged := mergeRole(roles[at], role)
			item.Before, item.After, item.Status = roles[at], merged, ImportSame
			if merged != roles[at] {
				item.Status = ImportChange
			}
		} else if at := slices.IndexFunc(roles, func(x models.WorkExperience) bool { return likelySameRole(x, role) }); at >= 0 {
			item.Before, item.Status = roles[at], ImportSimilar
		}
		items = append(items, item)
		if item.Status == ImportNew || item.Status == ImportSimilar {
			roles = append(roles, role)
		}
	}
	skills := slices.Clone(profile.Skills)
	for i, skill := range onceEach(parsed.Skills, sameSkill, joinSkills) {
		name := strings.TrimSpace(skill.Name)
		if name == "" {
			continue
		}
		skill.ID, skill.Name = "", name
		item := CVImportItem{Key: fmt.Sprintf("skill:%d", i), Kind: "skill", Name: name, Status: ImportNew, After: skill}
		if at := slices.IndexFunc(skills, func(x models.Skill) bool { return sameSkill(x, skill) }); at >= 0 {
			merged := skills[at]
			if skill.Years > 0 {
				merged.Years = skill.Years
			}
			item.Before, item.After, item.Status = skills[at], merged, ImportSame
			if merged != skills[at] {
				item.Status = ImportChange
			}
		} else if at := slices.IndexFunc(skills, func(x models.Skill) bool { return skillKey(x.Name) == skillKey(name) }); at >= 0 {
			item.Before, item.Status = skills[at], ImportSimilar
		}
		items = append(items, item)
		if item.Status == ImportNew || item.Status == ImportSimilar {
			skills = append(skills, skill)
		}
	}
	return items
}

// onceEach leaves what a CV lists more than once in its first place only, with
// what the later mentions add, so that an item has one result.
func onceEach[T any](list []T, same func(a, b T) bool, join func(first, later T) T) []T {
	out := slices.Clone(list)
	for i, x := range list {
		if at := slices.IndexFunc(list[:i], func(y T) bool { return same(y, x) }); at >= 0 {
			var none T
			out[at], out[i] = join(out[at], x), none
		}
	}
	return out
}

func sameRole(a, b models.WorkExperience) bool { return experienceKey(a) == experienceKey(b) }

func sameSkill(a, b models.Skill) bool {
	return strings.EqualFold(strings.TrimSpace(a.Name), strings.TrimSpace(b.Name))
}

func joinRoles(first, later models.WorkExperience) models.WorkExperience {
	if !first.Current && strings.TrimSpace(first.EndDate) == "" {
		first.Current, first.EndDate = later.Current, later.EndDate
	}
	lines := strings.Split(strings.TrimSpace(first.Description), "\n")
	for _, line := range strings.Split(strings.TrimSpace(later.Description), "\n") {
		if !slices.ContainsFunc(lines, func(x string) bool { return strings.TrimSpace(x) == strings.TrimSpace(line) }) {
			lines = append(lines, line)
		}
	}
	first.Description = strings.TrimSpace(strings.Join(lines, "\n"))
	return first
}

func joinSkills(first, later models.Skill) models.Skill {
	if first.Years <= 0 {
		first.Years = later.Years
	}
	return first
}

// mergeRole is a stored role with what the CV says of it. What the CV leaves
// out stays.
func mergeRole(stored, read models.WorkExperience) models.WorkExperience {
	if read.Current || strings.TrimSpace(read.EndDate) != "" {
		stored.Current, stored.EndDate = read.Current, read.EndDate
	}
	if strings.TrimSpace(read.Description) != "" {
		stored.Description = read.Description
	}
	return stored
}

// likelySameRole: two of employer, title and start date agree, or one is
// written in the other's title, as in "Engineer at Example Works".
func likelySameRole(a, b models.WorkExperience) bool {
	if titleNames(a, b) || titleNames(b, a) {
		return true
	}
	agree := 0
	for _, pair := range [][2]string{{company.Normalize(a.Company), company.Normalize(b.Company)},
		{strings.ToLower(strings.TrimSpace(a.Title)), strings.ToLower(strings.TrimSpace(b.Title))},
		{strings.ToLower(strings.TrimSpace(a.StartDate)), strings.ToLower(strings.TrimSpace(b.StartDate))}} {
		if pair[0] != "" && pair[0] == pair[1] {
			agree++
		}
	}
	return agree >= 2
}

// titleNames: a has no employer of its own, and its title holds b's title and
// employer, as whole words; "C++" and "C#" are words of their own.
func titleNames(a, b models.WorkExperience) bool {
	words := func(x string) string {
		return " " + strings.Join(strings.FieldsFunc(strings.ToLower(x), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("+#", r)
		}), " ") + " "
	}
	held := func(x string) bool {
		return strings.TrimSpace(words(x)) != "" && strings.Contains(words(a.Title), words(x))
	}
	return strings.TrimSpace(a.Company) == "" && held(b.Title) && held(b.Company)
}

// skillKey is the same for spellings of one skill: "Golang" and "Go",
// "Node.js" and "NodeJS". "C", "C++" and "C#" stay apart.
func skillKey(name string) string {
	return strings.NewReplacer(" ", "", ".", "", "-", "", "_", "", "/", "").Replace(technology.Canonical(name))
}

// ImportCV serializes the full read/merge/write and additive child changes with
// repair. Matching runs in the handler only after this transaction commits.
func (s *Store) ImportCV(ctx context.Context, uid, id string, body CVImportRequest) (CVImportResponse, error) {
	response := CVImportResponse{ImportedFields: []string{}, ExcludedEmployers: []string{}, SkippedEmptyFields: []string{}}
	ctx, tx, cleanup, err := repairTx(ctx, s, uid)
	if err != nil {
		return response, err
	}
	defer cleanup()
	review, profile, parsed, err := importReview(ctx, tx, uid, id)
	if err != nil {
		return response, err
	}
	selected := map[string]bool{}
	reviewed := body.Items != nil
	if reviewed {
		if body.Fingerprint != review.Fingerprint {
			return response, ErrImportChanged
		}
		for _, key := range body.Items {
			if !slices.ContainsFunc(review.Items, func(item CVImportItem) bool { return item.Key == key }) {
				return response, ErrImportUnknown
			}
			selected[key] = true
		}
		if !slices.ContainsFunc(review.Items, func(item CVImportItem) bool { return selected[item.Key] && item.Status != ImportSame }) {
			response.Profile, response.Unchanged = profile, true
			return response, nil
		}
	} else {
		selected = unreviewed(body, review.Items)
		response.SkippedEmptyFields = emptyWanted(body.Fields, &profile, parsed)
	}

	ps := &profileStore{tx}
	for _, item := range review.Items {
		if !selected[item.Key] || reviewed && item.Status == ImportSame {
			continue
		}
		switch after := item.After.(type) {
		case models.WorkExperience:
			switch item.Status {
			case ImportNew, ImportSimilar:
				if _, err = ps.AddExperience(ctx, uid, after); err != nil {
					return response, err
				}
				response.AddedExperiences++
				if after.Company != "" {
					response.ExcludedEmployers = append(response.ExcludedEmployers, after.Company)
				}
			case ImportChange:
				if _, err = tx.Exec(ctx, `UPDATE work_experiences SET end_date=$3,current=$4,description=$5 WHERE user_id=$1 AND id=$2`,
					uid, after.ID, after.EndDate, after.Current, after.Description); err != nil {
					return response, err
				}
				response.UpdatedExperiences++
			}
		case models.Skill:
			switch item.Status {
			case ImportNew, ImportSimilar:
				if _, err = ps.AddSkill(ctx, uid, after); err != nil {
					return response, err
				}
				response.AddedSkills++
			case ImportChange:
				if _, err = tx.Exec(ctx, `UPDATE skills SET years=$3 WHERE user_id=$1 AND id=$2`, uid, after.ID, after.Years); err != nil {
					return response, err
				}
				response.UpdatedSkills++
			}
		default:
			setImportField(&profile, item.Name, after)
			response.ImportedFields = append(response.ImportedFields, item.Name)
		}
	}
	if len(response.ImportedFields) > 0 {
		if err = ps.SaveProfile(ctx, uid, profile); err != nil {
			return response, err
		}
	}
	if err = ps.refuseKnownCompanies(ctx, uid); err != nil {
		return response, err
	}
	response.Profile, err = ps.Profile(ctx, uid)
	if err != nil {
		return response, err
	}
	return response, tx.Commit(ctx)
}

func wantedFields(fields []string) func(string) bool {
	wanted := map[string]bool{}
	for _, field := range fields {
		wanted[strings.ToLower(strings.TrimSpace(field))] = true
	}
	return func(field string) bool { return len(wanted) == 0 || wanted[field] }
}

// unreviewed selects for a request without a review: the fields it names, and
// roles and skills only to add, since nobody has seen what would change.
func unreviewed(body CVImportRequest, items []CVImportItem) map[string]bool {
	include, selected := wantedFields(body.Fields), map[string]bool{}
	for _, item := range items {
		adds := item.Status == ImportNew || item.Status == ImportSimilar
		selected[item.Key] = item.Kind == "field" && include(item.Name) || item.Kind == "experience" && body.ImportExperiences && adds ||
			item.Kind == "skill" && body.ImportSkills && adds
	}
	return selected
}

// emptyWanted names the wanted text fields the CV has no value for.
func emptyWanted(fields []string, profile *models.Profile, parsed cv.Parsed) []string {
	include, empty := wantedFields(fields), []string{}
	for _, item := range importFields(profile, parsed) {
		if text, ok := item.After.(string); ok && include(item.Name) && strings.TrimSpace(text) == "" {
			empty = append(empty, item.Name)
		}
	}
	return empty
}

// experienceKey identifies a role well enough to avoid importing it twice.
func experienceKey(x models.WorkExperience) string {
	return strings.ToLower(strings.TrimSpace(x.Title) + "|" + strings.TrimSpace(x.Company) + "|" + strings.TrimSpace(x.StartDate))
}
