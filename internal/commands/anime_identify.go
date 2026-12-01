package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
)

var (
	identifyHTTP = &http.Client{Timeout: 25 * time.Second}

	reResultBlock   = regexp.MustCompile(`(?s)<div class="result(?:\s+(hidden))?">\s*<table class="resulttable">.*?</table>\s*</div>`)
	reSimilarity    = regexp.MustCompile(`(?s)<div class="resultsimilarityinfo">([0-9.]+)%</div>`)
	reRating        = regexp.MustCompile(`raw-rating="([0-9]+)"`)
	reIndexTitle    = regexp.MustCompile(`title="Index #([0-9]+):\s*([^"]+)"`)
	reResultTitle   = regexp.MustCompile(`(?s)<div class="resulttitle">(.*?)</div>`)
	reContentCols   = regexp.MustCompile(`(?s)<div class="resultcontentcolumn">(.*?)</div>`)
	reHref          = regexp.MustCompile(`href="(https?://[^"]+)"`)
	reHTMLTag       = regexp.MustCompile(`<[^>]+>`)
	reBrTag         = regexp.MustCompile(`(?i)<br\s*/?>`)
	reMultiNewlines = regexp.MustCompile(`\n{2,}`)
)

type traceMoeResult struct {
	Anilist struct {
		ID      int    `json:"id"`
		IDMal   int    `json:"idMal"`
		IsAdult bool   `json:"isAdult"`
		Format  string `json:"format"`
		Status  string `json:"status"`
		Episodes int   `json:"episodes"`
		SiteURL string `json:"siteUrl"`
		Title   struct {
			Native  string `json:"native"`
			Romaji  string `json:"romaji"`
			English string `json:"english"`
		} `json:"title"`
	} `json:"anilist"`
	Filename   string      `json:"filename"`
	Episode    interface{} `json:"episode"`
	From       float64     `json:"from"`
	To         float64     `json:"to"`
	Similarity float64     `json:"similarity"`
}

type animeTraceResp struct {
	Code int `json:"code"`
	Data []struct {
		Character []struct {
			Work      string `json:"work"`
			Character string `json:"character"`
		} `json:"character"`
	} `json:"data"`
}

type sauceNAOResult struct {
	Similarity float64
	Hidden     bool
	IndexID    int
	SourceName string
	Title      string
	Material   string
	Characters string
	Creator    string
	ExtraLines []string
	Links      []string
}

func extractTargetMediaForIdentify(ctx *BotContext, allowVideo bool) ([]byte, string) {
	uMsg := UnwrapMessage(ctx.Event.Message)
	if uMsg == nil {
		return nil, ""
	}

	tryDownload := func(m whatsmeow.DownloadableMessage) []byte {
		if m == nil {
			return nil
		}
		data, err := ctx.Client.Download(context.Background(), m)
		if err != nil || len(data) == 0 {
			return nil
		}
		return data
	}

	extractFromMessage := func(m *waProto.Message) ([]byte, string) {
		if m == nil {
			return nil, ""
		}
		if img := m.GetImageMessage(); img != nil {
			if data := tryDownload(img); len(data) > 0 {
				return data, "image.jpg"
			}
		}
		if doc := m.GetDocumentMessage(); doc != nil && strings.HasPrefix(doc.GetMimetype(), "image/") {
			if data := tryDownload(doc); len(data) > 0 {
				return data, "image.png"
			}
		}
		if sticker := m.GetStickerMessage(); sticker != nil {
			if data := tryDownload(sticker); len(data) > 0 {
				return data, "sticker.webp"
			}
		}
		if allowVideo {
			if vid := m.GetVideoMessage(); vid != nil {
				if data := tryDownload(vid); len(data) > 0 {
					if frame := extractFirstVideoFrame(data); len(frame) > 0 {
						return frame, "frame.jpg"
					}
				}
				if thumb := vid.GetJPEGThumbnail(); len(thumb) > 0 {
					return thumb, "thumb.jpg"
				}
			}
		}
		return nil, ""
	}

	if data, name := extractFromMessage(uMsg); len(data) > 0 {
		return data, name
	}

	if ext := uMsg.GetExtendedTextMessage(); ext != nil && ext.GetContextInfo() != nil {
		quoted := UnwrapMessage(ext.GetContextInfo().GetQuotedMessage())
		if data, name := extractFromMessage(quoted); len(data) > 0 {
			return data, name
		}
	}
	return nil, ""
}

func extractFirstVideoFrame(videoData []byte) []byte {
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vframes", "1", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1")
	cmd.Stdin = bytes.NewReader(videoData)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.Len() == 0 {
		return nil
	}
	return out.Bytes()
}

func formatTimestamp(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	total := int(sec + 0.5)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func formatTraceEpisode(ep interface{}) string {
	switch v := ep.(type) {
	case float64:
		if v == float64(int(v)) {
			return strconv.Itoa(int(v))
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case string:
		return strings.TrimSpace(v)
	case []interface{}:
		var parts []string
		for _, item := range v {
			if s := formatTraceEpisode(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "-")
	default:
		return ""
	}
}

func pickAnimeTitle(r traceMoeResult) (primary string, alt string) {
	en := strings.TrimSpace(r.Anilist.Title.English)
	ro := strings.TrimSpace(r.Anilist.Title.Romaji)
	na := strings.TrimSpace(r.Anilist.Title.Native)

	if en != "" {
		primary = en
		if ro != "" && !strings.EqualFold(ro, en) {
			alt = ro
		}
	} else if ro != "" {
		primary = ro
	} else {
		primary = na
	}
	if primary == "" {
		primary = r.Filename
	}
	return primary, alt
}

func queryTraceMoe(imgData []byte, filename string) ([]traceMoeResult, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("image", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(imgData); err != nil {
		return nil, err
	}
	_ = w.Close()

	req, err := http.NewRequest("POST", "https://api.trace.moe/search?anilistInfo&cutBorders", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	resp, err := identifyHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var parsed struct {
		Error  string           `json:"error"`
		Result []traceMoeResult `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	if parsed.Error != "" {
		return nil, fmt.Errorf("%s", parsed.Error)
	}

	var sfw []traceMoeResult
	for _, r := range parsed.Result {
		if !r.Anilist.IsAdult {
			sfw = append(sfw, r)
		}
	}
	return sfw, nil
}

func queryAnimeTrace(imgData []byte, filename string) []string {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return nil
	}
	_, _ = part.Write(imgData)
	_ = w.WriteField("is_multi", "1")
	_ = w.WriteField("model", "pre_stable")
	_ = w.Close()

	req, err := http.NewRequest("POST", "https://api.animetrace.com/v1/search", &body)
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	resp, err := identifyHTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	var parsed animeTraceResp
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || parsed.Code != 0 {
		return nil
	}

	seen := make(map[string]bool)
	var matches []string
	for _, box := range parsed.Data {
		for _, ch := range box.Character {
			work := strings.TrimSpace(ch.Work)
			name := strings.TrimSpace(ch.Character)
			if work == "" && name == "" {
				continue
			}
			line := work
			if name != "" {
				line = fmt.Sprintf("%s (%s)", work, name)
			}
			if !seen[line] {
				seen[line] = true
				matches = append(matches, line)
				if len(matches) >= 3 {
					return matches
				}
			}
		}
	}
	return matches
}

func querySauceNAO(imgData []byte, filename string, dbs []int) ([]sauceNAOResult, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("hide", "3")
	for _, db := range dbs {
		_ = w.WriteField("dbs[]", strconv.Itoa(db))
	}
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(imgData); err != nil {
		return nil, err
	}
	_ = w.Close()

	req, err := http.NewRequest("POST", "https://saucenao.com/search.php", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36")

	resp, err := identifyHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, err
	}
	return parseSauceNAOResults(string(raw)), nil
}

func cleanHTMLText(s string) string {
	s = reBrTag.ReplaceAllString(s, "\n")
	s = reHTMLTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	lines := strings.Split(s, "\n")
	var out []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func isAdultSauceIndex(idx int) bool {
	switch idx {
	case 0, 2, 3, 16, 18, 22, 38:
		return true
	}
	return false
}

func parseSauceNAOResults(pageHTML string) []sauceNAOResult {
	blocks := reResultBlock.FindAllStringSubmatch(pageHTML, -1)
	var results []sauceNAOResult

	for _, b := range blocks {
		blockHTML := b[0]
		hidden := b[1] == "hidden"

		if m := reRating.FindStringSubmatch(blockHTML); len(m) > 1 && m[1] == "3" {
			continue
		}

		simMatch := reSimilarity.FindStringSubmatch(blockHTML)
		if len(simMatch) < 2 {
			continue
		}
		sim, err := strconv.ParseFloat(simMatch[1], 64)
		if err != nil {
			continue
		}

		var idxID int
		var srcName string
		if m := reIndexTitle.FindStringSubmatch(blockHTML); len(m) > 2 {
			idxID, _ = strconv.Atoi(m[1])
			srcName = strings.TrimSpace(strings.Split(m[2], " - ")[0])
		}
		if isAdultSauceIndex(idxID) {
			continue
		}

		res := sauceNAOResult{
			Similarity: sim,
			Hidden:     hidden,
			IndexID:    idxID,
			SourceName: srcName,
		}

		if m := reResultTitle.FindStringSubmatch(blockHTML); len(m) > 1 {
			t := cleanHTMLText(m[1])
			res.Title = strings.ReplaceAll(t, "\n", " - ")
		}

		cols := reContentCols.FindAllStringSubmatch(blockHTML, -1)
		for _, c := range cols {
			colText := cleanHTMLText(c[1])
			lines := strings.Split(colText, "\n")
			for i := 0; i < len(lines); i++ {
				line := lines[i]
				lower := strings.ToLower(line)
				switch {
				case strings.HasPrefix(lower, "material:"):
					val := strings.TrimSpace(line[len("material:"):])
					if val == "" && i+1 < len(lines) {
						val = lines[i+1]
						i++
					}
					if val != "" {
						res.Material = val
					}
				case strings.HasPrefix(lower, "characters:"):
					var chars []string
					val := strings.TrimSpace(line[len("characters:"):])
					if val != "" {
						chars = append(chars, val)
					}
					for i+1 < len(lines) && !strings.Contains(lines[i+1], ":") {
						chars = append(chars, lines[i+1])
						i++
					}
					if len(chars) > 0 {
						res.Characters = strings.Join(chars, "، ")
					}
				case strings.HasPrefix(lower, "creator:") || strings.HasPrefix(lower, "author(s):") || strings.HasPrefix(lower, "artist(s):"):
					parts := strings.SplitN(line, ":", 2)
					if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" && res.Creator == "" {
						res.Creator = strings.TrimSpace(parts[1])
					}
				default:
					if !strings.HasPrefix(lower, "source:") {
						res.ExtraLines = append(res.ExtraLines, line)
					}
				}
			}
		}

		seenLink := make(map[string]bool)
		for _, lm := range reHref.FindAllStringSubmatch(blockHTML, -1) {
			u := lm[1]
			if strings.Contains(u, "saucenao.com/") || strings.Contains(u, "e-hentai.org") || strings.Contains(u, "nhentai.net") {
				continue
			}
			if !seenLink[u] {
				seenLink[u] = true
				res.Links = append(res.Links, u)
			}
		}

		// Clean Creator header if resulttitle was actually "Creator: ..."
		if strings.HasPrefix(strings.ToLower(res.Title), "creator:") && res.Creator != "" {
			res.Title = ""
		}

		if res.Title != "" || res.Material != "" || len(res.Links) > 0 {
			results = append(results, res)
		}
	}

	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Similarity > results[j].Similarity
	})
	return results
}

func formatAnimeResultMessage(results []traceMoeResult, charHints []string, sauceFallback []sauceNAOResult) string {
	if len(results) > 0 {
		best := results[0]
		primary, alt := pickAnimeTitle(best)
		simPct := best.Similarity * 100

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("*الأنمي:* %s\n", primary))
		if alt != "" {
			sb.WriteString(fmt.Sprintf("*الاسم الياباني:* %s\n", alt))
		}
		if ep := formatTraceEpisode(best.Episode); ep != "" {
			sb.WriteString(fmt.Sprintf("*الحلقة:* %s\n", ep))
		}
		if best.To > 0 || best.From > 0 {
			sb.WriteString(fmt.Sprintf("*التوقيت (الدقيقة):* `%s` - `%s`\n", formatTimestamp(best.From), formatTimestamp(best.To)))
		}
		sb.WriteString(fmt.Sprintf("*نسبة التطابق:* %.1f%%\n", simPct))

		var meta []string
		if best.Anilist.Format != "" {
			meta = append(meta, best.Anilist.Format)
		}
		if best.Anilist.Episodes > 0 {
			meta = append(meta, fmt.Sprintf("%d حلقة", best.Anilist.Episodes))
		}
		if len(meta) > 0 {
			sb.WriteString(fmt.Sprintf("*النوع:* %s\n", strings.Join(meta, " • ")))
		}
		if len(charHints) > 0 {
			sb.WriteString(fmt.Sprintf("*الشخصيات المحتملة:* %s\n", strings.Join(charHints, "، ")))
		}
		if best.Anilist.SiteURL != "" {
			sb.WriteString(fmt.Sprintf("*الرابط:* %s\n", best.Anilist.SiteURL))
		}

		// Show 2nd candidate if confidence is below 88%
		if simPct < 88 && len(results) > 1 {
			alt2Title, _ := pickAnimeTitle(results[1])
			alt2Ep := formatTraceEpisode(results[1].Episode)
			sb.WriteString(fmt.Sprintf("\n_احتمال آخر:_ %s", alt2Title))
			if alt2Ep != "" {
				sb.WriteString(fmt.Sprintf(" (حلقة %s - %.1f%%)", alt2Ep, results[1].Similarity*100))
			}
		}

		if simPct < 80 {
			sb.WriteString("\n\n_ملاحظة: نسبة التطابق منخفضة، جرب قص الحواف أو إرسال لقطة أوضح._")
		}
		return strings.TrimSpace(sb.String())
	}

	if len(sauceFallback) > 0 && sauceFallback[0].Similarity >= 50 {
		return formatSauceResultMessage("الأنمي / العمل", sauceFallback[0], "")
	}

	if len(charHints) > 0 {
		return "*أقرب تطابق:*\n" + strings.Join(charHints, "\n")
	}
	return "ما قدرت أتعرف على الأنمي من هذه الصورة. تأكد إنها لقطة واضحة من الحلقة بدون قص كبير."
}

func formatSauceResultMessage(label string, r sauceNAOResult, extraNote string) string {
	var sb strings.Builder
	name := r.Material
	if r.Title != "" {
		if name != "" && !strings.Contains(strings.ToLower(r.Title), strings.ToLower(name)) {
			name = name + " — " + r.Title
		} else {
			name = r.Title
		}
	}
	if name == "" {
		name = "غير معروف"
	}

	sb.WriteString(fmt.Sprintf("*%s:* %s\n", label, name))
	if r.Creator != "" {
		sb.WriteString(fmt.Sprintf("*المؤلف / الرسام:* %s\n", r.Creator))
	}
	if r.Characters != "" {
		sb.WriteString(fmt.Sprintf("*الشخصيات:* %s\n", r.Characters))
	}
	sb.WriteString(fmt.Sprintf("*نسبة التطابق:* %.1f%% (%s)\n", r.Similarity, r.SourceName))
	if len(r.Links) > 0 {
		sb.WriteString(fmt.Sprintf("*الرابط:* %s\n", r.Links[0]))
	}
	if extraNote != "" {
		sb.WriteString("\n" + extraNote)
	}
	return strings.TrimSpace(sb.String())
}

// HandleIdentifyAnime identifies an anime scene (name, episode, exact minute:second) from an image or video.
func HandleIdentifyAnime(ctx *BotContext) {
	imgData, filename := extractTargetMediaForIdentify(ctx, true)
	if len(imgData) == 0 {
		sendMessage(ctx, "أرسل لقطة من الأنمي مع `.اسم الانمي` أو رد على صورة/ملصق/فيديو بـ `.اسم الانمي`")
		return
	}

	go func() {
		traceRes, err := queryTraceMoe(imgData, filename)
		var charHints []string
		var sauceRes []sauceNAOResult

		// If confidence is under 85% or empty, query AnimeTrace / SauceNAO in parallel
		if err != nil || len(traceRes) == 0 || traceRes[0].Similarity < 0.85 {
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				charHints = queryAnimeTrace(imgData, filename)
			}()
			if err != nil || len(traceRes) == 0 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					sauceRes, _ = querySauceNAO(imgData, filename, []int{21, 9, 5, 25, 26})
				}()
			}
			wg.Wait()
		}

		msg := formatAnimeResultMessage(traceRes, charHints, sauceRes)
		sendMessage(ctx, msg)
	}()
}

// HandleIdentifyManga identifies a manga/manhwa panel or page from an image or sticker.
func HandleIdentifyManga(ctx *BotContext) {
	imgData, filename := extractTargetMediaForIdentify(ctx, false)
	if len(imgData) == 0 {
		sendMessage(ctx, "أرسل صفحة أو لقطة من المانجا مع `.اسم المانجا` أو رد على صورة/ملصق بـ `.اسم المانجا`")
		return
	}

	go func() {
		// Pass 1: pure manga indexes (Madokami #36 + MangaDex #37)
		mangaDBRes, _ := querySauceNAO(imgData, filename, []int{36, 37})
		if len(mangaDBRes) > 0 && mangaDBRes[0].Similarity >= 55 {
			sendMessage(ctx, formatSauceResultMessage("المانجا", mangaDBRes[0], ""))
			return
		}

		// Pass 2: broader SFW 2D artwork/character databases + AnimeTrace in parallel
		var broadRes []sauceNAOResult
		var traceHints []string
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			broadRes, _ = querySauceNAO(imgData, filename, []int{9, 5, 21, 25, 26, 28, 41})
		}()
		go func() {
			defer wg.Done()
			traceHints = queryAnimeTrace(imgData, filename)
		}()
		wg.Wait()

		if len(broadRes) > 0 && broadRes[0].Similarity >= 55 {
			sendMessage(ctx, formatSauceResultMessage("المانجا / العمل", broadRes[0], ""))
			return
		}

		// If translated manga page had ~40-54% match strictly inside MangaDex/Madokami, prefer it with an honest note
		if len(mangaDBRes) > 0 && mangaDBRes[0].Similarity >= 41 {
			sendMessage(ctx, formatSauceResultMessage("المانجا (أقرب تطابق)", mangaDBRes[0], "_ملاحظة: نسبة التطابق متوسطة وقد تكون الترجمة أو جودة الصورة مختلفة._"))
			return
		}

		if len(broadRes) > 0 && broadRes[0].Similarity >= 45 {
			sendMessage(ctx, formatSauceResultMessage("العمل (أقرب تطابق)", broadRes[0], "_ملاحظة: نسبة التطابق متوسطة، جرب قص إطار واضح من الصفحة بدون نصوص إضافية._"))
			return
		}

		if len(traceHints) > 0 {
			sendMessage(ctx, "*أقرب احتمال من الصورة:*\n"+strings.Join(traceHints, "\n")+"\n\n_جرب إرسال صفحة كاملة أو لقطة غير مقصوصة بشدة لدقة أعلى._")
			return
		}

		sendMessage(ctx, "ما لقيت تطابق واضح لهذه الصفحة في قواعد بيانات المانجا. جرب إرسال لقطة أوضح أو كاملة.")
	}()
}
