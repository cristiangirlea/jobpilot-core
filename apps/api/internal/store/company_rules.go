package store

import (
	"context"

	"jobpilot/core/api/internal/matching"
)

// refuseKnownCompanies rejects every match at a company the user worked for or
// excluded. A write that adds one runs it in its own transaction, so the rule
// holds from the moment it is saved and not only once the re-score that follows
// has finished. It never accepts a match again: that takes a re-score.
func (s *profileStore) refuseKnownCompanies(ctx context.Context, u string) error {
	roles, err := s.Experiences(ctx, u)
	if err != nil {
		return err
	}
	excluded, err := s.Blacklist(ctx, u)
	if err != nil {
		return err
	}
	rule := matching.CompanyRule(roles, excluded)
	rows, err := s.DB.Query(ctx, `SELECT m.job_id,j.company,j.company_domain FROM job_matches m JOIN jobs j ON j.id=m.job_id WHERE m.user_id=$1 AND NOT m.rejected`, u)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids, reasons []string
	for rows.Next() {
		var id, name, domain string
		if err := rows.Scan(&id, &name, &domain); err != nil {
			return err
		}
		for _, reason := range rule(name, domain) {
			ids, reasons = append(ids, id), append(reasons, reason)
		}
	}
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return err
	}
	// In job id order, as SaveJobMatches writes them, so the two queue behind
	// each other instead of each holding a row the other needs.
	if _, err := s.DB.Exec(ctx, `SELECT 1 FROM job_matches WHERE user_id=$1 AND job_id=ANY($2::uuid[]) ORDER BY job_id FOR UPDATE`, u, ids); err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `UPDATE job_matches m SET rejected=true, rejection_reasons=m.rejection_reasons || x.reasons
		FROM (SELECT job_id, jsonb_agg(reason) AS reasons FROM unnest($2::uuid[],$3::text[]) AS t(job_id,reason) GROUP BY job_id) x
		WHERE m.user_id=$1 AND m.job_id=x.job_id AND NOT m.rejected`, u, ids, reasons)
	return err
}
