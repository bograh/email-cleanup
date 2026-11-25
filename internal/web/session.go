package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/a-h/templ"
	"golang.org/x/oauth2"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
)

var errNotConnected = errors.New("gmail not connected")

// mailbox builds a Mailbox from the stored token and returns it with the account email.
func (s *Server) mailbox(ctx context.Context) (gmail.Mailbox, string, error) {
	tokJSON, email, err := s.Store.LoadToken(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", errNotConnected
	}
	if err != nil {
		return nil, "", err
	}
	var tok oauth2.Token
	if err := json.Unmarshal([]byte(tokJSON), &tok); err != nil {
		return nil, "", fmt.Errorf("decode stored token: %w", err)
	}
	mb, err := s.NewMailbox(&tok)
	if err != nil {
		return nil, "", err
	}
	return mb, email, nil
}

// requireMailbox writes a redirect or error response and returns ok=false when unavailable.
func (s *Server) requireMailbox(w http.ResponseWriter, r *http.Request) (gmail.Mailbox, string, bool) {
	mb, email, err := s.mailbox(r.Context())
	switch {
	case err == nil:
		return mb, email, true
	case errors.Is(err, errNotConnected):
		redirectHome(w, r)
	default:
		serverError(w, err)
	}
	return nil, "", false
}

// authFailed clears the stored token when err is a Gmail auth failure and reports whether it was.
func (s *Server) authFailed(ctx context.Context, err error) bool {
	if !errors.Is(err, gmail.ErrAuth) {
		return false
	}
	if derr := s.Store.DeleteToken(ctx); derr != nil {
		log.Printf("delete token: %v", derr)
	}
	if serr := s.Store.SetSetting(ctx, store.SettingReconnect, "1"); serr != nil {
		log.Printf("set reconnect flag: %v", serr)
	}
	return true
}

func redirectHome(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", "/")
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		log.Printf("render: %v", err)
	}
}

func serverError(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "Internal error: "+err.Error(), http.StatusInternalServerError)
}
