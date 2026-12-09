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
	"whatsapp-bot/internal/games"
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
	Kind     string     `json:"kind"` // "text", "photo", "video", "audio", "voice", "document", "sticker", "album"
	Text     string     `json:"text,omitempty"`
	FileB64  string     `json:"file_b64,omitempty"`
	Filename string     `json:"filename,omitempty"`
	Albums   [][]string `json:"albums,omitempty"`
}

type DispatchResponse struct {
	Handled     bool                `json:"handled"`
	ExpectReply bool                `json:"expect_reply,omitempty"`
	EditLast    bool                `json:"edit_last,omitempty"`
	Items       []DispatchMediaItem `json:"items,omitempty"`
}

type userbotPending struct {
	Kind       string // "pin_type", "quran_juz", "quran_surah", "manga_source", "manga_query", "manga_pick", "manga_ch", "book_source", "book_query", "novel_pick", "conv_target", "aki", "xo", "chess"
	Query      string
	Source     string
	Count      int
	Juz        int
	Manga      []commands.MangaCandidate
	MangaTitle string
	Chapters   []commands.MangaChapterCandidate
	MangaPage  int
	MangaLang  string
	Novels     []commands.NovelCandidate
	ConvData   []byte
	ConvName   string
	Aki        *commands.AkiCleanState
	XO         *games.XOGame
	Chess      *games.ChessGame
}

var (
	ubPendingMu sync.Mutex
	ubPending   = make(map[string]userbotPending)

	ubMailMu sync.Mutex
	ubMail   = make(map[string]tgTempMailSession)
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

func promptItem(s string) DispatchResponse {
	return DispatchResponse{Handled: true, ExpectReply: true, Items: []DispatchMediaItem{{Kind: "text", Text: s}}}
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

func clearUserbotPending(chatID string) {
	ubPendingMu.Lock()
	delete(ubPending, chatID)
	ubPendingMu.Unlock()
}

// DispatchUserbotCommand executes any bot command from a Telegram Userbot and returns structured media/text items (zero emojis).
func DispatchUserbotCommand(req DispatchRequest) DispatchResponse {
	rawText := strings.TrimSpace(req.Text)
	if rawText == "" {
		return DispatchResponse{}
	}

	// Check interactive pending state first (when user replies with numbers/choices)
	ubPendingMu.Lock()
	pend, hasPend := ubPending[req.ChatID]
	ubPendingMu.Unlock()

	if hasPend && !strings.HasPrefix(rawText, ".") && !strings.HasPrefix(rawText, "/") {
		clean := strings.TrimSpace(strings.TrimPrefix(rawText, "/"))
		switch pend.Kind {
		case "pin_type":
			aspectMap := map[string]string{"1": "icon", "2": "banner", "3": "wallpaper", "4": "gif", "5": "video"}
			if aspect, ok := aspectMap[clean]; ok {
				clearUserbotPending(req.ChatID)
				return fetchUserbotPinterestCategory(pend.Query, aspect, pend.Count)
			}
		case "quran_juz":
			if j, err := strconv.Atoi(clean); err == nil && j >= 1 && j <= 30 {
				surahs, err := commands.GetQuranJuzSurahs(j)
				if err != nil {
					clearUserbotPending(req.ChatID)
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
				sb.WriteString("\nأرسل رقم السورة (أو 0 لتحميل الجزء كاملاً):")
				return promptItem(sb.String())
			}
		case "quran_surah":
			if n, err := strconv.Atoi(clean); err == nil {
				clearUserbotPending(req.ChatID)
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
		case "manga_pick":
			if idx, err := strconv.Atoi(clean); err == nil && idx >= 1 && idx <= len(pend.Manga) {
				chosen := pend.Manga[idx-1]
				chapters, err := commands.FetchMangaChaptersClean(chosen)
				if err != nil {
					clearUserbotPending(req.ChatID)
					return textItem(err.Error())
				}
				ubPendingMu.Lock()
				ubPending[req.ChatID] = userbotPending{Kind: "manga_ch", MangaTitle: chosen.Title, Chapters: chapters, MangaPage: 0}
				ubPendingMu.Unlock()
				return promptItem(formatUserbotMangaChaptersPage(chosen.Title, chapters, "", 0))
			}
		case "manga_ch":
			low := strings.ToLower(clean)
			switch low {
			case "التالي", "بعد", "next":
				ubPendingMu.Lock()
				pend.MangaPage++
				ubPending[req.ChatID] = pend
				ubPendingMu.Unlock()
				return promptItem(formatUserbotMangaChaptersPage(pend.MangaTitle, pend.Chapters, pend.MangaLang, pend.MangaPage))
			case "السابق", "قبل", "prev":
				ubPendingMu.Lock()
				if pend.MangaPage > 0 {
					pend.MangaPage--
				}
				ubPending[req.ChatID] = pend
				ubPendingMu.Unlock()
				return promptItem(formatUserbotMangaChaptersPage(pend.MangaTitle, pend.Chapters, pend.MangaLang, pend.MangaPage))
			case "عربي", "ar":
				ubPendingMu.Lock()
				pend.MangaLang = "ar"
				pend.MangaPage = 0
				ubPending[req.ChatID] = pend
				ubPendingMu.Unlock()
				return promptItem(formatUserbotMangaChaptersPage(pend.MangaTitle, pend.Chapters, "ar", 0))
			case "انجليزي", "إنجليزي", "en":
				ubPendingMu.Lock()
				pend.MangaLang = "en"
				pend.MangaPage = 0
				ubPending[req.ChatID] = pend
				ubPendingMu.Unlock()
				return promptItem(formatUserbotMangaChaptersPage(pend.MangaTitle, pend.Chapters, "en", 0))
			case "الكل", "all":
				ubPendingMu.Lock()
				pend.MangaLang = ""
				pend.MangaPage = 0
				ubPending[req.ChatID] = pend
				ubPendingMu.Unlock()
				return promptItem(formatUserbotMangaChaptersPage(pend.MangaTitle, pend.Chapters, "", 0))
			}
			if idx, err := strconv.Atoi(clean); err == nil && idx >= 1 && idx <= len(pend.Chapters) {
				ch := pend.Chapters[idx-1]
				pdfBytes, fname, err := commands.BuildMangaChapterPDFBytes(pend.MangaTitle, ch)
				if err != nil {
					return promptItem(err.Error())
				}
				return DispatchResponse{Handled: true, ExpectReply: true, Items: []DispatchMediaItem{{
					Kind:     "document",
					FileB64:  base64.StdEncoding.EncodeToString(pdfBytes),
					Filename: fname,
					Text:     fmt.Sprintf("%s — Ch %s (أرسل رقم فصل آخر أو التالي/السابق)", pend.MangaTitle, ch.Chapter),
				}}}
			}
		case "manga_source":
			srcMap := map[string]string{
				"1": "teamx", "2": "weebcentral", "3": "mangadex",
				"4": "mangapill", "5": "mangaslayer", "6": "mangamello", "7": "all",
			}
			if src, ok := srcMap[clean]; ok {
				if pend.Query != "" {
					clearUserbotPending(req.ChatID)
					return runUserbotMangaSearch(req.ChatID, src, pend.Query)
				}
				ubPendingMu.Lock()
				pend.Kind = "manga_query"
				pend.Source = src
				ubPending[req.ChatID] = pend
				ubPendingMu.Unlock()
				return promptItem(fmt.Sprintf("[ المصدر: %s ]\n----------------------\nأرسل الآن اسم المانجا أو المانهوا للبحث فيه:", src))
			}
		case "manga_query":
			clearUserbotPending(req.ChatID)
			return runUserbotMangaSearch(req.ChatID, pend.Source, rawText)
		case "book_source":
			srcMap := map[string]string{"1": "archive", "2": "openlibrary", "3": "all"}
			if src, ok := srcMap[clean]; ok {
				if pend.Query != "" {
					clearUserbotPending(req.ChatID)
					return runUserbotBookSearch(req.ChatID, src, pend.Query)
				}
				ubPendingMu.Lock()
				pend.Kind = "book_query"
				pend.Source = src
				ubPending[req.ChatID] = pend
				ubPendingMu.Unlock()
				return promptItem(fmt.Sprintf("[ المصدر: %s ]\n----------------------\nأرسل الآن اسم الكتاب أو الرواية للبحث فيه:", src))
			}
		case "book_query":
			clearUserbotPending(req.ChatID)
			return runUserbotBookSearch(req.ChatID, pend.Source, rawText)
		case "conv_target":
			tMap := map[string]string{"1": "docx", "2": "pptx", "3": "pdf", "4": "xlsx", "5": "images", "6": "canva", "7": "compress"}
			target := clean
			if mapped, ok := tMap[clean]; ok {
				target = mapped
			}
			clearUserbotPending(req.ChatID)
			return runUserbotConvert(pend.ConvData, pend.ConvName, target)
		case "novel_pick":
			if idx, err := strconv.Atoi(clean); err == nil && idx >= 1 && idx <= len(pend.Novels) {
				clearUserbotPending(req.ChatID)
				chosen := pend.Novels[idx-1]
				parts, err := commands.BuildNovelPDFParts(chosen)
				if err != nil || len(parts) == 0 {
					if err != nil {
						return textItem(err.Error())
					}
					return textItem("تعذر تحميل الكتاب.")
				}
				var items []DispatchMediaItem
				for i, fp := range parts {
					capTxt := chosen.Title
					if len(parts) > 1 {
						capTxt = fmt.Sprintf("%s — الجزء %d من %d", chosen.Title, i+1, len(parts))
					}
					items = append(items, DispatchMediaItem{
						Kind:     "document",
						FileB64:  base64.StdEncoding.EncodeToString(fp.Data),
						Filename: fp.Filename,
						Text:     capTxt,
					})
				}
				return DispatchResponse{Handled: true, Items: items}
			}
		case "aki":
			if pend.Aki == nil {
				clearUserbotPending(req.ChatID)
				break
			}
			if pend.Aki.Guessing {
				if clean == "1" || clean == "نعم" || clean == "صح" {
					clearUserbotPending(req.ChatID)
					return textItem("تم الفوز. شكراً للعبك مع أكيناتور.")
				}
				if clean == "2" || clean == "لا" || clean == "غلط" {
					if err := commands.ResumeAkinatorClean(pend.Aki); err != nil {
						clearUserbotPending(req.ChatID)
						return textItem(err.Error())
					}
					return promptItem(formatUserbotAkiQuestion(pend.Aki))
				}
			}
			ansMap := map[string]string{
				"1": "0", "نعم": "0",
				"2": "1", "لا": "1",
				"3": "2", "لا اعلم": "2",
				"4": "3", "ممكن": "3", "من الممكن": "3",
				"5": "4", "الظاهر لا": "4",
			}
			if code, ok := ansMap[strings.ToLower(clean)]; ok {
				if err := commands.AnswerAkinatorClean(pend.Aki, code); err != nil {
					clearUserbotPending(req.ChatID)
					return textItem(err.Error())
				}
				if pend.Aki.Guessing {
					txt := fmt.Sprintf("[ تخمين أكيناتور ]\n----------------------\n%s\n%s\n\nهل إجابتي صحيحة؟\n1. نعم\n2. لا", pend.Aki.GuessName, pend.Aki.GuessDesc)
					if pend.Aki.GuessImg != "" {
						if img, err := pinterest.DownloadImage(pend.Aki.GuessImg); err == nil && len(img) > 100 {
							return DispatchResponse{Handled: true, ExpectReply: true, Items: []DispatchMediaItem{
								{Kind: "photo", FileB64: base64.StdEncoding.EncodeToString(img), Filename: "aki.jpg", Text: txt},
							}}
						}
					}
					return promptItem(txt)
				}
				return promptItem(formatUserbotAkiQuestion(pend.Aki))
			}
		case "xo_diff":
			diff := ""
			switch strings.ToLower(clean) {
			case "1", "سهل", "easy":
				diff = "easy"
			case "2", "متوسط", "medium":
				diff = "medium"
			case "3", "مستحيل", "صعب", "hard":
				diff = "hard"
			}
			if diff != "" {
				g := games.NewXOGame("ai", 0)
				g.Difficulty = diff
				ubPendingMu.Lock()
				ubPending[req.ChatID] = userbotPending{Kind: "xo", XO: g}
				ubPendingMu.Unlock()
				return DispatchResponse{Handled: true, ExpectReply: true, EditLast: true, Items: []DispatchMediaItem{{Kind: "text", Text: formatUserbotXOBoard(g)}}}
			}
		case "chess_elo":
			elo, err := strconv.Atoi(strings.TrimSpace(clean))
			if err != nil || elo < 300 || elo > 2500 {
				return promptItem("أرسل رقم ELO صحيح بين 400 و 2400 (مثال: 1200):")
			}
			g := games.NewChessGame("ai", 0)
			g.ELO = elo
			ubPendingMu.Lock()
			ubPending[req.ChatID] = userbotPending{Kind: "chess", Chess: g}
			ubPendingMu.Unlock()
			caption := fmt.Sprintf("[ شطرنج — %s (ELO %d) ]\n----------------------\nدورك (الأبيض) — أرسل نقلتك بصيغة UCI مثل: e2e4\n(أو .انسحاب للإنهاء)", games.DifficultyLabelForELO(elo), elo)
			if pngBytes, err := g.RenderBoardPNG(); err == nil && len(pngBytes) > 0 {
				return DispatchResponse{Handled: true, ExpectReply: true, Items: []DispatchMediaItem{
					{Kind: "photo", FileB64: base64.StdEncoding.EncodeToString(pngBytes), Filename: "chess.png", Text: caption},
				}}
			}
			return promptItem(caption)
		case "xo":
			if clean == "انسحاب" || clean == "خروج" || clean == "الغاء" || clean == "إلغاء" {
				clearUserbotPending(req.ChatID)
				return textItem("تم إنهاء لعبة X - O.")
			}
			if pos, err := strconv.Atoi(clean); err == nil && pos >= 1 && pos <= 9 && pend.XO != nil {
				if !pend.XO.Play(pos - 1) {
					return promptItem("هذه الخانة مشغولة، اختر رقماً متاحاً من 1 إلى 9:")
				}
				if pend.XO.Winner == "" && pend.XO.Mode == "ai" && pend.XO.Turn == "O" {
					if aiPos := pend.XO.BestAIMove(); aiPos >= 0 {
						pend.XO.Play(aiPos)
					}
				}
				if pend.XO.Winner != "" {
					clearUserbotPending(req.ChatID)
					return DispatchResponse{Handled: true, ExpectReply: false, EditLast: true, Items: []DispatchMediaItem{{Kind: "text", Text: formatUserbotXOBoard(pend.XO)}}}
				}
				ubPendingMu.Lock()
				ubPending[req.ChatID] = pend
				ubPendingMu.Unlock()
				return DispatchResponse{Handled: true, ExpectReply: true, EditLast: true, Items: []DispatchMediaItem{{Kind: "text", Text: formatUserbotXOBoard(pend.XO)}}}
			}
		case "chess":
			if clean == "انسحاب" || clean == "خروج" || clean == "الغاء" || clean == "إلغاء" {
				clearUserbotPending(req.ChatID)
				return textItem("تم إنهاء مباراة الشطرنج.")
			}
			if pend.Chess != nil {
				uci := strings.ReplaceAll(strings.ToLower(clean), " ", "")
				if !pend.Chess.PlayUCI(uci) {
					return promptItem("نقلة غير قانونية. أرسل النقلة بصيغة UCI مثل: e2e4 (أو .انسحاب للإنهاء)")
				}
				if pend.Chess.Status == "" {
					if m, ok := pend.Chess.BestMoveForELO(pend.Chess.ELO); ok {
						pend.Chess.MakeMove(m)
					}
				}
				expect := pend.Chess.Status == ""
				if !expect {
					clearUserbotPending(req.ChatID)
				} else {
					ubPendingMu.Lock()
					ubPending[req.ChatID] = pend
					ubPendingMu.Unlock()
				}
				caption := fmt.Sprintf("[ شطرنج — ELO %d ]\n----------------------\n", pend.Chess.ELO)
				if !expect {
					caption += "انتهت المباراة (" + pend.Chess.Status + ")"
				} else if pend.Chess.InCheck(pend.Chess.Turn) {
					caption += "كش ملك! دورك (الأبيض) — أرسل نقلتك مثل: e2e4"
				} else {
					caption += "دورك (الأبيض) — أرسل نقلتك مثل: e2e4"
				}
				if pngBytes, err := pend.Chess.RenderBoardPNG(); err == nil && len(pngBytes) > 0 {
					return DispatchResponse{Handled: true, ExpectReply: expect, EditLast: true, Items: []DispatchMediaItem{
						{Kind: "photo", FileB64: base64.StdEncoding.EncodeToString(pngBytes), Filename: "chess.png", Text: caption},
					}}
				}
				return DispatchResponse{Handled: true, ExpectReply: expect, EditLast: true, Items: []DispatchMediaItem{
					{Kind: "text", Text: caption},
				}}
			}
		}
	}

	cmd, arg := normalizeTelegramCommand(rawText)
	if !strings.HasPrefix(cmd, ".") && !strings.HasPrefix(cmd, "/") {
		return DispatchResponse{}
	}

	switch cmd {
	case ".اوامر", ".أوامر", "/start", "/menu", "/help":
		clearUserbotPending(req.ChatID)
		return textItem(`[ BAYMAX // TELEGRAM ]
----------------------
[ 01 ] الميديا وبنتريست
  • .تحميل [رابط أو اسم] — تحميل فيديو (يوتيوب / تيك توك / انستا)
  • .mp3 — تحويل فيديو إلى MP3 (بالرد)
  • .بينتريست [بحث] [عدد] — بحث صور وGIF وفيديو من بينتريست

[ 02 ] المانجا والكتب والروايات
  • .مانجا / .مانهاوا [اسم] — اختيار المصدر أولاً ثم البحث وقراءة الفصول PDF
  • .كتاب / .رواية [اسم] — اختيار المصدر وتحميل الكتب PDF (مع تقسيم الكتب >48MB تلقائياً)

[ 03 ] الملصقات والحزم والخطوط
  • .ملصق / .ملصق دائري / .ملصق شفاف / .لصورة
  • .بيكسل ارت [دقة] / .سكيتش
  • .قائمة الخطوط / .خط [رقم] [نص إنجليزي]

[ 04 ] الروابط و QR
  • .qr [نص] / .فك qr (بالرد)
  • .فحص [رابط] / .اختصار [رابط] / .فك اختصار [رابط]

[ 05 ] الألعاب
  • .شطرنج — لعبة الشطرنج بلوحة احترافية وذكاء اصطناعي
  • .اكس او — لعبة X-O التفاعلية
  • .اكيناتور — لعبة تخمين الشخصيات

[ 06 ] القسم الديني
  • .قران — الـ 30 جزء والسور PDF
  • .سورة [اسم] / .تفسير [سورة] [آية]
  • .اسماء الله / .حديث / .قائمة الاحاديث / .مواعيد صلاة [مدينة]

[ 07 ] الأدوات المميزة وتحويل الملفات
  • .تحويل [word/pptx/pdf/xlsx/صور/canva] — تحويل المستندات والملفات (بالرد على الملف)
  • .ويكيبيديا [موضوع] — ملخص موسوعي مفصل مع صورة
  • .طقس [مدينة] — حالة الطقس
  • .ايميل / .فحص ايميل — بريد مؤقت وصندوق الوارد`)

	// Section 01: Media & Pinterest
	case ".بينتريست", ".بحث", "/pin":
		if arg == "" {
			return textItem("اكتب كلمة البحث، مثال: .بينتريست anime 4")
		}
		q, c := parseQueryAndTrailCount(arg, 4, 12)
		ubPendingMu.Lock()
		ubPending[req.ChatID] = userbotPending{Kind: "pin_type", Query: q, Count: c}
		ubPendingMu.Unlock()
		return promptItem(fmt.Sprintf("[ بينتريست — %s ]\n----------------------\n1. Icons\n2. Banner\n3. Wallpaper\n4. GIF\n5. Video\n\nأرسل الرقم المطلوب (1-5):", q))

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

	// Section 02: Manga & Books/Novels (with Source Picker)
	case ".مانجا", ".مانهاوا", ".مانهوا", "/manga", "/manhwa":
		ubPendingMu.Lock()
		ubPending[req.ChatID] = userbotPending{Kind: "manga_source", Query: arg}
		ubPendingMu.Unlock()
		return promptItem("[ المانجا والمانهوا — اختر المصدر ]\n----------------------\n1. Team-X (عربي — كل الفصول)\n2. WeebCentral (إنجليزي — كل الفصول)\n3. MangaDex (عربي / إنجليزي)\n4. MangaPill (إنجليزي)\n5. Manga Slayer\n6. Manga Mello\n7. الكل (بحث شامل)\n\nأرسل رقم المصدر (1-7):")

	case ".كتاب", ".رواية", "/book", "/novel":
		ubPendingMu.Lock()
		ubPending[req.ChatID] = userbotPending{Kind: "book_source", Query: arg}
		ubPendingMu.Unlock()
		return promptItem("[ الكتب والروايات — اختر المصدر ]\n----------------------\n1. Archive.org (PDF)\n2. OpenLibrary\n3. الكل (بحث شامل)\n\nأرسل رقم المصدر (1-3):")

	case ".تحويل", ".محول", "/convert":
		media, name, ok := getMediaBytes(&req)
		if !ok {
			return textItem(commands.FormatConverterHelpText())
		}
		if strings.TrimSpace(arg) == "" {
			ubPendingMu.Lock()
			ubPending[req.ChatID] = userbotPending{Kind: "conv_target", ConvData: media, ConvName: name}
			ubPendingMu.Unlock()
			return promptItem(fmt.Sprintf("[ محول الملفات — %s ]\n----------------------\n1. Word (DOCX)\n2. PowerPoint (PPTX)\n3. PDF\n4. Excel (XLSX)\n5. صور (ZIP)\n6. Canva (PPTX)\n7. ضغط PDF\n\nأرسل رقم الصيغة أو اسمها:", name))
		}
		return runUserbotConvert(media, name, arg)

	// Section 03: Stickers, Effects & Fonts
	case ".ملصق", "/sticker", ".زرف", ".سرقة", "/steal":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صورة.")
		}
		webpData, err := stickers.GenerateSticker(media, false, "BAYMAX", "Telegram")
		if err != nil {
			return textItem("تعذر تحويل الصورة إلى ملصق.")
		}
		return fileItem("sticker", "sticker.webp", webpData, "")

	case ".ملصق دائري", ".دائري", "/circlesticker":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صورة.")
		}
		webpData, err := commands.CircleStickerBytes(media)
		if err != nil {
			return textItem(err.Error())
		}
		return fileItem("sticker", "circle.webp", webpData, "")

	case ".ملصق شفاف", ".تفريغ", "/nobgsticker":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على صورة.")
		}
		webpData, err := commands.TransparentBGStickerBytes(media)
		if err != nil {
			return textItem(err.Error())
		}
		return fileItem("sticker", "cutout.webp", webpData, "")

	case ".لصورة", "/toimg":
		media, _, ok := getMediaBytes(&req)
		if !ok {
			return textItem("يرجى الرد على ملصق.")
		}
		pngBytes, err := commands.StickerToPNGBytes(media)
		if err != nil {
			return textItem("تعذر تحويل الملصق إلى صورة.")
		}
		return fileItem("photo", "sticker.png", pngBytes, "")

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

	// Section 04: Links & QR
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

	case ".فحص", ".فحص رابط", "/check":
		if arg == "" {
			return textItem("أرسل الرابط بعد .فحص")
		}
		return textItem(commands.InspectURLClean(arg, true))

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

	// Section 05: Games (Akinator)
	case ".اكيناتور", ".أكيناتور", ".مارد", ".المارد", "/akinator":
		state, err := commands.StartAkinatorClean()
		if err != nil {
			return textItem(err.Error())
		}
		ubPendingMu.Lock()
		ubPending[req.ChatID] = userbotPending{Kind: "aki", Aki: state}
		ubPendingMu.Unlock()
		return promptItem(formatUserbotAkiQuestion(state))

	case ".ايقاف_اكيناتور", ".انسحاب":
		clearUserbotPending(req.ChatID)
		return textItem("تم إنهاء اللعبة الحالية.")

	case ".اكس", ".اكس او", ".xo", "/xo":
		ubPendingMu.Lock()
		ubPending[req.ChatID] = userbotPending{Kind: "xo_diff"}
		ubPendingMu.Unlock()
		return promptItem("[ X - O — اختر الصعوبة ]\n----------------------\n1. سهل\n2. متوسط\n3. مستحيل\n\nأرسل الرقم (1 أو 2 أو 3):")

	case ".شطرنج", "/chess":
		ubPendingMu.Lock()
		ubPending[req.ChatID] = userbotPending{Kind: "chess_elo"}
		ubPendingMu.Unlock()
		return promptItem("[ الشطرنج الاحترافي ]\n----------------------\nاكتب مستوى الـ ELO الذي تريده من 400 إلى 2400 (مثال: 1200):")

	// Section 06: Religious (NO Seerah)
	case ".قران", ".قرآن", "/quran":
		ubPendingMu.Lock()
		ubPending[req.ChatID] = userbotPending{Kind: "quran_juz"}
		ubPendingMu.Unlock()
		return promptItem("[ القرآن الكريم — الـ 30 جزء ]\n----------------------\nأرسل رقم الجزء (من 1 إلى 30) لعرض سوره أو تحميله PDF:")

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

	case ".قائمة الاحاديث":
		cats := commands.GetHadithCategoriesClean()
		var sb strings.Builder
		sb.WriteString("[ أقسام الأحاديث الشريفة ]\n----------------------\n")
		for i, c := range cats {
			if i >= 40 {
				break
			}
			sb.WriteString(fmt.Sprintf("%d. %s (%s)\n", c.Index, c.Title, c.Count))
		}
		sb.WriteString("\nلجلب حديث من قسم معين اكتب: .حديث [رقم القسم]")
		return textItem(sb.String())

	case ".حديث", "/hadith":
		idx, _ := strconv.Atoi(strings.TrimSpace(arg))
		h, err := commands.FetchHadithClean(idx)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(h)

	case ".مواعيد صلاة", ".مواعيد الصلاة", "/prayer":
		if arg == "" {
			arg = "Riyadh"
		}
		res, err := commands.FetchPrayerClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(res)

	// Section 07: Dedicated Special Tools (Wikipedia Enhanced, Weather, TempMail)
	case ".ويكيبيديا", ".ويكي", ".من هو", ".من هي", "/wiki":
		if arg == "" {
			return textItem("اكتب اسم الموضوع بعد الأمر، مثال: .ويكيبيديا ابن سينا")
		}
		res, err := commands.FetchWikiRich(arg, "", "")
		if err != nil {
			return textItem(err.Error())
		}
		body := fmt.Sprintf("[ %s ]\n----------------------\n%s", res.Title, res.Extract)
		if res.PageURL != "" {
			body += "\n\nالرابط: " + res.PageURL
		}
		if len(res.Alternatives) > 0 {
			body += "\n\nمقالات ذات صلة:"
			for i, a := range res.Alternatives {
				if i >= 3 {
					break
				}
				body += "\n  • " + a.Title
			}
		}
		if res.ThumbURL != "" {
			if img, err := pinterest.DownloadImage(res.ThumbURL); err == nil && len(img) > 100 {
				return DispatchResponse{Handled: true, Items: []DispatchMediaItem{
					{Kind: "photo", FileB64: base64.StdEncoding.EncodeToString(img), Filename: "wiki.jpg", Text: "[ " + res.Title + " ]"},
					{Kind: "text", Text: body},
				}}
			}
		}
		return textItem(body)

	case ".طقس", "/weather":
		if arg == "" {
			return textItem("اكتب اسم المدينة، مثال: .طقس الرياض")
		}
		res, err := commands.FetchWeatherClean(arg)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(res)

	case ".ايميل", ".إيميل", "/tempmail":
		addr, token, err := commands.CreateTempMailClean()
		if err != nil {
			return textItem(err.Error())
		}
		ubMailMu.Lock()
		ubMail[req.ChatID] = tgTempMailSession{Address: addr, Token: token}
		ubMailMu.Unlock()
		return textItem(fmt.Sprintf("[ البريد المؤقت ]\n----------------------\n%s\n\nلقراءة الرسائل وأكواد التفعيل الواردة اكتب: .فحص ايميل", addr))

	case ".فحص ايميل":
		ubMailMu.Lock()
		sess, ok := ubMail[req.ChatID]
		ubMailMu.Unlock()
		if !ok {
			return textItem("لا يوجد بريد مؤقت نشط، أنشئ بريداً أولاً عبر: .ايميل")
		}
		inbox, err := commands.CheckTempMailInboxClean(sess.Token)
		if err != nil {
			return textItem(err.Error())
		}
		return textItem(fmt.Sprintf("[ صندوق الوارد — %s ]\n----------------------\n%s", sess.Address, inbox))
	}
	return DispatchResponse{}
}

func formatUserbotAkiQuestion(s *commands.AkiCleanState) string {
	return fmt.Sprintf("[ أكيناتور — السؤال %d ]\n----------------------\n%s\n\n1. نعم\n2. لا\n3. لا أعلم\n4. من المحتمل\n5. الظاهر لا\n(أو .انسحاب للإنهاء)", s.Step, s.Question)
}

func formatUserbotXOBoard(g *games.XOGame) string {
	cell := func(i int) string {
		if g.Board[i] == "" {
			return strconv.Itoa(i + 1)
		}
		return g.Board[i]
	}
	var sb strings.Builder
	sb.WriteString("[ X - O — لعبة إكس أو ]\n----------------------\n")
	sb.WriteString(fmt.Sprintf(" %s | %s | %s \n---+---+---\n %s | %s | %s \n---+---+---\n %s | %s | %s \n",
		cell(0), cell(1), cell(2),
		cell(3), cell(4), cell(5),
		cell(6), cell(7), cell(8),
	))
	sb.WriteString("----------------------\n")
	switch g.Winner {
	case "X":
		sb.WriteString("انتهت المباراة: فزت (X)!")
	case "O":
		sb.WriteString("انتهت المباراة: فاز الذكاء الاصطناعي (O)!")
	case "draw":
		sb.WriteString("انتهت المباراة: تعادل!")
	default:
		sb.WriteString("دورك (" + g.Turn + ") — أرسل رقم الخانة من 1 إلى 9 (أو .انسحاب للإنهاء)")
	}
	return sb.String()
}

func formatUserbotMangaChaptersPage(title string, chapters []commands.MangaChapterCandidate, lang string, page int) string {
	const pageSize = 25
	var filtered []commands.MangaChapterCandidate
	for _, ch := range chapters {
		if lang != "" && lang != "all" && !strings.EqualFold(ch.Lang, lang) {
			continue
		}
		filtered = append(filtered, ch)
	}
	total := len(filtered)
	if total == 0 {
		return "[ قائمة الفصول ]\n----------------------\nلا توجد فصول مطابقة للفلتر الحالي."
	}
	totalPages := (total + pageSize - 1) / pageSize
	if page < 0 {
		page = 0
	}
	if page >= totalPages {
		page = totalPages - 1
	}
	start := page * pageSize
	end := start + pageSize
	if end > total {
		end = total
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[ %s ] — صفحة %d/%d (%d فصل)\n----------------------\n", title, page+1, totalPages, total))
	for i := start; i < end; i++ {
		ch := filtered[i]
		num := ch.Chapter
		if num == "" {
			num = strconv.Itoa(i + 1)
		}
		langTag := strings.ToUpper(ch.Lang)
		if langTag == "" {
			langTag = "EN"
		}
		line := fmt.Sprintf("%d. فصل %s [%s]", i+1, num, langTag)
		if ch.Title != "" {
			line += " — " + ch.Title
		}
		sb.WriteString(line + "\n")
	}
	sb.WriteString("----------------------\nأرسل رقم الفصل للتحميل (أو: التالي / السابق / عربي / انجليزي / الكل)")
	return sb.String()
}

func fetchUserbotPinterestCategory(query, aspect string, count int) DispatchResponse {
	suffixMap := map[string]string{"icon": " icons", "banner": " banner", "wallpaper": " wallpaper"}
	var pins []pinterest.PinResult
	switch aspect {
	case "gif":
		pins = pinterest.SearchPinterestGifs(query, count)
	case "video":
		pins = pinterest.SearchPinterestMedia(query, ".mp4", count)
	default:
		pins, _ = pinterest.SearchPinterest(query+suffixMap[aspect], aspect, count, "")
	}
	if len(pins) == 0 {
		return textItem("لم يتم العثور على نتائج.")
	}
	if aspect == "gif" {
		var items []DispatchMediaItem
		for _, p := range pins {
			if len(items) >= count {
				break
			}
			raw, err := pinterest.DownloadImage(p.URL)
			if err != nil || len(raw) < 200 {
				continue
			}
			fname := "pin.gif"
			if strings.HasSuffix(strings.ToLower(p.URL), ".mp4") {
				fname = "pin.mp4"
			}
			items = append(items, DispatchMediaItem{Kind: "video", FileB64: base64.StdEncoding.EncodeToString(raw), Filename: fname})
		}
		if len(items) == 0 {
			return textItem("تعذر تحميل صور GIF من بينتريست.")
		}
		return DispatchResponse{Handled: true, Items: items}
	}
	if aspect == "video" {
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
		imgs := downloadURLsConcurrently(urls, len(urls))
		var b64s []string
		for _, img := range imgs {
			b64s = append(b64s, base64.StdEncoding.EncodeToString(img))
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
	var urls []string
	for _, p := range pins {
		if len(urls) >= count || len(urls) >= 10 {
			break
		}
		urls = append(urls, p.URL)
	}
	imgs := downloadURLsConcurrently(urls, 10)
	var b64s []string
	for _, data := range imgs {
		b64s = append(b64s, base64.StdEncoding.EncodeToString(data))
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

func runUserbotMangaSearch(chatID, source, query string) DispatchResponse {
	items, err := commands.SearchMangaBySourceClean(source, query)
	if err != nil {
		return textItem(err.Error())
	}
	ubPendingMu.Lock()
	ubPending[chatID] = userbotPending{Kind: "manga_pick", Source: source, Manga: items}
	ubPendingMu.Unlock()
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[ نتائج %s — %s ]\n----------------------\n", source, query))
	for i, it := range items {
		meta := it.Status
		if it.Year > 0 {
			meta = fmt.Sprintf("%s - %d", meta, it.Year)
		}
		sb.WriteString(fmt.Sprintf("%d. %s (%s)\n", i+1, it.Title, meta))
	}
	sb.WriteString("\nأرسل رقم العمل لعرض الفصول:")
	return promptItem(sb.String())
}

func runUserbotBookSearch(chatID, source, query string) DispatchResponse {
	items, err := commands.SearchNovelsBySourceClean(source, query)
	if err != nil {
		return textItem(err.Error())
	}
	ubPendingMu.Lock()
	ubPending[chatID] = userbotPending{Kind: "novel_pick", Source: source, Novels: items}
	ubPendingMu.Unlock()
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[ الكتب والروايات (%s) — %s ]\n----------------------\n", source, query))
	for i, it := range items {
		if it.Creator != "" && strings.ToLower(it.Creator) != "unknown" {
			sb.WriteString(fmt.Sprintf("%d. %s — %s\n", i+1, it.Title, it.Creator))
		} else {
			sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, it.Title))
		}
	}
	sb.WriteString("\nأرسل رقم الكتاب لتحميله PDF:")
	return promptItem(sb.String())
}

func runUserbotConvert(data []byte, filename, target string) DispatchResponse {
	outParts, err := commands.ConvertDocumentBytes(data, filename, target)
	if err != nil {
		return textItem(err.Error())
	}
	var items []DispatchMediaItem
	for _, p := range outParts {
		items = append(items, DispatchMediaItem{
			Kind:     "document",
			FileB64:  base64.StdEncoding.EncodeToString(p.Data),
			Filename: p.Filename,
			Text:     "تم التحويل: " + p.Filename,
		})
	}
	return DispatchResponse{Handled: true, Items: items}
}

// StartBridgeServer starts the local HTTP JSON bridge for the Telethon Userbot.
func StartBridgeServer(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/dispatch", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 70*1024*1024))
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
