package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type roundTripRewrite struct {
	targetURL string
	rt        http.RoundTripper
}

func (r roundTripRewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.URL.Scheme = "http"
	cloned.URL.Host = strings.TrimPrefix(r.targetURL, "http://")
	return r.rt.RoundTrip(cloned)
}

func TestResolveSTTCandidates_Priority(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "gem-key")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("DEEPGRAM_API_KEY", "dg-key")
	t.Setenv("GROQ_API_KEY", "groq-key")
	t.Setenv("OPENAI_API_KEY", "oa-key")

	cands := resolveSTTCandidates()
	if len(cands) != 4 {
		t.Fatalf("expected 4 STT candidates, got %d: %+v", len(cands), cands)
	}
	if cands[0].provider != "gemini" || cands[1].provider != "deepgram" || cands[2].provider != "groq" || cands[3].provider != "openai" {
		t.Fatalf("unexpected priority order: %+v", cands)
	}
}

func TestTranscribeWithGemini_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("invalid json payload: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"السلام عليكم"}]}}]}`))
	}))
	defer srv.Close()

	origClient := transcribeHTTP
	transcribeHTTP = &http.Client{
		Transport: roundTripRewrite{targetURL: srv.URL, rt: srv.Client().Transport},
	}
	defer func() { transcribeHTTP = origClient }()

	text, code, _, err := transcribeWithGemini("test-key", []byte("fake-mp3"), "audio.mp3", "ar")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if code != 200 || text != "السلام عليكم" {
		t.Fatalf("got (%d, %q), want (200, السلام عليكم)", code, text)
	}
}
