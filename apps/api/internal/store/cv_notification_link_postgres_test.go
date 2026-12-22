package store

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/models"
)

// A waiting CV that the listing leaves out is still reached from its
// notification, which names the CV itself.
func TestWaitingCVBeyondTheListingIsLinkedPostgres(t *testing.T) {
	st, ctx := emailTokenStore(t), context.Background()
	run := time.Now().Format("20060102150405.000000")
	u, err := st.CreateUser(ctx, "cv-link-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = st.DB.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID) })
	waiting, err := st.SaveCV(ctx, u.ID, models.CVDocument{Kind: "tailored", Label: "Waiting", Filename: "waiting.pdf", Format: "pdf", Fingerprint: "waiting-" + run}, []byte("test"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(ctx, `INSERT INTO cv_documents(user_id,kind,filename,format,data,fingerprint,approved) SELECT $1::uuid,'tailored','approved.pdf','pdf','test',$2::text||n,true FROM generate_series(1,100) n`, u.ID, "approved-"+run+"-"); err != nil {
		t.Fatal(err)
	}
	listed, err := st.ListCVs(ctx, u.ID)
	if err != nil || len(listed) != 100 || slices.ContainsFunc(listed, func(c models.CVDocument) bool { return c.ID == waiting.ID }) {
		t.Fatalf("the waiting CV should be outside the listing of %d: %v", len(listed), err)
	}
	feed, err := st.Notifications(ctx, u.ID, "", "", 0)
	if err != nil || len(feed.Items) != 1 {
		t.Fatalf("one CV waits: %+v %v", feed.Items, err)
	}
	n := feed.Items[0]
	if n.Kind != NotificationCV || n.Detail["href"] != "/cv?open="+waiting.ID || n.Detail["label"] != "Waiting" || !strings.Contains(n.Title, "tailored CV: Waiting") {
		t.Fatalf("the notification should name the CV: %+v", n)
	}
	if got, err := st.CV(ctx, u.ID, waiting.ID); err != nil || got.Filename != "waiting.pdf" {
		t.Fatalf("the linked CV: %+v %v", got, err)
	}
}

// Notifications opened before the link existed get it where they still wait;
// nothing else about them changes, and running the file again changes nothing.
func TestCVNotificationLinkMigrationPostgres(t *testing.T) {
	st, ctx := emailTokenStore(t), context.Background()
	raw, err := os.ReadFile("../../../../migrations/039_cv_notification_link.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := st.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var user string
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash) VALUES($1,'not a real hash') RETURNING id`, "cv-link-old-"+time.Now().Format("20060102150405.000000")+"@example.test").Scan(&user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO notifications(user_id,kind,subject_id,title,detail,updated_at,resolved_at) VALUES
		($1,'cv','waiting','t','{"href":"/cv","label":"Mine"}','2026-01-02',NULL),
		($1,'cv','approved','t','{"href":"/cv"}','2026-01-02','2026-01-03'),
		($1,'answer','answer','t','{"href":"/answers"}','2026-01-02',NULL),
		($1,'other','other','t','{"href":"/cv"}','2026-01-02',NULL)`, user); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := tx.Exec(ctx, string(raw)); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := tx.QueryRow(ctx, `SELECT string_agg(concat_ws(' ',subject_id,detail->>'href',detail->>'label',updated_at::date),', ' ORDER BY subject_id) FROM notifications WHERE user_id=$1`, user).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if want := "answer /answers 2026-01-02, approved /cv 2026-01-02, other /cv 2026-01-02, waiting /cv?open=waiting Mine 2026-01-02"; got != want {
			t.Fatal(fmt.Sprintf("got  %s\nwant %s", got, want))
		}
	}
}
