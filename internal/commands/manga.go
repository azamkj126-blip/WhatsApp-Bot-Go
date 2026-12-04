package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jung-kurt/gofpdf"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	_ "golang.org/x/image/webp"
	"google.golang.org/protobuf/proto"
)

const (
	mangaMenuMaxChars = 4200
)

type mangaSearchItem struct {
	ID     string
	Title  string
	Status string
	Year   int
}

type mangaChapter struct {
	ID        string
	BackupIDs []string
	Chapter   string
	Title     string
	Lang      string
	Pages     int
	Order     float64
}

type mangaChapterEntry struct {
	Chapter string
	Order   float64
	Ar      *mangaChapter
	En      *mangaChapter
}

func (e mangaChapterEntry) preferred() *mangaChapter {
	if e.Ar != nil {
		return e.Ar
	}
	return e.En
}

func (e mangaChapterEntry) langTag() string {
	switch {
	case e.Ar != nil && e.En != nil:
		return "AR/EN"
	case e.Ar != nil:
		return "AR"
	default:
		return "EN"
	}
}

type mangaSession struct {
	Step         int // 1 = choosing manga, 2 = choosing chapter, 3 = choosing language
	Results      []mangaSearchItem
	Selected     mangaSearchItem
	Chapters     []mangaChapterEntry // sorted latest -> oldest
	PageRanges   [][2]int            // [start, end) per page fitting WhatsApp message limit
	PageIndex    int
	MenuMsgID    types.MessageID
	Pending      *mangaChapterEntry
	LastActivity time.Time
}

var (
	mangaSessions = make(map[string]*mangaSession)
	mangaMu       sync.Mutex
	mangaHTTP     = &http.Client{Timeout: 20 * time.Second}
)

func pickMangaTitle(attrs struct {
	Title     map[string]string   `json:"title"`
	AltTitles []map[string]string `json:"altTitles"`
	Status    string              `json:"status"`
	Year      int                 `json:"year"`
}) string {
	for _, lang := range []string{"ar", "en"} {
		if t := strings.TrimSpace(attrs.Title[lang]); t != "" {
			return t
		}
	}
	for _, alt := range attrs.AltTitles {
		if t := strings.TrimSpace(alt["ar"]); t != "" {
			return t
		}
	}
	for _, alt := range attrs.AltTitles {
		if t := strings.TrimSpace(alt["en"]); t != "" {
			return t
		}
	}
	for _, lang := range []string{"ja-ro", "ko-ro"} {
		if t := strings.TrimSpace(attrs.Title[lang]); t != "" {
			return t
		}
	}
	for _, t := range attrs.Title {
		if strings.TrimSpace(t) != "" {
			return strings.TrimSpace(t)
		}
	}
	return "Unknown Manga"
}

func HandleMangaCommand(ctx *BotContext) {
	parts := strings.Fields(ctx.Text)
	if len(parts) < 2 {
		sendMessage(ctx, "اكتب اسم المانجا أو المانهوا بعد الأمر.\nمثال: `.مانجا solo leveling`")
		return
	}
	query := strings.TrimSpace(strings.Join(parts[1:], " "))

	go func() {
		apiURL := fmt.Sprintf(
			"https://api.mangadex.org/manga?title=%s&limit=10&hasAvailableChapters=true&availableTranslatedLanguage%%5B%%5D=en&availableTranslatedLanguage%%5B%%5D=ar&contentRating%%5B%%5D=safe&contentRating%%5B%%5D=suggestive&contentRating%%5B%%5D=erotica&order%%5BfollowedCount%%5D=desc",
			url.QueryEscape(query),
		)
		resp, err := mangaHTTP.Get(apiURL)
		if err != nil {
			sendMessage(ctx, "تعذر الاتصال بمصدر المانجا.")
			return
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
			sendMessage(ctx, "ما لقيت أي مانجا بهذا الاسم.")
			return
		}

		var items []mangaSearchItem
		var sb strings.Builder
		sb.WriteString("*نتائج المانجا / المانهوا:*\n\n")
		for i, d := range parsed.Data {
			title := pickMangaTitle(d.Attributes)
			items = append(items, mangaSearchItem{
				ID:     d.ID,
				Title:  title,
				Status: d.Attributes.Status,
				Year:   d.Attributes.Year,
			})
			meta := d.Attributes.Status
			if d.Attributes.Year > 0 {
				meta = fmt.Sprintf("%s - %d", meta, d.Attributes.Year)
			}
			sb.WriteString(fmt.Sprintf("%d. *%s* (%s)\n", i+1, title, meta))
		}
		sb.WriteString("\nاكتب رقم العمل (مثال: `1` أو `.رقم 1`)")

		sessKey := ctx.ChatID.String() + "_" + ctx.Sender.User
		mangaMu.Lock()
		mangaSessions[sessKey] = &mangaSession{
			Step:         1,
			Results:      items,
			LastActivity: time.Now(),
		}
		mangaMu.Unlock()

		sendMessage(ctx, sb.String())
	}()
}

func HandleMangaSession(ctx *BotContext) bool {
	text := strings.TrimSpace(ctx.Text)
	if text == "" {
		return false
	}

	sessKey := ctx.ChatID.String() + "_" + ctx.Sender.User
	mangaMu.Lock()
	sess := mangaSessions[sessKey]
	if sess != nil && time.Since(sess.LastActivity) > 20*time.Minute {
		delete(mangaSessions, sessKey)
		sess = nil
	}
	mangaMu.Unlock()

	if sess == nil {
		return false
	}

	lower := strings.ToLower(text)
	if lower == ".الغاء" || lower == ".إلغاء" {
		mangaMu.Lock()
		delete(mangaSessions, sessKey)
		mangaMu.Unlock()
		return true
	}

	if sess.Step == 1 {
		num, ok := parseSelectionIndex(lower)
		if !ok || num < 1 || num > len(sess.Results) {
			return false
		}
		selected := sess.Results[num-1]
		go fetchMangaChapters(ctx, sessKey, selected)
		return true
	}

	// Allow chapter pagination or selection even while Step == 3 if user picks a navigation command or new chapter
	if sess.Step == 3 && sess.Pending != nil {
		if choice := parseMangaLanguageChoice(lower); choice != "" {
			var chosen *mangaChapter
			if choice == "ar" && sess.Pending.Ar != nil {
				chosen = sess.Pending.Ar
			} else if choice == "en" && sess.Pending.En != nil {
				chosen = sess.Pending.En
			}
			if chosen != nil {
				mangaMu.Lock()
				title := sess.Selected.Title
				sess.Step = 2
				sess.Pending = nil
				sess.LastActivity = time.Now()
				mangaMu.Unlock()
				go downloadAndSendMangaChapter(ctx, title, *chosen)
				return true
			}
		}
	}

	if sess.Step == 2 || sess.Step == 3 {
		if lower == ".قبل" || lower == "قبل" {
			mangaMu.Lock()
			if sess.PageIndex+1 < len(sess.PageRanges) {
				sess.PageIndex++
			} else if len(sess.PageRanges) > 1 {
				sendMessage(ctx, "وصلت لأول الفصول (الأقدم).")
				sess.LastActivity = time.Now()
				mangaMu.Unlock()
				return true
			}
			sess.Step = 2
			sess.Pending = nil
			sess.LastActivity = time.Now()
			mangaMu.Unlock()
			go presentChapterMenu(ctx, sessKey, true)
			return true
		}

		if lower == ".بعد" || lower == "بعد" || lower == ".تالي" || lower == "تالي" {
			mangaMu.Lock()
			if sess.PageIndex > 0 {
				sess.PageIndex--
			} else if len(sess.PageRanges) > 1 {
				sendMessage(ctx, "أنت حالياً على أحدث الفصول.")
				sess.LastActivity = time.Now()
				mangaMu.Unlock()
				return true
			}
			sess.Step = 2
			sess.Pending = nil
			sess.LastActivity = time.Now()
			mangaMu.Unlock()
			go presentChapterMenu(ctx, sessKey, true)
			return true
		}

		// Direct chapter number: ".فصل 12" or ".حلقة 12"
		if strings.HasPrefix(lower, ".فصل ") || strings.HasPrefix(lower, ".حلقة ") {
			arg := strings.TrimSpace(strings.SplitN(text, " ", 2)[1])
			mangaMu.Lock()
			var match *mangaChapterEntry
			for i := range sess.Chapters {
				if sess.Chapters[i].Chapter == arg {
					cp := sess.Chapters[i]
					match = &cp
					break
				}
			}
			mangaMu.Unlock()
			if match == nil {
				sendMessage(ctx, fmt.Sprintf("الفصل `%s` غير موجود في القائمة المتاحة.", arg))
				return true
			}
			handleChapterSelection(ctx, sessKey, *match)
			return true
		}

		// List index number: "1", ".1", ".رقم 1"
		num, ok := parseSelectionIndex(lower)
		if !ok {
			return false
		}
		mangaMu.Lock()
		if num < 1 || num > len(sess.Chapters) {
			mangaMu.Unlock()
			return false
		}
		entry := sess.Chapters[num-1]
		mangaMu.Unlock()
		handleChapterSelection(ctx, sessKey, entry)
		return true
	}

	return false
}

func parseSelectionIndex(lower string) (int, bool) {
	numStr := strings.TrimPrefix(lower, ".رقم")
	numStr = strings.TrimPrefix(strings.TrimSpace(numStr), ".")
	num, err := strconv.Atoi(strings.TrimSpace(numStr))
	if err != nil {
		return 0, false
	}
	return num, true
}

func parseMangaLanguageChoice(lower string) string {
	clean := strings.TrimSpace(strings.TrimPrefix(lower, "."))
	switch clean {
	case "1", "عربي", "عربية", "العربية", "ar", "arabic":
		return "ar"
	case "2", "انجليزي", "إنجليزي", "انكليزي", "انجليزية", "إنجليزية", "en", "eng", "english":
		return "en"
	default:
		return ""
	}
}

func handleChapterSelection(ctx *BotContext, sessKey string, entry mangaChapterEntry) {
	if entry.Ar != nil && entry.En != nil {
		mangaMu.Lock()
		if sess := mangaSessions[sessKey]; sess != nil {
			cp := entry
			sess.Step = 3
			sess.Pending = &cp
			sess.LastActivity = time.Now()
		}
		mangaMu.Unlock()

		msg := fmt.Sprintf(
			"الفصل *%s* متوفر بلغتين، اختر اللغة المطلوبة:\n\n1. *عربي* (AR - %d صفحة)\n2. *إنجليزي* (EN - %d صفحة)\n\nأرسل `1` / `عربي` أو `2` / `انجليزي`",
			entry.Chapter, entry.Ar.Pages, entry.En.Pages,
		)
		sendMessage(ctx, msg)
		return
	}

	chosen := entry.preferred()
	if chosen == nil {
		return
	}

	mangaMu.Lock()
	title := ""
	if sess := mangaSessions[sessKey]; sess != nil {
		title = sess.Selected.Title
		sess.Step = 2
		sess.Pending = nil
		sess.LastActivity = time.Now()
	}
	mangaMu.Unlock()

	go downloadAndSendMangaChapter(ctx, title, *chosen)
}

func fetchMangaChapters(ctx *BotContext, sessKey string, selected mangaSearchItem) {
	var all []mangaChapter
	offset := 0
	for offset < 2000 {
		apiURL := fmt.Sprintf(
			"https://api.mangadex.org/manga/%s/feed?translatedLanguage%%5B%%5D=ar&translatedLanguage%%5B%%5D=en&order%%5Bchapter%%5D=desc&limit=500&offset=%d&contentRating%%5B%%5D=safe&contentRating%%5B%%5D=suggestive&contentRating%%5B%%5D=erotica",
			selected.ID, offset,
		)
		resp, err := mangaHTTP.Get(apiURL)
		if err != nil {
			break
		}
		var feed struct {
			Total int `json:"total"`
			Data  []struct {
				ID         string `json:"id"`
				Attributes struct {
					Chapter       string  `json:"chapter"`
					Title         string  `json:"title"`
					Lang          string  `json:"translatedLanguage"`
					Pages         int     `json:"pages"`
					ExternalURL   *string `json:"externalUrl"`
					IsUnavailable bool    `json:"isUnavailable"`
				} `json:"attributes"`
			} `json:"data"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&feed)
		resp.Body.Close()
		if decErr != nil || len(feed.Data) == 0 {
			break
		}
		for _, c := range feed.Data {
			if c.Attributes.Pages <= 0 || c.Attributes.IsUnavailable || (c.Attributes.ExternalURL != nil && *c.Attributes.ExternalURL != "") {
				continue
			}
			chNum := strings.TrimSpace(c.Attributes.Chapter)
			if chNum == "" {
				chNum = "0"
			}
			ord, _ := strconv.ParseFloat(chNum, 64)
			all = append(all, mangaChapter{
				ID:      c.ID,
				Chapter: chNum,
				Title:   strings.TrimSpace(c.Attributes.Title),
				Lang:    c.Attributes.Lang,
				Pages:   c.Attributes.Pages,
				Order:   ord,
			})
		}
		offset += len(feed.Data)
		if offset >= feed.Total {
			break
		}
	}

	if len(all) == 0 {
		sendMessage(ctx, "لا توجد فصول متاحة للتحميل لهذه المانجا.")
		return
	}

	entries := groupChaptersByLanguage(all)
	ranges := computeMangaPageRanges(selected.Title, entries, mangaMenuMaxChars)

	mangaMu.Lock()
	sess := &mangaSession{
		Step:         2,
		Selected:     selected,
		Chapters:     entries,
		PageRanges:   ranges,
		PageIndex:    0,
		LastActivity: time.Now(),
	}
	mangaSessions[sessKey] = sess
	mangaMu.Unlock()

	presentChapterMenu(ctx, sessKey, false)
}

// groupChaptersByLanguage preserves the best AR upload and best EN upload per chapter,
// keeping extra scanlation IDs as backups and sorting latest chapters first.
func groupChaptersByLanguage(all []mangaChapter) []mangaChapterEntry {
	byChap := make(map[string]*mangaChapterEntry)

	mergeVariant := func(dst **mangaChapter, cand mangaChapter) {
		if *dst == nil {
			cp := cand
			*dst = &cp
			return
		}
		cur := *dst
		if cand.Pages > cur.Pages {
			backups := append([]string{cur.ID}, cur.BackupIDs...)
			cp := cand
			cp.BackupIDs = backups
			*dst = &cp
		} else {
			cur.BackupIDs = append(cur.BackupIDs, cand.ID)
		}
	}

	for _, c := range all {
		entry, ok := byChap[c.Chapter]
		if !ok {
			entry = &mangaChapterEntry{
				Chapter: c.Chapter,
				Order:   c.Order,
			}
			byChap[c.Chapter] = entry
		}
		if c.Lang == "ar" {
			mergeVariant(&entry.Ar, c)
		} else if c.Lang == "en" {
			mergeVariant(&entry.En, c)
		}
	}

	entries := make([]mangaChapterEntry, 0, len(byChap))
	for _, e := range byChap {
		if e.Ar != nil || e.En != nil {
			entries = append(entries, *e)
		}
	}

	// Sort descending so latest chapters appear first
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Order != entries[j].Order {
			return entries[i].Order > entries[j].Order
		}
		return entries[i].Chapter > entries[j].Chapter
	})
	return entries
}

func formatMangaChapterLine(idx int, e mangaChapterEntry) string {
	pref := e.preferred()
	line := fmt.Sprintf("%d. فصل %s [%s - %dص]", idx+1, e.Chapter, e.langTag(), pref.Pages)
	if pref.Title != "" {
		tRunes := []rune(pref.Title)
		if len(tRunes) > 32 {
			line += " - " + string(tRunes[:32]) + "…"
		} else {
			line += " - " + pref.Title
		}
	}
	return line
}

// computeMangaPageRanges packs as many chapters per page as fit within maxChars.
func computeMangaPageRanges(mangaTitle string, entries []mangaChapterEntry, maxChars int) [][2]int {
	if len(entries) == 0 {
		return nil
	}
	// Reserve generous budget for header + footer hints so edits never overflow WhatsApp limits
	const overheadReserve = 360
	budget := maxChars - overheadReserve - len(mangaTitle)
	if budget < 800 {
		budget = 800
	}

	var ranges [][2]int
	start := 0
	for start < len(entries) {
		curChars := 0
		end := start
		for end < len(entries) {
			lineLen := len([]rune(formatMangaChapterLine(end, entries[end]))) + 1
			if end > start && curChars+lineLen > budget {
				break
			}
			curChars += lineLen
			end++
		}
		ranges = append(ranges, [2]int{start, end})
		start = end
	}
	return ranges
}

func buildChapterMenuText(sess *mangaSession) string {
	if len(sess.PageRanges) == 0 || sess.PageIndex < 0 || sess.PageIndex >= len(sess.PageRanges) {
		return ""
	}
	r := sess.PageRanges[sess.PageIndex]
	start, end := r[0], r[1]

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("*%s* (%d فصل متاح - صفحة %d/%d)\n", sess.Selected.Title, len(sess.Chapters), sess.PageIndex+1, len(sess.PageRanges)))
	if sess.PageIndex == 0 {
		sb.WriteString("_أحدث الفصول أولاً_\n\n")
	} else {
		sb.WriteString("\n")
	}

	for i := start; i < end; i++ {
		sb.WriteString(formatMangaChapterLine(i, sess.Chapters[i]))
		sb.WriteByte('\n')
	}

	sb.WriteString("\nاختر رقم القائمة (مثال: `1`) أو الفصل (`.فصل 15`)")
	var nav []string
	if sess.PageIndex+1 < len(sess.PageRanges) {
		nav = append(nav, "اكتب `.قبل` للفصول الأقدم")
	}
	if sess.PageIndex > 0 {
		nav = append(nav, "اكتب `.بعد` للفصول الأحدث")
	}
	if len(nav) > 0 {
		sb.WriteString("\n" + strings.Join(nav, "  |  "))
	}
	return sb.String()
}

func presentChapterMenu(ctx *BotContext, sessKey string, tryEdit bool) {
	mangaMu.Lock()
	sess := mangaSessions[sessKey]
	if sess == nil {
		mangaMu.Unlock()
		return
	}
	text := buildChapterMenuText(sess)
	menuMsgID := sess.MenuMsgID
	mangaMu.Unlock()

	if text == "" {
		return
	}

	if tryEdit && menuMsgID != "" {
		editPayload := ctx.Client.BuildEdit(ctx.ChatID, menuMsgID, &waProto.Message{
			ExtendedTextMessage: &waProto.ExtendedTextMessage{
				Text: proto.String(text),
			},
		})
		if _, err := ctx.Client.SendMessage(context.Background(), ctx.ChatID, editPayload); err == nil {
			return
		}
	}

	msg := &waProto.Message{
		ExtendedTextMessage: &waProto.ExtendedTextMessage{
			Text: proto.String(text),
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(ctx.Event.Info.ID),
				Participant:   proto.String(ctx.Event.Info.Sender.String()),
				QuotedMessage: ctx.Event.Message,
			},
		},
	}
	if resp, err := ctx.Client.SendMessage(context.Background(), ctx.ChatID, msg); err == nil {
		mangaMu.Lock()
		if s := mangaSessions[sessKey]; s != nil {
			s.MenuMsgID = resp.ID
		}
		mangaMu.Unlock()
	}
}

func downloadMangaPages(baseURL, hash string, files []string, useDataSaver bool) ([][]byte, error) {
	modeDir := "data"
	if useDataSaver {
		modeDir = "data-saver"
	}

	pages := make([][]byte, len(files))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)

	for i, fname := range files {
		wg.Add(1)
		go func(idx int, file string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			imgURL := fmt.Sprintf("%s/%s/%s/%s", strings.TrimRight(baseURL, "/"), modeDir, hash, file)
			for attempt := 0; attempt < 2; attempt++ {
				req, _ := http.NewRequest("GET", imgURL, nil)
				req.Header.Set("User-Agent", "WhatsAppBot-MangaReader/1.0")
				resp, err := mangaHTTP.Do(req)
				if err == nil && resp.StatusCode == 200 {
					data, rErr := io.ReadAll(resp.Body)
					resp.Body.Close()
					if rErr == nil && len(data) > 0 {
						pages[idx] = data
						return
					}
				} else if resp != nil {
					resp.Body.Close()
				}
			}
		}(i, fname)
	}
	wg.Wait()

	count := 0
	for _, p := range pages {
		if len(p) > 0 {
			count++
		}
	}
	if count == 0 {
		return nil, fmt.Errorf("no pages downloaded")
	}
	return pages, nil
}

func buildMangaPDF(pages [][]byte) ([]byte, error) {
	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.SetAutoPageBreak(false, 0)

	added := 0
	for i, raw := range pages {
		if len(raw) == 0 {
			continue
		}

		cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width == 0 || cfg.Height == 0 {
			continue
		}

		imgData := raw
		imgType := strings.ToUpper(format)

		// gofpdf supports JPEG, PNG, GIF; convert WebP (or anything else) to crisp JPEG
		if imgType != "JPEG" && imgType != "JPG" && imgType != "PNG" && imgType != "GIF" {
			decoded, _, dErr := image.Decode(bytes.NewReader(raw))
			if dErr != nil {
				continue
			}
			var jBuf bytes.Buffer
			if jErr := jpeg.Encode(&jBuf, decoded, &jpeg.Options{Quality: 90}); jErr != nil {
				continue
			}
			imgData = jBuf.Bytes()
			imgType = "JPEG"
		} else if imgType == "JPG" {
			imgType = "JPEG"
		}

		pageW := 210.0
		pageH := pageW * (float64(cfg.Height) / float64(cfg.Width))
		if pageH < 50 {
			pageH = 50
		}

		pdf.AddPageFormat("P", gofpdf.SizeType{Wd: pageW, Ht: pageH})
		imgName := fmt.Sprintf("p_%d", i)
		opt := gofpdf.ImageOptions{ImageType: imgType, ReadDpi: false}
		pdf.RegisterImageOptionsReader(imgName, opt, bytes.NewReader(imgData))
		pdf.ImageOptions(imgName, 0, 0, pageW, pageH, false, opt, 0, "")
		added++
	}

	if added == 0 {
		return nil, fmt.Errorf("no valid pages for PDF")
	}

	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type atHomeServerResp struct {
	BaseURL string `json:"baseUrl"`
	Chapter struct {
		Hash      string   `json:"hash"`
		Data      []string `json:"data"`
		DataSaver []string `json:"dataSaver"`
	} `json:"chapter"`
}

func fetchAtHomeServer(chapterIDs []string) (*atHomeServerResp, error) {
	var lastErr error
	for _, cid := range chapterIDs {
		resp, err := mangaHTTP.Get("https://api.mangadex.org/at-home/server/" + cid)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
			continue
		}
		var atHome atHomeServerResp
		decErr := json.NewDecoder(resp.Body).Decode(&atHome)
		resp.Body.Close()
		if decErr == nil && atHome.BaseURL != "" && (len(atHome.Chapter.Data) > 0 || len(atHome.Chapter.DataSaver) > 0) {
			return &atHome, nil
		}
		lastErr = decErr
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no chapter server available")
	}
	return nil, lastErr
}

func downloadAndSendMangaChapter(ctx *BotContext, mangaTitle string, ch mangaChapter) {
	defer debug.FreeOSMemory()

	candidateIDs := append([]string{ch.ID}, ch.BackupIDs...)
	atHome, err := fetchAtHomeServer(candidateIDs)
	if err != nil {
		sendMessage(ctx, "تعذر جلب سيرفر صور الفصل.")
		return
	}

	pages, err := downloadMangaPages(atHome.BaseURL, atHome.Chapter.Hash, atHome.Chapter.Data, false)
	if err != nil && len(atHome.Chapter.DataSaver) > 0 {
		pages, err = downloadMangaPages(atHome.BaseURL, atHome.Chapter.Hash, atHome.Chapter.DataSaver, true)
	}
	if err != nil {
		sendMessage(ctx, "فشل تحميل صفحات الفصل.")
		return
	}

	pdfBytes, err := buildMangaPDF(pages)
	pages = nil
	debug.FreeOSMemory()

	// If full quality exceeded 45MB, retry with data-saver to fit WhatsApp/Render limits
	if (err != nil || len(pdfBytes) > 45*1024*1024) && len(atHome.Chapter.DataSaver) > 0 {
		if dsPages, dsErr := downloadMangaPages(atHome.BaseURL, atHome.Chapter.Hash, atHome.Chapter.DataSaver, true); dsErr == nil {
			if dsPDF, bErr := buildMangaPDF(dsPages); bErr == nil {
				pdfBytes = dsPDF
				err = nil
			}
			dsPages = nil
			debug.FreeOSMemory()
		}
	}

	if err != nil || len(pdfBytes) == 0 {
		sendMessage(ctx, "فشل تجميع الفصل في ملف PDF.")
		return
	}

	if len(pdfBytes) > 55*1024*1024 {
		sendMessage(ctx, "حجم الفصل أكبر من الحد المسموح للرفع.")
		return
	}

	up, err := ctx.Client.Upload(context.Background(), pdfBytes, whatsmeow.MediaDocument)
	if err != nil {
		sendMessage(ctx, "فشل رفع ملف المانجا للواتساب.")
		return
	}

	safeName := strings.ReplaceAll(mangaTitle, "/", "-")
	if safeName == "" {
		safeName = "Manga"
	}
	fileName := fmt.Sprintf("%s - Ch %s [%s].pdf", safeName, ch.Chapter, strings.ToUpper(ch.Lang))

	docMsg := &waProto.DocumentMessage{
		URL:           proto.String(up.URL),
		DirectPath:    proto.String(up.DirectPath),
		MediaKey:      up.MediaKey,
		Mimetype:      proto.String("application/pdf"),
		FileEncSHA256: up.FileEncSHA256,
		FileSHA256:    up.FileSHA256,
		FileLength:    proto.Uint64(uint64(len(pdfBytes))),
		Title:         proto.String(fileName),
		FileName:      proto.String(fileName),
		ContextInfo: &waProto.ContextInfo{
			StanzaID:      proto.String(ctx.Event.Info.ID),
			Participant:   proto.String(ctx.Event.Info.Sender.String()),
			QuotedMessage: ctx.Event.Message,
		},
	}

	ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
		DocumentMessage: docMsg,
	})
}
