package telegram

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func containsEmoji(s string) bool {
	for _, r := range s {
		if (r >= 0x1F300 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) {
			return true
		}
	}
	return false
}

func TestMenus_ZeroEmojis(t *testing.T) {
	texts := []string{
		mainMenuText(),
		categoryMenuText("1"),
		categoryMenuText("2"),
		categoryMenuText("3"),
		categoryMenuText("4"),
		categoryMenuText("5"),
		categoryMenuText("6"),
		categoryMenuText("7"),
	}
	for i, txt := range texts {
		if containsEmoji(txt) {
			t.Errorf("menu text %d contains emoji: %s", i, txt)
		}
		if strings.TrimSpace(txt) == "" {
			t.Errorf("menu text %d is empty", i)
		}
		if strings.Contains(txt, ".سيرة") {
			t.Errorf("menu text %d should not contain .سيرة", i)
		}
		if strings.Contains(txt, ".طرد") || strings.Contains(txt, ".ميوت") || strings.Contains(txt, ".حذف") {
			t.Errorf("menu text %d should not display hidden admin commands", i)
		}
	}

	markups := []*InlineKeyboardMarkup{
		mainMenuKeyboard(),
		categoryMenuKeyboard("5"),
		categoryMenuKeyboard("6"),
		backToMenuKeyboard(),
		pinTypeKeyboard("abc"),
		pinMatchPeopleKeyboard("abc"),
		akiQuestionKeyboard(false),
		akiQuestionKeyboard(true),
		xoModeKeyboard(),
		chessModeKeyboard(),
		onlineRoomMenuKeyboard("chess"),
		onlineRoomMenuKeyboard("xo"),
		quranJuzKeyboard(1),
		quranJuzKeyboard(2),
	}
	if !strings.Contains(categoryMenuText("5"), "شطرنج") || !strings.Contains(categoryMenuText("5"), "X") {
		t.Errorf("categoryMenuText(5) should mention Chess and X-O: %s", categoryMenuText("5"))
	}
	for i, mk := range markups {
		for _, row := range mk.InlineKeyboard {
			for _, btn := range row {
				if containsEmoji(btn.Text) {
					t.Errorf("markup %d button %q contains emoji", i, btn.Text)
				}
			}
		}
	}
}

func TestNormalizeTelegramCommand(t *testing.T) {
	cases := []struct {
		in      string
		wantCmd string
		wantArg string
	}{
		{"/start", "/start", ""},
		{"/pin@BaymaxBot anime 4", "/pin", "anime 4"},
		{".فك اختصار https://bit.ly/x", ".فك اختصار", "https://bit.ly/x"},
		{".بينتريست gojo 3", ".بينتريست", "gojo 3"},
	}
	for _, tc := range cases {
		cmd, arg := normalizeTelegramCommand(tc.in)
		if cmd != tc.wantCmd || arg != tc.wantArg {
			t.Errorf("normalizeTelegramCommand(%q) = (%q, %q), want (%q, %q)", tc.in, cmd, arg, tc.wantCmd, tc.wantArg)
		}
	}
}

func TestParseQueryAndTrailCount(t *testing.T) {
	q, c := parseQueryAndTrailCount("anime 6", 4, 12)
	if q != "anime" || c != 6 {
		t.Errorf("got (%q, %d), want (anime, 6)", q, c)
	}
	q, c = parseQueryAndTrailCount("gojo 50", 4, 12)
	if q != "gojo" || c != 12 {
		t.Errorf("got (%q, %d), want (gojo, 12)", q, c)
	}
	q, c = parseQueryAndTrailCount("solo", 4, 12)
	if q != "solo" || c != 4 {
		t.Errorf("got (%q, %d), want (solo, 4)", q, c)
	}
}

type rewriteTransport struct {
	base string
	rt   http.RoundTripper
}

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.URL.Scheme = "http"
	cloned.URL.Host = strings.TrimPrefix(r.base, "http://")
	return r.rt.RoundTrip(cloned)
}

func TestHandleUpdate_StartMenu(t *testing.T) {
	var sentMethod string
	var payload map[string]interface{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sentMethod = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	defer srv.Close()

	bot := NewBot("123:test")
	bot.Client.HTTP = &http.Client{Transport: rewriteTransport{base: srv.URL, rt: srv.Client().Transport}}

	bot.HandleUpdate(&Update{
		Message: &Message{
			MessageID: 42,
			Chat:      Chat{ID: 999},
			Text:      "/start",
		},
	})

	if !strings.HasSuffix(sentMethod, "/sendMessage") {
		t.Fatalf("expected sendMessage call, got %s", sentMethod)
	}
	if payload["parse_mode"] != "HTML" {
		t.Errorf("expected HTML parse_mode, got %v", payload["parse_mode"])
	}
	if payload["reply_markup"] == nil {
		t.Error("expected inline keyboard reply_markup")
	}
}

func TestDispatchUserbotCommand_ZeroEmojisAndPendingFlow(t *testing.T) {
	resp := DispatchUserbotCommand(DispatchRequest{Text: ".اوامر", ChatID: "100"})
	if !resp.Handled || len(resp.Items) != 1 {
		t.Fatalf("expected handled menu response, got %+v", resp)
	}
	if containsEmoji(resp.Items[0].Text) {
		t.Fatalf("userbot menu contains emoji: %s", resp.Items[0].Text)
	}

	respPin := DispatchUserbotCommand(DispatchRequest{Text: ".بينتريست anime 3", ChatID: "101"})
	if !respPin.Handled || !strings.Contains(respPin.Items[0].Text, "Matching Icons") {
		t.Fatalf("expected pin type menu, got %+v", respPin)
	}
	respMatchPrompt := DispatchUserbotCommand(DispatchRequest{Text: "4", ChatID: "101"})
	if !respMatchPrompt.Handled || !strings.Contains(respMatchPrompt.Items[0].Text, "من 2 إلى 5") {
		t.Fatalf("expected matching people prompt, got %+v", respMatchPrompt)
	}
}

func TestHandleInlineQuery_MenuAndPinterest(t *testing.T) {
	var sentMethod string
	var payload map[string]interface{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sentMethod = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()

	bot := NewBot("123:test")
	bot.Client.HTTP = &http.Client{Transport: rewriteTransport{base: srv.URL, rt: srv.Client().Transport}}

	bot.HandleUpdate(&Update{
		InlineQuery: &InlineQuery{
			ID:    "iq1",
			From:  User{ID: 777},
			Query: ".اوامر",
		},
	})
	if !strings.HasSuffix(sentMethod, "/answerInlineQuery") {
		t.Fatalf("expected answerInlineQuery, got %s", sentMethod)
	}
	results, _ := payload["results"].([]interface{})
	if len(results) == 0 {
		t.Fatal("expected inline results for .اوامر")
	}
	first := results[0].(map[string]interface{})
	if first["reply_markup"] == nil {
		t.Fatal("expected clickable inline keyboard in inline result")
	}

	bot.HandleUpdate(&Update{
		InlineQuery: &InlineQuery{
			ID:    "iq2",
			From:  User{ID: 777},
			Query: ".بينتريست anime 3",
		},
	})
	results2, _ := payload["results"].([]interface{})
	if len(results2) == 0 || results2[0].(map[string]interface{})["reply_markup"] == nil {
		t.Fatal("expected clickable pin keyboard in inline result")
	}
}
