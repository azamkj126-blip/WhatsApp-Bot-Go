package telegram

import (
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"whatsapp-bot/internal/commands"
	"whatsapp-bot/internal/games"
	"whatsapp-bot/internal/pinterest"
	"whatsapp-bot/internal/stickers"
)

var reURLInText = regexp.MustCompile(`https?://[^\s<>"]+`)

type pinSession struct {
	Query  string
	Count  int
	ChatID int64
}

type tgStickerPackSession struct {
	SetName  string
	Title    string
	Created  bool
	Count    int
}

type tgMangaSession struct {
	Title      string
	Source     string
	CoverURL   string
	LangFilter string // "", "ar", "en"
	Results    []commands.MangaCandidate
	Chapters   []commands.MangaChapterCandidate
}

type tgNovelSession struct {
	Results []commands.NovelCandidate
}

type tgTempMailSession struct {
	Address string
	Token   string
}

type tgWikiAltEntry struct {
	Title string
	Lang  string
}

type tgPendingAction struct {
	Kind  string // "chess_elo", "set_username", "join_room", "invite_user", "manga_query", "book_query"
	Extra string // gameType, source, etc.
}

type tgConvertSession struct {
	Data     []byte
	Filename string
}

// Bot orchestrates Telegram Bot API updates with clickable inline buttons (zero emojis).
type Bot struct {
	Client        *Client
	botUsername   string
	mu            sync.RWMutex
	pinSessions   map[string]pinSession
	akiSessions   map[string]*commands.AkiCleanState
	xoSessions    map[string]*games.XOGame
	chessSess     map[string]*games.ChessGame
	chessMsgIDs   map[string]int64
	pendingAction map[int64]tgPendingAction
	mangaSess     map[string]*tgMangaSession
	novelSess     map[string]*tgNovelSession
	sourceQueries map[string]string
	convSess      map[string]tgConvertSession
	mailSess      map[string]tgTempMailSession
	packSess      map[int64]*tgStickerPackSession
	wikiAlts      map[string]tgWikiAltEntry
	pinRefresh    map[string]pinSession
}

// NewBot initializes a Bot instance with a Bot API token.
func NewBot(token string) *Bot {
	return &Bot{
		Client:        NewClient(token),
		pinSessions:   make(map[string]pinSession),
		akiSessions:   make(map[string]*commands.AkiCleanState),
		xoSessions:    make(map[string]*games.XOGame),
		chessSess:     make(map[string]*games.ChessGame),
		chessMsgIDs:   make(map[string]int64),
		pendingAction: make(map[int64]tgPendingAction),
		mangaSess:     make(map[string]*tgMangaSession),
		novelSess:     make(map[string]*tgNovelSession),
		sourceQueries: make(map[string]string),
		convSess:      make(map[string]tgConvertSession),
		mailSess:      make(map[string]tgTempMailSession),
		packSess:      make(map[int64]*tgStickerPackSession),
		wikiAlts:      make(map[string]tgWikiAltEntry),
		pinRefresh:    make(map[string]pinSession),
	}
}

// StartFromEnv starts the Telegram bot if TELEGRAM_BOT_TOKEN is set. Returns true if started.
func StartFromEnv() bool {
	tok := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if tok == "" {
		return false
	}
	b := NewBot(tok)
	b.RegisterCommands()
	go b.RunPolling()
	return true
}

func (b *Bot) ensureUsername() string {
	b.mu.RLock()
	u := b.botUsername
	b.mu.RUnlock()
	if u != "" {
		return u
	}
	if name, err := b.Client.GetMeUsername(); err == nil && name != "" {
		b.mu.Lock()
		b.botUsername = name
		b.mu.Unlock()
		return name
	}
	return ""
}

// RegisterCommands configures native "/" command hints in Telegram (admin commands intentionally omitted).
func (b *Bot) RegisterCommands() {
	b.ensureUsername()
	cmds := []BotCommand{
		{Command: "start", Description: "القائمة الرئيسية التفاعلية"},
		{Command: "menu", Description: "عرض جميع الأقسام بالأزرار"},
		{Command: "pin", Description: "بحث بينتريست بالأزرار (صور وGIF وفيديو)"},
		{Command: "dl", Description: "تحميل فيديو (يوتيوب / تيك توك / انستا)"},
		{Command: "mp3", Description: "تحويل الفيديو إلى MP3"},
		{Command: "manga", Description: "اختيار مصدر وقراءة المانجا PDF"},
		{Command: "book", Description: "اختيار مصدر وتحميل الكتب PDF"},
		{Command: "convert", Description: "تحويل PDF / Word / PPTX / Canva / صور"},
		{Command: "sticker", Description: "تحويل صورة/فيديو إلى ملصق"},
		{Command: "circlesticker", Description: "صنع ملصق دائري احترافي"},
		{Command: "nobgsticker", Description: "صنع ملصق شفاف بدون خلفية"},
		{Command: "newpack", Description: "إنشاء حزمة ملصقات رسمية"},
		{Command: "pixel", Description: "تحويل الصورة إلى Pixel Art"},
		{Command: "sketch", Description: "تحويل الصورة إلى رسم بالقلم"},
		{Command: "fonts", Description: "قائمة الخطوط الإنجليزية"},
		{Command: "qr", Description: "إنشاء رمز QR"},
		{Command: "unqr", Description: "قراءة رمز QR من صورة"},
		{Command: "check", Description: "فحص أمان الرابط والتحويلات"},
		{Command: "short", Description: "اختصار رابط طويل"},
		{Command: "unshort", Description: "كشف الوجهة الحقيقية للرابط"},
		{Command: "chess", Description: "لعبة شطرنج احترافية"},
		{Command: "xo", Description: "لعبة X-O التفاعلية"},
		{Command: "akinator", Description: "لعبة أكيناتور التفاعلية"},
		{Command: "quran", Description: "تصفح القرآن الكريم (30 جزء PDF)"},
		{Command: "tafsir", Description: "التفسير الميسر"},
		{Command: "hadith", Description: "حديث شريف مع الشرح"},
		{Command: "prayer", Description: "مواعيد الصلاة"},
		{Command: "wiki", Description: "ملخص ويكيبيديا مفصل"},
		{Command: "weather", Description: "حالة الطقس"},
		{Command: "tempmail", Description: "إنشاء بريد مؤقت وصندوق وارد"},
	}
	if err := b.Client.SetMyCommands(cmds); err != nil {
		log.Printf("[Telegram] setMyCommands warning: %v", err)
	}
}

// RunPolling runs the long-polling update loop.
func (b *Bot) RunPolling() {
	log.Println("[Telegram] Polling loop started.")
	var offset int64
	for {
		updates, err := b.Client.GetUpdates(offset, 30)
		if err != nil {
			log.Printf("[Telegram] getUpdates error: %v", err)
			time.Sleep(3 * time.Second)
			continue
		}
		for _, u := range updates {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			upd := u
			go b.HandleUpdate(&upd)
		}
	}
}

// HandleUpdate dispatches messages, callback queries, and inline queries.
func (b *Bot) HandleUpdate(u *Update) {
	if u.CallbackQuery != nil {
		b.handleCallback(u.CallbackQuery)
		return
	}
	if u.InlineQuery != nil {
		b.handleInlineQuery(u.InlineQuery)
		return
	}
	if u.Message != nil {
		b.handleMessage(u.Message)
	}
}

func downloadURLsConcurrently(urls []string, limit int) [][]byte {
	if limit > 0 && len(urls) > limit {
		urls = urls[:limit]
	}
	results := make([][]byte, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Add(1)
		go func(idx int, imgURL string) {
			defer wg.Done()
			if data, err := pinterest.DownloadImage(imgURL); err == nil && len(data) > 100 {
				results[idx] = data
			}
		}(i, u)
	}
	wg.Wait()
	var out [][]byte
	for _, d := range results {
		if len(d) > 0 {
			out = append(out, d)
		}
	}
	return out
}

func (b *Bot) savePinSession(chatID int64, query string, count int) string {
	id := strconv.FormatInt(time.Now().UnixNano(), 36)
	b.mu.Lock()
	b.pinSessions[id] = pinSession{Query: query, Count: count, ChatID: chatID}
	if len(b.pinSessions) > 300 {
		for k := range b.pinSessions {
			delete(b.pinSessions, k)
			if len(b.pinSessions) <= 200 {
				break
			}
		}
	}
	b.mu.Unlock()
	return id
}

func (b *Bot) getPinSession(id string) (pinSession, bool) {
	b.mu.RLock()
	s, ok := b.pinSessions[id]
	b.mu.RUnlock()
	return s, ok
}

func normalizeTelegramCommand(rawText string) (cmd string, arg string) {
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		return "", ""
	}
	twoWord := []string{
		".فك اختصار", ".فحص رابط", ".فك qr", ".اسم انمي", ".اسم الانمي",
		".اسم مانجا", ".اسم المانجا", ".اسم الاغنية", ".اسم الأغنية",
		".بيكسل ارت", ".بيكسل آرت", ".مواعيد صلاة", ".مواعيد الصلاة",
		".اسماء الله", ".أسماء الله", ".قائمة الخطوط", ".قائمة الاحاديث",
		".عمل حزمة", ".صنع حزمة", ".انهاء الحزمة", ".الغاء الحزمة",
		".ملصق دائري", ".ملصق شفاف", ".فك ميوت", ".منشن الكل", ".اكس او",
	}
	low := strings.ToLower(trimmed)
	for _, tw := range twoWord {
		if low == tw || strings.HasPrefix(low, tw+" ") {
			return tw, strings.TrimSpace(trimmed[len(tw):])
		}
	}
	fields := strings.Fields(trimmed)
	first := strings.ToLower(fields[0])
	if strings.HasPrefix(first, "/") {
		if idx := strings.Index(first, "@"); idx > 0 {
			first = first[:idx]
		}
	}
	rest := strings.TrimSpace(trimmed[len(fields[0]):])
	return first, rest
}

func (b *Bot) handleInlineQuery(iq *InlineQuery) {
	q := strings.TrimSpace(iq.Query)
	if q == "" {
		res := []map[string]interface{}{{
			"type":  "article",
			"id":    "menu_default",
			"title": "[ BAYMAX // القائمة الرئيسية ]",
			"input_message_content": map[string]interface{}{
				"message_text":             mainMenuText(),
				"parse_mode":               "HTML",
				"disable_web_page_preview": true,
			},
			"reply_markup": mainMenuKeyboard(),
		}}
		_ = b.Client.AnswerInlineQuery(iq.ID, res)
		return
	}

	cmd, arg := normalizeTelegramCommand(q)
	switch cmd {
	case ".اوامر", ".أوامر", "/start", "/menu", "/help", "menu":
		res := []map[string]interface{}{{
			"type":  "article",
			"id":    fmt.Sprintf("menu_%d", time.Now().UnixNano()),
			"title": "[ BAYMAX // القائمة الرئيسية بالأزرار ]",
			"input_message_content": map[string]interface{}{
				"message_text":             mainMenuText(),
				"parse_mode":               "HTML",
				"disable_web_page_preview": true,
			},
			"reply_markup": mainMenuKeyboard(),
		}}
		_ = b.Client.AnswerInlineQuery(iq.ID, res)
		return

	case ".بينتريست", ".بحث", "/pin":
		query, count := parseQueryAndTrailCount(arg, 4, 12)
		if query == "" {
			query = "anime"
		}
		sid := b.savePinSession(iq.From.ID, query, count)
		res := []map[string]interface{}{{
			"type":  "article",
			"id":    "pin_" + sid,
			"title": fmt.Sprintf("[ بينتريست — %s ]", query),
			"input_message_content": map[string]interface{}{
				"message_text":             fmt.Sprintf("<b>[ بينتريست ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر نوع الصور لـ <code>%s</code> (العدد: %d):", escHTML(query), count),
				"parse_mode":               "HTML",
				"disable_web_page_preview": true,
			},
			"reply_markup": pinTypeKeyboard(sid),
		}}
		_ = b.Client.AnswerInlineQuery(iq.ID, res)
		return

	case ".قران", ".قرآن", "/quran":
		res := []map[string]interface{}{{
			"type":  "article",
			"id":    fmt.Sprintf("quran_%d", time.Now().UnixNano()),
			"title": "[ القرآن الكريم — 30 جزء PDF ]",
			"input_message_content": map[string]interface{}{
				"message_text":             "<b>[ القرآن الكريم — اختر الجزء ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر أي جزء لتصفح السور أو تحميله بصيغة PDF:",
				"parse_mode":               "HTML",
				"disable_web_page_preview": true,
			},
			"reply_markup": quranJuzKeyboard(1),
		}}
		_ = b.Client.AnswerInlineQuery(iq.ID, res)
		return

	case ".اكيناتور", ".أكيناتور", ".مارد", "/akinator":
		state, err := commands.StartAkinatorClean()
		if err != nil {
			return
		}
		b.mu.Lock()
		b.akiSessions["inl:"+strconv.FormatInt(iq.From.ID, 10)] = state
		b.mu.Unlock()
		txt := fmt.Sprintf("<b>[ أكيناتور — السؤال %d ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n%s", state.Step, escHTML(state.Question))
		res := []map[string]interface{}{{
			"type":  "article",
			"id":    fmt.Sprintf("aki_%d", time.Now().UnixNano()),
			"title": "[ لعبة أكيناتور ]",
			"input_message_content": map[string]interface{}{
				"message_text":             txt,
				"parse_mode":               "HTML",
				"disable_web_page_preview": true,
			},
			"reply_markup": akiQuestionKeyboard(false),
		}}
		_ = b.Client.AnswerInlineQuery(iq.ID, res)
		return

	case ".اكس او", "/xo":
		res := []map[string]interface{}{{
			"type":  "article",
			"id":    fmt.Sprintf("xo_%d", time.Now().UnixNano()),
			"title": "[ لعبة X - O التفاعلية ]",
			"input_message_content": map[string]interface{}{
				"message_text":             "<b>[ لعبة X - O ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر نمط اللعب:",
				"parse_mode":               "HTML",
				"disable_web_page_preview": true,
			},
			"reply_markup": xoModeKeyboard(),
		}}
		_ = b.Client.AnswerInlineQuery(iq.ID, res)
		return

	case ".شطرنج", "/chess":
		res := []map[string]interface{}{{
			"type":  "article",
			"id":    fmt.Sprintf("chess_%d", time.Now().UnixNano()),
			"title": "[ لعبة الشطرنج الاحترافية ]",
			"input_message_content": map[string]interface{}{
				"message_text":             "<b>[ الشطرنج ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر نمط اللعب:",
				"parse_mode":               "HTML",
				"disable_web_page_preview": true,
			},
			"reply_markup": chessModeKeyboard(),
		}}
		_ = b.Client.AnswerInlineQuery(iq.ID, res)
		return
	}

	pins, _ := pinterest.SearchPinterest(q+" icons", "icon", 10, "")
	var results []map[string]interface{}
	for i, p := range pins {
		if i >= 10 || p.URL == "" {
			break
		}
		results = append(results, map[string]interface{}{
			"type":          "photo",
			"id":            fmt.Sprintf("pin_%d_%s", i, p.ID),
			"photo_url":     p.URL,
			"thumbnail_url": p.URL,
			"title":         p.Title,
		})
	}
	_ = b.Client.AnswerInlineQuery(iq.ID, results)
}

func (b *Bot) handleCallback(cq *CallbackQuery) {
	b.Client.AnswerCallbackQuery(cq.ID, "")
	isInline := cq.Message == nil && cq.InlineMessageID != ""
	if cq.Message == nil && cq.InlineMessageID == "" {
		return
	}

	var chatID, msgID int64
	var chatKey string
	if isInline {
		chatID = cq.From.ID
		chatKey = "inl:" + strconv.FormatInt(cq.From.ID, 10)
	} else {
		chatID = cq.Message.Chat.ID
		msgID = cq.Message.MessageID
		chatKey = strconv.FormatInt(chatID, 10)
	}

	editCurrent := func(text string, markup *InlineKeyboardMarkup) {
		if isInline {
			_ = b.Client.EditInlineMessageText(cq.InlineMessageID, text, markup)
		} else {
			_ = b.Client.EditMessageText(chatID, msgID, text, markup)
		}
	}

	data := cq.Data

	switch {
	case data == "menu:home":
		editCurrent(mainMenuText(), mainMenuKeyboard())

	case strings.HasPrefix(data, "menu:cat:"):
		cat := strings.TrimPrefix(data, "menu:cat:")
		editCurrent(categoryMenuText(cat), categoryMenuKeyboard(cat))

	case data == "menu:asma":
		editCurrent(escHTML(commands.FetchAsmaAlHusnaClean()), backToMenuKeyboard())

	case strings.HasPrefix(data, "menu:quran:"):
		page, _ := strconv.Atoi(strings.TrimPrefix(data, "menu:quran:"))
		if page != 2 {
			page = 1
		}
		editCurrent("<b>[ القرآن الكريم — اختر الجزء ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر أي جزء لتصفح السور أو تحميله بصيغة PDF:", quranJuzKeyboard(page))

	case strings.HasPrefix(data, "quran:juz:"):
		juz, _ := strconv.Atoi(strings.TrimPrefix(data, "quran:juz:"))
		surahs, err := commands.GetQuranJuzSurahs(juz)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر جلب سور الجزء المطلوب.", nil)
			return
		}
		editCurrent(fmt.Sprintf("<b>[ الجزء %d — اختر السورة ]</b>\n━━━━━━━━━━━━━━━━━━━━━━", juz), quranSurahsKeyboard(juz, surahs))

	case strings.HasPrefix(data, "quran:juzpdf:"):
		juz, _ := strconv.Atoi(strings.TrimPrefix(data, "quran:juzpdf:"))
		pdfBytes, fname, err := commands.BuildJuzPDFBytes(juz)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر إنشاء ملف PDF للجزء.", nil)
			return
		}
		_ = b.Client.SendDocumentBytes(chatID, msgID, fname, pdfBytes, fmt.Sprintf("الجزء %d من القرآن الكريم", juz))

	case strings.HasPrefix(data, "quran:surah:"):
		surahNum := strings.TrimPrefix(data, "quran:surah:")
		pdfBytes, fname, err := commands.BuildSurahPDFBytes(surahNum)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر إنشاء ملف PDF للسورة.", nil)
			return
		}
		_ = b.Client.SendDocumentBytes(chatID, msgID, fname, pdfBytes, "")

	case data == "hadith:rand":
		hText, err := commands.FetchHadithClean(0)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		mk := backToMenuKeyboard([]InlineKeyboardButton{{Text: "حديث آخر", CallbackData: "hadith:rand"}})
		_ = b.Client.SendMessage(chatID, msgID, escHTML(hText), mk)

	case strings.HasPrefix(data, "hadith:cat:"):
		idx, _ := strconv.Atoi(strings.TrimPrefix(data, "hadith:cat:"))
		hText, err := commands.FetchHadithClean(idx)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		mk := backToMenuKeyboard([]InlineKeyboardButton{{Text: "حديث آخر من القسم", CallbackData: "hadith:cat:" + strconv.Itoa(idx)}})
		_ = b.Client.SendMessage(chatID, msgID, escHTML(hText), mk)

	case data == "aki:start":
		state, err := commands.StartAkinatorClean()
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		b.mu.Lock()
		b.akiSessions[chatKey] = state
		b.mu.Unlock()
		txt := fmt.Sprintf("<b>[ أكيناتور — السؤال %d ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n%s", state.Step, escHTML(state.Question))
		if isInline {
			editCurrent(txt, akiQuestionKeyboard(false))
		} else {
			_ = b.Client.SendMessage(chatID, msgID, txt, akiQuestionKeyboard(false))
		}

	case strings.HasPrefix(data, "aki:ans:"):
		code := strings.TrimPrefix(data, "aki:ans:")
		b.mu.Lock()
		state := b.akiSessions[chatKey]
		b.mu.Unlock()
		if state == nil {
			editCurrent("انتهت الجلسة. اضغط لبدء لعبة جديدة.", categoryMenuKeyboard("5"))
			return
		}
		if err := commands.AnswerAkinatorClean(state, code); err != nil {
			editCurrent(escHTML(err.Error()), categoryMenuKeyboard("5"))
			return
		}
		if state.Guessing {
			txt := fmt.Sprintf("<b>[ تخمين أكيناتور ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n<b>%s</b>\n<i>%s</i>\n\nهل إجابتي صحيحة؟", escHTML(state.GuessName), escHTML(state.GuessDesc))
			if state.GuessImg != "" && !isInline {
				_ = b.Client.SendPhotoURL(chatID, msgID, state.GuessImg, fmt.Sprintf("<b>%s</b>\n%s", escHTML(state.GuessName), escHTML(state.GuessDesc)))
			}
			editCurrent(txt, akiQuestionKeyboard(true))
			return
		}
		txt := fmt.Sprintf("<b>[ أكيناتور — السؤال %d ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n%s", state.Step, escHTML(state.Question))
		editCurrent(txt, akiQuestionKeyboard(false))

	case data == "aki:guess:yes":
		b.mu.Lock()
		delete(b.akiSessions, chatKey)
		b.mu.Unlock()
		editCurrent("<b>[ تم الفوز ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nتم تخمين الشخصية بنجاح.", categoryMenuKeyboard("5"))

	case data == "aki:guess:no":
		b.mu.Lock()
		state := b.akiSessions[chatKey]
		b.mu.Unlock()
		if state == nil {
			return
		}
		if err := commands.ResumeAkinatorClean(state); err != nil {
			editCurrent(escHTML(err.Error()), categoryMenuKeyboard("5"))
			return
		}
		txt := fmt.Sprintf("<b>[ أكيناتور — السؤال %d ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n%s", state.Step, escHTML(state.Question))
		editCurrent(txt, akiQuestionKeyboard(false))

	case data == "aki:stop":
		b.mu.Lock()
		delete(b.akiSessions, chatKey)
		b.mu.Unlock()
		editCurrent("تم إنهاء لعبة أكيناتور.", categoryMenuKeyboard("5"))

	case data == "xo:menu":
		editCurrent("<b>[ لعبة X - O ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر الصعوبة أو نمط اللعب:", xoModeKeyboard())

	case strings.HasPrefix(data, "xo:start:"):
		arg := strings.TrimPrefix(data, "xo:start:")
		mode := "ai"
		diff := "hard"
		modeName := "مستحيل (AI)"
		switch arg {
		case "easy":
			diff = "easy"
			modeName = "سهل (AI)"
		case "medium":
			diff = "medium"
			modeName = "متوسط (AI)"
		case "hard", "ai":
			diff = "hard"
			modeName = "مستحيل (AI)"
		case "pvp":
			mode = "pvp"
			modeName = "ضد صديق (لاعبين)"
		}
		gid := strconv.FormatInt(time.Now().UnixNano(), 36)
		g := games.NewXOGame(mode, cq.From.ID)
		g.Difficulty = diff
		b.mu.Lock()
		b.xoSessions[gid] = g
		b.mu.Unlock()
		editCurrent(fmt.Sprintf("<b>[ لعبة X - O — %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nالدور الحالي: <b>X</b>", modeName), xoBoardKeyboard(g, gid))

	case strings.HasPrefix(data, "xo:play:"):
		parts := strings.Split(data, ":")
		if len(parts) < 4 {
			return
		}
		var gid string
		var pos int
		if parts[2] == "room" && len(parts) == 5 {
			gid = "room:" + parts[3]
			pos, _ = strconv.Atoi(parts[4])
		} else {
			gid = parts[2]
			pos, _ = strconv.Atoi(parts[3])
		}
		var room *OnlineRoom
		if strings.HasPrefix(gid, "room:") {
			room = globalPlayers.GetRoom(strings.TrimPrefix(gid, "room:"))
			if room == nil || room.XO == nil {
				return
			}
		}
		b.mu.Lock()
		var g *games.XOGame
		if room != nil {
			g = room.XO
		} else {
			g = b.xoSessions[gid]
		}
		if g == nil || g.Winner != "" {
			b.mu.Unlock()
			return
		}
		if room != nil {
			if room.GuestID == 0 {
				b.mu.Unlock()
				return
			}
			if (g.Turn == "X" && cq.From.ID != room.HostID) || (g.Turn == "O" && cq.From.ID != room.GuestID) {
				b.mu.Unlock()
				return
			}
		} else {
			if g.Mode == "pvp" && g.Turn == "O" && g.PlayerO == 0 && cq.From.ID != g.PlayerX {
				g.PlayerO = cq.From.ID
			}
			if g.Mode == "ai" && cq.From.ID != g.PlayerX {
				b.mu.Unlock()
				return
			}
		}
		if !g.Play(pos) {
			b.mu.Unlock()
			return
		}
		if g.Mode == "ai" && g.Winner == "" {
			if aiPos := g.BestAIMove(); aiPos >= 0 {
				g.Play(aiPos)
			}
		}
		b.mu.Unlock()

		status := fmt.Sprintf("الدور الحالي: <b>%s</b>", g.Turn)
		switch g.Winner {
		case "X":
			status = "النتيجة: <b>فاز اللاعب X</b>"
		case "O":
			if g.Mode == "ai" {
				status = "النتيجة: <b>فاز البوت (O)</b>"
			} else {
				status = "النتيجة: <b>فاز اللاعب O</b>"
			}
		case "draw":
			status = "النتيجة: <b>تعادل</b>"
		}
		header := "<b>[ لعبة X - O ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n"
		if room != nil {
			header = fmt.Sprintf("<b>[ X - O أونلاين | %s ضد %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n", escHTML(room.HostName), escHTML(room.GuestName))
			mk := xoBoardKeyboard(g, gid)
			if room.HostChatID != 0 && room.HostMsgID != 0 {
				_ = b.Client.EditMessageText(room.HostChatID, room.HostMsgID, header+status, mk)
			}
			if room.GuestChatID != 0 && room.GuestMsgID != 0 {
				_ = b.Client.EditMessageText(room.GuestChatID, room.GuestMsgID, header+status, mk)
			}
			return
		}
		editCurrent(header+status, xoBoardKeyboard(g, gid))

	case data == "chess:menu":
		editCurrent("<b>[ الشطرنج الاحترافي ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر الصعوبة (ELO) أو اللعب أونلاين:", chessModeKeyboard())

	case data == "chess:askelo":
		b.mu.Lock()
		b.pendingAction[cq.From.ID] = tgPendingAction{Kind: "chess_elo"}
		b.mu.Unlock()
		editCurrent("<b>[ تحديد مستوى الشطرنج (ELO) ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nأرسل رقم ELO الذي تريده من <b>400</b> إلى <b>2400</b> (مثال: 1200):", backToMenuKeyboard())

	case strings.HasPrefix(data, "chess:elo:"):
		elo, _ := strconv.Atoi(strings.TrimPrefix(data, "chess:elo:"))
		if elo < 300 || elo > 2500 {
			elo = 1200
		}
		gid := strconv.FormatInt(time.Now().UnixNano(), 36)
		g := games.NewChessGame("ai", cq.From.ID)
		g.ELO = elo
		b.mu.Lock()
		b.chessSess[gid] = g
		b.chessSess["chat:"+chatKey] = g
		b.mu.Unlock()
		b.sendChessBoard(chatID, msgID, g, gid, fmt.Sprintf("المستوى: %s (ELO %d) — دور الأبيض (أنت)", games.DifficultyLabelForELO(elo), elo))

	case strings.HasPrefix(data, "chess:start:"):
		mode := strings.TrimPrefix(data, "chess:start:")
		if mode != "pvp" {
			mode = "ai"
		}
		gid := strconv.FormatInt(time.Now().UnixNano(), 36)
		g := games.NewChessGame(mode, cq.From.ID)
		g.ELO = 1200
		b.mu.Lock()
		b.chessSess[gid] = g
		b.chessSess["chat:"+chatKey] = g
		b.mu.Unlock()
		b.sendChessBoard(chatID, msgID, g, gid, "بدأت المباراة — دور الأبيض (أنت)")

	case strings.HasPrefix(data, "online:"):
		b.handleOnlineCallback(cq, chatID, msgID, data, editCurrent)

	case strings.HasPrefix(data, "chess:from:"):
		parts := strings.Split(data, ":")
		if len(parts) < 4 {
			return
		}
		var gid string
		var sq int
		if parts[2] == "room" && len(parts) == 5 {
			gid = "room:" + parts[3]
			sq, _ = strconv.Atoi(parts[4])
		} else {
			gid = parts[2]
			sq, _ = strconv.Atoi(parts[3])
		}
		g := b.lookupChessGame(gid)
		if g == nil || g.Status != "" {
			return
		}
		if g.Mode == "ai" && g.Turn == -1 {
			return
		}
		if strings.HasPrefix(gid, "room:") {
			if room := globalPlayers.GetRoom(strings.TrimPrefix(gid, "room:")); room != nil {
				if (g.Turn == 1 && cq.From.ID != room.HostID) || (g.Turn == -1 && cq.From.ID != room.GuestID) {
					return
				}
			}
		}
		_ = b.Client.EditMessageReplyMarkup(chatID, msgID, chessDestKeyboard(g, gid, sq))

	case strings.HasPrefix(data, "chess:back:"):
		gid := strings.TrimPrefix(data, "chess:back:")
		g := b.lookupChessGame(gid)
		if g == nil || g.Status != "" {
			return
		}
		_ = b.Client.EditMessageReplyMarkup(chatID, msgID, chessPieceKeyboard(g, gid))

	case strings.HasPrefix(data, "chess:resign:"):
		gid := strings.TrimPrefix(data, "chess:resign:")
		g := b.lookupChessGame(gid)
		b.mu.Lock()
		if g != nil && g.Status == "" {
			if g.Turn == 1 {
				g.Status = "black_win"
			} else {
				g.Status = "white_win"
			}
		}
		b.mu.Unlock()
		if g != nil {
			b.sendChessBoard(chatID, msgID, g, gid, "تم الاستسلام وإنهاء المباراة.")
		}

	case strings.HasPrefix(data, "chess:to:"):
		parts := strings.Split(data, ":")
		if len(parts) < 5 {
			return
		}
		var gid string
		var fromSq, toSq int
		if parts[2] == "room" && len(parts) == 6 {
			gid = "room:" + parts[3]
			fromSq, _ = strconv.Atoi(parts[4])
			toSq, _ = strconv.Atoi(parts[5])
		} else {
			gid = parts[2]
			fromSq, _ = strconv.Atoi(parts[3])
			toSq, _ = strconv.Atoi(parts[4])
		}

		g := b.lookupChessGame(gid)
		b.mu.Lock()
		if g == nil || g.Status != "" {
			b.mu.Unlock()
			return
		}
		if strings.HasPrefix(gid, "room:") {
			if room := globalPlayers.GetRoom(strings.TrimPrefix(gid, "room:")); room != nil {
				if room.GuestID == 0 || (g.Turn == 1 && cq.From.ID != room.HostID) || (g.Turn == -1 && cq.From.ID != room.GuestID) {
					b.mu.Unlock()
					return
				}
			}
		}
		if !g.MakeMove(games.ChessMove{From: fromSq, To: toSq}) {
			b.mu.Unlock()
			return
		}
		note := fmt.Sprintf("النقلة: %s -> %s", games.SquareName(fromSq), games.SquareName(toSq))
		if g.Mode == "ai" && g.Status == "" && g.Turn == -1 {
			if aiMove, ok := g.BestMoveForELO(g.ELO); ok {
				g.MakeMove(aiMove)
				note += fmt.Sprintf("\nرد البوت (ELO %d): %s -> %s", g.ELO, games.SquareName(aiMove.From), games.SquareName(aiMove.To))
			}
		}
		b.mu.Unlock()
		b.sendChessBoard(chatID, msgID, g, gid, note)

	case strings.HasPrefix(data, "manga:pick:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		idx, _ := strconv.Atoi(parts[3])
		b.mu.RLock()
		ms := b.mangaSess[parts[2]]
		b.mu.RUnlock()
		if ms == nil || idx < 0 || idx >= len(ms.Results) {
			_ = b.Client.SendMessage(chatID, msgID, "انتهت الجلسة، أعد البحث بـ /manga.", nil)
			return
		}
		chosen := ms.Results[idx]
		chapters, err := commands.FetchMangaChaptersClean(chosen)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		b.mu.Lock()
		ms.Title = chosen.Title
		ms.Source = chosen.Source
		ms.CoverURL = chosen.CoverURL
		ms.LangFilter = ""
		ms.Chapters = chapters
		b.mu.Unlock()

		card := formatMangaCardText(chosen, len(chapters), 1)
		if chosen.CoverURL != "" && !isInline {
			_ = b.Client.SendPhotoURL(chatID, msgID, chosen.CoverURL, fmt.Sprintf("<b>[ %s ]</b>", escHTML(chosen.Title)))
		}
		editCurrent(card, buildMangaChapterKeyboard(parts[2], chapters, "", 0))

	case strings.HasPrefix(data, "manga:filter:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		lang := parts[3]
		if lang == "all" {
			lang = ""
		}
		b.mu.Lock()
		ms := b.mangaSess[parts[2]]
		if ms != nil {
			ms.LangFilter = lang
		}
		b.mu.Unlock()
		if ms == nil {
			return
		}
		filtered, _ := filterMangaChapters(ms.Chapters, lang)
		editCurrent(fmt.Sprintf("<b>[ %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nعدد الفصول المعروضة: <code>%d</code>", escHTML(ms.Title), len(filtered)), buildMangaChapterKeyboard(parts[2], ms.Chapters, lang, 0))

	case strings.HasPrefix(data, "manga:page:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		page, _ := strconv.Atoi(parts[3])
		b.mu.RLock()
		ms := b.mangaSess[parts[2]]
		b.mu.RUnlock()
		if ms == nil {
			return
		}
		editCurrent(fmt.Sprintf("<b>[ %s — صفحة %d ]</b>\n━━━━━━━━━━━━━━━━━━━━━━", escHTML(ms.Title), page+1), buildMangaChapterKeyboard(parts[2], ms.Chapters, ms.LangFilter, page))

	case strings.HasPrefix(data, "manga:back:"):
		sid := strings.TrimPrefix(data, "manga:back:")
		b.mu.RLock()
		ms := b.mangaSess[sid]
		b.mu.RUnlock()
		if ms == nil {
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("<b>[ %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nإجمالي الفصول: <code>%d</code>", escHTML(ms.Title), len(ms.Chapters)), buildMangaChapterKeyboard(sid, ms.Chapters, ms.LangFilter, 0))

	case strings.HasPrefix(data, "manga:ch:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		idx, _ := strconv.Atoi(parts[3])
		b.mu.RLock()
		ms := b.mangaSess[parts[2]]
		b.mu.RUnlock()
		if ms == nil || idx < 0 || idx >= len(ms.Chapters) {
			return
		}
		pdfBytes, fname, err := commands.BuildMangaChapterPDFBytes(ms.Title, ms.Chapters[idx])
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		var navRow []InlineKeyboardButton
		if idx+1 < len(ms.Chapters) {
			navRow = append(navRow, InlineKeyboardButton{Text: "الفصل السابق", CallbackData: fmt.Sprintf("manga:ch:%s:%d", parts[2], idx+1)})
		}
		navRow = append(navRow, InlineKeyboardButton{Text: "قائمة الفصول", CallbackData: "manga:back:" + parts[2]})
		if idx > 0 {
			navRow = append(navRow, InlineKeyboardButton{Text: "الفصل التالي", CallbackData: fmt.Sprintf("manga:ch:%s:%d", parts[2], idx-1)})
		}
		_ = b.Client.SendDocumentBytesWithMarkup(chatID, msgID, fname, pdfBytes, fmt.Sprintf("%s — الفصل %s", ms.Title, ms.Chapters[idx].Chapter), &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{navRow}})

	case strings.HasPrefix(data, "manga:src:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		src := parts[2]
		qSid := parts[3]
		b.mu.RLock()
		presetQ := b.sourceQueries[qSid]
		b.mu.RUnlock()
		if presetQ != "" {
			b.executeMangaSearch(chatID, msgID, src, presetQ)
			return
		}
		b.mu.Lock()
		b.pendingAction[cq.From.ID] = tgPendingAction{Kind: "manga_query", Extra: src}
		b.mu.Unlock()
		editCurrent(fmt.Sprintf("<b>[ المصدر: %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nأرسل الآن اسم المانجا أو المانهوا للبحث فيه:", escHTML(src)), backToMenuKeyboard())

	case strings.HasPrefix(data, "book:src:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		src := parts[2]
		qSid := parts[3]
		b.mu.RLock()
		presetQ := b.sourceQueries[qSid]
		b.mu.RUnlock()
		if presetQ != "" {
			b.executeBookSearch(chatID, msgID, src, presetQ)
			return
		}
		b.mu.Lock()
		b.pendingAction[cq.From.ID] = tgPendingAction{Kind: "book_query", Extra: src}
		b.mu.Unlock()
		editCurrent(fmt.Sprintf("<b>[ المصدر: %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nأرسل الآن اسم الكتاب أو الرواية للبحث فيه:", escHTML(src)), backToMenuKeyboard())

	case strings.HasPrefix(data, "conv:to:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		cid := parts[2]
		targetFmt := parts[3]
		b.mu.RLock()
		cs, ok := b.convSess[cid]
		b.mu.RUnlock()
		if !ok || len(cs.Data) == 0 {
			_ = b.Client.SendMessage(chatID, msgID, "انتهت الجلسة، أعد إرسال الملف أو الرد بـ <code>.تحويل</code>", nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, "جاري تحويل الملف، انتظر قليلاً...", nil)
		outParts, err := commands.ConvertDocumentBytes(cs.Data, cs.Filename, targetFmt)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		for _, p := range outParts {
			_ = b.Client.SendDocumentBytes(chatID, msgID, p.Filename, p.Data, "تم التحويل: "+p.Filename)
		}

	case strings.HasPrefix(data, "novel:pick:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		idx, _ := strconv.Atoi(parts[3])
		b.mu.RLock()
		ns := b.novelSess[parts[2]]
		b.mu.RUnlock()
		if ns == nil || idx < 0 || idx >= len(ns.Results) {
			_ = b.Client.SendMessage(chatID, msgID, "انتهت الجلسة، أعد البحث بـ /book.", nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, "جاري تجهيز الكتاب (سيتم التقسيم تلقائياً إلى أجزاء 46MB إذا تجاوز الحد)...", nil)
		fileParts, err := commands.BuildNovelPDFParts(ns.Results[idx])
		if err != nil || len(fileParts) == 0 {
			msgErr := "تعذر تحميل الكتاب."
			if err != nil {
				msgErr = err.Error()
			}
			_ = b.Client.SendMessage(chatID, msgID, escHTML(msgErr), nil)
			return
		}
		for i, fp := range fileParts {
			capTxt := ns.Results[idx].Title
			if len(fileParts) > 1 {
				capTxt = fmt.Sprintf("%s — الجزء %d من %d", ns.Results[idx].Title, i+1, len(fileParts))
			}
			_ = b.Client.SendDocumentBytes(chatID, msgID, fp.Filename, fp.Data, capTxt)
		}

	case strings.HasPrefix(data, "tempmail:check:"):
		mid := strings.TrimPrefix(data, "tempmail:check:")
		b.mu.RLock()
		ms, ok := b.mailSess[mid]
		b.mu.RUnlock()
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "انتهت صلاحية جلسة البريد، أنشئ بريداً جديداً بـ /tempmail.", nil)
			return
		}
		inbox, err := commands.CheckTempMailInboxClean(ms.Token)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		mk := &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{
			{{Text: "تحديث صندوق الوارد", CallbackData: "tempmail:check:" + mid}},
		}}
		_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("<b>[ البريد: %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n%s", escHTML(ms.Address), escHTML(inbox)), mk)

	case strings.HasPrefix(data, "wiki:alt:"):
		wid := strings.TrimPrefix(data, "wiki:alt:")
		b.mu.RLock()
		entry, ok := b.wikiAlts[wid]
		b.mu.RUnlock()
		if !ok {
			return
		}
		res, err := commands.FetchWikiRich("", entry.Lang, entry.Title)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		b.sendWikiRichMessage(chatID, msgID, res)

	case strings.HasPrefix(data, "pin:back:"):
		sid := strings.TrimPrefix(data, "pin:back:")
		sess, ok := b.getPinSession(sid)
		if !ok {
			return
		}
		editCurrent(fmt.Sprintf("<b>[ بينتريست ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر نوع الصور لـ <code>%s</code>:", escHTML(sess.Query)), pinTypeKeyboard(sid))

	case strings.HasPrefix(data, "pin:cat:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		sess, ok := b.getPinSession(parts[2])
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "انتهت صلاحية الجلسة، أعد البحث بـ /pin.", nil)
			return
		}
		b.sendPinterestCategory(chatID, msgID, sess.Query, parts[3], sess.Count)
	}
}

func (b *Bot) handleMessage(msg *Message) {
	// If user has an active Sticker Pack session and sends a photo/sticker without a command, auto-add it to the pack
	if msg.From != nil && msg.Text == "" && (len(msg.Photo) > 0 || msg.Sticker != nil) {
		b.mu.RLock()
		ps := b.packSess[msg.From.ID]
		b.mu.RUnlock()
		if ps != nil {
			b.addMediaToUserPack(msg, ps)
			return
		}
	}

	rawText := strings.TrimSpace(msg.Text)
	if rawText == "" {
		rawText = strings.TrimSpace(msg.Caption)
	}
	if rawText == "" {
		return
	}

	cmd, arg := normalizeTelegramCommand(rawText)
	chatID := msg.Chat.ID
	msgID := msg.MessageID
	if msg.From != nil {
		globalPlayers.TouchChat(msg.From.ID, chatID, msg.From.FirstName)
		if !strings.HasPrefix(rawText, ".") && !strings.HasPrefix(rawText, "/") {
			b.mu.Lock()
			pa, hasPA := b.pendingAction[msg.From.ID]
			if hasPA {
				delete(b.pendingAction, msg.From.ID)
			}
			b.mu.Unlock()
			if hasPA {
				switch pa.Kind {
				case "chess_elo":
					elo, err := strconv.Atoi(strings.TrimSpace(rawText))
					if err != nil || elo < 300 || elo > 2500 {
						_ = b.Client.SendMessage(chatID, msgID, "أرسل رقماً صحيحاً بين 400 و 2400 (مثال: 1200).", nil)
						return
					}
					gid := strconv.FormatInt(time.Now().UnixNano(), 36)
					g := games.NewChessGame("ai", msg.From.ID)
					g.ELO = elo
					b.mu.Lock()
					b.chessSess[gid] = g
					b.mu.Unlock()
					b.sendChessBoard(chatID, msgID, g, gid, fmt.Sprintf("المستوى: %s (ELO %d) — دور الأبيض (أنت)", games.DifficultyLabelForELO(elo), elo))
					return
				case "set_username":
					prof, err := globalPlayers.SetUsername(msg.From.ID, chatID, rawText)
					if err != nil {
						_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
						return
					}
					var mk *InlineKeyboardMarkup
					if pa.Extra != "" {
						mk = onlineRoomMenuKeyboard(pa.Extra)
					}
					_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("تم حفظ اسمك في البوت: <b>%s</b>", escHTML(prof.Username)), mk)
					return
				case "join_room":
					b.joinOnlineRoom(chatID, msgID, msg.From.ID, msg.From.FirstName, rawText)
					return
				case "manga_query":
					b.executeMangaSearch(chatID, msgID, pa.Extra, rawText)
					return
				case "book_query":
					b.executeBookSearch(chatID, msgID, pa.Extra, rawText)
					return
				case "invite_user":
					target, ok := globalPlayers.FindByUsername(rawText)
					if !ok || target.ChatID == 0 {
						_ = b.Client.SendMessage(chatID, msgID, "لم يتم العثور على لاعب مسجل بهذا اليوزرنيم. تأكد أنه حفظ اسمه في البوت أولاً.", nil)
						return
					}
					me, _ := globalPlayers.Get(msg.From.ID)
					hostName := me.Username
					if hostName == "" {
						hostName = msg.From.FirstName
					}
					room := globalPlayers.CreateRoom(pa.Extra, msg.From.ID, chatID, hostName)
					invMK := &InlineKeyboardMarkup{
						InlineKeyboard: [][]InlineKeyboardButton{
							{{Text: "قبول التحدي", CallbackData: "online:accept:" + room.Code}},
						},
					}
					_ = b.Client.SendMessage(target.ChatID, 0, fmt.Sprintf("<b>[ دعوة تحدي أونلاين ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاللاعب <b>%s</b> يتحداك في <b>%s</b>!\nاضغط الزر بالأسفل لبدء اللعب فوراً:", escHTML(hostName), strings.ToUpper(pa.Extra)), invMK)
					_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("تم إرسال التحدي إلى <b>%s</b> (كود الغرفة: <code>%s</code>).", escHTML(target.Username), room.Code), nil)
					return
				}
			}
		}
	}

	// Hidden Group Admin commands (functional in groups, hidden from all menus)
	if msg.Chat.Type != "private" {
		switch cmd {
		case ".حذف":
			if msg.ReplyToMessage != nil {
				_ = b.Client.DeleteMessage(chatID, msg.ReplyToMessage.MessageID)
			}
			_ = b.Client.DeleteMessage(chatID, msgID)
			return
		case ".طرد":
			if msg.ReplyToMessage != nil && msg.ReplyToMessage.From != nil {
				if err := b.Client.BanChatMember(chatID, msg.ReplyToMessage.From.ID); err == nil {
					_ = b.Client.SendMessage(chatID, msgID, "تم طرد العضو.", nil)
				}
			}
			return
		case ".ميوت":
			if msg.ReplyToMessage != nil && msg.ReplyToMessage.From != nil {
				if err := b.Client.RestrictChatMemberSend(chatID, msg.ReplyToMessage.From.ID, false); err == nil {
					_ = b.Client.SendMessage(chatID, msgID, "تم كتم العضو.", nil)
				}
			}
			return
		case ".فك ميوت":
			if msg.ReplyToMessage != nil && msg.ReplyToMessage.From != nil {
				if err := b.Client.RestrictChatMemberSend(chatID, msg.ReplyToMessage.From.ID, true); err == nil {
					_ = b.Client.SendMessage(chatID, msgID, "تم فك الكتم عن العضو.", nil)
				}
			}
			return
		case ".لينك":
			if link, err := b.Client.ExportChatInviteLink(chatID); err == nil && link != "" {
				_ = b.Client.SendMessage(chatID, msgID, escHTML(link), nil)
			}
			return
		}
	}

	switch cmd {
	case "/start", "/menu", "/help", ".اوامر", ".أوامر", ".مساعدة":
		_ = b.Client.SendMessage(chatID, msgID, mainMenuText(), mainMenuKeyboard())

	// Section 01: Media & Pinterest
	case "/pin", ".بينتريست", ".بحث":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب كلمة البحث بعد الأمر، مثال:\n<code>/pin anime 4</code>", nil)
			return
		}
		query, count := parseQueryAndTrailCount(arg, 4, 12)
		sid := b.savePinSession(chatID, query, count)
		_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("<b>[ بينتريست ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر نوع الصور لـ <code>%s</code> (العدد: %d):", escHTML(query), count), pinTypeKeyboard(sid))

	case "/foryou", ".فوريو":
		pins := pinterest.ForYouPinterest("all")
		b.sendPinSliceAsAlbum(chatID, msgID, pins, 4, "<b>[ مقترحات بينتريست ]</b>")

	case "/dl", ".تحميل":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "أرسل رابط الفيديو أو اسمه بعد الأمر، مثال:\n<code>/dl https://...</code>", nil)
			return
		}
		target := arg
		if !strings.HasPrefix(strings.ToLower(target), "http") {
			target = "ytsearch1:" + target
		}
		filePath, _, _, _, cleanup, errMsg := commands.DownloadMediaCore(target, "video", "")
		defer cleanup()
		if errMsg != "" {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(errMsg), nil)
			return
		}
		if err := b.Client.SendVideoFile(chatID, msgID, filePath, ""); err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "فشل إرسال الفيديو: "+escHTML(err.Error()), nil)
		}

	case "/mp3", ".mp3":
		mediaBytes, ok := b.extractReplyAudioOrVideo(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على فيديو بالأمر <code>.mp3</code>", nil)
			return
		}
		mp3Bytes, err := commands.ExtractMP3FromVideoBytes(mediaBytes)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendAudioBytes(chatID, msgID, "audio.mp3", mp3Bytes, "Audio")

	// Section 02: Manga, Manhwa, Books, Novels (with Source Picker)
	case "/manga", "/manhwa", ".مانجا", ".مانهاوا", ".مانهوا":
		sid := "none"
		if arg != "" {
			sid = strconv.FormatInt(time.Now().UnixNano(), 36)
			b.mu.Lock()
			b.sourceQueries[sid] = arg
			b.mu.Unlock()
		}
		_ = b.Client.SendMessage(chatID, msgID, "<b>[ المانجا والمانهوا — اختر المصدر ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر التطبيق أو المصدر الذي تريد البحث فيه:", mangaSourceKeyboard(sid))

	case "/book", "/novel", ".كتاب", ".رواية":
		sid := "none"
		if arg != "" {
			sid = strconv.FormatInt(time.Now().UnixNano(), 36)
			b.mu.Lock()
			b.sourceQueries[sid] = arg
			b.mu.Unlock()
		}
		_ = b.Client.SendMessage(chatID, msgID, "<b>[ الكتب والروايات — اختر المصدر ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر المصدر الذي تريد البحث فيه (يتم تقسيم الملفات الكبيرة تلقائياً):", bookSourceKeyboard(sid))

	case "/convert", ".تحويل", ".محول":
		data, fname, ok := b.extractDocumentOrPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(commands.FormatConverterHelpText()), nil)
			return
		}
		if strings.TrimSpace(arg) == "" {
			cid := strconv.FormatInt(time.Now().UnixNano(), 36)
			b.mu.Lock()
			b.convSess[cid] = tgConvertSession{Data: data, Filename: fname}
			b.mu.Unlock()
			_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("<b>[ محول الملفات — %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر الصيغة المطلوب التحويل إليها:", escHTML(fname)), converterTargetKeyboard(cid))
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, "جاري تحويل الملف، انتظر قليلاً...", nil)
		outParts, err := commands.ConvertDocumentBytes(data, fname, arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		for _, p := range outParts {
			_ = b.Client.SendDocumentBytes(chatID, msgID, p.Filename, p.Data, "تم التحويل: "+p.Filename)
		}

	// Section 03: Stickers, Packs, Effects, Fonts
	case "/sticker", ".ملصق":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "أرسل صورة أو رد على صورة بالأمر <code>.ملصق</code>", nil)
			return
		}
		webpData, err := stickers.GenerateSticker(imgBytes, false, "BAYMAX", "Telegram")
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر تحويل الصورة إلى ملصق.", nil)
			return
		}
		_ = b.Client.SendStickerBytes(chatID, msgID, webpData)

	case "/circlesticker", ".ملصق دائري", ".دائري":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "رد على صورة بالأمر <code>.ملصق دائري</code>", nil)
			return
		}
		webpData, err := commands.CircleStickerBytes(imgBytes)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر صنع الملصق الدائري.", nil)
			return
		}
		_ = b.Client.SendStickerBytes(chatID, msgID, webpData)

	case "/nobgsticker", ".ملصق شفاف", ".تفريغ":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "رد على صورة بالأمر <code>.ملصق شفاف</code>", nil)
			return
		}
		webpData, err := commands.TransparentBGStickerBytes(imgBytes)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر إزالة الخلفية.", nil)
			return
		}
		_ = b.Client.SendStickerBytes(chatID, msgID, webpData)

	case "/toimg", ".لصورة":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "رد على ملصق بالأمر <code>.لصورة</code>", nil)
			return
		}
		pngBytes, err := commands.StickerToPNGBytes(imgBytes)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر تحويل الملصق إلى صورة.", nil)
			return
		}
		_ = b.Client.SendPhotoBytes(chatID, msgID, "sticker.png", pngBytes, "")

	case "/newpack", ".عمل حزمة", ".صنع حزمة":
		if msg.From == nil {
			return
		}
		botUser := b.ensureUsername()
		if botUser == "" {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر تحديد معرف البوت لإنشاء حزمة رسمية.", nil)
			return
		}
		title := strings.TrimSpace(arg)
		if title == "" {
			title = "Baymax Pack"
		}
		setName := fmt.Sprintf("pack_%d_%s_by_%s", msg.From.ID, strconv.FormatInt(time.Now().Unix()%100000, 10), botUser)
		b.mu.Lock()
		b.packSess[msg.From.ID] = &tgStickerPackSession{SetName: setName, Title: title}
		b.mu.Unlock()
		_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("<b>[ بدء حزمة ملصقات جديدة ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nالاسم: <b>%s</b>\n\nأرسل الآن الصور أو الملصقات لإضافتها مباشرة للحزمة، وعند الانتهاء اكتب <code>.انهاء الحزمة</code>.", escHTML(title)), nil)

	case "/finishpack", ".انهاء الحزمة":
		if msg.From == nil {
			return
		}
		b.mu.Lock()
		ps := b.packSess[msg.From.ID]
		delete(b.packSess, msg.From.ID)
		b.mu.Unlock()
		if ps == nil || !ps.Created {
			_ = b.Client.SendMessage(chatID, msgID, "لم يتم إضافة أي ملصق للحزمة بعد.", nil)
			return
		}
		mk := &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{
			{{Text: "إضافة الحزمة لحسابك", URL: "https://t.me/addstickers/" + ps.SetName}},
		}}
		_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("<b>[ اكتملت حزمة الملصقات ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nالاسم: <b>%s</b>\nعدد الملصقات: %d", escHTML(ps.Title), ps.Count), mk)

	case ".الغاء الحزمة", ".إلغاء الحزمة":
		if msg.From != nil {
			b.mu.Lock()
			delete(b.packSess, msg.From.ID)
			b.mu.Unlock()
		}
		_ = b.Client.SendMessage(chatID, msgID, "تم إلغاء إنشاء الحزمة.", nil)

	case "/steal", ".زرف", ".سرقة":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "رد على ملصق أو صورة بالأمر <code>.زرف</code>", nil)
			return
		}
		if msg.From != nil {
			b.mu.RLock()
			ps := b.packSess[msg.From.ID]
			b.mu.RUnlock()
			if ps != nil {
				b.addRawToUserPack(chatID, msgID, msg.From.ID, imgBytes, ps)
				return
			}
		}
		webpData, err := stickers.GenerateSticker(imgBytes, false, "BAYMAX", "Steal")
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر سحب الملصق.", nil)
			return
		}
		_ = b.Client.SendStickerBytes(chatID, msgID, webpData)

	case "/pixel", ".بيكسل ارت", ".بيكسل آرت", ".بيكسل":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على صورة بالأمر <code>.بيكسل ارت</code>", nil)
			return
		}
		grid := 48
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n >= 16 && n <= 160 {
			grid = n
		}
		outBytes, err := commands.ApplyPixelArtBytes(imgBytes, grid)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر معالجة الصورة.", nil)
			return
		}
		_ = b.Client.SendPhotoBytes(chatID, msgID, "pixel.png", outBytes, "")

	case "/sketch", ".سكيتش":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على صورة بالأمر <code>.سكيتش</code>", nil)
			return
		}
		outBytes, err := commands.ApplyPencilSketchBytes(imgBytes)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر معالجة الصورة.", nil)
			return
		}
		_ = b.Client.SendPhotoBytes(chatID, msgID, "sketch.jpg", outBytes, "")

	case "/fonts", ".قائمة الخطوط", ".الخطوط":
		_ = b.Client.SendMessage(chatID, msgID, escHTML(commands.FormatFontListClean()), nil)

	case "/font", ".خط":
		fields := strings.Fields(arg)
		if len(fields) < 2 {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب رقم الخط ثم النص، مثال: <code>.خط 1 Hello</code>", nil)
			return
		}
		idx, _ := strconv.Atoi(fields[0])
		styled, err := commands.ApplyFontClean(idx, strings.TrimSpace(arg[len(fields[0]):]))
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(styled), nil)

	// Section 04: Links & QR
	case "/qr", ".qr":
		if arg == "" && msg.ReplyToMessage != nil {
			arg = strings.TrimSpace(msg.ReplyToMessage.Text)
		}
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب النص أو الرابط بعد <code>.qr</code>", nil)
			return
		}
		pngBytes, err := commands.EncodeQRBytes(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر إنشاء رمز QR.", nil)
			return
		}
		_ = b.Client.SendPhotoBytes(chatID, msgID, "qr.png", pngBytes, "")

	case "/unqr", ".فك qr":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على صورة تحتوي على رمز QR.", nil)
			return
		}
		decoded, err := commands.DecodeQRBytes(imgBytes)
		if err != nil || len(decoded) == 0 {
			_ = b.Client.SendMessage(chatID, msgID, "لم يتم العثور على رمز QR واضح في الصورة.", nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, "<b>[ محتوى QR ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n"+escHTML(strings.Join(decoded, "\n")), nil)

	case "/short", ".اختصار":
		u := extractTelegramURL(arg, msg)
		if u == "" {
			_ = b.Client.SendMessage(chatID, msgID, "أرسل الرابط بعد <code>.اختصار</code> أو رد على رسالة فيها رابط.", nil)
			return
		}
		short, err := commands.ShortenURLClean(u)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, "<b>[ تم اختصار الرابط ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n"+escHTML(short), nil)

	case "/unshort", ".فك اختصار":
		u := extractTelegramURL(arg, msg)
		if u == "" {
			_ = b.Client.SendMessage(chatID, msgID, "أرسل الرابط بعد <code>.فك اختصار</code> أو رد على رسالة فيها رابط.", nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(commands.InspectURLClean(u, false)), nil)

	case "/check", ".فحص رابط", ".فحص":
		u := extractTelegramURL(arg, msg)
		if u == "" {
			_ = b.Client.SendMessage(chatID, msgID, "أرسل الرابط بعد <code>.فحص</code> أو رد على رسالة فيها رابط.", nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(commands.InspectURLClean(u, true)), nil)

	// Section 05: Games (Akinator, Chess, XO)
	case "/chess", ".شطرنج":
		_ = b.Client.SendMessage(chatID, msgID, "<b>[ الشطرنج الاحترافي ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر نمط اللعب للبدء:", chessModeKeyboard())

	case "/xo", ".اكس او":
		_ = b.Client.SendMessage(chatID, msgID, "<b>[ لعبة X - O ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر الصعوبة أو اللعب أونلاين:", xoModeKeyboard())

	case "/setname", ".اسمي":
		if msg.From == nil {
			return
		}
		if strings.TrimSpace(arg) == "" {
			b.mu.Lock()
			b.pendingAction[msg.From.ID] = tgPendingAction{Kind: "set_username"}
			b.mu.Unlock()
			_ = b.Client.SendMessage(chatID, msgID, "أرسل اسم المستخدم (يوزرنيم) بالإنجليزية (3-20 حرفاً) ليُحفظ في البوت:", nil)
			return
		}
		prof, err := globalPlayers.SetUsername(msg.From.ID, chatID, arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("تم حفظ اسمك في البوت: <b>%s</b>", escHTML(prof.Username)), nil)

	case "/join", ".انضمام":
		if msg.From == nil || strings.TrimSpace(arg) == "" {
			_ = b.Client.SendMessage(chatID, msgID, "أرسل كود الغرفة بعد الأمر، مثال: <code>/join K7M2</code>", nil)
			return
		}
		b.joinOnlineRoom(chatID, msgID, msg.From.ID, msg.From.FirstName, arg)

	case "/akinator", ".اكيناتور", ".أكيناتور", ".مارد", ".المارد":
		state, err := commands.StartAkinatorClean()
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		b.mu.Lock()
		b.akiSessions[strconv.FormatInt(chatID, 10)] = state
		b.mu.Unlock()
		txt := fmt.Sprintf("<b>[ أكيناتور — السؤال %d ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n%s", state.Step, escHTML(state.Question))
		_ = b.Client.SendMessage(chatID, msgID, txt, akiQuestionKeyboard(false))

	// Section 06: Religious (Quran, Tafsir, Asma, Hadith, Prayer — NO Seerah)
	case "/quran", ".قران", ".قرآن":
		_ = b.Client.SendMessage(chatID, msgID, "<b>[ القرآن الكريم — اختر الجزء ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر أي جزء لتصفح السور أو تحميله بصيغة PDF:", quranJuzKeyboard(1))

	case "/surah", ".سورة":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب اسم السورة أو رقمها، مثال: <code>.سورة الكهف</code>", nil)
			return
		}
		pdfBytes, fname, err := commands.BuildSurahPDFBytes(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendDocumentBytes(chatID, msgID, fname, pdfBytes, "")

	case "/tafsir", ".تفسير":
		res, err := commands.FetchTafsirClean(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(res), nil)

	case "/asma", ".اسماء الله", ".أسماء الله":
		_ = b.Client.SendMessage(chatID, msgID, escHTML(commands.FetchAsmaAlHusnaClean()), nil)

	case "/hadith", ".حديث", ".قائمة الاحاديث":
		if cmd == ".قائمة الاحاديث" {
			cats := commands.GetHadithCategoriesClean()
			var rows [][]InlineKeyboardButton
			var row []InlineKeyboardButton
			for i, c := range cats {
				if i >= 12 {
					break
				}
				lbl := c.Title
				if len([]rune(lbl)) > 24 {
					lbl = string([]rune(lbl)[:24]) + "..."
				}
				row = append(row, InlineKeyboardButton{Text: lbl, CallbackData: "hadith:cat:" + strconv.Itoa(c.Index)})
				if len(row) == 2 {
					rows = append(rows, row)
					row = nil
				}
			}
			if len(row) > 0 {
				rows = append(rows, row)
			}
			rows = append(rows, []InlineKeyboardButton{{Text: "حديث عشوائي", CallbackData: "hadith:rand"}})
			_ = b.Client.SendMessage(chatID, msgID, "<b>[ أقسام الأحاديث الشريفة ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر القسم لعرض حديث مع الشرح:", &InlineKeyboardMarkup{InlineKeyboard: rows})
			return
		}
		idx, _ := strconv.Atoi(strings.TrimSpace(arg))
		hText, err := commands.FetchHadithClean(idx)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		mk := backToMenuKeyboard([]InlineKeyboardButton{{Text: "حديث آخر", CallbackData: "hadith:rand"}})
		_ = b.Client.SendMessage(chatID, msgID, escHTML(hText), mk)

	case "/prayer", ".مواعيد صلاة", ".مواعيد الصلاة":
		if arg == "" {
			arg = "Riyadh"
		}
		res, err := commands.FetchPrayerClean(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(res), nil)

	// Section 07: Dedicated Special Tools (Wikipedia Upgraded, Weather, TempMail)
	case "/wiki", ".ويكيبيديا", ".ويكي", ".من هو", ".من هي":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب اسم الموضوع أو الشخصية بعد الأمر، مثال:\n<code>.ويكيبيديا ابن سينا</code>", nil)
			return
		}
		res, err := commands.FetchWikiRich(arg, "", "")
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		b.sendWikiRichMessage(chatID, msgID, res)

	case "/weather", ".طقس":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب اسم المدينة، مثال: <code>.طقس الرياض</code>", nil)
			return
		}
		res, err := commands.FetchWeatherClean(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(res), nil)

	case "/tempmail", ".ايميل", ".إيميل":
		addr, token, err := commands.CreateTempMailClean()
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		mid := strconv.FormatInt(time.Now().UnixNano(), 36)
		b.mu.Lock()
		b.mailSess[mid] = tgTempMailSession{Address: addr, Token: token}
		b.mu.Unlock()
		mk := &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{
			{{Text: "تحديث صندوق الوارد", CallbackData: "tempmail:check:" + mid}},
		}}
		_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("<b>[ البريد المؤقت ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n<code>%s</code>\n\nاضغط تحديث لقراءة الرسائل وأكواد التفعيل الواردة.", escHTML(addr)), mk)
	}
}

func (b *Bot) addMediaToUserPack(msg *Message, ps *tgStickerPackSession) {
	imgBytes, _, ok := b.extractPhotoBytes(msg)
	if !ok {
		return
	}
	b.addRawToUserPack(msg.Chat.ID, msg.MessageID, msg.From.ID, imgBytes, ps)
}

func (b *Bot) addRawToUserPack(chatID, msgID, userID int64, raw []byte, ps *tgStickerPackSession) {
	png512, err := commands.StickerPackPNG512(raw)
	if err != nil {
		_ = b.Client.SendMessage(chatID, msgID, "تعذر تحويل الصورة لتنسيق حزمة تليجرام.", nil)
		return
	}
	b.mu.Lock()
	alreadyCreated := ps.Created
	b.mu.Unlock()

	if !alreadyCreated {
		err = b.Client.CreateNewStickerSet(userID, ps.SetName, ps.Title, png512)
	} else {
		err = b.Client.AddStickerToSet(userID, ps.SetName, png512)
	}
	if err != nil {
		_ = b.Client.SendMessage(chatID, msgID, "فشل إضافة الملصق للحزمة: "+escHTML(err.Error()), nil)
		return
	}
	b.mu.Lock()
	ps.Created = true
	ps.Count++
	cnt := ps.Count
	b.mu.Unlock()
	mk := &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{
		{{Text: "فتح الحزمة وإضافتها", URL: "https://t.me/addstickers/" + ps.SetName}},
	}}
	_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("تمت إضافة الملصق رقم %d إلى الحزمة <b>%s</b>.", cnt, escHTML(ps.Title)), mk)
}

func (b *Bot) sendWikiRichMessage(chatID, msgID int64, res *commands.WikiRichResult) {
	if res.ThumbURL != "" {
		_ = b.Client.SendPhotoURL(chatID, msgID, res.ThumbURL, fmt.Sprintf("<b>[ %s ]</b>", escHTML(res.Title)))
	}
	body := fmt.Sprintf("<b>[ %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n%s", escHTML(res.Title), escHTML(res.Extract))
	if res.PageURL != "" {
		body += "\n\nالرابط: " + escHTML(res.PageURL)
	}
	var rows [][]InlineKeyboardButton
	for i, alt := range res.Alternatives {
		if i >= 3 {
			break
		}
		wid := strconv.FormatInt(time.Now().UnixNano()+int64(i), 36)
		b.mu.Lock()
		b.wikiAlts[wid] = tgWikiAltEntry{Title: alt.Title, Lang: alt.Lang}
		b.mu.Unlock()
		rows = append(rows, []InlineKeyboardButton{{
			Text:         alt.Title,
			CallbackData: "wiki:alt:" + wid,
		}})
	}
	var mk *InlineKeyboardMarkup
	if len(rows) > 0 {
		mk = &InlineKeyboardMarkup{InlineKeyboard: rows}
	}
	_ = b.Client.SendMessage(chatID, msgID, body, mk)
}

func formatMangaCardText(m commands.MangaCandidate, totalCh int, page int) string {
	src := "MangaDex"
	if m.Source == "mangapill" {
		src = "MangaPill"
	}
	meta := src
	if m.Status != "" && m.Status != src {
		meta += " | " + m.Status
	}
	if m.Year > 0 {
		meta += fmt.Sprintf(" | %d", m.Year)
	}
	return fmt.Sprintf("<b>[ %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nالمصدر: <code>%s</code>\nإجمالي الفصول المتاحة: <code>%d</code>\nصفحة: <code>%d</code>\n\nاختر الفصل المطلوب للتحميل بصيغة PDF:", escHTML(m.Title), escHTML(meta), totalCh, page)
}

func filterMangaChapters(chapters []commands.MangaChapterCandidate, lang string) ([]commands.MangaChapterCandidate, []int) {
	var filtered []commands.MangaChapterCandidate
	var indices []int
	for i, c := range chapters {
		if lang == "" || strings.EqualFold(c.Lang, lang) {
			filtered = append(filtered, c)
			indices = append(indices, i)
		}
	}
	return filtered, indices
}

func buildMangaChapterKeyboard(sid string, chapters []commands.MangaChapterCandidate, langFilter string, page int) *InlineKeyboardMarkup {
	arCount, enCount := 0, 0
	for _, c := range chapters {
		if strings.EqualFold(c.Lang, "ar") {
			arCount++
		} else if strings.EqualFold(c.Lang, "en") {
			enCount++
		}
	}

	filtered, origIndices := filterMangaChapters(chapters, langFilter)
	const perPage = 10
	totalPages := (len(filtered) + perPage - 1) / perPage
	if totalPages < 1 {
		totalPages = 1
	}
	if page < 0 {
		page = 0
	} else if page >= totalPages {
		page = totalPages - 1
	}

	start := page * perPage
	end := start + perPage
	if end > len(filtered) {
		end = len(filtered)
	}

	var rows [][]InlineKeyboardButton
	if arCount > 0 && enCount > 0 {
		rows = append(rows, []InlineKeyboardButton{
			{Text: fmt.Sprintf("الكل (%d)", len(chapters)), CallbackData: fmt.Sprintf("manga:filter:%s:all", sid)},
			{Text: fmt.Sprintf("عربي (%d)", arCount), CallbackData: fmt.Sprintf("manga:filter:%s:ar", sid)},
			{Text: fmt.Sprintf("إنجليزي (%d)", enCount), CallbackData: fmt.Sprintf("manga:filter:%s:en", sid)},
		})
	}

	var row []InlineKeyboardButton
	for i := start; i < end; i++ {
		c := filtered[i]
		origIdx := origIndices[i]
		lbl := fmt.Sprintf("Ch %s [%s]", c.Chapter, strings.ToUpper(c.Lang))
		row = append(row, InlineKeyboardButton{
			Text:         lbl,
			CallbackData: fmt.Sprintf("manga:ch:%s:%d", sid, origIdx),
		})
		if len(row) == 2 {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}

	if totalPages > 1 {
		var nav []InlineKeyboardButton
		if page > 0 {
			nav = append(nav, InlineKeyboardButton{Text: "<< الأول", CallbackData: fmt.Sprintf("manga:page:%s:0", sid)})
			nav = append(nav, InlineKeyboardButton{Text: "< السابق", CallbackData: fmt.Sprintf("manga:page:%s:%d", sid, page-1)})
		}
		nav = append(nav, InlineKeyboardButton{Text: fmt.Sprintf("%d/%d", page+1, totalPages), CallbackData: fmt.Sprintf("manga:page:%s:%d", sid, page)})
		if page+1 < totalPages {
			nav = append(nav, InlineKeyboardButton{Text: "التالي >", CallbackData: fmt.Sprintf("manga:page:%s:%d", sid, page+1)})
			nav = append(nav, InlineKeyboardButton{Text: "الأخير >>", CallbackData: fmt.Sprintf("manga:page:%s:%d", sid, totalPages-1)})
		}
		rows = append(rows, nav)
	}
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (b *Bot) lookupChessGame(gid string) *games.ChessGame {
	if strings.HasPrefix(gid, "room:") {
		if room := globalPlayers.GetRoom(strings.TrimPrefix(gid, "room:")); room != nil {
			return room.Chess
		}
		return nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.chessSess[gid]
}

func (b *Bot) sendChessBoard(chatID, replyToID int64, g *games.ChessGame, gid, note string) {
	pngBytes, err := g.RenderBoardPNG()
	if err != nil {
		_ = b.Client.SendMessage(chatID, replyToID, "تعذر رسم رقعة الشطرنج.", nil)
		return
	}
	turnTxt := "الأبيض"
	if g.Turn == -1 {
		turnTxt = "الأسود"
	}
	statusLine := "الدور: <b>" + turnTxt + "</b>"
	if g.InCheck(g.Turn) && g.Status == "" {
		statusLine += " (كش ملك!)"
	}
	var mk *InlineKeyboardMarkup
	switch g.Status {
	case "white_win":
		statusLine = "انتهت المباراة: <b>فاز الأبيض (كش مات)</b>"
		mk = chessModeKeyboard()
	case "black_win":
		statusLine = "انتهت المباراة: <b>فاز الأسود (كش مات)</b>"
		mk = chessModeKeyboard()
	case "stalemate":
		statusLine = "انتهت المباراة: <b>تعادل (Stalemate)</b>"
		mk = chessModeKeyboard()
	case "draw":
		statusLine = "انتهت المباراة: <b>تعادل</b>"
		mk = chessModeKeyboard()
	default:
		mk = chessPieceKeyboard(g, gid)
	}

	if strings.HasPrefix(gid, "room:") {
		if room := globalPlayers.GetRoom(strings.TrimPrefix(gid, "room:")); room != nil {
			header := fmt.Sprintf("<b>[ شطرنج أونلاين | الأبيض: %s ضد الأسود: %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n%s",
				escHTML(room.HostName), escHTML(room.GuestName), statusLine)
			if note != "" {
				header += "\n" + escHTML(note)
			}
			if room.HostChatID != 0 {
				if room.HostMsgID > 0 {
					_ = b.Client.EditMessageMediaBytes(room.HostChatID, room.HostMsgID, "chess.png", pngBytes, header, mk)
				} else if newID, err := b.Client.SendPhotoBytesWithMarkupID(room.HostChatID, 0, "chess.png", pngBytes, header, mk); err == nil {
					room.HostMsgID = newID
				}
			}
			if room.GuestChatID != 0 {
				if room.GuestMsgID > 0 {
					_ = b.Client.EditMessageMediaBytes(room.GuestChatID, room.GuestMsgID, "chess.png", pngBytes, header, mk)
				} else if newID, err := b.Client.SendPhotoBytesWithMarkupID(room.GuestChatID, 0, "chess.png", pngBytes, header, mk); err == nil {
					room.GuestMsgID = newID
				}
			}
			return
		}
	}

	caption := fmt.Sprintf("<b>[ الشطرنج ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n%s", statusLine)
	if note != "" {
		caption += "\n" + escHTML(note)
	}
	b.mu.RLock()
	existingID := b.chessMsgIDs[gid]
	b.mu.RUnlock()
	if existingID > 0 {
		if err := b.Client.EditMessageMediaBytes(chatID, existingID, "chess.png", pngBytes, caption, mk); err == nil {
			return
		}
	}
	if newID, err := b.Client.SendPhotoBytesWithMarkupID(chatID, replyToID, "chess.png", pngBytes, caption, mk); err == nil && newID > 0 {
		b.mu.Lock()
		b.chessMsgIDs[gid] = newID
		b.mu.Unlock()
	}
}

func (b *Bot) handleOnlineCallback(cq *CallbackQuery, chatID, msgID int64, data string, editCurrent func(string, *InlineKeyboardMarkup)) {
	userID := cq.From.ID
	globalPlayers.TouchChat(userID, chatID, cq.From.FirstName)

	switch {
	case data == "online:setname":
		b.mu.Lock()
		b.pendingAction[userID] = tgPendingAction{Kind: "set_username"}
		b.mu.Unlock()
		cur := "غير محدد"
		if p, ok := globalPlayers.Get(userID); ok && p.Username != "" {
			cur = p.Username
		}
		editCurrent(fmt.Sprintf("<b>[ اسم اللاعب المحفوظ ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاسمك الحالي: <b>%s</b>\n\nأرسل الآن اسم المستخدم الجديد بالإنجليزية (3-20 حرفاً):", escHTML(cur)), backToMenuKeyboard())

	case strings.HasPrefix(data, "online:menu:"):
		gameType := strings.TrimPrefix(data, "online:menu:")
		p, ok := globalPlayers.Get(userID)
		if !ok || p.Username == "" {
			b.mu.Lock()
			b.pendingAction[userID] = tgPendingAction{Kind: "set_username", Extra: gameType}
			b.mu.Unlock()
			editCurrent("<b>[ اللعب أونلاين ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nقبل اللعب أونلاين، اختر لنفسك اسم مستخدم (يوزرنيم) ليُحفظ في البوت:\nأرسل الاسم الآن بالإنجليزية (3-20 حرفاً):", backToMenuKeyboard())
			return
		}
		editCurrent(fmt.Sprintf("<b>[ اللعب أونلاين — %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاسمك المحفوظ: <b>%s</b>\nاختر طريقة اللعب مع صديقك:", strings.ToUpper(gameType), escHTML(p.Username)), onlineRoomMenuKeyboard(gameType))

	case strings.HasPrefix(data, "online:create:"):
		gameType := strings.TrimPrefix(data, "online:create:")
		p, _ := globalPlayers.Get(userID)
		name := p.Username
		if name == "" {
			name = cq.From.FirstName
		}
		room := globalPlayers.CreateRoom(gameType, userID, chatID, name)
		editCurrent(fmt.Sprintf("<b>[ غرفة أونلاين جاهزة ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nكود الغرفة: <code>%s</code>\n\nأرسل هذا الكود لصديقك ليكتب:\n<code>/join %s</code>\nأو اضغط دعوة صديق باليوزرنيم.", room.Code, room.Code), onlineRoomMenuKeyboard(gameType))

	case strings.HasPrefix(data, "online:join:"):
		gameType := strings.TrimPrefix(data, "online:join:")
		b.mu.Lock()
		b.pendingAction[userID] = tgPendingAction{Kind: "join_room", Extra: gameType}
		b.mu.Unlock()
		editCurrent("<b>[ انضمام لغرفة أونلاين ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nأرسل كود الغرفة المكون من 4 أحرف/أرقام:", backToMenuKeyboard())

	case strings.HasPrefix(data, "online:invite:"):
		gameType := strings.TrimPrefix(data, "online:invite:")
		b.mu.Lock()
		b.pendingAction[userID] = tgPendingAction{Kind: "invite_user", Extra: gameType}
		b.mu.Unlock()
		editCurrent("<b>[ دعوة صديق باليوزرنيم ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nأرسل يوزرنيم صديقك المحفوظ في البوت لدعوته مباشرة:", backToMenuKeyboard())

	case strings.HasPrefix(data, "online:accept:"):
		code := strings.TrimPrefix(data, "online:accept:")
		b.joinOnlineRoom(chatID, msgID, userID, cq.From.FirstName, code)
	}
}

func (b *Bot) joinOnlineRoom(chatID, msgID, userID int64, firstName, rawCode string) {
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	room := globalPlayers.GetRoom(code)
	if room == nil {
		_ = b.Client.SendMessage(chatID, msgID, "كود الغرفة غير صحيح أو منتهي.", nil)
		return
	}
	if room.HostID == userID {
		_ = b.Client.SendMessage(chatID, msgID, "لا يمكنك الانضمام لغرفتك الخاصة، شارك الكود مع صديقك.", nil)
		return
	}
	p, _ := globalPlayers.Get(userID)
	guestName := p.Username
	if guestName == "" {
		guestName = firstName
	}
	room.GuestID = userID
	room.GuestChatID = chatID
	room.GuestName = guestName

	if room.GameType == "chess" && room.Chess != nil {
		room.Chess.BlackID = userID
		gid := "room:" + room.Code
		b.sendChessBoard(chatID, 0, room.Chess, gid, "بدأت المباراة الأونلاين! الأبيض يبدأ.")
		return
	}
	if room.XO != nil {
		room.XO.PlayerO = userID
		gid := "room:" + room.Code
		header := fmt.Sprintf("<b>[ X - O أونلاين | %s ضد %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nالدور الحالي: <b>X</b>", escHTML(room.HostName), escHTML(room.GuestName))
		mk := xoBoardKeyboard(room.XO, gid)
		if id1, err := b.Client.SendMessageWithID(room.HostChatID, 0, header, mk); err == nil {
			room.HostMsgID = id1
		}
		if id2, err := b.Client.SendMessageWithID(room.GuestChatID, 0, header, mk); err == nil {
			room.GuestMsgID = id2
		}
	}
}

func (b *Bot) sendPinterestCategory(chatID, replyToID int64, query, aspect string, count int) {
	if count < 1 {
		count = 4
	}
	suffixMap := map[string]string{
		"icon":      " icons",
		"banner":    " banner",
		"wallpaper": " wallpaper",
	}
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
		_ = b.Client.SendMessage(chatID, replyToID, "لم يتم العثور على نتائج مطابقة.", nil)
		return
	}
	if aspect == "gif" {
		sent := 0
		for _, p := range pins {
			if sent >= count {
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
			if b.Client.SendAnimationBytes(chatID, replyToID, fname, raw, "") == nil {
				sent++
			}
		}
		if sent == 0 {
			_ = b.Client.SendMessage(chatID, replyToID, "تعذر تحميل صور GIF من بينتريست.", nil)
		}
		return
	}
	if aspect == "video" {
		sent := 0
		for _, p := range pins {
			if sent >= count {
				break
			}
			fp, _, _, _, cleanup, errMsg := commands.DownloadMediaCore(p.URL, "video", "")
			if errMsg == "" && fp != "" {
				_ = b.Client.SendVideoFile(chatID, replyToID, fp, "")
				cleanup()
				sent++
			}
		}
		return
	}
	b.sendPinSliceAsAlbum(chatID, replyToID, pins, count, fmt.Sprintf("<b>[ بينتريست — %s ]</b>", escHTML(query)))
}

func (b *Bot) sendMatchingAlbums(chatID, replyToID int64, query string, peopleCount, setCount int) {
	if peopleCount < 2 || peopleCount > 5 {
		peopleCount = 2
	}
	if setCount < 1 {
		setCount = 1
	} else if setCount > 10 {
		setCount = 10
	}
	chatKey := "tg:" + strconv.FormatInt(chatID, 10)
	seen := pinterest.GetSeenMatchingPins(chatKey)
	results, _ := pinterest.SearchPinterestMatchingSets(query, peopleCount, setCount, seen, "")
	if len(results) < 2 {
		_ = b.Client.SendMessage(chatID, replyToID, "لم يتم العثور على منشورات تطقيم متعددة الصور لهذا البحث.", nil)
		return
	}

	type albumGroup struct {
		pinID string
		urls  []string
	}
	var groups []albumGroup
	idxByPin := make(map[string]int)
	for _, r := range results {
		if r.ID != "" {
			pinterest.RecordSeenMatchingPin(chatKey, r.ID)
		}
		key := r.ID
		if key == "" {
			key = "anon"
		}
		if idx, exists := idxByPin[key]; exists {
			groups[idx].urls = append(groups[idx].urls, r.URL)
		} else {
			idxByPin[key] = len(groups)
			groups = append(groups, albumGroup{pinID: r.ID, urls: []string{r.URL}})
		}
	}

	sentAlbums := 0
	for i, g := range groups {
		imgs := downloadURLsConcurrently(g.urls, len(g.urls))
		if len(imgs) >= 2 {
			caption := fmt.Sprintf("<b>[ تطقيم %d — %d أشخاص ]</b>", i+1, len(imgs))
			if err := b.Client.SendMediaGroupBytes(chatID, replyToID, imgs, caption); err == nil {
				sentAlbums++
			}
		}
	}
	if sentAlbums == 0 {
		_ = b.Client.SendMessage(chatID, replyToID, "تعذر تحميل صور التطقيم.", nil)
	}
}

func (b *Bot) sendPinSliceAsAlbum(chatID, replyToID int64, pins []pinterest.PinResult, count int, caption string) {
	var urls []string
	for _, p := range pins {
		if len(urls) >= count || len(urls) >= 10 {
			break
		}
		urls = append(urls, p.URL)
	}
	imgs := downloadURLsConcurrently(urls, 10)
	if len(imgs) == 0 {
		_ = b.Client.SendMessage(chatID, replyToID, "تعذر تحميل الصور.", nil)
		return
	}
	if len(imgs) == 1 {
		_ = b.Client.SendPhotoBytes(chatID, replyToID, "image.jpg", imgs[0], caption)
		return
	}
	_ = b.Client.SendMediaGroupBytes(chatID, replyToID, imgs, caption)
}

func (b *Bot) executeMangaSearch(chatID, replyToID int64, source, query string) {
	items, err := commands.SearchMangaBySourceClean(source, query)
	if err != nil {
		_ = b.Client.SendMessage(chatID, replyToID, escHTML(err.Error()), nil)
		return
	}
	sid := strconv.FormatInt(time.Now().UnixNano(), 36)
	b.mu.Lock()
	b.mangaSess[sid] = &tgMangaSession{Results: items}
	b.mu.Unlock()
	var rows [][]InlineKeyboardButton
	for i, it := range items {
		lbl := it.Title
		if it.Status != "" {
			lbl = fmt.Sprintf("%s [%s]", lbl, it.Status)
		}
		rows = append(rows, []InlineKeyboardButton{{
			Text:         lbl,
			CallbackData: fmt.Sprintf("manga:pick:%s:%d", sid, i),
		}})
	}
	_ = b.Client.SendMessage(chatID, replyToID, fmt.Sprintf("<b>[ نتائج %s — %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر العمل لعرض فصوله:", escHTML(source), escHTML(query)), &InlineKeyboardMarkup{InlineKeyboard: rows})
}

func (b *Bot) executeBookSearch(chatID, replyToID int64, source, query string) {
	items, err := commands.SearchNovelsBySourceClean(source, query)
	if err != nil {
		_ = b.Client.SendMessage(chatID, replyToID, escHTML(err.Error()), nil)
		return
	}
	sid := strconv.FormatInt(time.Now().UnixNano(), 36)
	b.mu.Lock()
	b.novelSess[sid] = &tgNovelSession{Results: items}
	b.mu.Unlock()
	var rows [][]InlineKeyboardButton
	for i, it := range items {
		lbl := it.Title
		if it.Creator != "" && strings.ToLower(it.Creator) != "unknown" {
			lbl = fmt.Sprintf("%s — %s", lbl, it.Creator)
		}
		if len([]rune(lbl)) > 55 {
			lbl = string([]rune(lbl)[:55]) + "..."
		}
		rows = append(rows, []InlineKeyboardButton{{
			Text:         lbl,
			CallbackData: fmt.Sprintf("novel:pick:%s:%d", sid, i),
		}})
	}
	_ = b.Client.SendMessage(chatID, replyToID, fmt.Sprintf("<b>[ الكتب والروايات (%s) — %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر الكتاب لتحميله:", escHTML(source), escHTML(query)), &InlineKeyboardMarkup{InlineKeyboard: rows})
}

func (b *Bot) extractDocumentOrPhotoBytes(msg *Message) ([]byte, string, bool) {
	target := msg
	if target.Document == nil && len(target.Photo) == 0 && msg.ReplyToMessage != nil {
		target = msg.ReplyToMessage
	}
	if target.Document != nil {
		data, name, err := b.Client.DownloadFile(target.Document.FileID)
		if name == "" {
			name = "document.bin"
		}
		return data, name, err == nil && len(data) > 0
	}
	if len(target.Photo) > 0 {
		best := target.Photo[len(target.Photo)-1]
		data, name, err := b.Client.DownloadFile(best.FileID)
		if name == "" {
			name = "image.jpg"
		}
		return data, name, err == nil && len(data) > 0
	}
	return nil, "", false
}

func (b *Bot) extractPhotoBytes(msg *Message) ([]byte, string, bool) {
	target := msg
	if len(target.Photo) == 0 && target.Sticker == nil && msg.ReplyToMessage != nil {
		target = msg.ReplyToMessage
	}
	if len(target.Photo) > 0 {
		best := target.Photo[len(target.Photo)-1]
		data, name, err := b.Client.DownloadFile(best.FileID)
		return data, name, err == nil && len(data) > 0
	}
	if target.Sticker != nil {
		data, name, err := b.Client.DownloadFile(target.Sticker.FileID)
		return data, name, err == nil && len(data) > 0
	}
	if target.Document != nil && strings.HasPrefix(target.Document.MimeType, "image/") {
		data, name, err := b.Client.DownloadFile(target.Document.FileID)
		return data, name, err == nil && len(data) > 0
	}
	return nil, "", false
}

func (b *Bot) extractReplyAudioOrVideo(msg *Message) ([]byte, bool) {
	target := msg
	if target.ReplyToMessage != nil {
		target = target.ReplyToMessage
	}
	var fileID string
	switch {
	case target.Voice != nil:
		fileID = target.Voice.FileID
	case target.Audio != nil:
		fileID = target.Audio.FileID
	case target.Video != nil:
		fileID = target.Video.FileID
	case target.Document != nil && (strings.HasPrefix(target.Document.MimeType, "audio/") || strings.HasPrefix(target.Document.MimeType, "video/")):
		fileID = target.Document.FileID
	}
	if fileID == "" {
		return nil, false
	}
	data, _, err := b.Client.DownloadFile(fileID)
	return data, err == nil && len(data) > 0
}

func parseQueryAndTrailCount(raw string, defCount, maxCount int) (string, int) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return "", defCount
	}
	if len(fields) > 1 {
		if n, err := strconv.Atoi(fields[len(fields)-1]); err == nil && n > 0 {
			if n > maxCount {
				n = maxCount
			}
			return strings.Join(fields[:len(fields)-1], " "), n
		}
	}
	return strings.Join(fields, " "), defCount
}

func extractTelegramURL(arg string, msg *Message) string {
	if u := reURLInText.FindString(arg); u != "" {
		return u
	}
	if fields := strings.Fields(arg); len(fields) > 0 && strings.Contains(fields[0], ".") {
		return fields[0]
	}
	if msg.ReplyToMessage != nil {
		src := msg.ReplyToMessage.Text + " " + msg.ReplyToMessage.Caption
		if u := reURLInText.FindString(src); u != "" {
			return u
		}
	}
	return ""
}
