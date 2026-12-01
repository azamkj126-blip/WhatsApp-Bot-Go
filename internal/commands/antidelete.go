package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

const (
	antiDeleteConfigFile = "antidelete_chats.json"
	maxAntiDeleteCache   = 300
)

type cachedDeletedMsg struct {
	ID         string
	ChatID     string
	SenderJID  string
	SenderUser string
	SenderName string
	Text       string
	MediaKind  string // "", "image", "video", "audio", "sticker", "document"
	MediaFile  string
	Mimetype   string
	FileName   string
	PTT        bool
	Seconds    uint32
	Timestamp  time.Time
}

var (
	adMu      sync.Mutex
	adConfig  = make(map[string]string) // chatID -> "chat" | "private"
	adByID    = make(map[string]cachedDeletedMsg)
	adOrder   []string
	adLoaded  bool
)

func loadAntiDeleteConfigLocked() {
	if adLoaded {
		return
	}
	adLoaded = true
	data, err := os.ReadFile(antiDeleteConfigFile)
	if err == nil {
		_ = json.Unmarshal(data, &adConfig)
	}
}

func saveAntiDeleteConfigLocked() {
	data, err := json.MarshalIndent(adConfig, "", "  ")
	if err == nil {
		_ = os.WriteFile(antiDeleteConfigFile, data, 0644)
	}
}

func getAntiDeleteMode(chatID string) string {
	adMu.Lock()
	defer adMu.Unlock()
	loadAntiDeleteConfigLocked()
	return adConfig[chatID]
}

// CacheMessageForAntiDelete records recent messages (and small media up to 10MB) so deleted messages can be recovered.
func CacheMessageForAntiDelete(client *whatsmeow.Client, v *events.Message, uMsg *waProto.Message, text string) {
	if client == nil || v == nil || uMsg == nil || v.Message.GetProtocolMessage() != nil {
		return
	}
	if v.Info.ID == "" {
		return
	}

	senderName := strings.TrimSpace(v.Info.PushName)
	if senderName == "" {
		senderName = v.Info.Sender.User
	}

	entry := cachedDeletedMsg{
		ID:         v.Info.ID,
		ChatID:     v.Info.Chat.String(),
		SenderJID:  v.Info.Sender.ToNonAD().String(),
		SenderUser: v.Info.Sender.User,
		SenderName: senderName,
		Text:       strings.TrimSpace(text),
		Timestamp:  time.Now(),
	}

	// Only download media proactively if Anti-Delete is enabled for this chat (saves bandwidth/RAM otherwise)
	mode := getAntiDeleteMode(entry.ChatID)
	if mode != "" {
		var dl whatsmeow.DownloadableMessage
		switch {
		case uMsg.GetImageMessage() != nil:
			img := uMsg.GetImageMessage()
			dl = img
			entry.MediaKind = "image"
			entry.Mimetype = img.GetMimetype()
		case uMsg.GetVideoMessage() != nil:
			vid := uMsg.GetVideoMessage()
			dl = vid
			entry.MediaKind = "video"
			entry.Mimetype = vid.GetMimetype()
			entry.Seconds = vid.GetSeconds()
		case uMsg.GetAudioMessage() != nil:
			aud := uMsg.GetAudioMessage()
			dl = aud
			entry.MediaKind = "audio"
			entry.Mimetype = aud.GetMimetype()
			entry.PTT = aud.GetPTT()
			entry.Seconds = aud.GetSeconds()
		case uMsg.GetStickerMessage() != nil:
			st := uMsg.GetStickerMessage()
			dl = st
			entry.MediaKind = "sticker"
			entry.Mimetype = "image/webp"
		case uMsg.GetDocumentMessage() != nil:
			doc := uMsg.GetDocumentMessage()
			dl = doc
			entry.MediaKind = "document"
			entry.Mimetype = doc.GetMimetype()
			entry.FileName = doc.GetFileName()
		}

		if dl != nil {
			go func(e cachedDeletedMsg, media whatsmeow.DownloadableMessage) {
				if data, err := client.Download(context.Background(), media); err == nil && len(data) > 0 && len(data) <= 10*1024*1024 {
					p := filepath.Join(os.TempDir(), fmt.Sprintf("ad_%d_%s.bin", time.Now().UnixNano(), e.ID))
					if wErr := os.WriteFile(p, data, 0600); wErr == nil {
						e.MediaFile = p
					}
				}
				storeAntiDeleteEntry(e)
			}(entry, dl)
			return
		}
	}

	if entry.Text != "" {
		storeAntiDeleteEntry(entry)
	}
}

func storeAntiDeleteEntry(entry cachedDeletedMsg) {
	adMu.Lock()
	defer adMu.Unlock()
	adByID[entry.ID] = entry
	adOrder = append(adOrder, entry.ID)
	for len(adOrder) > maxAntiDeleteCache {
		oldID := adOrder[0]
		adOrder = adOrder[1:]
		if old, ok := adByID[oldID]; ok {
			if old.MediaFile != "" {
				_ = os.Remove(old.MediaFile)
			}
			delete(adByID, oldID)
		}
	}
}

// HandleRevokeEvent restores a deleted message when Anti-Delete is enabled for the chat.
func HandleRevokeEvent(client *whatsmeow.Client, v *events.Message) {
	if client == nil || v == nil || v.Message == nil {
		return
	}
	protoMsg := v.Message.GetProtocolMessage()
	if protoMsg == nil || protoMsg.GetType() != waProto.ProtocolMessage_REVOKE || protoMsg.GetKey() == nil {
		return
	}
	// Ignore deletions initiated by the bot itself (e.g. .حذف)
	if v.Info.IsFromMe {
		return
	}

	chatStr := v.Info.Chat.String()
	mode := getAntiDeleteMode(chatStr)
	if mode == "" {
		return
	}

	targetID := protoMsg.GetKey().GetID()
	adMu.Lock()
	entry, ok := adByID[targetID]
	adMu.Unlock()
	if !ok {
		return
	}

	destChat := v.Info.Chat
	if mode == "private" && client.Store != nil && client.Store.ID != nil {
		my := client.Store.ID.ToNonAD()
		destChat = types.JID{User: my.User, Server: types.DefaultUserServer}
	}

	header := fmt.Sprintf("🗑️ *رسالة محذوفة*\n👤 *المرسل:* %s (%s)", entry.SenderName, entry.SenderUser)
	if mode == "private" && strings.HasSuffix(chatStr, "@g.us") {
		if gInfo, err := client.GetGroupInfo(context.Background(), v.Info.Chat); err == nil && gInfo != nil && gInfo.Name != "" {
			header += "\n📍 *القروب:* " + gInfo.Name
		}
	}

	go func() {
		if entry.MediaFile != "" {
			data, err := os.ReadFile(entry.MediaFile)
			if err == nil && len(data) > 0 {
				var mType whatsmeow.MediaType
				switch entry.MediaKind {
				case "image", "sticker":
					mType = whatsmeow.MediaImage
				case "video":
					mType = whatsmeow.MediaVideo
				case "audio":
					mType = whatsmeow.MediaAudio
				default:
					mType = whatsmeow.MediaDocument
				}
				if up, uErr := client.Upload(context.Background(), data, mType); uErr == nil {
					caption := header
					if entry.Text != "" {
						caption += "\n\n" + entry.Text
					}
					out := &waProto.Message{}
					switch entry.MediaKind {
					case "image":
						out.ImageMessage = &waProto.ImageMessage{
							URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath), MediaKey: up.MediaKey,
							Mimetype: proto.String(entry.Mimetype), FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
							FileLength: proto.Uint64(uint64(len(data))), Caption: proto.String(caption),
						}
						client.SendMessage(context.Background(), destChat, out)
						return
					case "video":
						vid := &waProto.VideoMessage{
							URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath), MediaKey: up.MediaKey,
							Mimetype: proto.String(entry.Mimetype), FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
							FileLength: proto.Uint64(uint64(len(data))), Caption: proto.String(caption),
						}
						if entry.Seconds > 0 {
							vid.Seconds = proto.Uint32(entry.Seconds)
						}
						out.VideoMessage = vid
						client.SendMessage(context.Background(), destChat, out)
						return
					case "audio":
						aud := &waProto.AudioMessage{
							URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath), MediaKey: up.MediaKey,
							Mimetype: proto.String(entry.Mimetype), FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
							FileLength: proto.Uint64(uint64(len(data))), PTT: proto.Bool(entry.PTT),
						}
						if entry.Seconds > 0 {
							aud.Seconds = proto.Uint32(entry.Seconds)
						}
						out.AudioMessage = aud
						client.SendMessage(context.Background(), destChat, out)
						client.SendMessage(context.Background(), destChat, &waProto.Message{
							ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String(header)},
						})
						return
					case "sticker":
						out.StickerMessage = &waProto.StickerMessage{
							URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath), MediaKey: up.MediaKey,
							Mimetype: proto.String("image/webp"), FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
							FileLength: proto.Uint64(uint64(len(data))),
						}
						client.SendMessage(context.Background(), destChat, out)
						client.SendMessage(context.Background(), destChat, &waProto.Message{
							ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String(header)},
						})
						return
					case "document":
						out.DocumentMessage = &waProto.DocumentMessage{
							URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath), MediaKey: up.MediaKey,
							Mimetype: proto.String(entry.Mimetype), FileName: proto.String(entry.FileName), Title: proto.String(entry.FileName),
							FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
							FileLength: proto.Uint64(uint64(len(data))), Caption: proto.String(caption),
						}
						client.SendMessage(context.Background(), destChat, out)
						return
					}
				}
			}
		}

		if entry.Text != "" {
			client.SendMessage(context.Background(), destChat, &waProto.Message{
				ExtendedTextMessage: &waProto.ExtendedTextMessage{
					Text: proto.String(header + "\n\n💬 *النص:*\n" + entry.Text),
				},
			})
		}
	}()
}

// HandleAntiDeleteCommand toggles or configures Anti-Delete (.كشف المحذوف / .محذوف) for the current chat.
func HandleAntiDeleteCommand(ctx *BotContext) {
	if !isAllowedUser(ctx) {
		return
	}
	chatStr := ctx.ChatID.String()
	fields := strings.Fields(strings.ToLower(ctx.Text))
	arg := ""
	if len(fields) > 0 && fields[0] == ".كشف" && len(fields) >= 3 {
		arg = fields[2]
	} else if len(fields) >= 2 && fields[0] == ".محذوف" {
		arg = fields[1]
	}

	adMu.Lock()
	loadAntiDeleteConfigLocked()
	cur := adConfig[chatStr]
	var reply string

	switch arg {
	case "خاص", "private":
		adConfig[chatStr] = "private"
		reply = "تم تفعيل كشف المحذوف لهذا الشات (الإرسال لخاصك فقط)."
	case "قروب", "شات", "chat":
		adConfig[chatStr] = "chat"
		reply = "تم تفعيل كشف المحذوف لهذا الشات (الإرسال في نفس الشات)."
	case "تعطيل", "ايقاف", "إيقاف", "off":
		delete(adConfig, chatStr)
		reply = "تم إيقاف كشف المحذوف لهذا الشات."
	default:
		if cur == "" {
			adConfig[chatStr] = "chat"
			reply = "تم تفعيل كشف المحذوف لهذا الشات.\n(يمكنك اختيار `.محذوف خاص` لإرسال المحذوفات لخاصك، أو `.محذوف إيقاف` لإلغائه)"
		} else {
			delete(adConfig, chatStr)
			reply = "تم إيقاف كشف المحذوف لهذا الشات."
		}
	}
	saveAntiDeleteConfigLocked()
	adMu.Unlock()

	sendMessage(ctx, reply)
}
