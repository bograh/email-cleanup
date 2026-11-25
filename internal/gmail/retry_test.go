package gmail

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

func fastRetry(t *testing.T) {
	old := retryBase
	retryBase = time.Microsecond
	t.Cleanup(func() { retryBase = old })
}

func TestWithRetryRetriesRateLimits(t *testing.T) {
	fastRetry(t)
	calls := 0
	err := withRetry(context.Background(), func() error {
		calls++
		if calls < 3 {
			return &googleapi.Error{Code: 429}
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err %v calls %d", err, calls)
	}
}

func TestWithRetryStopsOnClientError(t *testing.T) {
	fastRetry(t)
	calls := 0
	err := withRetry(context.Background(), func() error { calls++; return &googleapi.Error{Code: 400} })
	if err == nil || calls != 1 {
		t.Fatalf("err %v calls %d", err, calls)
	}
}

func TestWithRetryGivesUp(t *testing.T) {
	fastRetry(t)
	calls := 0
	err := withRetry(context.Background(), func() error { calls++; return &googleapi.Error{Code: 503} })
	if err == nil || calls != maxAttempts {
		t.Fatalf("err %v calls %d", err, calls)
	}
}

func TestWithRetryMapsAuthErrors(t *testing.T) {
	fastRetry(t)
	err := withRetry(context.Background(), func() error { return &googleapi.Error{Code: 401} })
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("401: %v", err)
	}
	re := &oauth2.RetrieveError{Response: &http.Response{Status: "400 Bad Request", StatusCode: 400}, Body: []byte(`{"error":"invalid_grant"}`), ErrorCode: "invalid_grant"}
	err = withRetry(context.Background(), func() error { return re })
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("RetrieveError: %v", err)
	}
}

func TestWithRetryRetriesTransientTokenErrors(t *testing.T) {
	fastRetry(t)
	calls := 0
	re := &oauth2.RetrieveError{Response: &http.Response{Status: "503 Service Unavailable", StatusCode: 503}}
	err := withRetry(context.Background(), func() error { calls++; return re })
	if calls <= 1 {
		t.Fatalf("503 token error not retried: calls %d", calls)
	}
	if errors.Is(err, ErrAuth) {
		t.Fatalf("503 token error reported as auth failure: %v", err)
	}
}
