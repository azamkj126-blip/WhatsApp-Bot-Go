package commands

import (
	"strings"
	"testing"
)

func TestFormatUnshortenReport(t *testing.T) {
	rep := linkInspection{
		OriginalURL: "https://bit.ly/demo",
		FinalURL:    "https://example.com/landing",
		PageTitle:   "Example Landing",
		Hops: []string{
			"https://bit.ly/demo",
			"https://example.com/landing",
		},
	}
	out := formatUnshortenReport(rep)
	if !strings.Contains(out, "https://bit.ly/demo") || !strings.Contains(out, "https://example.com/landing") {
		t.Fatalf("expected original and final URL in report: %s", out)
	}
	if !strings.Contains(out, "Example Landing") {
		t.Fatalf("expected page title in report: %s", out)
	}
	if !strings.Contains(out, "التحويلات (1)") {
		t.Fatalf("expected redirect hop count in report: %s", out)
	}
}

func TestShortenURLValidation_RejectsPrivateHost(t *testing.T) {
	if _, err := shortenURLWithProviders("http://127.0.0.1:8080/admin"); err == nil {
		t.Fatal("expected loopback IP to be rejected")
	}
	if _, err := shortenURLWithProviders("http://localhost/secret"); err == nil {
		t.Fatal("expected localhost to be rejected")
	}
}

func TestSaveTikMediaURLExtraction(t *testing.T) {
	sampleHTML := `
<div class="dl-action">
  <a href="https://dl.snapcdn.app/get?token=vid123" class="tik-button-dl">Download MP4</a>
  <a href="https://dl.snapcdn.app/get?token=vidhd" class="tik-button-dl">Download MP4 HD</a>
  <a href="https://dl.snapcdn.app/get?token=aud123" class="tik-button-dl">Download MP3</a>
</div>`
	if got := extractSaveTikMediaURL(sampleHTML, false); got != "https://dl.snapcdn.app/get?token=vid123" {
		t.Errorf("video URL = %q, want vid123", got)
	}
	if got := extractSaveTikMediaURL(sampleHTML, true); got != "https://dl.snapcdn.app/get?token=aud123" {
		t.Errorf("audio URL = %q, want aud123", got)
	}
}

func TestPlatformURLDetectors(t *testing.T) {
	if !isTikTokURL("https://vt.tiktok.com/ZS123/") || !isTikTokURL("https://www.tiktok.com/@user/video/123") {
		t.Error("expected TikTok URLs to match")
	}
	if isTikTokURL("https://youtube.com/watch?v=123") {
		t.Error("did not expect YouTube URL to match TikTok")
	}
	if !isInstagramURL("https://www.instagram.com/reel/abc/") || !isInstagramURL("https://instagr.am/p/xyz") {
		t.Error("expected Instagram URLs to match")
	}
}
