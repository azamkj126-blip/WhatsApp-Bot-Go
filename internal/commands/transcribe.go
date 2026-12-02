package commands

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bregydoc/gtranslate"
	waProto "go.mau.fi/whatsmeow/binary/proto"
)

var (
	GroqAPIKey     = ""
	transcribeHTTP = &http.Client{Timeout: 35 * time.Second}
)

type sttCandidate struct {
	provider string
	apiKey   string
}

func resolveSTTCandidates() []sttCandidate {
	var out []sttCandidate
	if k := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")); k != "" {
		out = append(out, sttCandidate{provider: "gemini", apiKey: k})
	} else if k := strings.TrimSpace(os.Getenv("GOOGLE_API_KEY")); k != "" {
		out = append(out, sttCandidate{provider: "gemini", apiKey: k})
	}
	if k := strings.TrimSpace(os.Getenv("DEEPGRAM_API_KEY")); k != "" {
		out = append(out, sttCandidate{provider: "deepgram", apiKey: k})
	}
	if k := strings.TrimSpace(os.Getenv("GROQ_API_KEY")); k != "" {
		out = append(out, sttCandidate{provider: "groq", apiKey: k})
	} else if b, err := os.ReadFile("groq_key.txt"); err == nil {
		if k := strings.TrimSpace(string(b)); k != "" {
			out = append(out, sttCandidate{provider: "groq", apiKey: k})
		}
	} else if strings.TrimSpace(GroqAPIKey) != "" {
		out = append(out, sttCandidate{provider: "groq", apiKey: strings.TrimSpace(GroqAPIKey)})
	}
	if k := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); k != "" {
		out = append(out, sttCandidate{provider: "openai", apiKey: k})
	}
	return out
}

func resolveSTTConfig() (provider, apiKey string) {
	cands := resolveSTTCandidates()
	if len(cands) == 0 {
		return "", ""
	}
	return cands[0].provider, cands[0].apiKey
}

func convertToTranscribeMP3(raw []byte) ([]byte, string) {
	ff := ffmpegBin()
	cmd := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vn", "-ar", "16000", "-ac", "1", "-b:a", "48k", "-f", "mp3", "pipe:1")
	cmd.Stdin = bytes.NewReader(raw)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err == nil && out.Len() > 0 {
		return out.Bytes(), "audio.mp3"
	}
	return raw, "audio.ogg"
}

func extractQuotedAudioOrVideo(ctx *BotContext) ([]byte, bool) {
	uMsg := UnwrapMessage(ctx.Event.Message)
	if uMsg == nil {
		return nil, false
	}

	var candidate *waProto.Message
	if uMsg.GetAudioMessage() != nil || uMsg.GetVideoMessage() != nil {
		candidate = uMsg
	} else if ext := uMsg.GetExtendedTextMessage(); ext != nil && ext.GetContextInfo() != nil {
		candidate = UnwrapMessage(ext.GetContextInfo().GetQuotedMessage())
	}

	if candidate == nil {
		return nil, false
	}
	if aud := candidate.GetAudioMessage(); aud != nil {
		data, err := ctx.Client.Download(context.Background(), aud)
		return data, err == nil && len(data) > 0
	}
	if vid := candidate.GetVideoMessage(); vid != nil {
		data, err := ctx.Client.Download(context.Background(), vid)
		return data, err == nil && len(data) > 0
	}
	if doc := candidate.GetDocumentMessage(); doc != nil && (strings.HasPrefix(doc.GetMimetype(), "audio/") || strings.HasPrefix(doc.GetMimetype(), "video/")) {
		data, err := ctx.Client.Download(context.Background(), doc)
		return data, err == nil && len(data) > 0
	}
	return nil, false
}

func transcribeWithWhisperEndpoint(endpoint, apiKey, model string, audioData []byte, filename, targetLang string) (string, int, string, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return "", 0, "", err
	}
	_, _ = part.Write(audioData)

	_ = writer.WriteField("model", model)
	if targetLang == "ar" {
		_ = writer.WriteField("prompt", "هذا تسجيل صوتي عربي، يرجى كتابته بدقة وإملاء صحيح.")
	}
	if targetLang != "" {
		_ = writer.WriteField("language", targetLang)
	}
	_ = writer.Close()

	req, err := http.NewRequest("POST", endpoint, body)
	if err != nil {
		return "", 0, "", err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")

	resp, err := transcribeHTTP.Do(req)
	if err != nil {
		return "", 0, "", err
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", resp.StatusCode, string(respBody), fmt.Errorf("status %d", resp.StatusCode)
	}

	var result struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", resp.StatusCode, string(respBody), err
	}
	return strings.TrimSpace(result.Text), 200, "", nil
}

func transcribeWithDeepgram(apiKey string, audioData []byte, targetLang string) (string, int, string, error) {
	lang := targetLang
	if lang == "" {
		lang = "ar"
	}
	apiURL := fmt.Sprintf("https://api.deepgram.com/v1/listen?model=nova-2&smart_format=true&language=%s", lang)
	req, err := http.NewRequest("POST", apiURL, bytes.NewReader(audioData))
	if err != nil {
		return "", 0, "", err
	}
	req.Header.Set("Authorization", "Token "+apiKey)
	req.Header.Set("Content-Type", "audio/mp3")

	resp, err := transcribeHTTP.Do(req)
	if err != nil {
		return "", 0, "", err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", resp.StatusCode, string(raw), fmt.Errorf("status %d", resp.StatusCode)
	}

	var dg struct {
		Results struct {
			Channels []struct {
				Alternatives []struct {
					Transcript string `json:"transcript"`
				} `json:"alternatives"`
			} `json:"channels"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &dg); err != nil {
		return "", resp.StatusCode, string(raw), err
	}
	if len(dg.Results.Channels) > 0 && len(dg.Results.Channels[0].Alternatives) > 0 {
		return strings.TrimSpace(dg.Results.Channels[0].Alternatives[0].Transcript), 200, "", nil
	}
	return "", 200, "", nil
}

func transcribeWithGemini(apiKey string, audioData []byte, filename, targetLang string) (string, int, string, error) {
	mimeType := "audio/mp3"
	if strings.HasSuffix(strings.ToLower(filename), ".ogg") {
		mimeType = "audio/ogg"
	}

	prompt := "Transcribe this audio accurately in its original spoken language. Return only the transcription text without any commentary or introduction."
	if targetLang == "ar" {
		prompt = "أفرغ هذا المقطع الصوتي إلى نص عربي دقيق وواضح. أعد النص المفرغ فقط بدون أي مقدمات أو تعليقات."
	} else if targetLang != "" {
		prompt = fmt.Sprintf("Transcribe this audio accurately (expected language: %s). Return only the transcription text with no commentary.", targetLang)
	}

	payload := map[string]interface{}{
		"contents": []map[string]interface{}{
			{
				"parts": []map[string]interface{}{
					{"text": prompt},
					{
						"inline_data": map[string]string{
							"mime_type": mimeType,
							"data":      base64.StdEncoding.EncodeToString(audioData),
						},
					},
				},
			},
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", 0, "", err
	}

	var lastStatus int
	var lastErrBody string
	var lastErr error
	for _, model := range []string{"gemini-2.5-flash", "gemini-2.0-flash"} {
		apiURL := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", model, url.QueryEscape(apiKey))
		req, err := http.NewRequest("POST", apiURL, bytes.NewReader(bodyBytes))
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := transcribeHTTP.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != 200 {
			lastStatus = resp.StatusCode
			lastErrBody = string(raw)
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
			if resp.StatusCode == 400 || resp.StatusCode == 404 {
				continue
			}
			return "", resp.StatusCode, string(raw), lastErr
		}

		var gr struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal(raw, &gr); err != nil {
			return "", resp.StatusCode, string(raw), err
		}
		var sb strings.Builder
		if len(gr.Candidates) > 0 {
			for _, p := range gr.Candidates[0].Content.Parts {
				if strings.TrimSpace(p.Text) != "" {
					if sb.Len() > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString(strings.TrimSpace(p.Text))
				}
			}
		}
		return strings.TrimSpace(sb.String()), 200, "", nil
	}
	return "", lastStatus, lastErrBody, lastErr
}

func transcribeAudio(ctx *BotContext, targetLang string) {
	rawMedia, ok := extractQuotedAudioOrVideo(ctx)
	if !ok {
		sendMessage(ctx, "يرجى الرد (Reply) على بصمة صوتية أو فيديو واستخدام الأمر `.نص`")
		return
	}

	cands := resolveSTTCandidates()
	if len(cands) == 0 {
		sendMessage(ctx, "ميزة `.نص` تحتاج إضافة مفتاح `GEMINI_API_KEY` (مجاني من Google AI Studio) أو `DEEPGRAM_API_KEY` / `GROQ_API_KEY` في متغيرات Render (Environment Variables).")
		return
	}

	go func() {
		audioData, filename := convertToTranscribeMP3(rawMedia)

		var finalText string
		var statusCode int
		var errBody string
		var err error

		for _, c := range cands {
			switch c.provider {
			case "gemini":
				finalText, statusCode, errBody, err = transcribeWithGemini(c.apiKey, audioData, filename, targetLang)
			case "deepgram":
				finalText, statusCode, errBody, err = transcribeWithDeepgram(c.apiKey, audioData, targetLang)
			case "groq":
				finalText, statusCode, errBody, err = transcribeWithWhisperEndpoint("https://api.groq.com/openai/v1/audio/transcriptions", c.apiKey, "whisper-large-v3-turbo", audioData, filename, targetLang)
				if err != nil && statusCode == 400 {
					finalText, statusCode, errBody, err = transcribeWithWhisperEndpoint("https://api.groq.com/openai/v1/audio/transcriptions", c.apiKey, "whisper-large-v3", audioData, filename, targetLang)
				}
			case "openai":
				finalText, statusCode, errBody, err = transcribeWithWhisperEndpoint("https://api.openai.com/v1/audio/transcriptions", c.apiKey, "whisper-1", audioData, filename, targetLang)
			}
			if err == nil && strings.TrimSpace(finalText) != "" {
				break
			}
		}

		if err != nil {
			if statusCode == 401 || statusCode == 403 {
				sendMessage(ctx, "مفتاح التفريغ الصوتي مرفوض أو محجوب من المزود. أضف `GEMINI_API_KEY` (من Google AI Studio) في إعدادات Render.")
				return
			}
			if len(errBody) > 180 {
				errBody = errBody[:180]
			}
			sendMessage(ctx, fmt.Sprintf("فشل التحويل (كود %d): %s", statusCode, errBody))
			return
		}

		if strings.HasPrefix(strings.TrimSpace(ctx.Text), ".دبلج") && finalText != "" {
			translated, tErr := gtranslate.TranslateWithParams(finalText, gtranslate.TranslationParams{
				From: "auto",
				To:   "ar",
			})
			if tErr == nil && strings.TrimSpace(translated) != "" {
				finalText = translated
			}
		}

		if finalText == "" {
			sendMessage(ctx, "لم يتمكن النظام من فهم أي كلمات في المقطع.")
			return
		}
		sendMessage(ctx, finalText)
	}()
}
