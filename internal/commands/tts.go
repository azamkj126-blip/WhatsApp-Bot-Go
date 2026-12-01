package commands

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

var ttsHTTP = &http.Client{Timeout: 15 * time.Second}

func detectTTSLanguage(text string) string {
	for _, r := range text {
		if unicode.Is(unicode.Arabic, r) {
			return "ar"
		}
	}
	return "en"
}

func splitTTSChunks(text string, maxRunes int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	words := strings.Fields(text)
	var chunks []string
	var cur strings.Builder
	curLen := 0

	for _, w := range words {
		wLen := len([]rune(w))
		if curLen > 0 && curLen+1+wLen > maxRunes {
			chunks = append(chunks, cur.String())
			cur.Reset()
			curLen = 0
		}
		if curLen > 0 {
			cur.WriteByte(' ')
			curLen++
		}
		cur.WriteString(w)
		curLen += wLen
	}
	if cur.Len() > 0 {
		chunks = append(chunks, cur.String())
	}
	return chunks
}

func fetchGoogleTTSChunk(chunk, lang string) ([]byte, error) {
	ttsURL := fmt.Sprintf("https://translate.google.com/translate_tts?ie=UTF-8&client=tw-ob&tl=%s&q=%s",
		url.QueryEscape(lang),
		url.QueryEscape(chunk),
	)
	req, err := http.NewRequest("GET", ttsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")

	resp, err := ttsHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("tts status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
}

// HandleTextToVoice converts text (inline or quoted) into a WhatsApp Voice Note (PTT).
func HandleTextToVoice(ctx *BotContext) {
	text := strings.TrimSpace(ctx.Text)
	arg := ""
	if strings.HasPrefix(strings.ToLower(text), ".فويس") {
		arg = strings.TrimSpace(text[len(".فويس"):])
	}

	lang := ""
	// Support optional language prefix: ".فويس en Hello" or ".فويس عربي مرحبا"
	if fields := strings.Fields(arg); len(fields) > 1 {
		switch strings.ToLower(fields[0]) {
		case "en", "eng", "انجليزي", "إنجليزي":
			lang = "en"
			arg = strings.TrimSpace(strings.TrimPrefix(arg, fields[0]))
		case "ar", "عربي":
			lang = "ar"
			arg = strings.TrimSpace(strings.TrimPrefix(arg, fields[0]))
		case "fr", "فرنسي":
			lang = "fr"
			arg = strings.TrimSpace(strings.TrimPrefix(arg, fields[0]))
		case "ja", "ياباني":
			lang = "ja"
			arg = strings.TrimSpace(strings.TrimPrefix(arg, fields[0]))
		}
	}

	if arg == "" {
		uMsg := UnwrapMessage(ctx.Event.Message)
		if uMsg != nil && uMsg.GetExtendedTextMessage() != nil && uMsg.GetExtendedTextMessage().GetContextInfo() != nil {
			quoted := UnwrapMessage(uMsg.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage())
			if quoted != nil {
				if quoted.GetConversation() != "" {
					arg = quoted.GetConversation()
				} else if quoted.GetExtendedTextMessage() != nil {
					arg = quoted.GetExtendedTextMessage().GetText()
				} else if quoted.GetImageMessage() != nil {
					arg = quoted.GetImageMessage().GetCaption()
				}
			}
		}
		arg = strings.TrimSpace(arg)
	}

	if arg == "" {
		sendMessage(ctx, "اكتب النص بعد `.فويس` أو رد على رسالة نصية بـ `.فويس`\nمثال: `.فويس السلام عليكم`")
		return
	}

	if len([]rune(arg)) > 1000 {
		arg = string([]rune(arg)[:1000])
	}
	if lang == "" {
		lang = detectTTSLanguage(arg)
	}

	go func() {
		chunks := splitTTSChunks(arg, 185)
		var combinedMP3 bytes.Buffer
		for _, ch := range chunks {
			mp3Data, err := fetchGoogleTTSChunk(ch, lang)
			if err != nil || len(mp3Data) == 0 {
				sendMessage(ctx, "تعذر تحويل النص إلى صوت حالياً.")
				return
			}
			combinedMP3.Write(mp3Data)
		}

		tmpID := strconv.FormatInt(time.Now().UnixNano(), 10)
		inPath := "/tmp/tts_" + tmpID + ".mp3"
		outPath := "/tmp/tts_" + tmpID + ".ogg"
		defer os.Remove(inPath)
		defer os.Remove(outPath)

		if err := os.WriteFile(inPath, combinedMP3.Bytes(), 0644); err != nil {
			sendMessage(ctx, "فشل تجهيز الملف الصوتي.")
			return
		}

		ff := ffmpegBin()
		if err := exec.Command(ff, "-y", "-i", inPath, "-c:a", "libopus", "-b:a", "32k", "-vbr", "on", "-ar", "48000", "-ac", "1", outPath).Run(); err != nil {
			sendMessage(ctx, "فشل تحويل الصوت لصيغة واتساب.")
			return
		}

		oggBytes, err := os.ReadFile(outPath)
		if err != nil || len(oggBytes) == 0 {
			sendMessage(ctx, "فشل قراءة البصمة الصوتية.")
			return
		}

		_, _, durSec := probeVideoMeta(outPath)
		if durSec == 0 {
			// Fallback duration probe for audio-only ogg
			fp := ffprobeBin()
			if out, err := exec.Command(fp, "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", outPath).Output(); err == nil {
				if f, pErr := strconv.ParseFloat(strings.TrimSpace(string(out)), 64); pErr == nil && f > 0 {
					durSec = uint32(f + 0.5)
				}
			}
		}
		if durSec == 0 {
			durSec = 1
		}

		up, err := ctx.Client.Upload(context.Background(), oggBytes, whatsmeow.MediaAudio)
		if err != nil {
			sendMessage(ctx, "فشل رفع البصمة للواتساب.")
			return
		}

		audMsg := &waProto.AudioMessage{
			URL:           proto.String(up.URL),
			DirectPath:    proto.String(up.DirectPath),
			MediaKey:      up.MediaKey,
			Mimetype:      proto.String("audio/ogg; codecs=opus"),
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(oggBytes))),
			PTT:           proto.Bool(true),
			Seconds:       proto.Uint32(durSec),
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(ctx.Event.Info.ID),
				Participant:   proto.String(ctx.Event.Info.Sender.String()),
				QuotedMessage: ctx.Event.Message,
			},
		}

		ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
			AudioMessage: audMsg,
		})
	}()
}
