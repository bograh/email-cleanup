package web

import (
	"errors"
	"net/http"

	"email-cleanup/internal/actions"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
	"email-cleanup/internal/web/views"
)

const syncRunningMsg = "A sync is running. Try again when it finishes."

// syncRunning reports whether a sync job is in progress. Cleanup actions are
// refused meanwhile because the sync's final reconcile would undo them.
func (s *Server) syncRunning() bool {
	p := s.Runner.Status()
	return p.Running && p.Kind == jobs.KindSync
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	email := r.PathValue("email")
	kind, ok := actions.ParseKind(r.PathValue("action"))
	if !ok || kind == actions.Recommended || kind == actions.FilterTrash || kind == actions.FilterArchive {
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if r.FormValue("filter") == "1" {
		switch kind {
		case actions.Trash:
			kind = actions.FilterTrash
		case actions.Archive:
			kind = actions.FilterArchive
		}
	}
	existing, err := s.Store.GetSender(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "unknown sender", http.StatusNotFound)
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	email = existing.Email // canonical, lowercased form
	if s.syncRunning() {
		render(w, r, views.SenderRow(views.RowState{Sender: existing, Error: syncRunningMsg}))
		return
	}
	mb, _, ok := s.requireMailbox(w, r)
	if !ok {
		return
	}
	res := actions.NewService(s.Store, mb).Apply(ctx, email, kind)
	if s.authFailed(ctx, res.Err) {
		redirectHome(w, r)
		return
	}
	sender, err := s.Store.GetSender(ctx, email)
	if err != nil {
		serverError(w, err)
		return
	}
	st := views.RowState{Sender: sender, ManualLink: res.ManualLink}
	if res.OK {
		st.Notice = res.Detail
	} else {
		st.Error = res.Detail
	}
	w.Header().Set("HX-Trigger", "refresh-overview")
	render(w, r, views.SenderRow(st))
}

// parseBulk validates the bulk form and loads the selected senders.
func (s *Server) parseBulk(w http.ResponseWriter, r *http.Request) (actions.Kind, []store.Sender, bool) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", nil, false
	}
	kind, ok := actions.ParseKind(r.PostForm.Get("action"))
	if !ok || (kind != actions.Recommended && kind != actions.Trash && kind != actions.Archive) {
		http.Error(w, "bulk action must be recommended, trash or archive", http.StatusBadRequest)
		return "", nil, false
	}
	var senders []store.Sender
	seen := make(map[string]bool)
	for _, email := range r.PostForm["senders"] {
		snd, err := s.Store.GetSender(r.Context(), email)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			serverError(w, err)
			return "", nil, false
		}
		if seen[snd.Email] {
			continue
		}
		seen[snd.Email] = true
		senders = append(senders, snd)
	}
	if len(senders) == 0 {
		http.Error(w, "no senders selected", http.StatusBadRequest)
		return "", nil, false
	}
	return kind, senders, true
}

func (s *Server) handleBulkConfirm(w http.ResponseWriter, r *http.Request) {
	kind, senders, ok := s.parseBulk(w, r)
	if !ok {
		return
	}
	total := 0
	for _, snd := range senders {
		total += snd.MessageCount
	}
	render(w, r, views.ConfirmBulk(string(kind), senders, total))
}

func (s *Server) handleBulkApply(w http.ResponseWriter, r *http.Request) {
	kind, senders, ok := s.parseBulk(w, r)
	if !ok {
		return
	}
	mb, _, ok := s.requireMailbox(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if s.syncRunning() {
		results := make([]actions.Result, 0, len(senders))
		for _, snd := range senders {
			results = append(results, actions.Result{Sender: snd.Email, Action: kind, Detail: syncRunningMsg})
		}
		render(w, r, views.BulkResult(results))
		return
	}
	svc := actions.NewService(s.Store, mb)
	results := make([]actions.Result, 0, len(senders))
	for _, snd := range senders {
		res := svc.Apply(ctx, snd.Email, kind)
		if s.authFailed(ctx, res.Err) {
			redirectHome(w, r)
			return
		}
		results = append(results, res)
	}
	w.Header().Set("HX-Trigger", "refresh-dashboard")
	render(w, r, views.BulkResult(results))
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	logs, err := s.Store.ListActions(r.Context(), 200)
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.History(logs))
}
