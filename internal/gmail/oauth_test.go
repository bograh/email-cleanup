package gmail

import (
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

type seqSource struct {
	toks []*oauth2.Token
	i    int
}

func (s *seqSource) Token() (*oauth2.Token, error) {
	t := s.toks[s.i]
	if s.i < len(s.toks)-1 {
		s.i++
	}
	return t, nil
}

func TestPersistingSourceSavesOnlyNewTokens(t *testing.T) {
	a := &oauth2.Token{AccessToken: "a"}
	b := &oauth2.Token{AccessToken: "b"}
	var saved []string
	p := &persistingSource{
		base: &seqSource{toks: []*oauth2.Token{a, a, b, b}},
		save: func(t *oauth2.Token) { saved = append(saved, t.AccessToken) },
		last: "a",
	}
	for i := 0; i < 4; i++ {
		if _, err := p.Token(); err != nil {
			t.Fatal(err)
		}
	}
	if len(saved) != 1 || saved[0] != "b" {
		t.Fatalf("saved = %v", saved)
	}
}

func TestAuthURLRequestsOfflineConsent(t *testing.T) {
	cfg := OAuthConfig("cid", "secret", "http://127.0.0.1:8080/auth/callback")
	u := AuthURL(cfg, "xyz")
	for _, want := range []string{"access_type=offline", "prompt=consent", "state=xyz", "gmail.modify", "gmail.settings.basic", "gmail.send"} {
		if !strings.Contains(u, want) {
			t.Errorf("auth URL %q missing %q", u, want)
		}
	}
}
