package commands

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

var karaokeSem = make(chan struct{}, 1)

// HandleKaraoke processes audio/video with lightweight ffmpeg phase/frequency separation:
// - vocalsOnly=false (.كاريوكي): attenuates center-panned vocals, keeping stereo instrumental.
// - vocalsOnly=true (.اكابيلا / .كلمات فقط): attenuates stereo sides and focuses vocal frequencies.
func HandleKaraoke(ctx *BotContext, vocalsOnly bool) {
	rawMedia, ok := extractQuotedAudioOrVideo(ctx)
	if !ok || len(rawMedia) == 0 {
		if vocalsOnly {
			sendMessage(ctx, "رد على أغنية أو فيديو بـ `.اكابيلا` أو `.كلمات فقط` لتقليل الموسيقى وإبراز الصوت.")
		} else {
			sendMessage(ctx, "رد على أغنية أو فيديو بـ `.كاريوكي` لإزالة صوت المغني وإبقاء اللحن.")
		}
		return
	}

	if len(rawMedia) > 35*1024*1024 {
		rawMedia = nil
		debug.FreeOSMemory()
		sendMessage(ctx, "حجم المقطع كبير جداً للمعالجة على السيرفر (الحد الأقصى 35MB).")
		return
	}

	ts := time.Now().UnixNano()
	inPath := filepath.Join(os.TempDir(), fmt.Sprintf("kar_in_%d.bin", ts))
	outPath := filepath.Join(os.TempDir(), fmt.Sprintf("kar_out_%d.mp3", ts))

	if err := os.WriteFile(inPath, rawMedia, 0600); err != nil {
		rawMedia = nil
		debug.FreeOSMemory()
		sendMessage(ctx, "فشل تجهيز الملف الصوتي.")
		return
	}
	rawMedia = nil
	debug.FreeOSMemory()

	go func() {
		defer os.Remove(inPath)
		defer os.Remove(outPath)
		defer debug.FreeOSMemory()

		karaokeSem <- struct{}{}
		ff := ffmpegBin()
		filter := "stereotools=mlev=0.015625"
		if vocalsOnly {
			filter = "stereotools=slev=0.015625,highpass=f=180,lowpass=f=3800"
		}
		cmd := exec.Command(ff,
			"-threads", "1",
			"-hide_banner", "-loglevel", "error",
			"-y", "-i", inPath,
			"-vn", "-sn", "-dn",
			"-af", filter,
			"-ac", "2", "-ar", "44100", "-b:a", "128k",
			outPath,
		)
		err := cmd.Run()
		<-karaokeSem

		if err != nil {
			sendMessage(ctx, "فشل فصل الصوت من هذا المقطع.")
			return
		}

		outBytes, rErr := os.ReadFile(outPath)
		if rErr != nil || len(outBytes) == 0 {
			sendMessage(ctx, "فشل قراءة الملف الناتج.")
			return
		}

		up, uErr := ctx.Client.Upload(context.Background(), outBytes, whatsmeow.MediaAudio)
		outBytes = nil
		debug.FreeOSMemory()
		if uErr != nil {
			sendMessage(ctx, "فشل رفع الملف للواتساب.")
			return
		}

		audMsg := &waProto.AudioMessage{
			URL:           proto.String(up.URL),
			DirectPath:    proto.String(up.DirectPath),
			MediaKey:      up.MediaKey,
			Mimetype:      proto.String("audio/mpeg"),
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(ctx.Event.Info.ID),
				Participant:   proto.String(ctx.Event.Info.Sender.String()),
				QuotedMessage: ctx.Event.Message,
			},
		}
		ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
			AudioMessage: audMsg,
		})
	}()
}
