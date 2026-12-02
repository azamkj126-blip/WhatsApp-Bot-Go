package commands

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/alexgorbatchev/goshazam/pkg/audio"
)

func TestGroupChaptersByLanguageAndSorting(t *testing.T) {
	all := []mangaChapter{
		{ID: "en-1-small", Chapter: "1", Lang: "en", Pages: 18, Order: 1},
		{ID: "en-1-best", Chapter: "1", Lang: "en", Pages: 22, Order: 1},
		{ID: "ar-1", Chapter: "1", Lang: "ar", Pages: 20, Order: 1},
		{ID: "en-100", Chapter: "100", Lang: "en", Pages: 19, Order: 100},
		{ID: "ar-50", Chapter: "50", Lang: "ar", Pages: 15, Order: 50},
	}

	entries := groupChaptersByLanguage(all)
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	if entries[0].Chapter != "100" || entries[1].Chapter != "50" || entries[2].Chapter != "1" {
		t.Fatalf("unexpected order: %v, %v, %v", entries[0].Chapter, entries[1].Chapter, entries[2].Chapter)
	}
	ch1 := entries[2]
	if ch1.Ar == nil || ch1.Ar.ID != "ar-1" {
		t.Fatalf("expected ar-1 preserved on chapter 1")
	}
	if ch1.En == nil || ch1.En.ID != "en-1-best" {
		t.Fatalf("expected en-1-best preserved on chapter 1, got %+v", ch1.En)
	}
	if len(ch1.En.BackupIDs) != 1 || ch1.En.BackupIDs[0] != "en-1-small" {
		t.Fatalf("expected en-1-small as backup ID, got %+v", ch1.En.BackupIDs)
	}
	if ch1.langTag() != "AR/EN" {
		t.Fatalf("expected AR/EN langTag, got %s", ch1.langTag())
	}
}

func TestMangaPagePackingAndNavigationText(t *testing.T) {
	var entries []mangaChapterEntry
	for i := 200; i >= 1; i-- {
		chStr := fmt.Sprintf("%d", i)
		entries = append(entries, mangaChapterEntry{
			Chapter: chStr,
			Order:   float64(i),
			Ar:      &mangaChapter{ID: "ar-" + chStr, Chapter: chStr, Lang: "ar", Pages: 18, Title: "Long chapter subtitle test"},
		})
	}

	ranges := computeMangaPageRanges("One Piece", entries, mangaMenuMaxChars)
	if len(ranges) < 2 {
		t.Fatalf("expected at least 2 pages for 200 chapters, got %d", len(ranges))
	}

	sess := &mangaSession{
		Selected:   mangaSearchItem{Title: "One Piece"},
		Chapters:   entries,
		PageRanges: ranges,
		PageIndex:  0,
	}
	p1 := buildChapterMenuText(sess)
	if !strings.Contains(p1, ".قبل") || strings.Contains(p1, ".بعد") {
		t.Fatalf("first page should only show .قبل")
	}
	if len([]rune(p1)) > mangaMenuMaxChars+200 {
		t.Fatalf("page exceeded safe character budget: %d", len([]rune(p1)))
	}
}

func TestParseMangaLanguageChoice(t *testing.T) {
	if parseMangaLanguageChoice("1") != "ar" || parseMangaLanguageChoice("عربي") != "ar" {
		t.Fatalf("expected ar choice")
	}
	if parseMangaLanguageChoice("2") != "en" || parseMangaLanguageChoice(".انجليزي") != "en" {
		t.Fatalf("expected en choice")
	}
}

func TestParseSauceNAOResultsFiltersAdultAndExtractsManga(t *testing.T) {
	sampleHTML := `
	<div class="result hidden"><table class="resulttable"><tr>
		<td class="resulttableimage"><div class="resultimage"><img title="Index #18: H-Misc (nhentai) - 7t.jpg" raw-rating="3"/></div></td>
		<td class="resulttablecontent"><div class="resultmatchinfo"><div class="resultsimilarityinfo">92.00%</div></div>
		<div class="resultcontent"><div class="resulttitle"><strong>Blocked Explicit</strong></div></div></td>
	</tr></table></div>
	<div class="result"><table class="resulttable"><tr>
		<td class="resulttableimage"><div class="resultimage"><img title="Index #37: MangaDex - x4.jpg" raw-rating="1"/></div></td>
		<td class="resulttablecontent">
			<div class="resultmatchinfo"><div class="resultsimilarityinfo">81.25%</div>
			<div class="resultmiscinfo"><a href="https://mangadex.org/chapter/abc-123"></a></div></div>
			<div class="resultcontent"><div class="resulttitle"><strong>One Piece</strong> - Chapter 816<br />Cat &amp; Dog</div>
			<div class="resultcontentcolumn"><strong>Author(s): </strong>Oda Eiichiro<br /></div></div>
		</td>
	</tr></table></div>`

	res := parseSauceNAOResults(sampleHTML)
	if len(res) != 1 || res[0].Similarity != 81.25 || res[0].Creator != "Oda Eiichiro" {
		t.Fatalf("unexpected parsed result: %+v", res)
	}
}

func TestFormatTimestampTraceAndStrictConfidence(t *testing.T) {
	if got := formatTimestamp(272.18); got != "04:32" {
		t.Fatalf("expected 04:32, got %s", got)
	}
	if got := formatTraceEpisode(float64(12)); got != "12" {
		t.Fatalf("expected 12, got %s", got)
	}
	lowSim := []traceMoeResult{{Similarity: 0.61}}
	msg := formatAnimeResultMessage(lowSim, nil, nil)
	if !strings.Contains(msg, "ما قدرت أتعرف") {
		t.Fatalf("expected low similarity rejection, got: %s", msg)
	}
}

func TestTwoWordAliasesAndTTSHelpers(t *testing.T) {
	for _, cmd := range []string{".اسم انمي", ".اسم الانمي", ".اسم مانجا", ".اسم المانجا", ".اسم الاغنية"} {
		if !twoWordCommands[cmd] {
			t.Fatalf("missing %s in twoWordCommands", cmd)
		}
	}
	if detectTTSLanguage("مرحبا بك") != "ar" || detectTTSLanguage("Hello world") != "en" {
		t.Fatalf("unexpected TTS language detection")
	}
	chunks := splitTTSChunks("one two three four five six seven", 12)
	if len(chunks) < 2 {
		t.Fatalf("expected chunked words, got %v", chunks)
	}
	if !containsCJK("ご注文はうさぎですか") || containsCJK("One Piece") {
		t.Fatalf("unexpected containsCJK result")
	}
}

func TestPixelArtAndPencilSketch(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 200, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 200; x++ {
			src.SetRGBA(x, y, color.RGBA{R: uint8((x * 255) / 200), G: uint8((y * 255) / 120), B: 140, A: 255})
		}
	}

	pix := applyPixelArt(src, 40)
	if pix.Bounds().Dx() < 200 || pix.Bounds().Dy() < 100 {
		t.Fatalf("unexpected pixel art bounds: %v", pix.Bounds())
	}

	sketch := applyPencilSketch(src)
	if sketch.Bounds().Dx() != 200 || sketch.Bounds().Dy() != 120 {
		t.Fatalf("unexpected sketch bounds: %v", sketch.Bounds())
	}

	if q := extractWikiQuery(".من هو إيلون ماسك"); q != "إيلون ماسك" {
		t.Fatalf("unexpected wiki query: %q", q)
	}
	if q := extractWikiQuery(".ويكيبيديا الذكاء الاصطناعي"); q != "الذكاء الاصطناعي" {
		t.Fatalf("unexpected wiki query: %q", q)
	}
	if got := stripSyncedTimestamps("[00:12.34] Hello\n[01:02.00] World"); got != "Hello\nWorld" {
		t.Fatalf("unexpected stripped lyrics: %q", got)
	}
}

func TestQuranSurahLookupAndPDF(t *testing.T) {
	for _, q := range []string{"الفلق", "سورة الفلق", "الاخلاص", "113", "Al-Kahf"} {
		if _, ok := findSurah(q); !ok {
			t.Fatalf("expected surah match for %q", q)
		}
	}
	pdfBytes, err := buildArabicDocumentPDF("سورة الفلق", "اختبار", [][2]string{
		{"بِسْمِ اللَّهِ الرَّحْمَٰنِ الرَّحِيمِ", "قُلْ أَعُوذُ بِرَبِّ الْفَلَقِ (1) مِن شَرِّ مَا خَلَقَ (2)"},
	})
	if err != nil || len(pdfBytes) < 1000 || string(pdfBytes[:4]) != "%PDF" {
		t.Fatalf("invalid generated Arabic PDF: err=%v len=%d", err, len(pdfBytes))
	}
}

func TestPCM16LESegmentCreation(t *testing.T) {
	// 1 second of 16kHz mono PCM16 = 32000 bytes
	pcm := make([]byte, 32000)
	seg, err := audio.FromPCM16LE(pcm, 16000, 1)
	if err != nil || seg == nil {
		t.Fatalf("FromPCM16LE failed: err=%v seg=%v", err, seg)
	}
}
