package commands

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

type mailTmDomainsResp struct {
	Members []struct {
		Domain   string `json:"domain"`
		IsActive bool   `json:"isActive"`
	} `json:"hydra:member"`
}

type mailTmTokenResp struct {
	Token string `json:"token"`
}

type mailTmMessagesResp struct {
	Members []struct {
		ID      string `json:"id"`
		Subject string `json:"subject"`
		Intro   string `json:"intro"`
		From    struct {
			Address string `json:"address"`
			Name    string `json:"name"`
		} `json:"from"`
	} `json:"hydra:member"`
}

type mailTmMessageDetail struct {
	Text string `json:"text"`
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func HandleTempMail(ctx *BotContext) {
	sendMessage(ctx, "جاري إنشاء إيميلك المؤقت...")

	client := &http.Client{Timeout: 10 * time.Second}

	// 1. Get active domain from mail.tm
	domResp, err := client.Get("https://api.mail.tm/domains")
	if err != nil {
		sendMessage(ctx, "حدث خطأ أثناء الاتصال بخدمة الإيميل، جرب مرة ثانية.")
		return
	}
	defer domResp.Body.Close()

	var domains mailTmDomainsResp
	if err := json.NewDecoder(domResp.Body).Decode(&domains); err != nil || len(domains.Members) == 0 {
		sendMessage(ctx, "فشل في جلب دومين الإيميل المؤقت.")
		return
	}

	domain := ""
	for _, d := range domains.Members {
		if d.IsActive {
			domain = d.Domain
			break
		}
	}
	if domain == "" {
		domain = domains.Members[0].Domain
	}

	emailAddr := fmt.Sprintf("u%s@%s", randomHex(5), domain)
	password := randomHex(8)

	// 2. Create account
	creds := map[string]string{"address": emailAddr, "password": password}
	credsBytes, _ := json.Marshal(creds)

	accResp, err := client.Post("https://api.mail.tm/accounts", "application/json", bytes.NewReader(credsBytes))
	if err != nil || accResp.StatusCode >= 300 {
		if accResp != nil {
			accResp.Body.Close()
		}
		sendMessage(ctx, "فشل في إنشاء حساب الإيميل المؤقت.")
		return
	}
	accResp.Body.Close()

	// 3. Get auth token
	tokResp, err := client.Post("https://api.mail.tm/token", "application/json", bytes.NewReader(credsBytes))
	if err != nil || tokResp.StatusCode >= 300 {
		if tokResp != nil {
			tokResp.Body.Close()
		}
		sendMessage(ctx, "فشل في توثيق الإيميل المؤقت.")
		return
	}
	defer tokResp.Body.Close()

	var tokenData mailTmTokenResp
	if err := json.NewDecoder(tokResp.Body).Decode(&tokenData); err != nil || tokenData.Token == "" {
		sendMessage(ctx, "فشل في استلام توكن الإيميل.")
		return
	}

	msg := fmt.Sprintf("*تم إنشاء إيميلك المؤقت بنجاح!*\n\nالإيميل: `%s`\n\nالإيميل شغال لمدة 15 دقيقة، وأي رسالة أو كود تفعيل بيوصل عليه راح أحوله لك هنا فوراً!", emailAddr)
	ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
		ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String(msg)},
	})

	go pollTempMail(ctx.Client, ctx.ChatID, tokenData.Token)
}

func pollTempMail(client *whatsmeow.Client, chatID types.JID, token string) {
	seen := make(map[string]bool)
	endTime := time.Now().Add(15 * time.Minute)
	httpClient := &http.Client{Timeout: 10 * time.Second}

	for time.Now().Before(endTime) {
		time.Sleep(5 * time.Second)

		req, _ := http.NewRequest("GET", "https://api.mail.tm/messages", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := httpClient.Do(req)
		if err != nil {
			continue
		}

		var listResp mailTmMessagesResp
		if err := json.NewDecoder(resp.Body).Decode(&listResp); err == nil {
			for _, m := range listResp.Members {
				if !seen[m.ID] {
					seen[m.ID] = true

					body := m.Intro
					detReq, _ := http.NewRequest("GET", "https://api.mail.tm/messages/"+m.ID, nil)
					detReq.Header.Set("Authorization", "Bearer "+token)
					if detResp, err := httpClient.Do(detReq); err == nil {
						var detail mailTmMessageDetail
						if json.NewDecoder(detResp.Body).Decode(&detail) == nil && strings.TrimSpace(detail.Text) != "" {
							body = strings.TrimSpace(detail.Text)
						}
						detResp.Body.Close()
					}

					from := m.From.Address
					if m.From.Name != "" {
						from = fmt.Sprintf("%s (%s)", m.From.Name, m.From.Address)
					}
					alertMsg := fmt.Sprintf("*رسالة جديدة وصلت لإيميلك!*\n\n*من:* %s\n*الموضوع:* %s\n\n*الرسالة:*\n%s", from, m.Subject, body)
					client.SendMessage(context.Background(), chatID, &waProto.Message{
						ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String(alertMsg)},
					})
				}
			}
		}
		resp.Body.Close()
	}

	expiryMsg := "⌛ *انتهت صلاحية إيميلك المؤقت (15 دقيقة).* لو احتجت إيميل ثاني أرسل `.ايميل` من جديد."
	client.SendMessage(context.Background(), chatID, &waProto.Message{
		ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String(expiryMsg)},
	})
}
