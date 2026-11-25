package gmail

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

var retryBase = 500 * time.Millisecond

const maxAttempts = 5

// withRetry runs fn, retrying rate limits, 5xx and network errors with
// exponential backoff and jitter. Auth failures are wrapped in ErrAuth.
func withRetry(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			d := retryBase * time.Duration(1<<(attempt-1))
			d += time.Duration(rand.Int64N(int64(d)/2 + 1))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
			}
		}
		err = fn()
		if err == nil {
			return nil
		}
		err = mapErr(err)
		if !retryable(err) {
			return err
		}
	}
	return err
}

func mapErr(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) && isDefinitiveTokenErr(re) {
		return fmt.Errorf("%w: %v", ErrAuth, err)
	}
	var ge *googleapi.Error
	if errors.As(err, &ge) && ge.Code == 401 {
		return fmt.Errorf("%w: %v", ErrAuth, err)
	}
	return err
}

// isDefinitiveTokenErr reports whether a token endpoint failure means the user
// must sign in again. Anything else (503, 429, ...) is transient.
func isDefinitiveTokenErr(re *oauth2.RetrieveError) bool {
	switch re.ErrorCode {
	case "invalid_grant", "invalid_client", "unauthorized_client":
		return true
	}
	return re.Response != nil && (re.Response.StatusCode == 400 || re.Response.StatusCode == 401)
}

func retryable(err error) bool {
	if errors.Is(err, ErrAuth) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		return re.Response != nil && (re.Response.StatusCode == 429 || re.Response.StatusCode >= 500)
	}
	var ge *googleapi.Error
	if errors.As(err, &ge) {
		if ge.Code == 429 || ge.Code >= 500 {
			return true
		}
		if ge.Code == 403 {
			for _, e := range ge.Errors {
				if e.Reason == "rateLimitExceeded" || e.Reason == "userRateLimitExceeded" {
					return true
				}
			}
		}
		return false
	}
	var ue *url.Error
	return errors.As(err, &ue)
}
