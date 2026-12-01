package commands

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abdullahdiaa/garabic"
	"github.com/jung-kurt/gofpdf"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

//go:embed assets/KacstOne.ttf
var kacstOneFontBytes []byte

var quranHTTP = &http.Client{Timeout: 25 * time.Second}

type surahMeta struct {
	Number int
	Arabic string
	En     string
	Ayahs  int
}

var quranSurahs = []surahMeta{
	{1, "الفاتحة", "Al-Fatiha", 7}, {2, "البقرة", "Al-Baqara", 286}, {3, "آل عمران", "Aal-E-Imran", 200},
	{4, "النساء", "An-Nisa", 176}, {5, "المائدة", "Al-Maeda", 120}, {6, "الأنعام", "Al-Anaam", 165},
	{7, "الأعراف", "Al-Araf", 206}, {8, "الأنفال", "Al-Anfal", 75}, {9, "التوبة", "At-Tawba", 129},
	{10, "يونس", "Yunus", 109}, {11, "هود", "Hud", 123}, {12, "يوسف", "Yusuf", 111},
	{13, "الرعد", "Ar-Rad", 43}, {14, "إبراهيم", "Ibrahim", 52}, {15, "الحجر", "Al-Hijr", 99},
	{16, "النحل", "An-Nahl", 128}, {17, "الإسراء", "Al-Isra", 111}, {18, "الكهف", "Al-Kahf", 110},
	{19, "مريم", "Maryam", 98}, {20, "طه", "Taha", 135}, {21, "الأنبياء", "Al-Anbiya", 112},
	{22, "الحج", "Al-Hajj", 78}, {23, "المؤمنون", "Al-Mumenoon", 118}, {24, "النور", "An-Noor", 64},
	{25, "الفرقان", "Al-Furqan", 77}, {26, "الشعراء", "Ash-Shuara", 227}, {27, "النمل", "An-Naml", 93},
	{28, "القصص", "Al-Qasas", 88}, {29, "العنكبوت", "Al-Ankabut", 69}, {30, "الروم", "Ar-Room", 60},
	{31, "لقمان", "Luqman", 34}, {32, "السجدة", "As-Sajda", 30}, {33, "الأحزاب", "Al-Ahzab", 73},
	{34, "سبأ", "Saba", 54}, {35, "فاطر", "Fatir", 45}, {36, "يس", "Ya-Sin", 83},
	{37, "الصافات", "As-Saffat", 182}, {38, "ص", "Sad", 88}, {39, "الزمر", "Az-Zumar", 75},
	{40, "غافر", "Ghafir", 85}, {41, "فصلت", "Fussilat", 54}, {42, "الشورى", "Ash-Shura", 53},
	{43, "الزخرف", "Az-Zukhruf", 89}, {44, "الدخان", "Ad-Dukhan", 59}, {45, "الجاثية", "Al-Jathiya", 37},
	{46, "الأحقاف", "Al-Ahqaf", 35}, {47, "محمد", "Muhammad", 38}, {48, "الفتح", "Al-Fath", 29},
	{49, "الحجرات", "Al-Hujraat", 18}, {50, "ق", "Qaf", 45}, {51, "الذاريات", "Adh-Dhariyat", 60},
	{52, "الطور", "At-Tur", 49}, {53, "النجم", "An-Najm", 62}, {54, "القمر", "Al-Qamar", 55},
	{55, "الرحمن", "Ar-Rahman", 78}, {56, "الواقعة", "Al-Waqia", 96}, {57, "الحديد", "Al-Hadid", 29},
	{58, "المجادلة", "Al-Mujadila", 22}, {59, "الحشر", "Al-Hashr", 24}, {60, "الممتحنة", "Al-Mumtahina", 13},
	{61, "الصف", "As-Saff", 14}, {62, "الجمعة", "Al-Jumua", 11}, {63, "المنافقون", "Al-Munafiqoon", 11},
	{64, "التغابن", "At-Taghabun", 18}, {65, "الطلاق", "At-Talaq", 12}, {66, "التحريم", "At-Tahrim", 12},
	{67, "الملك", "Al-Mulk", 30}, {68, "القلم", "Al-Qalam", 52}, {69, "الحاقة", "Al-Haaqqa", 52},
	{70, "المعارج", "Al-Maarij", 44}, {71, "نوح", "Nooh", 28}, {72, "الجن", "Al-Jinn", 28},
	{73, "المزمل", "Al-Muzzammil", 20}, {74, "المدثر", "Al-Muddaththir", 56}, {75, "القيامة", "Al-Qiyama", 40},
	{76, "الإنسان", "Al-Insan", 31}, {77, "المرسلات", "Al-Mursalat", 50}, {78, "النبأ", "An-Naba", 40},
	{79, "النازعات", "An-Naziat", 46}, {80, "عبس", "Abasa", 42}, {81, "التكوير", "At-Takwir", 29},
	{82, "الانفطار", "Al-Infitar", 19}, {83, "المطففين", "Al-Mutaffifin", 36}, {84, "الانشقاق", "Al-Inshiqaq", 25},
	{85, "البروج", "Al-Burooj", 22}, {86, "الطارق", "At-Tariq", 17}, {87, "الأعلى", "Al-Ala", 19},
	{88, "الغاشية", "Al-Ghashiya", 26}, {89, "الفجر", "Al-Fajr", 30}, {90, "البلد", "Al-Balad", 20},
	{91, "الشمس", "Ash-Shams", 15}, {92, "الليل", "Al-Lail", 21}, {93, "الضحى", "Ad-Dhuha", 11},
	{94, "الشرح", "Ash-Sharh", 8}, {95, "التين", "At-Tin", 8}, {96, "العلق", "Al-Alaq", 19},
	{97, "القدر", "Al-Qadr", 5}, {98, "البينة", "Al-Bayyina", 8}, {99, "الزلزلة", "Az-Zalzala", 8},
	{100, "العاديات", "Al-Adiyat", 11}, {101, "القارعة", "Al-Qaria", 11}, {102, "التكاثر", "At-Takathur", 8},
	{103, "العصر", "Al-Asr", 3}, {104, "الهمزة", "Al-Humaza", 9}, {105, "الفيل", "Al-Fil", 5},
	{106, "قريش", "Quraish", 4}, {107, "الماعون", "Al-Maun", 7}, {108, "الكوثر", "Al-Kawthar", 3},
	{109, "الكافرون", "Al-Kafiroon", 6}, {110, "النصر", "An-Nasr", 3}, {111, "المسد", "Al-Masad", 5},
	{112, "الإخلاص", "Al-Ikhlas", 4}, {113, "الفلق", "Al-Falaq", 5}, {114, "الناس", "An-Nas", 6},
}

var juzLabels = [30]string{
	"الجزء 1 (الفاتحة - البقرة 141)",
	"الجزء 2 (البقرة 142 - 252)",
	"الجزء 3 (البقرة 253 - آل عمران 92)",
	"الجزء 4 (آل عمران 93 - النساء 23)",
	"الجزء 5 (النساء 24 - 147)",
	"الجزء 6 (النساء 148 - المائدة 81)",
	"الجزء 7 (المائدة 82 - الأنعام 110)",
	"الجزء 8 (الأنعام 111 - الأعراف 87)",
	"الجزء 9 (الأعراف 88 - الأنفال 40)",
	"الجزء 10 (الأنفال 41 - التوبة 92)",
	"الجزء 11 (التوبة 93 - هود 5)",
	"الجزء 12 (هود 6 - يوسف 52)",
	"الجزء 13 (يوسف 53 - إبراهيم)",
	"الجزء 14 (الحجر - النحل)",
	"الجزء 15 (الإسراء - الكهف 74)",
	"الجزء 16 (الكهف 75 - طه)",
	"الجزء 17 (الأنبياء - الحج)",
	"الجزء 18 (المؤمنون - الفرقان 20)",
	"الجزء 19 (الفرقان 21 - النمل 55)",
	"الجزء 20 (النمل 56 - العنكبوت 45)",
	"الجزء 21 (العنكبوت 46 - الأحزاب 30)",
	"الجزء 22 (الأحزاب 31 - يس 27)",
	"الجزء 23 (يس 28 - الزمر 31)",
	"الجزء 24 (الزمر 32 - فصلت 46)",
	"الجزء 25 (فصلت 47 - الجاثية)",
	"الجزء 26 (الأحقاف - الذاريات 30)",
	"الجزء 27 (الذاريات 31 - الحديد)",
	"الجزء 28 (المجادلة - التحريم)",
	"الجزء 29 (الملك - المرسلات)",
	"الجزء 30 (النبأ - الناس)",
}

type quranSession struct {
	Step         int // 1 = choosing juz, 2 = choosing surah inside juz
	JuzNumber    int
	JuzSurahs    []int
	LastActivity time.Time
}

var (
	quranSessions = make(map[string]*quranSession)
	quranMu       sync.Mutex
)

func normalizeArabicName(s string) string {
	s = garabic.RemoveHarakat(strings.TrimSpace(s))
	replacer := strings.NewReplacer(
		"أ", "ا", "إ", "ا", "آ", "ا", "ٱ", "ا",
		"ة", "ه", "ى", "ي", "ؤ", "و", "ئ", "ي",
		"-", "", "_", "", " ", "",
	)
	s = replacer.Replace(strings.ToLower(s))
	s = strings.TrimPrefix(s, "سوره")
	s = strings.TrimPrefix(s, "سورة")
	return s
}

func findSurah(query string) (surahMeta, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return surahMeta{}, false
	}
	if n, err := strconv.Atoi(q); err == nil && n >= 1 && n <= 114 {
		return quranSurahs[n-1], true
	}

	normQ := normalizeArabicName(q)
	normNoAl := strings.TrimPrefix(normQ, "ال")

	for _, s := range quranSurahs {
		ns := normalizeArabicName(s.Arabic)
		nsNoAl := strings.TrimPrefix(ns, "ال")
		if normQ == ns || normNoAl == nsNoAl || strings.EqualFold(q, s.En) {
			return s, true
		}
	}
	for _, s := range quranSurahs {
		ns := normalizeArabicName(s.Arabic)
		if strings.Contains(ns, normQ) || strings.Contains(strings.ToLower(s.En), strings.ToLower(q)) {
			return s, true
		}
	}
	return surahMeta{}, false
}

type quranAyah struct {
	Number        int    `json:"number"`
	Text          string `json:"text"`
	NumberInSurah int    `json:"numberInSurah"`
	Surah         struct {
		Number int    `json:"number"`
		Name   string `json:"name"`
	} `json:"surah"`
}

func fetchSurahSimple(num int) (name string, ayahs []quranAyah, err error) {
	u := fmt.Sprintf("https://api.alquran.cloud/v1/surah/%d/quran-simple", num)
	resp, err := quranHTTP.Get(u)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()

	var parsed struct {
		Code int `json:"code"`
		Data struct {
			Name  string      `json:"name"`
			Ayahs []quranAyah `json:"ayahs"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || parsed.Code != 200 || len(parsed.Data.Ayahs) == 0 {
		return "", nil, fmt.Errorf("failed fetching surah %d", num)
	}
	return parsed.Data.Name, parsed.Data.Ayahs, nil
}

func fetchJuzSimple(juz int) ([]quranAyah, []int, error) {
	u := fmt.Sprintf("https://api.alquran.cloud/v1/juz/%d/quran-simple", juz)
	resp, err := quranHTTP.Get(u)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	var parsed struct {
		Code int `json:"code"`
		Data struct {
			Ayahs []quranAyah `json:"ayahs"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || parsed.Code != 200 || len(parsed.Data.Ayahs) == 0 {
		return nil, nil, fmt.Errorf("failed fetching juz %d", juz)
	}

	seen := make(map[int]bool)
	var surahNums []int
	for _, a := range parsed.Data.Ayahs {
		if a.Surah.Number > 0 && !seen[a.Surah.Number] {
			seen[a.Surah.Number] = true
			surahNums = append(surahNums, a.Surah.Number)
		}
	}
	return parsed.Data.Ayahs, surahNums, nil
}

func cleanQuranPDFText(s string) string {
	// Keep standard Arabic letters and harakat, replace rare Uthmani small high marks unsupported by KACST
	r := strings.NewReplacer(
		"\u0670", "ا", // superscript alef -> standard alef for crisp rendering
		"\u06E1", "",
		"\u06DF", "",
		"\u06DC", "",
		"\u06DB", "",
		"\u06DA", "",
		"\u06D9", "",
		"\u06D8", "",
		"\u06D7", "",
		"\u06D6", "",
		"\u06ED", "",
		"\u06EA", "",
	)
	return strings.TrimSpace(r.Replace(s))
}

func wrapArabicLines(pdf *gofpdf.Fpdf, text string, maxWidthMM float64) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	var lines []string
	cur := words[0]
	for _, w := range words[1:] {
		cand := cur + " " + w
		if pdf.GetStringWidth(garabic.Shape(cand)) > maxWidthMM {
			lines = append(lines, cur)
			cur = w
		} else {
			cur = cand
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

func buildArabicDocumentPDF(docTitle, subtitle string, blocks [][2]string) ([]byte, error) {
	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(18, 18, 18)
	pdf.SetAutoPageBreak(false, 18)
	pdf.AddUTF8FontFromBytes("KacstOne", "", kacstOneFontBytes)

	drawPageFrame := func(pageNum int) {
		pdf.SetDrawColor(184, 146, 70) // gold border
		pdf.SetLineWidth(0.7)
		pdf.Rect(10, 10, 190, 277, "D")
		pdf.SetLineWidth(0.25)
		pdf.Rect(12, 12, 186, 273, "D")
		pdf.SetFont("KacstOne", "", 10)
		pdf.SetTextColor(120, 105, 80)
		pdf.SetXY(18, 278)
		pdf.CellFormat(174, 6, fmt.Sprintf("- %d -", pageNum), "", 0, "C", false, 0, "")
	}

	pageNum := 1
	pdf.AddPage()
	drawPageFrame(pageNum)

	// Title header
	pdf.SetFont("KacstOne", "", 20)
	pdf.SetTextColor(25, 70, 50)
	pdf.SetXY(18, 18)
	pdf.CellFormat(174, 11, garabic.Shape(cleanQuranPDFText(docTitle)), "", 1, "C", false, 0, "")

	if subtitle != "" {
		pdf.SetFont("KacstOne", "", 12)
		pdf.SetTextColor(95, 85, 65)
		pdf.SetX(18)
		pdf.CellFormat(174, 8, garabic.Shape(cleanQuranPDFText(subtitle)), "", 1, "C", false, 0, "")
	}
	pdf.Ln(4)

	const maxY = 270.0
	const usableW = 172.0

	for _, blk := range blocks {
		heading := strings.TrimSpace(blk[0])
		body := strings.TrimSpace(blk[1])

		if heading != "" {
			if pdf.GetY()+16 > maxY {
				pageNum++
				pdf.AddPage()
				drawPageFrame(pageNum)
				pdf.SetY(18)
			}
			pdf.SetFont("KacstOne", "", 14)
			pdf.SetTextColor(25, 70, 50)
			pdf.SetX(18)
			pdf.CellFormat(usableW, 9, garabic.Shape(cleanQuranPDFText(heading)), "", 1, "C", false, 0, "")
			pdf.Ln(2)
		}

		if body == "" {
			continue
		}

		pdf.SetFont("KacstOne", "", 15)
		pdf.SetTextColor(25, 25, 25)
		lines := wrapArabicLines(pdf, cleanQuranPDFText(body), usableW)
		for _, ln := range lines {
			if pdf.GetY()+9 > maxY {
				pageNum++
				pdf.AddPage()
				drawPageFrame(pageNum)
				pdf.SetY(20)
				pdf.SetFont("KacstOne", "", 15)
				pdf.SetTextColor(25, 25, 25)
			}
			pdf.SetX(18)
			pdf.CellFormat(usableW, 8.5, garabic.Shape(ln), "", 1, "R", false, 0, "")
		}
		pdf.Ln(3)
	}

	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func formatSurahBody(surahNum int, ayahs []quranAyah) string {
	var sb strings.Builder
	for i, a := range ayahs {
		txt := strings.TrimSpace(a.Text)
		if i == 0 && surahNum != 1 && surahNum != 9 {
			txt = strings.TrimPrefix(txt, "بِسْمِ اللَّهِ الرَّحْمَٰنِ الرَّحِيمِ")
			txt = strings.TrimSpace(txt)
		}
		sb.WriteString(fmt.Sprintf("%s (%d) ", txt, a.NumberInSurah))
	}
	return strings.TrimSpace(sb.String())
}

func sendPDFBytes(ctx *BotContext, pdfBytes []byte, fileName string) {
	defer debug.FreeOSMemory()
	up, err := ctx.Client.Upload(context.Background(), pdfBytes, whatsmeow.MediaDocument)
	if err != nil {
		sendMessage(ctx, "فشل رفع ملف PDF للواتساب.")
		return
	}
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
	ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{DocumentMessage: docMsg})
}

func sendSurahPDF(ctx *BotContext, meta surahMeta) {
	_, ayahs, err := fetchSurahSimple(meta.Number)
	if err != nil {
		sendMessage(ctx, "تعذر جلب نص السورة حالياً.")
		return
	}
	basmalah := "بِسْمِ اللَّهِ الرَّحْمَٰنِ الرَّحِيمِ"
	if meta.Number == 9 {
		basmalah = ""
	}
	body := formatSurahBody(meta.Number, ayahs)
	pdfBytes, err := buildArabicDocumentPDF(
		"سورة "+meta.Arabic,
		fmt.Sprintf("السورة رقم %d • عدد الآيات: %d", meta.Number, meta.Ayahs),
		[][2]string{{basmalah, body}},
	)
	if err != nil {
		sendMessage(ctx, "فشل إنشاء ملف PDF للسورة.")
		return
	}
	sendPDFBytes(ctx, pdfBytes, fmt.Sprintf("سورة %s.pdf", meta.Arabic))
}

func sendJuzPDF(ctx *BotContext, juz int) {
	ayahs, _, err := fetchJuzSimple(juz)
	if err != nil {
		sendMessage(ctx, "تعذر جلب الجزء حالياً.")
		return
	}

	// Group ayahs by Surah inside the Juz
	var blocks [][2]string
	var curSurah int
	var curBuf strings.Builder
	flush := func() {
		if curSurah > 0 && curBuf.Len() > 0 {
			s := quranSurahs[curSurah-1]
			blocks = append(blocks, [2]string{"سورة " + s.Arabic, strings.TrimSpace(curBuf.String())})
			curBuf.Reset()
		}
	}
	for _, a := range ayahs {
		if a.Surah.Number != curSurah {
			flush()
			curSurah = a.Surah.Number
		}
		txt := strings.TrimSpace(a.Text)
		if a.NumberInSurah == 1 && curSurah != 1 && curSurah != 9 {
			txt = strings.TrimSpace(strings.TrimPrefix(txt, "بِسْمِ اللَّهِ الرَّحْمَٰنِ الرَّحِيمِ"))
		}
		curBuf.WriteString(fmt.Sprintf("%s (%d) ", txt, a.NumberInSurah))
	}
	flush()

	pdfBytes, err := buildArabicDocumentPDF(
		fmt.Sprintf("القرآن الكريم - الجزء %d", juz),
		juzLabels[juz-1],
		blocks,
	)
	if err != nil {
		sendMessage(ctx, "فشل إنشاء ملف PDF للجزء.")
		return
	}
	sendPDFBytes(ctx, pdfBytes, fmt.Sprintf("الجزء %d.pdf", juz))
}

// HandleQuranCommand shows all 30 Juz and lets the user pick a Juz -> Surah PDF (.قران / .قرآن).
func HandleQuranCommand(ctx *BotContext) {
	parts := strings.Fields(ctx.Text)
	if len(parts) > 1 {
		arg := strings.TrimSpace(strings.Join(parts[1:], " "))
		if meta, ok := findSurah(arg); ok {
			go sendSurahPDF(ctx, meta)
			return
		}
	}

	var sb strings.Builder
	sb.WriteString("📖 *القرآن الكريم — مقسم إلى 30 جزءاً:*\n\n")
	for _, lbl := range juzLabels {
		sb.WriteString(lbl + "\n")
	}
	sb.WriteString("\nاكتب رقم الجزء (`1` - `30`) لعرض سوره، أو اكتب مثلاً `.سورة الفلق` مباشرة.")

	sessKey := ctx.ChatID.String() + "_" + ctx.Sender.User
	quranMu.Lock()
	quranSessions[sessKey] = &quranSession{
		Step:         1,
		LastActivity: time.Now(),
	}
	quranMu.Unlock()

	sendMessage(ctx, sb.String())
}

// HandleSurahCommand sends a Surah directly as a clean Arabic PDF (.سورة الفلق).
func HandleSurahCommand(ctx *BotContext) {
	parts := strings.Fields(ctx.Text)
	if len(parts) < 2 {
		sendMessage(ctx, "اكتب اسم السورة أو رقمها بعد `.سورة`\nمثال: `.سورة الفلق` أو `.سورة الكهف`")
		return
	}
	query := strings.TrimSpace(strings.Join(parts[1:], " "))
	meta, ok := findSurah(query)
	if !ok {
		sendMessage(ctx, fmt.Sprintf("ما لقيت سورة باسم `%s`.", query))
		return
	}
	go sendSurahPDF(ctx, meta)
}

// HandleQuranSession handles interactive Juz -> Surah selection.
func HandleQuranSession(ctx *BotContext) bool {
	text := strings.TrimSpace(ctx.Text)
	if text == "" {
		return false
	}
	sessKey := ctx.ChatID.String() + "_" + ctx.Sender.User
	quranMu.Lock()
	sess := quranSessions[sessKey]
	if sess != nil && time.Since(sess.LastActivity) > 20*time.Minute {
		delete(quranSessions, sessKey)
		sess = nil
	}
	quranMu.Unlock()

	if sess == nil {
		return false
	}

	lower := strings.ToLower(text)
	if lower == ".الغاء" || lower == ".إلغاء" {
		quranMu.Lock()
		delete(quranSessions, sessKey)
		quranMu.Unlock()
		return true
	}

	num, ok := parseSelectionIndex(lower)
	if !ok {
		return false
	}

	if sess.Step == 1 {
		if num < 1 || num > 30 {
			return false
		}
		go func(juz int) {
			_, surahNums, err := fetchJuzSimple(juz)
			if err != nil || len(surahNums) == 0 {
				sendMessage(ctx, "تعذر جلب سور الجزء حالياً.")
				return
			}
			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("📖 *%s*\n\n", juzLabels[juz-1]))
			sb.WriteString("0. 📥 تحميل الجزء كاملاً (PDF)\n")
			for i, sNum := range surahNums {
				m := quranSurahs[sNum-1]
				sb.WriteString(fmt.Sprintf("%d. سورة %s (%d آية)\n", i+1, m.Arabic, m.Ayahs))
			}
			sb.WriteString("\nاكتب رقم السورة أو `0` لتحميل الجزء كاملاً PDF.")

			quranMu.Lock()
			quranSessions[sessKey] = &quranSession{
				Step:         2,
				JuzNumber:    juz,
				JuzSurahs:    surahNums,
				LastActivity: time.Now(),
			}
			quranMu.Unlock()

			sendMessage(ctx, sb.String())
		}(num)
		return true
	}

	if sess.Step == 2 {
		if num == 0 {
			juz := sess.JuzNumber
			go sendJuzPDF(ctx, juz)
			return true
		}
		if num < 1 || num > len(sess.JuzSurahs) {
			return false
		}
		meta := quranSurahs[sess.JuzSurahs[num-1]-1]
		go sendSurahPDF(ctx, meta)
		return true
	}

	return false
}

// HandleTafsir fetches Tafsir Al-Muyassar for a specific Ayah or full Surah (.تفسير الكرسي / .تفسير الإخلاص 1 / .تفسير سورة الفلق).
func HandleTafsir(ctx *BotContext) {
	trimmed := strings.TrimSpace(ctx.Text)
	arg := ""
	if strings.HasPrefix(strings.ToLower(trimmed), ".تفسير") {
		arg = strings.TrimSpace(trimmed[len(".تفسير"):])
	}
	if arg == "" {
		sendMessage(ctx, "اكتب اسم السورة أو الآية بعد `.تفسير`\nأمثلة:\n• `.تفسير الكرسي`\n• `.تفسير الإخلاص 1`\n• `.تفسير سورة الفلق`")
		return
	}

	normArg := normalizeArabicName(arg)
	if strings.Contains(normArg, "الكرسي") || normArg == "كرسي" {
		go fetchAndSendSingleAyahTafsir(ctx, 2, 255, "آية الكرسي (البقرة: 255)")
		return
	}

	// Parse optional trailing ayah number: ".تفسير الإخلاص 1"
	fields := strings.Fields(arg)
	ayahNum := 0
	if len(fields) >= 2 {
		if n, err := strconv.Atoi(fields[len(fields)-1]); err == nil && n > 0 {
			ayahNum = n
			arg = strings.TrimSpace(strings.Join(fields[:len(fields)-1], " "))
		}
	}

	meta, ok := findSurah(arg)
	if !ok {
		sendMessage(ctx, fmt.Sprintf("ما لقيت سورة باسم `%s`.", arg))
		return
	}

	if ayahNum > 0 {
		if ayahNum > meta.Ayahs {
			sendMessage(ctx, fmt.Sprintf("سورة %s عدد آياتها %d فقط.", meta.Arabic, meta.Ayahs))
			return
		}
		go fetchAndSendSingleAyahTafsir(ctx, meta.Number, ayahNum, fmt.Sprintf("سورة %s — الآية %d", meta.Arabic, ayahNum))
		return
	}

	// Full Surah Tafsir
	go func() {
		u := fmt.Sprintf("https://api.alquran.cloud/v1/surah/%d/editions/quran-simple,ar.muyassar", meta.Number)
		resp, err := quranHTTP.Get(u)
		if err != nil {
			sendMessage(ctx, "تعذر جلب التفسير حالياً.")
			return
		}
		defer resp.Body.Close()

		var parsed struct {
			Code int `json:"code"`
			Data []struct {
				Ayahs []quranAyah `json:"ayahs"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || parsed.Code != 200 || len(parsed.Data) < 2 {
			sendMessage(ctx, "تعذر قراءة التفسير.")
			return
		}

		qAyahs := parsed.Data[0].Ayahs
		tAyahs := parsed.Data[1].Ayahs

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("📖 *التفسير الميسر — سورة %s*\n\n", meta.Arabic))
		var blocks [][2]string
		for i := 0; i < len(qAyahs) && i < len(tAyahs); i++ {
			aText := strings.TrimSpace(qAyahs[i].Text)
			if i == 0 && meta.Number != 1 && meta.Number != 9 {
				aText = strings.TrimSpace(strings.TrimPrefix(aText, "بِسْمِ اللَّهِ الرَّحْمَٰنِ الرَّحِيمِ"))
			}
			tText := strings.TrimSpace(tAyahs[i].Text)
			sb.WriteString(fmt.Sprintf("﴿%s﴾ (%d)\n*التفسير:* %s\n\n", aText, qAyahs[i].NumberInSurah, tText))
			blocks = append(blocks, [2]string{
				fmt.Sprintf("آية (%d): %s", qAyahs[i].NumberInSurah, aText),
				tText,
			})
		}

		fullText := strings.TrimSpace(sb.String())
		if len([]rune(fullText)) <= 3500 {
			sendMessage(ctx, fullText)
			return
		}

		// Long surah: send as neatly formatted PDF so nothing is truncated
		pdfBytes, err := buildArabicDocumentPDF(
			"التفسير الميسر — سورة "+meta.Arabic,
			fmt.Sprintf("عدد الآيات: %d", meta.Ayahs),
			blocks,
		)
		if err != nil {
			sendMessage(ctx, "فشل تجهيز ملف PDF للتفسير.")
			return
		}
		sendPDFBytes(ctx, pdfBytes, fmt.Sprintf("تفسير سورة %s.pdf", meta.Arabic))
	}()
}

func fetchAndSendSingleAyahTafsir(ctx *BotContext, surahNum, ayahNum int, header string) {
	u := fmt.Sprintf("https://api.alquran.cloud/v1/ayah/%d:%d/editions/quran-simple,ar.muyassar", surahNum, ayahNum)
	resp, err := quranHTTP.Get(u)
	if err != nil {
		sendMessage(ctx, "تعذر جلب التفسير حالياً.")
		return
	}
	defer resp.Body.Close()

	var parsed struct {
		Code int `json:"code"`
		Data []struct {
			Text string `json:"text"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || parsed.Code != 200 || len(parsed.Data) < 2 {
		sendMessage(ctx, "تعذر قراءة التفسير.")
		return
	}

	aText := strings.TrimSpace(parsed.Data[0].Text)
	if ayahNum == 1 && surahNum != 1 && surahNum != 9 {
		aText = strings.TrimSpace(strings.TrimPrefix(aText, "بِسْمِ اللَّهِ الرَّحْمَٰنِ الرَّحِيمِ"))
	}
	tText := strings.TrimSpace(parsed.Data[1].Text)
	msg := fmt.Sprintf("📖 *%s*\n\n﴿%s﴾\n\n*التفسير الميسر:*\n%s", header, aText, tText)
	sendMessage(ctx, msg)
}

// HandleAsmaAlHusna sends the 99 Names of Allah with meanings (.اسماء الله).
func HandleAsmaAlHusna(ctx *BotContext) {
	const names99 = `✨ *أسماء الله الحسنى ومعانيها:*

1. *الرَّحْمَنُ*: ذو الرحمة الواسعة لجميع خلقه
2. *الرَّحِيمُ*: الموصل رحمته للمؤمنين
3. *الْمَلِكُ*: المالك لكل شيء المتصرف في الكون
4. *الْقُدُّوسُ*: المنزّه عن كل نقص وعيب
5. *السَّلَامُ*: السالم من كل عيب وناشر الأمان
6. *الْمُؤْمِنُ*: المصدّق لرسله والواهب للأمن
7. *الْمُهَيْمِنُ*: الرقيب الحافظ لكل شيء
8. *الْعَزِيزُ*: القوي الغالب الذي لا يُقهر
9. *الْجَبَّارُ*: القاهر الذي يجبر الكسير
10. *الْمُتَكَبِّرُ*: المتعالي عن صفات الخلق
11. *الْخَالِقُ*: المبدع للكون من العدم
12. *الْبَارِئُ*: الموجد للخلق بلا مثال سابق
13. *الْمُصَوِّرُ*: المعطي لكل مخلوق صورته الخاصة
14. *الْغَفَّارُ*: كثير المغفرة والستر لذنوب عباده
15. *الْقَهَّارُ*: الغالب لكل شيء الخاضع له الكل
16. *الْوَهَّابُ*: كثير العطاء بلا مقابل
17. *الرَّزَّاقُ*: المتكفل بأرزاق جميع المخلوقات
18. *الْفَتَّاحُ*: الفاتح لأبواب الرحمة والرزق والحكم بالحق
19. *الْعَلِيمُ*: المحيط علمه بكل ظاهر وباطن
20. *الْقَابِضُ* و *الْبَاسِطُ*: يقبض الرزق والأرواح ويبسطهما بحكمته
21. *الْخَافِضُ* و *الرَّافِعُ*: يخفض الظالمين ويرفع المؤمنين
22. *الْمُعِزُّ* و *الْمُذِلُّ*: يهب العزة لمن يشاء ويذل من يشاء
23. *السَّمِيعُ*: السامع لجميع الأصوات والنجوى
24. *الْبَصِيرُ*: المبصر لكل شيء وإن دقّ
25. *الْحَكَمُ*: الحاكم العدل بين عباده
26. *الْعَدْلُ*: المنزّه عن الظلم والجور
27. *اللَّطِيفُ*: البرّ بعباده العالم بخفايا الأمور
28. *الْخَبِيرُ*: العليم ببواطن الأشياء وحقائقها
29. *الْحَلِيمُ*: الذي لا يعاجل العصاة بالعقوبة
30. *الْعَظِيمُ*: البالغ أقصى درجات الكمال والجلال
31. *الْغَفُورُ*: الساتر للذنوب المتجاوز عنها
32. *الشَّكُورُ*: المجازي على القليل بالكثير
33. *الْعَلِيُّ* و *الْكَبِيرُ*: الأعلى قدراً ومكانة والأعظم شأناً
34. *الْحَفِيظُ*: الحافظ للكون ولأعمال العباد
35. *الْمُقِيتُ*: الموصل لكل مخلوق قوته
36. *الْحَسِيبُ*: الكافي لعباده المحاسب لهم
37. *الْجَلِيلُ*: العظيم القدر المتصف بصفات الجلال
38. *الْكَرِيمُ*: الكثير الخير الجواد المعطي
39. *الرَّقِيبُ*: المراقب لأحوال عباده لا يغيب عنه شيء
40. *الْمُجِيبُ*: المستجيب لدعاء الداعين
41. *الْوَاسِعُ*: الذي وسع رزقه وعلمه ورحمته كل شيء
42. *الْحَكِيمُ*: الواضع كل شيء في موضعه الصحيح
43. *الْوَدُودُ*: المحب لعباده الصالحين المتودد إليهم
44. *الْمَجِيدُ*: البالغ النهاية في الكرم والشرف
45. *الْبَاعِثُ*: الباعث للخلق يوم القيامة وللرسل
46. *الشَّهِيدُ*: الحاضر المطلع على كل شيء
47. *الْحَقُّ*: الثابت وجوده ووعده وقوله
48. *الْوَكِيلُ*: الكفيل بأرزاق الخلق ومدبر أمورهم
49. *الْقَوِيُّ* و *الْمَتِينُ*: صاحب القوة التامة التي لا تضعف
50. *الْوَلِيُّ*: الناصر والمحب لعباده المؤمنين
51. *الْحَمِيدُ*: المحمود على كل حال
52. *الْمُحْصِي*: المحيط بكل شيء عدداً وعلماً
53. *الْمُبْدِئُ* و *الْمُعِيدُ*: المبدئ للخلق والمعيد لهم بعد الموت
54. *الْمُحْيِي* و *الْمُمِيتُ*: واهب الحياة ومقدّر الموت
55. *الْحَيُّ* و *الْقَيُّومُ*: الباقي أبداً القائم على تدبير كل شيء
56. *الْوَاجِدُ* و *الْمَاجِدُ*: الغني الذي لا يفتقر والكثير الإحسان
57. *الْوَاحِدُ* و *الْأَحَدُ*: المتفرد بالألوهية لا شريك له
58. *الصَّمَدُ*: المقصود في الحوائج الغني عن كل أحد
59. *الْقَادِرُ* و *الْمُقْتَدِرُ*: التام القدرة على كل ممكن
60. *الْمُقَدِّمُ* و *الْمُؤَخِّرُ*: يقدّم ويؤخّر بحكمته
61. *الْأَوَّلُ* و *الْآخِرُ*: الذي ليس قبله شيء ولا بعده شيء
62. *الظَّاهِرُ* و *الْبَاطِنُ*: العالي فوق كل شيء والقريب العالم بالخفايا
63. *الْوَالِي*: المالك المتصرف في ملكه
64. *الْمُتَعَالِي*: المرتفع عن كل نقص
65. *الْبَرُّ*: الكثير الإحسان والرفق بعباده
66. *التَّوَّابُ*: القابل لتوبة عباده الموفق لها
67. *الْمُنْتَقِمُ*: المعاقب للطغاة والظالمين بعد الإنذار
68. *الْعَفُوُّ*: الماحي للذنوب المتجاوز عن السيئات
69. *الرَّءُوفُ*: شديد الرحمة واللطف
70. *مَالِكُ الْمُلْكِ*: المتصرف في ملكه بلا منازع
71. *ذُو الْجَلَالِ وَالْإِكْرَامِ*: مستحق التعظيم والإكرام
72. *الْمُقْسِطُ*: العادل في حكمه
73. *الْجَامِعُ*: الجامع للناس يوم الحساب
74. *الْغَنِيُّ* و *الْمُغْنِي*: المستغني عن خلقه والمغني لهم
75. *الْمَانِعُ*: المانع للأذى أو المعطي والمانع بحكمته
76. *الضَّارُّ* و *النَّافِعُ*: لا يقع ضر ولا نفع إلا بإذنه
77. *النُّورُ*: المنوّر للقلوب والسموات والأرض
78. *الْهَادِي*: المرشد لعباده إلى طريق الحق
79. *الْبَدِيعُ*: المبدع في خلقه بلا مثيل
80. *الْبَاقِي*: الدائم الذي لا يفنى
81. *الْوَارِثُ*: الباقي بعد فناء جميع الخلق
82. *الرَّشِيدُ*: المسدّد الحكيم في أفعاله
83. *الصَّبُورُ*: الذي يمهل العصاة ولا يعجل بالعقوبة`
	sendMessage(ctx, names99)
}

// HandleSeerah fetches a concise Seerah summary (or specific event) (.سيرة).
func HandleSeerah(ctx *BotContext) {
	trimmed := strings.TrimSpace(ctx.Text)
	arg := ""
	for _, p := range []string{".سيرة", ".السيرة"} {
		if strings.HasPrefix(strings.ToLower(trimmed), p) {
			arg = strings.TrimSpace(trimmed[len(p):])
			break
		}
	}

	if arg == "" {
		overview := `🌙 *ملخص من السيرة النبوية الشريفة:*

• *المولد:* وُلد النبي محمد ﷺ في مكة المكرمة عام الفيل (12 ربيع الأول).
• *البعثة:* نزل الوحي عليه ﷺ في غار حراء وعمره 40 عاماً.
• *الهجرة:* هاجر ﷺ من مكة إلى المدينة المنورة، وبُني المسجد النبوي وبدأ التاريخ الهجري.
• *أبرز الغزوات:* غزوة بدر الكبرى (2 هـ)، غزوة أحد (3 هـ)، غزوة الأحزاب/الخندق (5 هـ)، صلح الحديبية (6 هـ)، وفتح مكة (8 هـ).
• *حجة الوداع والوفاة:* حج ﷺ في السنة 10 هـ، وتوفي في المدينة المنورة عام 11 هـ.

💡 اكتب اسم أي حدث أو غزوة بعد الأمر للتفصيل، مثال:
.سيرة غزوة بدر أو .سيرة صلح الحديبية`
		sendMessage(ctx, overview)
		return
	}

	// Query Arabic Wikipedia specifically scoped to Seerah topic
	ctxCopy := *ctx
	ctxCopy.Text = ".ويكيبيديا " + arg
	HandleWikipedia(&ctxCopy)
}
