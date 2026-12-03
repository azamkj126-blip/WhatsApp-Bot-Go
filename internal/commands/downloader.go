package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime/debug"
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
		// Ensure cookies.txt has no accidental leading spaces from env vars
		if data, rErr := os.ReadFile("cookies.txt"); rErr == nil {
			lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
			needsClean := false
			for _, l := range lines {
				if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') {
					needsClean = true
					break
				}
			}
			if needsClean {
				var clean []string
				for _, l := range lines {
					t := strings.TrimSpace(l)
					if t == "" {
						continue
					}
					if !strings.HasPrefix(t, "#") && strings.Count(t, "\t") < 6 {
						if f := strings.Fields(t); len(f) >= 7 {
							t = strings.Join(f[:7], "\t")
						}
					}
					clean = append(clean, t)
				}
				_ = os.WriteFile("cookies.txt", []byte(strings.Join(clean, "\n")+"\n"), 0644)
			}
		}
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

func extractYtDlpError(out []byte) string {
	var errs []string
	for _, line := range strings.Split(string(out), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "ERROR:") {
			errs = append(errs, t)
		}
	}
	if len(errs) > 0 {
		msg := strings.Join(errs, "\n")
		if len(msg) > 300 {
			return msg[:300]
		}
		return msg
	}
	s := strings.TrimSpace(string(out))
	if len(s) > 300 {
		return s[len(s)-300:]
	}
	return s
}

func searchMetadata(target string, allowSCFallback bool, query string) (string, []byte) {
	yt := ytDlpBin()
	baseArgs := []string{target, "--dump-json", "--no-warnings", "--no-playlist", "--no-check-certificate"}

	attempts := [][]string{
		appendCookiesIfPresent(append(append([]string{}, baseArgs...), "--extractor-args", "youtube:player_client=android_vr,web_safari,mweb")),
		append(append([]string{}, baseArgs...), "--extractor-args", "youtube:player_client=android_vr"),
		append(append([]string{}, baseArgs...), "--extractor-args", "youtube:player_client=ios"),
		append(append([]string{}, baseArgs...), "--extractor-args", "youtube:player_client=tv,web_embedded"),
		baseArgs,
	}

	var lastOut []byte
	for _, args := range attempts {
		out, err := exec.Command(yt, args...).CombinedOutput()
		lastOut = out
		if jsonStr := extractJSONLine(out); jsonStr != "" && err == nil {
			return jsonStr, out
		}
		if jsonStr := extractJSONLine(out); jsonStr != "" {
			return jsonStr, out
		}
	}

	if allowSCFallback && query != "" && !isHTTPURL(query) {
		scArgs := []string{"scsearch1:" + query, "--dump-json", "--no-warnings", "--no-playlist", "--no-check-certificate"}
		out, _ := exec.Command(yt, scArgs...).CombinedOutput()
		if jsonStr := extractJSONLine(out); jsonStr != "" {
			return jsonStr, out
		}
	}
	return "", lastOut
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
		if custom := resolveCustomOutput(ctx, ".اغنية", ""); custom != "" {
			sendMessage(ctx, custom)
		}

		go func() {
			jsonStr, out := searchMetadata(target, true, query)

			if jsonStr == "" {
				errMsg := extractYtDlpError(out)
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
			processDownloadWithQuery(ctx, dlURL, "audio", query)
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
		if custom := resolveCustomOutput(ctx, ".تحميل", ""); custom != "" {
			sendMessage(ctx, custom)
		}
		go processDownload(ctx, target, "video")
		return true
	}

	return false
}

func runYtDlp(args []string) ([]byte, error) {
	yt := ytDlpBin()
	// Check if target URL is YouTube; for Instagram/TikTok/X, run directly with cookies first without YouTube client args
	isYT := false
	for _, a := range args {
		if strings.Contains(a, "youtube.com") || strings.Contains(a, "youtu.be") || strings.HasPrefix(a, "ytsearch") {
			isYT = true
			break
		}
	}

	var attempts [][]string
	if isYT {
		var jsArgs []string
		if _, err := exec.LookPath("node"); err == nil {
			jsArgs = []string{"--js-runtimes", "node"}
		}
		attempts = [][]string{
			appendCookiesIfPresent(append(append([]string{"--extractor-args", "youtube:player_client=android_vr,web_safari,mweb"}, jsArgs...), args...)),
			append([]string{"--extractor-args", "youtube:player_client=android_vr"}, args...),
			append([]string{"--extractor-args", "youtube:player_client=ios"}, args...),
			append(append([]string{"--extractor-args", "youtube:player_client=tv,web_embedded"}, jsArgs...), args...),
			append(jsArgs, args...),
		}
	} else {
		attempts = [][]string{
			appendCookiesIfPresent(args),
			args,
		}
	}
	var lastOut []byte
	var lastErr error
	for _, cmdArgs := range attempts {
		out, err := exec.Command(yt, cmdArgs...).CombinedOutput()
		if err == nil {
			return out, nil
		}
		lastOut = out
		lastErr = err
	}
	return lastOut, lastErr
}

func probeVideoMeta(path string) (uint32, uint32, uint32) {
	fp := ffprobeBin()
	out, err := exec.Command(fp, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height,duration", "-of", "csv=p=0", path).Output()
	if err != nil {
		return 0, 0, 0
	}
	parts := strings.Split(strings.TrimSpace(string(out)), ",")
	if len(parts) < 2 {
		return 0, 0, 0
	}
	w, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
	var dur float64
	if len(parts) >= 3 {
		dur, _ = strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	}
	return uint32(w), uint32(h), uint32(dur)
}

func ensureWhatsAppMP4(rawPath string, finalPath string) (string, error) {
	ff := ffmpegBin()
	fp := ffprobeBin()

	vOut, _ := exec.Command(fp, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=codec_name,pix_fmt", "-of", "csv=p=0", rawPath).Output()
	aOut, _ := exec.Command(fp, "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=codec_name", "-of", "csv=p=0", rawPath).Output()

	vInfo := strings.ToLower(strings.TrimSpace(string(vOut)))
	aInfo := strings.ToLower(strings.TrimSpace(string(aOut)))
	if aInfo == "" {
		// Fallback probe via ffmpeg -i in case ffprobe is absent on host
		ffOut, _ := exec.Command(ff, "-hide_banner", "-i", rawPath).CombinedOutput()
		if strings.Contains(string(ffOut), "Audio:") {
			aInfo = "unknown"
			if strings.Contains(strings.ToLower(string(ffOut)), "audio: aac") {
				aInfo = "aac"
			}
		}
	}
	fmt.Printf("[DL] raw=%s vInfo=%q aInfo=%q\n", rawPath, vInfo, aInfo)

	isCompatVideo := strings.Contains(vInfo, "h264") && strings.Contains(vInfo, "yuv420p")
	isCompatAudio := aInfo != "" && strings.Contains(aInfo, "aac")

	// Keep H.264 video untouched; normalize audio to stereo 44.1kHz LC-AAC for 100% WhatsApp compatibility
	if isCompatVideo && (isCompatAudio || aInfo == "") {
		ffmpegArgs := []string{"-threads", "1", "-y", "-i", rawPath, "-c:v", "copy"}
		if isCompatAudio {
			ffmpegArgs = append(ffmpegArgs, "-c:a", "aac", "-ac", "2", "-ar", "44100", "-b:a", "128k")
		} else {
			ffmpegArgs = append(ffmpegArgs, "-c:a", "copy")
		}
		ffmpegArgs = append(ffmpegArgs, "-movflags", "+faststart", finalPath)
		if err := exec.Command(ff, ffmpegArgs...).Run(); err == nil {
			if st, err := os.Stat(finalPath); err == nil && st.Size() > 0 {
				return finalPath, nil
			}
		}
		return rawPath, nil
	}

	// Fast video-copy + AAC audio transcode when H.264 video has Opus/MP3/Vorbis audio (any file size)
	if isCompatVideo && !isCompatAudio {
		if _, err := exec.Command(ff, "-threads", "1", "-y", "-i", rawPath, "-map", "0:v:0", "-map", "0:a:0?", "-c:v", "copy", "-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", finalPath).CombinedOutput(); err == nil {
			if st, err := os.Stat(finalPath); err == nil && st.Size() > 0 {
				return finalPath, nil
			}
		}
	}

	// Low-RAM transcode to baseline/main H.264 + AAC yuv420p for <= 25MB files
	if st, err := os.Stat(rawPath); err == nil && st.Size() <= 25*1024*1024 {
		cmd := exec.Command(ff,
			"-y", "-i", rawPath,
			"-threads", "1",
			"-map", "0:v:0", "-map", "0:a:0?",
			"-vf", "scale='min(480,iw)':-2",
			"-c:v", "libx264", "-profile:v", "main", "-level", "3.1",
			"-preset", "ultrafast", "-crf", "26",
			"-x264-params", "rc-lookahead=5:sync-lookahead=0:bframes=0",
			"-pix_fmt", "yuv420p",
			"-c:a", "aac", "-b:a", "96k",
			"-movflags", "+faststart",
			finalPath,
		)
		if _, err := cmd.CombinedOutput(); err == nil {
			if st2, err2 := os.Stat(finalPath); err2 == nil && st2.Size() > 0 {
				return finalPath, nil
			}
		}
	}

	// Fallback: remux container cleanly with faststart (and ensure AAC if audio isn't AAC)
	remuxArgs := []string{"-threads", "1", "-y", "-i", rawPath, "-map", "0:v:0", "-map", "0:a:0?", "-c:v", "copy"}
	if aInfo != "" && !strings.Contains(aInfo, "aac") {
		remuxArgs = append(remuxArgs, "-c:a", "aac", "-b:a", "128k")
	} else {
		remuxArgs = append(remuxArgs, "-c:a", "copy")
	}
	remuxArgs = append(remuxArgs, "-movflags", "+faststart", finalPath)
	if err := exec.Command(ff, remuxArgs...).Run(); err == nil {
		if st, err := os.Stat(finalPath); err == nil && st.Size() > 0 {
			return finalPath, nil
		}
	}
	return rawPath, nil
}

func hasAudioStream(path string) bool {
	fp := ffprobeBin()
	out, err := exec.Command(fp, "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=codec_type", "-of", "csv=p=0", path).Output()
	if err == nil {
		return strings.TrimSpace(string(out)) != ""
	}
	// Fallback if ffprobe binary is missing: inspect ffmpeg -i stderr
	ff := ffmpegBin()
	ffOut, _ := exec.Command(ff, "-hide_banner", "-i", path).CombinedOutput()
	return strings.Contains(string(ffOut), "Audio:")
}

var reSaveTikAnchor = regexp.MustCompile(`(?is)<a[^>]+href=["'](https://dl\.snapcdn\.app/[^"']+)["'][^>]*>(.*?)</a>`)

func isTikTokURL(rawURL string) bool {
	lower := strings.ToLower(rawURL)
	return strings.Contains(lower, "tiktok.com") || strings.Contains(lower, "vm.tiktok.com") || strings.Contains(lower, "vt.tiktok.com")
}

func isInstagramURL(rawURL string) bool {
	lower := strings.ToLower(rawURL)
	return strings.Contains(lower, "instagram.com") || strings.Contains(lower, "instagr.am")
}

func extractSaveTikMediaURL(htmlData string, wantAudio bool) string {
	matches := reSaveTikAnchor.FindAllStringSubmatch(htmlData, -1)
	if len(matches) == 0 {
		return ""
	}
	var videoURL, audioURL string
	for _, m := range matches {
		href := strings.TrimSpace(m[1])
		label := strings.ToLower(m[2])
		if strings.Contains(label, "mp3") || strings.Contains(label, "audio") {
			if audioURL == "" {
				audioURL = href
			}
		} else {
			if videoURL == "" {
				videoURL = href
			}
		}
	}
	if wantAudio {
		if audioURL != "" {
			return audioURL
		}
		return matches[len(matches)-1][1]
	}
	if videoURL != "" {
		return videoURL
	}
	return matches[0][1]
}

func tryDownloadTikTokViaSaveTik(targetURL, mode, tmpBase string) (string, bool) {
	client := &http.Client{Timeout: 20 * time.Second}
	form := "q=" + url.QueryEscape(targetURL) + "&lang=en"
	req, err := http.NewRequest("POST", "https://savetik.co/api/ajaxSearch", strings.NewReader(form))
	if err != nil {
		return "", false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	req.Header.Set("Origin", "https://savetik.co")
	req.Header.Set("Referer", "https://savetik.co/")

	resp, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", false
	}

	var apiRes struct {
		Status string `json:"status"`
		Data   string `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&apiRes); err != nil {
		return "", false
	}
	if apiRes.Status != "ok" || apiRes.Data == "" {
		return "", false
	}

	mediaURL := extractSaveTikMediaURL(apiRes.Data, mode != "video")
	if mediaURL == "" {
		return "", false
	}

	dlReq, err := http.NewRequest("GET", mediaURL, nil)
	if err != nil {
		return "", false
	}
	dlReq.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	dlResp, err := client.Do(dlReq)
	if err != nil {
		return "", false
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != 200 {
		return "", false
	}

	ext := ".mp4"
	if mode != "video" {
		ext = ".mp3"
	}
	outPath := tmpBase + "_tik" + ext
	f, err := os.Create(outPath)
	if err != nil {
		return "", false
	}
	written, copyErr := io.Copy(f, io.LimitReader(dlResp.Body, 45*1024*1024))
	f.Close()
	if copyErr != nil || written < 4096 {
		os.Remove(outPath)
		return "", false
	}
	return outPath, true
}

func processDownload(ctx *BotContext, targetURL string, mode string) {
	processDownloadWithQuery(ctx, targetURL, mode, "")
}

// DownloadMediaCore downloads media from targetURL ("video" or "audio") into a temp file and returns its path, video metadata, cleanup func, and Arabic error message if failed.
func DownloadMediaCore(targetURL, mode, fallbackQuery string) (string, uint32, uint32, uint32, func(), string) {
	tmpFile := "/tmp/dl_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	cleanup := func() {
		for _, ext := range []string{".mp4", "_wa.mp4", "_tik.mp4", "_tik.mp3", "_alt.mp4", "_aud.m4a", "_mux.mp4", ".mp3", ".webm", ".m4a", ".mkv"} {
			os.Remove(tmpFile + ext)
		}
		debug.FreeOSMemory()
	}

	ff := ffmpegBin()
	var out []byte
	var err error
	var finalFile string

	if isTikTokURL(targetURL) {
		if tikFile, ok := tryDownloadTikTokViaSaveTik(targetURL, mode, tmpFile); ok {
			if mode == "video" {
				converted, convErr := ensureWhatsAppMP4(tikFile, tmpFile+"_wa.mp4")
				if convErr == nil {
					finalFile = converted
				}
			} else {
				finalFile = tikFile
			}
		}
	}

	if finalFile == "" && mode == "video" {
		rawFile := tmpFile + ".mp4"
		waFile := tmpFile + "_wa.mp4"
		fmtSelector := "bv*[vcodec^=avc1][height<=720]+ba/bv*[height<=720]+ba/b[acodec!=none][vcodec!=none][ext=mp4]/b[acodec!=none][vcodec!=none]/bv*+ba/b"
		if isInstagramURL(targetURL) {
			fmtSelector = "b[acodec!=none][vcodec!=none][ext=mp4]/b[acodec!=none][vcodec!=none]/bv*[vcodec^=avc1]+ba/bv*+ba/b"
		}
		args := []string{
			"--ffmpeg-location", ff,
			"--max-filesize", "40M",
			"--no-warnings",
			"--no-playlist",
			"--no-check-certificate",
			"-f", fmtSelector,
			"--merge-output-format", "mp4",
			targetURL,
			"-o", rawFile,
		}
		out, err = runYtDlp(args)
		if err == nil && !hasAudioStream(rawFile) {
			altRaw := tmpFile + "_alt.mp4"
			altArgs := []string{
				"--ffmpeg-location", ff,
				"--max-filesize", "40M",
				"--no-warnings",
				"--no-playlist",
				"--no-check-certificate",
				"-f", "best[acodec!=none][vcodec!=none]/bestvideo+bestaudio",
				"--merge-output-format", "mp4",
				targetURL,
				"-o", altRaw,
			}
			if _, altErr := runYtDlp(altArgs); altErr == nil {
				if stAlt, sErr := os.Stat(altRaw); sErr == nil && stAlt.Size() > 0 && hasAudioStream(altRaw) {
					os.Remove(rawFile)
					rawFile = altRaw
				} else {
					os.Remove(altRaw)
				}
			}
		}
		if err == nil && !hasAudioStream(rawFile) {
			audFile := tmpFile + "_aud.m4a"
			audArgs := []string{
				"--ffmpeg-location", ff,
				"--max-filesize", "15M",
				"--no-warnings",
				"--no-playlist",
				"--no-check-certificate",
				"-f", "ba/bestaudio",
				targetURL,
				"-o", audFile,
			}
			if _, audErr := runYtDlp(audArgs); audErr == nil {
				if stAud, sErr := os.Stat(audFile); sErr == nil && stAud.Size() > 0 {
					muxFile := tmpFile + "_mux.mp4"
					if muxErr := exec.Command(ff, "-threads", "1", "-y", "-i", rawFile, "-i", audFile, "-map", "0:v:0", "-map", "1:a:0", "-c:v", "copy", "-c:a", "aac", "-ac", "2", "-ar", "44100", "-b:a", "128k", "-shortest", "-movflags", "+faststart", muxFile).Run(); muxErr == nil {
						if stMux, mErr := os.Stat(muxFile); mErr == nil && stMux.Size() > 0 && hasAudioStream(muxFile) {
							os.Remove(rawFile)
							rawFile = muxFile
						}
					}
				}
			}
		}
		if err == nil {
			converted, convErr := ensureWhatsAppMP4(rawFile, waFile)
			if convErr != nil {
				cleanup()
				return "", 0, 0, 0, func() {}, "حدث خطأ أثناء تحويل الفيديو لتنسيق متوافق."
			}
			finalFile = converted
		}
	} else if finalFile == "" {
		finalFile = tmpFile + ".mp3"
		args := []string{
			"--ffmpeg-location", ff,
			"--max-filesize", "30M",
			"--no-warnings",
			"--no-playlist",
			"--no-check-certificate",
			"-f", "bestaudio/best",
			"-x",
			"--audio-format", "mp3",
			targetURL,
			"-o", finalFile,
		}
		out, err = runYtDlp(args)
	}

	if err != nil && mode == "audio" && fallbackQuery != "" && !isHTTPURL(fallbackQuery) {
		scArgs := []string{
			"--ffmpeg-location", ff,
			"--max-filesize", "30M",
			"--no-warnings",
			"--no-playlist",
			"--no-check-certificate",
			"-f", "bestaudio/best",
			"-x",
			"--audio-format", "mp3",
			"scsearch1:" + fallbackQuery,
			"-o", finalFile,
		}
		if scOut, scErr := exec.Command(ytDlpBin(), scArgs...).CombinedOutput(); scErr == nil {
			err = nil
			out = scOut
		}
	}

	if err != nil {
		cleanup()
		if strings.Contains(string(out), "Unsupported URL") {
			return "", 0, 0, 0, func() {}, "الرابط غير مدعوم أو غير صحيح."
		} else if strings.Contains(string(out), "Sign in to confirm") || strings.Contains(string(out), "HTTP Error 403") || strings.Contains(string(out), "blocked") {
			return "", 0, 0, 0, func() {}, "تم حظر تحميل هذا الرابط مؤقتاً من قبل الموقع. جرب رابط آخر أو حدث الكوكيز."
		}
		return "", 0, 0, 0, func() {}, "حدث خطأ أثناء التحميل:\n" + extractYtDlpError(out)
	}

	st, err := os.Stat(finalFile)
	if err != nil || st.Size() == 0 {
		cleanup()
		return "", 0, 0, 0, func() {}, "فشل العثور على الملف بعد التحميل (قد يكون حجمه أكبر من الحد المسموح 40MB)."
	}
	if st.Size() > 45*1024*1024 {
		cleanup()
		return "", 0, 0, 0, func() {}, "حجم الفيديو كبير جداً لسيرفر الذاكرة المحدودة (أكثر من 45MB)."
	}

	var vw, vh, vdur uint32
	if mode == "video" {
		vw, vh, vdur = probeVideoMeta(finalFile)
	}
	return finalFile, vw, vh, vdur, cleanup, ""
}

func processDownloadWithQuery(ctx *BotContext, targetURL string, mode string, fallbackQuery string) {
	finalFile, vw, vh, vdur, cleanup, errMsg := DownloadMediaCore(targetURL, mode, fallbackQuery)
	defer cleanup()
	if errMsg != "" {
		sendMessage(ctx, errMsg)
		return
	}

	data, err := os.ReadFile(finalFile)
	if err != nil {
		sendMessage(ctx, "فشل في قراءة الملف بعد التحميل.")
		return
	}

	if mode == "video" {
		err = sendVideoDataGeneric(ctx, data, vw, vh, vdur)
	} else {
		err = sendAudioData(ctx, data)
	}
	data = nil
	debug.FreeOSMemory()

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

func sendVideoDataGeneric(ctx *BotContext, data []byte, width uint32, height uint32, seconds uint32) error {
	uploaded, err := ctx.Client.Upload(context.Background(), data, whatsmeow.MediaVideo)
	if err != nil {
		return err
	}
	vid := &waProto.VideoMessage{
		URL:           proto.String(uploaded.URL),
		DirectPath:    proto.String(uploaded.DirectPath),
		MediaKey:      uploaded.MediaKey,
		Mimetype:      proto.String("video/mp4"),
		FileEncSHA256: uploaded.FileEncSHA256,
		FileSHA256:    uploaded.FileSHA256,
		FileLength:    proto.Uint64(uint64(len(data))),
	}
	if width > 0 {
		vid.Width = proto.Uint32(width)
	}
	if height > 0 {
		vid.Height = proto.Uint32(height)
	}
	if seconds > 0 {
		vid.Seconds = proto.Uint32(seconds)
	}
	msg := &waProto.Message{VideoMessage: vid}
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
