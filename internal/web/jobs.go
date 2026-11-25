package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
	"email-cleanup/internal/web/views"
)

var errDisconnected = errors.New("Gmail disconnected — reload the page to reconnect")

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	mb, _, ok := s.requireMailbox(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	window := r.FormValue("window")
	if window == "" {
		var err error
		if window, err = s.Store.GetSetting(ctx, store.SettingWindow, jobs.DefaultWindow); err != nil {
			serverError(w, err)
			return
		}
	}
	if _, err := jobs.WindowStart(time.Now(), window); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.Store.SetSetting(ctx, store.SettingWindow, window); err != nil {
		serverError(w, err)
		return
	}
	syncer := &jobs.Syncer{Store: s.Store, Mailbox: mb}
	err := s.Runner.Start(jobs.KindSync, func(jctx context.Context, rep *jobs.Reporter) error {
		err := syncer.Run(jctx, rep, window)
		if s.authFailed(jctx, err) {
			return errDisconnected
		}
		return err
	})
	s.renderJobStart(w, r, err)
}

func (s *Server) handleAnalyze(w http.ResponseWriter, r *http.Request) {
	analyzer := &jobs.Analyzer{Store: s.Store, LLM: s.Classifier}
	err := s.Runner.Start(jobs.KindAnalyze, func(jctx context.Context, rep *jobs.Reporter) error {
		return analyzer.Run(jctx, rep)
	})
	s.renderJobStart(w, r, err)
}

func (s *Server) renderJobStart(w http.ResponseWriter, r *http.Request, startErr error) {
	notice := ""
	if errors.Is(startErr, jobs.ErrBusy) {
		notice = "A job is already running"
	} else if startErr != nil {
		serverError(w, startErr)
		return
	}
	render(w, r, views.JobStatus(s.Runner.Status(), notice))
}

func (s *Server) handleJobStatus(w http.ResponseWriter, r *http.Request) {
	p := s.Runner.Status()
	if !p.Running && r.URL.Query().Get("poll") == "1" {
		w.Header().Set("HX-Trigger", "refresh-dashboard")
	}
	render(w, r, views.JobStatus(p, ""))
}

func (s *Server) handleSetWindow(w http.ResponseWriter, r *http.Request) {
	window := r.FormValue("window")
	if _, err := jobs.WindowStart(time.Now(), window); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.Store.SetSetting(r.Context(), store.SettingWindow, window); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
