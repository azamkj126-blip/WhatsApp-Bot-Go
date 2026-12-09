package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

const (
	externalWorkRoot   = "/media/lennox/69098ba7-ec9f-47fd-a396-4b766a2adf59/bot_work"
	converterVenvPy    = "/media/lennox/69098ba7-ec9f-47fd-a396-4b766a2adf59/converter_venv/bin/python"
	telegramMaxFileSz  = int64(46 * 1024 * 1024)
)

// ConvertedFilePart represents a converted or split document ready for sending.
type ConvertedFilePart struct {
	Data     []byte
	Filename string
	Mimetype string
}

func resolveConverterPython() string {
	if _, err := os.Stat(converterVenvPy); err == nil {
		return converterVenvPy
	}
	return "python3"
}

func resolveDocToolsScript() string {
	candidates := []string{
		"internal/commands/doc_tools.py",
		"/home/lennox/Desktop/اهها/Go_Bot/internal/commands/doc_tools.py",
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return "internal/commands/doc_tools.py"
}

func makeTempWorkDir(prefix string) (string, error) {
	base := os.TempDir()
	if info, err := os.Stat("/media/lennox/69098ba7-ec9f-47fd-a396-4b766a2adf59"); err == nil && info.IsDir() {
		_ = os.MkdirAll(externalWorkRoot, 0755)
		base = externalWorkRoot
	}
	return os.MkdirTemp(base, prefix+"_*")
}

func mimetypeForExt(filename string) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".pdf":
		return "application/pdf"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".zip":
		return "application/zip"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	default:
		return "application/octet-stream"
	}
}

// SplitPDFFileUnderLimit splits a large PDF file into valid, directly-readable PDF parts each <= maxBytes.
func SplitPDFFileUnderLimit(pdfPath, baseName string, maxBytes int64) ([]ConvertedFilePart, error) {
	defer debug.FreeOSMemory()
	if maxBytes <= 0 {
		maxBytes = telegramMaxFileSz
	}
	workDir, err := makeTempWorkDir("pdfsplit")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	safeBase := strings.ReplaceAll(strings.TrimSuffix(baseName, ".pdf"), "/", "-")
	if safeBase == "" {
		safeBase = "Book"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, resolveConverterPython(), resolveDocToolsScript(), "split_pdf", pdfPath, workDir, safeBase, fmt.Sprintf("%d", maxBytes))
	outBytes, err := cmd.CombinedOutput()
	if err != nil {
		// Pure-Go fallback: split into <= maxBytes binary parts if Python/pypdf is unavailable (e.g. Render)
		raw, rErr := os.ReadFile(pdfPath)
		if rErr != nil || len(raw) == 0 {
			return nil, fmt.Errorf("فشل تقسيم الملف: %s (%v)", strings.TrimSpace(string(outBytes)), err)
		}
		total := (int64(len(raw)) + maxBytes - 1) / maxBytes
		var fallbackParts []ConvertedFilePart
		for i := int64(0); i < total; i++ {
			start := i * maxBytes
			end := start + maxBytes
			if end > int64(len(raw)) {
				end = int64(len(raw))
			}
			fallbackParts = append(fallbackParts, ConvertedFilePart{
				Data:     raw[start:end],
				Filename: fmt.Sprintf("%s.pdf.part%03d", safeBase, i+1),
				Mimetype: "application/octet-stream",
			})
		}
		return fallbackParts, nil
	}

	var parsed struct {
		Parts []string `json:"parts"`
	}
	lines := strings.Split(strings.TrimSpace(string(outBytes)), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &parsed); err != nil || len(parsed.Parts) == 0 {
		return nil, fmt.Errorf("تعذر قراءة أجزاء الـ PDF المقسمة")
	}

	var parts []ConvertedFilePart
	for _, p := range parsed.Parts {
		data, err := os.ReadFile(p)
		if err != nil || len(data) == 0 {
			continue
		}
		parts = append(parts, ConvertedFilePart{
			Data:     data,
			Filename: filepath.Base(p),
			Mimetype: "application/pdf",
		})
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("لم ينتج أي جزء صالح بعد التقسيم")
	}
	return parts, nil
}

// ConvertDocumentBytes converts any document/image between PDF, Word (DOCX), PowerPoint (PPTX), Excel (XLSX), Canva exports, and Images.
func ConvertDocumentBytes(inputBytes []byte, inputFilename, targetFormat string) ([]ConvertedFilePart, error) {
	defer debug.FreeOSMemory()
	if len(inputBytes) == 0 {
		return nil, fmt.Errorf("الملف المرسل فارغ")
	}
	workDir, err := makeTempWorkDir("docconv")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	cleanName := filepath.Base(strings.TrimSpace(inputFilename))
	if cleanName == "" || cleanName == "." || !strings.Contains(cleanName, ".") {
		cleanName = "document.pdf"
	}
	inPath := filepath.Join(workDir, cleanName)
	outDir := filepath.Join(workDir, "out")
	if err := os.WriteFile(inPath, inputBytes, 0644); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, resolveConverterPython(), resolveDocToolsScript(), "convert", inPath, targetFormat, outDir)
	outBytes, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("تعذر تحويل الملف (%s -> %s): %s", filepath.Ext(cleanName), targetFormat, strings.TrimSpace(string(outBytes)))
	}

	var parsed struct {
		Outputs []string `json:"outputs"`
	}
	lines := strings.Split(strings.TrimSpace(string(outBytes)), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &parsed); err != nil || len(parsed.Outputs) == 0 {
		return nil, fmt.Errorf("تعذر إخراج الملف المحول")
	}

	var results []ConvertedFilePart
	for _, op := range parsed.Outputs {
		b, err := os.ReadFile(op)
		if err != nil || len(b) == 0 {
			continue
		}
		if strings.HasSuffix(strings.ToLower(op), ".pdf") && int64(len(b)) > telegramMaxFileSz {
			splitParts, splitErr := SplitPDFFileUnderLimit(op, filepath.Base(op), telegramMaxFileSz)
			if splitErr == nil && len(splitParts) > 0 {
				results = append(results, splitParts...)
				continue
			}
		}
		results = append(results, ConvertedFilePart{
			Data:     b,
			Filename: filepath.Base(op),
			Mimetype: mimetypeForExt(op),
		})
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("لم يتم إنتاج ملف محول")
	}
	return results, nil
}

// FormatConverterHelpText returns clean emoji-free documentation for the bidirectional document converter.
func FormatConverterHelpText() string {
	return `[ محول المستندات والملفات الاحترافي ]
----------------------
رد على أي ملف (PDF / Word / PowerPoint / Excel / صورة / تصدير Canva) ثم أرسل:
• .تحويل word   (أو docx) — تحويل إلى Word قابل للتعديل
• .تحويل pptx   (أو ppt)  — تحويل إلى PowerPoint شرائح عرض
• .تحويل pdf             — تحويل إلى PDF عالي الدقة
• .تحويل xlsx   (أو excel)— استخراج الجداول والنصوص إلى Excel
• .تحويل صور    (أو png)  — استخراج الصفحات/الشرائح كصور ZIP
• .تحويل canva           — تجهيز/تحويل ملفات Canva (PDF/PPTX/Word)
• .تحويل ضغط             — ضغط حجم ملفات PDF الكبيرة`
}

// HandleConvertCommand executes .تحويل on WhatsApp for quoted or direct documents/images.
func HandleConvertCommand(ctx *BotContext) {
	parts := strings.Fields(ctx.Text)
	if len(parts) < 2 {
		sendMessage(ctx, FormatConverterHelpText())
		return
	}
	target := strings.Join(parts[1:], " ")

	uMsg := UnwrapMessage(ctx.Event.Message)
	var fileData []byte
	var fileName string
	var dlErr error

	if uMsg != nil {
		if doc := uMsg.GetDocumentMessage(); doc != nil {
			fileData, dlErr = ctx.Client.Download(context.Background(), doc)
			fileName = doc.GetFileName()
		} else if img := uMsg.GetImageMessage(); img != nil {
			fileData, dlErr = ctx.Client.Download(context.Background(), img)
			fileName = "image.jpg"
		} else if ext := uMsg.GetExtendedTextMessage(); ext != nil && ext.GetContextInfo() != nil && ext.GetContextInfo().GetQuotedMessage() != nil {
			q := UnwrapMessage(ext.GetContextInfo().GetQuotedMessage())
			if q != nil {
				if doc := q.GetDocumentMessage(); doc != nil {
					fileData, dlErr = ctx.Client.Download(context.Background(), doc)
					fileName = doc.GetFileName()
				} else if img := q.GetImageMessage(); img != nil {
					fileData, dlErr = ctx.Client.Download(context.Background(), img)
					fileName = "image.jpg"
				}
			}
		}
	}

	if dlErr != nil {
		sendMessage(ctx, "فشل تحميل الملف للتحويل.")
		return
	}
	if len(fileData) == 0 {
		sendMessage(ctx, "رد على ملف (PDF / Word / PPTX / Excel / صورة / Canva) بالأمر:\n.تحويل word\nأو .تحويل pptx\nأو .تحويل pdf")
		return
	}

	sendMessage(ctx, "جاري تحويل الملف، انتظر قليلاً...")
	go func() {
		converted, err := ConvertDocumentBytes(fileData, fileName, target)
		if err != nil {
			sendMessage(ctx, err.Error())
			return
		}
		for _, outPart := range converted {
			up, err := ctx.Client.Upload(context.Background(), outPart.Data, whatsmeow.MediaDocument)
			if err != nil {
				sendMessage(ctx, "فشل رفع الملف المحول.")
				return
			}
			docMsg := &waProto.DocumentMessage{
				URL:           proto.String(up.URL),
				DirectPath:    proto.String(up.DirectPath),
				MediaKey:      up.MediaKey,
				Mimetype:      proto.String(outPart.Mimetype),
				FileEncSHA256: up.FileEncSHA256,
				FileSHA256:    up.FileSHA256,
				FileLength:    proto.Uint64(uint64(len(outPart.Data))),
				Title:         proto.String(outPart.Filename),
				FileName:      proto.String(outPart.Filename),
				ContextInfo: &waProto.ContextInfo{
					StanzaID:      proto.String(ctx.Event.Info.ID),
					Participant:   proto.String(ctx.Event.Info.Sender.String()),
					QuotedMessage: ctx.Event.Message,
				},
			}
			ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
				DocumentMessage: docMsg,
			})
		}
	}()
}
