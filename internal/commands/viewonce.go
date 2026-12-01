package commands

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

const maxViewOnceItems = 25

type viewOnceItem struct {
	FilePath   string
	MediaType  whatsmeow.MediaType
	Mimetype   string
	PTT        bool
	Seconds    uint32
	Caption    string
	SenderName string
	SenderUser string
	ChatName   string
	CapturedAt time.Time
}

var (
	voMu    sync.Mutex
	voRing  []viewOnceItem
)

// CaptureViewOnceSilent downloads and archives ViewOnce media silently without alerting anyone.
func CaptureViewOnceSilent(client *whatsmeow.Client, v *events.Message, uMsg *waProto.Message) {
	if client == nil || v == nil || uMsg == nil {
		return
	}

	var dl whatsmeow.DownloadableMessage
	var mediaType whatsmeow.MediaType
	var mime, caption string
	var ptt bool
	var sec uint32

	switch {
	case uMsg.GetImageMessage() != nil:
		img := uMsg.GetImageMessage()
		dl = img
		mediaType = whatsmeow.MediaImage
		mime = img.GetMimetype()
		caption = img.GetCaption()
	case uMsg.GetVideoMessage() != nil:
		vid := uMsg.GetVideoMessage()
		dl = vid
		mediaType = whatsmeow.MediaVideo
		mime = vid.GetMimetype()
		caption = vid.GetCaption()
		sec = vid.GetSeconds()
	case uMsg.GetAudioMessage() != nil:
		aud := uMsg.GetAudioMessage()
		dl = aud
		mediaType = whatsmeow.MediaAudio
		mime = aud.GetMimetype()
		ptt = aud.GetPTT()
		sec = aud.GetSeconds()
	default:
		return
	}

	data, err := client.Download(context.Background(), dl)
	if err != nil || len(data) == 0 {
		return
	}

	// Keep under 35MB to protect disk/RAM on small hosts
	if len(data) > 35*1024*1024 {
		return
	}

	tmpPath := filepath.Join(os.TempDir(), fmt.Sprintf("vo_%d_%s.bin", time.Now().UnixNano(), v.Info.ID))
	if err := os.WriteFile(tmpPath, data, 0600); err != nil {
		return
	}

	senderName := strings.TrimSpace(v.Info.PushName)
	if senderName == "" {
		senderName = v.Info.Sender.User
	}

	chatLabel := "محادثة خاصة"
	if strings.HasSuffix(v.Info.Chat.String(), "@g.us") {
		chatLabel = "قروب"
		if gInfo, gErr := client.GetGroupInfo(context.Background(), v.Info.Chat); gErr == nil && gInfo != nil && gInfo.Name != "" {
			chatLabel = "قروب: " + gInfo.Name
		}
	}

	item := viewOnceItem{
		FilePath:   tmpPath,
		MediaType:  mediaType,
		Mimetype:   mime,
		PTT:        ptt,
		Seconds:    sec,
		Caption:    caption,
		SenderName: senderName,
		SenderUser: v.Info.Sender.User,
		ChatName:   chatLabel,
		CapturedAt: time.Now(),
	}

	voMu.Lock()
	voRing = append(voRing, item)
	for len(voRing) > maxViewOnceItems {
		old := voRing[0]
		voRing = voRing[1:]
		_ = os.Remove(old.FilePath)
	}
	voMu.Unlock()
}

// HandleRetrieveViewOnce sends the last N silently captured ViewOnce items to the owner's self-chat.
// Intentionally excluded from .اوامر.
func HandleRetrieveViewOnce(ctx *BotContext) {
	if ctx == nil || ctx.Client == nil || ctx.Client.Store == nil || ctx.Client.Store.ID == nil {
		return
	}
	if !ctx.Event.Info.IsFromMe && !isAllowedUser(ctx) {
		return
	}

	myJID := ctx.Client.Store.ID.ToNonAD()
	// Only respond in the owner's self-chat so nothing ever leaks to another chat
	if ctx.ChatID.User != myJID.User {
		return
	}

	count := 1
	parts := strings.Fields(ctx.Text)
	if len(parts) >= 3 {
		if n, err := strconv.Atoi(parts[2]); err == nil && n > 0 {
			count = n
		}
	}
	if count > maxViewOnceItems {
		count = maxViewOnceItems
	}

	voMu.Lock()
	total := len(voRing)
	if total == 0 {
		voMu.Unlock()
		sendMessage(ctx, "لا توجد رسائل عرض لمرة واحدة محفوظة حالياً.")
		return
	}
	start := total - count
	if start < 0 {
		start = 0
	}
	selected := make([]viewOnceItem, len(voRing[start:]))
	copy(selected, voRing[start:])
	voMu.Unlock()

	go func() {
		for _, item := range selected {
			data, err := os.ReadFile(item.FilePath)
			if err != nil || len(data) == 0 {
				continue
			}

			up, err := ctx.Client.Upload(context.Background(), data, item.MediaType)
			if err != nil {
				continue
			}

			metaCaption := fmt.Sprintf("👤 من: %s (%s)\n📍 %s\n🕒 %s",
				item.SenderName, item.SenderUser, item.ChatName, item.CapturedAt.Format("15:04"))
			if item.Caption != "" {
				metaCaption = item.Caption + "\n\n" + metaCaption
			}

			msg := &waProto.Message{}
			switch item.MediaType {
			case whatsmeow.MediaImage:
				mime := item.Mimetype
				if mime == "" {
					mime = "image/jpeg"
				}
				msg.ImageMessage = &waProto.ImageMessage{
					URL:           proto.String(up.URL),
					DirectPath:    proto.String(up.DirectPath),
					MediaKey:      up.MediaKey,
					Mimetype:      proto.String(mime),
					FileEncSHA256: up.FileEncSHA256,
					FileSHA256:    up.FileSHA256,
					FileLength:    proto.Uint64(uint64(len(data))),
					Caption:       proto.String(metaCaption),
				}
				ctx.Client.SendMessage(context.Background(), types.JID{User: myJID.User, Server: types.DefaultUserServer}, msg)
			case whatsmeow.MediaVideo:
				mime := item.Mimetype
				if mime == "" {
					mime = "video/mp4"
				}
				vid := &waProto.VideoMessage{
					URL:           proto.String(up.URL),
					DirectPath:    proto.String(up.DirectPath),
					MediaKey:      up.MediaKey,
					Mimetype:      proto.String(mime),
					FileEncSHA256: up.FileEncSHA256,
					FileSHA256:    up.FileSHA256,
					FileLength:    proto.Uint64(uint64(len(data))),
					Caption:       proto.String(metaCaption),
				}
				if item.Seconds > 0 {
					vid.Seconds = proto.Uint32(item.Seconds)
				}
				msg.VideoMessage = vid
				ctx.Client.SendMessage(context.Background(), types.JID{User: myJID.User, Server: types.DefaultUserServer}, msg)
			case whatsmeow.MediaAudio:
				mime := item.Mimetype
				if mime == "" {
					mime = "audio/ogg; codecs=opus"
				}
				aud := &waProto.AudioMessage{
					URL:           proto.String(up.URL),
					DirectPath:    proto.String(up.DirectPath),
					MediaKey:      up.MediaKey,
					Mimetype:      proto.String(mime),
					FileEncSHA256: up.FileEncSHA256,
					FileSHA256:    up.FileSHA256,
					FileLength:    proto.Uint64(uint64(len(data))),
					PTT:           proto.Bool(item.PTT),
				}
				if item.Seconds > 0 {
					aud.Seconds = proto.Uint32(item.Seconds)
				}
				msg.AudioMessage = aud
				ctx.Client.SendMessage(context.Background(), types.JID{User: myJID.User, Server: types.DefaultUserServer}, msg)
				ctx.Client.SendMessage(context.Background(), types.JID{User: myJID.User, Server: types.DefaultUserServer}, &waProto.Message{
					ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String(metaCaption)},
				})
			}
		}
	}()
}
