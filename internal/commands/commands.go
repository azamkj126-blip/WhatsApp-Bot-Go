package commands

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"whatsapp-bot/internal/gemini"
	"whatsapp-bot/internal/pinterest"
	"whatsapp-bot/internal/stickers"
	"whatsapp-bot/internal/store"
	"whatsapp-bot/internal/youtube"
)

var (
	MessageStore = make(map[string][]*events.Message)
	msgMutex     sync.RWMutex
)

var (
	startTime      time.Time
	messageCount   int
	commandsCount  int
	IsBotEnabled   = true
	AutoJoinGroups = false
)

var (
	allSavedLinks           = make(map[string]bool)
	linksMutex              sync.Mutex
	interactiveChecking     = make(map[string]bool)
	interactiveSessionLinks = make(map[string][]string)
)

func init() {
	data, err := os.ReadFile("all_group_links.txt")
	if err == nil {
		lines := strings.Split(string(data), "\n")
		for _, l := range lines {
			if l != "" {
				allSavedLinks[l] = true
			}
		}
	}
}

func appendLinkToFile(code string) {
	f, err := os.OpenFile("all_group_links.txt", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err == nil {
		f.WriteString(code + "\n")
		f.Close()
	}
}

func filterAndSendLinks(ctx *BotContext, codes []string) {
	joinedGroups, err := ctx.Client.GetJoinedGroups(context.Background())
	if err != nil {
		sendMessage(ctx, "فشل في جلب قائمة القروبات الحالية.")
		return
	}

	joinedMap := make(map[string]bool)
	for _, g := range joinedGroups {
		joinedMap[g.JID.String()] = true
	}

	var unjoined []string
	for _, code := range codes {
		info, err := ctx.Client.GetGroupInfoFromLink(context.Background(), code)
		if err == nil {
			if !joinedMap[info.JID.String()] {
				unjoined = append(unjoined, "https://chat.whatsapp.com/"+code)
			}
		}
		time.Sleep(100 * time.Millisecond) // limit API calls
	}

	if len(unjoined) == 0 {
		sendMessage(ctx, "أنت متواجد في جميع هذه القروبات بالفعل (أو الروابط غير صالحة).")
		return
	}

	// Send in batches of 50
	batchSize := 50
	for i := 0; i < len(unjoined); i += batchSize {
		end := i + batchSize
		if end > len(unjoined) {
			end = len(unjoined)
		}
		msg := "*القروبات التي لست فيها (*" + strconv.Itoa(len(unjoined)) + "*):*\n\n" + strings.Join(unjoined[i:end], "\n\n")
		sendMessage(ctx, msg)
		time.Sleep(1 * time.Second)
	}
}

var (
	seenGroupLinks = make(map[string]bool)
	seenLinksMutex sync.Mutex
)

type BotContext struct {
	Client       *whatsmeow.Client
	Event        *events.Message
	ChatID       types.JID
	Sender       types.JID
	Text         string
	MentionedJid []string
	IsAdmin      bool
	IsSuperAdmin bool
}

func UnwrapMessage(msg *waProto.Message) *waProto.Message {
	if msg == nil {
		return nil
	}
	if msg.EphemeralMessage != nil && msg.EphemeralMessage.Message != nil {
		return UnwrapMessage(msg.EphemeralMessage.Message)
	}
	if msg.ViewOnceMessage != nil && msg.ViewOnceMessage.Message != nil {
		return UnwrapMessage(msg.ViewOnceMessage.Message)
	}
	if msg.ViewOnceMessageV2 != nil && msg.ViewOnceMessageV2.Message != nil {
		return UnwrapMessage(msg.ViewOnceMessageV2.Message)
	}
	if msg.AudioStickerMessage != nil && msg.AudioStickerMessage.Message != nil {
		return UnwrapMessage(msg.AudioStickerMessage.Message)
	}
	return msg
}

func AddMessage(chatID string, msg *events.Message) {
	msgMutex.Lock()
	defer msgMutex.Unlock()
	msgs := MessageStore[chatID]
	msgs = append(msgs, msg)
	if len(msgs) > 200 {
		msgs = msgs[len(msgs)-150:]
	}
	MessageStore[chatID] = msgs
}

var lastValidCommand = make(map[string]string)

var emiratiGhazal = []string{
	"غناتيه",
	"يزينج",
	"يحلوج",
	"فديتج والله",
	"يا بعد عمري",
	"لبيه يا غناتي",
	"ما أروم على هالزين",
	"يا زين هالطلة",
	"فديت هالحضور",
	"عساني ما أنحرم منج",
	"يا حلاتج والله",
	"عيوني لج يا غناتيه",
	"يا حيّ هالشوف",
	"تامرين أمر يا غناتي",
}

func isAllowedUser(ctx *BotContext) bool {
	if ctx == nil || ctx.Event == nil {
		return false
	}
	if ctx.Event.Info.IsFromMe {
		return true
	}
	if store.IsAllowed(getLID(ctx, ctx.Sender)) ||
		store.IsAllowed(ctx.Sender.ToNonAD().String()) ||
		store.IsAllowed(ctx.Sender.User) {
		return true
	}
	if !ctx.Event.Info.SenderAlt.IsEmpty() {
		alt := ctx.Event.Info.SenderAlt
		if store.IsAllowed(alt.ToNonAD().String()) || store.IsAllowed(alt.User) {
			return true
		}
	}
	return false
}

func senderKeys(ctx *BotContext) []string {
	var keys []string
	seen := make(map[string]bool)
	add := func(k string) {
		if k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	if ctx != nil && ctx.Event != nil {
		add(getLID(ctx, ctx.Sender))
		add(ctx.Sender.ToNonAD().String())
		if !ctx.Event.Info.SenderAlt.IsEmpty() {
			add(ctx.Event.Info.SenderAlt.ToNonAD().String())
		}
	}
	return keys
}

func resolveAlias(ctx *BotContext, cmd string) string {
	norm := strings.ToLower(strings.TrimSpace(cmd))
	for _, k := range senderKeys(ctx) {
		if mapped := store.GetAlias(k, norm); mapped != norm {
			return mapped
		}
	}
	return norm
}

func resolveCustomOutput(ctx *BotContext, cmd, defaultOut string) string {
	for _, k := range senderKeys(ctx) {
		if out := store.GetCustomOutput(k, cmd, ""); out != "" {
			return out
		}
	}
	return defaultOut
}

func saveCustomOutput(ctx *BotContext, cmd, out string) {
	lid := getLID(ctx, ctx.Sender)
	store.SetCustomOutput(lid, cmd, out, ".")
	if isAllowedUser(ctx) {
		store.SetCustomOutput("global", cmd, out, ".")
	}
}

func saveAlias(ctx *BotContext, oldCmd, newCmd string) {
	lid := getLID(ctx, ctx.Sender)
	store.SetAlias(lid, oldCmd, newCmd, ".")
	if isAllowedUser(ctx) {
		store.SetAlias("global", oldCmd, newCmd, ".")
	}
}

func maybeSendEmiratiGhazal(ctx *BotContext) {
	if ctx == nil {
		return
	}
	const targetPhone = "447394524872"
	isTarget := ctx.Sender.User == targetPhone
	if !isTarget && ctx.Sender.Server == "lid" && ctx.Client != nil && ctx.Client.Store != nil && ctx.Client.Store.LIDs != nil {
		if pn, err := ctx.Client.Store.LIDs.GetPNForLID(context.Background(), ctx.Sender); err == nil && pn.User == targetPhone {
			isTarget = true
		}
	}
	if !isTarget {
		return
	}
	phrase := emiratiGhazal[rand.Intn(len(emiratiGhazal))]
	sendMessage(ctx, phrase)
}

var twoWordCommands = map[string]bool{
	".مواعيد صلاة": true, ".مشرفين القروبات": true, ".تنظيف القروبات": true, ".مواعيد الصلاة": true,
	".فك ميوت": true, ".تعديل امر": true, ".تعديل رد": true, ".اعرف الرقم": true,
	".تعديل حقوق": true, ".تعديل حقوقي": true, ".تعديل حزمة": true, ".تعديل ملصق": true,
	".معلومات هبهبية": true, ".سحب اشراف": true, ".منع امر": true, ".منع منع": true,
	".فك منع امر": true, ".سماح امر": true, ".عمل حزمة": true,
	".صنع حزمة": true, ".انهاء الحزمة": true, ".إلغاء الحزمة": true, ".الغاء الحزمة": true,
	".ذكرني اتصال": true, ".ذكرني رسالة": true, ".قائمة الاحاديث": true, ".قائمة الأحاديث": true,
	".اسم pdf": true, ".اسم انمي": true, ".اسم الانمي": true, ".اسم الأنمي": true,
	".اسم مانجا": true, ".اسم المانجا": true, ".اسم مانهوا": true, ".اسم المانهوا": true,
	".اسم مانهاوا": true, ".اسم المانهاوا": true, ".اسم الاغنية": true, ".اسم الأغنية": true,
	".بحث قسم": true, ".كل الاقسام": true,
	".كل الأقسام": true, ".قائمة الكراتين": true, ".حذف الاغنية": true, ".حذف روابطي": true,
	".ملصق بصوت": true, ".qr code": true, ".فك qr": true, ".ريسيت لينك": true,
	".فحص رابط": true, ".فك اختصار": true, ".كشف المحذوف": true, ".مرة وحدة": true, ".مرة واحدة": true,
	".كلمات فقط": true, ".بيكسل ارت": true, ".بيكسل آرت": true,
	".من هو": true, ".من هي": true, ".اسماء الله": true, ".أسماء الله": true,
}

func resolveTwoWordCmd(parts []string) string {
	cmdName := strings.ToLower(parts[0])
	if len(parts) > 1 {
		twoWord := cmdName + " " + strings.ToLower(parts[1])
		if twoWordCommands[twoWord] {
			return twoWord
		}
	}
	return cmdName
}

func Handle(ctx *BotContext) {

	if ctx.Text == ".bot off" {
		IsBotEnabled = false
		sendMessage(ctx, "تم إيقاف البوت بالكامل!")
		return
	}
	if ctx.Text == ".bot on" {
		IsBotEnabled = true
		sendMessage(ctx, "تم تفعيل البوت بالكامل!")
		return
	}

	if !IsBotEnabled {
		return
	}

	if strings.HasPrefix(strings.TrimSpace(ctx.Text), ".") {
		maybeSendEmiratiGhazal(ctx)
	}

	// Hibi Check for Saudi Number
	if ctx.Event.Message != nil && ctx.Event.Message.ExtendedTextMessage != nil && ctx.Event.Message.ExtendedTextMessage.ContextInfo != nil {
		qMsg := ctx.Event.Message.ExtendedTextMessage.ContextInfo.QuotedMessage
		if qMsg != nil {
			participant := ctx.Event.Message.ExtendedTextMessage.ContextInfo.GetParticipant()
			myJid := ctx.Client.Store.ID.ToNonAD().String()

			if participant == myJid {
				qText := ""
				if qMsg.ExtendedTextMessage != nil {
					qText = qMsg.ExtendedTextMessage.GetText()
				} else if qMsg.Conversation != nil {
					qText = qMsg.GetConversation()
				}
				qText = strings.TrimSpace(qText)
				if qText == "وش لقبك" || qText == "وش لقبي" {
					sendMessage(ctx, "New character unlock hibi💫🔓")
					return
				}
			}
		}
	}

	if strings.TrimSpace(ctx.Text) != "" {
		rawParts := strings.Fields(ctx.Text)
		if len(rawParts) > 0 {
			firstLower := strings.ToLower(rawParts[0])
			resolved := resolveAlias(ctx, firstLower)
			if resolved == firstLower && len(rawParts) > 1 {
				twoLower := firstLower + " " + strings.ToLower(rawParts[1])
				if r2 := resolveAlias(ctx, twoLower); r2 != twoLower {
					rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ctx.Text), rawParts[0]))
					rest = strings.TrimSpace(strings.TrimPrefix(rest, rawParts[1]))
					if rest != "" {
						ctx.Text = r2 + " " + rest
					} else {
						ctx.Text = r2
					}
				}
			} else if resolved != firstLower {
				rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ctx.Text), rawParts[0]))
				if rest != "" {
					ctx.Text = resolved + " " + rest
				} else {
					ctx.Text = resolved
				}
			}
		}
	}

	if HandleMDMCommand(ctx) {
		return
	}
	if HandleDownloadCommand(ctx) {
		return
	}
	if HandleFontsCommand(ctx) {
		return
	}
	trimmedLower := strings.ToLower(strings.TrimSpace(ctx.Text))
	if trimmedLower == ".baymax" || strings.HasPrefix(trimmedLower, ".baymax ") || trimmedLower == ".buymax" || strings.HasPrefix(trimmedLower, ".buymax ") {
		baymax(ctx)
		return
	}
	if handleInteractiveReply(ctx) {
		return
	}
	if HandleStickerPackSession(ctx) {
		return
	}
	if HandleExchangeMessage(ctx) {
		return
	}
	if HandleMangaSession(ctx) {
		return
	}
	if HandleNovelSession(ctx) {
		return
	}
	if HandleQuranSession(ctx) {
		return
	}
	if ctx.Text == "" {
		return
	}

	parts := strings.Fields(ctx.Text)
	if len(parts) == 0 {
		return
	}
	cmdName := resolveTwoWordCmd(parts)

	if cmdName == ".new" {
		if lastCmd, ok := lastValidCommand[ctx.Sender.User]; ok {
			ctx.Text = lastCmd
			parts = strings.Fields(ctx.Text)
			if len(parts) == 0 {
				return
			}
			cmdName = resolveTwoWordCmd(parts)
		} else {
			return
		}
	} else if strings.HasPrefix(cmdName, ".") {
		lastValidCommand[ctx.Sender.User] = ctx.Text
	}

	if store.IsCommandDisabled(cmdName) {
		if cmdName != ".تفعيل" { // ensure .تفعيل itself can't be locked out forever
			return
		}
	}

	if strings.HasPrefix(cmdName, ".") {
		if false {
			if cmdName != ".بروفايل" && cmdName != ".baymax" && cmdName != ".buymax" {
				return
			}
		}
	}

	// Map aliases
	cmdName = resolveAlias(ctx, cmdName)

	if store.IsCommandBanned(getLID(ctx, ctx.Sender), cmdName) {
		sendMessage(ctx, "أنت ممنوع من استخدام هذا الأمر.")
		return
	}

	switch cmdName {
	case ".طرد":
		kick(ctx)
	case ".ميوت":
		mute(ctx)
	case ".فك ميوت":
		unmute(ctx)
	case ".تعديل امر":
		editAlias(ctx)
	case ".تعديل رد":
		editOutput(ctx)
	case ".اشراف":
		promote(ctx)
	case ".زرف":
		zarf(ctx)
	case ".طقس":
		GetWeather(ctx)
	case ".mp3":
		convertToMp3(ctx)
	// case ".يوتيوب":
	// 	interactiveYoutube(ctx)
	// case ".تحميل":
	// 	universalDownload(ctx)
	case ".بينتريست", ".بحث":
		pinterestSearch(ctx)
	case ".فوريو":
		pinterestForYou(ctx)
	case ".تطقيم":
		pinterestMatchingIcons(ctx)
	case "OLD_PIN":
		pinterestSearch(ctx)
	case ".random":
		random(ctx)
	case ".تحليل":
		if !isAllowedUser(ctx) {
			return
		}
		if ctx.Event.Message.GetExtendedTextMessage() != nil && ctx.Event.Message.GetExtendedTextMessage().GetContextInfo() != nil {
			quoted := ctx.Event.Message.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage()
			if quoted != nil {
				if doc := quoted.GetDocumentMessage(); doc != nil {
					data, err := ctx.Client.Download(context.Background(), doc)
					if err == nil {
						_ = os.WriteFile("har.json", data, 0644)
						sendMessage(ctx, "تم حفظ الملف بنجاح! المبرمج سيقوم بتحليله الآن.")
					} else {
						sendMessage(ctx, "فشل تحميل الملف.")
					}
				} else if img := quoted.GetImageMessage(); img != nil {
					data, err := ctx.Client.Download(context.Background(), img)
					if err == nil {
						_ = os.WriteFile("screenshot.jpg", data, 0644)
						sendMessage(ctx, "تم حفظ الصورة بنجاح! المبرمج يراها الآن.")
					} else {
						sendMessage(ctx, "فشل تحميل الصورة.")
					}
				}
			}
		}
	case ".baymax", ".buymax":
		baymax(ctx)
	case ".القروبات":
		if !isAllowedUser(ctx) {
			return
		}
		if strings.Contains(ctx.Text, "مب داخلها") {
			var codes []string
			linksMutex.Lock()
			for code := range allSavedLinks {
				codes = append(codes, code)
			}
			linksMutex.Unlock()
			if len(codes) > 0 {
				go filterAndSendLinks(ctx, codes)
			} else {
				sendMessage(ctx, "لا توجد روابط محفوظة حالياً.")
			}
		}
	case ".فحص":
		if !isAllowedUser(ctx) {
			return
		}
		if strings.Contains(ctx.Text, "الروابط") {
			interactiveChecking[ctx.Sender.User] = true
			interactiveSessionLinks[ctx.Sender.User] = []string{}
			sendMessage(ctx, "قم بإرسال الروابط الآن، وعند الانتهاء اكتب `.انتهيت`")
		}
	case ".اوامر", ".الأوامر", ".الاوامر":
		showCommands(ctx)
	case ".روليت":
		HandleRoulette(ctx)
	case ".اعرف الرقم":
		num := ""
		if len(parts) > 2 {
			num = strings.Join(parts[2:], "")
		}
		HandleCallerID(ctx, num)
	case ".اعرف":
		num := ""
		if len(parts) > 1 {
			num = strings.Join(parts[1:], "")
		}
		HandleCallerID(ctx, num)
	case ".حوم":
		handleHoam(ctx)
	case ".دخلني قروبات":
		if !isAllowedUser(ctx) {
			return
		}
		if ctx.ChatID.String() == "120363402487910101@g.us" { // The specific exchange group
			return
		}
		sendMessage(ctx, "https://chat.whatsapp.com/EDxI9u5H0P84tGk06Rj9C2\nhttps://chat.whatsapp.com/G98mP1O19Kq7z4aW4rT7yE\nhttps://chat.whatsapp.com/Drd16tUuA56JqU7iI5XJ9q\nhttps://chat.whatsapp.com/C5uG5k3X3j00wZ9q0E9q0E")
	case ".دخول":
		joinHoam(ctx)
	case ".بدء":
		startHoam(ctx)
	case ".سحب اشراف":
		demote(ctx)
	case ".اساسي":
		if store.IsAllowed(getLID(ctx, ctx.Sender)) || ctx.Event.Info.IsFromMe {
			store.SetTargetGroup("primary", ctx.ChatID.String())
			sendMessage(ctx, "تم تعيين هذا القروب كأساسي لنظام التنبيهات!")
		}
	case ".تفعيل":
		if store.IsAllowed(getLID(ctx, ctx.Sender)) || ctx.Event.Info.IsFromMe {
			enableCommand(ctx, parts)
		}
	case ".عمل حزمة", ".صنع حزمة":
		CreateStickerPackCommand(ctx)
	case ".انهاء الحزمة":
		FinishStickerPackCommand(ctx)
	case ".إلغاء الحزمة", ".الغاء الحزمة":
		CancelStickerPackCommand(ctx)
	case ".ذكرني اتصال", ".ذكرني رسالة", ".تذكير":
		HandleReminder(ctx, cmdName)
	case ".حديث":
		HandleHadith(ctx)
	case ".قائمة الاحاديث", ".قائمة الأحاديث":
		HandleHadithMenu(ctx)
	case ".بحث قسم":
		HandleCategorySearch(ctx)
	case ".كل الاقسام", ".كل الأقسام":
		HandleAllCategories(ctx)
	case ".ايميل", ".إيميل":
		HandleTempMail(ctx)
	case ".pdf":
		HandlePDF(ctx)
	case ".اسم pdf":
		HandleRenamePDF(ctx)
	case ".تحويل", ".محول", ".convert":
		HandleConvertCommand(ctx)
	case ".مانجا", ".مانهاوا", ".مانهوا":
		HandleMangaCommand(ctx)
	case ".اسم انمي", ".اسم الانمي", ".اسم الأنمي":
		HandleIdentifyAnime(ctx)
	case ".اسم مانجا", ".اسم المانجا", ".اسم مانهاوا", ".اسم المانهاوا", ".اسم مانهوا", ".اسم المانهوا":
		HandleIdentifyManga(ctx)
	case ".اسم الاغنية", ".اسم الأغنية", ".شازام", ".اغنيتي":
		HandleIdentifySong(ctx)
	case ".ليركس", ".كلمات":
		HandleLyrics(ctx)
	case ".فويس":
		HandleTextToVoice(ctx)
	case ".بيكسل ارت", ".بيكسل آرت", ".بيكسل":
		HandlePixelArt(ctx)
	case ".سكيتش", ".اسكتش":
		HandlePencilSketch(ctx)
	case ".ويكيبيديا", ".ويكي", ".من هو", ".من هي":
		HandleWikipedia(ctx)
	case ".قران", ".قرآن":
		HandleQuranCommand(ctx)
	case ".سورة":
		HandleSurahCommand(ctx)
	case ".تفسير":
		HandleTafsir(ctx)
	case ".اسماء الله", ".أسماء الله":
		HandleAsmaAlHusna(ctx)
	case ".سيرة", ".السيرة":
		HandleSeerah(ctx)
	case ".رواية", ".كتاب":
		HandleNovelCommand(ctx)
	case ".فلم", ".فيلم", ".مسلسل", ".انمي", ".أنمي", ".كرتون", ".انمي_مدبلج":
		if len(parts) > 1 && parts[1] == "سلاير" {
			HandleAnslayerCommand(ctx, "marketing")
		} else if cmdName == ".انمي" || cmdName == ".أنمي" {
			HandleAnslayerCommand(ctx, "watch")
		} else {
			HandleMediaCommand(ctx, cmdName)
		}
	case ".الجزء", ".جزء":
		if activeSource[ctx.Sender.User] == "stardima" {
			parts := strings.Split(ctx.Text, " ")
			if len(parts) > 1 {
				idx, _ := strconv.Atoi(parts[1])
				HandleStardimaPart(ctx, idx)
			} else {
				sendMessage(ctx, "يرجى تحديد الرقم، مثال: .جزء 1")
			}
		} else {
			HandlePartCommand(ctx)
		}
	case ".قائمة الكراتين", ".قائمة":
		HandleCartoonList(ctx)
	case ".ستارديما":
		HandleStardimaCommand(ctx)
	case ".رقم":
		if len(parts) > 1 {
			idx, _ := strconv.Atoi(parts[1])
			if HandleAnslayerNumberSelect(ctx, idx) {
				return
			}
		}
		HandleNumberSelect(ctx)
	case ".حلقة":
		if len(parts) > 1 {
			idx, _ := strconv.Atoi(parts[1])
			if HandleAnslayerEpisodeSelect(ctx, idx) {
				return
			}
		}
		if activeSource[ctx.Sender.User] == "stardima" {
			parts := strings.Split(ctx.Text, " ")
			if len(parts) > 1 {
				idx, _ := strconv.Atoi(parts[1])
				HandleStardimaEpisode(ctx, idx)
			} else {
				sendMessage(ctx, "يرجى تحديد الرقم، مثال: .حلقة 1")
			}
		} else {
			HandleEpisodeCommand(ctx)
		}

	case ".قفل":
		closeGroup(ctx)
	case ".فتح":
		openGroup(ctx)
	case ".الرابط", ".رابط":
		if len(parts) > 1 && parts[1] == "القروب" {
			getGroupLink(ctx)
		}
	case ".لينك":
		getGroupLink(ctx)
	case ".ريسيت لينك":
		resetGroupLinkAndSend(ctx)
	case ".qr code", ".qr":
		HandleQRCode(ctx)
	case ".فك qr":
		HandleDecodeQR(ctx)
	case ".فحص رابط":
		HandleLinkCheck(ctx)
	case ".اختصار":
		HandleShortenURL(ctx)
	case ".فك اختصار":
		HandleUnshortenURL(ctx)
	case ".مرة وحدة", ".مرة واحدة":
		HandleRetrieveViewOnce(ctx)
	case ".كشف المحذوف", ".محذوف":
		HandleAntiDeleteCommand(ctx)
	case ".نص", ".تفريغ", ".لخص", ".دبلج":
		targetLang := "ar"
		if len(parts) > 1 {
			langMap := map[string]string{
				"عربي":    "ar",
				"انجليزي": "en",
				"فرنسي":   "fr",
				"اسباني":  "es",
				"ياباني":  "ja",
				"كوري":    "ko",
				"روسي":    "ru",
				"صيني":    "zh",
				"تركي":    "tr",
				"الماني":  "de",
				"هندي":    "hi",
			}
			if val, ok := langMap[parts[1]]; ok {
				targetLang = val
			}
		}
		transcribeAudio(ctx, targetLang)
	case ".ترجم", ".عربي":
		translateMessage(ctx, "ar")
	case ".انجليزي":
		translateMessage(ctx, "en")
	case ".ياباني":
		translateMessage(ctx, "ja")
	case ".كوري":
		translateMessage(ctx, "ko")
	case ".صيني":
		translateMessage(ctx, "zh")
	case ".روسي":
		translateMessage(ctx, "ru")
	case ".فرنسي":
		translateMessage(ctx, "fr")
	case ".اسباني":
		translateMessage(ctx, "es")
	case ".تركي":
		translateMessage(ctx, "tr")
	case ".الماني":
		translateMessage(ctx, "de")
	case ".هندي":
		translateMessage(ctx, "hi")
	case ".تغيير":
		if len(parts) > 2 && parts[1] == "رابط" && parts[2] == "القروب" {
			revokeGroupLink(ctx)
		}
	case ".ملصق", ".sticker", ".ملصق بصوت":
		makeSticker(ctx)
	case ".حقوق", ".تعديل حقوق", ".تعديل حقوقي":
		editRights(ctx)
	case ".سرقة", ".تعديل ملصق", ".تعديل حزمة", ".حزمة":
		stealSticker(ctx)
	case ".سماح":
		allowUser(ctx)
	case ".منع":
		preventUser(ctx)
	case ".منع امر":
		banCommand(ctx)
	case ".سماح امر":
		allowCommandCmd(ctx)
	case ".منع منع", ".فك منع امر":
		unbanCommand(ctx)
	case ".معلومات هبهبية", ".معلومات":
		hebebiaInfo(ctx)
	case ".add", ".اضافة":
		hebebiaAdd(ctx)
	case ".delete", ".حذف":
		handleDeleteMsgOrHebebia(ctx)
	case ".الاقاب", ".الالقاب", ".انذار", ".لقبه", ".لقبي", ".متوفر", ".حجز", ".توقيف", ".ورك":
		// Handled by Node.js Bot, silently return
		return
	case ".عرض":
		setGroupPic(ctx)
	case ".بروفايل":
		getProfilePic(ctx)
	case ".تكرار":
		repeatMessage(ctx)
	// case ".اغنية":
	// 	processYoutubeMedia(ctx, true)
	// case ".فيديو":
	// 	multiVideoSearch(ctx)
	case ".react":
		reactMessage(ctx)
	case ".اسمي":
		setName(ctx)
	case ".new", ".refresh":
		handleNewCommand(ctx)
	case ".مواعيد صلاة", ".مواعيد الصلاة":
		address := ""
		if len(parts) > 2 {
			address = strings.Join(parts[2:], " ")
		}
		HandlePrayerTimes(ctx, address)
	case ".توقيت":
		address := ""
		if len(parts) > 1 {
			address = strings.Join(parts[1:], " ")
		}
		HandleCurrentTime(ctx, address)
	case ".حماية":
		protectUser(ctx)
	case ".رياكت":
		setAutoReact(ctx, parts)
	case ".استقبال":
		setWelcomeFeature(ctx)
	case ".كتم", ".عزل", ".حذف الاغنية":
		HandleRemoveMusic(ctx)
	case ".كاريوكي":
		HandleKaraoke(ctx, false)
	case ".اكابيلا", ".أكابيلا", ".كلمات فقط":
		HandleKaraoke(ctx, true)
	case ".اكيناتور", ".مارد", ".المارد":
		HandleAkinator(ctx)
	default:
		if HandleAkinatorAnswer(ctx) {
			return
		}
		gemini.HandleMessage(ctx.Client, ctx.ChatID, ctx.Sender, ctx.Text, strings.HasSuffix(ctx.ChatID.String(), "@g.us"), ctx.Event.Info.IsFromMe, ctx.Event.Message, ctx.Event.Info.ID, ctx.Event.Info.Sender.String())
	}
}

func sendMessage(ctx *BotContext, text string) {
	fmt.Println("SENT:", text)
	text = strings.ReplaceAll(text, "...", "")
	text = strings.ReplaceAll(text, "..", "")
	text = strings.ReplaceAll(text, ",,,", "")
	ctx.Client.SendChatPresence(context.Background(), ctx.ChatID, types.ChatPresenceComposing, types.ChatPresenceMediaText)
	time.Sleep(100 * time.Millisecond)
	ctx.Client.SendChatPresence(context.Background(), ctx.ChatID, types.ChatPresencePaused, types.ChatPresenceMediaText)
	ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
		ExtendedTextMessage: &waProto.ExtendedTextMessage{
			Text: proto.String(text),
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(ctx.Event.Info.ID),
				Participant:   proto.String(ctx.Event.Info.Sender.String()),
				QuotedMessage: ctx.Event.Message,
			},
		},
	})
}

func getTargets(ctx *BotContext) []types.JID {
	var targets []types.JID
	uMsg := UnwrapMessage(ctx.Event.Message)
	if uMsg != nil && uMsg.GetExtendedTextMessage() != nil {
		ctxInfo := uMsg.GetExtendedTextMessage().GetContextInfo()
		if ctxInfo.GetParticipant() != "" {
			parsed, _ := types.ParseJID(ctxInfo.GetParticipant())
			targets = append(targets, parsed.ToNonAD())
		}
		for _, mentioned := range ctxInfo.GetMentionedJID() {
			parsed, _ := types.ParseJID(mentioned)
			targets = append(targets, parsed.ToNonAD())
		}
	}
	return targets
}

func kick(ctx *BotContext) {
	if !store.IsAllowed(getLID(ctx, ctx.Sender)) && !ctx.Event.Info.IsFromMe {
		return
	}

	targets := getTargets(ctx)
	if len(targets) > 0 {
		_, err := ctx.Client.UpdateGroupParticipants(context.Background(), ctx.ChatID, targets, whatsmeow.ParticipantChangeRemove)
		if err != nil {
			sendMessage(ctx, "ما قدرت أطرده، تأكد إني أدمن.")
		} else {
			outMsg := resolveCustomOutput(ctx, ".طرد", "تم طرده بنجاح!")
			sendMessage(ctx, outMsg)
		}
	} else {
		sendMessage(ctx, "منشن أو رد على رسالة اللي تبي تطرده!")
	}
}

func mute(ctx *BotContext) {
	if !store.IsAllowed(getLID(ctx, ctx.Sender)) && !ctx.Event.Info.IsFromMe {
		return
	}

	targets := getTargets(ctx)
	if len(targets) > 0 {
		store.SetMuted(getLID(ctx, targets[0]), true, ".")
		outMsg := resolveCustomOutput(ctx, ".ميوت", "تم كتمه بنجاح!")
		sendMessage(ctx, outMsg)
	}
}

func unmute(ctx *BotContext) {
	if !store.IsAllowed(getLID(ctx, ctx.Sender)) && !ctx.Event.Info.IsFromMe {
		return
	}

	targets := getTargets(ctx)
	if len(targets) > 0 {
		store.SetMuted(getLID(ctx, targets[0]), false, ".")
		outMsg := resolveCustomOutput(ctx, ".فك ميوت", "تم فك الكتم بنجاح!")
		sendMessage(ctx, outMsg)
	}
}

func editAlias(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	var newCmd, oldCmd string

	trimmed := strings.TrimSpace(strings.TrimPrefix(ctx.Text, ".تعديل امر"))
	if trimmed != "" {
		parts := strings.Fields(trimmed)
		if len(parts) >= 2 {
			twcs := []string{".فك ميوت", ".تعديل امر", ".تعديل رد", ".تعديل حقوق", ".تعديل حقوقي", ".تعديل حزمة", ".تعديل ملصق", ".معلومات هبهبية", ".سحب اشراف", ".منع امر", ".منع منع", ".فك منع امر", ".سماح امر", ".اعرف الرقم", ".فك اختصار"}
			isTwoWord := false
			lowerTrimmed := strings.ToLower(trimmed)
			for _, twc := range twcs {
				if strings.HasPrefix(lowerTrimmed, twc+" ") {
					oldCmd = twc
					rest := strings.TrimSpace(trimmed[len(twc):])
					restFields := strings.Fields(rest)
					if len(restFields) > 0 {
						newCmd = restFields[0]
					}
					isTwoWord = true
					break
				}
			}
			if !isTwoWord {
				oldCmd = parts[0]
				newCmd = parts[1]
			}
		} else if len(parts) == 1 {
			newCmd = parts[0]
		}
	}

	if oldCmd == "" {
		uMsg := UnwrapMessage(ctx.Event.Message)
		if uMsg != nil && uMsg.GetExtendedTextMessage() != nil {
			if qm := uMsg.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage(); qm != nil {
				quotedText := qm.GetConversation()
				if quotedText == "" && qm.GetExtendedTextMessage() != nil {
					quotedText = qm.GetExtendedTextMessage().GetText()
				}
				defaultMap := map[string]string{
					"تم طرده":         ".طرد",
					"تم كتمه":         ".ميوت",
					"تم فك الكتم":     ".فك ميوت",
					"تم زرف":          ".زرف",
					"BANG!":           ".random",
					"نجوت":            ".نجوت",
					"تم منعه":         ".منع",
					"تم سحب الإشراف":  ".سحب اشراف",
					"تم منع الأمر":    ".منع امر",
					"تم فك منع":       ".منع منع",
					"جاري صنع الملصق": ".ملصق",
					"يتم التعديل":     ".تعديل ملصق",
					"هاي هبهب":        ".baymax",
					"هاي عزام سينباي": ".baymax",
					"تم رفع المشرف":   ".اشراف",
					"تم قفل القروب":   ".قفل",
					"تم فتح القروب":   ".فتح",
					"جاري التنزيل":    ".تحميل",
					"جاري البحث":      ".اغنية",
				}
				for def, cmd := range defaultMap {
					if strings.Contains(quotedText, def) {
						oldCmd = cmd
						break
					}
				}
				if oldCmd == "" {
					store.OutputMutex.RLock()
					for _, k := range append(senderKeys(ctx), "global") {
						if userOutputs, ok := store.CustomOutputs[k]; ok {
							for cmd, out := range userOutputs {
								if out != "" && strings.Contains(quotedText, out) {
									oldCmd = cmd
									break
								}
							}
						}
						if oldCmd != "" {
							break
						}
					}
					store.OutputMutex.RUnlock()
				}
			}
		}
	}

	if oldCmd != "" && newCmd != "" {
		oldCmd = strings.ToLower(strings.TrimSpace(oldCmd))
		newCmd = strings.ToLower(strings.TrimSpace(newCmd))
		if !strings.HasPrefix(newCmd, ".") {
			newCmd = "." + newCmd
		}
		if !strings.HasPrefix(oldCmd, ".") {
			oldCmd = "." + oldCmd
		}
		saveAlias(ctx, oldCmd, newCmd)
		if existing := resolveCustomOutput(ctx, newCmd, ""); existing != "" {
			saveCustomOutput(ctx, oldCmd, existing)
		}
		sendMessage(ctx, "تم تغيير اسم الأمر من "+oldCmd+" إلى "+newCmd+" بنجاح! (الأمر القديم والجديد كلاهما شغال)")
	} else {
		sendMessage(ctx, "رد على رسالة البوت واكتب: .تعديل امر (الأمر الجديد)\nأو اكتب: .تعديل امر .baymax .bay")
	}
}

func editOutput(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	newOutput := strings.TrimSpace(strings.TrimPrefix(ctx.Text, ".تعديل رد"))
	if newOutput == "" {
		sendMessage(ctx, "اكتب الرد الجديد!\nمثال: .تعديل رد .baymax هلا والله")
		return
	}

	if strings.HasPrefix(newOutput, ".") {
		var foundExplicitCmd string
		var remainingText string
		twcs := []string{".فك ميوت", ".تعديل امر", ".تعديل رد", ".تعديل حقوق", ".تعديل حقوقي", ".تعديل حزمة", ".تعديل ملصق", ".معلومات هبهبية", ".سحب اشراف", ".منع امر", ".منع منع", ".فك منع امر", ".سماح امر", ".اعرف الرقم", ".فك اختصار"}
		lowerNew := strings.ToLower(newOutput)
		for _, twc := range twcs {
			if strings.HasPrefix(lowerNew, twc+" ") || strings.HasPrefix(lowerNew, twc+"\n") {
				foundExplicitCmd = twc
				remainingText = strings.TrimSpace(newOutput[len(twc):])
				break
			}
		}
		if foundExplicitCmd != "" && remainingText != "" {
			saveCustomOutput(ctx, foundExplicitCmd, remainingText)
			if canon := resolveAlias(ctx, foundExplicitCmd); canon != foundExplicitCmd {
				saveCustomOutput(ctx, canon, remainingText)
			}
			sendMessage(ctx, "تم تغيير رد الأمر "+foundExplicitCmd+" بنجاح!")
			return
		}

		fields := strings.Fields(newOutput)
		if len(fields) >= 2 {
			explicitCmd := strings.ToLower(fields[0])
			canonicalCmd := resolveAlias(ctx, explicitCmd)
			idx := strings.Index(newOutput, fields[0])
			rest := strings.TrimSpace(newOutput[idx+len(fields[0]):])
			if rest != "" {
				saveCustomOutput(ctx, explicitCmd, rest)
				if canonicalCmd != explicitCmd {
					saveCustomOutput(ctx, canonicalCmd, rest)
				}
				if canonicalCmd == ".baymax" {
					saveCustomOutput(ctx, ".buymax", rest)
				} else if canonicalCmd == ".buymax" {
					saveCustomOutput(ctx, ".baymax", rest)
				}
				sendMessage(ctx, "تم تغيير رد الأمر "+explicitCmd+" بنجاح!")
				return
			}
		}
	}

	foundCmd := ""
	uMsg := UnwrapMessage(ctx.Event.Message)
	if uMsg != nil && uMsg.GetExtendedTextMessage() != nil {
		if qm := uMsg.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage(); qm != nil {
			quotedText := qm.GetConversation()
			if quotedText == "" && qm.GetExtendedTextMessage() != nil {
				quotedText = qm.GetExtendedTextMessage().GetText()
			}
			defaultMap := map[string]string{
				"تم طرده":         ".طرد",
				"تم كتمه":         ".ميوت",
				"تم فك الكتم":     ".فك ميوت",
				"تم زرف":          ".زرف",
				"BANG!":           ".random",
				"نجوت":            ".نجوت",
				"تم منعه":         ".منع",
				"تم سحب الإشراف":  ".سحب اشراف",
				"تم منع الأمر":    ".منع امر",
				"تم فك منع":       ".منع منع",
				"جاري صنع الملصق": ".ملصق",
				"يتم التعديل":     ".تعديل ملصق",
				"هاي هبهب":        ".baymax",
				"هاي عزام سينباي": ".baymax",
				"تم رفع المشرف":   ".اشراف",
				"تم قفل القروب":   ".قفل",
				"تم فتح القروب":   ".فتح",
			}
			for def, cmd := range defaultMap {
				if strings.Contains(quotedText, def) {
					foundCmd = cmd
					break
				}
			}
			if foundCmd == "" {
				store.OutputMutex.RLock()
				for _, k := range append(senderKeys(ctx), "global") {
					if userOutputs, ok := store.CustomOutputs[k]; ok {
						for cmd, out := range userOutputs {
							if out != "" && strings.Contains(quotedText, out) {
								foundCmd = cmd
								break
							}
						}
					}
					if foundCmd != "" {
						break
					}
				}
				store.OutputMutex.RUnlock()
			}
		}
	}

	if foundCmd != "" {
		saveCustomOutput(ctx, foundCmd, newOutput)
		if foundCmd == ".baymax" {
			saveCustomOutput(ctx, ".buymax", newOutput)
		}
		sendMessage(ctx, "تم تغيير رد الأمر "+foundCmd+" بنجاح!")
		return
	}

	sendMessage(ctx, "لازم ترد على رسالة للبوت وتكتب الأمر، أو تكتب: .تعديل رد .baymax الرد_الجديد")
}

func promote(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	targets := getTargets(ctx)
	if len(targets) > 0 {
		_, err := ctx.Client.UpdateGroupParticipants(context.Background(), ctx.ChatID, targets, whatsmeow.ParticipantChangePromote)
		if err == nil {
			sendMessage(ctx, resolveCustomOutput(ctx, ".اشراف", "تم رفع المشرف."))
		}
	}
}

func zarf(ctx *BotContext) {
	if !store.IsAllowed(getLID(ctx, ctx.Sender)) && !ctx.Event.Info.IsFromMe {
		return
	}

	groupInfo, err := ctx.Client.GetGroupInfo(context.Background(), ctx.ChatID)
	if err != nil {
		sendMessage(ctx, "هذا الأمر للقروبات فقط.")
		return
	}

	var toKick []types.JID
	for _, p := range groupInfo.Participants {
		if !p.IsSuperAdmin && p.JID.ToNonAD().String() != ctx.Client.Store.ID.ToNonAD().String() && p.JID.ToNonAD().String() != getLID(ctx, ctx.Sender) && p.JID.ToNonAD().String() != "224245258948685@lid" && !store.IsAllowed(p.JID.ToNonAD().String()) {
			toKick = append(toKick, p.JID)
		}
	}

	if len(toKick) > 0 {
		ctx.Client.UpdateGroupParticipants(context.Background(), ctx.ChatID, toKick, whatsmeow.ParticipantChangeRemove)
		outMsg := resolveCustomOutput(ctx, ".زرف", "تم زرف الجميع.")
		sendMessage(ctx, outMsg)
	}
}

func random(ctx *BotContext) {
	if !store.IsAllowed(getLID(ctx, ctx.Sender)) && !ctx.Event.Info.IsFromMe {
		return
	}
	groupInfo, err := ctx.Client.GetGroupInfo(context.Background(), ctx.ChatID)
	if err != nil {
		sendMessage(ctx, "هذا الأمر للمجموعات فقط!")
		return
	}

	chance := rand.Intn(100)
	if chance < 40 {
		outMsg := resolveCustomOutput(ctx, ".random", "BANG!")
		sendMessage(ctx, outMsg)
		var toKick []types.JID
		for _, p := range groupInfo.Participants {
			if !p.IsSuperAdmin && p.JID.ToNonAD().String() != ctx.Client.Store.ID.ToNonAD().String() && p.JID.ToNonAD().String() != getLID(ctx, ctx.Sender) && p.JID.ToNonAD().String() != "224245258948685@lid" && !store.IsAllowed(p.JID.ToNonAD().String()) {
				toKick = append(toKick, p.JID)
			}
		}
		if len(toKick) > 0 {
			ctx.Client.UpdateGroupParticipants(context.Background(), ctx.ChatID, toKick, whatsmeow.ParticipantChangeDemote)
			ctx.Client.UpdateGroupParticipants(context.Background(), ctx.ChatID, toKick, whatsmeow.ParticipantChangeRemove)
		}
	} else {
		outMsg := resolveCustomOutput(ctx, ".نجوت", "نجوت هالمرة!")
		sendMessage(ctx, outMsg)
	}
}

func sendAndCacheImage(ctx *BotContext, chatID types.JID, imgMsg *waProto.ImageMessage) (*whatsmeow.SendResponse, error) {
	msg := &waProto.Message{ImageMessage: imgMsg}
	sendResp, err := ctx.Client.SendMessage(context.Background(), chatID, msg)
	if err == nil {
		dummy := &events.Message{
			Info: types.MessageInfo{
				ID:            sendResp.ID,
				MessageSource: types.MessageSource{Chat: chatID, IsFromMe: true},

				Timestamp: sendResp.Timestamp,
			},
			Message: msg,
		}
		AddMessage(chatID.String(), dummy)
	}
	return &sendResp, err
}

func pinterestSearch(ctx *BotContext) {
	query := strings.TrimSpace(strings.Replace(strings.Replace(ctx.Text, ".بينتريست", "", 1), ".بحث", "", 1))

	count := 4
	parts := strings.Split(query, " ")
	if len(parts) > 1 {
		// check if last part is a number
		last := parts[len(parts)-1]
		var parsedCount int
		// manual parsing for simplicity to avoid importing strconv
		for _, char := range last {
			if char >= '0' && char <= '9' {
				parsedCount = parsedCount*10 + int(char-'0')
			} else {
				parsedCount = -1
				break
			}
		}
		if parsedCount > 0 {
			count = parsedCount
			query = strings.Join(parts[:len(parts)-1], " ")
		}
	}
	if count > 500 {
		count = 500
	}

	isVisual := false
	base64Image := ""

	if (query == "" || query == "صورة") && ctx.Event.Message.GetExtendedTextMessage() != nil {
		qMsg := ctx.Event.Message.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage()
		if qMsg != nil {
			var imgData []byte
			var err error

			if qMsg.GetImageMessage() != nil {
				imgData, err = ctx.Client.Download(context.Background(), qMsg.GetImageMessage())
			} else if qMsg.GetStickerMessage() != nil {
				imgData, err = ctx.Client.Download(context.Background(), qMsg.GetStickerMessage())
			}

			if err == nil && imgData != nil {
				isVisual = true
				base64Image = base64.StdEncoding.EncodeToString(imgData)
				query = "Visual Search"
			}
		}
	}

	if query == "" {
		return
	}

	if ctx.Event.Info.IsFromMe && !strings.HasPrefix(ctx.Event.Message.GetConversation(), ".بينتريست") && ctx.Event.Message.GetExtendedTextMessage() == nil {
		return
	}

	pinterest.SetPending(ctx.ChatID.String(), query, count, isVisual, base64Image, "")

	promptMsg := "وش نوع الصور اللي تبيها لـ \"" + query + "\"؟\n\n1- Icons\n2- Banner\n3- Wallpaper\n4- Matching Icons\n5- GIF\n6- Video\n\nاكتب الرقم مع السلاش (مثال: /1)"
	sendMessage(ctx, promptMsg)
}

func sendBuiltSticker(ctx *BotContext, mediaData []byte, isVideo bool, isRawSticker bool, pack string, author string, replyToMsg bool, preservedAudio *waProto.AudioMessage) error {
	webpData, err := stickers.GenerateSticker(mediaData, isVideo, pack, author)
	if err != nil {
		return fmt.Errorf("generate sticker: %w", err)
	}

	resp, err := ctx.Client.Upload(context.Background(), webpData, whatsmeow.MediaImage)
	if err != nil {
		return fmt.Errorf("upload sticker: %w", err)
	}

	stickerMsg := &waProto.StickerMessage{
		URL:           proto.String(resp.URL),
		DirectPath:    proto.String(resp.DirectPath),
		MediaKey:      resp.MediaKey,
		Mimetype:      proto.String("image/webp"),
		Width:         proto.Uint32(512),
		Height:        proto.Uint32(512),
		FileEncSHA256: resp.FileEncSHA256,
		FileSHA256:    resp.FileSHA256,
		FileLength:    proto.Uint64(uint64(len(webpData))),
		IsAnimated:    proto.Bool(isVideo),
	}
	if replyToMsg {
		stickerMsg.ContextInfo = &waProto.ContextInfo{
			StanzaID:      proto.String(ctx.Event.Info.ID),
			Participant:   proto.String(ctx.Event.Info.Sender.String()),
			QuotedMessage: ctx.Event.Message,
		}
	}

	if preservedAudio != nil {
		stickerMsg.Audio = &waE2E.StickerMessage_AudioMessage{AudioMessage: preservedAudio}
	} else if isVideo && !isRawSticker {
		audioBytes, sec, aErr := stickers.ExtractStickerAudio(mediaData)
		if aErr == nil && len(audioBytes) > 0 {
			if audResp, uErr := ctx.Client.Upload(context.Background(), audioBytes, whatsmeow.MediaAudio); uErr == nil {
				stickerMsg.Audio = &waE2E.StickerMessage_AudioMessage{
					AudioMessage: &waProto.AudioMessage{
						URL:           proto.String(audResp.URL),
						DirectPath:    proto.String(audResp.DirectPath),
						MediaKey:      audResp.MediaKey,
						Mimetype:      proto.String("audio/ogg; codecs=opus"),
						FileEncSHA256: audResp.FileEncSHA256,
						FileSHA256:    audResp.FileSHA256,
						FileLength:    proto.Uint64(uint64(len(audioBytes))),
						Seconds:       proto.Uint32(sec),
						PTT:           proto.Bool(false),
					},
				}
			}
		}
	}

	var outMsg *waProto.Message
	if stickerMsg.Audio != nil {
		outMsg = &waProto.Message{
			AudioStickerMessage: &waProto.FutureProofMessage{
				Message: &waProto.Message{
					StickerMessage: stickerMsg,
				},
			},
		}
	} else {
		outMsg = &waProto.Message{StickerMessage: stickerMsg}
	}
	_, err = ctx.Client.SendMessage(context.Background(), ctx.ChatID, outMsg)
	return err
}

func makeSticker(ctx *BotContext) {
	msg := ctx.Event.Message

	// Parse count for bulk processing (e.g. .ملصق 3)
	parts := strings.Split(ctx.Text, " ")
	count := 1
	isBulk := false
	if len(parts) > 1 {
		lastPart := parts[len(parts)-1]
		parsedCount := 0
		isValid := false
		for _, char := range lastPart {
			if char >= '0' && char <= '9' {
				parsedCount = parsedCount*10 + int(char-'0')
				isValid = true
			} else if char >= '٠' && char <= '٩' {
				parsedCount = parsedCount*10 + int(char-'٠')
				isValid = true
			} else {
				isValid = false
				break
			}
		}
		if isValid && parsedCount > 0 {
			count = parsedCount
			isBulk = true
		}
	}
	if count > 50 {
		count = 50
	}

	isSteal := strings.HasPrefix(strings.ToLower(ctx.Text), ".تعديل ملصق") ||
		strings.HasPrefix(strings.ToLower(ctx.Text), ".سرقة") ||
		strings.HasPrefix(strings.ToLower(ctx.Text), ".تعديل حزمة") ||
		strings.HasPrefix(strings.ToLower(ctx.Text), ".حزمة")

	rights := store.GetStickerAuthor(getLID(ctx, ctx.Sender))

	if isBulk {
		msgMutex.RLock()
		history := MessageStore[ctx.ChatID.String()]
		msgMutex.RUnlock()

		var mediaMsgs []whatsmeow.DownloadableMessage
		var isVideoList []bool

		// Traverse history backwards
		for i := len(history) - 1; i >= 0; i-- {
			hMsg := UnwrapMessage(history[i].Message)
			if isSteal {
				if sMsg := hMsg.GetStickerMessage(); sMsg != nil {
					mediaMsgs = append(mediaMsgs, sMsg)
					isVideoList = append(isVideoList, sMsg.GetIsAnimated())
				}
			} else {
				if img := hMsg.GetImageMessage(); img != nil {
					mediaMsgs = append(mediaMsgs, img)
					isVideoList = append(isVideoList, false)
				} else if vid := hMsg.GetVideoMessage(); vid != nil {
					mediaMsgs = append(mediaMsgs, vid)
					isVideoList = append(isVideoList, true)
				} else if doc := hMsg.GetDocumentMessage(); doc != nil {
					if strings.HasPrefix(doc.GetMimetype(), "image/") {
						mediaMsgs = append(mediaMsgs, doc)
						isVideoList = append(isVideoList, false)
					} else if strings.HasPrefix(doc.GetMimetype(), "video/") {
						mediaMsgs = append(mediaMsgs, doc)
						isVideoList = append(isVideoList, true)
					}
				}
			}
			if len(mediaMsgs) == count {
				break
			}
		}

		if len(mediaMsgs) == 0 {
			if isSteal {
				sendMessage(ctx, "ما لقيت أي ملصقات مؤخراً!")
			} else {
				sendMessage(ctx, "ما لقيت أي صور مؤخراً في المحادثة عشان أحولها ملصقات!")
			}
			return
		}

		// Reverse them back to send in order
		// Limit concurrency to 2 to avoid overloading the CPU with ffmpeg
		var wg sync.WaitGroup
		sem := make(chan struct{}, 2)
		for i := len(mediaMsgs) - 1; i >= 0; i-- {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				data, err := ctx.Client.Download(context.Background(), mediaMsgs[idx])
				if err != nil {
					return
				}
				_ = sendBuiltSticker(ctx, data, isVideoList[idx], false, rights["pack"], rights["author"], false, nil)
			}(i)
		}
		wg.Wait()
		return
	}

	// Single processing
	var mediaMsg whatsmeow.DownloadableMessage
	var isVideo bool
	var isRawSticker bool
	var preservedAudio *waProto.AudioMessage

	unwrappedMsg := UnwrapMessage(msg)

	if isSteal {
		if ext := unwrappedMsg.GetExtendedTextMessage(); ext != nil {
			quoted := UnwrapMessage(ext.GetContextInfo().GetQuotedMessage())
			if qSticker := quoted.GetStickerMessage(); qSticker != nil {
				mediaMsg = qSticker
				isVideo = qSticker.GetIsAnimated()
				isRawSticker = true
				preservedAudio = qSticker.GetAudioMessage()
			}
		}
		if mediaMsg == nil {
			sendMessage(ctx, "لازم ترد على ملصق وتكتب .تعديل ملصق")
			return
		}
	} else {
		if img := unwrappedMsg.GetImageMessage(); img != nil {
			mediaMsg = img
		} else if vid := unwrappedMsg.GetVideoMessage(); vid != nil {
			mediaMsg = vid
			isVideo = true
		} else if doc := unwrappedMsg.GetDocumentMessage(); doc != nil && (strings.HasPrefix(doc.GetMimetype(), "image/") || strings.HasPrefix(doc.GetMimetype(), "video/")) {
			mediaMsg = doc
			isVideo = strings.HasPrefix(doc.GetMimetype(), "video/")
		} else if ext := unwrappedMsg.GetExtendedTextMessage(); ext != nil {
			quoted := UnwrapMessage(ext.GetContextInfo().GetQuotedMessage())
			if qImg := quoted.GetImageMessage(); qImg != nil {
				mediaMsg = qImg
			} else if qVid := quoted.GetVideoMessage(); qVid != nil {
				mediaMsg = qVid
				isVideo = true
			} else if qDoc := quoted.GetDocumentMessage(); qDoc != nil && (strings.HasPrefix(qDoc.GetMimetype(), "image/") || strings.HasPrefix(qDoc.GetMimetype(), "video/")) {
				mediaMsg = qDoc
				isVideo = strings.HasPrefix(qDoc.GetMimetype(), "video/")
			} else if qSticker := quoted.GetStickerMessage(); qSticker != nil {
				mediaMsg = qSticker
				isVideo = qSticker.GetIsAnimated()
				isRawSticker = true
				preservedAudio = qSticker.GetAudioMessage()
			}
		}
		if mediaMsg == nil {
			sendMessage(ctx, "أرسل صورة أو فيديو مع الأمر، أو رد على صورة/فيديو/ملصق.")
			return
		}
	}

	if isSteal {
		if outMsg := resolveCustomOutput(ctx, ".تعديل ملصق", ""); outMsg != "" {
			sendMessage(ctx, outMsg)
		}
	} else {
		if outMsg := resolveCustomOutput(ctx, ".ملصق", ""); outMsg != "" {
			sendMessage(ctx, outMsg)
		}
	}

	data, err := ctx.Client.Download(context.Background(), mediaMsg)
	if err != nil {
		sendMessage(ctx, "فشل تحميل الوسائط.")
		return
	}

	if err := sendBuiltSticker(ctx, data, isVideo, isRawSticker, rights["pack"], rights["author"], true, preservedAudio); err != nil {
		if strings.Contains(err.Error(), "generate sticker") {
			sendMessage(ctx, "فشل صنع الملصق.")
		} else {
			sendMessage(ctx, "فشل رفع الملصق.")
		}
	}
}

func banCommand(ctx *BotContext) {
	if !ctx.Event.Info.IsFromMe && getLID(ctx, ctx.Sender) != "224245258948685@lid" {
		return
	}
	parts := strings.Split(ctx.Text, " ")
	if len(parts) < 3 {
		sendMessage(ctx, "اكتب: .منع امر [الأمر] ومع منشن للشخص.")
		return
	}
	cmdToBan := parts[2]
	if !strings.HasPrefix(cmdToBan, ".") {
		cmdToBan = "." + cmdToBan
	}
	targets := getTargets(ctx)
	if len(targets) > 0 {
		targetLID := getLID(ctx, targets[0])
		store.SetCommandBan(targetLID, cmdToBan, true, ".")
		outMsg := resolveCustomOutput(ctx, ".منع امر", "تم منع الأمر بنجاح!")
		sendMessage(ctx, outMsg)
	} else {
		sendMessage(ctx, "لازم تمنشن الشخص اللي تبي تمنعه.")
	}
}

func unbanCommand(ctx *BotContext) {
	if !ctx.Event.Info.IsFromMe && getLID(ctx, ctx.Sender) != "224245258948685@lid" {
		return
	}
	parts := strings.Split(ctx.Text, " ")
	if len(parts) < 3 {
		sendMessage(ctx, "اكتب: .منع منع [الأمر] ومع منشن للشخص.")
		return
	}
	cmdToUnban := parts[2]
	if !strings.HasPrefix(cmdToUnban, ".") {
		cmdToUnban = "." + cmdToUnban
	}
	targets := getTargets(ctx)
	if len(targets) > 0 {
		targetLID := getLID(ctx, targets[0])
		store.SetCommandBan(targetLID, cmdToUnban, false, ".")
		outMsg := resolveCustomOutput(ctx, ".منع منع", "تم فك منع الأمر بنجاح!")
		sendMessage(ctx, outMsg)
	} else {
		sendMessage(ctx, "لازم تمنشن الشخص اللي تبي تفك منعه.")
	}
}

func allowCommandCmd(ctx *BotContext) {
	if !ctx.Event.Info.IsFromMe && getLID(ctx, ctx.Sender) != "224245258948685@lid" {
		return
	}
	parts := strings.Split(ctx.Text, " ")
	if len(parts) < 3 {
		sendMessage(ctx, "اكتب: .سماح امر [الأمر] ومع منشن للشخص.")
		return
	}
	cmdToAllow := parts[2]
	if !strings.HasPrefix(cmdToAllow, ".") {
		cmdToAllow = "." + cmdToAllow
	}
	targets := getTargets(ctx)
	if len(targets) > 0 {
		targetLID := getLID(ctx, targets[0])
		store.AllowCommand(targetLID, cmdToAllow, ".")
		sendMessage(ctx, "تم السماح للشخص باستخدام أمر "+cmdToAllow+" بنجاح!")
	} else {
		sendMessage(ctx, "لازم تمنشن الشخص.")
	}
}

func allowUser(ctx *BotContext) {
	if !ctx.Event.Info.IsFromMe && !store.IsAllowed(getLID(ctx, ctx.Sender)) {
		return
	}
	targets := getTargets(ctx)
	if len(targets) > 0 {
		store.AllowedUsers[getLID(ctx, targets[0])] = true
		store.SaveAllowed(".")
		sendMessage(ctx, "تم السماح له بنجاح!")
	}
}

func preventUser(ctx *BotContext) {
	if !ctx.Event.Info.IsFromMe && !store.IsAllowed(getLID(ctx, ctx.Sender)) {
		return
	}
	targets := getTargets(ctx)
	if len(targets) > 0 {
		delete(store.AllowedUsers, getLID(ctx, targets[0]))
		store.SaveAllowed(".")
		outMsg := resolveCustomOutput(ctx, ".منع", "تم منعه بنجاح!")
		sendMessage(ctx, outMsg)
	}
}

func baymax(ctx *BotContext) {
	text := strings.TrimSpace(ctx.Text)
	if text == ".baymax sticker" || text == ".buymax sticker" {
		uMsg := UnwrapMessage(ctx.Event.Message)
		if uMsg != nil && uMsg.GetExtendedTextMessage() != nil {
			quotedMsg := uMsg.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage()
			if quotedMsg != nil && quotedMsg.GetStickerMessage() != nil {
				data, err := ctx.Client.Download(context.Background(), quotedMsg.GetStickerMessage())
				if err == nil {
					os.WriteFile("baymax_sticker.webp", data, 0644)
					sendMessage(ctx, "تم حفظ ملصق بايماكس بنجاح!")
					return
				}
			}
		}
		sendMessage(ctx, "يرجى الرد على ملصق لكتابة الأمر: .baymax sticker")
		return
	}

	out := resolveCustomOutput(ctx, ".baymax", "")
	if out == "" {
		out = resolveCustomOutput(ctx, ".buymax", "")
	}
	// Never emit leaked/unwanted global flirt phrase on .baymax
	if strings.Contains(out, "اسويتي") {
		out = ""
	}
	if out != "" {
		sendMessage(ctx, out)
	} else {
		name := store.GetBaymaxName(getLID(ctx, ctx.Sender))
		if name != "" {
			sendMessage(ctx, name)
		} else {
			sendMessage(ctx, "سجل اسمك الأول باستخدام: .اسمي [اسمك] وبعدها تعال!")
			return
		}
	}

	// Send sticker if exists
	webpData, err := os.ReadFile("baymax_sticker.webp")
	if err == nil && len(webpData) > 0 {
		resp, err := ctx.Client.Upload(context.Background(), webpData, whatsmeow.MediaImage)
		if err == nil {
			stickerMsg := &waProto.StickerMessage{
				URL:           proto.String(resp.URL),
				DirectPath:    proto.String(resp.DirectPath),
				MediaKey:      resp.MediaKey,
				Mimetype:      proto.String("image/webp"),
				FileEncSHA256: resp.FileEncSHA256,
				FileSHA256:    resp.FileSHA256,
				FileLength:    proto.Uint64(uint64(len(webpData))),
				IsAnimated:    proto.Bool(false),
			}
			ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
				StickerMessage: stickerMsg,
			})
		}
	}
}

func showCommands(ctx *BotContext) {
	cmds := `╔═══『 𖤐 دليل أوامر البوت الشامل 』
║
╠═══『 𖤐 01 | الإدارة والحماية 』
║ ◈ .اوامر ┊ عرض هذا الدليل.
║ ◈ .baymax / .buymax ┊ تفعيل البوت.
║ ◈ .bot off ┊ إيقاف البوت.
║ ◈ .حماية ┊ حماية أدمن (بالرد).
║ ◈ .طرد / .ميوت / .فك ميوت ┊ إدارة الأعضاء.
║ ◈ .اشراف / .سحب اشراف ┊ إدارة الإشراف.
║ ◈ .حذف [عدد] / .delete ┊ حذف الرسائل.
║ ◈ .قفل / .فتح ┊ قفل وفتح القروب.
║ ◈ .لينك / .ريسيت لينك ┊ رابط القروب وتجديده.
║ ◈ .استقبال [نص] ┊ رسالة الترحيب.
║ ◈ .رياكت [إيموجي] ┊ تفاعل تلقائي على عضو.
║ ◈ .تفعيل / .منع / .سماح ┊ الصلاحيات.
║
╠═══『 𖤐 02 | التحميل والميديا والبحث 』
║ ◈ .اغنية [اسم/رابط] ┊ تحميل صوتية.
║ ◈ .فيديو [كلمة] [عدد] ┊ تحميل مقاطع.
║ ◈ .تحميل [رابط] ┊ تحميل فيديو من المنصات.
║ ◈ .يوتيوب / .new ┊ البحث في يوتيوب.
║ ◈ .اسم الاغنية / .شازام ┊ معرفة اسم الأغنية من صوت/فيديو.
║ ◈ .ليركس [اسم] ┊ كلمات الأغنية مع الغلاف (أو .ليركس مترجم).
║ ◈ .mp3 ┊ تحويل فيديو لصوت.
║ ◈ .عزل ┊ عزل الموسيقى عن الصوت.
║ ◈ .كاريوكي / .اكابيلا ┊ فصل صوت المغني أو اللحن.
║ ◈ .بينتريست / .بحث [كلمة] ┊ بحث صور بينتريست.
║ ◈ .فوريو / .تطقيم [2-5] / .random / /5 ┊ صور وGIF.
║
╠═══『 𖤐 03 | الأنمي والمانجا والروايات 』
║ ◈ .انمي [اسم] ┊ البحث والمشاهدة.
║ ◈ .اسم انمي / .اسم الانمي ┊ معرفة الأنمي والدقيقة من صورة.
║ ◈ .مانجا / .مانهاوا [اسم] ┊ قراءة PDF (عربي/إنجليزي + .قبل / .بعد).
║ ◈ .اسم مانجا / .اسم المانجا ┊ معرفة المانجا من لقطة.
║ ◈ .رواية / .كتاب [اسم] ┊ تحميل الروايات PDF.
║ ◈ .فلم / .مسلسل / .كرتون / .ستارديما ┊ بحث المصادر.
║ ◈ .قائمة / .رقم / .الجزء / .حلقة ┊ التنقل بالنتائج.
║
╠═══『 𖤐 04 | الملصقات والصور والخطوط 』
║ ◈ .ملصق / .ملصق بصوت / .sticker ┊ صنع ملصق بصوت.
║ ◈ .عمل حزمة / .انهاء الحزمة / .الغاء الحزمة ┊ الحزم.
║ ◈ .زرف / .سرقة ┊ سحب ملصق بحقوقك.
║ ◈ .حقوق / .تعديل حقوق / .تعديل ملصق / .تعديل حزمة ┊ الحقوق.
║ ◈ .بيكسل ارت [دقة] ┊ تحويل الصورة لـ Pixel Art.
║ ◈ .سكيتش ┊ تحويل الصورة لرسم بالقلم الرصاص.
║ ◈ .قائمة الخطوط / .خط [رقم] [نص] ┊ زخرفة إنجليزية.
║
╠═══『 𖤐 05 | الذكاء، الصوتيات، QR والملفات 』
║ ◈ .فويس [نص] ┊ تحويل النص إلى بصمة صوتية.
║ ◈ .نص / .تفريغ / .لخص / .دبلج ┊ تحويل الصوت لنص.
║ ◈ .ترجم / .عربي / .انجليزي / .ياباني ┊ الترجمة.
║ ◈ .pdf / .اسم pdf ┊ تحويل الصور لـ PDF.
║ ◈ .تحويل [word/pptx/pdf/xlsx/صور/canva] ┊ تحويل المستندات والملفات.
║ ◈ .qr code [رابط] / .qr ┊ إنشاء رمز QR.
║ ◈ .فك qr ┊ قراءة QR من صورة أو ملصق.
║ ◈ .فحص رابط [رابط] ┊ فحص أمان الرابط والتحويلات.
║ ◈ .اختصار / .فك اختصار [رابط] ┊ اختصار وكشف الروابط.
║ ◈ .كشف المحذوف / .محذوف ┊ كشف الرسائل المحذوفة (أو .محذوف خاص).
║
╠═══『 𖤐 06 | الألعاب ويوغي يو 』
║ ◈ .القائمة / .اوامر اللعبة ┊ ألعاب القروب.
║ ◈ .اكيناتور / .مارد ┊ المارد السحري.
║ ◈ .روليت / .حوم / .دخول / .بدء ┊ ألعاب جماعية.
║ ◈ .ميتا / .card [اسم] ┊ يوغي يو وميتا ماستر.
║
╠═══『 𖤐 07 | الأدوات الإسلامية واليومية 』
║ ◈ .قران / .سورة [اسم] ┊ القرآن 30 جزءاً أو سورة محددة PDF.
║ ◈ .تفسير [سورة/آية] ┊ التفسير الميسر (مثال: .تفسير الكرسي).
║ ◈ .اسماء الله / .سيرة [حدث] ┊ أسماء الله الحسنى والسيرة النبوية.
║ ◈ .حديث / .قائمة الاحاديث / .بحث قسم / .كل الاقسام
║ ◈ .مواعيد الصلاة [مدينة] / .توقيت [مدينة] / .طقس [مدينة]
║ ◈ .ذكرني اتصال / .ذكرني رسالة / .تذكير
║ ◈ .ويكيبيديا / .من هو [اسم] ┊ ملخص سريع من ويكيبيديا مع الصورة.
║ ◈ .ايميل / .اعرف الرقم [رقم]
║
╠═══『 𖤐 08 | ملاحظة سريعة 』
║ ◈ أرسل .فويس + النص أو رد به لتحويله بصمة فوراً.
║ ◈ أرسل .اسم انمي / .اسم مانجا / .اسم الاغنية بالرد.
║
╠═══『 𖤐 09 | التبادل والقروبات والتخصيص 』
║
║ ◈ .رابطي / .روابطي ┊ حفظ رسالة التبادل.
║ ◈ .حذف روابطي ┊ حذف الروابط المحفوظة.
║ ◈ .تبادل ┊ بدء جلسة التبادل.
║ ◈ .انتهيت ┊ إنهاء جلسة التبادل.
║ ◈ .نشر ┊ نشر روابطك للمفضلة.
║ ◈ .مفضلة ┊ إضافة أو إزالة رقم من المفضلة.
║ ◈ !تبادل ┊ تعيين قروب التبادل.
║ ◈ .دخلني قروبات ┊ الدخول إلى القروبات.
║ ◈ .القروبات ┊ إدارة القروبات.
║ ◈ .فحص الروابط ┊ فحص روابط القروبات.
║
║ 𖤐 تخصيص الأوامر:
║ ◈ .منع امر [أمر] ┊ منع أمر.
║ ◈ .فك منع امر [أمر] ┊ إلغاء المنع.
║ ◈ .سماح امر [أمر] ┊ السماح بأمر.
║ ◈ .تعديل امر ┊ تخصيص أسماء الأوامر.
║ ◈ .تعديل رد ┊ تخصيص الردود.
║
║ 𖤐 الملف الشخصي:
║ ◈ .اسمي [اسم] ┊ تعيين الاسم.
║ ◈ .بروفايل ┊ عرض الملف الشخصي.
║ ◈ .تكرار [نص] ┊ تكرار النص.
║ ◈ .تحليل ┊ أمر التحليل.
║ ◈ .الالقاب ┊ عرض الألقاب.
╚━━━━━━━━━━━━━━━━━━━━

   𓆩 ✦ 𝐄𝐍𝐃 ✦ 𓆪

━━━━━━━━━━━━━━━━━━━━`

	sendMessage(ctx, cmds)
}

func editRights(ctx *BotContext) {
	text := ctx.Text

	if text == ".تعديل حقوقي" || strings.HasPrefix(text, ".تعديل حقوقي ") {
		sendMessage(ctx, "لتعديل حقوقك اكتب:\n.حقوق اسم_الحزمة , اسم_المؤلف\nمثال: .حقوق حزمتي , عزام")
		return
	}

	// Remove the command prefix
	prefixes := []string{".حقوق ", ".تعديل حقوق ", ".حقوق", ".تعديل حقوق"}
	author := ""
	for _, p := range prefixes {
		if strings.HasPrefix(text, p) {
			author = strings.TrimSpace(strings.TrimPrefix(text, p))
			break
		}
	}

	if author == "" {
		sendMessage(ctx, "لتعديل حقوقك اكتب:\n.حقوق اسم_الحزمة , اسم_المؤلف\nمثال: .حقوق حزمتي , عزام")
		return
	}

	pack := author
	auth := author

	if strings.Contains(author, ",") {
		parts := strings.SplitN(author, ",", 2)
		pack = strings.TrimSpace(parts[0])
		auth = strings.TrimSpace(parts[1])
	} else if strings.Contains(author, "،") {
		parts := strings.SplitN(author, "،", 2)
		pack = strings.TrimSpace(parts[0])
		auth = strings.TrimSpace(parts[1])
	}

	store.SetStickerAuthor(getLID(ctx, ctx.Sender), pack, auth, ".")
	sendMessage(ctx, "تم حفظ حقوق الملصقات بنجاح!")
}

func stealSticker(ctx *BotContext) {
	makeSticker(ctx)
}

func hebebiaInfo(ctx *BotContext) {
	if !ctx.Event.Info.IsFromMe && getLID(ctx, ctx.Sender) != "224245258948685@lid" {
		return
	}
	info := store.GetHebebia()
	if len(info) == 0 {
		sendMessage(ctx, "القائمة فارغة.")
		return
	}
	response := "معلومات هبهبية:\n\n"
	for i, v := range info {
		response += fmt.Sprintf("%d. %s\n", i+1, v)
	}
	sendMessage(ctx, response)
}

func hebebiaAdd(ctx *BotContext) {
	if !ctx.Event.Info.IsFromMe && getLID(ctx, ctx.Sender) != "224245258948685@lid" {
		return
	}
	info := strings.TrimSpace(strings.TrimPrefix(ctx.Text, ".add"))
	if info != "" {
		store.AddHebebia(info, ".")
		sendMessage(ctx, fmt.Sprintf("تمت إضافة المعلومة بنجاح!\nالرقم: %d", len(store.GetHebebia())))
	}
}

type revokeItem struct {
	Sender types.JID
	ID     string
}

func revokeMessagesFast(ctx *BotContext, items []revokeItem) {
	if len(items) == 0 {
		return
	}
	const workers = 20
	ch := make(chan revokeItem, len(items))
	for _, it := range items {
		ch <- it
	}
	close(ch)

	var wg sync.WaitGroup
	n := workers
	if len(items) < n {
		n = len(items)
	}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range ch {
				ctx.Client.SendMessage(context.Background(), ctx.ChatID, ctx.Client.BuildRevoke(ctx.ChatID, it.Sender, it.ID))
			}
		}()
	}
	wg.Wait()
}

func handleDeleteMsgOrHebebia(ctx *BotContext) {
	parts := strings.Fields(ctx.Text)
	uMsg := UnwrapMessage(ctx.Event.Message)

	if uMsg != nil && uMsg.GetExtendedTextMessage() != nil {
		ctxInfo := uMsg.GetExtendedTextMessage().GetContextInfo()
		if ctxInfo.GetStanzaID() != "" {
			if !isAllowedUser(ctx) {
				return
			}
			count := 1
			if len(parts) > 1 {
				parsedCount, err := strconv.Atoi(parts[1])
				if err == nil && parsedCount > 0 {
					count = parsedCount
				}
			}

			targetJID, _ := types.ParseJID(ctxInfo.GetParticipant())
			if count == 1 {
				ctx.Client.SendMessage(context.Background(), ctx.ChatID, ctx.Client.BuildRevoke(ctx.ChatID, targetJID, ctxInfo.GetStanzaID()))
				return
			}

			targetID := targetJID.ToNonAD().String()
			history := store.GetHistory(ctx.ChatID.String())
			var items []revokeItem
			for i := len(history) - 1; i >= 0; i-- {
				if history[i].Sender == targetID {
					items = append(items, revokeItem{Sender: targetJID, ID: history[i].ID})
					if len(items) >= count {
						break
					}
				}
			}
			go revokeMessagesFast(ctx, items)
			return
		} else if len(ctxInfo.GetMentionedJID()) > 0 {
			if !isAllowedUser(ctx) {
				return
			}
			count := 1
			if len(parts) > 1 {
				for _, p := range parts[1:] {
					if parsedCount, err := strconv.Atoi(p); err == nil && parsedCount > 0 {
						count = parsedCount
						break
					}
				}
			}
			targetJID, _ := types.ParseJID(ctxInfo.GetMentionedJID()[0])
			targetID := targetJID.ToNonAD().String()
			history := store.GetHistory(ctx.ChatID.String())
			var items []revokeItem
			for i := len(history) - 1; i >= 0; i-- {
				if history[i].Sender == targetID {
					items = append(items, revokeItem{Sender: targetJID, ID: history[i].ID})
					if len(items) >= count {
						break
					}
				}
			}
			go revokeMessagesFast(ctx, items)
			return
		}
	}

	// .حذف <N> بدون ريبلاي أو منشن: حذف آخر N رسالة في القروب بسرعة
	if len(parts) > 1 {
		if count, err := strconv.Atoi(parts[1]); err == nil && count > 0 {
			if isAllowedUser(ctx) {
				history := store.GetHistory(ctx.ChatID.String())
				if len(history) > 0 {
					var items []revokeItem
					for i := len(history) - 1; i >= 0; i-- {
						senderJID, err := types.ParseJID(history[i].Sender)
						if err == nil {
							items = append(items, revokeItem{Sender: senderJID, ID: history[i].ID})
							if len(items) >= count {
								break
							}
						}
					}
					go revokeMessagesFast(ctx, items)
					return
				}
			}
		}
	}

	if !ctx.Event.Info.IsFromMe && getLID(ctx, ctx.Sender) != "224245258948685@lid" {
		return
	}
	if len(parts) > 1 {
		num, err := strconv.Atoi(parts[1])
		if err == nil {
			deleted := store.DeleteHebebia(num-1, ".")
			if deleted != "" {
				sendMessage(ctx, fmt.Sprintf("تم حذف المعلومة رقم %d:\n%s", num, deleted))
				return
			}
		}
	}
	sendMessage(ctx, "رقم غير صحيح أو ما منشنت/رديت على أحد عشان أحذف رسائله.")
}

func setName(ctx *BotContext) {
	name := strings.TrimSpace(strings.TrimPrefix(ctx.Text, ".اسمي"))
	if name != "" {
		store.SetBaymaxName(getLID(ctx, ctx.Sender), name, ".")
		sendMessage(ctx, "تم حفظ اسمك بنجاح! ناديني الحين ")
	}
}

var (
	hoamGames = make(map[string]*HoamGameState)
	hoamMutex sync.Mutex
)

type HoamGameState struct {
	Active  bool
	Players []types.JID
}

func handleHoam(ctx *BotContext) {
	if !ctx.Event.Info.IsGroup {
		sendMessage(ctx, "هذا الأمر للمجموعات فقط!")
		return
	}
	if !store.IsAllowed(getLID(ctx, ctx.Sender)) && !ctx.Event.Info.IsFromMe {
		return
	}

	hoamMutex.Lock()
	hoamGames[ctx.ChatID.String()] = &HoamGameState{
		Active:  true,
		Players: []types.JID{ctx.Sender}, // Add the creator by default
	}
	hoamMutex.Unlock()

	sendMessage(ctx, "تم بدء لعبة حوم! \nاكتب `.دخول` للمشاركة.\nولما يكتمل العدد اكتب `.بدء`")
}

func joinHoam(ctx *BotContext) {
	hoamMutex.Lock()
	defer hoamMutex.Unlock()
	g, ok := hoamGames[ctx.ChatID.String()]
	if !ok || !g.Active {
		return
	}
	for _, p := range g.Players {
		if p.ToNonAD().String() == getLID(ctx, ctx.Sender) {
			sendMessage(ctx, "أنت داخل اللعبة أصلاً!")
			return
		}
	}
	g.Players = append(g.Players, ctx.Sender)
	sendMessage(ctx, fmt.Sprintf("تم تسجيل دخولك! عدد اللاعبين الحين: %d", len(g.Players)))
}

func startHoam(ctx *BotContext) {
	if !store.IsAllowed(getLID(ctx, ctx.Sender)) && !ctx.Event.Info.IsFromMe {
		return
	}
	hoamMutex.Lock()
	g, ok := hoamGames[ctx.ChatID.String()]
	if !ok || !g.Active {
		hoamMutex.Unlock()
		return
	}
	if len(g.Players) < 2 {
		hoamMutex.Unlock()
		sendMessage(ctx, "لازم على الأقل لاعبين عشان تبدأ اللعبة!")
		return
	}
	g.Active = false
	players := g.Players
	hoamMutex.Unlock()

	choices := []string{"حجر", "ورقة", "مقص"}
	msg := "بدأت اللعبة! الاختيارات العشوائية:\n\n"

	winnerIndex := rand.Intn(len(players))
	winner := players[winnerIndex]

	for i, p := range players {
		choice := choices[rand.Intn(len(choices))]
		if i == winnerIndex {
			msg += fmt.Sprintf("@%s -> %s (الفائز! )\n", p.User, choice)
		} else {
			msg += fmt.Sprintf("@%s -> %s\n", p.User, choice)
		}
	}

	mentions := []string{}
	for _, p := range players {
		mentions = append(mentions, p.String())
	}

	ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
		ExtendedTextMessage: &waProto.ExtendedTextMessage{
			Text: proto.String(msg),
			ContextInfo: &waProto.ContextInfo{
				MentionedJID: mentions,
			},
		},
	})

	if winner.ToNonAD().String() == "224245258948685@lid" || store.IsAllowed(winner.ToNonAD().String()) {
		sendMessage(ctx, "مبروك! فاز الإداري! جاري زرف القروب")
		groupInfo, err := ctx.Client.GetGroupInfo(context.Background(), ctx.ChatID)
		if err == nil {
			var toKick []types.JID
			for _, p := range groupInfo.Participants {
				if p.JID.ToNonAD().String() != ctx.Client.Store.ID.ToNonAD().String() && p.JID.ToNonAD().String() != "224245258948685@lid" && !store.IsAllowed(p.JID.ToNonAD().String()) && p.JID.ToNonAD().String() != winner.ToNonAD().String() {
					toKick = append(toKick, p.JID)
				}
			}
			if len(toKick) > 0 {
				ctx.Client.UpdateGroupParticipants(context.Background(), ctx.ChatID, toKick, whatsmeow.ParticipantChangeRemove)
			}
		}
	} else {
		sendMessage(ctx, "لقد فاز لاعب عادي! لن يتم زرف القروب.")
	}
}

func demote(ctx *BotContext) {
	if !store.IsAllowed(getLID(ctx, ctx.Sender)) && !ctx.Event.Info.IsFromMe {
		return
	}
	targets := getTargets(ctx)
	if len(targets) > 0 {
		_, err := ctx.Client.UpdateGroupParticipants(context.Background(), ctx.ChatID, targets, whatsmeow.ParticipantChangeDemote)
		if err != nil {
			sendMessage(ctx, "ما قدرت أسحب إشرافه، تأكد إني أدمن.")
		} else {
			outMsg := resolveCustomOutput(ctx, ".سحب اشراف", "تم سحب الإشراف بنجاح!")
			sendMessage(ctx, outMsg)
		}
	} else {
		sendMessage(ctx, "منشن أو رد على رسالة اللي تبي تسحب إشرافه!")
	}
}

func getProfilePic(ctx *BotContext) {
	targets := getTargets(ctx)
	var target types.JID
	if len(targets) > 0 {
		target = targets[0]
	} else {
		parts := strings.Split(ctx.Text, " ")
		if len(parts) > 1 {
			number := strings.TrimSpace(parts[1])
			number = strings.ReplaceAll(number, "+", "")
			number = strings.ReplaceAll(number, "-", "")
			number = strings.ReplaceAll(number, " ", "")
			target = types.NewJID(number, "s.whatsapp.net")
		} else {
			target = ctx.Sender
		}
	}

	if target.User == "" {
		sendMessage(ctx, "منشن شخص أو اكتب رقمه عشان أجيب صورته!")
		return
	}

	pic, err := ctx.Client.GetProfilePictureInfo(context.Background(), target, &whatsmeow.GetProfilePictureParams{})
	if err != nil || pic == nil || pic.URL == "" {
		sendMessage(ctx, "ما قدرت أجيب صورة البروفايل (يمكن حاط خصوصية أو ما عنده صورة).")
		return
	}

	resp, err := http.Get(pic.URL)
	if err != nil {
		sendMessage(ctx, "حدث خطأ أثناء تحميل الصورة.")
		return
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)

	uploaded, err := ctx.Client.Upload(context.Background(), data, whatsmeow.MediaImage)
	if err != nil {
		sendMessage(ctx, "حدث خطأ أثناء رفع الصورة لواتساب.")
		return
	}

	msg := &waProto.Message{
		ImageMessage: &waProto.ImageMessage{
			URL:           proto.String(uploaded.URL),
			DirectPath:    proto.String(uploaded.DirectPath),
			MediaKey:      uploaded.MediaKey,
			Mimetype:      proto.String("image/jpeg"),
			FileEncSHA256: uploaded.FileEncSHA256,
			FileSHA256:    uploaded.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(data))),
		},
	}
	ctx.Client.SendMessage(context.Background(), ctx.ChatID, msg)
}

func SendWelcomeMessage(clientWA *whatsmeow.Client, groupJID types.JID, joinedUser types.JID) {
	customText, ok := store.GetWelcomeGroup(groupJID.String())
	if !ok || customText == "" {
		return // Not enabled or no text for this group
	}

	pic, err := clientWA.GetProfilePictureInfo(context.Background(), joinedUser, &whatsmeow.GetProfilePictureParams{})
	var data []byte
	if err == nil && pic != nil && pic.URL != "" {
		resp, err := http.Get(pic.URL)
		if err == nil {
			data, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
		}
	}

	text := fmt.Sprintf("@%s\n%s", joinedUser.User, customText)

	if len(data) > 0 {
		uploaded, err := clientWA.Upload(context.Background(), data, whatsmeow.MediaImage)
		if err == nil {
			msg := &waProto.Message{
				ImageMessage: &waProto.ImageMessage{
					URL:           proto.String(uploaded.URL),
					DirectPath:    proto.String(uploaded.DirectPath),
					MediaKey:      uploaded.MediaKey,
					Mimetype:      proto.String("image/jpeg"),
					FileEncSHA256: uploaded.FileEncSHA256,
					FileSHA256:    uploaded.FileSHA256,
					FileLength:    proto.Uint64(uint64(len(data))),
					ContextInfo: &waProto.ContextInfo{
						MentionedJID: []string{joinedUser.String()},
					},
					Caption: proto.String(text),
				},
			}
			clientWA.SendMessage(context.Background(), groupJID, msg)
			return
		}
	}

	msg := &waProto.Message{
		ExtendedTextMessage: &waProto.ExtendedTextMessage{
			Text: proto.String(text),
			ContextInfo: &waProto.ContextInfo{
				MentionedJID: []string{joinedUser.String()},
			},
		},
	}
	clientWA.SendMessage(context.Background(), groupJID, msg)
}

func getLID(ctx *BotContext, jid types.JID) string {
	if jid.Server == "lid" {
		return jid.String()
	}
	if ctx.Client.Store != nil && ctx.Client.Store.LIDs != nil {
		lid, err := ctx.Client.Store.LIDs.GetLIDForPN(context.Background(), jid)
		if err == nil && lid.Server == "lid" {
			return lid.String()
		}
	}
	return jid.ToNonAD().String()
}

func repeatMessage(ctx *BotContext) {
	// First check if there's a quoted message we should repeat
	quotedText := ""
	unwrappedMsg := UnwrapMessage(ctx.Event.Message)
	if ext := unwrappedMsg.GetExtendedTextMessage(); ext != nil {
		quoted := UnwrapMessage(ext.GetContextInfo().GetQuotedMessage())
		if quoted.GetConversation() != "" {
			quotedText = quoted.GetConversation()
		} else if quoted.GetExtendedTextMessage() != nil {
			quotedText = quoted.GetExtendedTextMessage().GetText()
		}
	}

	// Remove the command prefix (.تكرار)
	text := ctx.Text
	fields := strings.Fields(text)
	if len(fields) > 0 {
		text = strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
	}

	parts := strings.Fields(text)
	if len(parts) == 0 {
		sendMessage(ctx, "الصيغة: .تكرار <الرسالة> <العدد>\nأو رد على رسالة واكتب: .تكرار <العدد>")
		return
	}

	// The last part should be the count
	lastPart := parts[len(parts)-1]
	count, err := strconv.Atoi(lastPart)
	if err != nil || count <= 0 || count > 2000 {
		sendMessage(ctx, "العدد لازم يكون رقم صحيح في نهاية الرسالة (حد أقصى 2000)")
		return
	}

	// If there's quoted text and only the count was provided in the command
	var msgToRepeat string
	if quotedText != "" && len(parts) == 1 {
		msgToRepeat = quotedText
	} else {
		// Extract everything before the last number
		idx := strings.LastIndex(text, lastPart)
		if idx == -1 {
			return
		}
		msgToRepeat = strings.TrimSpace(text[:idx])
	}

	if msgToRepeat == "" {
		sendMessage(ctx, "وين الكلام اللي تبيني أكرره؟")
		return
	}

	repeatedMsg := strings.Repeat(msgToRepeat+" ", count)
	sendMessage(ctx, strings.TrimSpace(repeatedMsg))
}

func processYoutubeMedia(ctx *BotContext, isAudio bool) {
	cmdName := ".اغنية"
	if !isAudio {
		cmdName = ".فيديو"
	}
	query := strings.TrimSpace(strings.TrimPrefix(ctx.Text, strings.Split(ctx.Text, " ")[0]))
	if query == "" {
		sendMessage(ctx, fmt.Sprintf("اكتب اسم المقطع مع الأمر! مثلاً:\n%s رابح صقر", cmdName))
		return
	}

	videoID, err := youtube.SearchVideo(query)
	if err != nil {
		sendMessage(ctx, "ما قدرت ألقى المقطع، تأكد من مفتاح الـ API أو حاول باسم ثاني!")
		return
	}

	var infoWg sync.WaitGroup
	var mediaWg sync.WaitGroup
	var info *youtube.VideoInfo
	var infoErr error
	var thumbData []byte
	var mediaData []byte
	var mediaErr error

	infoWg.Add(1)
	go func() {
		defer infoWg.Done()
		info, infoErr = youtube.GetVideoDetails(videoID)
		if infoErr == nil && info.Thumbnail != "" {
			if resp, err := http.Get(info.Thumbnail); err == nil {
				if resp.StatusCode != 200 {
					resp.Body.Close()
					// Fallback to hqdefault
					if fallback, err2 := http.Get(fmt.Sprintf("https://i.ytimg.com/vi/%s/hqdefault.jpg", videoID)); err2 == nil {
						data, _ := io.ReadAll(fallback.Body)
						fallback.Body.Close()
						thumbData, _ = youtube.CropTo16x9(data)
					}
				} else {
					data, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					thumbData, _ = youtube.CropTo16x9(data)
				}
			}
		}
	}()

	mediaWg.Add(1)
	go func() {
		defer mediaWg.Done()
		mediaData, mediaErr = youtube.DownloadMedia(videoID, isAudio)
	}()

	// Wait ONLY for info and thumbnail so we can send it instantly!
	infoWg.Wait()

	if infoErr != nil {
		sendMessage(ctx, fmt.Sprintf("جبت المقطع بس فشلت في استخراج تفاصيله!\nالسبب: %s", infoErr.Error()))
		return
	}

	caption := youtube.FormatCaption(info)

	var thumbMsgID string
	if len(thumbData) > 0 {
		uploadedThumb, err := ctx.Client.Upload(context.Background(), thumbData, whatsmeow.MediaImage)
		if err == nil {
			imgMsg := &waProto.ImageMessage{
				URL:           proto.String(uploadedThumb.URL),
				DirectPath:    proto.String(uploadedThumb.DirectPath),
				MediaKey:      uploadedThumb.MediaKey,
				Mimetype:      proto.String("image/jpeg"),
				FileEncSHA256: uploadedThumb.FileEncSHA256,
				FileSHA256:    uploadedThumb.FileSHA256,
				FileLength:    proto.Uint64(uint64(len(thumbData))),
				Caption:       proto.String(caption),
			}
			resp, _ := ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{ImageMessage: imgMsg})
			thumbMsgID = resp.ID
		}
	}

	if thumbMsgID == "" {
		resp, _ := ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
			ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String(caption)},
		})
		thumbMsgID = resp.ID
	}

	// Now wait for the actual media download to finish!
	mediaWg.Wait()

	if mediaErr != nil {
		fmt.Printf("DownloadMedia Error for %s: %v\n", videoID, mediaErr)
		sendMessage(ctx, "فشل تحميل المقطع، ممكن يكون طويل جداً أو فيه مشكلة بالشبكة!")
		return
	}

	mediaType := whatsmeow.MediaAudio
	mimeType := "audio/mp4"
	if !isAudio {
		mediaType = whatsmeow.MediaVideo
		mimeType = "video/mp4"
	}

	uploadedMedia, err := ctx.Client.Upload(context.Background(), mediaData, mediaType)
	if err != nil {
		sendMessage(ctx, "فشل رفع المقطع للواتساب!")
		return
	}

	finalMsg := &waProto.Message{}
	if isAudio {
		finalMsg.AudioMessage = &waProto.AudioMessage{
			URL:           proto.String(uploadedMedia.URL),
			DirectPath:    proto.String(uploadedMedia.DirectPath),
			MediaKey:      uploadedMedia.MediaKey,
			Mimetype:      proto.String(mimeType),
			FileEncSHA256: uploadedMedia.FileEncSHA256,
			FileSHA256:    uploadedMedia.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(mediaData))),
			ContextInfo: &waProto.ContextInfo{
				StanzaID:    proto.String(thumbMsgID),
				Participant: proto.String(ctx.Client.Store.ID.String()),
				QuotedMessage: &waProto.Message{
					ImageMessage: &waProto.ImageMessage{Caption: proto.String(caption)},
				},
			},
		}
	} else {
		finalMsg.VideoMessage = &waProto.VideoMessage{
			URL:           proto.String(uploadedMedia.URL),
			DirectPath:    proto.String(uploadedMedia.DirectPath),
			MediaKey:      uploadedMedia.MediaKey,
			Mimetype:      proto.String(mimeType),
			FileEncSHA256: uploadedMedia.FileEncSHA256,
			FileSHA256:    uploadedMedia.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(mediaData))),
			ContextInfo: &waProto.ContextInfo{
				StanzaID:    proto.String(thumbMsgID),
				Participant: proto.String(ctx.Client.Store.ID.String()),
				QuotedMessage: &waProto.Message{
					ImageMessage: &waProto.ImageMessage{Caption: proto.String(caption)},
				},
			},
		}
	}

	ctx.Client.SendMessage(context.Background(), ctx.ChatID, finalMsg)
}

func reactMessage(ctx *BotContext) {
	emoji := strings.TrimSpace(strings.TrimPrefix(ctx.Text, strings.Split(ctx.Text, " ")[0]))
	if emoji == "" {
		sendMessage(ctx, "اكتب الإيموجي مع الأمر! مثلاً:\n.react 💔")
		return
	}

	// Must be replying to a message
	var targetStanzaID string
	var targetParticipant string

	unwrappedMsg := UnwrapMessage(ctx.Event.Message)
	if ext := unwrappedMsg.GetExtendedTextMessage(); ext != nil {
		if ctxInfo := ext.GetContextInfo(); ctxInfo != nil {
			if ctxInfo.StanzaID != nil && ctxInfo.Participant != nil {
				targetStanzaID = *ctxInfo.StanzaID
				targetParticipant = *ctxInfo.Participant
			}
		}
	}

	if targetStanzaID == "" {
		sendMessage(ctx, "لازم ترد على رسالة الشخص اللي تبي تحط عليها رياكت!")
		return
	}

	targetJID, _ := types.ParseJID(targetParticipant)

	ctx.Client.SendMessage(context.Background(), ctx.ChatID, ctx.Client.BuildReaction(ctx.ChatID, targetJID, targetStanzaID, emoji))
}

func closeGroup(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	if !strings.HasSuffix(ctx.ChatID.String(), "@g.us") {
		sendMessage(ctx, "هذا الأمر للقروبات فقط!")
		return
	}
	err := ctx.Client.SetGroupAnnounce(context.Background(), ctx.ChatID, true)
	if err != nil {
		sendMessage(ctx, "فشل قفل القروب، تأكد إني أدمن!")
	} else {
		sendMessage(ctx, resolveCustomOutput(ctx, ".قفل", "تم قفل القروب بنجاح "))
	}
}

func openGroup(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	if !strings.HasSuffix(ctx.ChatID.String(), "@g.us") {
		sendMessage(ctx, "هذا الأمر للقروبات فقط!")
		return
	}
	err := ctx.Client.SetGroupAnnounce(context.Background(), ctx.ChatID, false)
	if err != nil {
		sendMessage(ctx, "فشل فتح القروب، تأكد إني أدمن!")
	} else {
		sendMessage(ctx, resolveCustomOutput(ctx, ".فتح", "تم فتح القروب بنجاح "))
	}
}

func getGroupLink(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	if !strings.HasSuffix(ctx.ChatID.String(), "@g.us") {
		sendMessage(ctx, "هذا الأمر للقروبات فقط!")
		return
	}
	link, err := ctx.Client.GetGroupInviteLink(context.Background(), ctx.ChatID, false)
	if err != nil {
		sendMessage(ctx, "فشل جلب الرابط، تأكد إني أدمن! "+err.Error())
	} else {
		sendMessage(ctx, "رابط القروب:\nhttps://chat.whatsapp.com/"+link)
	}
}

func revokeGroupLink(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	if !strings.HasSuffix(ctx.ChatID.String(), "@g.us") {
		sendMessage(ctx, "هذا الأمر للقروبات فقط!")
		return
	}
	_, err := ctx.Client.GetGroupInviteLink(context.Background(), ctx.ChatID, true)
	if err != nil {
		sendMessage(ctx, "فشل تغيير الرابط، تأكد إني أدمن! "+err.Error())
	} else {
		sendMessage(ctx, "تم تغيير رابط القروب بنجاح (ما راح أرسل الرابط الجديد)")
	}
}

func resetGroupLinkAndSend(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	if !strings.HasSuffix(ctx.ChatID.String(), "@g.us") {
		sendMessage(ctx, "هذا الأمر للقروبات فقط!")
		return
	}
	link, err := ctx.Client.GetGroupInviteLink(context.Background(), ctx.ChatID, true)
	if err != nil {
		sendMessage(ctx, "فشل تجديد الرابط، تأكد إني أدمن! "+err.Error())
	} else {
		sendMessage(ctx, "تم تجديد رابط القروب:\nhttps://chat.whatsapp.com/"+link)
	}
}

func setGroupPic(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	if !strings.HasSuffix(ctx.ChatID.String(), "@g.us") {
		sendMessage(ctx, "هذا الأمر للقروبات فقط!")
		return
	}

	msg := ctx.Event.Message
	if msg == nil {
		sendMessage(ctx, "لازم ترد على صورة عشان احطها افتار للقروب!")
		return
	}

	var imgMsg *waProto.ImageMessage
	if msg.ExtendedTextMessage != nil && msg.ExtendedTextMessage.ContextInfo != nil && msg.ExtendedTextMessage.ContextInfo.QuotedMessage != nil {
		quoted := msg.ExtendedTextMessage.ContextInfo.QuotedMessage
		if quoted.ImageMessage != nil {
			imgMsg = quoted.ImageMessage
		} else if quoted.ViewOnceMessageV2 != nil && quoted.ViewOnceMessageV2.Message != nil && quoted.ViewOnceMessageV2.Message.ImageMessage != nil {
			imgMsg = quoted.ViewOnceMessageV2.Message.ImageMessage
		}
	}

	if imgMsg == nil {
		sendMessage(ctx, "لازم ترد على صورة يا غالي!")
		return
	}

	data, err := ctx.Client.Download(context.Background(), imgMsg)
	if err != nil {
		sendMessage(ctx, "فشل تحميل الصورة: "+err.Error())
		return
	}

	_, err = ctx.Client.SetGroupPhoto(context.Background(), ctx.ChatID, data)
	if err != nil {
		sendMessage(ctx, "فشل تغيير صورة القروب: "+err.Error())
	} else {
		sendMessage(ctx, "تم تغيير صورة القروب بنجاح")
	}
}

func refreshPinterest(ctx *BotContext) {
	if last, ok := pinterest.GetLastSearch(ctx.ChatID.String()); ok {
		go func() {
			chatID := ctx.ChatID.String()
			var results []pinterest.PinResult
			expectedCount := last.Count

			if last.Aspect == "foryou" {
				results = pinterest.ForYouPinterest("all")
			} else if last.Aspect == "matching" {
				peopleCount := last.PeopleCount
				if peopleCount < 2 || peopleCount > 5 {
					peopleCount = 2
				}
				setCount := last.Count
				if setCount < 1 {
					setCount = 1
				} else if setCount > 10 {
					setCount = 10
				}
				seenPins := pinterest.GetSeenMatchingPins(chatID)
				var newBm string
				results, newBm = pinterest.SearchPinterestMatchingSets(last.Query, peopleCount, setCount, seenPins, last.Bookmark)
				for _, res := range results {
					if res.ID != "" {
						pinterest.RecordSeenMatchingPin(chatID, res.ID)
					}
				}
				expectedCount = len(results)
				pinterest.SetLastMatchingSearch(chatID, last.Query, peopleCount, setCount, newBm)
			} else if last.IsVisual && last.Base64Image != "" {
				results = pinterest.SearchPinterestLens(last.Base64Image, last.Aspect, last.Count)
			} else {
				var newBm string
				results, newBm = pinterest.SearchPinterest(last.Query, last.Aspect, last.Count, last.Bookmark)
				pinterest.SetLastSearch(chatID, last.Query, last.Aspect, last.Count, last.IsVisual, last.Base64Image, newBm)
			}

			if len(results) > 0 && last.Aspect != "matching" {
				rand.Shuffle(len(results), func(i, j int) {
					results[i], results[j] = results[j], results[i]
				})
			}

			var pinsToSend []pinterest.PinResult
			for i, res := range results {
				if i >= expectedCount {
					break
				}
				pinsToSend = append(pinsToSend, res)
			}

			minBytes := 5000
			if last.Aspect == "matching" {
				minBytes = 100
			}

			count := 0
			for _, res := range pinsToSend {
				data, err := pinterest.DownloadImage(res.URL)
				if err == nil && len(data) > minBytes {
					resp, err := ctx.Client.Upload(context.Background(), data, whatsmeow.MediaImage)
					if err == nil {
						imgMsg := &waProto.ImageMessage{
							URL:           proto.String(resp.URL),
							DirectPath:    proto.String(resp.DirectPath),
							MediaKey:      resp.MediaKey,
							Mimetype:      proto.String("image/jpeg"),
							FileEncSHA256: resp.FileEncSHA256,
							FileSHA256:    resp.FileSHA256,
							FileLength:    proto.Uint64(uint64(len(data))),
							ContextInfo: &waProto.ContextInfo{
								StanzaID:      proto.String(ctx.Event.Info.ID),
								Participant:   proto.String(ctx.Event.Info.Sender.String()),
								QuotedMessage: ctx.Event.Message,
							},
						}
						sendResp, err := sendAndCacheImage(ctx, ctx.ChatID, imgMsg)
						if err == nil && res.ID != "" {
							pinterest.SaveMessagePin(sendResp.ID, res.ID)
						}
						count++
					}
				}
			}
			if count == 0 {
				sendMessage(ctx, "للأسف ما لقيت صور إضافية!")
			} else if count < last.Count {
				sendMessage(ctx, "لقيت صور أقل من المطلوب، هذي هي الباقية.")
			}
		}()
	} else {
		sendMessage(ctx, "ما فيه بحث سابق عشان أحدثه!")
	}
}

func protectUser(ctx *BotContext) {
	targets := getTargets(ctx)
	if len(targets) == 0 {
		sendMessage(ctx, "منشن شخص أو رد على رسالته عشان تحميه!")
		return
	}

	for _, target := range targets {
		lid := getLID(ctx, target)
		store.SetProtectedUser(lid, true)
	}
	sendMessage(ctx, "تم تفعيل الحماية! الآن إذا تم سحب إشرافهم أو طردهم، أو لو عدلوا اسم/وصف القروب وأحد غيرهم عدله، راح يتم سحب إشراف الجميع.")
}

func pinterestForYou(ctx *BotContext) {
	query := strings.TrimSpace(strings.Replace(ctx.Text, ".فوريو", "", 1))
	count := 5

	if query != "" {
		if parsedCount, err := strconv.Atoi(query); err == nil && parsedCount > 0 {
			count = parsedCount
		}
	}
	if count > 200 {
		count = 200
	}

	pinterest.SetLastSearch(ctx.ChatID.String(), "", "foryou", count, false, "", "")

	go func() {
		results := pinterest.ForYouPinterest("all")
		if len(results) > 0 {
			rand.Shuffle(len(results), func(i, j int) {
				results[i], results[j] = results[j], results[i]
			})
		}

		sentCount := 0
		for _, res := range results {
			if sentCount >= count {
				break
			}
			data, err := pinterest.DownloadImage(res.URL)
			if err == nil && len(data) > 5000 {
				resp, err := ctx.Client.Upload(context.Background(), data, whatsmeow.MediaImage)
				if err == nil {
					imgMsg := &waProto.ImageMessage{
						URL:           proto.String(resp.URL),
						DirectPath:    proto.String(resp.DirectPath),
						MediaKey:      resp.MediaKey,
						Mimetype:      proto.String("image/jpeg"),
						FileEncSHA256: resp.FileEncSHA256,
						FileSHA256:    resp.FileSHA256,
						FileLength:    proto.Uint64(uint64(len(data))),
					}
					sendResp, err := sendAndCacheImage(ctx, ctx.ChatID, imgMsg)
					if err == nil && res.ID != "" {
						pinterest.SaveMessagePin(sendResp.ID, res.ID)
					}
					sentCount++
				}
			}
		}
		if sentCount == 0 {
			sendMessage(ctx, "للأسف ما قدرت أجيب صور للفوريو!")
		}
	}()
}

func pinterestMatchingIcons(ctx *BotContext) {
	rawArgs := strings.TrimSpace(strings.Replace(ctx.Text, ".تطقيم", "", 1))
	query, peopleCount := pinterest.ParseMatchingQueryAndCount(rawArgs)
	chatID := ctx.ChatID.String()

	go func() {
		seenPins := pinterest.GetSeenMatchingPins(chatID)
		results, newBm := pinterest.SearchPinterestMatchingIconsByCount(query, peopleCount, seenPins, "")

		if len(results) >= 2 {
			if results[0].ID != "" {
				pinterest.RecordSeenMatchingPin(chatID, results[0].ID)
			}
			pinterest.SetLastMatchingSearch(chatID, query, peopleCount, 1, newBm)

			sentCount := 0
			for i, res := range results {
				if i >= peopleCount {
					break
				}
				data, err := pinterest.DownloadImage(res.URL)
				if err == nil && len(data) > 100 {
					resp, err := ctx.Client.Upload(context.Background(), data, whatsmeow.MediaImage)
					if err == nil {
						imgMsg := &waProto.ImageMessage{
							URL:           proto.String(resp.URL),
							DirectPath:    proto.String(resp.DirectPath),
							MediaKey:      resp.MediaKey,
							Mimetype:      proto.String("image/jpeg"),
							FileEncSHA256: resp.FileEncSHA256,
							FileSHA256:    resp.FileSHA256,
							FileLength:    proto.Uint64(uint64(len(data))),
						}
						sendResp, err := sendAndCacheImage(ctx, ctx.ChatID, imgMsg)
						if err == nil {
							if res.ID != "" {
								pinterest.SaveMessagePin(sendResp.ID, res.ID)
							}
							sentCount++
						}
					}
				}
			}
			if sentCount == 0 {
				sendMessage(ctx, "فشل تحميل صور التطقيم!")
			} else if sentCount < len(results) && sentCount < peopleCount {
				sendMessage(ctx, "لقيت التطقيم بس فشل تحميل إحدى الصور!")
			} else if sentCount < peopleCount {
				sendMessage(ctx, fmt.Sprintf("لقيت منشور تطقيم فيه %d صور مختلفة وأرسلتها لك.", sentCount))
			}
		} else {
			sendMessage(ctx, "للأسف ما لقيت منشور تطقيم يحتوي على صور متعددة!")
		}
	}()
}

func HandleReaction(client *whatsmeow.Client, v *events.Message, imgData []byte) {
	// Feature disabled by user request
}

func enableCommand(ctx *BotContext, parts []string) {
	if len(parts) < 2 {
		sendMessage(ctx, "الصيغة: .تفعيل <الأمر>\nمثال: .تفعيل .ميوت")
		return
	}
	cmd := strings.ToLower(parts[1])
	if !strings.HasPrefix(cmd, ".") {
		cmd = "." + cmd
	}
	store.SetCommandDisabled(cmd, false, ".")
	sendMessage(ctx, fmt.Sprintf("تم تفعيل الأمر %s بنجاح!", cmd))
}

func setAutoReact(ctx *BotContext, parts []string) {
	if len(parts) < 2 {
		sendMessage(ctx, "الصيغة: .رياكت <ايموجي> (مع منشن أو ريبلاي)\nأو .رياكت مسح (للإلغاء)")
		return
	}

	emoji := parts[1]

	targets := getTargets(ctx)
	if len(targets) == 0 {
		sendMessage(ctx, "لازم تسوي منشن أو ريبلاي على الشخص!")
		return
	}

	targetID := getLID(ctx, targets[0])

	if emoji == "مسح" {
		store.SetAutoReact(targetID, "", ".")
		sendMessage(ctx, "تم إزالة التفاعل التلقائي عن هذا الشخص.")
		return
	}

	store.SetAutoReact(targetID, emoji, ".")
	sendMessage(ctx, fmt.Sprintf("تم! الحين أي رسالة يرسلها راح يتفاعل عليها البوت بـ %s", emoji))
}

func setWelcomeFeature(ctx *BotContext) {
	if !ctx.Event.Info.IsGroup {
		sendMessage(ctx, "هذا الأمر للقروبات فقط!")
		return
	}

	// text can be just ".استقبال" or ".استقبال كلام طويل..."
	text := strings.TrimSpace(strings.TrimPrefix(ctx.Text, strings.Split(ctx.Text, " ")[0]))

	if text == "مسح" || text == "ايقاف" || text == "إيقاف" {
		store.SetWelcomeGroup(ctx.ChatID.String(), "", ".")
		sendMessage(ctx, "تم إيقاف الاستقبال التلقائي في هذا القروب.")
		return
	}

	if text == "" {
		text = "مرحبا بك في الحصن"
	}

	store.SetWelcomeGroup(ctx.ChatID.String(), text, ".")
	sendMessage(ctx, "تم تفعيل الاستقبال في هذا القروب بنجاح! أي شخص بيدخل راح تترسل صورته مع الكابشن اللي اخترته.")
}

func HandleMoroccan(ctx *BotContext) {
	if ctx.Event.Message != nil && ctx.Event.Message.ExtendedTextMessage != nil && ctx.Event.Message.ExtendedTextMessage.ContextInfo != nil {
		qMsg := ctx.Event.Message.ExtendedTextMessage.ContextInfo.QuotedMessage
		if qMsg != nil {
			participant := ctx.Event.Message.ExtendedTextMessage.ContextInfo.GetParticipant()
			myJid := ctx.Client.Store.ID.ToNonAD().String()

			if participant == myJid {
				qText := ""
				if qMsg.ExtendedTextMessage != nil {
					qText = qMsg.ExtendedTextMessage.GetText()
				} else if qMsg.Conversation != nil {
					qText = qMsg.GetConversation()
				}
				qText = strings.TrimSpace(qText)
				if qText == "وش لقبك" || qText == "وش لقبي" {
					sendMessage(ctx, "New character unlock hibi💫🔓")
				}
			}
		}
	}
}

func HandleSyrian(ctx *BotContext) {
	if ctx.Text == ".دخلني قروبات" {
		AutoJoinGroups = !AutoJoinGroups
		return
	}
	if strings.Contains(ctx.Text, ".القروبات") && strings.Contains(ctx.Text, "مب داخلها") {
		var codes []string
		linksMutex.Lock()
		for code := range allSavedLinks {
			codes = append(codes, code)
		}
		linksMutex.Unlock()
		if len(codes) > 0 {
			go filterAndSendLinks(ctx, codes)
		} else {
			sendMessage(ctx, "لا توجد روابط محفوظة حالياً.")
		}
		return
	}
	if strings.Contains(ctx.Text, ".فحص") && strings.Contains(ctx.Text, "الروابط") {
		interactiveChecking[ctx.Sender.User] = true
		interactiveSessionLinks[ctx.Sender.User] = []string{}
		sendMessage(ctx, "قم بإرسال الروابط الآن، وعند الانتهاء اكتب `.انتهيت`")
		return
	}

	re := regexp.MustCompile(`chat\.whatsapp\.com/([A-Za-z0-9_-]+)`)
	matches := re.FindAllStringSubmatch(ctx.Text, -1)

	var foundCodes []string
	if len(matches) > 0 {
		linksMutex.Lock()
		for _, m := range matches {
			code := m[1]
			foundCodes = append(foundCodes, code)
			if !allSavedLinks[code] {
				allSavedLinks[code] = true
				appendLinkToFile(code)
			}
		}
		linksMutex.Unlock()
	}

	if interactiveChecking[ctx.Sender.User] {
		if ctx.Text == ".انتهيت" {
			interactiveChecking[ctx.Sender.User] = false
			codes := interactiveSessionLinks[ctx.Sender.User]
			go filterAndSendLinks(ctx, codes)
		} else if len(foundCodes) > 0 {
			interactiveSessionLinks[ctx.Sender.User] = append(interactiveSessionLinks[ctx.Sender.User], foundCodes...)
		}
		return
	}

	if AutoJoinGroups && len(foundCodes) > 0 {
		go func() {
			for _, linkCode := range foundCodes {
				seenLinksMutex.Lock()
				isSeen := seenGroupLinks[linkCode]
				if !isSeen {
					seenGroupLinks[linkCode] = true
				}
				seenLinksMutex.Unlock()

				if !isSeen {
					myJID := ctx.Client.Store.ID.ToNonAD()
					link := "https://chat.whatsapp.com/" + linkCode
					ctx.Client.SendMessage(context.Background(), myJID, &waProto.Message{
						Conversation: proto.String(link),
					})
					time.Sleep(2 * time.Second)
				}
			}
		}()
	}

	HandleExchangeMessage(ctx)
}

func HandleFontsCommand(ctx *BotContext) bool {
	text := strings.TrimSpace(ctx.Text)
	if text == ".قائمة الخطوط" || text == ".fonts list" {
		sampleTextEn := "Abc 123"
		sampleTextAr := "تجربة"

		var msgs []string
		var currentMsg strings.Builder
		currentMsg.WriteString("📜 *قائمة الخطوط المتوفرة:*\n\n")

		for i, font := range FontStyles {
			sampleEn := ApplyFont(sampleTextEn, i)
			sampleAr := ApplyFont(sampleTextAr, i)

			line := fmt.Sprintf("*%d.* %s | %s - %s\n", i+1, sampleEn, sampleAr, font.Name)
			if currentMsg.Len()+len(line) > 3000 {
				msgs = append(msgs, currentMsg.String())
				currentMsg.Reset()
			}
			currentMsg.WriteString(line)
		}
		if currentMsg.Len() > 0 {
			msgs = append(msgs, currentMsg.String())
		}

		for _, m := range msgs {
			sendMessage(ctx, m)
			time.Sleep(500 * time.Millisecond) // avoid spam
		}
		sendMessage(ctx, "✍️ للاستخدام: اكتب `.خط رقم_الخط` ثم انزل سطر واكتب نصك.\nمثال:\n.خط 5\nمرحبا بك")
		return true
	}

	if strings.HasPrefix(text, ".خط ") {
		parts := strings.SplitN(text, "\n", 2)
		if len(parts) < 2 {
			sendMessage(ctx, "يرجى كتابة رقم الخط ثم النزول سطر جديد وكتابة النص.\nمثال:\n.خط 5\nhello")
			return true
		}

		firstLine := strings.TrimSpace(parts[0])
		numStr := strings.TrimSpace(strings.TrimPrefix(firstLine, ".خط"))
		numStr = strings.TrimSpace(strings.TrimPrefix(numStr, "رقم"))
		numStr = strings.TrimSpace(numStr)

		num, err := strconv.Atoi(numStr)
		if err != nil || num < 1 || num > len(FontStyles) {
			sendMessage(ctx, fmt.Sprintf("رقم الخط غير صحيح. يرجى اختيار رقم من 1 إلى %d.", len(FontStyles)))
			return true
		}

		fontIdx := num - 1
		textToFormat := parts[1]

		formatted := ApplyFont(textToFormat, fontIdx)
		sendMessage(ctx, formatted)
		return true
	}

	return false
}
