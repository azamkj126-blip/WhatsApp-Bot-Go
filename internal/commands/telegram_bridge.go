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
	"strconv"
	"strings"
	"time"

	"github.com/bregydoc/gtranslate"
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
