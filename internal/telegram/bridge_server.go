package telegram

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"whatsapp-bot/internal/commands"
	"whatsapp-bot/internal/pinterest"
	"whatsapp-bot/internal/stickers"
)

type DispatchRequest struct {
	Text      string `json:"text"`
	ChatID    string `json:"chat_id"`
	MediaB64  string `json:"media_b64,omitempty"`
	MediaName string `json:"media_name,omitempty"`
}

type DispatchMediaItem struct {
	Kind     string   `json:"kind"` // "text", "photo", "video", "audio", "voice", "document", "sticker", "album"
	Text     string   `json:"text,omitempty"`
	FileB64  string   `json:"file_b64,omitempty"`
	Filename string   `json:"filename,omitempty"`
	Albums   [][]string `json:"albums,omitempty"`
}

type DispatchResponse struct {
	Handled bool                `json:"handled"`
	Items   []DispatchMediaItem `json:"items,omitempty"`
}

type userbotPending struct {
	Kind  string // "pin_type", "pin_match_count", "quran_juz", "quran_surah"
	Query string
	Count int
	Juz   int
}

var (
	ubPendingMu sync.Mutex
	ubPending   = make(map[string]userbotPending)
)

func getMediaBytes(req *DispatchRequest) ([]byte, string, bool) {
	if strings.TrimSpace(req.MediaB64) == "" {
		return nil, "", false
	}
	b, err := base64.StdEncoding.DecodeString(req.MediaB64)
	if err != nil || len(b) == 0 {
		return nil, "", false
	}
	name := req.MediaName
	if name == "" {
		name = "media.bin"
	}
	return b, name, true
}

func textItem(s string) DispatchResponse {
	return DispatchResponse{Handled: true, Items: []DispatchMediaItem{{Kind: "text", Text: s}}}
}

func fileItem(kind, filename string, data []byte, caption string) DispatchResponse {
	return DispatchResponse{
		Handled: true,
		Items: []DispatchMediaItem{{
			Kind:     kind,
			FileB64:  base64.StdEncoding.EncodeToString(data),
			Filename: filename,
			Text:     caption,
		}},
	}
}

// DispatchUserbotCommand executes any bot command from a Telegram Userbot and returns structured media/text items (emoji-free).
func DispatchUserbotCommand(req DispatchRequest) DispatchResponse {
	rawText := strings.TrimSpace(req.Text)
	if rawText == "" {
		return DispatchResponse{}
	}

	// Check interactive pending state (for numeric replies like 1..6, 2..5, Juz 1..30)
	ubPendingMu.Lock()
	pend, hasPend := ubPending[req.ChatID]
	ubPendingMu.Unlock()

	if hasPend && !strings.HasPrefix(rawText, ".") && !strings.HasPrefix(rawText, "/") {
		cleanNum := strings.TrimSpace(strings.TrimPrefix(rawText, "/"))
		if pend.Kind == "pin_type" {
			aspectMap := map[string]string{"1": "icon", "2": "banner", "3": "wallpaper", "5": "gif", "6": "video"}
			if cleanNum == "4" {
				ubPendingMu.Lock()
				pend.Kind = "pin_match_count"
				ubPending[req.ChatID] = pend
				ubPendingMu.Unlock()
				return textItem(fmt.Sprintf("[ التطقيم ]\n----------------------\nالبحث: %s\nالعدد المطلوب: %d\n\nأرسل عدد الأشخاص من 2 إلى 5:", pend.Query, pend.Count))
			}
			if aspect, ok := aspectMap[cleanNum]; ok {
				ubPendingMu.Lock()
				delete(ubPending, req.ChatID)
				ubPendingMu.Unlock()
				return fetchUserbotPinterestCategory(pend.Query, aspect, pend.Count)
			}
		} else if pend.Kind == "pin_match_count" {
			if n := pinterest.ParseMatchingCount(cleanNum); n >= 2 && n <= 5 {
				ubPendingMu.Lock()
				delete(ubPending, req.ChatID)
				ubPendingMu.Unlock()
				return fetchUserbotMatchingAlbums(req.ChatID, pend.Query, n, pend.Count)
			}
		} else if pend.Kind == "quran_juz" {
			if j, err := strconv.Atoi(cleanNum); err == nil && j >= 1 && j <= 30 {
				surahs, err := commands.GetQuranJuzSurahs(j)
				if err != nil {
					return textItem("تعذر جلب سور الجزء المطلوب.")
				}
				ubPendingMu.Lock()
				ubPending[req.ChatID] = userbotPending{Kind: "quran_surah", Juz: j}
				ubPendingMu.Unlock()
				var sb strings.Builder
				sb.WriteString(fmt.Sprintf("[ الجزء %d — اختر السورة ]\n----------------------\n", j))
				sb.WriteString("0. تحميل الجزء كاملاً (PDF)\n")
				for _, s := range surahs {
					sb.WriteString(fmt.Sprintf("%d. سورة %s (%d آية)\n", s.Number, s.Arabic, s.Ayahs))
				}
				sb.WriteString("\nأرسل رقم السورة (أو 0 لتحميل الجزء كاملاً).")
				return textItem(sb.String())
			}
		} else if pend.Kind == "quran_surah" {
			if n, err := strconv.Atoi(cleanNum); err == nil {
				ubPendingMu.Lock()
				delete(ubPending, req.ChatID)
				ubPendingMu.Unlock()
				if n == 0 {
					pdfBytes, fname, err := commands.BuildJuzPDFBytes(pend.Juz)
					if err != nil {
						return textItem("تعذر إنشاء ملف PDF للجزء.")
					}
					return fileItem("document", fname, pdfBytes, fmt.Sprintf("الجزء %d من القرآن الكريم", pend.Juz))
				}
				pdfBytes, fname, err := commands.BuildSurahPDFBytes(strconv.Itoa(n))
				if err != nil {
					return textItem("تعذر إنشاء ملف PDF للسورة.")
				}
				return fileItem("document", fname, pdfBytes, "")
			}
		}
	}

	cmd, arg := normalizeTelegramCommand(rawText)
	if !strings.HasPrefix(cmd, ".") && !strings.HasPrefix(cmd, "/") {
		return DispatchResponse{}
	}

	switch cmd {
	case ".اوامر", ".أوامر", "/start", "/menu", "/help":
		return textItem(`[ BAYMAX // TELEGRAM USERBOT ]
----------------------
[ 01 ] الميديا والتحميل
  • .تحميل [رابط/اسم] — تحميل فيديو (يوتيوب / تيك توك / انستا)
  • .اغنية [اسم/رابط] — تحميل MP3
  • .ليركس [اسم] — كلمات الأغنية مع الغلاف
  • .اسم الاغنية — معرفة الأغنية (بالرد)
  • .mp3 / .كتم / .كاريوكي / .اكابيلا — معالجة الصوت والفيديو

[ 02 ] بينتريست والتطقيم
  • .بينتريست [بحث] [عدد] — بحث تفاعلي (1-6)
  • .تطقيم [بحث] [2-5] — تطقيمات مجمعة في ألبوم
  • .فوريو — مقترحات عشوائية

[ 03 ] القرآن والتفسير والأنمي
  • .قران — الـ 30 جزء والسور PDF
  • .سورة [اسم] — تحميل السورة PDF
  • .تفسير [سورة] [آية] — التفسير الميسر
  • .اسماء الله / .سيرة [حدث]
  • .اسم انمي / .اسم مانجا (بالرد على صورة)

[ 04 ] الصوتيات والصور والروابط
  • .فويس [نص] — نص إلى بصمة صوتية
  • .نص — تفريغ الصوت/الفيديو لنص (بالرد)
  • .ترجم [لغة] [نص] — ترجمة فورية
  • .ملصق / .بيكسل ارت / .سكيتش / .pdf (بالرد على صورة)
  • .qr [نص] / .فك qr
  • .اختصار / .فك اختصار / .فحص رابط [رابط]

[ 05 ] الأدوات العامة وإدارة القروب
  • .ويكيبيديا [موضوع] / .طقس [مدينة] / .مواعيد صلاة [مدينة] / .توقيت [مدينة]
  • .قائمة الخطوط / .خط [رقم] [نص] / .ايميل
  • .حذف [عدد] / .طرد / .ميوت / .فك ميوت / .منشن الكل`)

	case ".بينتريست", ".بحث", "/pin":
		if arg == "" {
			return textItem("اكتب كلمة البحث، مثال: .بينتريست anime 4")
		}
		q, c := parseQueryAndTrailCount(arg, 4, 12)
		ubPendingMu.Lock()
		ubPending[req.ChatID] = userbotPending{Kind: "pin_type", Query: q, Count: c}
		ubPendingMu.Unlock()
		return textItem(fmt.Sprintf("[ بينتريست — %s ]\n----------------------\n1. Icons\n2. Banner\n3. Wallpaper\n4. Matching Icons (تطقيم)\n5. GIF\n6. Video\n\nأرسل الرقم المطلوب (1-6):", q))

	case ".تطقيم", "/match":
		q, n := pinterest.ParseMatchingQueryAndCount(arg)
		if q == "" && arg == "" {
			q = "anime"
		}
		return fetchUserbotMatchingAlbums(req.ChatID, q, n, 1)

	case ".فوريو", "/foryou":
		pins := pinterest.ForYouPinterest("all")
		return buildAlbumFromPins(pins, 4, "[ مقترحات بينتريست ]")

	case ".تحميل", "/dl":
		if arg == "" {
			return textItem("أرسل الرابط أو اسم المقطع بعد الأمر.")
		}
		target := arg
		if !strings.HasPrefix(strings.ToLower(target), "http") {
			target = "ytsearch1:" + target
		}
		fp, _, _, _, cleanup, errMsg := commands.DownloadMediaCore(target, "video", "")
		defer cleanup()
		if errMsg != "" {
			return textItem(errMsg)
		}
		data, err := os.ReadFile(fp)
		if err != nil {
			return textItem("تعذر قراءة ملف الفيديو.")
		}
		return fileItem("video", "video.mp4", data, "")

	case ".اغنية", ".أغنية", "/song":
		if arg == "" {
			return textItem("اكتب اسم الأغنية أو الرابط بعد الأمر.")
		}
		target := arg
		if !strings.HasPrefix(strings.ToLower(target), "http") {
			target = "ytsearch1:" + target
		}
		fp, _, _, _, cleanup, errMsg := commands.DownloadMediaCore(target, "audio", arg)
		defer cleanup()
		if errMsg != "" {
			return textItem(errMsg)
		}
		data, err := os.ReadFile(fp)
		if err != nil {
			return textItem("تعذر قراءة الملف الصوتي.")
		}
		return fileItem("audio", "song.mp3", data, arg)

	case ".ليركس", ".كلمات", "/lyrics":
		if arg == "" {
			return textItem("اكتب اسم الأغنية بعد الأمر.")
		}
		title, artist, album, lyrics, coverURL, err := commands.FetchLyricsClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		header := fmt.Sprintf("[ %s — %s ]\n----------------------\n", title, artist)
		if album != "" {
			header += "الألبوم: " + album + "\n\n"
		}
		var items []DispatchMediaItem
		if coverURL != "" {
			if img, err := pinterest.DownloadImage(coverURL); err == nil && len(img) > 100 {
				items = append(items, DispatchMediaItem{Kind: "photo", FileB64: base64.StdEncoding.EncodeToString(img), Filename: "cover.jpg", Text: header})
				header = ""
			}
		}
		items = append(items, DispatchMediaItem{Kind: "text", Text: header + lyrics})
		return DispatchResponse{Handled: true, Items: items}

	case ".ويكيبيديا", ".ويكي", ".من هو", ".من هي", "/wiki":
		if arg == "" {
			return textItem("اكتب اسم الموضوع بعد الأمر.")
		}
		title, desc, extract, pageURL, thumbURL, err := commands.FetchWikiClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		body := fmt.Sprintf("[ %s ]\n----------------------\n", title)
		if desc != "" {
			body += desc + "\n\n"
		}
		body += extract
		if pageURL != "" {
			body += "\n\nالرابط: " + pageURL
		}
		if thumbURL != "" {
			if img, err := pinterest.DownloadImage(thumbURL); err == nil && len(img) > 100 {
				return DispatchResponse{Handled: true, Items: []DispatchMediaItem{
					{Kind: "photo", FileB64: base64.StdEncoding.EncodeToString(img), Filename: "wiki.jpg", Text: "[ " + title + " ]"},
					{Kind: "text", Text: body},
				}}
			}
		}
		return textItem(body)

	case ".طقس", "/weather":
		if arg == "" {
			return textItem("اكتب اسم المدينة بعد الأمر.")
		}
		res, err := commands.FetchWeatherClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(res)

	case ".مواعيد صلاة", ".مواعيد الصلاة", "/prayer":
		if arg == "" {
			arg = "Riyadh"
		}
		res, err := commands.FetchPrayerClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(res)

	case ".توقيت", "/time":
		if arg == "" {
			arg = "Riyadh"
		}
		res, err := commands.FetchCurrentTimeClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(res)

	case ".قران", ".قرآن", "/quran":
		ubPendingMu.Lock()
		ubPending[req.ChatID] = userbotPending{Kind: "quran_juz"}
		ubPendingMu.Unlock()
		return textItem("[ القرآن الكريم — الـ 30 جزء ]\n----------------------\nأرسل رقم الجزء (من 1 إلى 30) لعرض سوره أو تحميله PDF:")

	case ".سورة", "/surah":
		if arg == "" {
			return textItem("اكتب اسم السورة أو رقمها، مثال: .سورة الكهف")
		}
		pdfBytes, fname, err := commands.BuildSurahPDFBytes(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return fileItem("document", fname, pdfBytes, "")

	case ".تفسير", "/tafsir":
		res, err := commands.FetchTafsirClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(res)

	case ".اسماء الله", ".أسماء الله", "/asma":
		return textItem(commands.FetchAsmaAlHusnaClean())

	case ".سيرة", ".السيرة", "/seerah":
		res, err := commands.FetchSeerahClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(res)

	case ".فويس", "/tts":
		if arg == "" {
			return textItem("اكتب النص بعد الأمر.")
		}
		mp3Bytes, err := commands.SynthesizeTTSBytes(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return fileItem("voice", "voice.mp3", mp3Bytes, "")

	case ".نص", ".تفريغ", "/stt":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على رسالة صوتية أو فيديو.")
		}
		txt, err := commands.TranscribeMediaBytes(media, "ar")
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(txt)

	case ".ترجم", "/tr":
		targetLang := "ar"
		textToTrans := arg
		if fields := strings.Fields(arg); len(fields) >= 2 && len(fields[0]) <= 3 {
			targetLang = strings.ToLower(fields[0])
			textToTrans = strings.TrimSpace(arg[len(fields[0]):])
		}
		if textToTrans == "" {
			return textItem("اكتب النص أو رد على رسالة لترجمتها.")
		}
		tr, err := commands.TranslateText(textToTrans, targetLang)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(tr)

	case ".qr", "/qr":
		if arg == "" {
			return textItem("اكتب النص أو الرابط بعد .qr")
		}
		pngBytes, err := commands.EncodeQRBytes(arg)
		if err != nil {
			return textItem("تعذر إنشاء QR.")
		}
		return fileItem("photo", "qr.png", pngBytes, "")

	case ".فك qr", "/unqr":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صورة QR.")
		}
		res, err := commands.DecodeQRBytes(media)
		if err != nil || len(res) == 0 {
			return textItem("لم يتم العثور على رمز QR واضح.")
		}
		return textItem("[ محتوى QR ]\n----------------------\n" + strings.Join(res, "\n"))

	case ".اختصار", "/short":
		if arg == "" {
			return textItem("أرسل الرابط بعد .اختصار")
		}
		short, err := commands.ShortenURLClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem("[ تم اختصار الرابط ]\n----------------------\n" + short)

	case ".فك اختصار", "/unshort":
		if arg == "" {
			return textItem("أرسل الرابط بعد .فك اختصار")
		}
		return textItem(commands.InspectURLClean(arg, false))

	case ".فحص رابط", "/check":
		if arg == "" {
			return textItem("أرسل الرابط بعد .فحص رابط")
		}
		return textItem(commands.InspectURLClean(arg, true))

	case ".ملصق", "/sticker":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صورة.")
		}
		webpData, err := stickers.GenerateSticker(media, false, "BAYMAX", "Telegram")
		if err != nil {
			return textItem("تعذر تحويل الصورة إلى ملصق.")
		}
		return fileItem("sticker", "sticker.webp", webpData, "")

	case ".بيكسل ارت", ".بيكسل آرت", ".بيكسل", "/pixel":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صورة.")
		}
		grid := 48
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n >= 16 && n <= 160 {
			grid = n
		}
		out, err := commands.ApplyPixelArtBytes(media, grid)
		if err != nil {
			return textItem("تعذر معالجة الصورة.")
		}
		return fileItem("photo", "pixel.png", out, "")

	case ".سكيتش", "/sketch":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صورة.")
		}
		out, err := commands.ApplyPencilSketchBytes(media)
		if err != nil {
			return textItem("تعذر معالجة الصورة.")
		}
		return fileItem("photo", "sketch.jpg", out, "")

	case ".pdf", "/pdf":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صورة.")
		}
		pdfBytes, err := commands.ImageBytesToPDF(media)
		if err != nil {
			return textItem(err.Error())
		}
		return fileItem("document", "image.pdf", pdfBytes, "")

	case ".اسم انمي", ".اسم الانمي", "/whoanime":
		media, fname, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على لقطة أنمي.")
		}
		return textItem(commands.IdentifyAnimeFromBytes(media, fname))

	case ".اسم مانجا", ".اسم المانجا", "/whomanga":
		media, fname, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صفحة مانجا.")
		}
		return textItem(commands.IdentifyMangaFromBytes(media, fname))

	case ".اسم الاغنية", ".اسم الأغنية", ".شازام", "/shazam":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صوت أو فيديو.")
		}
		return textItem(commands.IdentifySongFromBytes(media))

	case ".mp3", "/mp3":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على فيديو.")
		}
		out, err := commands.ExtractMP3FromVideoBytes(media)
		if err != nil {
			return textItem(err.Error())
		}
		return fileItem("audio", "extracted.mp3", out, "")

	case ".كتم", ".عزل", "/mutevid":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على فيديو.")
		}
		out, err := commands.MuteVideoBytes(media)
		if err != nil {
			return textItem(err.Error())
		}
		return fileItem("video", "muted.mp4", out, "")

	case ".كاريوكي", ".اكابيلا", ".أكابيلا", "/karaoke", "/acapella":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صوت أو فيديو.")
		}
		vocalsOnly := cmd == ".اكابيلا" || cmd == ".أكابيلا" || cmd == "/acapella"
		out, err := commands.SeparateKaraokeBytes(media, vocalsOnly)
		if err != nil {
			return textItem(err.Error())
		}
		return fileItem("audio", "processed.mp3", out, "")

	case ".قائمة الخطوط", ".الخطوط", "/fonts":
		return textItem(commands.FormatFontListClean())

	case ".خط", "/font":
		fields := strings.Fields(arg)
		if len(fields) < 2 {
			return textItem("اكتب رقم الخط ثم النص، مثال: .خط 1 Hello")
		}
		idx, _ := strconv.Atoi(fields[0])
		styled, err := commands.ApplyFontClean(idx, strings.TrimSpace(arg[len(fields[0]):]))
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(styled)

	case ".ايميل", ".إيميل", "/tempmail":
		addr, _, err := commands.CreateTempMailClean()
		if err != nil {
			return textItem(err.Error())
		}
		return textItem("[ البريد المؤقت ]\n----------------------\n" + addr)
	}
	return DispatchResponse{}
}

func fetchUserbotPinterestCategory(query, aspect string, count int) DispatchResponse {
	suffixMap := map[string]string{"icon": " icons", "banner": " banner", "wallpaper": " wallpaper"}
	var pins []pinterest.PinResult
	switch aspect {
	case "gif":
		pins = pinterest.SearchTenorGifs(query, count)
	case "video":
		pins = pinterest.SearchPinterestMedia(query, ".mp4", count)
	default:
		pins, _ = pinterest.SearchPinterest(query+suffixMap[aspect], aspect, count, "")
	}
	if len(pins) == 0 {
		return textItem("لم يتم العثور على نتائج.")
	}
	if aspect == "video" || aspect == "gif" {
		var items []DispatchMediaItem
		for _, p := range pins {
			if len(items) >= count {
				break
			}
			fp, _, _, _, cleanup, errMsg := commands.DownloadMediaCore(p.URL, "video", "")
			if errMsg == "" && fp != "" {
				if b, err := os.ReadFile(fp); err == nil {
					items = append(items, DispatchMediaItem{Kind: "video", FileB64: base64.StdEncoding.EncodeToString(b), Filename: "pin.mp4"})
				}
				cleanup()
			}
		}
		if len(items) == 0 {
			return textItem("تعذر تحميل المقاطع.")
		}
		return DispatchResponse{Handled: true, Items: items}
	}
	return buildAlbumFromPins(pins, count, "[ بينتريست — "+query+" ]")
}

func fetchUserbotMatchingAlbums(chatID, query string, peopleCount, setCount int) DispatchResponse {
	chatKey := "tgub:" + chatID
	seen := pinterest.GetSeenMatchingPins(chatKey)
	results, _ := pinterest.SearchPinterestMatchingSets(query, peopleCount, setCount, seen, "")
	if len(results) < 2 {
		return textItem("لم يتم العثور على منشورات تطقيم متعددة الصور.")
	}
	var groups [][]string
	idxByPin := make(map[string]int)
	for _, r := range results {
		if r.ID != "" {
			pinterest.RecordSeenMatchingPin(chatKey, r.ID)
		}
		key := r.ID
		if key == "" {
			key = "anon"
		}
		if idx, ok := idxByPin[key]; ok {
			groups[idx] = append(groups[idx], r.URL)
		} else {
			idxByPin[key] = len(groups)
			groups = append(groups, []string{r.URL})
		}
	}

	var albums [][]string
	for _, urls := range groups {
		var b64s []string
		for _, u := range urls {
			if data, err := pinterest.DownloadImage(u); err == nil && len(data) > 100 {
				b64s = append(b64s, base64.StdEncoding.EncodeToString(data))
			}
		}
		if len(b64s) >= 2 {
			albums = append(albums, b64s)
		}
	}
	if len(albums) == 0 {
		return textItem("تعذر تحميل صور التطقيم.")
	}
	return DispatchResponse{Handled: true, Items: []DispatchMediaItem{{
		Kind:   "album",
		Text:   fmt.Sprintf("[ تطقيم — %d أشخاص ]", peopleCount),
		Albums: albums,
	}}}
}

func buildAlbumFromPins(pins []pinterest.PinResult, count int, caption string) DispatchResponse {
	var b64s []string
	for _, p := range pins {
		if len(b64s) >= count || len(b64s) >= 10 {
			break
		}
		if data, err := pinterest.DownloadImage(p.URL); err == nil && len(data) > 100 {
			b64s = append(b64s, base64.StdEncoding.EncodeToString(data))
		}
	}
	if len(b64s) == 0 {
		return textItem("تعذر تحميل الصور.")
	}
	return DispatchResponse{Handled: true, Items: []DispatchMediaItem{{
		Kind:   "album",
		Text:   caption,
		Albums: [][]string{b64s},
	}}}
}

// StartBridgeServer starts the local HTTP JSON bridge for the Telethon Userbot.
func StartBridgeServer(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/dispatch", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 25*1024*1024))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req DispatchRequest
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp := DispatchUserbotCommand(req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	log.Printf("[Bridge] Listening on http://%s", addr)
	return http.ListenAndServe(addr, mux)
}
