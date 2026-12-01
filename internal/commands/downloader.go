package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

type DownloaderSession struct {
	URL string
}

var downloadSessions = make(map[string]*DownloaderSession)

func ytDlpBin() string {
	if _, err := os.Stat("./yt-dlp"); err == nil {
		return "./yt-dlp"
	}
	return "yt-dlp"
}

func ffmpegBin() string {
	if _, err := os.Stat("./ffmpeg"); err == nil {
		return "./ffmpeg"
	}
	return "ffmpeg"
}

func ffprobeBin() string {
	if _, err := os.Stat("./ffprobe"); err == nil {
		return "./ffprobe"
	}
	return "ffprobe"
}

func appendCookiesIfPresent(args []string) []string {
	if info, err := os.Stat("cookies.txt"); err == nil && info.Size() > 10 {
		return append([]string{"--cookies", "cookies.txt"}, args...)
	}
	return args
}

func isHTTPURL(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func extractJSONLine(out []byte) string {
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
			return trimmed
		}
	}
	return ""
}

func HandleDownloadCommand(ctx *BotContext) bool {
	text := strings.TrimSpace(ctx.Text)

	if text == ".اغنية" || text == ".أغنية" || strings.HasPrefix(text, ".اغنية ") || strings.HasPrefix(text, ".أغنية ") {
		parts := strings.SplitN(text, " ", 2)
		if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
			sendMessage(ctx, "يرجى كتابة اسم الأغنية للبحث عنها.\nمثال: .اغنية hello adele")
			return true
		}
		query := strings.TrimSpace(parts[1])
		target := query
		if !isHTTPURL(query) {
			target = "ytsearch1:" + query
		}
		sendMessage(ctx, "جاري البحث...")

		go func() {
			yt := ytDlpBin()
			baseArgs := []string{target, "--dump-json", "--no-warnings", "--no-playlist", "--no-check-certificate"}
			argsWithClient := appendCookiesIfPresent(append(append([]string{}, baseArgs...), "--extractor-args", "youtube:player_client=android,web"))
			out, errS := exec.Command(yt, argsWithClient...).CombinedOutput()
			jsonStr := extractJSONLine(out)

			// Fallback without custom player_client if search returned no JSON
			if jsonStr == "" || errS != nil {
				fallbackArgs := appendCookiesIfPresent(baseArgs)
				out2, err2 := exec.Command(yt, fallbackArgs...).CombinedOutput()
				if json2 := extractJSONLine(out2); json2 != "" {
					jsonStr = json2
					errS = err2
				}
			}

			if jsonStr == "" {
				errMsg := strings.TrimSpace(string(out))
				if len(errMsg) > 250 {
					errMsg = errMsg[:250]
				}
				if errMsg != "" {
					sendMessage(ctx, "لم يتم العثور على الأغنية أو تعذر جلبها:\n"+errMsg)
				} else {
					sendMessage(ctx, "لم يتم العثور على الأغنية.")
				}
				return
			}

			var video struct {
				Title      string `json:"title"`
				Channel    string `json:"uploader"`
				Views      int    `json:"view_count"`
				Thumbnail  string `json:"thumbnail"`
				WebpageURL string `json:"webpage_url"`
			}

			if err := json.Unmarshal([]byte(jsonStr), &video); err != nil {
				sendMessage(ctx, "فشل قراءة تفاصيل الأغنية.")
				return
			}

			caption := fmt.Sprintf("*%s*\n\nالقناة: %s\nالمشاهدات: %d", video.Title, video.Channel, video.Views)
			if video.Thumbnail != "" {
				if err := sendImageFromURL(ctx, video.Thumbnail, caption); err != nil {
					sendMessage(ctx, caption)
				}
			} else {
				sendMessage(ctx, caption)
			}

			dlURL := video.WebpageURL
			if dlURL == "" {
				dlURL = target
			}
			processDownload(ctx, dlURL, "audio")
		}()
		return true
	}

	if text == ".تحميل" || strings.HasPrefix(text, ".تحميل ") {
		parts := strings.SplitN(text, " ", 2)
		if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
			sendMessage(ctx, "يرجى كتابة اسم المقطع أو الرابط.\nمثال: .تحميل ملخص مباراة")
			return true
		}

		target := strings.TrimSpace(parts[1])
		if !isHTTPURL(target) {
			target = "ytsearch1:" + target
		}
		sendMessage(ctx, "جاري التنزيل...")
		go processDownload(ctx, target, "video")
		return true
	}

	return false
}

func runYtDlp(args []string) ([]byte, error) {
	yt := ytDlpBin()
	withClient := appendCookiesIfPresent(append([]string{"--extractor-args", "youtube:player_client=android,web"}, args...))
	out, err := exec.Command(yt, withClient...).CombinedOutput()
	if err == nil {
		return out, nil
	}
	// Fallback without android,web client (e.g. for TikTok/IG/X or if YouTube client arg fails)
	plain := appendCookiesIfPresent(args)
	out2, err2 := exec.Command(yt, plain...).CombinedOutput()
	if err2 == nil {
		return out2, nil
	}
	return out, err
}

func ensureWhatsAppMP4(rawPath string, finalPath string) (string, error) {
	ff := ffmpegBin()
	fp := ffprobeBin()

	vOut, _ := exec.Command(fp, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=codec_name,pix_fmt", "-of", "csv=p=0", rawPath).Output()
	aOut, _ := exec.Command(fp, "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=codec_name", "-of", "csv=p=0", rawPath).Output()

	vInfo := strings.ToLower(strings.TrimSpace(string(vOut)))
	aInfo := strings.ToLower(strings.TrimSpace(string(aOut)))

	isCompatVideo := strings.Contains(vInfo, "h264") && strings.Contains(vInfo, "yuv420p")
	isCompatAudio := aInfo == "" || strings.Contains(aInfo, "aac")

	if isCompatVideo && isCompatAudio {
		if err := exec.Command(ff, "-y", "-i", rawPath, "-c", "copy", "-movflags", "+faststart", finalPath).Run(); err == nil {
			if st, err := os.Stat(finalPath); err == nil && st.Size() > 0 {
				return finalPath, nil
			}
		}
		return rawPath, nil
	}

	// Re-encode to H.264 + AAC yuv420p for 100% WhatsApp Android/iOS compatibility
	cmd := exec.Command(ff, "-y", "-i", rawPath, "-threads", "2", "-c:v", "libx264", "-preset", "veryfast", "-crf", "24", "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", finalPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%v: %s", err, string(out))
	}
	return finalPath, nil
}

func processDownload(ctx *BotContext, url string, mode string) {
	tmpFile := "/tmp/dl_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	defer func() {
		for _, ext := range []string{".mp4", "_wa.mp4", ".mp3", ".webm", ".m4a", ".mkv"} {
			os.Remove(tmpFile + ext)
		}
	}()

	ff := ffmpegBin()
	var out []byte
	var err error
	var finalFile string

	if mode == "video" {
		rawFile := tmpFile + ".mp4"
		waFile := tmpFile + "_wa.mp4"
		args := []string{
			"--ffmpeg-location", ff,
			"-N", "4",
			"--no-warnings",
			"--no-playlist",
			"--no-check-certificate",
			"-f", "bestvideo[vcodec^=avc1][height<=720]+bestaudio[acodec^=mp4a]/best[vcodec^=avc1][height<=720]/bestvideo[height<=720]+bestaudio/best[height<=720]/best",
			"--merge-output-format", "mp4",
			url,
			"-o", rawFile,
		}
		out, err = runYtDlp(args)
		if err == nil {
			converted, convErr := ensureWhatsAppMP4(rawFile, waFile)
			if convErr != nil {
				sendMessage(ctx, "حدث خطأ أثناء تحويل الفيديو لتنسيق الواتساب.")
				return
			}
			finalFile = converted
		}
	} else {
		finalFile = tmpFile + ".mp3"
		args := []string{
			"--ffmpeg-location", ff,
			"-N", "4",
			"--no-warnings",
			"--no-playlist",
			"--no-check-certificate",
			"-f", "bestaudio/best",
			"-x",
			"--audio-format", "mp3",
			url,
			"-o", finalFile,
		}
		out, err = runYtDlp(args)
	}

	if err != nil {
		if strings.Contains(string(out), "Unsupported URL") {
			sendMessage(ctx, "الرابط غير مدعوم أو غير صحيح.")
		} else if strings.Contains(string(out), "Sign in to confirm") || strings.Contains(string(out), "HTTP Error 403") || strings.Contains(string(out), "blocked") {
			sendMessage(ctx, "تم حظر تحميل هذا الرابط مؤقتاً من قبل الموقع. جرب رابط آخر.")
		} else {
			outStr := string(out)
			if len(outStr) > 300 {
				outStr = outStr[:300]
			}
			sendMessage(ctx, "حدث خطأ أثناء التحميل:\n"+outStr)
		}
		return
	}

	data, err := os.ReadFile(finalFile)
	if err != nil {
		sendMessage(ctx, "فشل في قراءة الملف بعد التحميل.")
		return
	}

	if mode == "video" {
		err = sendVideoDataGeneric(ctx, data)
	} else {
		err = sendAudioData(ctx, data)
	}

	if err != nil {
		sendMessage(ctx, fmt.Sprintf("فشل إرسال الملف. الخطأ: %v", err))
	}
}

func sendAudioData(ctx *BotContext, data []byte) error {
	uploaded, err := ctx.Client.Upload(context.Background(), data, whatsmeow.MediaAudio)
	if err != nil {
		return err
	}
	msg := &waProto.Message{
		AudioMessage: &waProto.AudioMessage{
			URL:           proto.String(uploaded.URL),
			DirectPath:    proto.String(uploaded.DirectPath),
			MediaKey:      uploaded.MediaKey,
			Mimetype:      proto.String("audio/mpeg"),
			FileEncSHA256: uploaded.FileEncSHA256,
			FileSHA256:    uploaded.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(data))),
		},
	}
	_, err = ctx.Client.SendMessage(context.Background(), ctx.ChatID, msg)
	return err
}

func sendVideoDataGeneric(ctx *BotContext, data []byte) error {
	uploaded, err := ctx.Client.Upload(context.Background(), data, whatsmeow.MediaVideo)
	if err != nil {
		return err
	}
	msg := &waProto.Message{
		VideoMessage: &waProto.VideoMessage{
			URL:           proto.String(uploaded.URL),
			DirectPath:    proto.String(uploaded.DirectPath),
			MediaKey:      uploaded.MediaKey,
			Mimetype:      proto.String("video/mp4"),
			FileEncSHA256: uploaded.FileEncSHA256,
			FileSHA256:    uploaded.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(data))),
		},
	}
	_, err = ctx.Client.SendMessage(context.Background(), ctx.ChatID, msg)
	return err
}

func sendImageFromURL(ctx *BotContext, imgUrl string, caption string) error {
	resp, err := http.Get(imgUrl)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || len(data) == 0 {
		return fmt.Errorf("empty image")
	}

	uploaded, err := ctx.Client.Upload(context.Background(), data, whatsmeow.MediaImage)
	if err != nil {
		return err
	}

	msg := &waProto.Message{
		ImageMessage: &waProto.ImageMessage{
			Caption:       proto.String(caption),
			URL:           proto.String(uploaded.URL),
			DirectPath:    proto.String(uploaded.DirectPath),
			MediaKey:      uploaded.MediaKey,
			Mimetype:      proto.String("image/jpeg"),
			FileEncSHA256: uploaded.FileEncSHA256,
			FileSHA256:    uploaded.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(data))),
		},
	}
	_, err = ctx.Client.SendMessage(context.Background(), ctx.ChatID, msg)
	return err
}
