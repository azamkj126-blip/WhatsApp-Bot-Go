package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bregydoc/gtranslate"
	"github.com/jung-kurt/gofpdf"
	qrcode "github.com/skip2/go-qrcode"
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
