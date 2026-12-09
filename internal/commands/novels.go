package commands

import (
	"context"
	"encoding/json"
	"fmt"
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
	Step         int    // 0: pick source, 1: type query, 2: pick book
	Source       string // "archive", "openlibrary", "all"
	PendingQuery string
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
	pendingQuery := ""
	if len(parts) >= 2 {
		pendingQuery = strings.TrimSpace(strings.Join(parts[1:], " "))
	}

	sessKey := ctx.ChatID.String() + "_" + ctx.Sender.User
	novelMu.Lock()
	novelSessions[sessKey] = &novelSession{
		Step:         0,
		PendingQuery: pendingQuery,
		LastActivity: time.Now(),
	}
	novelMu.Unlock()

	sendMessage(ctx, "*[ الكتب والروايات — اختر المصدر ]*\n\n1. Archive.org (كتب عربية وعالمية PDF)\n2. OpenLibrary (مكتبة أوبن لايبراري)\n3. الكل (بحث شامل)\n\nأرسل رقم المصدر (1 أو 2 أو 3):")
}

func runWhatsAppNovelSearch(ctx *BotContext, sessKey, source, query string) {
	go func() {
		found, err := SearchNovelsBySourceClean(source, query)
		if err != nil || len(found) == 0 {
			msg := "ما لقيت روايات أو كتب PDF بهذا الاسم."
			if err != nil {
				msg = err.Error()
			}
			sendMessage(ctx, msg)
			return
		}
		var items []novelItem
		var sb strings.Builder
		sb.WriteString("*نتائج الروايات والكتب (PDF):*\n\n")
		for i, it := range found {
			items = append(items, novelItem{Identifier: it.Identifier, Title: it.Title, Creator: it.Creator})
			if it.Creator != "" && strings.ToLower(it.Creator) != "unknown" {
				sb.WriteString(fmt.Sprintf("%d. *%s* — %s\n", i+1, it.Title, it.Creator))
			} else {
				sb.WriteString(fmt.Sprintf("%d. *%s*\n", i+1, it.Title))
			}
		}
		sb.WriteString("\nاكتب رقم الكتاب لتحميله PDF (مثال: `1` أو `.رقم 1`)")

		novelMu.Lock()
		novelSessions[sessKey] = &novelSession{
			Step:         2,
			Source:       source,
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

	if sess.Step == 0 {
		srcMap := map[string]string{"1": "archive", "2": "openlibrary", "3": "all"}
		clean := strings.TrimSpace(strings.TrimPrefix(lower, "."))
		src, ok := srcMap[clean]
		if !ok {
			return false
		}
		novelMu.Lock()
		sess.Source = src
		sess.LastActivity = time.Now()
		pq := sess.PendingQuery
		if pq == "" {
			sess.Step = 1
		}
		novelMu.Unlock()
		if pq != "" {
			runWhatsAppNovelSearch(ctx, sessKey, src, pq)
		} else {
			sendMessage(ctx, "أرسل الآن اسم الكتاب أو الرواية للبحث:")
		}
		return true
	}

	if sess.Step == 1 {
		if strings.HasPrefix(text, ".") || strings.HasPrefix(text, "/") {
			return false
		}
		runWhatsAppNovelSearch(ctx, sessKey, sess.Source, text)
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
	parts, err := BuildNovelPDFParts(NovelCandidate{
		Identifier: item.Identifier,
		Title:      item.Title,
		Creator:    item.Creator,
	})
	if err != nil || len(parts) == 0 {
		if err != nil {
			sendMessage(ctx, err.Error())
		} else {
			sendMessage(ctx, "تعذر تحميل ملف الكتاب.")
		}
		return
	}
	if len(parts) > 1 {
		sendMessage(ctx, fmt.Sprintf("حجم الكتاب يتجاوز الحد، تم تقسيمه تلقائياً إلى %d أجزاء PDF.", len(parts)))
	}
	for _, part := range parts {
		up, err := ctx.Client.Upload(context.Background(), part.Data, whatsmeow.MediaDocument)
		if err != nil {
			sendMessage(ctx, "فشل رفع جزء من الكتاب للواتساب.")
			return
		}
		docMsg := &waProto.DocumentMessage{
			URL:           proto.String(up.URL),
			DirectPath:    proto.String(up.DirectPath),
			MediaKey:      up.MediaKey,
			Mimetype:      proto.String("application/pdf"),
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(part.Data))),
			Title:         proto.String(part.Filename),
			FileName:      proto.String(part.Filename),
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
}
