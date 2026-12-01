package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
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

func resolveSTTConfig() (provider, apiKey string) {
	if k := strings.TrimSpace(os.Getenv("GROQ_API_KEY")); k != "" {
		return "groq", k
	}
	if b, err := os.ReadFile("groq_key.txt"); err == nil {
		if k := strings.TrimSpace(string(b)); k != "" {
			return "groq", k
		}
	}
	if strings.TrimSpace(GroqAPIKey) != "" {
		return "groq", strings.TrimSpace(GroqAPIKey)
	}
	if k := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); k != "" {
		return "openai", k
	}
	if k := strings.TrimSpace(os.Getenv("DEEPGRAM_API_KEY")); k != "" {
		return "deepgram", k
	}
	return "", ""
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

func transcribeAudio(ctx *BotContext, targetLang string) {
	rawMedia, ok := extractQuotedAudioOrVideo(ctx)
	if !ok {
		sendMessage(ctx, "يرجى الرد (Reply) على بصمة صوتية أو فيديو واستخدام الأمر `.نص`")
		return
	}

	provider, apiKey := resolveSTTConfig()
	if provider == "" || apiKey == "" {
		sendMessage(ctx, "ميزة `.نص` تحتاج مفتاح `GROQ_API_KEY` (أو `DEEPGRAM_API_KEY` / `OPENAI_API_KEY`) في متغيرات السيرفر (Environment Variables) لأن المفتاح القديم انتهت صلاحيته.")
		return
	}

	go func() {
		audioData, filename := convertToTranscribeMP3(rawMedia)

		var finalText string
		var statusCode int
		var errBody string
		var err error

		switch provider {
		case "groq":
			finalText, statusCode, errBody, err = transcribeWithWhisperEndpoint("https://api.groq.com/openai/v1/audio/transcriptions", apiKey, "whisper-large-v3-turbo", audioData, filename, targetLang)
			if err != nil && statusCode == 400 {
				finalText, statusCode, errBody, err = transcribeWithWhisperEndpoint("https://api.groq.com/openai/v1/audio/transcriptions", apiKey, "whisper-large-v3", audioData, filename, targetLang)
			}
		case "openai":
			finalText, statusCode, errBody, err = transcribeWithWhisperEndpoint("https://api.openai.com/v1/audio/transcriptions", apiKey, "whisper-1", audioData, filename, targetLang)
		case "deepgram":
			finalText, statusCode, errBody, err = transcribeWithDeepgram(apiKey, audioData, targetLang)
		}

		if err != nil {
			if statusCode == 401 || statusCode == 403 {
				sendMessage(ctx, "مفتاح التفريغ الصوتي (`GROQ_API_KEY`) منتهي أو مرفوض من السيرفر. حدث `GROQ_API_KEY` في إعدادات Render.")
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
