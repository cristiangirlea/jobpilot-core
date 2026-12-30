package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/models"
)

const (
	updateNone     = repairInvalid("The profile already says all of this; nothing would change.")
	updateNoFields = repairInvalid("Name at least one profile field to change.")
	acceptNone     = repairInvalid("Accept at least one change, or reject the proposal.")
)

// FactsBlocker holds back an application prepared before a correction of the
// facts it was written from. Preparing it again removes it.
const FactsBlocker = "Your profile was corrected after this application was prepared. Prepare it again, so it uses the corrected facts."

const factsDuringNotice = "Your profile changed while this application was being prepared."

// CVOldFactsNotice is left on an entry with a tailored CV the user chose that
// was written before the profile was corrected.
const CVOldFactsNotice = "The CV you chose was made before your profile was corrected. Check what it says, or choose another one."

const factsWithdrawnNotice = "You had approved this application. The correction of your profile withdrew that approval."

// matchingFields only choose jobs: no application is written from them.
var matchingFields = []string{"desired_titles", "preferred_countries", "industry_preferences"}

// updateFields are the profile fields a proposal may set to a new value. Roles,
// skills and projects are changed row by row.
var updateFields = []string{"name", "given_name", "family_name", "email", "phone", "location", "linkedin", "github", "portfolio",
	"current_title", "desired_titles", "seniorities", "years_experience", "certifications", "languages", "salary_expectation",
	"rate_expectation", "currency", "work_preference", "preferred_countries", "preferred_timezones", "work_authorization",
	"notice_period", "industry_preferences", "summary"}

// ProposeProfileUpdate stores a proposal to change the named fields of the
// profile, for the user to review. check refuses a profile that could not be
// saved by hand either.
func (s *Store) ProposeProfileUpdate(ctx context.Context, u string, changes map[string]json.RawMessage, proposedBy string, check func(*models.Profile) error) (ProfileRepair, error) {
	if len(changes) == 0 {
		return ProfileRepair{}, updateNoFields
	}
	return s.proposeRepair(ctx, u, "", proposedBy, func(r *ProfileRepair) error {
		var err error
		if r.After, err = updateCandidate(r.Before, changes); err != nil {
			return err
		}
		return check(&r.After.Profile)
	})
}

// updateCandidate is before with changes made to it.
func updateCandidate(before ProfileSnapshot, changes map[string]json.RawMessage) (ProfileSnapshot, error) {
	after, err := cloneSnapshot(before)
	if err != nil {
		return before, err
	}
	p := &after.Profile
	for field, raw := range changes {
		switch {
		case hasNull(raw):
			err = repairInvalid(fmt.Sprintf("%s has a null in it. Leave out what stays as it is.", clipText(field, 60)))
		case field == "experiences":
			p.Experiences, err = updateRows(field, p.Experiences, raw, func(x *models.WorkExperience) *string { return &x.ID }, nil)
		case field == "skills":
			p.Skills, err = updateRows(field, p.Skills, raw, func(x *models.Skill) *string { return &x.ID }, func(x models.Skill) string { return x.Name })
		case field == "projects":
			p.Projects, err = updateRows(field, p.Projects, raw, func(x *models.Project) *string { return &x.ID }, nil)
		case slices.Contains(updateFields, field):
			value, _ := json.Marshal(map[string]json.RawMessage{field: raw})
			if strictJSON(value, p) != nil {
				err = repairInvalid(fmt.Sprintf("The value for %s does not fit that field.", field))
			}
		default:
			err = repairInvalid(fmt.Sprintf("%q is not a profile field a proposal can change.", clipText(field, 60)))
		}
		if err != nil {
			return before, err
		}
	}
	if _, given := changes["seniorities"]; given {
		p.Seniority = "" // the list decides
	}
	return after, checkRows(p)
}

func checkRows(p *models.Profile) error {
	if len(p.Experiences) > repairMaxRoles || len(p.Skills) > repairMaxSkills {
		return repairTooMany
	}
	for i := range p.Experiences {
		x := &p.Experiences[i]
		// A stored role may lack its employer, which a CV does not always say.
		if strings.TrimSpace(x.Title) == "" || x.ID == "" && strings.TrimSpace(x.Company) == "" {
			return repairInvalid("Every role needs a title, and a new one its company too.")
		}
	}
	seen := map[string]bool{}
	for _, x := range p.Skills {
		if strings.TrimSpace(x.Name) == "" || x.Years < 0 || seen[x.Name] {
			return repairInvalid("Every skill needs a name of its own, and its years cannot be negative.")
		}
		seen[x.Name] = true
	}
	for i := range p.Projects {
		if strings.TrimSpace(p.Projects[i].Name) == "" {
			return repairInvalid("Every project needs a name.")
		}
		if p.Projects[i].Skills == nil {
			p.Projects[i].Skills = []string{}
		}
	}
	return nil
}

// updateRows changes the rows an item names by id, removes those marked so, and
// adds the others. Rows with a name of their own can be told apart by it.
func updateRows[T any](field string, rows []T, raw json.RawMessage, id func(*T) *string, name func(T) string) ([]T, error) {
	misfit := repairInvalid(fmt.Sprintf("%s takes a list of rows: a stored row's id with the values to change or \"remove\": true, or a new row without an id.", field))
	var items []map[string]json.RawMessage
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return nil, misfit
	}
	for _, item := range items {
		var remove bool
		if given, ok := item["remove"]; ok {
			if json.Unmarshal(given, &remove) != nil {
				return nil, misfit
			}
			delete(item, "remove")
		}
		value, _ := json.Marshal(item)
		var row T
		if strictJSON(value, &row) != nil {
			return nil, misfit
		}
		wanted := *id(&row)
		at := slices.IndexFunc(rows, func(x T) bool {
			return wanted != "" && *id(&x) == wanted || wanted == "" && name != nil && strings.EqualFold(name(x), name(row))
		})
		switch {
		case at < 0 && (wanted != "" || remove):
			return nil, repairInvalid(fmt.Sprintf("A row of %s is not in the profile. Read the profile again for its ids.", field))
		case remove:
			rows = slices.Delete(rows, at, at+1)
		case at < 0:
			rows = append(rows, row)
		default:
			kept := *id(&rows[at])
			if strictJSON(value, &rows[at]) != nil {
				return nil, misfit
			}
			*id(&rows[at]) = kept
		}
	}
	return rows, nil
}

// hasNull reports a null anywhere in a value: a decoder takes one for "leave
// this as it is" or "empty it", which nobody proposed.
func hasNull(raw json.RawMessage) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	var null func(any) bool
	null = func(v any) bool {
		switch x := v.(type) {
		case nil:
			return true
		case []any:
			return slices.ContainsFunc(x, null)
		case map[string]any:
			for _, y := range x {
				if null(y) {
					return true
				}
			}
		}
		return false
	}
	return null(v)
}

func strictJSON(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func cloneSnapshot(s ProfileSnapshot) (out ProfileSnapshot, err error) {
	raw, err := json.Marshal(s)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func profileFields(p models.Profile) (map[string]any, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(raw, &out)
}

// repairChanges lists the fields that differ, by name. The exclusions follow
// the roles, and the first seniority its list.
func repairChanges(before, after ProfileSnapshot) ([]RepairChange, error) {
	b, err := profileFields(before.Profile)
	if err != nil {
		return nil, err
	}
	a, err := profileFields(after.Profile)
	if err != nil {
		return nil, err
	}
	changes := []RepairChange{}
	for k, v := range a {
		if k != "seniority" && repairHash(v) != repairHash(b[k]) {
			changes = append(changes, RepairChange{k, b[k], v})
		}
	}
	if repairHash(before.Blacklist) != repairHash(after.Blacklist) {
		changes = append(changes, RepairChange{"blacklist", before.Blacklist, after.Blacklist})
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Field < changes[j].Field })
	return changes, nil
}

// acceptedSnapshot is the profile with only the accepted changes of a proposal,
// which the user names by field. The exclusions a proposal adds belong to its
// roles and follow them.
func acceptedSnapshot(r ProfileRepair, accepted []string) (ProfileSnapshot, error) {
	if len(accepted) == 0 {
		return ProfileSnapshot{}, acceptNone
	}
	fields, err := profileFields(r.Before.Profile)
	if err != nil {
		return ProfileSnapshot{}, err
	}
	proposed, err := profileFields(r.After.Profile)
	if err != nil {
		return ProfileSnapshot{}, err
	}
	out := ProfileSnapshot{Blacklist: r.Before.Blacklist}
	for _, field := range accepted {
		if field == "blacklist" || !slices.ContainsFunc(r.Changes, func(c RepairChange) bool { return c.Field == field }) {
			return ProfileSnapshot{}, repairInvalid(fmt.Sprintf("%q is not a change of this proposal that can be accepted by itself.", clipText(field, 60)))
		}
		fields[field] = proposed[field]
		switch field {
		case "seniorities":
			fields["seniority"] = proposed["seniority"]
		case "experiences":
			out.Blacklist = r.After.Blacklist
		}
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return ProfileSnapshot{}, err
	}
	return out, json.Unmarshal(raw, &out.Profile)
}

// replacedFacts names the facts an application may have been written from that
// the profile no longer states: a value replaced or cleared, a row changed or
// removed. An addition replaces nothing.
func replacedFacts(from, to models.Profile) ([]string, error) {
	was, err := profileFields(from)
	if err != nil {
		return nil, err
	}
	is, err := profileFields(to)
	if err != nil {
		return nil, err
	}
	var out []string
	for field, old := range was {
		if field == "seniority" || slices.Contains(matchingFields, field) {
			continue
		}
		replaced := repairHash(old) != repairHash(is[field])
		switch v := old.(type) {
		case []any:
			now := map[string]bool{}
			list, _ := is[field].([]any)
			for _, row := range list {
				now[rowHash(row)] = true
			}
			replaced = slices.ContainsFunc(v, func(row any) bool { return !now[rowHash(row)] })
		case string:
			replaced = replaced && strings.TrimSpace(v) != ""
		case float64:
			replaced = replaced && v != 0
		case nil:
			replaced = false
		}
		if replaced {
			out = append(out, field)
		}
	}
	sort.Strings(out)
	return out, nil
}

// rowHash compares rows by what they say: a repair gives them new ids.
func rowHash(row any) string {
	if fields, ok := row.(map[string]any); ok {
		said := map[string]any{}
		for k, v := range fields {
			if k != "id" {
				said[k] = v
			}
		}
		row = said
	}
	return repairHash(row)
}

var factNames = map[string]string{"current_title": "professional title", "years_experience": "years of experience", "experiences": "work experience", "linkedin": "LinkedIn", "github": "GitHub"}

// holdBackCorrected marks the applications not sent yet as written from facts
// the profile no longer states. One being prepared from the old facts finds the
// new time when it is stored.
func holdBackCorrected(ctx context.Context, tx pgx.Tx, u string, facts []string) error {
	if _, err := tx.Exec(ctx, `UPDATE user_profiles SET facts_corrected_at=clock_timestamp() WHERE user_id=$1`, u); err != nil {
		return err
	}
	names := make([]string, len(facts))
	for i, field := range facts {
		if names[i] = factNames[field]; names[i] == "" {
			names[i] = strings.ReplaceAll(field, "_", " ")
		}
	}
	_, err := tx.Exec(ctx, `WITH held AS (UPDATE application_outbox SET
			blockers=array_append(array_remove(blockers,$2),$2),
			notices=array_append(array_remove(notices,$3),$3) || CASE WHEN approved_at IS NOT NULL THEN ARRAY[$4::text] ELSE '{}' END,
			status='needs_review', approved_at=NULL, updated_at=now()
		WHERE user_id=$1 AND (status IN ('needs_review','ready') OR `+approvalStands+`)
			RETURNING user_id, application_id)
		INSERT INTO application_events(user_id,application_id,event_type,metadata,created_at)
		SELECT user_id, application_id, '`+eventCorrected+`', jsonb_build_object('actor','jobpilot','reason',$3::text), clock_timestamp()
		FROM held WHERE application_id IS NOT NULL`,
		u, FactsBlocker, "Corrected in your profile since: "+strings.Join(names, ", ")+".", factsWithdrawnNotice)
	return err
}
