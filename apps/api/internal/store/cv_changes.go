package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/cv"
	"jobpilot/core/api/internal/models"
)

// CVRefusal is why a tailored CV cannot be approved: it says what the user's
// profile and uploaded CV do not back.
type CVRefusal string

func (r CVRefusal) Error() string { return string(r) }

// CVUnbackedNotice is left on an approved entry whose CV says, at the moment of
// sending, what the profile and the uploaded CV do not back.
const CVUnbackedNotice = "You had approved this application, but your profile and uploaded CV no longer back everything its CV says. Open the CV to see what, then prepare the application again."

// cvSources is what tailored CVs of one user are compared with, read once.
type cvSources struct {
	db      profileDB
	userID  string
	read    bool
	profile models.Profile
	latest  models.CVDocument
	parents map[string]models.CVDocument
}

// CVChanges compares a tailored CV with the profile and the CV it was written
// from, as they are now. It is nil for any other CV.
func (s *Store) CVChanges(ctx context.Context, userID string, doc models.CVDocument) (*cv.Changes, error) {
	return (&cvSources{db: s.DB, userID: userID}).changes(ctx, doc)
}

// storedParts are a tailored CV's parts as stored. What says nothing about the
// candidate is not compared, whatever its shape.
type storedParts struct {
	cv.Tailored
	Alignment    any `json:"alignment"`
	Missing      any `json:"missing"`
	Highlighted  any `json:"highlighted"`
	Technologies any `json:"technologies"`
}

func (p storedParts) saysNothing() bool {
	return p.Name+p.Headline+p.Summary == "" &&
		len(p.Contact)+len(p.Skills)+len(p.Experiences)+len(p.Education)+len(p.Certifications)+len(p.Languages) == 0
}

// partsOf reads the parts a tailored CV was stored with, or says why they cannot
// be compared. Parts that say nothing beside a file that says something are none.
func partsOf(doc models.CVDocument) (cv.Tailored, string) {
	const none = "This CV was stored before its parts were kept, so what it says cannot be compared."
	var parts storedParts
	raw, err := json.Marshal(doc.Parsed["tailored"])
	if err != nil || json.Unmarshal(raw, &parts) != nil {
		return cv.Tailored{}, "Not every part of this CV could be read, so what it says cannot be compared."
	}
	kept, _ := doc.Parsed["tailored"].(map[string]any)
	for _, key := range []string{"summary", "skills", "experiences"} { // stored with every one, even where empty
		if _, ok := kept[key]; !ok {
			return cv.Tailored{}, none
		}
	}
	if parts.saysNothing() && strings.TrimSpace(doc.ExtractedText) != "" {
		return cv.Tailored{}, none
	}
	return parts.Tailored, ""
}

// HasParts reports whether what a tailored CV says can be compared.
func HasParts(doc models.CVDocument) bool {
	_, problem := partsOf(doc)
	return problem == ""
}

func (s *cvSources) changes(ctx context.Context, doc models.CVDocument) (*cv.Changes, error) {
	if doc.Kind != "tailored" {
		return nil, nil
	}
	var err error
	if !s.read {
		if s.profile, err = (&profileStore{s.db}).Profile(ctx, s.userID); err != nil {
			return nil, err
		}
		if s.latest, err = latestBaseCV(ctx, s.db, s.userID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		s.parents = map[string]models.CVDocument{s.latest.ID: s.latest, "": s.latest}
		s.read = true
	}
	base, known := s.parents[doc.ParentID]
	if !known {
		base, err = scanCV(s.db.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 AND id=$2`, s.userID, doc.ParentID))
		if errors.Is(err, pgx.ErrNoRows) {
			base = s.latest // deleted since doc was read
		} else if err != nil {
			return nil, err
		}
		s.parents[doc.ParentID] = base
	}
	version := func(x models.CVDocument) cv.ChangesVersion {
		return cv.ChangesVersion{Kind: cv.SourceCV, ID: x.ID, Label: x.Label, Filename: x.Filename, Fingerprint: x.Fingerprint}
	}
	parts, problem := partsOf(doc)
	changes := cv.Changes{Base: cv.ChangesVersion{Kind: cv.SourceProfile}, Sections: []cv.SectionChange{}, Warnings: []string{}, Stale: []string{}, Blockers: []string{problem}}
	if problem == "" {
		changes = cv.Compare(parts, s.profile, base.ExtractedText, base.CreatedAt)
	}
	changes.Proposed = version(doc)
	if base.ID != "" {
		changes.Base = version(base)
	}
	if s.latest.ID != "" && doc.ParentID != s.latest.ID {
		changes.Stale = append(changes.Stale, fmt.Sprintf("It was not written from the CV applications draw on now (%s).", cmp.Or(s.latest.Label, s.latest.Filename)))
	}
	if s.profile.FactsAsOf != nil && (doc.FactsAsOf == nil || doc.FactsAsOf.Before(*s.profile.FactsAsOf)) {
		changes.Stale = append(changes.Stale, "Facts in your profile were corrected after it was written.")
	}
	return &changes, nil
}

// cvUnbackedPrefix starts the blocker of an application whose CV is approved but
// says what nothing backs now.
const cvUnbackedPrefix = "This application's CV says what your profile and uploaded CV do not back. "

// CVUnbackedBlocker is why an application cannot carry doc, approved or not, or
// "". It leaves the CV's approval, and the other applications with it, alone.
func (s *Store) CVUnbackedBlocker(ctx context.Context, userID string, doc models.CVDocument) (string, error) {
	return (&cvSources{db: s.DB, userID: userID}).blocker(ctx, doc)
}

func (s *cvSources) blocker(ctx context.Context, doc models.CVDocument) (string, error) {
	unbacked, err := s.unbacked(ctx, doc)
	if err != nil || unbacked == "" {
		return "", err
	}
	return cvUnbackedPrefix + unbacked + " Correct your profile, or upload a corrected CV, then prepare the application again.", nil
}

// unbacked lists what a CV says that nothing backs, in words for the user, or
// "". Inside a transaction the caller holds the user's profile lock.
func (s *cvSources) unbacked(ctx context.Context, doc models.CVDocument) (string, error) {
	changes, err := s.changes(ctx, doc)
	if err != nil || changes == nil {
		return "", err
	}
	return strings.Join(changes.Blockers, " "), nil
}
