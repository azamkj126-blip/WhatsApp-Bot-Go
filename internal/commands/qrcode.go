package commands

import (
	"context"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

func HandleQRCode(ctx *BotContext) {
	text := strings.TrimSpace(ctx.Text)
	lower := strings.ToLower(text)

	var content string
	if strings.HasPrefix(lower, ".qr code") {
		content = strings.TrimSpace(text[len(".qr code"):])
	} else if strings.HasPrefix(lower, ".qr") {
		content = strings.TrimSpace(text[len(".qr"):])
	}

	// If no inline link/text, check the replied-to message
	if content == "" {
		uMsg := UnwrapMessage(ctx.Event.Message)
		if uMsg != nil && uMsg.GetExtendedTextMessage() != nil && uMsg.GetExtendedTextMessage().GetContextInfo() != nil {
			quoted := UnwrapMessage(uMsg.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage())
			if quoted != nil {
				if quoted.GetConversation() != "" {
					content = quoted.GetConversation()
				} else if quoted.GetExtendedTextMessage() != nil {
					content = quoted.GetExtendedTextMessage().GetText()
				} else if quoted.GetImageMessage() != nil {
					content = quoted.GetImageMessage().GetCaption()
				} else if quoted.GetVideoMessage() != nil {
					content = quoted.GetVideoMessage().GetCaption()
				} else if quoted.GetDocumentMessage() != nil {
					content = quoted.GetDocumentMessage().GetCaption()
				}
			}
		}
		content = strings.TrimSpace(content)
	}

	if content == "" {
		sendMessage(ctx, "أرسل الرابط مع الأمر أو رد على رسالة فيها رابط بـ `.qr code`\nمثال: `.qr code https://google.com`")
		return
	}

	pngBytes, err := qrcode.Encode(content, qrcode.Medium, 512)
	if err != nil || len(pngBytes) == 0 {
		sendMessage(ctx, "فشل إنشاء رمز QR.")
		return
	}

	resp, err := ctx.Client.Upload(context.Background(), pngBytes, whatsmeow.MediaImage)
	if err != nil {
		sendMessage(ctx, "فشل رفع صورة QR.")
		return
	}

	msg := &waProto.Message{
		ImageMessage: &waProto.ImageMessage{
			URL:           proto.String(resp.URL),
			DirectPath:    proto.String(resp.DirectPath),
			MediaKey:      resp.MediaKey,
			Mimetype:      proto.String("image/png"),
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(pngBytes))),
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(ctx.Event.Info.ID),
				Participant:   proto.String(ctx.Event.Info.Sender.String()),
				QuotedMessage: ctx.Event.Message,
			},
		},
	}
	ctx.Client.SendMessage(context.Background(), ctx.ChatID, msg)
}
