package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

var (
	lyricsHTTP   = &http.Client{Timeout: 15 * time.Second}
	reLrcTimeTag = regexp.MustCompile(`\[\d{1,2}:\d{2}(?:\.\d{1,3})?\]\s*`)
)

type lrcLibEntry struct {
	TrackName    string  `json:"trackName"`
	ArtistName   string  `json:"artistName"`
	AlbumName    string  `json:"albumName"`
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	PlainLyrics  string  `json:"plainLyrics"`
	SyncedLyrics string  `json:"syncedLyrics"`
}

func stripSyncedTimestamps(synced string) string {
	cleaned := reLrcTimeTag.ReplaceAllString(synced, "")
	return strings.TrimSpace(cleaned)
}

func fetchLRCLibLyrics(query string) (*lrcLibEntry, string, error) {
	u := "https://lrclib.net/api/search?q=" + url.QueryEscape(query)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "WhatsAppBot-Lyrics/1.0")

	resp, err := lyricsHTTP.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	var list []lrcLibEntry
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || len(list) == 0 {
		return nil, "", fmt.Errorf("not found")
	}

	for i := range list {
		if list[i].Instrumental {
			continue
		}
		if txt := strings.TrimSpace(list[i].PlainLyrics); txt != "" {
			return &list[i], txt, nil
		}
	}
	for i := range list {
		if txt := stripSyncedTimestamps(list[i].SyncedLyrics); txt != "" {
			return &list[i], txt, nil
		}
	}
	return nil, "", fmt.Errorf("no lyrics text")
}

func fetchITunesCover(query string) string {
	u := "https://itunes.apple.com/search?term=" + url.QueryEscape(query) + "&entity=song&limit=1"
	resp, err := lyricsHTTP.Get(u)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()

	var parsed struct {
		Results []struct {
			ArtworkUrl100 string `json:"artworkUrl100"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || len(parsed.Results) == 0 {
		return ""
	}
	art := parsed.Results[0].ArtworkUrl100
	if art != "" {
		art = strings.ReplaceAll(art, "100x100bb", "600x600bb")
	}
	return art
}

// HandleLyrics fetches full song lyrics from LRCLIB.net + HD cover art from iTunes (.ليركس).
func HandleLyrics(ctx *BotContext) {
	text := strings.TrimSpace(ctx.Text)
	arg := ""
	lower := strings.ToLower(text)
	for _, p := range []string{".ليركس", ".كلمات"} {
		if strings.HasPrefix(lower, p) {
			arg = strings.TrimSpace(text[len(p):])
			break
		}
	}

	translateAr := false
	for _, prefix := range []string{"مترجم ", "ترجمة ", "عربي "} {
		if strings.HasPrefix(arg, prefix) {
			translateAr = true
			arg = strings.TrimSpace(strings.TrimPrefix(arg, prefix))
			break
		}
	}

	if arg == "" {
		sendMessage(ctx, "اكتب اسم الأغنية بعد `.ليركس`\nمثال: `.ليركس Bohemian Rhapsody` أو `.ليركس مترجم shape of you`")
		return
	}

	go func() {
		var entry *lrcLibEntry
		var lyrics string
		var lErr error
		var coverURL string

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			entry, lyrics, lErr = fetchLRCLibLyrics(arg)
		}()
		go func() {
			defer wg.Done()
			coverURL = fetchITunesCover(arg)
		}()
		wg.Wait()

		if lErr != nil || entry == nil || lyrics == "" {
			sendMessage(ctx, fmt.Sprintf("ما لقيت كلمات للأغنية *%s*.", arg))
			return
		}

		if translateAr {
			if tr := translateSafe(lyrics, "ar"); tr != "" {
				lyrics = tr
			}
		}

		var header strings.Builder
		header.WriteString(fmt.Sprintf("🎵 *%s*\n", entry.TrackName))
		if entry.ArtistName != "" && !strings.EqualFold(entry.ArtistName, entry.TrackName) {
			header.WriteString(fmt.Sprintf("🎤 *الفنان:* %s\n", entry.ArtistName))
		}
		if entry.AlbumName != "" && !strings.EqualFold(entry.AlbumName, entry.TrackName) {
			header.WriteString(fmt.Sprintf("💿 *الألبوم:* %s\n", entry.AlbumName))
		}
		headerStr := strings.TrimSpace(header.String())

		// Send HD cover image if found
		if coverURL != "" {
			if cResp, err := lyricsHTTP.Get(coverURL); err == nil {
				imgBytes, rErr := io.ReadAll(io.LimitReader(cResp.Body, 5*1024*1024))
				cResp.Body.Close()
				if rErr == nil && len(imgBytes) > 0 && cResp.StatusCode == 200 {
					if up, uErr := ctx.Client.Upload(context.Background(), imgBytes, whatsmeow.MediaImage); uErr == nil {
						caption := headerStr
						if len([]rune(headerStr+"\n\n"+lyrics)) <= 950 {
							caption = headerStr + "\n\n" + lyrics
						}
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
							if caption != headerStr {
								return
							}
							sendMessage(ctx, lyrics)
							return
						}
					}
				}
			}
		}

		sendMessage(ctx, headerStr+"\n\n"+lyrics)
	}()
}
