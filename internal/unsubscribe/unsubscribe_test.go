package unsubscribe

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	cases := []struct {
		name, header, post string
		want               Options
	}{
		{"both bracketed", "<mailto:u@list.com?subject=stop>, <https://list.com/u?id=1>", "List-Unsubscribe=One-Click",
			Options{HTTPS: []string{"https://list.com/u?id=1"}, Mailto: []string{"mailto:u@list.com?subject=stop"}, OneClick: true}},
		{"http ignored", "<http://insecure.com/u>, <https://ok.com/u>", "",
			Options{HTTPS: []string{"https://ok.com/u"}}},
		{"unbracketed", "mailto:u@list.com", "",
			Options{Mailto: []string{"mailto:u@list.com"}}},
		{"empty", "", "", Options{}},
		{"one-click spacing", "<https://a.com/u>", "List-Unsubscribe = One-Click",
			Options{HTTPS: []string{"https://a.com/u"}, OneClick: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Parse(c.header, c.post); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v want %+v", got, c.want)
			}
		})
	}
}

func TestParseMailto(t *testing.T) {
	to, subj, body, err := ParseMailto("mailto:u@list.com?Subject=Remove%20me&body=bye")
	if err != nil || to != "u@list.com" || subj != "Remove me" || body != "bye" {
		t.Fatalf("got %q %q %q %v", to, subj, body, err)
	}
	to, subj, body, err = ParseMailto("mailto:u@list.com")
	if err != nil || to != "u@list.com" || subj != "unsubscribe" || body != "unsubscribe" {
		t.Fatalf("defaults: %q %q %q %v", to, subj, body, err)
	}
	if _, _, _, err := ParseMailto("https://x.com"); err == nil {
		t.Fatal("expected error for non-mailto")
	}
}

type fakeMail struct {
	to, subject, body string
	calls             int
}

func (f *fakeMail) SendMail(_ context.Context, to, subject, body string) error {
	f.calls++
	f.to, f.subject, f.body = to, subject, body
	return nil
}

func TestDoOneClick(t *testing.T) {
	var gotBody, gotType string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody, gotType = string(b), r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	mail := &fakeMail{}
	u := New(mail)
	u.HTTP = srv.Client()

	res, err := u.Do(context.Background(), Options{HTTPS: []string{srv.URL + "/u"}, Mailto: []string{"mailto:x@y.com"}, OneClick: true})
	if err != nil || !res.Done || res.Method != MethodOneClick {
		t.Fatalf("res %+v err %v", res, err)
	}
	if gotBody != "List-Unsubscribe=One-Click" || gotType != "application/x-www-form-urlencoded" {
		t.Fatalf("body %q type %q", gotBody, gotType)
	}
	if mail.calls != 0 {
		t.Fatal("mailto should not be used when one-click succeeds")
	}
}

func TestDoOneClickErrorStatus(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	u := New(nil)
	u.HTTP = srv.Client()
	if _, err := u.Do(context.Background(), Options{HTTPS: []string{srv.URL}, OneClick: true}); err == nil {
		t.Fatal("expected error")
	}
}

func TestDoMailto(t *testing.T) {
	mail := &fakeMail{}
	res, err := New(mail).Do(context.Background(), Options{HTTPS: []string{"https://a.com/u"}, Mailto: []string{"mailto:u@list.com?subject=stop"}})
	if err != nil || !res.Done || res.Method != MethodMailto {
		t.Fatalf("res %+v err %v", res, err)
	}
	if mail.to != "u@list.com" || mail.subject != "stop" || mail.body != "unsubscribe" {
		t.Fatalf("mail %+v", mail)
	}
}

func TestDoManualAndNone(t *testing.T) {
	res, err := New(nil).Do(context.Background(), Options{HTTPS: []string{"https://a.com/u"}})
	if err != nil || res.Done || res.Method != MethodManual || res.Link != "https://a.com/u" {
		t.Fatalf("manual: %+v %v", res, err)
	}
	res, err = New(nil).Do(context.Background(), Options{})
	if err != nil || res.Method != MethodNone {
		t.Fatalf("none: %+v %v", res, err)
	}
}
