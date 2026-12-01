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
	_ "golang.org/x/image/webp"
	"google.golang.org/protobuf/proto"
)

type mangaSearchItem struct {
	ID     string
	Title  string
	Status string
	Year   int
}

type mangaChapter struct {
	ID      string
	Chapter string
	Title   string
	Lang    string
	Pages   int
	Order   float64
}

type mangaSession struct {
	Step         int // 1 = choosing manga, 2 = choosing chapter
	Results      []mangaSearchItem
	Selected     mangaSearchItem
	Chapters     []mangaChapter
	PageOffset   int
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
	for _, lang := range []string{"ar", "en", "ja-ro", "ko-ro"} {
		if t := strings.TrimSpace(attrs.Title[lang]); t != "" {
			return t
		}
	}
	for _, alt := range attrs.AltTitles {
		if t := strings.TrimSpace(alt["en"]); t != "" {
			return t
		}
		if t := strings.TrimSpace(alt["ar"]); t != "" {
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

	// Parse selection number: "1", ".1", ".رقم 1", ".فصل 5"
	if sess.Step == 1 {
		numStr := strings.TrimPrefix(lower, ".رقم")
		numStr = strings.TrimPrefix(strings.TrimSpace(numStr), ".")
		num, err := strconv.Atoi(strings.TrimSpace(numStr))
		if err != nil || num < 1 || num > len(sess.Results) {
			return false
		}
		selected := sess.Results[num-1]
		go fetchMangaChapters(ctx, sessKey, selected)
		return true
	}

	if sess.Step == 2 {
		if lower == ".تالي" || lower == "تالي" {
			mangaMu.Lock()
			if sess.PageOffset+30 < len(sess.Chapters) {
				sess.PageOffset += 30
			} else {
				sess.PageOffset = 0
			}
			sess.LastActivity = time.Now()
			mangaMu.Unlock()
			sendChapterMenu(ctx, sess)
			return true
		}

		// Direct chapter number: ".فصل 12" or ".حلقة 12"
		if strings.HasPrefix(lower, ".فصل ") || strings.HasPrefix(lower, ".حلقة ") {
			arg := strings.TrimSpace(strings.SplitN(text, " ", 2)[1])
			var match *mangaChapter
			for i := range sess.Chapters {
				if sess.Chapters[i].Chapter == arg {
					match = &sess.Chapters[i]
					break
				}
			}
			if match == nil {
				sendMessage(ctx, fmt.Sprintf("الفصل `%s` غير موجود في القائمة المتاحة.", arg))
				return true
			}
			go downloadAndSendMangaChapter(ctx, sess.Selected.Title, *match)
			return true
		}

		// List index number: "1", ".1", ".رقم 1"
		numStr := strings.TrimPrefix(lower, ".رقم")
		numStr = strings.TrimPrefix(strings.TrimSpace(numStr), ".")
		num, err := strconv.Atoi(strings.TrimSpace(numStr))
		if err != nil || num < 1 || num > len(sess.Chapters) {
			return false
		}
		ch := sess.Chapters[num-1]
		go downloadAndSendMangaChapter(ctx, sess.Selected.Title, ch)
		return true
	}

	return false
}

func fetchMangaChapters(ctx *BotContext, sessKey string, selected mangaSearchItem) {
	var all []mangaChapter
	offset := 0
	for offset < 1500 {
		apiURL := fmt.Sprintf(
			"https://api.mangadex.org/manga/%s/feed?translatedLanguage%%5B%%5D=ar&translatedLanguage%%5B%%5D=en&order%%5Bchapter%%5D=asc&limit=500&offset=%d&contentRating%%5B%%5D=safe&contentRating%%5B%%5D=suggestive&contentRating%%5B%%5D=erotica",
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
					Chapter     string  `json:"chapter"`
					Title       string  `json:"title"`
					Lang        string  `json:"translatedLanguage"`
					Pages       int     `json:"pages"`
					ExternalURL *string `json:"externalUrl"`
				} `json:"attributes"`
			} `json:"data"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&feed)
		resp.Body.Close()
		if decErr != nil || len(feed.Data) == 0 {
			break
		}
		for _, c := range feed.Data {
			if c.Attributes.Pages <= 0 || (c.Attributes.ExternalURL != nil && *c.Attributes.ExternalURL != "") {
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

	// Deduplicate by chapter number (prefer Arabic, then most pages)
	byChap := make(map[string]mangaChapter)
	for _, c := range all {
		prev, exists := byChap[c.Chapter]
		if !exists {
			byChap[c.Chapter] = c
			continue
		}
		if c.Lang == "ar" && prev.Lang != "ar" {
			byChap[c.Chapter] = c
		} else if c.Lang == prev.Lang && c.Pages > prev.Pages {
			byChap[c.Chapter] = c
		}
	}

	deduped := make([]mangaChapter, 0, len(byChap))
	for _, c := range byChap {
		deduped = append(deduped, c)
	}
	sort.Slice(deduped, func(i, j int) bool {
		if deduped[i].Order != deduped[j].Order {
			return deduped[i].Order < deduped[j].Order
		}
		return deduped[i].Chapter < deduped[j].Chapter
	})

	mangaMu.Lock()
	sess := &mangaSession{
		Step:         2,
		Selected:     selected,
		Chapters:     deduped,
		PageOffset:   0,
		LastActivity: time.Now(),
	}
	mangaSessions[sessKey] = sess
	mangaMu.Unlock()

	sendChapterMenu(ctx, sess)
}

func sendChapterMenu(ctx *BotContext, sess *mangaSession) {
	start := sess.PageOffset
	end := start + 30
	if end > len(sess.Chapters) {
		end = len(sess.Chapters)
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("*%s* (%d فصل متاح)\n\n", sess.Selected.Title, len(sess.Chapters)))
	for i := start; i < end; i++ {
		c := sess.Chapters[i]
		label := fmt.Sprintf("%d. فصل %s [%s - %dص]", i+1, c.Chapter, strings.ToUpper(c.Lang), c.Pages)
		if c.Title != "" {
			label += " - " + c.Title
		}
		sb.WriteString(label + "\n")
	}
	sb.WriteString("\nاكتب رقم القائمة (مثال: `1`) أو رقم الفصل مباشرة (مثال: `.فصل 15`)")
	if len(sess.Chapters) > 30 {
		sb.WriteString("\nأو `.تالي` لعرض باقي الفصول")
	}
	sendMessage(ctx, sb.String())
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

	// Verify at least one page downloaded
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

func downloadAndSendMangaChapter(ctx *BotContext, mangaTitle string, ch mangaChapter) {
	defer debug.FreeOSMemory()

	resp, err := mangaHTTP.Get("https://api.mangadex.org/at-home/server/" + ch.ID)
	if err != nil {
		sendMessage(ctx, "تعذر جلب سيرفر صور الفصل.")
		return
	}
	defer resp.Body.Close()

	var atHome struct {
		BaseURL string `json:"baseUrl"`
		Chapter struct {
			Hash      string   `json:"hash"`
			Data      []string `json:"data"`
			DataSaver []string `json:"dataSaver"`
		} `json:"chapter"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&atHome); err != nil || atHome.BaseURL == "" {
		sendMessage(ctx, "تعذر قراءة بيانات صور الفصل.")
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
	fileName := fmt.Sprintf("%s - Ch %s.pdf", safeName, ch.Chapter)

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
