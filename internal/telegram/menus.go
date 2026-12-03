package telegram

import (
	"fmt"
	"html"
	"strconv"

	"whatsapp-bot/internal/commands"
)

func mainMenuText() string {
	return `<b>[ BAYMAX // CORE SYSTEM ]</b>
━━━━━━━━━━━━━━━━━━━━━━
مرحباً بك في نسخة تليجرام الاحترافية.
اختر القسم من الأزرار بالأسفل لتصفح الأوامر، أو استخدم الأوامر مباشرة:

<b>[ 01 ]</b> الميديا والتحميل
<b>[ 02 ]</b> بينتريست والتطقيم
<b>[ 03 ]</b> القرآن والتفسير والأنمي
<b>[ 04 ]</b> الصوتيات والصور والروابط
<b>[ 05 ]</b> الأدوات العامة والمعلومات
━━━━━━━━━━━━━━━━━━━━━━
<i>ملاحظة: يدعم البوت الوضع المدمج (Inline) في أي محادثة بكتابة اسم البوت متبوعاً بكلمة البحث.</i>`
}

func mainMenuKeyboard() *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "[ 01 ] الميديا والتحميل", CallbackData: "menu:cat:1"},
				{Text: "[ 02 ] بينتريست والتطقيم", CallbackData: "menu:cat:2"},
			},
			{
				{Text: "[ 03 ] القرآن والأنمي", CallbackData: "menu:cat:3"},
				{Text: "[ 04 ] الصور والصوت والروابط", CallbackData: "menu:cat:4"},
			},
			{
				{Text: "[ 05 ] الأدوات العامة", CallbackData: "menu:cat:5"},
				{Text: "تصفح القرآن (30 جزء)", CallbackData: "menu:quran:1"},
			},
		},
	}
}

func backToMenuKeyboard() *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{{Text: "رجوع للقائمة الرئيسية", CallbackData: "menu:home"}},
		},
	}
}

func categoryMenuText(cat string) string {
	switch cat {
	case "1":
		return `<b>[ 01 ] الميديا والتحميل</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>/dl</code> [رابط أو اسم] — تحميل فيديو (يوتيوب / تيك توك / انستا)
• <code>/song</code> [اسم أو رابط] — تحميل مقطع صوتي MP3
• <code>/lyrics</code> [اسم الأغنية] — كلمات الأغنية مع الغلاف
• <code>/shazam</code> — معرفة اسم الأغنية (بالرد على صوت أو فيديو)
• <code>/mp3</code> — تحويل فيديو إلى MP3 (بالرد)
• <code>/mutevid</code> — كتم صوت الفيديو (بالرد)
• <code>/karaoke</code> / <code>/acapella</code> — عزل اللحن أو صوت المغني (بالرد)
━━━━━━━━━━━━━━━━━━━━━━
<i>أوامر مختصرة: .تحميل / .اغنية / .ليركس / .اسم الاغنية / .mp3 / .كاريوكي / .اكابيلا</i>`
	case "2":
		return `<b>[ 02 ] بينتريست والتطقيم</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>/pin</code> [بحث] [العدد] — بحث تفاعلي بالأزرار (Icons / Banner / Wallpaper / Matching / GIF / Video)
• <code>/match</code> [بحث] [2-5] — تطقيمات مجمعة في ألبوم واحد
• <code>/foryou</code> — مقترحات صور عشوائية
━━━━━━━━━━━━━━━━━━━━━━
<i>مثال: <code>/pin anime 4</code> ثم اختر Matching ثم اختر عدد الأشخاص (2-5).</i>`
	case "3":
		return `<b>[ 03 ] القرآن والتفسير والأنمي</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>/quran</code> — تصفح الـ 30 جزء والسور وتحميل PDF بالأزرار
• <code>/surah</code> [اسم السورة] — تحميل السورة PDF مباشرة
• <code>/tafsir</code> [السورة] [الآية] — التفسير الميسر لآية أو سورة
• <code>/asma</code> — أسماء الله الحسنى ومعانيها
• <code>/seerah</code> [حدث] — السيرة النبوية والغزوات
• <code>/whoanime</code> — معرفة الأنمي والحلقة والدقيقة (بالرد على صورة)
• <code>/whomanga</code> — معرفة المانجا من لقطة (بالرد على صورة)
━━━━━━━━━━━━━━━━━━━━━━
<i>أوامر مختصرة: .قران / .سورة / .تفسير / .اسماء الله / .سيرة / .اسم انمي / .اسم مانجا</i>`
	case "4":
		return `<b>[ 04 ] الصوتيات والصور والروابط</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>/tts</code> [نص] — تحويل النص إلى رسالة صوتية
• <code>/stt</code> — تفريغ الصوت أو الفيديو إلى نص (بالرد)
• <code>/tr</code> [لغة] [نص] — ترجمة فورية (مثال: <code>/tr en مرحبا</code>)
• <code>/sticker</code> — تحويل صورة إلى ملصق تليجرام
• <code>/pixel</code> [دقة] — تحويل الصورة إلى Pixel Art (بالرد)
• <code>/sketch</code> — تحويل الصورة إلى رسم بالقلم الرصاص (بالرد)
• <code>/pdf</code> — تحويل صورة إلى PDF (بالرد)
• <code>/qr</code> [نص] / <code>/unqr</code> — إنشاء وقراءة QR
• <code>/short</code> [رابط] — اختصار رابط طويل
• <code>/unshort</code> [رابط] — كشف الوجهة الحقيقية للرابط
• <code>/check</code> [رابط] — فحص أمان الرابط والتحويلات
━━━━━━━━━━━━━━━━━━━━━━`
	case "5":
		return `<b>[ 05 ] الأدوات العامة والمعلومات</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>/wiki</code> [موضوع] — ملخص ويكيبيديا مع الصورة والرابط
• <code>/weather</code> [مدينة] — حالة الطقس بالتفصيل
• <code>/prayer</code> [مدينة] — مواقيت الصلاة لليوم
• <code>/time</code> [مدينة] — الوقت الحالي والتاريخ
• <code>/fonts</code> / <code>/font</code> [رقم] [نص] — زخرفة النصوص الإنجليزية
• <code>/tempmail</code> — إنشاء بريد إلكتروني مؤقت
━━━━━━━━━━━━━━━━━━━━━━
<i>أوامر مختصرة: .ويكيبيديا / .طقس / .مواعيد صلاة / .توقيت / .ايميل / .خط</i>`
	default:
		return mainMenuText()
	}
}

func pinTypeKeyboard(sessionID string) *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "Icons", CallbackData: "pin:cat:" + sessionID + ":icon"},
				{Text: "Banner", CallbackData: "pin:cat:" + sessionID + ":banner"},
				{Text: "Wallpaper", CallbackData: "pin:cat:" + sessionID + ":wallpaper"},
			},
			{
				{Text: "Matching (تطقيم)", CallbackData: "pin:askmatch:" + sessionID},
				{Text: "GIF", CallbackData: "pin:cat:" + sessionID + ":gif"},
				{Text: "Video", CallbackData: "pin:cat:" + sessionID + ":video"},
			},
		},
	}
}

func pinMatchPeopleKeyboard(sessionID string) *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "2 أشخاص", CallbackData: "pin:match:" + sessionID + ":2"},
				{Text: "3 أشخاص", CallbackData: "pin:match:" + sessionID + ":3"},
			},
			{
				{Text: "4 أشخاص", CallbackData: "pin:match:" + sessionID + ":4"},
				{Text: "5 أشخاص", CallbackData: "pin:match:" + sessionID + ":5"},
			},
			{
				{Text: "رجوع للأنواع", CallbackData: "pin:back:" + sessionID},
			},
		},
	}
}

func quranJuzKeyboard(page int) *InlineKeyboardMarkup {
	start := 1
	end := 15
	if page == 2 {
		start = 16
		end = 30
	}
	var rows [][]InlineKeyboardButton
	var row []InlineKeyboardButton
	for j := start; j <= end; j++ {
		row = append(row, InlineKeyboardButton{
			Text:         fmt.Sprintf("الجزء %d", j),
			CallbackData: fmt.Sprintf("quran:juz:%d", j),
		})
		if len(row) == 3 {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	nav := []InlineKeyboardButton{}
	if page == 1 {
		nav = append(nav, InlineKeyboardButton{Text: "الأجزاء 16 - 30", CallbackData: "menu:quran:2"})
	} else {
		nav = append(nav, InlineKeyboardButton{Text: "الأجزاء 1 - 15", CallbackData: "menu:quran:1"})
	}
	nav = append(nav, InlineKeyboardButton{Text: "القائمة الرئيسية", CallbackData: "menu:home"})
	rows = append(rows, nav)
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

func quranSurahsKeyboard(juz int, surahs []commands.QuranSurahItem) *InlineKeyboardMarkup {
	var rows [][]InlineKeyboardButton
	rows = append(rows, []InlineKeyboardButton{
		{Text: fmt.Sprintf("تحميل الجزء %d كاملاً (PDF)", juz), CallbackData: "quran:juzpdf:" + strconv.Itoa(juz)},
	})
	var row []InlineKeyboardButton
	for _, s := range surahs {
		row = append(row, InlineKeyboardButton{
			Text:         fmt.Sprintf("%d. %s", s.Number, s.Arabic),
			CallbackData: "quran:surah:" + strconv.Itoa(s.Number),
		})
		if len(row) == 2 {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	page := 1
	if juz > 15 {
		page = 2
	}
	rows = append(rows, []InlineKeyboardButton{
		{Text: "رجوع للأجزاء", CallbackData: "menu:quran:" + strconv.Itoa(page)},
	})
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

func escHTML(s string) string {
	return html.EscapeString(s)
}
