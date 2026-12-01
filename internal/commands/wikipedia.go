package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

var wikiHTTP = &http.Client{Timeout: 15 * time.Second}

type wikiSummary struct {
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Extract     string `json:"extract"`
	Thumbnail   struct {
		Source string `json:"source"`
	} `json:"thumbnail"`
	ContentURLs struct {
		Desktop struct {
			Page string `json:"page"`
		} `json:"desktop"`
	} `json:"content_urls"`
}

func searchWikiTitle(lang, query string) (string, error) {
	u := fmt.Sprintf("https://%s.wikipedia.org/w/api.php?action=query&list=search&srsearch=%s&srlimit=1&format=json",
		lang, url.QueryEscape(query))
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "WhatsAppBot-Wiki/1.0")

	resp, err := wikiHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var parsed struct {
		Query struct {
			Search []struct {
				Title string `json:"title"`
			} `json:"search"`
		} `json:"query"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || len(parsed.Query.Search) == 0 {
		return "", fmt.Errorf("not found")
	}
	return parsed.Query.Search[0].Title, nil
}

func fetchWikiSummary(lang, title string) (*wikiSummary, error) {
	slug := strings.ReplaceAll(strings.TrimSpace(title), " ", "_")
	u := fmt.Sprintf("https://%s.wikipedia.org/api/rest_v1/page/summary/%s", lang, url.PathEscape(slug))
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "WhatsAppBot-Wiki/1.0")

	resp, err := wikiHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}

	var sum wikiSummary
	if err := json.NewDecoder(resp.Body).Decode(&sum); err != nil {
		return nil, err
	}
	if sum.Extract == "" {
		return nil, fmt.Errorf("empty extract")
	}
	return &sum, nil
}

func extractWikiQuery(text string) string {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{".ويكيبيديا", ".ويكي", ".من هو", ".من هي"} {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(trimmed[len(prefix):])
		}
	}
	return ""
}

// HandleWikipedia fetches an Arabic (or fallback English) Wikipedia summary + thumbnail (.ويكيبيديا / .من هو).
func HandleWikipedia(ctx *BotContext) {
	query := extractWikiQuery(ctx.Text)
	if query == "" {
		sendMessage(ctx, "اكتب اسم الشخصية أو الموضوع بعد الأمر.\nمثال: `.من هو إيلون ماسك` أو `.ويكيبيديا الذكاء الاصطناعي`")
		return
	}

	go func() {
		var sum *wikiSummary
		lang := "ar"

		// Try Arabic Wikipedia first (direct search -> REST summary)
		if title, err := searchWikiTitle("ar", query); err == nil {
			if s, sErr := fetchWikiSummary("ar", title); sErr == nil {
				sum = s
			}
		}
		// Fallback to English Wikipedia if Arabic has no matching article
		if sum == nil {
			lang = "en"
			if title, err := searchWikiTitle("en", query); err == nil {
				if s, sErr := fetchWikiSummary("en", title); sErr == nil {
					sum = s
				}
			}
		}

		if sum == nil {
			sendMessage(ctx, fmt.Sprintf("ما لقيت مقالة في ويكيبيديا لـ *%s*.", query))
			return
		}

		extract := strings.TrimSpace(sum.Extract)
		if len([]rune(extract)) > 900 {
			extract = string([]rune(extract)[:900]) + "…"
		}
		if lang == "en" {
			if tr := translateSafe(extract, "ar"); tr != "" {
				extract = tr
			}
		}

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("*%s*\n", sum.Title))
		if sum.Description != "" {
			desc := sum.Description
			if lang == "en" {
				if tr := translateSafe(desc, "ar"); tr != "" {
					desc = tr
				}
			}
			sb.WriteString(fmt.Sprintf("_%s_\n", desc))
		}
		sb.WriteString("\n" + extract)
		if sum.ContentURLs.Desktop.Page != "" {
			sb.WriteString("\n\n🔗 " + sum.ContentURLs.Desktop.Page)
		}
		caption := strings.TrimSpace(sb.String())

		if sum.Thumbnail.Source != "" {
			req, _ := http.NewRequest("GET", sum.Thumbnail.Source, nil)
			req.Header.Set("User-Agent", "WhatsAppBot-Wiki/1.0")
			if iResp, err := wikiHTTP.Do(req); err == nil {
				imgData, rErr := io.ReadAll(io.LimitReader(iResp.Body, 5*1024*1024))
				iResp.Body.Close()
				if rErr == nil && len(imgData) > 0 && iResp.StatusCode == 200 {
					if up, uErr := ctx.Client.Upload(context.Background(), imgData, whatsmeow.MediaImage); uErr == nil {
						imgMsg := &waProto.ImageMessage{
							Caption:       proto.String(caption),
							URL:           proto.String(up.URL),
							DirectPath:    proto.String(up.DirectPath),
							MediaKey:      up.MediaKey,
							Mimetype:      proto.String("image/jpeg"),
							FileEncSHA256: up.FileEncSHA256,
							FileSHA256:    up.FileSHA256,
							FileLength:    proto.Uint64(uint64(len(imgData))),
							ContextInfo: &waProto.ContextInfo{
								StanzaID:      proto.String(ctx.Event.Info.ID),
								Participant:   proto.String(ctx.Event.Info.Sender.String()),
								QuotedMessage: ctx.Event.Message,
							},
						}
						if _, sErr := ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{ImageMessage: imgMsg}); sErr == nil {
							return
						}
					}
				}
			}
		}

		sendMessage(ctx, caption)
	}()
}
