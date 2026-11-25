package views

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

// RowID is a stable, HTML-safe element id for a sender.
func RowID(email string) string {
	h := sha1.Sum([]byte(email))
	return "s-" + hex.EncodeToString(h[:6])
}

func ActionURL(email, action string) string {
	return "/senders/" + url.PathEscape(email) + "/actions/" + action
}

func SamplesURL(email string) string { return "/senders/" + url.PathEscape(email) + "/samples" }

func FmtDate(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("Jan 2, 2006")
}

func FmtAgo(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return FmtDate(t)
}

func Itoa(n int) string { return strconv.Itoa(n) }

func Pct(f float64) string { return fmt.Sprintf("%d%%", int(f*100+0.5)) }

func RecBadgeClass(rec string) string {
	switch rec {
	case "unsubscribe":
		return "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200"
	case "trash":
		return "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200"
	case "archive":
		return "bg-sky-100 text-sky-800 dark:bg-sky-900/40 dark:text-sky-200"
	case "keep":
		return "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200"
	}
	return "bg-zinc-100 text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300"
}

var CategoryDescriptions = map[string]string{
	"Newsletters":            "Editorial and content subscriptions",
	"Promotions":             "Marketing, sales and offers",
	"Social":                 "Social networks and communities",
	"Notifications":          "Automated alerts and app notices",
	"Receipts":               "Orders, invoices and transactions",
	"Personal":               "Mail from real people",
	"Work":                   "Work and professional mail",
	"Other":                  "Everything else",
	store.UnanalyzedCategory: "Run Analyze to categorize",
}

func WindowLabel(w string) string {
	switch w {
	case "1m":
		return "Last month"
	case "3m":
		return "Last 3 months"
	case "6m":
		return "Last 6 months"
	case "1y":
		return "Last year"
	}
	return w
}

func jobLabel(p jobs.Progress) string {
	name := "Sync"
	if p.Kind == jobs.KindAnalyze {
		name = "Analyze"
	}
	return name + ": " + p.Phase
}

func statusLabel(status string) string {
	switch status {
	case store.StatusKept:
		return "Kept"
	case store.StatusCleaned:
		return "Cleaned"
	}
	return status
}

func displayName(s store.Sender) string {
	if s.DisplayName != "" {
		return s.DisplayName
	}
	return s.Email
}

func rowClass(st RowState) string {
	if st.Sender.Status != store.StatusPending {
		return "opacity-60"
	}
	return ""
}

// DisconnectPrompt is the confirmation shown before disconnecting the account.
func DisconnectPrompt(account string) string {
	return "Disconnect " + account + "?\n\nThis revokes the app's access to your Gmail and deletes the cached mail data on this computer. Your action history is kept. You can reconnect at any time."
}
