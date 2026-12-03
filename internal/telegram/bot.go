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
	"whatsapp-bot/internal/pinterest"
	"whatsapp-bot/internal/stickers"
)

var reURLInText = regexp.MustCompile(`https?://[^\s<>"]+`)

type pinSession struct {
	Query  string
	Count  int
	ChatID int64
}

// Bot orchestrates Telegram updates and routes commands to shared core services.
type Bot struct {
	Client      *Client
	pinSessions map[string]pinSession
	pinMu       sync.RWMutex
}

// NewBot initializes a Bot instance with a Bot API token.
func NewBot(token string) *Bot {
	return &Bot{
		Client:      NewClient(token),
		pinSessions: make(map[string]pinSession),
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

// RegisterCommands configures native "/" command hints in Telegram.
func (b *Bot) RegisterCommands() {
	cmds := []BotCommand{
		{Command: "start", Description: "القائمة الرئيسية للبوت"},
		{Command: "menu", Description: "عرض دليل الأوامر التفاعلي"},
		{Command: "pin", Description: "بحث بينتريست بالأزرار والتطقيم"},
		{Command: "match", Description: "تطقيم بروفايلات (2 إلى 5 أشخاص)"},
		{Command: "dl", Description: "تحميل فيديو (يوتيوب / تيك توك / انستا)"},
		{Command: "song", Description: "تحميل صوت MP3"},
		{Command: "lyrics", Description: "كلمات الأغنية مع الغلاف"},
		{Command: "quran", Description: "تصفح القرآن الكريم (30 جزء PDF)"},
		{Command: "tafsir", Description: "التفسير الميسر لسورة أو آية"},
		{Command: "wiki", Description: "ملخص ويكيبيديا مع الصورة"},
		{Command: "weather", Description: "حالة الطقس لمدينة"},
		{Command: "prayer", Description: "مواعيد الصلاة لمدينة"},
		{Command: "tr", Description: "ترجمة فورية للنص"},
		{Command: "tts", Description: "تحويل النص إلى رسالة صوتية"},
		{Command: "stt", Description: "تفريغ الصوت أو الفيديو لنص"},
		{Command: "short", Description: "اختصار رابط طويل"},
		{Command: "unshort", Description: "كشف الوجهة الحقيقية للرابط"},
		{Command: "check", Description: "فحص أمان الرابط والتحويلات"},
		{Command: "sticker", Description: "تحويل صورة إلى ملصق"},
		{Command: "qr", Description: "إنشاء رمز QR"},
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

func (b *Bot) savePinSession(chatID int64, query string, count int) string {
	id := strconv.FormatInt(time.Now().UnixNano(), 36)
	b.pinMu.Lock()
	b.pinSessions[id] = pinSession{Query: query, Count: count, ChatID: chatID}
	if len(b.pinSessions) > 300 {
		for k := range b.pinSessions {
			delete(b.pinSessions, k)
			if len(b.pinSessions) <= 200 {
				break
			}
		}
	}
	b.pinMu.Unlock()
	return id
}

func (b *Bot) getPinSession(id string) (pinSession, bool) {
	b.pinMu.RLock()
	s, ok := b.pinSessions[id]
	b.pinMu.RUnlock()
	return s, ok
}

func normalizeTelegramCommand(rawText string) (cmd string, arg string) {
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		return "", ""
	}
	twoWord := []string{".فك اختصار", ".فحص رابط", ".فك qr", ".اسم انمي", ".اسم الانمي", ".اسم مانجا", ".اسم المانجا", ".اسم الاغنية", ".اسم الأغنية", ".بيكسل ارت", ".بيكسل آرت", ".مواعيد صلاة", ".مواعيد الصلاة", ".اسماء الله", ".أسماء الله", ".قائمة الخطوط"}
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
	if cq.Message == nil {
		return
	}
	chatID := cq.Message.Chat.ID
	msgID := cq.Message.MessageID
	data := cq.Data

	switch {
	case data == "menu:home":
		_ = b.Client.EditMessageText(chatID, msgID, mainMenuText(), mainMenuKeyboard())
	case strings.HasPrefix(data, "menu:cat:"):
		cat := strings.TrimPrefix(data, "menu:cat:")
		_ = b.Client.EditMessageText(chatID, msgID, categoryMenuText(cat), backToMenuKeyboard())
	case strings.HasPrefix(data, "menu:quran:"):
		page, _ := strconv.Atoi(strings.TrimPrefix(data, "menu:quran:"))
		if page != 2 {
			page = 1
		}
		_ = b.Client.EditMessageText(chatID, msgID, "<b>[ القرآن الكريم — اختر الجزء ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر أي جزء لتصفح السور أو تحميله بصيغة PDF:", quranJuzKeyboard(page))
	case strings.HasPrefix(data, "quran:juz:"):
		juz, _ := strconv.Atoi(strings.TrimPrefix(data, "quran:juz:"))
		surahs, err := commands.GetQuranJuzSurahs(juz)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر جلب سور الجزء المطلوب.", nil)
			return
		}
		_ = b.Client.EditMessageText(chatID, msgID, fmt.Sprintf("<b>[ الجزء %d — اختر السورة ]</b>\n━━━━━━━━━━━━━━━━━━━━━━", juz), quranSurahsKeyboard(juz, surahs))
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
	case strings.HasPrefix(data, "pin:askmatch:"):
		sid := strings.TrimPrefix(data, "pin:askmatch:")
		sess, ok := b.getPinSession(sid)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "انتهت صلاحية الجلسة، أعد كتابة أمر البحث.", nil)
			return
		}
		_ = b.Client.EditMessageText(chatID, msgID, fmt.Sprintf("<b>[ التطقيم ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nالبحث: <code>%s</code>\nالعدد المطلوب: <code>%d</code>\n\nاختر عدد الأشخاص (من 2 إلى 5):", escHTML(sess.Query), sess.Count), pinMatchPeopleKeyboard(sid))
	case strings.HasPrefix(data, "pin:back:"):
		sid := strings.TrimPrefix(data, "pin:back:")
		sess, ok := b.getPinSession(sid)
		if !ok {
			return
		}
		_ = b.Client.EditMessageText(chatID, msgID, fmt.Sprintf("<b>[ بينتريست ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر نوع الصور لـ <code>%s</code>:", escHTML(sess.Query)), pinTypeKeyboard(sid))
	case strings.HasPrefix(data, "pin:match:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		sess, ok := b.getPinSession(parts[2])
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "انتهت صلاحية الجلسة، أعد كتابة أمر البحث.", nil)
			return
		}
		peopleCount, _ := strconv.Atoi(parts[3])
		b.sendMatchingAlbums(chatID, msgID, sess.Query, peopleCount, sess.Count)
	case strings.HasPrefix(data, "pin:cat:"):
		parts := strings.Split(data, ":")
		if len(parts) != 4 {
			return
		}
		sess, ok := b.getPinSession(parts[2])
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "انتهت صلاحية الجلسة، أعد كتابة أمر البحث.", nil)
			return
		}
		b.sendPinterestCategory(chatID, msgID, sess.Query, parts[3], sess.Count)
	}
}

func (b *Bot) handleMessage(msg *Message) {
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

	switch cmd {
	case "/start", "/menu", "/help", ".اوامر", ".أوامر", ".مساعدة":
		_ = b.Client.SendMessage(chatID, msgID, mainMenuText(), mainMenuKeyboard())

	case "/pin", ".بينتريست", ".بحث":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب كلمة البحث بعد الأمر، مثال:\n<code>/pin anime 4</code>", nil)
			return
		}
		query, count := parseQueryAndTrailCount(arg, 4, 12)
		sid := b.savePinSession(chatID, query, count)
		_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("<b>[ بينتريست ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر نوع الصور لـ <code>%s</code> (العدد: %d):", escHTML(query), count), pinTypeKeyboard(sid))

	case "/match", ".تطقيم":
		q, peopleCount := pinterest.ParseMatchingQueryAndCount(arg)
		if q == "" && arg == "" {
			q = "anime"
		}
		b.sendMatchingAlbums(chatID, msgID, q, peopleCount, 1)

	case "/foryou", ".فوريو":
		pins := pinterest.ForYouPinterest("all")
		b.sendPinSliceAsAlbum(chatID, msgID, pins, 4, "مقترحات بينتريست")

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

	case "/song", ".اغنية", ".أغنية":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب اسم الأغنية أو الرابط بعد الأمر.", nil)
			return
		}
		target := arg
		if !strings.HasPrefix(strings.ToLower(target), "http") {
			target = "ytsearch1:" + target
		}
		filePath, _, _, _, cleanup, errMsg := commands.DownloadMediaCore(target, "audio", arg)
		defer cleanup()
		if errMsg != "" {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(errMsg), nil)
			return
		}
		data, err := os.ReadFile(filePath)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر قراءة الملف الصوتي.", nil)
			return
		}
		if err := b.Client.SendAudioBytes(chatID, msgID, "audio.mp3", data, arg); err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "فشل إرسال الصوت: "+escHTML(err.Error()), nil)
		}

	case "/lyrics", ".ليركس", ".كلمات":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب اسم الأغنية بعد الأمر، مثال:\n<code>/lyrics bohemian rhapsody</code>", nil)
			return
		}
		title, artist, album, lyrics, coverURL, err := commands.FetchLyricsClean(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		header := fmt.Sprintf("<b>[ %s — %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━", escHTML(title), escHTML(artist))
		if album != "" {
			header += "\nالألبوم: " + escHTML(album)
		}
		if coverURL != "" {
			_ = b.Client.SendPhotoURL(chatID, msgID, coverURL, header)
		} else {
			_ = b.Client.SendMessage(chatID, msgID, header, nil)
		}
		for _, chunk := range splitMessageRunes(lyrics, 3600) {
			_ = b.Client.SendMessage(chatID, 0, escHTML(chunk), nil)
		}

	case "/wiki", ".ويكيبيديا", ".ويكي", ".من هو", ".من هي":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب اسم الموضوع أو الشخصية بعد الأمر.", nil)
			return
		}
		title, desc, extract, pageURL, thumbURL, err := commands.FetchWikiClean(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		body := fmt.Sprintf("<b>[ %s ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n", escHTML(title))
		if desc != "" {
			body += fmt.Sprintf("<i>%s</i>\n\n", escHTML(desc))
		}
		body += escHTML(extract)
		if pageURL != "" {
			body += "\n\nالرابط: " + escHTML(pageURL)
		}
		if thumbURL != "" && len(body) < 950 {
			_ = b.Client.SendPhotoURL(chatID, msgID, thumbURL, body)
		} else {
			if thumbURL != "" {
				_ = b.Client.SendPhotoURL(chatID, msgID, thumbURL, fmt.Sprintf("<b>[ %s ]</b>", escHTML(title)))
			}
			_ = b.Client.SendMessage(chatID, msgID, body, nil)
		}

	case "/weather", ".طقس":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب اسم المدينة، مثال: <code>/weather الرياض</code>", nil)
			return
		}
		res, err := commands.FetchWeatherClean(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(res), nil)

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

	case "/quran", ".قران", ".قرآن":
		_ = b.Client.SendMessage(chatID, msgID, "<b>[ القرآن الكريم — اختر الجزء ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\nاختر أي جزء لتصفح السور أو تحميله بصيغة PDF:", quranJuzKeyboard(1))

	case "/surah", ".سورة":
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب اسم السورة أو رقمها، مثال: <code>/surah الكهف</code>", nil)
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

	case "/tts", ".فويس":
		if arg == "" && msg.ReplyToMessage != nil {
			arg = strings.TrimSpace(msg.ReplyToMessage.Text)
		}
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب النص بعد الأمر، مثال: <code>/tts السلام عليكم</code>", nil)
			return
		}
		mp3Bytes, err := commands.SynthesizeTTSBytes(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendVoiceBytes(chatID, msgID, "voice.mp3", mp3Bytes)

	case "/stt", ".نص", ".تفريغ":
		mediaBytes, ok := b.extractReplyAudioOrVideo(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على رسالة صوتية أو فيديو باستخدام <code>/stt</code>", nil)
			return
		}
		txt, err := commands.TranscribeMediaBytes(mediaBytes, "ar")
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(txt), nil)

	case "/tr", ".ترجم":
		targetLang := "ar"
		textToTrans := arg
		if fields := strings.Fields(arg); len(fields) >= 2 && len(fields[0]) <= 3 {
			targetLang = strings.ToLower(fields[0])
			textToTrans = strings.TrimSpace(arg[len(fields[0]):])
		} else if textToTrans == "" && msg.ReplyToMessage != nil {
			textToTrans = strings.TrimSpace(msg.ReplyToMessage.Text)
		}
		if textToTrans == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب النص أو رد على رسالة لترجمتها.", nil)
			return
		}
		translated, err := commands.TranslateText(textToTrans, targetLang)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "فشلت الترجمة: "+escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(translated), nil)

	case "/qr", ".qr":
		if arg == "" && msg.ReplyToMessage != nil {
			arg = strings.TrimSpace(msg.ReplyToMessage.Text)
		}
		if arg == "" {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب النص أو الرابط بعد <code>/qr</code>", nil)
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
			_ = b.Client.SendMessage(chatID, msgID, "أرسل الرابط بعد <code>/short</code> أو رد على رسالة فيها رابط.", nil)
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
			_ = b.Client.SendMessage(chatID, msgID, "أرسل الرابط بعد <code>/unshort</code> أو رد على رسالة فيها رابط.", nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(commands.InspectURLClean(u, false)), nil)

	case "/check", ".فحص رابط":
		u := extractTelegramURL(arg, msg)
		if u == "" {
			_ = b.Client.SendMessage(chatID, msgID, "أرسل الرابط بعد <code>/check</code> أو رد على رسالة فيها رابط.", nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(commands.InspectURLClean(u, true)), nil)

	case "/sticker", ".ملصق":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "أرسل صورة أو رد على صورة بالأمر <code>/sticker</code>", nil)
			return
		}
		webpData, err := stickers.GenerateSticker(imgBytes, false, "BAYMAX", "Telegram")
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر تحويل الصورة إلى ملصق.", nil)
			return
		}
		_ = b.Client.SendStickerBytes(chatID, msgID, webpData)

	case "/pixel", ".بيكسل ارت", ".بيكسل آرت", ".بيكسل":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على صورة بالأمر <code>/pixel</code>", nil)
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
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على صورة بالأمر <code>/sketch</code>", nil)
			return
		}
		outBytes, err := commands.ApplyPencilSketchBytes(imgBytes)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, "تعذر معالجة الصورة.", nil)
			return
		}
		_ = b.Client.SendPhotoBytes(chatID, msgID, "sketch.jpg", outBytes, "")

	case "/whoanime", ".اسم انمي", ".اسم الانمي":
		imgBytes, fname, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على لقطة أنمي بالأمر <code>/whoanime</code>", nil)
			return
		}
		res := commands.IdentifyAnimeFromBytes(imgBytes, fname)
		_ = b.Client.SendMessage(chatID, msgID, escHTML(res), nil)

	case "/shazam", ".اسم الاغنية", ".اسم الأغنية", ".شازام":
		mediaBytes, ok := b.extractReplyAudioOrVideo(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على صوت أو فيديو بالأمر <code>/shazam</code>", nil)
			return
		}
		res := commands.IdentifySongFromBytes(mediaBytes)
		_ = b.Client.SendMessage(chatID, msgID, escHTML(res), nil)

	case "/whomanga", ".اسم مانجا", ".اسم المانجا":
		imgBytes, fname, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على صفحة مانجا بالأمر <code>/whomanga</code>", nil)
			return
		}
		res := commands.IdentifyMangaFromBytes(imgBytes, fname)
		_ = b.Client.SendMessage(chatID, msgID, escHTML(res), nil)

	case "/asma", ".اسماء الله", ".أسماء الله":
		_ = b.Client.SendMessage(chatID, msgID, escHTML(commands.FetchAsmaAlHusnaClean()), nil)

	case "/seerah", ".سيرة", ".السيرة":
		res, err := commands.FetchSeerahClean(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(res), nil)

	case "/time", ".توقيت":
		if arg == "" {
			arg = "Riyadh"
		}
		res, err := commands.FetchCurrentTimeClean(arg)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(res), nil)

	case "/fonts", ".قائمة الخطوط", ".الخطوط":
		_ = b.Client.SendMessage(chatID, msgID, escHTML(commands.FormatFontListClean()), nil)

	case "/font", ".خط":
		fields := strings.Fields(arg)
		if len(fields) < 2 {
			_ = b.Client.SendMessage(chatID, msgID, "اكتب رقم الخط ثم النص، مثال: <code>/font 1 Hello</code>", nil)
			return
		}
		idx, _ := strconv.Atoi(fields[0])
		styled, err := commands.ApplyFontClean(idx, strings.TrimSpace(arg[len(fields[0]):]))
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, escHTML(styled), nil)

	case "/mp3", ".mp3":
		mediaBytes, ok := b.extractReplyAudioOrVideo(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على فيديو بالأمر <code>/mp3</code>", nil)
			return
		}
		mp3Bytes, err := commands.ExtractMP3FromVideoBytes(mediaBytes)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendAudioBytes(chatID, msgID, "extracted.mp3", mp3Bytes, "Extracted Audio")

	case "/mutevid", ".كتم", ".عزل":
		mediaBytes, ok := b.extractReplyAudioOrVideo(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على فيديو بالأمر <code>/mutevid</code>", nil)
			return
		}
		mutedBytes, err := commands.MuteVideoBytes(mediaBytes)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		tmpOut := fmt.Sprintf("/tmp/tg_muted_%d.mp4", time.Now().UnixNano())
		if wErr := os.WriteFile(tmpOut, mutedBytes, 0644); wErr == nil {
			defer os.Remove(tmpOut)
			_ = b.Client.SendVideoFile(chatID, msgID, tmpOut, "")
		}

	case "/karaoke", ".كاريوكي", "/acapella", ".اكابيلا", ".أكابيلا":
		mediaBytes, ok := b.extractReplyAudioOrVideo(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى الرد على صوت أو فيديو بالأمر <code>/karaoke</code> أو <code>/acapella</code>", nil)
			return
		}
		vocalsOnly := cmd == "/acapella" || cmd == ".اكابيلا" || cmd == ".أكابيلا"
		outBytes, err := commands.SeparateKaraokeBytes(mediaBytes, vocalsOnly)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendAudioBytes(chatID, msgID, "audio.mp3", outBytes, "Processed Audio")

	case "/pdf", ".pdf":
		imgBytes, _, ok := b.extractPhotoBytes(msg)
		if !ok {
			_ = b.Client.SendMessage(chatID, msgID, "يرجى إرسال صورة أو الرد على صورة بالأمر <code>/pdf</code>", nil)
			return
		}
		pdfBytes, err := commands.ImageBytesToPDF(imgBytes)
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendDocumentBytes(chatID, msgID, "image.pdf", pdfBytes, "")

	case "/tempmail", ".ايميل", ".إيميل":
		addr, _, err := commands.CreateTempMailClean()
		if err != nil {
			_ = b.Client.SendMessage(chatID, msgID, escHTML(err.Error()), nil)
			return
		}
		_ = b.Client.SendMessage(chatID, msgID, fmt.Sprintf("<b>[ البريد المؤقت ]</b>\n━━━━━━━━━━━━━━━━━━━━━━\n<code>%s</code>", escHTML(addr)), nil)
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
		pins = pinterest.SearchTenorGifs(query, count)
	case "video":
		pins = pinterest.SearchPinterestMedia(query, ".mp4", count)
	default:
		pins, _ = pinterest.SearchPinterest(query+suffixMap[aspect], aspect, count, "")
	}
	if len(pins) == 0 {
		_ = b.Client.SendMessage(chatID, replyToID, "لم يتم العثور على نتائج مطابقة.", nil)
		return
	}
	if aspect == "video" || aspect == "gif" {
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
	b.sendPinSliceAsAlbum(chatID, replyToID, pins, count, fmt.Sprintf("[ بينتريست — %s ]", escHTML(query)))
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

	// Group slides by PinID so each matching set is delivered as one clean album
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
		var imgs [][]byte
		for _, u := range g.urls {
			if data, err := pinterest.DownloadImage(u); err == nil && len(data) > 100 {
				imgs = append(imgs, data)
			}
		}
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
	var imgs [][]byte
	for _, p := range pins {
		if len(imgs) >= count || len(imgs) >= 10 {
			break
		}
		if data, err := pinterest.DownloadImage(p.URL); err == nil && len(data) > 100 {
			imgs = append(imgs, data)
		}
	}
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

func splitMessageRunes(s string, maxLen int) []string {
	r := []rune(s)
	if len(r) <= maxLen {
		return []string{s}
	}
	var parts []string
	for len(r) > 0 {
		end := maxLen
		if end > len(r) {
			end = len(r)
		}
		parts = append(parts, string(r[:end]))
		r = r[end:]
	}
	return parts
}
