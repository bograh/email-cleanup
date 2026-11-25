package gmail

import (
	"sync"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	gmailapi "google.golang.org/api/gmail/v1"
)

var Scopes = []string{gmailapi.GmailModifyScope, gmailapi.GmailSettingsBasicScope, gmailapi.GmailSendScope}

func OAuthConfig(clientID, clientSecret, redirectURL string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		Scopes:       Scopes,
		Endpoint:     google.Endpoint,
	}
}

// AuthURL asks for offline access and forces consent so Google returns a refresh token.
func AuthURL(cfg *oauth2.Config, state string) string {
	return cfg.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.ApprovalForce)
}

// persistingSource calls save whenever the underlying source yields a new access token.
type persistingSource struct {
	base oauth2.TokenSource
	save func(*oauth2.Token)
	mu   sync.Mutex
	last string
}

func (p *persistingSource) Token() (*oauth2.Token, error) {
	t, err := p.base.Token()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	changed := t.AccessToken != p.last
	if changed {
		p.last = t.AccessToken
	}
	p.mu.Unlock()
	if changed && p.save != nil {
		p.save(t)
	}
	return t, nil
}
