package views

import (
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

type DashboardData struct {
	Account string
	Window  string
	Windows []string
	Job     jobs.Progress
}

// RowState is one sender row plus the outcome of the last action on it.
type RowState struct {
	Sender     store.Sender
	Notice     string
	Error      string
	ManualLink string
}
