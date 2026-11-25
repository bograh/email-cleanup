// Command email-cleanup serves a local dashboard for cleaning up a Gmail inbox.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"golang.org/x/oauth2"

	"email-cleanup/internal/config"
	"email-cleanup/internal/gmail"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/llm"
	"email-cleanup/internal/store"
	"email-cleanup/internal/web"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: email-cleanup serve")
		os.Exit(2)
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if err := config.LoadDotEnv(".env"); err != nil {
		return fmt.Errorf("load .env: %w", err)
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	oauthCfg := gmail.OAuthConfig(cfg.GoogleClientID, cfg.GoogleClientSecret, cfg.RedirectURL())
	newMailbox := func(tok *oauth2.Token) (gmail.Mailbox, error) {
		return gmail.NewClient(oauthCfg, tok, func(t *oauth2.Token) {
			b, err := json.Marshal(t)
			if err != nil {
				return
			}
			bg := context.Background()
			_, email, err := st.LoadToken(bg)
			if err != nil {
				return // not saved yet (first login); the OAuth callback saves it
			}
			if err := st.SaveToken(bg, string(b), email); err != nil {
				log.Printf("save refreshed token: %v", err)
			}
		})
	}

	runner := jobs.NewRunner(ctx)
	handler := web.New(web.Deps{
		Store:        st,
		OAuth:        oauthCfg,
		NewMailbox:   newMailbox,
		Classifier:   llm.New(cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel),
		Runner:       runner,
		AllowedHosts: allowedHosts(cfg.Addr),
		RevokeToken:  gmail.RevokeToken,
	})
	srv := &http.Server{Addr: cfg.Addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("Email Cleanup running at http://%s", cfg.Addr)
		errCh <- srv.ListenAndServe()
	}()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdownCtx)
	// Let a running job finish (it was cancelled via ctx) before st.Close runs.
	done := make(chan struct{})
	go func() { runner.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		log.Printf("shutdown: timed out waiting for the running job")
	}
	return shutdownErr
}

// allowedHosts lists the Host header values the dashboard accepts.
func allowedHosts(addr string) []string {
	hosts := []string{addr}
	if _, port, err := net.SplitHostPort(addr); err == nil {
		for _, h := range []string{"127.0.0.1", "localhost", "[::1]"} {
			hp := h + ":" + port
			if !slices.Contains(hosts, hp) {
				hosts = append(hosts, hp)
			}
		}
	}
	return hosts
}
