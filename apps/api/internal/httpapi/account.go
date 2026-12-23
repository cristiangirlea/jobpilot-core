package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/config"
	"jobpilot/core/api/internal/store"
)

// AccountNeedsSession is the refusal an agent token gets from the routes that
// hand out everything stored for the account, or delete it.
const AccountNeedsSession = "Download your data or delete your account in the web app: an agent token can do neither."

// adminAddressNamed refuses to free an address whose next owner would be an admin.
const adminAddressNamed = "ADMIN_EMAILS names your address, and this server does not confirm the address someone signs up with, so whoever signed up with yours next would become an admin. Take it out of ADMIN_EMAILS and restart the server, then delete your account."

const (
	exportTime = 10 * time.Minute
	deleteTime = time.Minute
	// maxExports leaves the rest of the database's connections to everyone else.
	maxExports = 2
)

// attachment sends the headers of a download with its first byte, so an error
// before it can still be answered as one.
type attachment struct {
	http.ResponseWriter
	started bool
}

func (a *attachment) Write(p []byte) (int, error) {
	if !a.started {
		a.started = true
		h := a.Header()
		h.Set("Content-Type", "application/json")
		h.Set("Content-Disposition", `attachment; filename="jobpilot-data.json"`)
		h.Set("Cache-Control", "no-store")
	}
	return a.ResponseWriter.Write(p)
}

// beginExport takes one of the server's downloads for the account, or says
// why it cannot. Each holds a database connection for as long as its reader
// takes. endExport gives it back.
func (s *Server) beginExport(uid string) (refusal string) {
	most := maxExports
	if s.Store != nil && s.Store.DB.Stat().MaxConns() <= maxExports {
		most = 1
	}
	s.exportMu.Lock()
	defer s.exportMu.Unlock()
	switch {
	case s.exporting[uid]:
		return "A download of your data is already running. Wait for it to finish, then try again."
	case len(s.exporting) >= most:
		return "Other people are downloading their data right now. Try again in a few minutes."
	case s.exporting == nil:
		s.exporting = map[string]bool{}
	}
	s.exporting[uid] = true
	return ""
}

func (s *Server) endExport(uid string) {
	s.exportMu.Lock()
	defer s.exportMu.Unlock()
	delete(s.exporting, uid)
}

func (s *Server) exportAccount(w http.ResponseWriter, r *http.Request) {
	uid := auth.UserID(r.Context())
	if refusal := s.beginExport(uid); refusal != "" {
		problem(w, 429, refusal)
		return
	}
	defer s.endExport(uid)
	ctx, cancel := context.WithTimeout(r.Context(), exportTime)
	defer cancel()
	// Many CV files can take longer than the server gives other answers.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(exportTime))
	export := s.exportData
	if export == nil {
		export = s.Store.ExportAccount
	}
	out := &attachment{ResponseWriter: w}
	err := export(ctx, uid, out)
	if err != nil && !out.started {
		internal(w, err)
		return
	}
	if err != nil {
		slog.Error("the download of an account's data was cut off", "error", err)
		// Ending the answer here would make the part look like the whole.
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &x) {
		return
	}
	uid := auth.UserID(r.Context())
	if s.rolesOn() && !s.verificationRequired() && s.registrationMode() != config.RegistrationClosed {
		named, err := s.namedAdmin(r.Context(), uid)
		if err != nil {
			internal(w, err)
			return
		}
		if named {
			problem(w, 409, adminAddressNamed)
			return
		}
	}
	// A closed tab does not leave the user wondering whether it happened.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), deleteTime)
	defer cancel()
	err := s.Store.DeleteAccount(ctx, uid, x.Email)
	switch {
	case errors.Is(err, store.ErrAccountEmail):
		problem(w, 422, err.Error())
	case profileBusy(err):
		problem(w, 503, "Your account is busy with another change, so nothing was deleted. Try again in a moment.")
	case err != nil:
		respond(w, nil, err)
	default:
		w.WriteHeader(204)
	}
}
