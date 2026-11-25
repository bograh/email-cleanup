package views

import "email-cleanup/internal/actions"

func BulkTitle(action string) string {
	switch action {
	case "recommended":
		return "Apply AI recommendations?"
	case "trash":
		return "Move to Trash?"
	case "archive":
		return "Archive these senders?"
	}
	return "Confirm"
}

func countOK(results []actions.Result) int {
	n := 0
	for _, r := range results {
		if r.OK {
			n++
		}
	}
	return n
}
