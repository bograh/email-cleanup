// Package web serves the dashboard UI.
package web

import (
	"context"
	"net/http"

	"golang.org/x/oauth2"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

type Deps struct {
	Store      *store.Store
	OAuth      *oauth2.Config
	NewMailbox func(tok *oauth2.Token) (gmail.Mailbox, error)
	Classifier jobs.Classifier
	Runner     *jobs.Runner
	// AllowedHosts lists the exact Host header values accepted (DNS-rebinding
	// guard). When empty the check is disabled.
	AllowedHosts []string
	// RevokeToken revokes the Google grant on disconnect. nil skips revocation (tests).
	RevokeToken func(ctx context.Context, tok *oauth2.Token) error
}

type Server struct {
	Deps
	mux *http.ServeMux
}

func New(d Deps) *Server {
	s := &Server{Deps: d, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	allowedHost(s.AllowedHosts, sameOrigin(s.mux)).ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))
	s.mux.HandleFunc("GET /auth/google", s.handleAuthStart)
	s.mux.HandleFunc("GET /auth/callback", s.handleAuthCallback)
	s.mux.HandleFunc("POST /auth/disconnect", s.handleDisconnect)

	s.mux.HandleFunc("GET /{$}", s.handleDashboard)
	s.mux.HandleFunc("GET /overview", s.handleOverview)
	s.mux.HandleFunc("GET /senders", s.handleSenders)
	s.mux.HandleFunc("GET /senders/{email}/samples", s.handleSamples)

	s.mux.HandleFunc("POST /jobs/sync", s.handleSync)
	s.mux.HandleFunc("POST /jobs/analyze", s.handleAnalyze)
	s.mux.HandleFunc("GET /jobs/status", s.handleJobStatus)
	s.mux.HandleFunc("POST /settings/window", s.handleSetWindow)

	s.mux.HandleFunc("POST /senders/{email}/actions/{action}", s.handleAction)
	s.mux.HandleFunc("POST /actions/bulk/confirm", s.handleBulkConfirm)
	s.mux.HandleFunc("POST /actions/bulk", s.handleBulkApply)
	s.mux.HandleFunc("GET /history", s.handleHistory)
}
