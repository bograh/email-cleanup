package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/oauth2"
	"log"
	"net/http"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
)

const stateCookie = "oauth_state"

func (s *Server) handleAuthStart(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		serverError(w, err)
		return
	}
	state := hex.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state, Path: "/auth", MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, gmail.AuthURL(s.OAuth, state), http.StatusFound)
}

func (s *Server) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := r.Cookie(stateCookie)
	if err != nil || c.Value == "" || c.Value != q.Get("state") {
		http.Error(w, "Invalid OAuth state. Please try connecting again.", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: "", Path: "/auth", MaxAge: -1})
	if e := q.Get("error"); e != "" {
		http.Error(w, "Google sign-in failed: "+e, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tok, err := s.OAuth.Exchange(ctx, q.Get("code"))
	if err != nil {
		serverError(w, fmt.Errorf("exchange code: %w", err))
		return
	}
	mb, err := s.NewMailbox(tok)
	if err != nil {
		serverError(w, err)
		return
	}
	email, err := mb.Profile(ctx)
	if err != nil {
		serverError(w, fmt.Errorf("read Gmail profile: %w", err))
		return
	}
	b, err := json.Marshal(tok)
	if err != nil {
		serverError(w, err)
		return
	}
	if err := s.Store.SaveToken(ctx, string(b), email); err != nil {
		serverError(w, err)
		return
	}
	if err := s.Store.SetSetting(ctx, store.SettingReconnect, "0"); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// handleDisconnect revokes the Google grant (best effort), forgets the token and
// deletes the cached mail data. The action history is kept.
func (s *Server) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.Runner.Status().Running {
		http.Error(w, "A sync or analyze job is running. Wait for it to finish, then disconnect.", http.StatusConflict)
		return
	}
	tokJSON, _, err := s.Store.LoadToken(ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// Already disconnected; still clear any leftover cache below.
	case err != nil:
		serverError(w, err)
		return
	case s.RevokeToken != nil:
		var tok oauth2.Token
		if err := json.Unmarshal([]byte(tokJSON), &tok); err != nil {
			log.Printf("disconnect: decode stored token: %v", err)
		} else if err := s.RevokeToken(ctx, &tok); err != nil {
			log.Printf("disconnect: %v (the local token is removed anyway; you can also remove access in your Google Account)", err)
		}
	}
	if err := s.Store.DeleteToken(ctx); err != nil {
		serverError(w, err)
		return
	}
	if err := s.Store.ClearMailData(ctx); err != nil {
		serverError(w, err)
		return
	}
	if err := s.Store.SetSetting(ctx, store.SettingReconnect, "0"); err != nil {
		serverError(w, err)
		return
	}
	redirectHome(w, r)
}
