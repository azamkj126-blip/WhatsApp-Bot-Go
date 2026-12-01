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
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/bregydoc/gtranslate"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
)

var (
	identifyHTTP = &http.Client{Timeout: 25 * time.Second}

	reResultBlock = regexp.MustCompile(`(?s)<div class="result(?:\s+(hidden))?">\s*<table class="resulttable">.*?</table>\s*</div>`)
	reSimilarity  = regexp.MustCompile(`(?s)<div class="resultsimilarityinfo">([0-9.]+)%</div>`)
	reRating      = regexp.MustCompile(`raw-rating="([0-9]+)"`)
	reIndexTitle  = regexp.MustCompile(`title="Index #([0-9]+):\s*([^"]+)"`)
	reResultTitle = regexp.MustCompile(`(?s)<div class="resulttitle">(.*?)</div>`)
	reContentCols = regexp.MustCompile(`(?s)<div class="resultcontentcolumn">(.*?)</div>`)
	reHref        = regexp.MustCompile(`href="(https?://[^"]+)"`)
	reHTMLTag     = regexp.MustCompile(`<[^>]+>`)
	reBrTag       = regexp.MustCompile(`(?i)<br\s*/?>`)
)

type traceMoeResult struct {
	Anilist struct {
		ID       int    `json:"id"`
		IDMal    int    `json:"idMal"`
		IsAdult  bool   `json:"isAdult"`
		Format   string `json:"format"`
		Status   string `json:"status"`
		Episodes int    `json:"episodes"`
		SiteURL  string `json:"siteUrl"`
		Title    struct {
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

type animeTraceMatch struct {
	Work      string
	Character string
}

type animeTraceResp struct {
	Code int `json:"code"`
	Data []struct {
		NotConfident bool `json:"not_confident"`
		Character    []struct {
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

type aniListMedia struct {
	English  string
	Romaji   string
	Format   string
	Episodes int
	Chapters int
	SiteURL  string
}

func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return true
		}
	}
	return false
}

func translateSafe(text, targetLang string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	res, err := gtranslate.TranslateWithParams(text, gtranslate.TranslationParams{
		From: "auto",
		To:   targetLang,
	})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(res)
}

func lookupAniList(query, mediaType string) *aniListMedia {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	gql := `query($s:String,$t:MediaType){Media(search:$s,type:$t){title{english romaji} format episodes chapters siteUrl isAdult}}`
	payload, _ := json.Marshal(map[string]any{
		"query": gql,
		"variables": map[string]any{
			"s": query,
			"t": mediaType,
		},
	})
	req, err := http.NewRequest("POST", "https://graphql.anilist.co", bytes.NewReader(payload))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := identifyHTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	var parsed struct {
		Data struct {
			Media *struct {
				IsAdult  bool   `json:"isAdult"`
				Format   string `json:"format"`
				Episodes int    `json:"episodes"`
				Chapters int    `json:"chapters"`
				SiteURL  string `json:"siteUrl"`
				Title    struct {
					English string `json:"english"`
					Romaji  string `json:"romaji"`
				} `json:"title"`
			} `json:"Media"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || parsed.Data.Media == nil || parsed.Data.Media.IsAdult {
		return nil
	}
	m := parsed.Data.Media
	return &aniListMedia{
		English:  strings.TrimSpace(m.Title.English),
		Romaji:   strings.TrimSpace(m.Title.Romaji),
		Format:   m.Format,
		Episodes: m.Episodes,
		Chapters: m.Chapters,
		SiteURL:  m.SiteURL,
	}
}

func lookupMangaDexByTitle(query string) (title, link string) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", ""
	}
	u := "https://api.mangadex.org/manga?title=" + url.QueryEscape(query) + "&limit=1&contentRating%5B%5D=safe&contentRating%5B%5D=suggestive&order%5BfollowedCount%5D=desc"
	resp, err := identifyHTTP.Get(u)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()

	var parsed struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				Title     map[string]string   `json:"title"`
				AltTitles []map[string]string `json:"altTitles"`
				Status    string              `json:"status"`
				Year      int                 `json:"year"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || len(parsed.Data) == 0 {
		return "", ""
	}
	return pickMangaTitle(parsed.Data[0].Attributes), "https://mangadex.org/title/" + parsed.Data[0].ID
}

// resolveEnglishAndArabic converts any raw CJK or Latin title into crisp English + Arabic names.
func resolveEnglishAndArabic(rawTitle, mediaType string) (enTitle, arTitle string, extra *aniListMedia) {
	rawTitle = strings.TrimSpace(rawTitle)
	if rawTitle == "" {
		return "", "", nil
	}

	extra = lookupAniList(rawTitle, mediaType)
	if extra != nil {
		if extra.English != "" {
			enTitle = extra.English
		} else if extra.Romaji != "" {
			enTitle = extra.Romaji
		}
	}

	if enTitle == "" {
		if containsCJK(rawTitle) {
			if tr := translateSafe(rawTitle, "en"); tr != "" {
				enTitle = tr
			}
		} else {
			enTitle = rawTitle
		}
	}
	if enTitle != "" {
		arTitle = translateSafe(enTitle, "ar")
	} else if containsCJK(rawTitle) {
		arTitle = translateSafe(rawTitle, "ar")
	}
	return enTitle, arTitle, extra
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
	ff := ffmpegBin()
	cmd := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vframes", "1", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1")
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

func pickAnimeTitle(r traceMoeResult) (englishOrRomaji string, alt string) {
	en := strings.TrimSpace(r.Anilist.Title.English)
	ro := strings.TrimSpace(r.Anilist.Title.Romaji)

	if en != "" {
		englishOrRomaji = en
		if ro != "" && !strings.EqualFold(ro, en) {
			alt = ro
		}
	} else if ro != "" {
		englishOrRomaji = ro
	} else if na := strings.TrimSpace(r.Anilist.Title.Native); na != "" {
		trEn, _, _ := resolveEnglishAndArabic(na, "ANIME")
		if trEn != "" {
			englishOrRomaji = trEn
		} else {
			englishOrRomaji = r.Filename
		}
	}
	return englishOrRomaji, alt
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

func queryAnimeTraceConfident(imgData []byte, filename string) []animeTraceMatch {
	for _, model := range []string{"animetrace_high_beta", "pre_stable"} {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		part, err := w.CreateFormFile("file", filename)
		if err != nil {
			continue
		}
		_, _ = part.Write(imgData)
		_ = w.WriteField("is_multi", "1")
		_ = w.WriteField("model", model)
		_ = w.Close()

		req, err := http.NewRequest("POST", "https://api.animetrace.com/v1/search", &body)
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", w.FormDataContentType())

		resp, err := identifyHTTP.Do(req)
		if err != nil {
			continue
		}
		var parsed animeTraceResp
		decErr := json.NewDecoder(resp.Body).Decode(&parsed)
		resp.Body.Close()
		if decErr != nil || parsed.Code != 0 {
			continue
		}

		var out []animeTraceMatch
		seen := make(map[string]bool)
		for _, box := range parsed.Data {
			// Skip unconfident random guesses completely
			if box.NotConfident {
				continue
			}
			for _, ch := range box.Character {
				wName := strings.TrimSpace(ch.Work)
				cName := strings.TrimSpace(ch.Character)
				if wName == "" {
					continue
				}
				key := wName + "|" + cName
				if !seen[key] {
					seen[key] = true
					out = append(out, animeTraceMatch{Work: wName, Character: cName})
					if len(out) >= 2 {
						return out
					}
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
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
						res.Characters = strings.Join(chars, ", ")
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

func formatAnimeResultMessage(results []traceMoeResult, charHints []animeTraceMatch, sauceFallback []sauceNAOResult) string {
	// Strict threshold: trace.moe matches below 78% are almost always random false positives
	if len(results) > 0 && results[0].Similarity >= 0.78 {
		best := results[0]
		primary, alt := pickAnimeTitle(best)
		arTitle := translateSafe(primary, "ar")
		simPct := best.Similarity * 100

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("*الأنمي:* %s\n", primary))
		if arTitle != "" && !strings.EqualFold(arTitle, primary) {
			sb.WriteString(fmt.Sprintf("*الاسم بالعربي:* %s\n", arTitle))
		}
		if alt != "" {
			sb.WriteString(fmt.Sprintf("*اسم آخر:* %s\n", alt))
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
			sb.WriteString(fmt.Sprintf("*التصنيف:* %s\n", strings.Join(meta, " • ")))
		}
		if len(charHints) > 0 {
			var names []string
			for _, c := range charHints {
				if c.Character != "" {
					if tr := translateSafe(c.Character, "en"); tr != "" {
						names = append(names, tr)
					}
				}
			}
			if len(names) > 0 {
				sb.WriteString(fmt.Sprintf("*الشخصيات:* %s\n", strings.Join(names, "، ")))
			}
		}
		if best.Anilist.SiteURL != "" {
			sb.WriteString(fmt.Sprintf("*الرابط:* %s\n", best.Anilist.SiteURL))
		}
		return strings.TrimSpace(sb.String())
	}

	// Confident SauceNAO match (>= 68%) with English/Arabic normalization
	if len(sauceFallback) > 0 && sauceFallback[0].Similarity >= 68 {
		return formatSauceResultMessage("الأنمي / العمل", sauceFallback[0], "ANIME")
	}

	// Confident AnimeTrace character/work detection resolved through AniList into English & Arabic
	if len(charHints) > 0 {
		best := charHints[0]
		enWork, arWork, meta := resolveEnglishAndArabic(best.Work, "ANIME")
		if enWork == "" {
			enWork = best.Work
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("*الأنمي:* %s\n", enWork))
		if arWork != "" && !strings.EqualFold(arWork, enWork) {
			sb.WriteString(fmt.Sprintf("*بالعربي:* %s\n", arWork))
		}
		if best.Character != "" {
			chEn := translateSafe(best.Character, "en")
			if chEn != "" {
				sb.WriteString(fmt.Sprintf("*الشخصية:* %s\n", chEn))
			}
		}
		if meta != nil {
			if meta.Episodes > 0 {
				sb.WriteString(fmt.Sprintf("*الحلقات:* %d\n", meta.Episodes))
			}
			if meta.SiteURL != "" {
				sb.WriteString(fmt.Sprintf("*الرابط:* %s\n", meta.SiteURL))
			}
		}
		return strings.TrimSpace(sb.String())
	}

	return "ما قدرت أتعرف على الأنمي بدقة من هذه الصورة. جرب إرسال لقطة كاملة أوضح من الحلقة بدون قص أو فلاتر قوية."
}

func formatSauceResultMessage(label string, r sauceNAOResult, mediaType string) string {
	rawName := r.Material
	if rawName == "" {
		rawName = r.Title
	}
	enName, arName, ani := resolveEnglishAndArabic(rawName, mediaType)
	if enName == "" {
		enName = rawName
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("*%s:* %s\n", label, enName))
	if arName != "" && !strings.EqualFold(arName, enName) {
		sb.WriteString(fmt.Sprintf("*الاسم بالعربي:* %s\n", arName))
	}
	if r.Title != "" && r.Material != "" && !strings.Contains(strings.ToLower(r.Title), strings.ToLower(r.Material)) && !containsCJK(r.Title) {
		sb.WriteString(fmt.Sprintf("*التفاصيل:* %s\n", r.Title))
	}
	if r.Creator != "" && !containsCJK(r.Creator) {
		sb.WriteString(fmt.Sprintf("*المؤلف / الرسام:* %s\n", r.Creator))
	}
	if r.Characters != "" {
		ch := r.Characters
		if containsCJK(ch) {
			if tr := translateSafe(ch, "en"); tr != "" {
				ch = tr
			}
		}
		sb.WriteString(fmt.Sprintf("*الشخصيات:* %s\n", ch))
	}
	sb.WriteString(fmt.Sprintf("*نسبة التطابق:* %.1f%% (%s)\n", r.Similarity, r.SourceName))
	if ani != nil && ani.Chapters > 0 {
		sb.WriteString(fmt.Sprintf("*الفصول:* %d\n", ani.Chapters))
	}
	if len(r.Links) > 0 {
		sb.WriteString(fmt.Sprintf("*الرابط:* %s\n", r.Links[0]))
	} else if ani != nil && ani.SiteURL != "" {
		sb.WriteString(fmt.Sprintf("*الرابط:* %s\n", ani.SiteURL))
	}
	return strings.TrimSpace(sb.String())
}

// HandleIdentifyAnime identifies an anime scene (name, episode, exact minute:second) in English & Arabic.
func HandleIdentifyAnime(ctx *BotContext) {
	imgData, filename := extractTargetMediaForIdentify(ctx, true)
	if len(imgData) == 0 {
		sendMessage(ctx, "أرسل لقطة من الأنمي مع `.اسم انمي` أو رد على صورة/ملصق/فيديو بـ `.اسم انمي`")
		return
	}

	go func() {
		traceRes, err := queryTraceMoe(imgData, filename)
		var charHints []animeTraceMatch
		var sauceRes []sauceNAOResult

		if err != nil || len(traceRes) == 0 || traceRes[0].Similarity < 0.85 {
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				charHints = queryAnimeTraceConfident(imgData, filename)
			}()
			if err != nil || len(traceRes) == 0 || traceRes[0].Similarity < 0.78 {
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

// HandleIdentifyManga identifies a manga/manhwa panel or page in English & Arabic.
func HandleIdentifyManga(ctx *BotContext) {
	imgData, filename := extractTargetMediaForIdentify(ctx, false)
	if len(imgData) == 0 {
		sendMessage(ctx, "أرسل صفحة أو لقطة من المانجا مع `.اسم مانجا` أو رد على صورة/ملصق بـ `.اسم مانجا`")
		return
	}

	go func() {
		// Query Manga indexes (#36 Madokami + #37 MangaDex) + AnimeTrace + Broad 2D DBs concurrently
		var mangaDBRes, broadRes []sauceNAOResult
		var traceHints []animeTraceMatch
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			mangaDBRes, _ = querySauceNAO(imgData, filename, []int{36, 37})
		}()
		go func() {
			defer wg.Done()
			broadRes, _ = querySauceNAO(imgData, filename, []int{9, 5, 21, 25, 26, 28, 41})
		}()
		go func() {
			defer wg.Done()
			traceHints = queryAnimeTraceConfident(imgData, filename)
		}()
		wg.Wait()

		// Strict confidence gates to prevent unrelated random results
		if len(mangaDBRes) > 0 && (mangaDBRes[0].Similarity >= 56 || (!mangaDBRes[0].Hidden && mangaDBRes[0].Similarity >= 50)) {
			sendMessage(ctx, formatSauceResultMessage("المانجا", mangaDBRes[0], "MANGA"))
			return
		}

		if len(broadRes) > 0 && broadRes[0].Similarity >= 68 {
			sendMessage(ctx, formatSauceResultMessage("المانجا / العمل", broadRes[0], "MANGA"))
			return
		}

		if len(traceHints) > 0 {
			best := traceHints[0]
			enWork, arWork, meta := resolveEnglishAndArabic(best.Work, "MANGA")
			mdTitle, mdURL := lookupMangaDexByTitle(enWork)
			if mdTitle != "" && (enWork == "" || containsCJK(enWork)) {
				enWork = mdTitle
				arWork = translateSafe(enWork, "ar")
			}
			if enWork == "" {
				enWork = best.Work
			}

			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("*المانجا / العمل:* %s\n", enWork))
			if arWork != "" && !strings.EqualFold(arWork, enWork) {
				sb.WriteString(fmt.Sprintf("*الاسم بالعربي:* %s\n", arWork))
			}
			if best.Character != "" {
				if chEn := translateSafe(best.Character, "en"); chEn != "" {
					sb.WriteString(fmt.Sprintf("*الشخصية:* %s\n", chEn))
				}
			}
			if mdURL != "" {
				sb.WriteString(fmt.Sprintf("*MangaDex:* %s\n", mdURL))
			} else if meta != nil && meta.SiteURL != "" {
				sb.WriteString(fmt.Sprintf("*الرابط:* %s\n", meta.SiteURL))
			}
			sendMessage(ctx, strings.TrimSpace(sb.String()))
			return
		}

		sendMessage(ctx, "ما لقيت تطابق مؤكد لهذه الصفحة. جرب إرسال صفحة كاملة أوضح أو غير مقصوصة بشدة.")
	}()
}
