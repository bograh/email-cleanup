package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

var Categories = []string{"Newsletters", "Promotions", "Social", "Notifications", "Receipts", "Personal", "Work", "Other"}

var Recommendations = []string{"keep", "unsubscribe", "trash", "archive"}

type Sample struct {
	Subject string `json:"subject"`
	Snippet string `json:"snippet"`
}

type SenderInput struct {
	Email          string   `json:"email"`
	Name           string   `json:"name"`
	Count          int      `json:"count"`
	HasUnsubscribe bool     `json:"has_unsubscribe"`
	Samples        []Sample `json:"samples"`
}

type Verdict struct {
	Email          string
	Category       string
	Summary        string
	Recommendation string
	Confidence     float64
}

// Fallback is the verdict used when the LLM could not analyze a sender.
func Fallback(email string) Verdict {
	return Verdict{Email: strings.ToLower(email), Category: "Other", Summary: "Could not analyze", Recommendation: "keep", Confidence: 0}
}

const systemPrompt = `You help a person clean up their Gmail inbox. You receive a JSON object with a list of email senders. For each sender you get the address, display name, how many inbox messages they sent, whether their mail has a List-Unsubscribe header, and up to 3 recent subjects and snippets.

For EVERY sender, return an object with:
- "email": the sender address exactly as given
- "category": exactly one of: Newsletters, Promotions, Social, Notifications, Receipts, Personal, Work, Other
- "summary": one short sentence (at most 20 words) describing what this sender emails about
- "recommendation": exactly one of:
  - "unsubscribe": bulk or marketing mail the person most likely does not want, and that has an unsubscribe option
  - "trash": low-value bulk mail with no lasting value and no unsubscribe option
  - "archive": automated mail worth keeping for reference (receipts, account notices) that does not need to stay in the inbox
  - "keep": mail from real people, work mail, security alerts, or anything that looks important
- "confidence": a number from 0 to 1

When unsure, prefer "keep". Never recommend "trash" for Personal or Work mail.

Respond with only a JSON object of the form {"senders": [ ... ]}.`

// Classify asks the model for a verdict per sender. A malformed reply is retried once.
// Senders the model omitted are absent from the result.
func (c *Client) Classify(ctx context.Context, senders []SenderInput) ([]Verdict, error) {
	if len(senders) == 0 {
		return nil, nil
	}
	input, err := json.Marshal(map[string]any{"senders": senders})
	if err != nil {
		return nil, err
	}
	msgs := []ChatMessage{{Role: "system", Content: systemPrompt}, {Role: "user", Content: string(input)}}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		content, err := c.ChatJSON(ctx, msgs)
		if err != nil {
			return nil, err
		}
		verdicts, err := ParseVerdicts(content, senders)
		if err == nil {
			return verdicts, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

type flexFloat float64

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		*f = 0
		return nil
	}
	*f = flexFloat(v)
	return nil
}

// ParseVerdicts parses and normalizes a model reply, keeping only requested senders.
func ParseVerdicts(content string, senders []SenderInput) ([]Verdict, error) {
	content = stripCodeFence(content)
	var raw struct {
		Senders []struct {
			Email          string    `json:"email"`
			Category       string    `json:"category"`
			Summary        string    `json:"summary"`
			Recommendation string    `json:"recommendation"`
			Confidence     flexFloat `json:"confidence"`
		} `json:"senders"`
	}
	if err := json.Unmarshal([]byte(content), &raw); err != nil {
		return nil, fmt.Errorf("llm: invalid JSON reply: %w", err)
	}
	want := make(map[string]bool, len(senders))
	for _, s := range senders {
		want[strings.ToLower(s.Email)] = true
	}
	seen := make(map[string]bool)
	var out []Verdict
	for _, r := range raw.Senders {
		email := strings.ToLower(strings.TrimSpace(r.Email))
		if !want[email] || seen[email] {
			continue
		}
		seen[email] = true
		out = append(out, Verdict{
			Email:          email,
			Category:       normalize(r.Category, Categories, "Other"),
			Summary:        truncateRunes(strings.TrimSpace(r.Summary), 200),
			Recommendation: normalize(strings.ToLower(r.Recommendation), Recommendations, "keep"),
			Confidence:     clamp(float64(r.Confidence)),
		})
	}
	return out, nil
}

func normalize(v string, allowed []string, def string) string {
	v = strings.TrimSpace(v)
	for _, a := range allowed {
		if strings.EqualFold(v, a) {
			return a
		}
	}
	return def
}

func clamp(f float64) float64 {
	if math.IsNaN(f) {
		return 0
	}
	if f < 0 {
		return 0
	}
	if f > 1 {
		return 1
	}
	return f
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func stripCodeFence(s string) string {
	s = strings.TrimSpace(s)
	fence := strings.Repeat("`", 3)
	if !strings.HasPrefix(s, fence) {
		return s
	}
	if i := strings.Index(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), fence)
	return strings.TrimSpace(s)
}
