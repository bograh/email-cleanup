package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/gmail/gmailfake"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/llm"
	"email-cleanup/internal/store"
)

var ctx = context.Background()

type fakeClassifier struct{}

func (fakeClassifier) Classify(_ context.Context, in []llm.SenderInput) ([]llm.Verdict, error) {
	var out []llm.Verdict
	for _, s := range in {
		out = append(out, llm.Verdict{Email: s.Email, Category: "Promotions", Summary: "Deals and offers", Recommendation: "unsubscribe", Confidence: 0.9})
	}
	return out, nil
}

type testEnv struct {
	srv    *Server
	store  *store.Store
	mb     *gmailfake.Fake
	runner *jobs.Runner
}

func newTestEnv(t *testing.T, connected bool) *testEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	mb := gmailfake.New("me@example.com")
	runner := jobs.NewRunner(context.Background())
	t.Cleanup(runner.Wait)
	srv := New(Deps{
		Store: st,
		OAuth: &oauth2.Config{
			ClientID: "cid", ClientSecret: "secret", RedirectURL: "http://127.0.0.1:8080/auth/callback",
			Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.example/auth", TokenURL: "https://accounts.example/token"},
		},
		NewMailbox: func(*oauth2.Token) (gmail.Mailbox, error) { return mb, nil },
		Classifier: fakeClassifier{},
		Runner:     runner,
	})
	if connected {
		if err := st.SaveToken(ctx, `{"access_token":"x"}`, "me@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	return &testEnv{srv: srv, store: st, mb: mb, runner: runner}
}

func (e *testEnv) do(req *http.Request, headers []string) *httptest.ResponseRecorder {
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

// get issues a GET. headers are key/value pairs.
func (e *testEnv) get(target string, headers ...string) *httptest.ResponseRecorder {
	return e.do(httptest.NewRequest(http.MethodGet, target, nil), headers)
}

// post issues a same-origin form POST. headers are key/value pairs and can override Origin.
func (e *testEnv) post(target string, form url.Values, headers ...string) *httptest.ResponseRecorder {
	var body io.Reader = strings.NewReader("")
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(http.MethodPost, target, body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	return e.do(req, headers)
}

// seedSender inserts n inbox messages for email and optionally an AI recommendation.
func seedSender(t *testing.T, st *store.Store, email string, n int, lu, rec string) {
	t.Helper()
	for i := 0; i < n; i++ {
		id := email + "-" + string(rune('a'+i))
		if err := st.InsertMessage(ctx, store.Message{ID: id, ThreadID: id, SenderEmail: email, SenderName: "Sender " + email,
			Subject: "Subject " + id, Snippet: "Snippet " + id, Date: time.Now().Add(-time.Duration(i) * time.Hour), ListUnsubscribe: lu}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RefreshSenders(ctx); err != nil {
		t.Fatal(err)
	}
	if rec != "" {
		if err := st.SaveAnalysis(ctx, email, store.Analysis{Category: "Promotions", Summary: "Deals from " + email, Recommendation: rec, Confidence: 0.9}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}
