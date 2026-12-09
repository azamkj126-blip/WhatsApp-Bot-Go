package telegram

import (
	"fmt"
	"html"
	"strconv"

	"whatsapp-bot/internal/commands"
	"whatsapp-bot/internal/games"
)

func mainMenuText() string {
	return `<b>[ BAYMAX // TELEGRAM SYSTEM ]</b>
━━━━━━━━━━━━━━━━━━━━━━
اختر القسم من الأزرار بالأسفل لعرض الأوامر والتشغيل الفوري:

<b>[ 01 ]</b> الميديا وبنتريست
<b>[ 02 ]</b> المانجا والكتب والروايات
<b>[ 03 ]</b> الملصقات والحزم والخطوط
<b>[ 04 ]</b> الروابط و QR
<b>[ 05 ]</b> الألعاب (أكيناتور)
<b>[ 06 ]</b> القسم الديني
<b>[ 07 ]</b> الأدوات المميزة
━━━━━━━━━━━━━━━━━━━━━━
<i>اضغط على أي زر للتصفح أو استخدم البحث المدمج بكتابة اسم البوت.</i>`
}

func mainMenuKeyboard() *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "01 | الميديا وبنتريست", CallbackData: "menu:cat:1"},
				{Text: "02 | المانجا والكتب", CallbackData: "menu:cat:2"},
			},
			{
				{Text: "03 | الملصقات والخطوط", CallbackData: "menu:cat:3"},
				{Text: "04 | الروابط و QR", CallbackData: "menu:cat:4"},
			},
			{
				{Text: "05 | الألعاب (شطرنج / XO / أكيناتور)", CallbackData: "menu:cat:5"},
				{Text: "06 | القسم الديني", CallbackData: "menu:cat:6"},
			},
			{
				{Text: "07 | الأدوات المميزة (ويكي / طقس / إيميل)", CallbackData: "menu:cat:7"},
			},
		},
	}
}

func backToMenuKeyboard(extra ...[]InlineKeyboardButton) *InlineKeyboardMarkup {
	rows := append([][]InlineKeyboardButton{}, extra...)
	rows = append(rows, []InlineKeyboardButton{{Text: "رجوع للقائمة الرئيسية", CallbackData: "menu:home"}})
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

func categoryMenuKeyboard(cat string) *InlineKeyboardMarkup {
	switch cat {
	case "5":
		return backToMenuKeyboard(
			[]InlineKeyboardButton{
				{Text: "شطرنج", CallbackData: "chess:menu"},
				{Text: "X - O", CallbackData: "xo:menu"},
				{Text: "أكيناتور", CallbackData: "aki:start"},
			},
		)
	case "6":
		return backToMenuKeyboard(
			[]InlineKeyboardButton{
				{Text: "تصفح القرآن (30 جزء PDF)", CallbackData: "menu:quran:1"},
				{Text: "حديث عشوائي", CallbackData: "hadith:rand"},
			},
			[]InlineKeyboardButton{
				{Text: "أسماء الله الحسنى", CallbackData: "menu:asma"},
			},
		)
	default:
		return backToMenuKeyboard()
	}
}

func categoryMenuText(cat string) string {
	switch cat {
	case "1":
		return `<b>[ 01 ] الميديا وبنتريست</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>.تحميل</code> / <code>/dl</code> [رابط أو اسم] — تحميل فيديو (يوتيوب / تيك توك / انستا)
• <code>.mp3</code> / <code>/mp3</code> — تحويل فيديو إلى ملف صوتي MP3 (بالرد)
• <code>.بينتريست</code> / <code>/pin</code> [بحث] [العدد] — بحث تفاعلي بالأزرار (Icons / Banner / Wallpaper / GIF / Video)
━━━━━━━━━━━━━━━━━━━━━━`
	case "2":
		return `<b>[ 02 ] المانجا والكتب والروايات</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>.مانجا</code> / <code>/manga</code> [اسم] — اختيار المصدر أولاً ثم البحث وقراءة الفصول PDF
• <code>.مانهوا</code> / <code>/manhwa</code> [اسم] — بحث وقراءة المانهوا PDF
• <code>.كتاب</code> / <code>/book</code> [اسم] — اختيار المصدر وتحميل الكتب PDF (مع تقسيم الكتب الكبيرة فوق 48MB تلقائياً)
• <code>.رواية</code> / <code>/novel</code> [اسم] — البحث وتحميل الروايات PDF
━━━━━━━━━━━━━━━━━━━━━━`
	case "3":
		return `<b>[ 03 ] الملصقات والحزم والخطوط</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>.ملصق</code> / <code>/sticker</code> — تحويل صورة أو GIF إلى ملصق
• <code>.ملصق دائري</code> / <code>/circlesticker</code> — قص الصورة بشكل دائري وتحويلها لملصق
• <code>.ملصق شفاف</code> / <code>/nobgsticker</code> — إزالة الخلفية الموحدة وتحويلها لملصق شفاف
• <code>.لصورة</code> / <code>/toimg</code> — تحويل الملصق إلى صورة (بالرد)
• <code>.عمل حزمة</code> / <code>/newpack</code> [اسم] — إنشاء حزمة ملصقات تليجرام رسمية وإضافة الصور/الملصقات لها
• <code>.انهاء الحزمة</code> / <code>/finishpack</code> — إنهاء الحزمة الحالية
• <code>.زرف</code> / <code>.سرقة</code> — إضافة ملصق مباشرة لحزمتك النشطة
• <code>.بيكسل ارت</code> / <code>/pixel</code> [دقة] — تحويل الصورة إلى Pixel Art
• <code>.سكيتش</code> / <code>/sketch</code> — تحويل الصورة إلى رسم بالقلم الرصاص
• <code>.قائمة الخطوط</code> / <code>.خط</code> [رقم] [نص] — زخرفة النصوص الإنجليزية
━━━━━━━━━━━━━━━━━━━━━━`
	case "4":
		return `<b>[ 04 ] الروابط و QR</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>.qr</code> / <code>/qr</code> [نص أو رابط] — إنشاء رمز QR
• <code>.فك qr</code> / <code>/unqr</code> — قراءة رمز QR من صورة (بالرد)
• <code>.فحص</code> / <code>/check</code> [رابط] — فحص أمان الرابط وشهادة SSL والتحويلات
• <code>.اختصار</code> / <code>/short</code> [رابط] — اختصار الروابط الطويلة
• <code>.فك اختصار</code> / <code>/unshort</code> [رابط] — كشف الوجهة الحقيقية للرابط المختصر
━━━━━━━━━━━━━━━━━━━━━━`
	case "5":
		return `<b>[ 05 ] الألعاب التفاعلية</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>.شطرنج</code> / <code>/chess</code> — شطرنج كامل بلوحة احترافية وذكاء اصطناعي أو ضد صديق
• <code>.اكس او</code> / <code>/xo</code> — لعبة X-O بالأزرار ضد البوت أو ضد صديق
• <code>.اكيناتور</code> / <code>/akinator</code> — لعبة تخمين الشخصيات

اختر اللعبة من الأزرار بالأسفل للبدء فوراً:
━━━━━━━━━━━━━━━━━━━━━━`
	case "6":
		return `<b>[ 06 ] القسم الديني</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>.قران</code> / <code>/quran</code> — تصفح الـ 30 جزء والسور وتحميل PDF بالأزرار
• <code>.سورة</code> / <code>/surah</code> [اسم السورة] — تحميل أي سورة PDF مباشرة
• <code>.تفسير</code> / <code>/tafsir</code> [السورة] [الآية] — التفسير الميسر
• <code>.اسماء الله</code> / <code>/asma</code> — أسماء الله الحسنى ومعانيها
• <code>.حديث</code> / <code>/hadith</code> — حديث شريف مع الشرح (عشوائي أو برقم القسم)
• <code>.قائمة الاحاديث</code> — عرض أقسام الأحاديث
• <code>.مواعيد صلاة</code> / <code>/prayer</code> [مدينة] — مواقيت الصلاة
━━━━━━━━━━━━━━━━━━━━━━`
	case "7":
		return `<b>[ 07 ] الأدوات المميزة وتحويل الملفات</b>
━━━━━━━━━━━━━━━━━━━━━━
• <code>.تحويل</code> / <code>/convert</code> [صيغة] — تحويل شامل بين PDF و Word و PowerPoint و Excel و Canva والصور (بالرد على الملف)
• <code>.ويكيبيديا</code> / <code>/wiki</code> [موضوع] — ملخص موسوعي مفصل مع صورة عالية الدقة وأزرار المقالات المشابهة
• <code>.طقس</code> / <code>/weather</code> [مدينة] — حالة الطقس والحرارة والرياح والرطوبة
• <code>.ايميل</code> / <code>/tempmail</code> — إنشاء بريد إلكتروني مؤقت مع زر تحديث صندوق الوارد وقراءة رسائل التفعيل
━━━━━━━━━━━━━━━━━━━━━━`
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
				{Text: "GIF", CallbackData: "pin:cat:" + sessionID + ":gif"},
				{Text: "Video", CallbackData: "pin:cat:" + sessionID + ":video"},
			},
		},
	}
}

func mangaSourceKeyboard(sid string) *InlineKeyboardMarkup {
	if sid == "" {
		sid = "none"
	}
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "Team-X (عربي)", CallbackData: "manga:src:teamx:" + sid},
				{Text: "WeebCentral (EN)", CallbackData: "manga:src:weebcentral:" + sid},
			},
			{
				{Text: "MangaDex", CallbackData: "manga:src:mangadex:" + sid},
				{Text: "MangaPill", CallbackData: "manga:src:mangapill:" + sid},
			},
			{
				{Text: "Manga Slayer", CallbackData: "manga:src:mangaslayer:" + sid},
				{Text: "Manga Mello", CallbackData: "manga:src:mangamello:" + sid},
			},
			{
				{Text: "بحث شامل (كل المصادر)", CallbackData: "manga:src:all:" + sid},
				{Text: "رجوع للقائمة", CallbackData: "menu:home"},
			},
		},
	}
}

func bookSourceKeyboard(sid string) *InlineKeyboardMarkup {
	if sid == "" {
		sid = "none"
	}
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "Archive.org (PDF)", CallbackData: "book:src:archive:" + sid},
				{Text: "OpenLibrary", CallbackData: "book:src:openlibrary:" + sid},
			},
			{
				{Text: "الكل (بحث شامل)", CallbackData: "book:src:all:" + sid},
				{Text: "رجوع للقائمة", CallbackData: "menu:home"},
			},
		},
	}
}

func converterTargetKeyboard(cid string) *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "Word (DOCX)", CallbackData: "conv:to:" + cid + ":docx"},
				{Text: "PowerPoint (PPTX)", CallbackData: "conv:to:" + cid + ":pptx"},
			},
			{
				{Text: "PDF", CallbackData: "conv:to:" + cid + ":pdf"},
				{Text: "Excel (XLSX)", CallbackData: "conv:to:" + cid + ":xlsx"},
			},
			{
				{Text: "صور (ZIP)", CallbackData: "conv:to:" + cid + ":images"},
				{Text: "Canva (PPTX)", CallbackData: "conv:to:" + cid + ":canva"},
				{Text: "ضغط PDF", CallbackData: "conv:to:" + cid + ":compress"},
			},
		},
	}
}

func akiQuestionKeyboard(guessing bool) *InlineKeyboardMarkup {
	if guessing {
		return &InlineKeyboardMarkup{
			InlineKeyboard: [][]InlineKeyboardButton{
				{
					{Text: "نعم، إجابة صحيحة", CallbackData: "aki:guess:yes"},
					{Text: "لا، أكمل الأسئلة", CallbackData: "aki:guess:no"},
				},
				{
					{Text: "إنهاء اللعبة", CallbackData: "aki:stop"},
				},
			},
		}
	}
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "نعم", CallbackData: "aki:ans:0"},
				{Text: "لا", CallbackData: "aki:ans:1"},
			},
			{
				{Text: "لا أعلم", CallbackData: "aki:ans:2"},
				{Text: "من المحتمل", CallbackData: "aki:ans:3"},
				{Text: "الظاهر لا", CallbackData: "aki:ans:4"},
			},
			{
				{Text: "إنهاء اللعبة", CallbackData: "aki:stop"},
			},
		},
	}
}

func quranJuzKeyboard(page int) *InlineKeyboardMarkup {
	start, end := 1, 15
	if page == 2 {
		start, end = 16, 30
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
	var nav []InlineKeyboardButton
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

func xoModeKeyboard() *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "سهل", CallbackData: "xo:start:easy"},
				{Text: "متوسط", CallbackData: "xo:start:medium"},
				{Text: "مستحيل", CallbackData: "xo:start:hard"},
			},
			{
				{Text: "تحدي صديق أونلاين", CallbackData: "online:menu:xo"},
				{Text: "لاعبين (نفس المحادثة)", CallbackData: "xo:start:pvp"},
			},
			{
				{Text: "اسمي المحفوظ", CallbackData: "online:setname"},
				{Text: "رجوع للقائمة", CallbackData: "menu:home"},
			},
		},
	}
}

func xoBoardKeyboard(g *games.XOGame, gid string) *InlineKeyboardMarkup {
	var rows [][]InlineKeyboardButton
	for r := 0; r < 3; r++ {
		var row []InlineKeyboardButton
		for c := 0; c < 3; c++ {
			idx := r*3 + c
			lbl := "·"
			if g.Board[idx] != "" {
				lbl = g.Board[idx]
				if g.Winner != "" && g.Winner != "draw" && (idx == g.WinLine[0] || idx == g.WinLine[1] || idx == g.WinLine[2]) {
					lbl = "[" + lbl + "]"
				}
			}
			row = append(row, InlineKeyboardButton{
				Text:         lbl,
				CallbackData: fmt.Sprintf("xo:play:%s:%d", gid, idx),
			})
		}
		rows = append(rows, row)
	}
	if g.Winner != "" {
		rows = append(rows, []InlineKeyboardButton{
			{Text: "لعب مرة أخرى", CallbackData: "xo:start:" + g.Mode},
			{Text: "تغيير الوضع", CallbackData: "xo:menu"},
		})
	}
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

func chessModeKeyboard() *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "تحديد مستوى ELO يدوياً", CallbackData: "chess:askelo"},
			},
			{
				{Text: "مبتدئ (600)", CallbackData: "chess:elo:600"},
				{Text: "متوسط (1200)", CallbackData: "chess:elo:1200"},
				{Text: "أستاذ (2000)", CallbackData: "chess:elo:2000"},
			},
			{
				{Text: "تحدي صديق أونلاين", CallbackData: "online:menu:chess"},
				{Text: "لاعبين (نفس المحادثة)", CallbackData: "chess:start:pvp"},
			},
			{
				{Text: "اسمي المحفوظ", CallbackData: "online:setname"},
				{Text: "رجوع للقائمة", CallbackData: "menu:home"},
			},
		},
	}
}

func onlineRoomMenuKeyboard(gameType string) *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "إنشاء غرفة جديدة", CallbackData: "online:create:" + gameType},
				{Text: "انضمام بكود الغرفة", CallbackData: "online:join:" + gameType},
			},
			{
				{Text: "دعوة صديق باليوزرنيم", CallbackData: "online:invite:" + gameType},
				{Text: "تغيير اسمي المحفوظ", CallbackData: "online:setname"},
			},
			{{Text: "رجوع", CallbackData: gameType + ":menu"}},
		},
	}
}

func chessPieceKeyboard(g *games.ChessGame, gid string) *InlineKeyboardMarkup {
	fromSqs := g.LegalFromSquares()
	var rows [][]InlineKeyboardButton
	var row []InlineKeyboardButton
	for _, sq := range fromSqs {
		pName := games.PieceArabicName(g.Board[sq])
		lbl := fmt.Sprintf("%s %s", pName, games.SquareName(sq))
		row = append(row, InlineKeyboardButton{
			Text:         lbl,
			CallbackData: fmt.Sprintf("chess:from:%s:%d", gid, sq),
		})
		if len(row) == 3 {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	rows = append(rows, []InlineKeyboardButton{
		{Text: "استسلام", CallbackData: "chess:resign:" + gid},
	})
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

func chessDestKeyboard(g *games.ChessGame, gid string, fromSq int) *InlineKeyboardMarkup {
	moves := g.LegalMovesFrom(fromSq)
	var rows [][]InlineKeyboardButton
	var row []InlineKeyboardButton
	for _, m := range moves {
		lbl := games.SquareName(m.To)
		if g.Board[m.To] != games.Empty {
			lbl += " (أكل)"
		}
		if m.Promo != 0 {
			lbl += " (ترقية)"
		}
		row = append(row, InlineKeyboardButton{
			Text:         lbl,
			CallbackData: fmt.Sprintf("chess:to:%s:%d:%d", gid, m.From, m.To),
		})
		if len(row) == 4 {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	rows = append(rows, []InlineKeyboardButton{
		{Text: "رجوع للقطع", CallbackData: "chess:back:" + gid},
	})
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}
