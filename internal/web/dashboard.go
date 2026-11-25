package web

import (
	"errors"
	"net/http"
	"strings"

	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
	"email-cleanup/internal/web/views"
)

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, account, err := s.Store.LoadToken(ctx)
	if errors.Is(err, store.ErrNotFound) {
		flag, err := s.Store.GetSetting(ctx, store.SettingReconnect, "0")
		if err != nil {
			serverError(w, err)
			return
		}
		render(w, r, views.Connect(flag == "1"))
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	window, err := s.Store.GetSetting(ctx, store.SettingWindow, jobs.DefaultWindow)
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.Dashboard(views.DashboardData{
		Account: account, Window: window, Windows: jobs.Windows, Job: s.Runner.Status(),
	}))
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	o, err := s.Store.Overview(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	cats, err := s.Store.CategoryStats(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	last, err := s.Store.GetTimeSetting(ctx, store.SettingLastSync)
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.Overview(o, cats, last))
}

func (s *Server) handleSenders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rows, err := s.Store.ListSenders(r.Context(), store.SenderFilter{
		Category:       q.Get("category"),
		Recommendation: q.Get("rec"),
		Query:          strings.TrimSpace(q.Get("q")),
		Sort:           q.Get("sort"),
		IncludeDone:    q.Get("done") == "1",
	})
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.SenderTable(rows))
}

func (s *Server) handleSamples(w http.ResponseWriter, r *http.Request) {
	msgs, err := s.Store.RecentMessages(r.Context(), r.PathValue("email"), 10)
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.Samples(msgs))
}
