// Package unsubscribe parses List-Unsubscribe headers and performs unsubscribes.
package unsubscribe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

var bracketed = regexp.MustCompile(`<([^>]+)>`)

type Options struct {
	HTTPS    []string
	Mailto   []string
	OneClick bool
}

// Parse extracts https and mailto URIs from a List-Unsubscribe header.
// Plain http URIs are ignored.
func Parse(header, post string) Options {
	var raw []string
	if m := bracketed.FindAllStringSubmatch(header, -1); len(m) > 0 {
		for _, g := range m {
			raw = append(raw, g[1])
		}
	} else if strings.TrimSpace(header) != "" {
		raw = strings.Split(header, ",")
	}
	var o Options
	for _, r := range raw {
		r = strings.TrimSpace(r)
		lower := strings.ToLower(r)
		switch {
		case strings.HasPrefix(lower, "https://"):
			o.HTTPS = append(o.HTTPS, r)
		case strings.HasPrefix(lower, "mailto:"):
			o.Mailto = append(o.Mailto, r)
		}
	}
	o.OneClick = strings.Contains(strings.ToLower(strings.ReplaceAll(post, " ", "")), "list-unsubscribe=one-click")
	return o
}

// ParseMailto splits a mailto URI into a single validated recipient address,
// subject and body. Subject and body default to "unsubscribe". Values come
// from untrusted headers, so CR/LF in the recipient or subject is rejected to
// prevent header injection. The body may contain newlines.
func ParseMailto(raw string) (to, subject, body string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", err
	}
	if !strings.EqualFold(u.Scheme, "mailto") {
		return "", "", "", fmt.Errorf("not a mailto URI: %q", raw)
	}
	to = u.Opaque
	if to == "" {
		to = u.Path
	}
	if dec, err := url.PathUnescape(to); err == nil {
		to = dec
	}
	if to == "" {
		return "", "", "", errors.New("mailto URI has no address")
	}
	if strings.ContainsAny(to, "\r\n") {
		return "", "", "", errors.New("mailto address contains line break")
	}
	addr, err := mail.ParseAddress(to)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid mailto address %q: %w", to, err)
	}

	// Visit keys in sorted order so the result never depends on map iteration.
	q := u.Query()
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := q[k]
		if len(v) == 0 {
			continue
		}
		switch strings.ToLower(k) {
		case "subject":
			if subject == "" {
				subject = v[0]
			}
		case "body":
			if body == "" {
				body = v[0]
			}
		}
	}
	if strings.ContainsAny(subject, "\r\n") {
		return "", "", "", errors.New("mailto subject contains line break")
	}
	if subject == "" {
		subject = "unsubscribe"
	}
	if body == "" {
		body = "unsubscribe"
	}
	return addr.Address, subject, body, nil
}

type MailSender interface {
	SendMail(ctx context.Context, to, subject, body string) error
}

const (
	MethodOneClick = "one-click"
	MethodMailto   = "mailto"
	MethodManual   = "manual"
	MethodNone     = "none"
)

type Result struct {
	Method string
	Done   bool   // true when the unsubscribe request was actually sent
	Link   string // set for MethodManual
}

type Unsubscriber struct {
	HTTP *http.Client
	Mail MailSender
}

func New(mail MailSender) *Unsubscriber {
	return &Unsubscriber{
		Mail: mail,
		HTTP: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("too many redirects")
				}
				if req.URL.Scheme != "https" {
					return errors.New("refusing non-https redirect")
				}
				return nil
			},
		},
	}
}

func (u *Unsubscriber) Do(ctx context.Context, o Options) (Result, error) {
	if o.OneClick && len(o.HTTPS) > 0 {
		if err := u.oneClick(ctx, o.HTTPS[0]); err != nil {
			return Result{Method: MethodOneClick}, err
		}
		return Result{Method: MethodOneClick, Done: true}, nil
	}
	if len(o.Mailto) > 0 && u.Mail != nil {
		to, subject, body, err := ParseMailto(o.Mailto[0])
		if err != nil {
			return Result{Method: MethodMailto}, err
		}
		if err := u.Mail.SendMail(ctx, to, subject, body); err != nil {
			return Result{Method: MethodMailto}, err
		}
		return Result{Method: MethodMailto, Done: true}, nil
	}
	if len(o.HTTPS) > 0 {
		return Result{Method: MethodManual, Link: o.HTTPS[0]}, nil
	}
	return Result{Method: MethodNone}, nil
}

func (u *Unsubscriber) oneClick(ctx context.Context, target string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader("List-Unsubscribe=One-Click"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := u.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("unsubscribe endpoint returned %s", resp.Status)
	}
	return nil
}
