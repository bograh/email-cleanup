package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func chatReply(content string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}},
	})
	return string(b)
}

func testClient(url string) *Client {
	c := New(url+"/v1/", "sk-test", "test-model")
	c.Backoff = time.Millisecond
	return c
}

func TestChatJSONRequestShape(t *testing.T) {
	var got map[string]any
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		io.WriteString(w, chatReply(`{"ok":true}`))
	}))
	defer srv.Close()

	out, err := testClient(srv.URL).ChatJSON(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err != nil || out != `{"ok":true}` {
		t.Fatalf("out %q err %v", out, err)
	}
	if path != "/v1/chat/completions" || auth != "Bearer sk-test" {
		t.Fatalf("path %q auth %q", path, auth)
	}
	if got["model"] != "test-model" {
		t.Fatalf("model = %v", got["model"])
	}
	rf, _ := got["response_format"].(map[string]any)
	if rf["type"] != "json_object" {
		t.Fatalf("response_format = %v", got["response_format"])
	}
}

func TestChatJSONNoKeyNoAuthHeader(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		io.WriteString(w, chatReply(`{}`))
	}))
	defer srv.Close()
	c := testClient(srv.URL)
	c.APIKey = ""
	if _, err := c.ChatJSON(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		t.Fatalf("auth = %q", auth)
	}
}

func TestChatJSONRetriesServerErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, chatReply(`{}`))
	}))
	defer srv.Close()
	if _, err := testClient(srv.URL).ChatJSON(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestChatJSONDoesNotRetryClientErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, "bad key")
	}))
	defer srv.Close()
	_, err := testClient(srv.URL).ChatJSON(context.Background(), nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 401 {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), srv.URL+"/v1/chat/completions") {
		t.Fatalf("error should name the endpoint: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
}
