package commands

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jung-kurt/gofpdf"
)

func buildTestPDF(t *testing.T, pages int) []byte {
	t.Helper()
	pdf := gofpdf.New("P", "mm", "A4", "")
	for i := 1; i <= pages; i++ {
		pdf.AddPage()
		pdf.SetFont("Arial", "B", 16)
		pdf.Cell(40, 10, "Baymax Test Page")
		pdf.Ln(12)
		pdf.SetFont("Arial", "", 11)
		pdf.MultiCell(170, 6, strings.Repeat("Document conversion and PDF split verification line. ", 15), "", "L", false)
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		t.Fatalf("gofpdf Output: %v", err)
	}
	return buf.Bytes()
}

func TestConvertDocumentBytes_Bidirectional(t *testing.T) {
	pdfBytes := buildTestPDF(t, 2)

	// PDF -> DOCX
	docxParts, err := ConvertDocumentBytes(pdfBytes, "sample.pdf", "docx")
	if err != nil || len(docxParts) == 0 || !strings.HasSuffix(docxParts[0].Filename, ".docx") {
		t.Fatalf("PDF->DOCX failed: %v, parts=%d", err, len(docxParts))
	}

	// DOCX -> PPTX
	pptxParts, err := ConvertDocumentBytes(docxParts[0].Data, docxParts[0].Filename, "pptx")
	if err != nil || len(pptxParts) == 0 || !strings.HasSuffix(pptxParts[0].Filename, ".pptx") {
		t.Fatalf("DOCX->PPTX failed: %v, parts=%d", err, len(pptxParts))
	}

	// PPTX -> PDF
	backPDF, err := ConvertDocumentBytes(pptxParts[0].Data, pptxParts[0].Filename, "pdf")
	if err != nil || len(backPDF) == 0 || !strings.HasSuffix(backPDF[0].Filename, ".pdf") {
		t.Fatalf("PPTX->PDF failed: %v, parts=%d", err, len(backPDF))
	}
}

func TestSplitPDFFileUnderLimit(t *testing.T) {
	pdfBytes := buildTestPDF(t, 12)
	tmpDir := t.TempDir()
	inPath := filepath.Join(tmpDir, "big.pdf")
	if err := os.WriteFile(inPath, pdfBytes, 0644); err != nil {
		t.Fatalf("write big.pdf: %v", err)
	}

	// Split with a small limit (~half of total size) to force multiple parts
	limit := int64(len(pdfBytes) / 2)
	if limit < 2000 {
		limit = 2000
	}
	parts, err := SplitPDFFileUnderLimit(inPath, "KitabAlAghani", limit)
	if err != nil {
		t.Fatalf("SplitPDFFileUnderLimit: %v", err)
	}
	if len(parts) < 2 {
		t.Fatalf("expected >= 2 parts when splitting under %d bytes (total=%d), got %d", limit, len(pdfBytes), len(parts))
	}
	for i, p := range parts {
		if !bytes.HasPrefix(p.Data, []byte("%PDF")) {
			t.Errorf("part %d is not valid PDF header", i)
		}
		if int64(len(p.Data)) > limit {
			t.Errorf("part %d size %d exceeds limit %d", i, len(p.Data), limit)
		}
	}
}
