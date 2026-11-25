package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

var inputs = []SenderInput{
	{Email: "news@shop.com", Name: "Shop", Count: 12, HasUnsubscribe: true, Samples: []Sample{{Subject: "50% off", Snippet: "Sale"}}},
	{Email: "friend@mail.com", Name: "Friend", Count: 1},
}

func TestParseVerdictsNormalizes(t *testing.T) {
	content := `{"senders":[
		{"email":"NEWS@shop.com","category":"promotions","summary":"Sales","recommendation":"UNSUBSCRIBE","confidence":1.7},
		{"email":"friend@mail.com","category":"Pets","summary":"Hi","recommendation":"delete","confidence":"0.4"},
		{"email":"stranger@x.com","category":"Work","summary":"?","recommendation":"keep","confidence":0.5}
	]}`
	got, err := ParseVerdicts(content, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got[0] != (Verdict{Email: "news@shop.com", Category: "Promotions", Summary: "Sales", Recommendation: "unsubscribe", Confidence: 1}) {
		t.Fatalf("first = %+v", got[0])
	}
	if got[1].Category != "Other" || got[1].Recommendation != "keep" || got[1].Confidence != 0.4 {
		t.Fatalf("second = %+v", got[1])
	}
}

func TestParseVerdictsNaNConfidence(t *testing.T) {
	got, err := ParseVerdicts(`{"senders":[{"email":"news@shop.com","category":"Promotions","summary":"x","recommendation":"keep","confidence":"NaN"}]}`, inputs)
	if err != nil || len(got) != 1 || got[0].Confidence != 0 {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func TestParseVerdictsCodeFenceAndLongSummary(t *testing.T) {
	fence := strings.Repeat("`", 3)
	long := strings.Repeat("x", 300)
	content := fence + "json\n" + `{"senders":[{"email":"news@shop.com","category":"Newsletters","summary":"` + long + `","recommendation":"keep","confidence":0.5}]}` + "\n" + fence
	got, err := ParseVerdicts(content, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len([]rune(got[0].Summary)) != 200 {
		t.Fatalf("got %+v", got)
	}
}

func TestParseVerdictsMalformed(t *testing.T) {
	if _, err := ParseVerdicts("not json", inputs); err == nil {
		t.Fatal("expected error")
	}
}

func TestClassifySendsSendersAndRetriesMalformedOnce(t *testing.T) {
	var calls atomic.Int32
	var userMsg string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []ChatMessage `json:"messages"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &req)
		userMsg = req.Messages[len(req.Messages)-1].Content
		if calls.Add(1) == 1 {
			io.WriteString(w, chatReply("oops"))
			return
		}
		io.WriteString(w, chatReply(`{"senders":[{"email":"news@shop.com","category":"Promotions","summary":"Sales","recommendation":"unsubscribe","confidence":0.9}]}`))
	}))
	defer srv.Close()

	got, err := testClient(srv.URL).Classify(context.Background(), inputs)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || len(got) != 1 || got[0].Email != "news@shop.com" {
		t.Fatalf("calls %d got %+v", calls.Load(), got)
	}
	if !strings.Contains(userMsg, `"news@shop.com"`) || !strings.Contains(userMsg, `"has_unsubscribe":true`) {
		t.Fatalf("user message = %s", userMsg)
	}
}

func TestClassifyFailsAfterTwoMalformed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, chatReply("still not json"))
	}))
	defer srv.Close()
	if _, err := testClient(srv.URL).Classify(context.Background(), inputs); err == nil {
		t.Fatal("expected error")
	}
}

func TestFallback(t *testing.T) {
	f := Fallback("a@b.com")
	if f.Category != "Other" || f.Recommendation != "keep" || f.Confidence != 0 || f.Summary != "Could not analyze" {
		t.Fatalf("fallback = %+v", f)
	}
}
