package telegram

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Client is a lightweight, zero-dependency Telegram Bot API client.
type Client struct {
	Token string
	HTTP  *http.Client
}

// NewClient initializes a Telegram Bot API client.
func NewClient(token string) *Client {
	return &Client{
		Token: strings.TrimSpace(token),
		HTTP:  &http.Client{Timeout: 65 * time.Second},
	}
}

type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message"`
	CallbackQuery *CallbackQuery `json:"callback_query"`
	InlineQuery   *InlineQuery   `json:"inline_query"`
}

type User struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type Chat struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
}

type PhotoSize struct {
	FileID string `json:"file_id"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type MediaFile struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`
}

type Message struct {
	MessageID      int64       `json:"message_id"`
	From           *User       `json:"from"`
	Chat           Chat        `json:"chat"`
	Text           string      `json:"text"`
	Caption        string      `json:"caption"`
	ReplyToMessage *Message    `json:"reply_to_message"`
	Photo          []PhotoSize `json:"photo"`
	Voice          *MediaFile  `json:"voice"`
	Audio          *MediaFile  `json:"audio"`
	Video          *MediaFile  `json:"video"`
	Document       *MediaFile  `json:"document"`
	Sticker        *MediaFile  `json:"sticker"`
}

type CallbackQuery struct {
	ID              string   `json:"id"`
	From            User     `json:"from"`
	Message         *Message `json:"message"`
	InlineMessageID string   `json:"inline_message_id"`
	Data            string   `json:"data"`
}

type InlineQuery struct {
	ID    string `json:"id"`
	From  User   `json:"from"`
	Query string `json:"query"`
}

type InlineKeyboardButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
}

type InlineKeyboardMarkup struct {
	InlineKeyboard [][]InlineKeyboardButton `json:"inline_keyboard"`
}

type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

type apiResponse struct {
	OK          bool            `json:"ok"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
}

func (c *Client) apiURL(method string) string {
	return fmt.Sprintf("https://api.telegram.org/bot%s/%s", c.Token, method)
}

func (c *Client) postJSON(method string, payload interface{}) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest("POST", c.apiURL(method), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	var out apiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("telegram decode: %w", err)
	}
	if !out.OK {
		return nil, fmt.Errorf("telegram %s: %s", method, out.Description)
	}
	return out.Result, nil
}

func (c *Client) postMultipart(method string, fields map[string]string, fileField, filename string, fileBytes []byte) error {
	_, err := c.postMultipartWithID(method, fields, fileField, filename, fileBytes)
	return err
}

func (c *Client) postMultipartWithID(method string, fields map[string]string, fileField, filename string, fileBytes []byte) (int64, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if v != "" {
			_ = w.WriteField(k, v)
		}
	}
	if fileField != "" && len(fileBytes) > 0 {
		part, err := w.CreateFormFile(fileField, filename)
		if err != nil {
			return 0, err
		}
		if _, err := part.Write(fileBytes); err != nil {
			return 0, err
		}
	}
	_ = w.Close()

	req, err := http.NewRequest("POST", c.apiURL(method), &buf)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	var out struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Result      struct {
			MessageID int64 `json:"message_id"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, err
	}
	if !out.OK {
		return 0, fmt.Errorf("telegram %s: %s", method, out.Description)
	}
	return out.Result.MessageID, nil
}

func (c *Client) GetUpdates(offset int64, timeoutSec int) ([]Update, error) {
	u := fmt.Sprintf("%s?offset=%d&timeout=%d", c.apiURL("getUpdates"), offset, timeoutSec)
	resp, err := c.HTTP.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	var out apiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if !out.OK {
		return nil, fmt.Errorf("getUpdates: %s", out.Description)
	}
	var updates []Update
	if err := json.Unmarshal(out.Result, &updates); err != nil {
		return nil, err
	}
	return updates, nil
}

func (c *Client) SetMyCommands(cmds []BotCommand) error {
	_, err := c.postJSON("setMyCommands", map[string]interface{}{"commands": cmds})
	return err
}

func (c *Client) GetMeUsername() (string, error) {
	res, err := c.postJSON("getMe", map[string]interface{}{})
	if err != nil {
		return "", err
	}
	var u User
	if err := json.Unmarshal(res, &u); err != nil {
		return "", err
	}
	return u.Username, nil
}

func (c *Client) postStickerMultipart(method string, fields map[string]string, fileField, filename string, fileBytes []byte) error {
	return c.postMultipart(method, fields, fileField, filename, fileBytes)
}

func (c *Client) CreateNewStickerSet(userID int64, name, title string, png512 []byte) error {
	stickerMeta, _ := json.Marshal(map[string]interface{}{
		"sticker":    "attach://sticker_file",
		"format":     "static",
		"emoji_list": []string{"⭐"},
	})
	fields := map[string]string{
		"user_id": strconv.FormatInt(userID, 10),
		"name":    name,
		"title":   title,
		"sticker": string(stickerMeta),
	}
	return c.postStickerMultipart("createNewStickerSet", fields, "sticker_file", "sticker.png", png512)
}

func (c *Client) AddStickerToSet(userID int64, name string, png512 []byte) error {
	stickerMeta, _ := json.Marshal(map[string]interface{}{
		"sticker":    "attach://sticker_file",
		"format":     "static",
		"emoji_list": []string{"⭐"},
	})
	fields := map[string]string{
		"user_id": strconv.FormatInt(userID, 10),
		"name":    name,
		"sticker": string(stickerMeta),
	}
	return c.postStickerMultipart("addStickerToSet", fields, "sticker_file", "sticker.png", png512)
}

func (c *Client) DeleteMessage(chatID, msgID int64) error {
	_, err := c.postJSON("deleteMessage", map[string]interface{}{"chat_id": chatID, "message_id": msgID})
	return err
}

func (c *Client) BanChatMember(chatID, userID int64) error {
	_, err := c.postJSON("banChatMember", map[string]interface{}{"chat_id": chatID, "user_id": userID})
	return err
}

func (c *Client) RestrictChatMemberSend(chatID, userID int64, canSend bool) error {
	_, err := c.postJSON("restrictChatMember", map[string]interface{}{
		"chat_id": chatID,
		"user_id": userID,
		"permissions": map[string]bool{
			"can_send_messages":         canSend,
			"can_send_audios":           canSend,
			"can_send_documents":        canSend,
			"can_send_photos":           canSend,
			"can_send_videos":           canSend,
			"can_send_other_messages":   canSend,
			"can_add_web_page_previews": canSend,
		},
	})
	return err
}

func (c *Client) ExportChatInviteLink(chatID int64) (string, error) {
	res, err := c.postJSON("exportChatInviteLink", map[string]interface{}{"chat_id": chatID})
	if err != nil {
		return "", err
	}
	var link string
	_ = json.Unmarshal(res, &link)
	return link, nil
}

func (c *Client) SendMessage(chatID, replyToID int64, text string, markup *InlineKeyboardMarkup) error {
	_, err := c.SendMessageWithID(chatID, replyToID, text, markup)
	return err
}

func (c *Client) SendMessageWithID(chatID, replyToID int64, text string, markup *InlineKeyboardMarkup) (int64, error) {
	payload := map[string]interface{}{
		"chat_id":                  chatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if replyToID > 0 {
		payload["reply_to_message_id"] = replyToID
	}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	res, err := c.postJSON("sendMessage", payload)
	if err != nil {
		return 0, err
	}
	var msg struct {
		MessageID int64 `json:"message_id"`
	}
	_ = json.Unmarshal(res, &msg)
	return msg.MessageID, nil
}

func (c *Client) EditMessageText(chatID, msgID int64, text string, markup *InlineKeyboardMarkup) error {
	payload := map[string]interface{}{
		"chat_id":                  chatID,
		"message_id":               msgID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	_, err := c.postJSON("editMessageText", payload)
	return err
}

func (c *Client) EditInlineMessageText(inlineMsgID, text string, markup *InlineKeyboardMarkup) error {
	payload := map[string]interface{}{
		"inline_message_id":        inlineMsgID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	_, err := c.postJSON("editMessageText", payload)
	return err
}

func (c *Client) EditMessageReplyMarkup(chatID, msgID int64, markup *InlineKeyboardMarkup) error {
	payload := map[string]interface{}{
		"chat_id":      chatID,
		"message_id":   msgID,
		"reply_markup": markup,
	}
	_, err := c.postJSON("editMessageReplyMarkup", payload)
	return err
}

func (c *Client) AnswerCallbackQuery(id, text string) {
	_, _ = c.postJSON("answerCallbackQuery", map[string]interface{}{
		"callback_query_id": id,
		"text":              text,
	})
}

func (c *Client) SendPhotoBytes(chatID, replyToID int64, filename string, data []byte, caption string) error {
	fields := map[string]string{
		"chat_id":    strconv.FormatInt(chatID, 10),
		"parse_mode": "HTML",
		"caption":    caption,
	}
	if replyToID > 0 {
		fields["reply_to_message_id"] = strconv.FormatInt(replyToID, 10)
	}
	return c.postMultipart("sendPhoto", fields, "photo", filename, data)
}

func (c *Client) SendPhotoURL(chatID, replyToID int64, photoURL, caption string) error {
	payload := map[string]interface{}{
		"chat_id":    chatID,
		"photo":      photoURL,
		"caption":    caption,
		"parse_mode": "HTML",
	}
	if replyToID > 0 {
		payload["reply_to_message_id"] = replyToID
	}
	_, err := c.postJSON("sendPhoto", payload)
	return err
}

func (c *Client) SendMediaGroupBytes(chatID, replyToID int64, images [][]byte, caption string) error {
	if len(images) == 0 {
		return fmt.Errorf("empty media group")
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	if replyToID > 0 {
		_ = w.WriteField("reply_to_message_id", strconv.FormatInt(replyToID, 10))
	}

	type inputMedia struct {
		Type      string `json:"type"`
		Media     string `json:"media"`
		Caption   string `json:"caption,omitempty"`
		ParseMode string `json:"parse_mode,omitempty"`
	}
	var mediaItems []inputMedia
	for i, imgBytes := range images {
		fieldName := fmt.Sprintf("file%d", i)
		part, err := w.CreateFormFile(fieldName, fmt.Sprintf("img_%d.jpg", i))
		if err != nil {
			return err
		}
		if _, err := part.Write(imgBytes); err != nil {
			return err
		}
		item := inputMedia{
			Type:  "photo",
			Media: "attach://" + fieldName,
		}
		if i == 0 && caption != "" {
			item.Caption = caption
			item.ParseMode = "HTML"
		}
		mediaItems = append(mediaItems, item)
	}
	mediaJSON, _ := json.Marshal(mediaItems)
	_ = w.WriteField("media", string(mediaJSON))
	_ = w.Close()

	req, err := http.NewRequest("POST", c.apiURL("sendMediaGroup"), &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	var out apiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if !out.OK {
		return fmt.Errorf("sendMediaGroup: %s", out.Description)
	}
	return nil
}

func (c *Client) SendVideoFile(chatID, replyToID int64, filePath, caption string) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}
	fields := map[string]string{
		"chat_id":            strconv.FormatInt(chatID, 10),
		"caption":            caption,
		"supports_streaming": "true",
	}
	if replyToID > 0 {
		fields["reply_to_message_id"] = strconv.FormatInt(replyToID, 10)
	}
	return c.postMultipart("sendVideo", fields, "video", filepath.Base(filePath), data)
}

func (c *Client) SendAnimationBytes(chatID, replyToID int64, filename string, data []byte, caption string) error {
	fields := map[string]string{
		"chat_id": strconv.FormatInt(chatID, 10),
		"caption": caption,
	}
	if replyToID > 0 {
		fields["reply_to_message_id"] = strconv.FormatInt(replyToID, 10)
	}
	return c.postMultipart("sendAnimation", fields, "animation", filename, data)
}

func (c *Client) SendAudioBytes(chatID, replyToID int64, filename string, data []byte, title string) error {
	fields := map[string]string{
		"chat_id": strconv.FormatInt(chatID, 10),
		"title":   title,
	}
	if replyToID > 0 {
		fields["reply_to_message_id"] = strconv.FormatInt(replyToID, 10)
	}
	return c.postMultipart("sendAudio", fields, "audio", filename, data)
}

func (c *Client) SendVoiceBytes(chatID, replyToID int64, filename string, data []byte) error {
	fields := map[string]string{
		"chat_id": strconv.FormatInt(chatID, 10),
	}
	if replyToID > 0 {
		fields["reply_to_message_id"] = strconv.FormatInt(replyToID, 10)
	}
	return c.postMultipart("sendVoice", fields, "voice", filename, data)
}

func (c *Client) SendDocumentBytes(chatID, replyToID int64, filename string, data []byte, caption string) error {
	return c.SendDocumentBytesWithMarkup(chatID, replyToID, filename, data, caption, nil)
}

func (c *Client) SendDocumentBytesWithMarkup(chatID, replyToID int64, filename string, data []byte, caption string, markup *InlineKeyboardMarkup) error {
	fields := map[string]string{
		"chat_id": strconv.FormatInt(chatID, 10),
		"caption": caption,
	}
	if replyToID > 0 {
		fields["reply_to_message_id"] = strconv.FormatInt(replyToID, 10)
	}
	if markup != nil {
		if b, err := json.Marshal(markup); err == nil {
			fields["reply_markup"] = string(b)
		}
	}
	return c.postMultipart("sendDocument", fields, "document", filename, data)
}

func (c *Client) SendPhotoBytesWithMarkup(chatID, replyToID int64, filename string, data []byte, caption string, markup *InlineKeyboardMarkup) error {
	_, err := c.SendPhotoBytesWithMarkupID(chatID, replyToID, filename, data, caption, markup)
	return err
}

func (c *Client) SendPhotoBytesWithMarkupID(chatID, replyToID int64, filename string, data []byte, caption string, markup *InlineKeyboardMarkup) (int64, error) {
	fields := map[string]string{
		"chat_id":    strconv.FormatInt(chatID, 10),
		"parse_mode": "HTML",
		"caption":    caption,
	}
	if replyToID > 0 {
		fields["reply_to_message_id"] = strconv.FormatInt(replyToID, 10)
	}
	if markup != nil {
		if b, err := json.Marshal(markup); err == nil {
			fields["reply_markup"] = string(b)
		}
	}
	return c.postMultipartWithID("sendPhoto", fields, "photo", filename, data)
}

// EditMessageMediaBytes replaces a photo message's image, caption, and inline keyboard in-place.
func (c *Client) EditMessageMediaBytes(chatID, msgID int64, filename string, data []byte, caption string, markup *InlineKeyboardMarkup) error {
	mediaObj := map[string]string{
		"type":       "photo",
		"media":      "attach://board",
		"caption":    caption,
		"parse_mode": "HTML",
	}
	mediaJSON, _ := json.Marshal(mediaObj)
	fields := map[string]string{
		"chat_id":    strconv.FormatInt(chatID, 10),
		"message_id": strconv.FormatInt(msgID, 10),
		"media":      string(mediaJSON),
	}
	if markup != nil {
		if b, err := json.Marshal(markup); err == nil {
			fields["reply_markup"] = string(b)
		}
	}
	return c.postMultipart("editMessageMedia", fields, "board", filename, data)
}

func (c *Client) SendStickerBytes(chatID, replyToID int64, data []byte) error {
	fields := map[string]string{
		"chat_id": strconv.FormatInt(chatID, 10),
	}
	if replyToID > 0 {
		fields["reply_to_message_id"] = strconv.FormatInt(replyToID, 10)
	}
	return c.postMultipart("sendSticker", fields, "sticker", "sticker.webp", data)
}

func (c *Client) AnswerInlineQuery(queryID string, results []map[string]interface{}) error {
	_, err := c.postJSON("answerInlineQuery", map[string]interface{}{
		"inline_query_id": queryID,
		"results":         results,
		"cache_time":      5,
		"is_personal":     true,
	})
	return err
}

// DownloadFile downloads a Telegram file by file_id.
func (c *Client) DownloadFile(fileID string) ([]byte, string, error) {
	res, err := c.postJSON("getFile", map[string]string{"file_id": fileID})
	if err != nil {
		return nil, "", err
	}
	var fi struct {
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal(res, &fi); err != nil || fi.FilePath == "" {
		return nil, "", fmt.Errorf("missing file_path")
	}
	dlURL := fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", url.PathEscape(c.Token), fi.FilePath)
	// Preserve unescaped colon in bot<token> path
	dlURL = fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", c.Token, fi.FilePath)
	resp, err := c.HTTP.Get(dlURL)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 25*1024*1024))
	return data, filepath.Base(fi.FilePath), err
}
