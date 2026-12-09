package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bregydoc/gtranslate"
	"github.com/jung-kurt/gofpdf"
	qrcode "github.com/skip2/go-qrcode"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/webp"
	"whatsapp-bot/internal/stickers"
)

// QuranSurahItem describes a Surah entry for Telegram menus.
type QuranSurahItem struct {
	Number int
	Arabic string
	En     string
	Ayahs  int
}

// FetchLyricsClean fetches song lyrics and optional iTunes cover URL from LRCLIB.
func FetchLyricsClean(query string) (title, artist, album, lyrics, coverURL string, err error) {
	entry, resolved, err := fetchLRCLibLyrics(query)
	if err != nil {
		return "", "", "", "", "", err
	}
	lyrics = strings.TrimSpace(entry.PlainLyrics)
	if lyrics == "" && entry.SyncedLyrics != "" {
		lyrics = stripSyncedTimestamps(entry.SyncedLyrics)
	}
	if lyrics == "" {
		if entry.Instrumental {
			lyrics = "هذا المقطع موسيقي بدون كلمات (Instrumental)."
		} else {
			return "", "", "", "", "", fmt.Errorf("لا توجد كلمات متاحة لهذه الأغنية")
		}
	}
	coverQuery := strings.TrimSpace(entry.ArtistName + " " + entry.TrackName)
	if coverQuery == "" {
		coverQuery = resolved
	}
	coverURL = fetchITunesCover(coverQuery)
	return entry.TrackName, entry.ArtistName, entry.AlbumName, lyrics, coverURL, nil
}

// FetchWikiClean fetches an Arabic (or fallback English) Wikipedia summary.
func FetchWikiClean(query string) (title, desc, extract, pageURL, thumbURL string, err error) {
	for _, lang := range []string{"ar", "en"} {
		t, sErr := searchWikiTitle(lang, query)
		if sErr != nil || t == "" {
			continue
		}
		sum, fErr := fetchWikiSummary(lang, t)
		if fErr != nil || sum == nil || strings.TrimSpace(sum.Extract) == "" {
			continue
		}
		return sum.Title, sum.Description, sum.Extract, sum.ContentURLs.Desktop.Page, sum.Thumbnail.Source, nil
	}
	return "", "", "", "", "", fmt.Errorf("لم يتم العثور على نتيجة في ويكيبيديا")
}

// SynthesizeTTSBytes converts text into MP3 audio bytes using Google TTS.
func SynthesizeTTSBytes(text string) ([]byte, error) {
	lang := detectTTSLanguage(text)
	chunks := splitTTSChunks(text, 180)
	if len(chunks) == 0 {
		return nil, fmt.Errorf("النص فارغ")
	}
	var combined bytes.Buffer
	for _, c := range chunks {
		b, err := fetchGoogleTTSChunk(c, lang)
		if err != nil {
			return nil, err
		}
		combined.Write(b)
	}
	if combined.Len() == 0 {
		return nil, fmt.Errorf("فشل توليد الصوت")
	}
	return combined.Bytes(), nil
}

// TranscribeMediaBytes converts voice/video bytes to text using configured STT providers (Gemini, Deepgram, Groq, OpenAI).
func TranscribeMediaBytes(rawMedia []byte, targetLang string) (string, error) {
	cands := resolveSTTCandidates()
	if len(cands) == 0 {
		return "", fmt.Errorf("ميزة التفريغ الصوتي تحتاج إضافة GEMINI_API_KEY أو DEEPGRAM_API_KEY في متغيرات السيرفر")
	}
	audioData, filename := convertToTranscribeMP3(rawMedia)

	var finalText string
	var statusCode int
	var errBody string
	var err error
	for _, c := range cands {
		switch c.provider {
		case "gemini":
			finalText, statusCode, errBody, err = transcribeWithGemini(c.apiKey, audioData, filename, targetLang)
		case "deepgram":
			finalText, statusCode, errBody, err = transcribeWithDeepgram(c.apiKey, audioData, targetLang)
		case "groq":
			finalText, statusCode, errBody, err = transcribeWithWhisperEndpoint("https://api.groq.com/openai/v1/audio/transcriptions", c.apiKey, "whisper-large-v3-turbo", audioData, filename, targetLang)
			if err != nil && statusCode == 400 {
				finalText, statusCode, errBody, err = transcribeWithWhisperEndpoint("https://api.groq.com/openai/v1/audio/transcriptions", c.apiKey, "whisper-large-v3", audioData, filename, targetLang)
			}
		case "openai":
			finalText, statusCode, errBody, err = transcribeWithWhisperEndpoint("https://api.openai.com/v1/audio/transcriptions", c.apiKey, "whisper-1", audioData, filename, targetLang)
		}
		if err == nil && strings.TrimSpace(finalText) != "" {
			return strings.TrimSpace(finalText), nil
		}
	}
	if err != nil {
		if len(errBody) > 150 {
			errBody = errBody[:150]
		}
		return "", fmt.Errorf("فشل التحويل (كود %d): %s", statusCode, errBody)
	}
	return "", fmt.Errorf("لم يتمكن النظام من فهم أي كلمات في المقطع")
}

// ApplyPixelArtBytes transforms an image into pixel art PNG bytes.
func ApplyPixelArtBytes(raw []byte, gridCols int) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	out := applyPixelArt(img, gridCols)
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ApplyPencilSketchBytes transforms an image into pencil sketch JPEG bytes.
func ApplyPencilSketchBytes(raw []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	out := applyPencilSketch(img)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 92}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// EncodeQRBytes encodes text/URL into a PNG QR code.
func EncodeQRBytes(content string) ([]byte, error) {
	return qrcode.Encode(content, qrcode.Medium, 512)
}

// DecodeQRBytes extracts all QR codes from an image.
func DecodeQRBytes(raw []byte) ([]string, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return decodeQRStrong(img), nil
}

// ShortenURLClean shortens a URL via public providers with SSRF guard.
func ShortenURLClean(raw string) (string, error) {
	return shortenURLWithProviders(raw)
}

// InspectURLClean inspects a URL without emojis for Telegram unshortener & safety reports.
func InspectURLClean(raw string, fullCheck bool) string {
	r := inspectLink(raw)
	var sb strings.Builder
	if fullCheck {
		sb.WriteString("[ فحص أمان الرابط ]\n")
	} else {
		sb.WriteString("[ كشف وجهة الرابط ]\n")
	}
	sb.WriteString("----------------------\n")
	sb.WriteString("الرابط الأصلي: " + r.OriginalURL + "\n")
	sb.WriteString("الوجهة النهائية: " + r.FinalURL + "\n")
	if r.PageTitle != "" {
		sb.WriteString("عنوان الصفحة: " + r.PageTitle + "\n")
	}
	if fullCheck && r.HTTPStatus > 0 {
		sb.WriteString(fmt.Sprintf("استجابة الخادم: HTTP %d\n", r.HTTPStatus))
	}
	if fullCheck && r.TLSValid {
		sb.WriteString(fmt.Sprintf("شهادة SSL: صالحة (%s - تنتهي %s)\n", r.TLSIssuer, r.TLSExpiry))
	}
	if len(r.Hops) > 1 {
		sb.WriteString(fmt.Sprintf("التحويلات (%d):\n", len(r.Hops)-1))
		for i, hop := range r.Hops {
			sb.WriteString(fmt.Sprintf("  %d. %s\n", i+1, hop))
		}
	}
	if r.PhishHit || r.RiskLevel == "danger" {
		sb.WriteString("\nتنبيه أمان: هذا الرابط يبدو مشبوهاً أو خطيراً.")
	} else if len(r.Warnings) > 0 {
		sb.WriteString("\nملاحظات:\n")
		for _, w := range r.Warnings {
			sb.WriteString("  - " + w + "\n")
		}
	}
	return strings.TrimSpace(sb.String())
}

// IdentifyAnimeFromBytes identifies an anime scene from image bytes.
func IdentifyAnimeFromBytes(raw []byte, filename string) string {
	traceRes, _ := queryTraceMoe(raw, filename)
	if len(traceRes) > 0 && traceRes[0].Similarity >= 0.85 {
		enTitle, arTitle := pickAnimeTitle(traceRes[0])
		ep := formatTraceEpisode(traceRes[0].Episode)
		ts := formatTimestamp(traceRes[0].From)
		var sb strings.Builder
		sb.WriteString("[ نتيجة التعرف على الأنمي ]\n----------------------\n")
		sb.WriteString("الاسم: " + enTitle + "\n")
		if arTitle != "" {
			sb.WriteString("بالعربي: " + arTitle + "\n")
		}
		if ep != "" {
			sb.WriteString("الحلقة: " + ep + "\n")
		}
		if ts != "" {
			sb.WriteString("الدقيقة: " + ts + "\n")
		}
		sb.WriteString(fmt.Sprintf("نسبة التطابق: %.1f%%", traceRes[0].Similarity*100))
		return sb.String()
	}
	sauceRes, _ := querySauceNAO(raw, filename, []int{21, 22})
	if len(sauceRes) > 0 && sauceRes[0].Similarity >= 65 {
		return fmt.Sprintf("[ نتيجة التعرف على الأنمي ]\n----------------------\nالاسم: %s\nنسبة التطابق: %.1f%%", sauceRes[0].Title, sauceRes[0].Similarity)
	}
	return "لم يتم التعرف على الأنمي بدقة. جرب لقطة واضحة بدون قص أو نصوص."
}

// IdentifySongFromBytes recognizes a song from audio/video bytes.
func IdentifySongFromBytes(raw []byte) string {
	tmp := fmt.Sprintf("/tmp/tg_song_%d.bin", time.Now().UnixNano())
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return "تعذر معالجة الملف الصوتي."
	}
	defer os.Remove(tmp)

	res, err := recognizeSongFromFile(context.Background(), tmp)
	if err != nil || res == nil || res.Track == nil {
		return "لم يتم التعرف على الأغنية. جرب مقطعاً أوضح."
	}
	track := res.Track
	album, released := extractTrackMetadata(track)
	var sb strings.Builder
	sb.WriteString("[ معلومات الأغنية ]\n----------------------\n")
	sb.WriteString("العنوان: " + track.Title + "\n")
	sb.WriteString("الفنان: " + track.Subtitle + "\n")
	if album != "" {
		sb.WriteString("الألبوم: " + album + "\n")
	}
	if released != "" {
		sb.WriteString("سنة الإصدار: " + released + "\n")
	}
	return strings.TrimSpace(sb.String())
}

// GetQuranJuzSurahs returns unique Surahs in a Juz (1..30).
func GetQuranJuzSurahs(juz int) ([]QuranSurahItem, error) {
	_, nums, err := fetchJuzSimple(juz)
	if err != nil {
		return nil, err
	}
	var out []QuranSurahItem
	for _, n := range nums {
		if m, ok := findSurah(strconv.Itoa(n)); ok {
			out = append(out, QuranSurahItem{Number: m.Number, Arabic: m.Arabic, En: m.En, Ayahs: m.Ayahs})
		}
	}
	return out, nil
}

// BuildSurahPDFBytes builds a clean PDF for a Surah by name or number.
func BuildSurahPDFBytes(query string) ([]byte, string, error) {
	meta, ok := findSurah(query)
	if !ok {
		return nil, "", fmt.Errorf("لم يتم العثور على السورة")
	}
	_, ayahs, err := fetchSurahSimple(meta.Number)
	if err != nil {
		return nil, "", err
	}
	blocks := [][2]string{{
		fmt.Sprintf("سورة %s (%d آية)", meta.Arabic, meta.Ayahs),
		formatSurahBody(meta.Number, ayahs),
	}}
	pdfBytes, err := buildArabicDocumentPDF("سورة "+meta.Arabic, fmt.Sprintf("%s — %d آية", meta.En, meta.Ayahs), blocks)
	if err != nil {
		return nil, "", err
	}
	return pdfBytes, fmt.Sprintf("سورة_%s.pdf", meta.Arabic), nil
}

// BuildJuzPDFBytes builds a PDF for an entire Juz (1..30).
func BuildJuzPDFBytes(juz int) ([]byte, string, error) {
	ayahs, _, err := fetchJuzSimple(juz)
	if err != nil {
		return nil, "", err
	}
	var blocks [][2]string
	curSurah := 0
	var curAyahs []quranAyah
	for _, a := range ayahs {
		if curSurah != 0 && a.Surah.Number != 0 && a.Surah.Number != curSurah {
			name := fmt.Sprintf("سورة %d", curSurah)
			if m, ok := findSurah(strconv.Itoa(curSurah)); ok {
				name = "سورة " + m.Arabic
			}
			blocks = append(blocks, [2]string{name, formatSurahBody(curSurah, curAyahs)})
			curAyahs = nil
		}
		if a.Surah.Number != 0 {
			curSurah = a.Surah.Number
		}
		curAyahs = append(curAyahs, a)
	}
	if len(curAyahs) > 0 {
		name := fmt.Sprintf("سورة %d", curSurah)
		if m, ok := findSurah(strconv.Itoa(curSurah)); ok {
			name = "سورة " + m.Arabic
		}
		blocks = append(blocks, [2]string{name, formatSurahBody(curSurah, curAyahs)})
	}
	pdfBytes, err := buildArabicDocumentPDF(fmt.Sprintf("الجزء %d من القرآن الكريم", juz), "القرآن الكريم — التلاوة والطباعة", blocks)
	if err != nil {
		return nil, "", err
	}
	return pdfBytes, fmt.Sprintf("الجزء_%d.pdf", juz), nil
}

// FetchTafsirClean fetches Al-Muyassar tafsir for a Surah or Surah+Ayah.
func FetchTafsirClean(query string) (string, error) {
	fields := strings.Fields(strings.TrimSpace(query))
	if len(fields) == 0 {
		return "", fmt.Errorf("اكتب اسم السورة ورقم الآية (مثال: /tafsir الإخلاص 1)")
	}
	ayahNum := 0
	surahQuery := strings.Join(fields, " ")
	if len(fields) >= 2 {
		if n, err := strconv.Atoi(fields[len(fields)-1]); err == nil && n > 0 {
			ayahNum = n
			surahQuery = strings.Join(fields[:len(fields)-1], " ")
		}
	}
	meta, ok := findSurah(surahQuery)
	if !ok {
		return "", fmt.Errorf("لم يتم العثور على السورة: %s", surahQuery)
	}
	if ayahNum > 0 {
		apiURL := fmt.Sprintf("https://api.alquran.cloud/v1/ayah/%d:%d/editions/quran-simple-clean,ar.muyassar", meta.Number, ayahNum)
		resp, err := quranHTTP.Get(apiURL)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		var res struct {
			Code int `json:"code"`
			Data []struct {
				Text string `json:"text"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil || res.Code != 200 || len(res.Data) < 2 {
			return "", fmt.Errorf("تعذر جلب تفسير الآية")
		}
		return fmt.Sprintf("[ التفسير الميسر — %s (%d:%d) ]\n----------------------\nالآية:\n%s\n\nالتفسير:\n%s", meta.Arabic, meta.Number, ayahNum, res.Data[0].Text, res.Data[1].Text), nil
	}

	apiURL := fmt.Sprintf("https://api.alquran.cloud/v1/surah/%d/ar.muyassar", meta.Number)
	resp, err := quranHTTP.Get(apiURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var res struct {
		Code int `json:"code"`
		Data struct {
			Ayahs []struct {
				NumberInSurah int    `json:"numberInSurah"`
				Text          string `json:"text"`
			} `json:"ayahs"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil || res.Code != 200 {
		return "", fmt.Errorf("تعذر جلب تفسير السورة")
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[ التفسير الميسر — سورة %s ]\n----------------------\n", meta.Arabic))
	for _, a := range res.Data.Ayahs {
		sb.WriteString(fmt.Sprintf("(%d) %s\n\n", a.NumberInSurah, a.Text))
		if sb.Len() > 3600 {
			sb.WriteString("... (لطول السورة، حدد رقم الآية مثل: /tafsir البقرة 255)")
			break
		}
	}
	return strings.TrimSpace(sb.String()), nil
}

// FetchWeatherClean returns formatted weather info without emojis.
func FetchWeatherClean(city string) (string, error) {
	lat, lon, err := getCoordinates(city)
	if err != nil {
		return "", fmt.Errorf("لم يتم العثور على المدينة: %s", city)
	}
	apiURL := fmt.Sprintf("https://api.open-meteo.com/v1/forecast?latitude=%f&longitude=%f&current=temperature_2m,apparent_temperature,wind_speed_10m,relative_humidity_2m,precipitation_probability,weather_code", lat, lon)
	resp, err := http.Get(apiURL)
	if err != nil || resp.StatusCode != 200 {
		return "", fmt.Errorf("تعذر جلب بيانات الطقس")
	}
	defer resp.Body.Close()
	var w OpenMeteoResponse
	if err := json.NewDecoder(resp.Body).Decode(&w); err != nil {
		return "", err
	}
	c := w.Current
	return fmt.Sprintf("[ حالة الطقس — %s ]\n----------------------\nالحرارة: %.1f°C (المحسوسة: %.1f°C)\nالوصف: %s\nالرطوبة: %.0f%%\nاحتمال المطر: %.0f%%\nالرياح: %.1f كم/س",
		city, c.Temperature2m, c.ApparentTemperature, getWeatherDescription(c.WeatherCode), c.RelativeHumidity2m, c.PrecipitationProbability, c.WindSpeed10m), nil
}

// FetchPrayerClean returns prayer times for a city via Aladhan API without emojis.
func FetchPrayerClean(city string) (string, error) {
	apiURL := "https://api.aladhan.com/v1/timingsByAddress?address=" + url.QueryEscape(city) + "&method=4"
	resp, err := http.Get(apiURL)
	if err != nil || resp.StatusCode != 200 {
		return "", fmt.Errorf("تعذر جلب مواقيت الصلاة")
	}
	defer resp.Body.Close()
	var res struct {
		Code int `json:"code"`
		Data struct {
			Timings map[string]string `json:"timings"`
			Date    struct {
				Readable string `json:"readable"`
			} `json:"date"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil || res.Code != 200 {
		return "", fmt.Errorf("لم يتم العثور على المدينة")
	}
	t := res.Data.Timings
	return fmt.Sprintf("[ مواقيت الصلاة — %s ]\n----------------------\nالتاريخ: %s\nالفجر: %s\nالشروق: %s\nالظهر: %s\nالعصر: %s\nالمغرب: %s\nالعشاء: %s",
		city, res.Data.Date.Readable, t["Fajr"], t["Sunrise"], t["Dhuhr"], t["Asr"], t["Maghrib"], t["Isha"]), nil
}

// TranslateText translates text into targetLang ("ar", "en", etc.).
func TranslateText(text, targetLang string) (string, error) {
	return gtranslate.TranslateWithParams(text, gtranslate.TranslationParams{
		From: "auto",
		To:   targetLang,
	})
}

// FetchAsmaAlHusnaClean returns Asma Al-Husna without emojis.
func FetchAsmaAlHusnaClean() string {
	return `[ أسماء الله الحسنى ومعانيها ]
----------------------
1. الرحمن: ذو الرحمة الواسعة لجميع خلقه
2. الرحيم: الموصل رحمته للمؤمنين
3. الملك: المالك لكل شيء المتصرف في الكون
4. القدوس: المنزه عن كل نقص وعيب
5. السلام: السالم من كل عيب وناشر الأمان
6. المؤمن: المصدق لرسله والواهب للأمن
7. المهيمن: الرقيب الحافظ لكل شيء
8. العزيز: القوي الغالب الذي لا يقهر
9. الجبار: القاهر الذي يجبر الكسير
10. المتكبر: المتعالي عن صفات الخلق
11. الخالق: المبدع للكون من العدم
12. البارئ: الموجد للخلق بلا مثال سابق
13. المصور: المعطي لكل مخلوق صورته الخاصة
14. الغفار: كثير المغفرة والستر لذنوب عباده
15. القهار: الغالب لكل شيء الخاضع له الكل
16. الوهاب: كثير العطاء بلا مقابل
17. الرزاق: المتكفل بأرزاق جميع المخلوقات
18. الفتاح: الفاتح لأبواب الرحمة والرزق والحكم بالحق
19. العليم: المحيط علمه بكل ظاهر وباطن
20. القابض والباسط: يقبض الرزق ويبسطه بحكمته
21. الخافض والرافع: يخفض الظالمين ويرفع المؤمنين
22. المعز والمذل: يهب العزة لمن يشاء ويذل من يشاء
23. السميع: السامع لجميع الأصوات والنجوى
24. البصير: المبصر لكل شيء وإن دق
25. الحكم والعدل: الحاكم العدل المنزه عن الظلم
26. اللطيف الخبير: البر بعباده العالم ببواطن الأمور
27. الحليم العظيم: الذي لا يعاجل بالعقوبة البالغ أقصى الكمال
28. الغفور الشكور: الساتر للذنوب المجازي على القليل بالكثير
29. العلي الكبير: الأعلى قدراً والأعظم شأناً
30. الحفيظ المقيت الحسيب: الحافظ للكون الكافي لعباده
31. الجليل الكريم الرقيب المجيب: عظيم القدر مجيب الدعاء
32. الواسع الحكيم الودود المجيد: الذي وسعت رحمته كل شيء
33. الباعث الشهيد الحق الوكيل: باعث الخلق المطلع المدبر
34. القوي المتين الولي الحميد: صاحب القوة التامة المحمود على كل حال
35. المحصي المبدئ المعيد المحيي المميت الحي القيوم
36. الواجد الماجد الواحد الأحد الصمد القادر المقتدر
37. المقدم المؤخر الأول الآخر الظاهر الباطن الوالي المتعالي
38. البر التواب المنتقم العفو الرؤوف مالك الملك ذو الجلال والإكرام
39. المقسط الجامع الغني المغني المانع الضار النافع
40. النور الهادي البديع الباقي الوارث الرشيد الصبور`
}

// FetchSeerahClean returns Seerah overview or specific battle/event summary from Wikipedia without emojis.
func FetchSeerahClean(arg string) (string, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return `[ ملخص السيرة النبوية الشريفة ]
----------------------
• المولد: ولد النبي محمد صلى الله عليه وسلم في مكة المكرمة عام الفيل (12 ربيع الأول).
• البعثة: نزل الوحي في غار حراء وعمره 40 عاماً.
• الهجرة: هاجر من مكة إلى المدينة المنورة وبني المسجد النبوي.
• أبرز الغزوات: بدر الكبرى (2 هـ)، أحد (3 هـ)، الخندق (5 هـ)، صلح الحديبية (6 هـ)، فتح مكة (8 هـ).
• حجة الوداع والوفاة: حج سنة 10 هـ وتوفي بالمدينة سنة 11 هـ.

للتفصيل اكتب اسم الحدث بعد الأمر، مثال: /seerah غزوة بدر`, nil
	}
	title, _, extract, pageURL, _, err := FetchWikiClean(arg)
	if err != nil {
		return "", err
	}
	res := fmt.Sprintf("[ %s ]\n----------------------\n%s", title, extract)
	if pageURL != "" {
		res += "\n\nالرابط: " + pageURL
	}
	return res, nil
}

// FetchCurrentTimeClean fetches current local time for a city via Aladhan timezone metadata.
func FetchCurrentTimeClean(city string) (string, error) {
	apiURL := "https://api.aladhan.com/v1/timingsByAddress?address=" + url.QueryEscape(city) + "&method=4"
	resp, err := http.Get(apiURL)
	if err != nil || resp.StatusCode != 200 {
		return "", fmt.Errorf("تعذر جلب التوقيت للمدينة: %s", city)
	}
	defer resp.Body.Close()
	var res struct {
		Code int `json:"code"`
		Data struct {
			Meta struct {
				Timezone string `json:"timezone"`
			} `json:"meta"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil || res.Code != 200 || res.Data.Meta.Timezone == "" {
		return "", fmt.Errorf("لم يتم العثور على المنطقة الزمنية لـ: %s", city)
	}
	loc, err := time.LoadLocation(res.Data.Meta.Timezone)
	if err != nil {
		return "", err
	}
	now := time.Now().In(loc)
	return fmt.Sprintf("[ الوقت الحالي — %s ]\n----------------------\nالمنطقة الزمنية: %s\nالساعة: %s\nالتاريخ: %s",
		city, res.Data.Meta.Timezone, now.Format("03:04:05 PM (15:04)"), now.Format("2006-01-02")), nil
}

// FormatFontListClean returns available English stylized font indices.
func FormatFontListClean() string {
	var sb strings.Builder
	sb.WriteString("[ قائمة الخطوط المتاحة ]\n----------------------\n")
	for i, fs := range FontStyles {
		sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, fs.Name))
	}
	sb.WriteString("\nللاستخدام: /font [رقم] [النص الإنجليزي]")
	return sb.String()
}

// ApplyFontClean applies a 1-based font style index to English text.
func ApplyFontClean(idx int, text string) (string, error) {
	if idx < 1 || idx > len(FontStyles) {
		return "", fmt.Errorf("رقم الخط غير صحيح (اختر من 1 إلى %d)", len(FontStyles))
	}
	return ApplyFont(text, idx-1), nil
}

// IdentifyMangaFromBytes identifies manga/manhwa panels via SauceNAO without emojis.
func IdentifyMangaFromBytes(raw []byte, filename string) string {
	res, err := querySauceNAO(raw, filename, []int{37, 371, 38, 9})
	if err != nil || len(res) == 0 {
		return "لم يتم التعرف على المانجا بدقة. جرب صفحة أوضح."
	}
	top := res[0]
	var sb strings.Builder
	sb.WriteString("[ نتيجة التعرف على المانجا ]\n----------------------\n")
	if top.Title != "" {
		sb.WriteString("العنوان: " + top.Title + "\n")
	} else if top.Material != "" {
		sb.WriteString("العنوان: " + top.Material + "\n")
	}
	if top.SourceName != "" {
		sb.WriteString("المصدر: " + top.SourceName + "\n")
	}
	sb.WriteString(fmt.Sprintf("نسبة التطابق: %.1f%%", top.Similarity))
	if len(top.Links) > 0 {
		sb.WriteString("\nالرابط: " + top.Links[0])
	}
	return sb.String()
}

// ExtractMP3FromVideoBytes converts video/audio bytes to MP3 using ffmpeg.
func ExtractMP3FromVideoBytes(raw []byte) ([]byte, error) {
	ts := time.Now().UnixNano()
	inPath := fmt.Sprintf("/tmp/tg_mp3_in_%d.mp4", ts)
	outPath := fmt.Sprintf("/tmp/tg_mp3_out_%d.mp3", ts)
	defer os.Remove(inPath)
	defer os.Remove(outPath)
	if err := os.WriteFile(inPath, raw, 0644); err != nil {
		return nil, err
	}
	out, err := exec.Command(ffmpegBin(), "-y", "-i", inPath, "-vn", "-acodec", "libmp3lame", "-q:a", "2", outPath).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("فشل التحويل: %s", string(out))
	}
	return os.ReadFile(outPath)
}

// MuteVideoBytes strips audio from a video file without re-encoding video.
func MuteVideoBytes(raw []byte) ([]byte, error) {
	ts := time.Now().UnixNano()
	inPath := fmt.Sprintf("/tmp/tg_mute_in_%d.mp4", ts)
	outPath := fmt.Sprintf("/tmp/tg_mute_out_%d.mp4", ts)
	defer os.Remove(inPath)
	defer os.Remove(outPath)
	if err := os.WriteFile(inPath, raw, 0644); err != nil {
		return nil, err
	}
	out, err := exec.Command(ffmpegBin(), "-y", "-i", inPath, "-c:v", "copy", "-an", outPath).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("فشل كتم الفيديو: %s", string(out))
	}
	return os.ReadFile(outPath)
}

// SeparateKaraokeBytes creates karaoke (music-only) or acapella (vocals-only) audio using ffmpeg stereotools.
func SeparateKaraokeBytes(raw []byte, vocalsOnly bool) ([]byte, error) {
	ts := time.Now().UnixNano()
	inPath := fmt.Sprintf("/tmp/tg_kar_in_%d.bin", ts)
	outPath := fmt.Sprintf("/tmp/tg_kar_out_%d.mp3", ts)
	defer os.Remove(inPath)
	defer os.Remove(outPath)
	if err := os.WriteFile(inPath, raw, 0644); err != nil {
		return nil, err
	}
	filter := "stereotools=mlev=0.015625" // center-channel attenuation for instrumental/karaoke
	if vocalsOnly {
		filter = "pan=stereo|c0=c0-c1|c1=c1-c0,highpass=f=200,lowpass=f=4000"
	}
	out, err := exec.Command(ffmpegBin(), "-y", "-i", inPath, "-vn", "-af", filter, "-acodec", "libmp3lame", "-q:a", "2", outPath).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("فشل فصل الصوت: %s", string(out))
	}
	return os.ReadFile(outPath)
}

// ImageBytesToPDF converts an image into a clean A4 PDF document.
func ImageBytesToPDF(imgBytes []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(imgBytes))
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(format)
	if ext != "jpeg" && ext != "jpg" && ext != "png" {
		img, _, dErr := image.Decode(bytes.NewReader(imgBytes))
		if dErr != nil {
			return nil, dErr
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
			return nil, err
		}
		imgBytes = buf.Bytes()
		ext = "jpg"
	}
	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.AddPage()
	opts := gofpdf.ImageOptions{ImageType: strings.ToUpper(ext)}
	if opts.ImageType == "JPEG" {
		opts.ImageType = "JPG"
	}
	pageW, pageH := 190.0, 277.0
	ratio := float64(cfg.Height) / float64(cfg.Width)
	w := pageW
	h := w * ratio
	if h > pageH {
		h = pageH
		w = h / ratio
	}
	pdf.RegisterImageOptionsReader("img0", opts, bytes.NewReader(imgBytes))
	pdf.ImageOptions("img0", (210-w)/2, (297-h)/2, w, h, false, opts, 0, "")
	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// CreateTempMailClean generates a temporary disposable email using mail.tm.
func CreateTempMailClean() (string, string, error) {
	client := &http.Client{Timeout: 12 * time.Second}
	domResp, err := client.Get("https://api.mail.tm/domains")
	if err != nil {
		return "", "", err
	}
	defer domResp.Body.Close()
	var domData struct {
		Members []struct {
			Domain string `json:"domain"`
		} `json:"hydra:member"`
	}
	if err := json.NewDecoder(domResp.Body).Decode(&domData); err != nil || len(domData.Members) == 0 {
		return "", "", fmt.Errorf("تعذر جلب نطاقات البريد المؤقت")
	}
	addr := fmt.Sprintf("bm%s@%s", randomHex(5), domData.Members[0].Domain)
	pass := randomHex(8)

	accBody, _ := json.Marshal(map[string]string{"address": addr, "password": pass})
	accResp, err := client.Post("https://api.mail.tm/accounts", "application/json", bytes.NewReader(accBody))
	if err != nil {
		return "", "", err
	}
	accResp.Body.Close()

	tokResp, err := client.Post("https://api.mail.tm/token", "application/json", bytes.NewReader(accBody))
	if err != nil {
		return "", "", err
	}
	defer tokResp.Body.Close()
	var tokData struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&tokData); err != nil || tokData.Token == "" {
		return "", "", fmt.Errorf("تعذر تفعيل البريد المؤقت")
	}
	return addr, tokData.Token, nil
}

// CheckTempMailInboxClean fetches the latest emails in a mail.tm temporary inbox without emojis.
func CheckTempMailInboxClean(token string) (string, error) {
	req, err := http.NewRequest("GET", "https://api.mail.tm/messages", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var listResp mailTmMessagesResp
	if err := json.NewDecoder(resp.Body).Decode(&listResp); err != nil {
		return "", err
	}
	if len(listResp.Members) == 0 {
		return "صندوق الوارد فارغ حالياً. انتظر بضع ثوانٍ واضغط تحديث.", nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[ صندوق الوارد (%d رسائل) ]\n----------------------\n", len(listResp.Members)))
	for i, m := range listResp.Members {
		if i >= 5 {
			break
		}
		body := m.Intro
		detReq, _ := http.NewRequest("GET", "https://api.mail.tm/messages/"+m.ID, nil)
		detReq.Header.Set("Authorization", "Bearer "+token)
		if dResp, dErr := client.Do(detReq); dErr == nil {
			var detail mailTmMessageDetail
			if json.NewDecoder(dResp.Body).Decode(&detail) == nil && strings.TrimSpace(detail.Text) != "" {
				body = strings.TrimSpace(detail.Text)
			}
			dResp.Body.Close()
		}
		if len([]rune(body)) > 400 {
			body = string([]rune(body)[:400]) + "..."
		}
		from := m.From.Address
		if m.From.Name != "" {
			from = m.From.Name + " (" + m.From.Address + ")"
		}
		sb.WriteString(fmt.Sprintf("%d. من: %s\nالموضوع: %s\n%s\n\n", i+1, from, m.Subject, body))
	}
	return strings.TrimSpace(sb.String()), nil
}

// WikiCandidate represents an alternative Wikipedia article match.
type WikiCandidate struct {
	Title string
	Lang  string
}

// WikiRichResult holds detailed Wikipedia article info plus high-res image and related article titles.
type WikiRichResult struct {
	Title        string
	Lang         string
	Extract      string
	PageURL      string
	ThumbURL     string
	Alternatives []WikiCandidate
}

// FetchWikiRich searches Arabic then English Wikipedia with up to 5 candidates, skips disambiguation stubs, and fetches a rich extract.
func FetchWikiRich(query, forceLang, exactTitle string) (*WikiRichResult, error) {
	tryLang := func(lang, q, directTitle string) (*WikiRichResult, error) {
		chosenTitle := directTitle
		var alts []WikiCandidate
		if chosenTitle == "" {
			u := fmt.Sprintf("https://%s.wikipedia.org/w/api.php?action=query&list=search&srsearch=%s&srlimit=5&format=json", lang, url.QueryEscape(q))
			req, _ := http.NewRequest("GET", u, nil)
			req.Header.Set("User-Agent", "BaymaxBot-Wiki/2.0")
			resp, err := wikiHTTP.Do(req)
			if err != nil {
				return nil, err
			}
			var sr struct {
				Query struct {
					Search []struct {
						Title   string `json:"title"`
						Snippet string `json:"snippet"`
					} `json:"search"`
				} `json:"query"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&sr)
			resp.Body.Close()
			if len(sr.Query.Search) == 0 {
				return nil, fmt.Errorf("not found")
			}
			for _, item := range sr.Query.Search {
				low := strings.ToLower(item.Title + " " + item.Snippet)
				isDisambig := strings.Contains(item.Title, "(توضيح)") || strings.Contains(low, "(disambiguation)") || strings.Contains(low, "قد يقصد")
				if chosenTitle == "" && !isDisambig {
					chosenTitle = item.Title
				} else if item.Title != chosenTitle {
					alts = append(alts, WikiCandidate{Title: item.Title, Lang: lang})
				}
			}
			if chosenTitle == "" {
				chosenTitle = sr.Query.Search[0].Title
			}
		}

		apiURL := fmt.Sprintf("https://%s.wikipedia.org/w/api.php?action=query&prop=extracts|pageimages|info&inprop=url&exintro=1&explaintext=1&exchars=1600&pithumbsize=1000&redirects=1&titles=%s&format=json", lang, url.QueryEscape(chosenTitle))
		req, _ := http.NewRequest("GET", apiURL, nil)
		req.Header.Set("User-Agent", "BaymaxBot-Wiki/2.0")
		resp, err := wikiHTTP.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		var pr struct {
			Query struct {
				Pages map[string]struct {
					Title     string `json:"title"`
					Extract   string `json:"extract"`
					FullURL   string `json:"fullurl"`
					Thumbnail struct {
						Source string `json:"source"`
					} `json:"thumbnail"`
				} `json:"pages"`
			} `json:"query"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
			return nil, err
		}
		for pageID, p := range pr.Query.Pages {
			if pageID == "-1" || strings.TrimSpace(p.Extract) == "" {
				continue
			}
			extract := strings.TrimSpace(p.Extract)
			if lang == "en" {
				if tr := translateSafe(extract, "ar"); tr != "" {
					extract = tr
				}
			}
			return &WikiRichResult{
				Title:        p.Title,
				Lang:         lang,
				Extract:      extract,
				PageURL:      p.FullURL,
				ThumbURL:     p.Thumbnail.Source,
				Alternatives: alts,
			}, nil
		}
		return nil, fmt.Errorf("empty page")
	}

	if exactTitle != "" && forceLang != "" {
		return tryLang(forceLang, exactTitle, exactTitle)
	}
	if res, err := tryLang("ar", query, ""); err == nil {
		return res, nil
	}
	if res, err := tryLang("en", query, ""); err == nil {
		return res, nil
	}
	return nil, fmt.Errorf("لم يتم العثور على مقالة مناسبة في ويكيبيديا")
}

// decodeImageFlexible decodes JPEG/PNG/GIF/WEBP images cleanly.
func decodeImageFlexible(raw []byte) (image.Image, error) {
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
		return img, nil
	}
	return webp.Decode(bytes.NewReader(raw))
}

// fit512Transparent scales an image to fit within 512x512 preserving aspect ratio on transparent RGBA.
func fit512Transparent(src image.Image) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	nw, nh := 512, 512
	if w >= h && w > 0 {
		nh = int(math.Max(1, math.Round(float64(h)*512.0/float64(w))))
	} else if h > 0 {
		nw = int(math.Max(1, math.Round(float64(w)*512.0/float64(h))))
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Over, nil)
	return dst
}

// StickerPackPNG512 encodes any image/sticker bytes to a <=512px PNG valid for Telegram Sticker Sets.
func StickerPackPNG512(raw []byte) ([]byte, error) {
	img, err := decodeImageFlexible(raw)
	if err != nil {
		return nil, err
	}
	rgba := fit512Transparent(img)
	var buf bytes.Buffer
	if err := png.Encode(&buf, rgba); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// StickerToPNGBytes converts a Telegram/WhatsApp sticker (.webp/png/jpg) to PNG photo bytes.
func StickerToPNGBytes(raw []byte) ([]byte, error) {
	img, err := decodeImageFlexible(raw)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// CircleStickerBytes crops an image to a smooth 512x512 circle and encodes WebP sticker bytes.
func CircleStickerBytes(raw []byte) ([]byte, error) {
	img, err := decodeImageFlexible(raw)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	side := b.Dx()
	if b.Dy() < side {
		side = b.Dy()
	}
	sx := b.Min.X + (b.Dx()-side)/2
	sy := b.Min.Y + (b.Dy()-side)/2
	cropRect := image.Rect(sx, sy, sx+side, sy+side)

	scaled := image.NewRGBA(image.Rect(0, 0, 512, 512))
	xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), img, cropRect, xdraw.Over, nil)

	const center = 255.5
	const radius = 252.0
	for y := 0; y < 512; y++ {
		for x := 0; x < 512; x++ {
			dx := float64(x) - center
			dy := float64(y) - center
			dist := math.Sqrt(dx*dx + dy*dy)
			if dist > radius+1.5 {
				scaled.SetRGBA(x, y, color.RGBA{})
			} else if dist > radius-0.5 {
				alphaScale := 1.0 - (dist-(radius-0.5))/2.0
				if alphaScale < 0 {
					alphaScale = 0
				}
				c := scaled.RGBAAt(x, y)
				c.A = uint8(float64(c.A) * alphaScale)
				scaled.SetRGBA(x, y, c)
			}
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, scaled); err != nil {
		return nil, err
	}
	return stickers.GenerateSticker(pngBuf.Bytes(), false, "BAYMAX", "Circle")
}

// TransparentBGStickerBytes flood-fills matching border background color to transparent alpha and produces a WebP sticker.
func TransparentBGStickerBytes(raw []byte) ([]byte, error) {
	img, err := decodeImageFlexible(raw)
	if err != nil {
		return nil, err
	}
	rgba := fit512Transparent(img)
	b := rgba.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 4 || h < 4 {
		return nil, fmt.Errorf("صورة صغيرة جداً")
	}

	// Sample 4 corners to detect dominant uniform background
	corners := [4]color.RGBA{
		rgba.RGBAAt(0, 0),
		rgba.RGBAAt(w-1, 0),
		rgba.RGBAAt(0, h-1),
		rgba.RGBAAt(w-1, h-1),
	}
	var sumR, sumG, sumB int
	for _, c := range corners {
		sumR += int(c.R)
		sumG += int(c.G)
		sumB += int(c.B)
	}
	bgR, bgG, bgB := sumR/4, sumG/4, sumB/4

	visited := make([]bool, w*h)
	queue := make([]int, 0, w*4)
	pushIfMatch := func(x, y int) {
		if x < 0 || x >= w || y < 0 || y >= h {
			return
		}
		idx := y*w + x
		if visited[idx] {
			return
		}
		c := rgba.RGBAAt(x, y)
		dr := int(c.R) - bgR
		dg := int(c.G) - bgG
		db := int(c.B) - bgB
		dist := math.Sqrt(float64(dr*dr + dg*dg + db*db))
		if dist <= 52.0 {
			visited[idx] = true
			queue = append(queue, idx)
		}
	}

	for x := 0; x < w; x++ {
		pushIfMatch(x, 0)
		pushIfMatch(x, h-1)
	}
	for y := 0; y < h; y++ {
		pushIfMatch(0, y)
		pushIfMatch(w-1, y)
	}
	for head := 0; head < len(queue); head++ {
		idx := queue[head]
		x, y := idx%w, idx/w
		rgba.SetRGBA(x, y, color.RGBA{})
		pushIfMatch(x+1, y)
		pushIfMatch(x-1, y)
		pushIfMatch(x, y+1)
		pushIfMatch(x, y-1)
	}

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, rgba); err != nil {
		return nil, err
	}
	return stickers.GenerateSticker(pngBuf.Bytes(), false, "BAYMAX", "Cutout")
}

// MangaCandidate represents a Manga/Manhwa search result from MangaDex or MangaPill.
type MangaCandidate struct {
	Source   string // "mangadex" or "mangapill"
	ID       string
	Title    string
	Status   string
	Year     int
	CoverURL string
}

// MangaChapterCandidate represents a chapter entry with source & backup scanlations.
type MangaChapterCandidate struct {
	Source    string // "mangadex" or "mangapill"
	ID        string
	BackupIDs []string
	Chapter   string
	Title     string
	Lang      string
	Pages     int
}

var (
	reMPCard    = regexp.MustCompile(`(?is)href="(/manga/\d+/[^"]+)"[^>]*>.*?<div[^>]*class="[^"]*font-black[^"]*"[^>]*>([^<]+)</div>`)
	reMPCover   = regexp.MustCompile(`(?is)href="(/manga/\d+/[^"]+)"[^>]*>.*?data-src="([^"]+)"`)
	reMPChapter = regexp.MustCompile(`(?is)<a[^>]+href="(/chapters/[^"]+)"[^>]*>([^<]+)</a>`)
	reMPPageImg = regexp.MustCompile(`data-src="(https?://[^"]+)"`)

	reWCCard    = regexp.MustCompile(`(?is)<a[^>]+href="(https://weebcentral\.com/series/([A-Z0-9]+)/[^"]+)"[^>]*>.*?<img[^>]+src="([^"]+)"[^>]+alt="([^"]+?)\s+cover"`)
	reWCChapter = regexp.MustCompile(`(?is)href="(/chapters/[A-Z0-9]+)"[^>]*>.*?<span[^>]*class=""[^>]*>([^<]+)</span>`)
	reWCPageImg = regexp.MustCompile(`(?is)<img[^>]+src="(https?://[^"]+)"`)

	reTXCard    = regexp.MustCompile(`(?is)<a[^>]+href="https://(?:olympustaff|fareeqx)\.com/series/([^"/\s]+)"[^>]*>.*?<img[^>]+src="([^"]+)"[^>]*alt="([^"]+)"`)
	reTXPageImg = regexp.MustCompile(`(?is)src="(https://cdn\.(?:olympustaff|fareeqx)\.com/uploads/[^"]+)"`)
)

func searchTeamX(query string) []MangaCandidate {
	u := "https://fareeqx.com/ajax/search?keyword=" + url.QueryEscape(query)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	var out []MangaCandidate
	seen := make(map[string]bool)
	for _, m := range reTXCard.FindAllStringSubmatch(string(body), -1) {
		slug := strings.TrimSpace(m[1])
		cover := strings.TrimSpace(m[2])
		title := html.UnescapeString(strings.TrimSpace(m[3]))
		if slug == "" || title == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		out = append(out, MangaCandidate{
			Source:   "teamx",
			ID:       slug,
			Title:    title,
			Status:   "Team-X (عربي)",
			CoverURL: cover,
		})
		if len(out) >= 6 {
			break
		}
	}
	return out
}

func searchWeebCentral(query string) []MangaCandidate {
	u := "https://weebcentral.com/search/data?text=" + url.QueryEscape(query) + "&sort=Best+Match&order=Descending&official=Any&anime=Any&adult=Any&display_mode=Full+Display"
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	req.Header.Set("HX-Request", "true")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	var out []MangaCandidate
	seen := make(map[string]bool)
	for _, m := range reWCCard.FindAllStringSubmatch(string(body), -1) {
		seriesID := strings.TrimSpace(m[2])
		cover := strings.TrimSpace(m[3])
		title := html.UnescapeString(strings.TrimSpace(m[4]))
		if seriesID == "" || title == "" || seen[seriesID] {
			continue
		}
		seen[seriesID] = true
		out = append(out, MangaCandidate{
			Source:   "weebcentral",
			ID:       seriesID,
			Title:    title,
			Status:   "WeebCentral",
			CoverURL: cover,
		})
		if len(out) >= 6 {
			break
		}
	}
	return out
}

func searchMangaPill(query string) []MangaCandidate {
	u := "https://mangapill.com/search?q=" + url.QueryEscape(query)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	htmlStr := string(body)

	covers := make(map[string]string)
	for _, m := range reMPCover.FindAllStringSubmatch(htmlStr, -1) {
		covers[m[1]] = m[2]
	}

	var out []MangaCandidate
	seen := make(map[string]bool)
	for _, m := range reMPCard.FindAllStringSubmatch(htmlStr, -1) {
		path := strings.TrimSpace(m[1])
		title := strings.TrimSpace(m[2])
		if path == "" || title == "" || seen[path] {
			continue
		}
		seen[path] = true
		out = append(out, MangaCandidate{
			Source:   "mangapill",
			ID:       path,
			Title:    title,
			Status:   "MangaPill",
			CoverURL: covers[path],
		})
		if len(out) >= 6 {
			break
		}
	}
	return out
}

func searchMangaDex(query string) []MangaCandidate {
	apiURL := fmt.Sprintf(
		"https://api.mangadex.org/manga?title=%s&limit=8&includes[]=cover_art&contentRating[]=safe&contentRating[]=suggestive&contentRating[]=erotica&order[followedCount]=desc",
		url.QueryEscape(query),
	)
	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "BaymaxBot/2.0")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil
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
			Relationships []struct {
				Type       string `json:"type"`
				Attributes struct {
					FileName string `json:"fileName"`
				} `json:"attributes"`
			} `json:"relationships"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil
	}
	var out []MangaCandidate
	for _, d := range parsed.Data {
		cover := ""
		for _, rel := range d.Relationships {
			if rel.Type == "cover_art" && rel.Attributes.FileName != "" {
				cover = fmt.Sprintf("https://uploads.mangadex.org/covers/%s/%s.512.jpg", d.ID, rel.Attributes.FileName)
				break
			}
		}
		out = append(out, MangaCandidate{
			Source:   "mangadex",
			ID:       d.ID,
			Title:    pickMangaTitle(d.Attributes),
			Status:   d.Attributes.Status,
			Year:     d.Attributes.Year,
			CoverURL: cover,
		})
	}
	return out
}

// SearchMangaListClean queries Team-X (Arabic), WeebCentral, MangaDex, and MangaPill concurrently.
func SearchMangaListClean(query string) ([]MangaCandidate, error) {
	var txRes, dexRes, wcRes, pillRes []MangaCandidate
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		txRes = searchTeamX(query)
	}()
	go func() {
		defer wg.Done()
		dexRes = searchMangaDex(query)
	}()
	go func() {
		defer wg.Done()
		wcRes = searchWeebCentral(query)
	}()
	go func() {
		defer wg.Done()
		pillRes = searchMangaPill(query)
	}()
	wg.Wait()

	// If user had a slight typo (e.g. "reper"), MangaDex often resolves the canonical English title;
	// re-query Team-X and WeebCentral with that canonical title.
	if len(dexRes) > 0 && !strings.EqualFold(dexRes[0].Title, query) {
		if len(txRes) == 0 {
			txRes = searchTeamX(dexRes[0].Title)
		}
		if len(wcRes) == 0 {
			wcRes = searchWeebCentral(dexRes[0].Title)
		}
	}

	var combined []MangaCandidate
	maxTX := minInt(len(txRes), 4)
	maxWC := minInt(len(wcRes), 4)
	maxDex := minInt(len(dexRes), 4)
	maxPill := minInt(len(pillRes), 3)
	for i := 0; i < maxTX || i < maxWC || i < maxDex || i < maxPill; i++ {
		if i < maxTX {
			combined = append(combined, txRes[i])
		}
		if i < maxWC {
			combined = append(combined, wcRes[i])
		}
		if i < maxDex {
			combined = append(combined, dexRes[i])
		}
		if i < maxPill {
			combined = append(combined, pillRes[i])
		}
	}
	if len(combined) == 0 {
		return nil, fmt.Errorf("لم يتم العثور على مانجا أو مانهوا بهذا الاسم")
	}
	return combined, nil
}

// SearchMangaBySourceClean searches only the user-selected manga source ("teamx", "weebcentral", "mangadex", "mangapill", "mangaslayer", "mangamello", or "all").
func SearchMangaBySourceClean(source, query string) ([]MangaCandidate, error) {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "", "all":
		return SearchMangaListClean(query)
	case "teamx", "team-x":
		res := searchTeamX(query)
		if len(res) == 0 {
			return nil, fmt.Errorf("لم يتم العثور على نتائج في Team-X (عربي) لـ: %s", query)
		}
		return res, nil
	case "weebcentral", "wc":
		res := searchWeebCentral(query)
		if len(res) == 0 {
			return nil, fmt.Errorf("لم يتم العثور على نتائج في WeebCentral لـ: %s", query)
		}
		return res, nil
	case "mangadex", "dex":
		res := searchMangaDex(query)
		if len(res) == 0 {
			return nil, fmt.Errorf("لم يتم العثور على نتائج في MangaDex لـ: %s", query)
		}
		return res, nil
	case "mangapill", "pill":
		res := searchMangaPill(query)
		if len(res) == 0 {
			return nil, fmt.Errorf("لم يتم العثور على نتائج في MangaPill لـ: %s", query)
		}
		return res, nil
	case "mangaslayer", "slayer":
		return searchMangaSlayer(query)
	case "mangamello", "mello":
		return searchMangaMello(query)
	default:
		return SearchMangaListClean(query)
	}
}

func searchMangaSlayer(query string) ([]MangaCandidate, error) {
	tok := strings.TrimSpace(os.Getenv("MANGA_SLAYER_TOKEN"))
	if tok == "" {
		return nil, fmt.Errorf("تطبيق Manga Slayer (api.mangaslayers.com) يتطلب تسجيل دخول وتوكن Bearer (MANGA_SLAYER_TOKEN) مأخوذ من جلسة التطبيق. يمكنك اختيار Team-X (عربي) للبحث مباشرة بدون توكن.")
	}
	payload, _ := json.Marshal(map[string]string{"title": query})
	req, _ := http.NewRequest("POST", "https://api.mangaslayers.com/manga/search", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if !strings.HasPrefix(strings.ToLower(tok), "bearer ") {
		tok = "Bearer " + tok
	}
	req.Header.Set("Authorization", tok)
	req.Header.Set("User-Agent", "okhttp/4.12.0")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("تعذر الاتصال بخادم Manga Slayer: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, fmt.Errorf("انتهت صلاحية توكن Manga Slayer (HTTP %d)، حدّث MANGA_SLAYER_TOKEN", resp.StatusCode)
	}
	var parsed struct {
		Data []struct {
			ID    interface{} `json:"id"`
			Title string      `json:"manga_title"`
			Name  string      `json:"title"`
			Cover string      `json:"manga_cover_image_url"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("تعذر قراءة نتائج Manga Slayer")
	}
	var out []MangaCandidate
	for _, it := range parsed.Data {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = strings.TrimSpace(it.Name)
		}
		if title == "" {
			continue
		}
		out = append(out, MangaCandidate{
			Source:   "mangaslayer",
			ID:       fmt.Sprintf("%v", it.ID),
			Title:    title,
			Status:   "Manga Slayer (عربي)",
			CoverURL: it.Cover,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("لم يتم العثور على نتائج في Manga Slayer لـ: %s", query)
	}
	return out, nil
}

func searchMangaMello(query string) ([]MangaCandidate, error) {
	return nil, fmt.Errorf("ملف mangamello.apk الموجود هو حزمة مثبت Aptoide (cm.aptoide.pt) وليس تطبيق MangaMello المستقل، لذا لا يحتوي على واجهة بحث مباشرة حتى يُثبّت التطبيق الفعلي ويُلتقط اتصاله. استخدم Team-X (عربي) أو WeebCentral حالياً.")
}

func fetchTeamXChapters(slug string) ([]MangaChapterCandidate, error) {
	reCh := regexp.MustCompile(`href="https://(?:olympustaff|fareeqx)\.com/series/` + regexp.QuoteMeta(slug) + `/([0-9]+(?:\.[0-9]+)?)"`)
	seen := make(map[string]bool)
	var nums []string

	for page := 1; page <= 15; page++ {
		u := fmt.Sprintf("https://fareeqx.com/series/%s?page=%d", slug, page)
		req, err := http.NewRequest("GET", u, nil)
		if err != nil {
			break
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
		resp, err := mangaHTTP.Do(req)
		if err != nil {
			break
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		resp.Body.Close()
		matches := reCh.FindAllStringSubmatch(string(body), -1)
		added := 0
		for _, m := range matches {
			ch := strings.TrimSpace(m[1])
			if ch != "" && !seen[ch] {
				seen[ch] = true
				nums = append(nums, ch)
				added++
			}
		}
		if added == 0 && page > 1 {
			break
		}
	}
	if len(nums) == 0 {
		return nil, fmt.Errorf("لا توجد فصول عربية متاحة")
	}
	// Sort chapters descending numerically
	for i := 0; i < len(nums); i++ {
		for j := i + 1; j < len(nums); j++ {
			a, _ := strconv.ParseFloat(nums[i], 64)
			b, _ := strconv.ParseFloat(nums[j], 64)
			if b > a {
				nums[i], nums[j] = nums[j], nums[i]
			}
		}
	}
	out := make([]MangaChapterCandidate, 0, len(nums))
	for _, ch := range nums {
		out = append(out, MangaChapterCandidate{
			Source:  "teamx",
			ID:      fmt.Sprintf("https://fareeqx.com/series/%s/%s", slug, ch),
			Chapter: ch,
			Title:   "الفصل " + ch,
			Lang:    "ar",
		})
	}
	return out, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func fetchWeebCentralChapters(seriesID string) ([]MangaChapterCandidate, error) {
	u := "https://weebcentral.com/series/" + seriesID + "/full-chapter-list"
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	matches := reWCChapter.FindAllStringSubmatch(string(body), -1)
	if len(matches) == 0 {
		return nil, fmt.Errorf("لا توجد فصول متاحة")
	}
	var out []MangaChapterCandidate
	seen := make(map[string]bool)
	for _, m := range matches {
		chPath := strings.TrimSpace(m[1])
		label := strings.TrimSpace(m[2])
		if chPath == "" || seen[chPath] {
			continue
		}
		seen[chPath] = true
		chNum := label
		low := strings.ToLower(label)
		for _, kw := range []string{"chapter", "episode", "ch."} {
			if idx := strings.LastIndex(low, kw); idx >= 0 {
				chNum = strings.TrimSpace(label[idx+len(kw):])
				break
			}
		}
		out = append(out, MangaChapterCandidate{
			Source:  "weebcentral",
			ID:      chPath,
			Chapter: chNum,
			Title:   label,
			Lang:    "en",
		})
	}
	return out, nil
}

func fetchMangaPillChapters(mangaPath string) ([]MangaChapterCandidate, error) {
	req, err := http.NewRequest("GET", "https://mangapill.com"+mangaPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	matches := reMPChapter.FindAllStringSubmatch(string(body), -1)
	if len(matches) == 0 {
		return nil, fmt.Errorf("لا توجد فصول متاحة")
	}
	var out []MangaChapterCandidate
	seen := make(map[string]bool)
	for _, m := range matches {
		chPath := strings.TrimSpace(m[1])
		label := strings.TrimSpace(m[2])
		if chPath == "" || seen[chPath] {
			continue
		}
		seen[chPath] = true
		chNum := label
		low := strings.ToLower(label)
		if idx := strings.LastIndex(low, "chapter"); idx >= 0 {
			chNum = strings.TrimSpace(label[idx+len("chapter"):])
		}
		out = append(out, MangaChapterCandidate{
			Source:  "mangapill",
			ID:      chPath,
			Chapter: chNum,
			Title:   label,
			Lang:    "en",
		})
	}
	return out, nil
}

func fetchMangaSlayerChapters(mangaID string) ([]MangaChapterCandidate, error) {
	tok := strings.TrimSpace(os.Getenv("MANGA_SLAYER_TOKEN"))
	if tok == "" {
		return nil, fmt.Errorf("يتطلب Manga Slayer توكن MANGA_SLAYER_TOKEN")
	}
	if !strings.HasPrefix(strings.ToLower(tok), "bearer ") {
		tok = "Bearer " + tok
	}
	u := fmt.Sprintf("https://api.mangaslayers.com/manga/%s/chapter", url.PathEscape(mangaID))
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", tok)
	req.Header.Set("User-Agent", "okhttp/4.12.0")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var parsed struct {
		Data []struct {
			ID      interface{} `json:"id"`
			Number  interface{} `json:"chapter_number"`
			Chapter interface{} `json:"chapter"`
			Title   string      `json:"chapter_name"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	var out []MangaChapterCandidate
	for _, c := range parsed.Data {
		num := fmt.Sprintf("%v", c.Number)
		if num == "<nil>" || num == "" {
			num = fmt.Sprintf("%v", c.Chapter)
		}
		out = append(out, MangaChapterCandidate{
			Source:  "mangaslayer",
			ID:      fmt.Sprintf("%v", c.ID),
			Chapter: num,
			Title:   c.Title,
			Lang:    "ar",
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("لا توجد فصول متاحة في Manga Slayer")
	}
	return out, nil
}

// FetchMangaChaptersClean fetches all available chapters for a MangaCandidate (raising limit to 4000 and auto-merging Team-X/WeebCentral/MangaPill).
func FetchMangaChaptersClean(cand MangaCandidate) ([]MangaChapterCandidate, error) {
	switch cand.Source {
	case "mangaslayer":
		return fetchMangaSlayerChapters(cand.ID)
	case "teamx":
		return fetchTeamXChapters(cand.ID)
	case "weebcentral":
		return fetchWeebCentralChapters(cand.ID)
	case "mangapill":
		return fetchMangaPillChapters(cand.ID)
	}

	var all []mangaChapter
	offset := 0
	for offset < 4000 {
		apiURL := fmt.Sprintf(
			"https://api.mangadex.org/manga/%s/feed?translatedLanguage%%5B%%5D=ar&translatedLanguage%%5B%%5D=en&order%%5Bchapter%%5D=desc&limit=500&offset=%d&contentRating%%5B%%5D=safe&contentRating%%5B%%5D=suggestive&contentRating%%5B%%5D=erotica",
			cand.ID, offset,
		)
		req, _ := http.NewRequest("GET", apiURL, nil)
		req.Header.Set("User-Agent", "BaymaxBot/2.0")
		resp, err := mangaHTTP.Do(req)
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
				ID: c.ID, Chapter: chNum, Title: strings.TrimSpace(c.Attributes.Title),
				Lang: c.Attributes.Lang, Pages: c.Attributes.Pages, Order: ord,
			})
		}
		offset += len(feed.Data)
		if offset >= feed.Total {
			break
		}
	}

	entries := groupChaptersByLanguage(all)
	var out []MangaChapterCandidate
	enCount := 0
	arCount := 0
	for _, e := range entries {
		if e.Ar != nil {
			arCount++
			out = append(out, MangaChapterCandidate{
				Source: "mangadex", ID: e.Ar.ID, BackupIDs: e.Ar.BackupIDs,
				Chapter: e.Ar.Chapter, Title: e.Ar.Title, Lang: "ar", Pages: e.Ar.Pages,
			})
		}
		if e.En != nil {
			enCount++
			out = append(out, MangaChapterCandidate{
				Source: "mangadex", ID: e.En.ID, BackupIDs: e.En.BackupIDs,
				Chapter: e.En.Chapter, Title: e.En.Title, Lang: "en", Pages: e.En.Pages,
			})
		}
	}

	// Enrich missing Arabic chapters from Team-X (olympustaff.com)
	if arCount < 10 && cand.Title != "" {
		if txs := searchTeamX(cand.Title); len(txs) > 0 {
			if txChs, err := fetchTeamXChapters(txs[0].ID); err == nil && len(txChs) > arCount {
				var nonAr []MangaChapterCandidate
				for _, c := range out {
					if c.Lang != "ar" {
						nonAr = append(nonAr, c)
					}
				}
				out = append(txChs, nonAr...)
			}
		}
	}

	// If MangaDex has incomplete English chapters, enrich from WeebCentral or MangaPill.
	if enCount < 20 && cand.Title != "" {
		var altChs []MangaChapterCandidate
		if wcs := searchWeebCentral(cand.Title); len(wcs) > 0 {
			if chs, err := fetchWeebCentralChapters(wcs[0].ID); err == nil && len(chs) > enCount {
				altChs = chs
			}
		}
		if len(altChs) <= enCount {
			if pills := searchMangaPill(cand.Title); len(pills) > 0 {
				if chs, err := fetchMangaPillChapters(pills[0].ID); err == nil && len(chs) > enCount {
					altChs = chs
				}
			}
		}
		if len(altChs) > enCount {
			// Keep Arabic chapters from MangaDex, replace partial EN list with full EN list
			var merged []MangaChapterCandidate
			for _, c := range out {
				if c.Lang == "ar" {
					merged = append(merged, c)
				}
			}
			merged = append(merged, altChs...)
			out = merged
		}
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("لا توجد فصول متاحة لهذه المانجا")
	}
	return out, nil
}

func downloadImageURLs(imgURLs []string, referer string) ([][]byte, error) {
	pages := make([][]byte, len(imgURLs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, imgURL := range imgURLs {
		wg.Add(1)
		go func(idx int, u string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ireq, err := http.NewRequest("GET", u, nil)
			if err != nil {
				return
			}
			ireq.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
			if referer != "" {
				ireq.Header.Set("Referer", referer)
			}
			iresp, err := mangaHTTP.Do(ireq)
			if err != nil {
				return
			}
			defer iresp.Body.Close()
			if iresp.StatusCode == 200 {
				data, _ := io.ReadAll(io.LimitReader(iresp.Body, 8*1024*1024))
				if len(data) > 500 {
					pages[idx] = data
				}
			}
		}(i, imgURL)
	}
	wg.Wait()

	var valid [][]byte
	for _, p := range pages {
		if len(p) > 0 {
			valid = append(valid, p)
		}
	}
	if len(valid) == 0 {
		return nil, fmt.Errorf("فشل تحميل صور الفصل")
	}
	return valid, nil
}

func downloadWeebCentralPages(chPath string) ([][]byte, error) {
	u := "https://weebcentral.com" + chPath + "/images?is_prev=False&current_page=1&reading_style=long_strip"
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	req.Header.Set("HX-Request", "true")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	matches := reWCPageImg.FindAllStringSubmatch(string(body), -1)
	if len(matches) == 0 {
		return nil, fmt.Errorf("لم يتم العثور على صفحات الفصل")
	}
	var urls []string
	for _, m := range matches {
		urls = append(urls, m[1])
	}
	return downloadImageURLs(urls, "https://weebcentral.com/")
}

func downloadMangaPillPages(chPath string) ([][]byte, error) {
	req, err := http.NewRequest("GET", "https://mangapill.com"+chPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	matches := reMPPageImg.FindAllStringSubmatch(string(body), -1)
	if len(matches) == 0 {
		return nil, fmt.Errorf("لم يتم العثور على صفحات الفصل")
	}
	var urls []string
	for _, m := range matches {
		urls = append(urls, m[1])
	}
	return downloadImageURLs(urls, "https://mangapill.com/")
}

func downloadTeamXPages(chURL string) ([][]byte, error) {
	req, err := http.NewRequest("GET", chURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	matches := reTXPageImg.FindAllStringSubmatch(string(body), -1)
	if len(matches) == 0 {
		return nil, fmt.Errorf("لم يتم العثور على صفحات الفصل")
	}
	var urls []string
	for _, m := range matches {
		urls = append(urls, m[1])
	}
	return downloadImageURLs(urls, "https://fareeqx.com/")
}

func downloadMangaSlayerPages(chID string) ([][]byte, error) {
	tok := strings.TrimSpace(os.Getenv("MANGA_SLAYER_TOKEN"))
	if tok == "" {
		return nil, fmt.Errorf("يتطلب Manga Slayer توكن MANGA_SLAYER_TOKEN")
	}
	if !strings.HasPrefix(strings.ToLower(tok), "bearer ") {
		tok = "Bearer " + tok
	}
	u := fmt.Sprintf("https://api.mangaslayers.com/chapter/%s/pages", url.PathEscape(chID))
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", tok)
	req.Header.Set("User-Agent", "okhttp/4.12.0")
	resp, err := mangaHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var parsed struct {
		Data []struct {
			URL string `json:"page_image_url"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	var urls []string
	for _, p := range parsed.Data {
		if strings.HasPrefix(p.URL, "http") {
			urls = append(urls, p.URL)
		}
	}
	if len(urls) == 0 {
		return nil, fmt.Errorf("لم يتم العثور على صور الفصل في Manga Slayer")
	}
	return downloadImageURLs(urls, "https://api.mangaslayers.com/")
}

// BuildMangaChapterPDFBytes downloads chapter pages from Team-X, Manga Slayer, WeebCentral, MangaPill, or MangaDex and builds a PDF document.
func BuildMangaChapterPDFBytes(mangaTitle string, ch MangaChapterCandidate) ([]byte, string, error) {
	defer debug.FreeOSMemory()
	safe := strings.ReplaceAll(mangaTitle, "/", "-")
	if safe == "" {
		safe = "Manga"
	}

	if ch.Source == "teamx" || ch.Source == "weebcentral" || ch.Source == "mangapill" || ch.Source == "mangaslayer" {
		var pages [][]byte
		var err error
		switch ch.Source {
		case "mangaslayer":
			pages, err = downloadMangaSlayerPages(ch.ID)
		case "teamx":
			pages, err = downloadTeamXPages(ch.ID)
		case "weebcentral":
			pages, err = downloadWeebCentralPages(ch.ID)
		default:
			pages, err = downloadMangaPillPages(ch.ID)
		}
		if err != nil {
			return nil, "", err
		}
		pdfBytes, err := buildMangaPDF(pages)
		pages = nil
		debug.FreeOSMemory()
		if err != nil || len(pdfBytes) == 0 {
			return nil, "", fmt.Errorf("فشل تجميع الفصل في ملف PDF")
		}
		return pdfBytes, fmt.Sprintf("%s_Ch_%s.pdf", safe, ch.Chapter), nil
	}

	candidateIDs := append([]string{ch.ID}, ch.BackupIDs...)
	atHome, err := fetchAtHomeServer(candidateIDs)
	if err != nil {
		return nil, "", fmt.Errorf("تعذر جلب سيرفر صور الفصل")
	}
	pages, err := downloadMangaPages(atHome.BaseURL, atHome.Chapter.Hash, atHome.Chapter.Data, false)
	if err != nil && len(atHome.Chapter.DataSaver) > 0 {
		pages, err = downloadMangaPages(atHome.BaseURL, atHome.Chapter.Hash, atHome.Chapter.DataSaver, true)
	}
	if err != nil {
		return nil, "", fmt.Errorf("فشل تحميل صفحات الفصل")
	}
	pdfBytes, err := buildMangaPDF(pages)
	pages = nil
	debug.FreeOSMemory()
	if (err != nil || len(pdfBytes) > 48*1024*1024) && len(atHome.Chapter.DataSaver) > 0 {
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
		return nil, "", fmt.Errorf("فشل تجميع الفصل في ملف PDF")
	}
	return pdfBytes, fmt.Sprintf("%s_Ch_%s_%s.pdf", safe, ch.Chapter, strings.ToUpper(ch.Lang)), nil
}

// NovelCandidate represents an Archive.org PDF book/novel search result.
type NovelCandidate struct {
	Identifier string
	Title      string
	Creator    string
}

// SearchNovelsListClean searches Archive.org for downloadable PDF books/novels.
func SearchNovelsListClean(query string) ([]NovelCandidate, error) {
	return SearchNovelsBySourceClean("all", query)
}

func searchOpenLibraryBooks(query string) []NovelCandidate {
	u := "https://openlibrary.org/search.json?q=" + url.QueryEscape(query) + "&fields=title,author_name,ia&limit=15"
	resp, err := novelHTTP.Get(u)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var parsed struct {
		Docs []struct {
			Title  string   `json:"title"`
			Author []string `json:"author_name"`
			IA     []string `json:"ia"`
		} `json:"docs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil
	}
	var out []NovelCandidate
	for _, d := range parsed.Docs {
		if len(d.IA) == 0 || d.Title == "" {
			continue
		}
		creator := "OpenLibrary"
		if len(d.Author) > 0 {
			creator = d.Author[0]
		}
		out = append(out, NovelCandidate{
			Identifier: d.IA[0],
			Title:      d.Title,
			Creator:    creator,
		})
		if len(out) >= 10 {
			break
		}
	}
	return out
}

// SearchNovelsBySourceClean searches books/novels from the selected source ("archive", "openlibrary", or "all").
func SearchNovelsBySourceClean(source, query string) ([]NovelCandidate, error) {
	src := strings.ToLower(strings.TrimSpace(source))
	var out []NovelCandidate
	if src == "openlibrary" {
		out = searchOpenLibraryBooks(query)
		if len(out) == 0 {
			return nil, fmt.Errorf("لم يتم العثور على كتب PDF في OpenLibrary لـ: %s", query)
		}
		return out, nil
	}
	if src == "archive" {
		items, err := searchArchiveBooks(query)
		if err != nil || len(items) == 0 {
			return nil, fmt.Errorf("لم يتم العثور على كتب PDF في Archive.org لـ: %s", query)
		}
		for _, it := range items {
			out = append(out, NovelCandidate{Identifier: it.Identifier, Title: it.Title, Creator: it.Creator})
		}
		return out, nil
	}

	// "all"
	if items, err := searchArchiveBooks(query); err == nil {
		for _, it := range items {
			out = append(out, NovelCandidate{Identifier: it.Identifier, Title: it.Title, Creator: it.Creator})
		}
	}
	if len(out) < 5 {
		seen := make(map[string]bool)
		for _, x := range out {
			seen[x.Identifier] = true
		}
		for _, ol := range searchOpenLibraryBooks(query) {
			if !seen[ol.Identifier] {
				seen[ol.Identifier] = true
				out = append(out, ol)
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("لم يتم العثور على كتب أو روايات PDF بهذا الاسم")
	}
	return out, nil
}

// BuildNovelPDFParts downloads a PDF book/novel from Archive.org and automatically splits files > 46MB into readable <=46MB PDF parts.
func BuildNovelPDFParts(item NovelCandidate) ([]ConvertedFilePart, error) {
	defer debug.FreeOSMemory()
	metaURL := fmt.Sprintf("https://archive.org/metadata/%s/files", url.PathEscape(item.Identifier))
	resp, err := novelHTTP.Get(metaURL)
	if err != nil {
		return nil, fmt.Errorf("تعذر جلب ملفات الكتاب")
	}
	defer resp.Body.Close()

	var meta struct {
		Result []struct {
			Name   string `json:"name"`
			Size   string `json:"size"`
			Source string `json:"source"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return nil, err
	}
	const maxDownloadBytes = int64(500 * 1024 * 1024)
	var bestName string
	var bestScore int
	for _, f := range meta.Result {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".pdf") {
			continue
		}
		sz, _ := strconv.ParseInt(f.Size, 10, 64)
		if sz > maxDownloadBytes {
			continue
		}
		score := 1
		if f.Source == "original" {
			score += 10
		}
		if !strings.HasSuffix(strings.ToLower(f.Name), "_text.pdf") && !strings.HasSuffix(strings.ToLower(f.Name), "_bw.pdf") {
			score += 5
		}
		// Prefer files <= 46MB slightly when equal quality, otherwise take the best PDF and split cleanly
		if sz > 0 && sz <= telegramMaxFileSz {
			score += 2
		}
		if score > bestScore {
			bestScore = score
			bestName = f.Name
		}
	}
	if bestName == "" {
		return nil, fmt.Errorf("الكتاب غير متوفر بصيغة PDF")
	}
	segs := strings.Split(bestName, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	dlURL := fmt.Sprintf("https://archive.org/download/%s/%s", url.PathEscape(item.Identifier), strings.Join(segs, "/"))
	dlClient := &http.Client{Timeout: 8 * time.Minute}
	dlResp, err := dlClient.Get(dlURL)
	if err != nil || dlResp.StatusCode != 200 {
		if dlResp != nil {
			dlResp.Body.Close()
		}
		return nil, fmt.Errorf("فشل تحميل ملف الـ PDF")
	}
	defer dlResp.Body.Close()

	workDir, err := makeTempWorkDir("novel")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	tmpPDF := filepath.Join(workDir, "book.pdf")
	outFile, err := os.Create(tmpPDF)
	if err != nil {
		return nil, err
	}
	written, copyErr := io.Copy(outFile, io.LimitReader(dlResp.Body, maxDownloadBytes+1))
	outFile.Close()
	if copyErr != nil || written == 0 || written > maxDownloadBytes {
		return nil, fmt.Errorf("فشل حفظ ملف الكتاب أو حجمه يتجاوز 500MB")
	}

	safe := strings.ReplaceAll(item.Title, "/", "-")
	if len([]rune(safe)) > 55 {
		safe = string([]rune(safe)[:55])
	}
	if safe == "" {
		safe = "Book"
	}

	if written <= telegramMaxFileSz {
		b, err := os.ReadFile(tmpPDF)
		if err != nil {
			return nil, err
		}
		return []ConvertedFilePart{{Data: b, Filename: safe + ".pdf", Mimetype: "application/pdf"}}, nil
	}

	return SplitPDFFileUnderLimit(tmpPDF, safe, telegramMaxFileSz)
}

// BuildNovelPDFBytes downloads the first readable part of a PDF book/novel.
func BuildNovelPDFBytes(item NovelCandidate) ([]byte, string, error) {
	parts, err := BuildNovelPDFParts(item)
	if err != nil || len(parts) == 0 {
		return nil, "", err
	}
	return parts[0].Data, parts[0].Filename, nil
}

// AkiCleanState tracks an Akinator session for Telegram / Userbot.
type AkiCleanState struct {
	SessionID string
	Step      int
	Guessing  bool
	Question  string
	GuessName string
	GuessDesc string
	GuessImg  string
}

func akiPostForm(endpoint string, fields map[string]string) ([]byte, error) {
	payload := &bytes.Buffer{}
	w := multipart.NewWriter(payload)
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	_ = w.Close()
	req, err := http.NewRequest("POST", endpoint, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "okhttp/5.4.0")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

// StartAkinatorClean creates a new Akinator game session and returns the first question.
func StartAkinatorClean() (*AkiCleanState, error) {
	body, err := akiPostForm("https://srv17.akinator.com:9641/game/sessions", map[string]string{
		"queue_prio":         "0",
		"partner_id":         "413",
		"device_id":          akiDeviceID,
		"session_prio":       "0",
		"sensitivity_mode":   "1",
		"learning_mode":      "0",
		"origin":             "US",
		"ft_hard_constraint": "ETAT<>'AV'",
	})
	if err != nil {
		return nil, err
	}
	var res struct {
		Result struct {
			SessionID       string `json:"sessionId"`
			StepInformation struct {
				Question string `json:"question"`
			} `json:"stepInformation"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &res); err != nil || res.Result.SessionID == "" {
		return nil, fmt.Errorf("سيرفر أكيناتور غير متاح حالياً")
	}
	return &AkiCleanState{
		SessionID: res.Result.SessionID,
		Step:      1,
		Question:  res.Result.StepInformation.Question,
	}, nil
}

// AnswerAkinatorClean submits an answer ("0".."4") and updates state with next question or character guess.
func AnswerAkinatorClean(s *AkiCleanState, answerCode string) error {
	body, err := akiPostForm(fmt.Sprintf("https://srv17.akinator.com:9641/game/sessions/%s/answer-question", s.SessionID), map[string]string{
		"queue_prio": "0",
		"step":       strconv.Itoa(s.Step),
		"answer":     answerCode,
	})
	if err != nil {
		return err
	}
	var res struct {
		Result struct {
			Question   string  `json:"question"`
			Trouvitude float64 `json:"trouvitude"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return fmt.Errorf("تعذر قراءة استجابة أكيناتور")
	}
	if res.Result.Trouvitude > 85.0 {
		gBody, gErr := akiPostForm(fmt.Sprintf("https://srv17.akinator.com:9641/game/sessions/%s/set-and-get-toplist", s.SessionID), map[string]string{
			"queue_prio":        "0",
			"step":              strconv.Itoa(s.Step + 1),
			"size":              "1",
			"add_question_mode": "0",
			"trappable_user":    "0",
		})
		if gErr == nil {
			var gRes struct {
				Result struct {
					Objects []struct {
						Name                string `json:"name"`
						Description         string `json:"description"`
						AbsolutePicturePath string `json:"absolutePicturePath"`
					} `json:"objects"`
				} `json:"result"`
			}
			if json.Unmarshal(gBody, &gRes) == nil && len(gRes.Result.Objects) > 0 {
				obj := gRes.Result.Objects[0]
				s.Guessing = true
				s.GuessName = obj.Name
				s.GuessDesc = obj.Description
				s.GuessImg = obj.AbsolutePicturePath
				return nil
			}
		}
	}
	if res.Result.Question == "" {
		return fmt.Errorf("انتهت الأسئلة")
	}
	s.Step++
	s.Question = res.Result.Question
	return nil
}

// ResumeAkinatorClean continues the game when a guess was wrong.
func ResumeAkinatorClean(s *AkiCleanState) error {
	s.Guessing = false
	s.Step++
	body, err := akiPostForm(fmt.Sprintf("https://srv17.akinator.com:9641/game/sessions/%s/resume", s.SessionID), map[string]string{
		"queue_prio": "0",
		"step":       strconv.Itoa(s.Step),
	})
	if err != nil {
		return err
	}
	var res struct {
		Result struct {
			Question string `json:"question"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &res); err != nil || res.Result.Question == "" {
		return fmt.Errorf("تعذر متابعة اللعبة")
	}
	s.Question = res.Result.Question
	return nil
}

// HadithCatItem describes a Hadith category for menus.
type HadithCatItem struct {
	Index int
	ID    string
	Title string
	Count string
}

// GetHadithCategoriesClean returns loaded Hadith categories.
func GetHadithCategoriesClean() []HadithCatItem {
	if len(allCategories) == 0 {
		fetchAllCategories()
	}
	var out []HadithCatItem
	for i, c := range allCategories {
		out = append(out, HadithCatItem{Index: i + 1, ID: c.ID, Title: c.Title, Count: c.Count})
	}
	return out
}

// FetchHadithClean returns a clean emoji-free Hadith and its explanation by optional 1-based category index.
func FetchHadithClean(catIndex int) (string, error) {
	if len(allCategories) == 0 {
		fetchAllCategories()
	}
	if len(allCategories) == 0 {
		return "", fmt.Errorf("جاري تحميل أقسام الأحاديث، حاول مرة أخرى")
	}
	var chosen Category
	if catIndex >= 1 && catIndex <= len(allCategories) {
		chosen = allCategories[catIndex-1]
	} else {
		var valid []Category
		for _, c := range allCategories {
			if n, _ := strconv.Atoi(c.Count); n > 0 {
				valid = append(valid, c)
			}
		}
		if len(valid) == 0 {
			return "", fmt.Errorf("لا توجد أقسام متاحة")
		}
		chosen = valid[rand.Intn(len(valid))]
	}
	total, _ := strconv.Atoi(chosen.Count)
	maxPages := (total + 19) / 20
	if maxPages < 1 {
		maxPages = 1
	}
	page := rand.Intn(maxPages) + 1
	listURL := fmt.Sprintf("https://hadeethenc.com/api/v1/hadeeths/list/?language=ar&category_id=%s&page=%d&per_page=20", chosen.ID, page)
	lResp, err := http.Get(listURL)
	if err != nil {
		return "", err
	}
	defer lResp.Body.Close()
	var list HadeethListResponse
	if err := json.NewDecoder(lResp.Body).Decode(&list); err != nil || len(list.Data) == 0 {
		return "", fmt.Errorf("تعذر جلب الحديث")
	}
	hID := list.Data[rand.Intn(len(list.Data))].ID
	oneURL := fmt.Sprintf("https://hadeethenc.com/api/v1/hadeeths/one/?language=ar&id=%s", hID)
	oResp, err := http.Get(oneURL)
	if err != nil {
		return "", err
	}
	defer oResp.Body.Close()
	var one HadeethOneResponse
	if err := json.NewDecoder(oResp.Body).Decode(&one); err != nil || one.Hadeeth == "" {
		return "", fmt.Errorf("تعذر جلب نص الحديث")
	}
	msg := fmt.Sprintf("[ حديث شريف — %s ]\n----------------------\n%s", chosen.Title, one.Hadeeth)
	if strings.TrimSpace(one.Explanation) != "" {
		exp := strings.TrimSpace(one.Explanation)
		if len([]rune(exp)) > 1500 {
			exp = string([]rune(exp)[:1500]) + "..."
		}
		msg += "\n\nالشرح:\n" + exp
	}
	return msg, nil
}
