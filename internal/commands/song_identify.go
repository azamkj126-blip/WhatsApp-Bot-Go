package commands

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/alexgorbatchev/goshazam"
	"github.com/alexgorbatchev/goshazam/pkg/audio"
	"github.com/alexgorbatchev/goshazam/pkg/models"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

func extractAudioSegmentWAV(media []byte, startSec int, durSec int) ([]byte, error) {
	ff := ffmpegBin()
	args := []string{
		"-hide_banner", "-loglevel", "error",
	}
	if startSec > 0 {
		args = append(args, "-ss", fmt.Sprintf("%d", startSec))
	}
	args = append(args,
		"-i", "pipe:0",
		"-t", fmt.Sprintf("%d", durSec),
		"-vn", "-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le",
		"-f", "wav", "pipe:1",
	)
	cmd := exec.Command(ff, args...)
	cmd.Stdin = bytes.NewReader(media)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.Len() < 1000 {
		return nil, fmt.Errorf("failed audio extraction: %v", err)
	}
	return out.Bytes(), nil
}

func recognizeSongBytes(ctx context.Context, rawMedia []byte) (*models.ResponseTrack, error) {
	client := goshazam.New(
		goshazam.WithLanguage("en"),
		goshazam.WithEndpointCountry("US"),
		goshazam.WithTimeout(20*time.Second),
	)

	// Try 0-12s first, then 12-24s if intro had silence/dialogue
	for _, offset := range []int{0, 12} {
		wavBytes, err := extractAudioSegmentWAV(rawMedia, offset, 12)
		if err != nil {
			continue
		}
		seg, err := audio.DecodeWAVBytes(wavBytes)
		if err != nil || seg == nil {
			continue
		}
		res, err := client.RecognizeAudio(ctx, seg)
		if err == nil && res != nil && len(res.Matches) > 0 && res.Track != nil {
			return res, nil
		}
	}
	return nil, fmt.Errorf("no match")
}

func extractTrackMetadata(track *models.TrackInfo) (album, released string) {
	for _, sec := range track.Sections {
		if !strings.EqualFold(sec.Type, "SONG") {
			continue
		}
		for _, meta := range sec.Metadata {
			title := strings.ToLower(strings.TrimSpace(meta.Title))
			switch title {
			case "album":
				if album == "" {
					album = strings.TrimSpace(meta.Text)
				}
			case "released":
				if released == "" {
					released = strings.TrimSpace(meta.Text)
				}
			}
		}
	}
	return album, released
}

func formatSongResult(track *models.TrackInfo) (caption string, coverURL string) {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("*الأغنية:* %s\n", track.Title))
	if track.Subtitle != "" {
		sb.WriteString(fmt.Sprintf("*الفنان:* %s\n", track.Subtitle))
	}

	album, released := extractTrackMetadata(track)
	if album != "" {
		sb.WriteString(fmt.Sprintf("*الألبوم:* %s\n", album))
	}
	if genre := strings.TrimSpace(track.Genres["primary"]); genre != "" {
		sb.WriteString(fmt.Sprintf("*النوع:* %s\n", genre))
	}
	if released != "" {
		sb.WriteString(fmt.Sprintf("*سنة الإصدار:* %s\n", released))
	}

	var links []string
	if track.SpotifyURL != "" {
		links = append(links, "Spotify: "+track.SpotifyURL)
	}
	if track.AppleMusicURL != "" {
		links = append(links, "Apple Music: "+track.AppleMusicURL)
	}
	if track.YouTubeLink != "" {
		links = append(links, "YouTube: "+track.YouTubeLink)
	}
	if track.ShazamURL != "" {
		links = append(links, "Shazam: "+track.ShazamURL)
	} else if track.URL != "" {
		links = append(links, "Shazam: "+track.URL)
	}
	if len(links) > 0 {
		sb.WriteString("\n" + strings.Join(links, "\n"))
	}

	cover := track.PhotoURL
	if cover == "" {
		cover = track.Share.Image
	}
	if cover == "" {
		cover = track.Images["coverarthq"]
	}
	if cover == "" {
		cover = track.Images["coverart"]
	}
	return strings.TrimSpace(sb.String()), cover
}

// HandleIdentifySong identifies a song from an attached or replied audio/voice/video using Shazam fingerprinting.
func HandleIdentifySong(ctx *BotContext) {
	rawMedia, ok := extractQuotedAudioOrVideo(ctx)
	if !ok {
		// Also check AudioStickerMessage if user replied to a video/audio sticker
		uMsg := UnwrapMessage(ctx.Event.Message)
		if uMsg != nil && uMsg.GetExtendedTextMessage() != nil && uMsg.GetExtendedTextMessage().GetContextInfo() != nil {
			quoted := UnwrapMessage(uMsg.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage())
			if quoted != nil && quoted.GetStickerMessage() != nil {
				if data, err := ctx.Client.Download(context.Background(), quoted.GetStickerMessage()); err == nil && len(data) > 0 {
					rawMedia = data
					ok = true
				}
			}
		}
	}

	if !ok || len(rawMedia) == 0 {
		sendMessage(ctx, "أرسل مقطع صوتي أو فيديو مع `.اسم الاغنية` أو رد على بصمة/فيديو بـ `.اسم الاغنية`")
		return
	}

	go func() {
		res, err := recognizeSongBytes(context.Background(), rawMedia)
		if err != nil || res == nil || res.Track == nil {
			sendMessage(ctx, "ما قدرت أتعرف على الأغنية من هذا المقطع. تأكد إن الموسيقى واضحة لمدة لا تقل عن 5 ثوانٍ بدون ضوضاء عالية.")
			return
		}

		caption, coverURL := formatSongResult(res.Track)
		if coverURL != "" {
			if cResp, err := (&http.Client{Timeout: 10 * time.Second}).Get(coverURL); err == nil {
				imgBytes, rErr := io.ReadAll(io.LimitReader(cResp.Body, 5*1024*1024))
				cResp.Body.Close()
				if rErr == nil && len(imgBytes) > 0 {
					if up, uErr := ctx.Client.Upload(context.Background(), imgBytes, whatsmeow.MediaImage); uErr == nil {
						imgMsg := &waProto.ImageMessage{
							Caption:       proto.String(caption),
							URL:           proto.String(up.URL),
							DirectPath:    proto.String(up.DirectPath),
							MediaKey:      up.MediaKey,
							Mimetype:      proto.String("image/jpeg"),
							FileEncSHA256: up.FileEncSHA256,
							FileSHA256:    up.FileSHA256,
							FileLength:    proto.Uint64(uint64(len(imgBytes))),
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
