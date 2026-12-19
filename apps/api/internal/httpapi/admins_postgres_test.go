package httpapi

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/config"
)

// While nothing is verified, the startup check refuses an open server with an
// admin address no account has yet and warns about an invite-only one; open
// sign-up without ADMIN_EMAILS starts with a warning.
func TestCheckAdminsAgainstPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	run := time.Now().Format("20060102150405.000000")
	owner := "check-owner-" + run + "@example.test"
	if _, err := st.CreateUser(ctx, owner, "not a real hash"); err != nil {
		t.Fatal(err)
	}
	free := "check-free-" + run + "@example.test"

	for _, c := range []struct {
		name         string
		registration string
		admins       []string
		email        bool
		refused      bool
		warned       bool
	}{
		{"open, an admin address with no account, no email", config.RegistrationOpen, []string{owner, free}, false, true, false},
		{"open, every admin address has an account", config.RegistrationOpen, []string{owner}, false, false, false},
		{"open, no ADMIN_EMAILS", config.RegistrationOpen, nil, false, false, true},
		{"open, no ADMIN_EMAILS, email on", config.RegistrationOpen, nil, true, false, true},
		{"open, an admin address with no account, email on", config.RegistrationOpen, []string{free}, true, false, false},
		{"invite, an admin address with no account", config.RegistrationInvite, []string{free}, false, false, true},
		{"invite, an admin address with no account, email on", config.RegistrationInvite, []string{free}, true, false, false},
		{"invite, every admin address has an account", config.RegistrationInvite, []string{owner}, false, false, false},
		{"invite, no ADMIN_EMAILS", config.RegistrationInvite, nil, false, false, false},
		{"closed, an admin address with no account", config.RegistrationClosed, []string{free}, false, false, false},
		{"closed, no ADMIN_EMAILS", config.RegistrationClosed, nil, false, false, false},
		{"the default mode, an admin address with no account", "", []string{free}, false, false, true},
	} {
		s := &Server{Store: st, Registration: c.registration, AdminEmails: c.admins}
		if c.email {
			s.Mailer = newFakeMail()
		}
		warning, err := s.CheckAdmins(ctx)
		if (err != nil) != c.refused {
			t.Errorf("%s: refused = %v, want %v", c.name, err, c.refused)
		}
		if (warning != "") != c.warned {
			t.Errorf("%s: warning = %q, want one: %v", c.name, warning, c.warned)
		}
		if err != nil && !errors.Is(err, ErrUnsafeSignUp) {
			t.Errorf("%s: the refusal is not ErrUnsafeSignUp: %v", c.name, err)
		}
		if err != nil && (strings.Contains(err.Error(), free) || strings.Contains(err.Error(), owner)) {
			t.Errorf("%s: the refusal names an address: %v", c.name, err)
		}
		if strings.Contains(warning, free) || strings.Contains(warning, owner) {
			t.Errorf("%s: the warning names an address: %q", c.name, warning)
		}
	}

	// A failed lookup stops startup too, but is not taken for a refusal.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	s := &Server{Store: st, Registration: config.RegistrationOpen, AdminEmails: []string{free}}
	if _, err := s.CheckAdmins(canceled); err == nil || errors.Is(err, ErrUnsafeSignUp) {
		t.Errorf("a failed lookup: err = %v, want an error that is not ErrUnsafeSignUp", err)
	}
}
