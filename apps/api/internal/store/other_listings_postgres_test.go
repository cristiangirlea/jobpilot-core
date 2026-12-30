package store

import (
	"strings"
	"testing"
)

// The other listings of a posting are the ones the user could apply to instead.
func TestOtherListingsOfAPostingPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u, other := e.user(), e.user()
	posting := e.posting("listed")
	direct := e.job(u, "Example Works", posting, "")
	found := e.job(u, "Example Works Ltd", "https://aggregator.example/j/listed", posting)
	closed, rejected, theirs := e.job(u, "Example Works", posting, ""), e.job(u, "Example Works", posting, ""), e.job(other, "Example Works", posting, "")
	reported, excluded := e.job(u, "Example Works", posting, ""), e.job(u, "Applied Before", posting, "")
	if _, err := e.st.ReportJob(e.ctx, u, reported); err != nil {
		t.Fatal(err)
	}
	// Rejected by the filter's history rule alone: the match itself is accepted.
	e.exec(`INSERT INTO filter_presets(user_id,name,active,history_mode) VALUES($1,'Example',true,'company')`, u)
	e.imported(u, "Applied Before", "", "", "applied", "application_receipt")
	// Known by the user's own form, and not by another user's.
	formed := e.job(u, "Example Works", "https://careers.example/jobs/formed", "")
	e.composed(u, formed)
	e.exec(`UPDATE application_outbox SET form=jsonb_build_object('provider','greenhouse','board',$2::text,'job_id','1001') WHERE job_id=$1`, formed, "listed"+e.run)
	e.matches(other, formed)
	e.exec(`UPDATE jobs SET closed_at=now() WHERE id=$1`, closed)
	e.exec(`UPDATE job_matches SET rejected=true WHERE job_id=$1`, rejected)
	another := e.job(u, "Example Works", strings.Replace(posting, "1001", "1002", 1), "")
	nameless := e.job(u, "Example Works", "https://aggregator.example/j/none", "")
	e.job(u, "Example Works", "https://aggregator.example/j/none", "")
	for job, want := range map[string]string{direct: found + " " + formed, found: direct + " " + formed, formed: direct + " " + found, another: "", nameless: "", closed: direct + " " + found + " " + formed, excluded: direct + " " + found + " " + formed} {
		got, err := e.st.OtherListings(e.ctx, u, job)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, listing := range got {
			ids = append(ids, listing.ID)
		}
		if strings.Join(ids, " ") != want {
			t.Errorf("other listings of %s: %v, want %q", job, got, want)
		}
	}
	if got, err := e.st.OtherListings(e.ctx, other, theirs); err != nil || len(got) != 0 {
		t.Errorf("another user's listings: %v, %v", got, err)
	}

	// A job page names ten at most, the oldest first.
	crowded := e.user()
	many := []string{}
	for range 12 {
		many = append(many, e.job(crowded, "Example Works", e.posting("crowded"), ""))
	}
	got, err := e.st.OtherListings(e.ctx, crowded, many[0])
	if err != nil || len(got) != 10 || got[0].ID != many[1] || got[9].ID != many[10] {
		t.Errorf("of eleven other listings: %d, %v", len(got), err)
	}
}
