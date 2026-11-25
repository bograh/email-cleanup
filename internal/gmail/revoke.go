package gmail

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// RevokeURL is Google's OAuth token revocation endpoint (a var for tests).
var RevokeURL = "https://oauth2.googleapis.com/revoke"

// RevokeToken asks Google to revoke the app's grant, which also removes it from
// the user's Google Account "Third-party apps" list. Revoking the refresh token
// (or the access token when there is none) invalidates the whole grant. A token
// Google already considers invalid counts as revoked.
func RevokeToken(ctx context.Context, tok *oauth2.Token) error {
	token := tok.RefreshToken
	if token == "" {
		token = tok.AccessToken
	}
	if token == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, RevokeURL,
		strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("gmail: revoke token: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	if resp.StatusCode == http.StatusBadRequest && strings.Contains(string(body), "invalid_token") {
		return nil
	}
	return fmt.Errorf("gmail: revoke token: Google returned %s", resp.Status)
}
