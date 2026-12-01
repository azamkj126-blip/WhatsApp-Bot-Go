package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

type novelItem struct {
	Identifier string
	Title      string
	Creator    string
}

type novelSession struct {
	Results      []novelItem
	LastActivity time.Time
}

var (
	novelSessions = make(map[string]*novelSession)
	novelMu       sync.Mutex
	novelHTTP     = &http.Client{Timeout: 30 * time.Second}
)

func extractArchiveString(v interface{}) string {
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case []interface{}:
		if len(val) > 0 {
			if s, ok := val[0].(string); ok {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func searchArchiveBooks(query string) ([]novelItem, error) {
	queries := []string{
		fmt.Sprintf("title:(%s) AND mediatype:texts AND format:PDF", query),
		fmt.Sprintf("(%s) AND mediatype:texts AND format:PDF", query),
	}

	for _, q := range queries {
		apiURL := fmt.Sprintf(
			"https://archive.org/advancedsearch.php?q=%s&fl[]=identifier,title,creator&sort[]=downloads+desc&rows=10&output=json",
			url.QueryEscape(q),
		)
		resp, err := novelHTTP.Get(apiURL)
		if err != nil {
			continue
		}
		var parsed struct {
			Response struct {
				Docs []struct {
					Identifier string      `json:"identifier"`
					Title      interface{} `json:"title"`
					Creator    interface{} `json:"creator"`
				} `json:"docs"`
			} `json:"response"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&parsed)
		resp.Body.Close()
		if decErr != nil || len(parsed.Response.Docs) == 0 {
			continue
		}

		var items []novelItem
		for _, d := range parsed.Response.Docs {
			title := extractArchiveString(d.Title)
			if title == "" {
				title = d.Identifier
			}
			creator := extractArchiveString(d.Creator)
			items = append(items, novelItem{
				Identifier: d.Identifier,
				Title:      title,
				Creator:    creator,
			})
		}
		if len(items) > 0 {
			return items, nil
		}
	}
	return nil, nil
}

func HandleNovelCommand(ctx *BotContext) {
	parts := strings.Fields(ctx.Text)
	if len(parts) < 2 {
		sendMessage(ctx, "اكتب اسم الرواية أو الكتاب بعد الأمر.\nمثال: `.رواية أرض زيكولا` أو `.رواية Harry Potter`")
		return
	}
	query := strings.TrimSpace(strings.Join(parts[1:], " "))

	go func() {
		items, err := searchArchiveBooks(query)
		if err != nil || len(items) == 0 {
			sendMessage(ctx, "ما لقيت روايات أو كتب PDF بهذا الاسم.")
			return
		}

		var sb strings.Builder
		sb.WriteString("*نتائج الروايات والكتب (PDF):*\n\n")
		for i, it := range items {
			if it.Creator != "" && strings.ToLower(it.Creator) != "unknown" {
				sb.WriteString(fmt.Sprintf("%d. *%s* — %s\n", i+1, it.Title, it.Creator))
			} else {
				sb.WriteString(fmt.Sprintf("%d. *%s*\n", i+1, it.Title))
			}
		}
		sb.WriteString("\nاكتب رقم الرواية لتحميلها PDF (مثال: `1` أو `.رقم 1`)")

		sessKey := ctx.ChatID.String() + "_" + ctx.Sender.User
		novelMu.Lock()
		novelSessions[sessKey] = &novelSession{
			Results:      items,
			LastActivity: time.Now(),
		}
		novelMu.Unlock()

		sendMessage(ctx, sb.String())
	}()
}

func HandleNovelSession(ctx *BotContext) bool {
	text := strings.TrimSpace(ctx.Text)
	if text == "" {
		return false
	}

	sessKey := ctx.ChatID.String() + "_" + ctx.Sender.User
	novelMu.Lock()
	sess := novelSessions[sessKey]
	if sess != nil && time.Since(sess.LastActivity) > 20*time.Minute {
		delete(novelSessions, sessKey)
		sess = nil
	}
	novelMu.Unlock()

	if sess == nil {
		return false
	}

	lower := strings.ToLower(text)
	if lower == ".الغاء" || lower == ".إلغاء" {
		novelMu.Lock()
		delete(novelSessions, sessKey)
		novelMu.Unlock()
		return true
	}

	numStr := strings.TrimPrefix(lower, ".رقم")
	numStr = strings.TrimPrefix(strings.TrimSpace(numStr), ".")
	num, err := strconv.Atoi(strings.TrimSpace(numStr))
	if err != nil || num < 1 || num > len(sess.Results) {
		return false
	}

	selected := sess.Results[num-1]
	go downloadAndSendNovelPDF(ctx, selected)
	return true
}

func downloadAndSendNovelPDF(ctx *BotContext, item novelItem) {
	defer debug.FreeOSMemory()

	metaURL := fmt.Sprintf("https://archive.org/metadata/%s/files", url.PathEscape(item.Identifier))
	resp, err := novelHTTP.Get(metaURL)
	if err != nil {
		sendMessage(ctx, "تعذر جلب ملفات الرواية.")
		return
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
		sendMessage(ctx, "فشل قراءة بيانات ملف الرواية.")
		return
	}

	const maxBytes = int64(48 * 1024 * 1024)
	var bestName string
	var bestScore int
	for _, f := range meta.Result {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".pdf") {
			continue
		}
		sz, _ := strconv.ParseInt(f.Size, 10, 64)
		if sz > maxBytes {
			continue
		}
		score := 1
		if f.Source == "original" {
			score += 10
		}
		if !strings.HasSuffix(strings.ToLower(f.Name), "_text.pdf") && !strings.HasSuffix(strings.ToLower(f.Name), "_bw.pdf") {
			score += 5
		}
		if score > bestScore {
			bestScore = score
			bestName = f.Name
		}
	}

	if bestName == "" {
		sendMessage(ctx, "ملف هذه الرواية غير متوفر بصيغة PDF بحجم مناسب للواتساب (أكبر من 48MB). جرّب نتيجة أخرى.")
		return
	}

	// Encode path segments safely
	segments := strings.Split(bestName, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	dlURL := fmt.Sprintf("https://archive.org/download/%s/%s", url.PathEscape(item.Identifier), strings.Join(segments, "/"))

	dlResp, err := novelHTTP.Get(dlURL)
	if err != nil || dlResp.StatusCode != 200 {
		if dlResp != nil {
			dlResp.Body.Close()
		}
		sendMessage(ctx, "فشل تحميل ملف الـ PDF.")
		return
	}
	defer dlResp.Body.Close()

	pdfData, err := io.ReadAll(io.LimitReader(dlResp.Body, maxBytes+1))
	if err != nil || int64(len(pdfData)) > maxBytes || len(pdfData) == 0 {
		sendMessage(ctx, "حجم ملف الرواية يتجاوز الحد المسموح للواتساب (48MB).")
		return
	}

	up, err := ctx.Client.Upload(context.Background(), pdfData, whatsmeow.MediaDocument)
	if err != nil {
		sendMessage(ctx, "فشل رفع الرواية للواتساب.")
		return
	}

	safeTitle := strings.ReplaceAll(item.Title, "/", "-")
	if len(safeTitle) > 80 {
		safeTitle = safeTitle[:80]
	}
	fileName := safeTitle + ".pdf"

	docMsg := &waProto.DocumentMessage{
		URL:           proto.String(up.URL),
		DirectPath:    proto.String(up.DirectPath),
		MediaKey:      up.MediaKey,
		Mimetype:      proto.String("application/pdf"),
		FileEncSHA256: up.FileEncSHA256,
		FileSHA256:    up.FileSHA256,
		FileLength:    proto.Uint64(uint64(len(pdfData))),
		Title:         proto.String(fileName),
		FileName:      proto.String(fileName),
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
