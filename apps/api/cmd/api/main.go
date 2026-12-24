package main

import (
	"context"
	"errors"
	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/config"
	"jobpilot/core/api/internal/cv"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/httpapi"
	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/mail"
	"jobpilot/core/api/internal/sender"
	"jobpilot/core/api/internal/store"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	// Before anything is read: the worker has no configuration of its own.
	if cv.IsPDFWorker(os.Args) {
		os.Exit(cv.RunPDFWorker(os.Stdin, os.Stdout, os.Stderr))
	}
	if err := cv.UsePDFWorker(); err != nil {
		slog.Error("the PDF reader is unavailable", "error", err)
		os.Exit(1)
	}
	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}
	if err := cfg.Validate(); err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}
	// SIGTERM is how Kubernetes and docker stop a container; it starts the same drain as Ctrl+C.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("database unavailable", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	for _, err := range []error{ats.ValidateGreenhouseBase(cfg.ATSGreenhouseURL), ats.ValidateAshbyBase(cfg.ATSAshbyURL), ats.ValidateRecruiteeBase(cfg.ATSRecruiteeURL)} {
		if err != nil {
			slog.Error("invalid configuration", "error", err)
			os.Exit(1)
		}
	}
	mails, err := mailSender(cfg.Mail)
	if err != nil {
		slog.Error("invalid mail configuration", "error", err)
		os.Exit(1)
	}
	dataStore := store.New(pool)
	// Catalog upkeep for jobs stored before a feature existed runs in the
	// background, so a large catalog does not hold up startup. No step is
	// needed to serve requests, so a failure is logged rather than fatal: an
	// unnamed job stays reachable by id, a description keeps its old text, and
	// an older copy of a reposted job stays open.
	go func() {
		if named, err := dataStore.NameUnnamedJobs(ctx); err != nil {
			slog.Error("naming jobs failed", "error", err, "named", named)
		} else if named > 0 {
			slog.Info("named jobs", "count", named)
		}
		// Descriptions stored before Readable existed can still hold tags or
		// entities; convert them once. Later runs find nothing to do.
		if rewritten, err := dataStore.RewriteMarkedUpDescriptions(ctx, discovery.Readable); err != nil {
			slog.Error("tidying job descriptions failed", "error", err, "rewritten", rewritten)
		} else if rewritten > 0 {
			slog.Info("tidied job descriptions", "count", rewritten)
		}
		// Openings a board reposted were stored once per posting until
		// reposts were recognised; close the older copies once.
		if closed, err := discovery.CloseStoredReposts(ctx, dataStore); err != nil {
			slog.Error("closing older copies of reposted jobs failed", "error", err, "closed", closed)
		} else if closed > 0 {
			slog.Info("closed older copies of reposted jobs", "count", closed)
		}
		// History imported before an employer's other names were kept
		// matches only its whole name until this fills them in once.
		if filled, err := dataStore.BackfillHistoryEmployerKeys(ctx); err != nil {
			slog.Error("filling in history employer names failed", "error", err, "filled", filled)
		} else if filled > 0 {
			slog.Info("filled in history employer names", "count", filled)
		}
	}()
	aiClient, err := llm.Build(llm.Options{
		BackupProvider:   cfg.LLM.BackupProvider,
		BackupModel:      cfg.LLM.BackupModel,
		BackupTimeout:    cfg.LLM.BackupTimeout,
		Provider:         cfg.LLM.Provider,
		Model:            cfg.LLM.Model,
		CLICommand:       cfg.LLM.CLICommand,
		CLIArgs:          cfg.LLM.CLIArgs,
		CLIDir:           cfg.LLM.CLIDir,
		OllamaURL:        cfg.LLM.OllamaURL,
		Timeout:          cfg.LLM.Timeout,
		CallsPerHour:     cfg.LLM.CallsPerHour,
		UserCallsPerHour: cfg.LLM.UserCallsPerHour,
	}, dataStore)
	if err != nil {
		slog.Error("invalid AI configuration", "error", err)
		os.Exit(1)
	}
	slog.Info("AI adapter configured", "provider", aiClient.Describe())
	discoveryService := discovery.NewService(dataStore)
	discoveryService.ExtractionModel = cfg.ExtractionModel
	discoveryService.ShadowScoring = cfg.ExtractionScoring == "shadow" || cfg.ExtractionScoring == "on"
	discoveryService.UseExtraction = cfg.ExtractionScoring == "on"
	discoveryService.VerifiedOnly = mails.Enabled()
	discoveryService.Fetcher.UseGreenhouseOrigin(cfg.ATSGreenhouseURL)
	google, err := googleSignIn(ctx, cfg)
	if err != nil {
		slog.Error("invalid Google sign-in configuration", "error", err)
		os.Exit(1)
	}
	api := &httpapi.Server{Store: dataStore, Discovery: discoveryService, LLM: aiClient, ModelBudget: cfg.LLM.ModelBudget(), ATS: formReader(cfg), Secret: cfg.JWTSecret, TokenTTL: cfg.TokenTTL, FrontendURL: cfg.FrontendURL, Google: google, GoogleSignup: cfg.Google.AllowSignup, Registration: cfg.Registration, AdminEmails: cfg.AdminEmails, ClientIPHeader: cfg.ClientIPHeader, Mailer: mails, UserAgentTokens: cfg.UserAgentTokens, ExtractionModel: cfg.ExtractionModel, ExtractionScoring: cfg.ExtractionScoring, Privacy: cfg.Privacy, AIRecipients: aiClient.Recipients()}
	warning, err := api.CheckAdmins(ctx)
	if errors.Is(err, httpapi.ErrUnsafeSignUp) {
		slog.Error("refusing to start", "error", err)
		os.Exit(1)
	}
	if err != nil {
		slog.Error("could not check the admin accounts", "error", err)
		os.Exit(1)
	}
	if warning != "" {
		slog.Warn(warning)
	}
	if warning := api.PrivacyWarning(); warning != "" {
		slog.Warn(warning)
	}
	// Scheduled discovery runs only for admins (#128): it is theirs to automate.
	discoveryService.MayDiscover = api.IsAdmin
	go discoveryService.Start(ctx)
	// Before anything is sent: an application prepared by an older version waits for the CV choice this one asks for.
	if blocked, err := dataStore.BlockUnclearRoles(ctx, ""); err != nil {
		slog.Error("holding back applications whose kind of role is unknown failed", "error", err)
		os.Exit(1)
	} else if blocked > 0 {
		slog.Info("applications whose kind of role is unknown wait for a CV choice", "count", blocked)
	}
	if cfg.OutboxSending {
		outboxSender := sender.New(dataStore, sender.NewGreenhouse(cfg.ATSGreenhouseURL), cfg.OutboxSendDelay)
		outboxSender.VerifiedOnly = mails.Enabled()
		go outboxSender.Start(ctx)
		api.Sender = outboxSender
		slog.Info("sending approved applications through employers' forms", "delay", cfg.OutboxSendDelay)
	}
	srv := &http.Server{Addr: cfg.Addr, Handler: api.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: cfg.LLM.RequestBudget(), IdleTimeout: 60 * time.Second}
	// ListenAndServe returns as soon as Shutdown starts; main waits on drained so requests in flight,
	// and then the emails they queued, get up to 10 seconds each to finish (well inside the 30-second
	// grace period of Kubernetes and docker-compose.yml).
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		drain(10*time.Second, srv.Shutdown, api.StopMail)
	}()
	slog.Info("JobPilot API listening", "addr", cfg.Addr, "registration", cfg.Registration, "admins", len(cfg.AdminEmails), "email", mails.Enabled())
	if err = srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
	<-drained
}

// drain runs the steps in order, each with a time limit of its own, so a slow
// request does not cost the queued emails theirs.
func drain(limit time.Duration, steps ...func(context.Context) error) {
	for _, step := range steps {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		if err := step(ctx); err != nil {
			slog.Error("shutdown did not finish draining", "error", err)
		}
		cancel()
	}
}

// mailSender is the SMTP relay the configuration names, or a sender that only
// logs when SMTP_HOST is unset; then nobody has to verify their address.
func mailSender(c config.MailConfig) (mail.Sender, error) {
	if c.SMTPHost == "" {
		return mail.Disabled{}, nil
	}
	s := &mail.SMTP{Host: c.SMTPHost, Port: c.SMTPPort, Username: c.SMTPUsername, Password: c.SMTPPassword, From: c.From}
	return s, s.Validate()
}

// formReader reads employer forms from the ATS origins the configuration names.
func formReader(cfg config.Config) *ats.Reader {
	return ats.NewReader().WithGreenhouseBase(cfg.ATSGreenhouseURL).WithAshbyBase(cfg.ATSAshbyURL).WithRecruiteeBase(cfg.ATSRecruiteeURL)
}

// googleSignIn is nil when GOOGLE_CLIENT_ID is unset, which keeps sign-in to
// email and password. Set, it needs the secret and redirect URL as well.
func googleSignIn(ctx context.Context, cfg config.Config) (*auth.OIDC, error) {
	if !cfg.Google.Enabled() {
		return nil, nil
	}
	o, err := auth.NewOIDC(ctx, auth.OIDCConfig{Provider: "google", Endpoints: auth.Google, ClientID: cfg.Google.ClientID, ClientSecret: cfg.Google.ClientSecret, RedirectURL: cfg.Google.RedirectURL, Secret: cfg.JWTSecret})
	if err == nil {
		slog.Info("sign-in with Google enabled", "signup", cfg.Google.AllowSignup)
	}
	return o, err
}
