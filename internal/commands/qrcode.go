package commands

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	"github.com/makiuchi-d/gozxing"
	multiqr "github.com/makiuchi-d/gozxing/multi/qrcode"
	zxqr "github.com/makiuchi-d/gozxing/qrcode"
	qrcode "github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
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

func HandleDecodeQR(ctx *BotContext) {
	uMsg := UnwrapMessage(ctx.Event.Message)
	var mediaMsg whatsmeow.DownloadableMessage

	if uMsg != nil {
		if img := uMsg.GetImageMessage(); img != nil {
			mediaMsg = img
		} else if doc := uMsg.GetDocumentMessage(); doc != nil && strings.HasPrefix(doc.GetMimetype(), "image/") {
			mediaMsg = doc
		} else if ext := uMsg.GetExtendedTextMessage(); ext != nil && ext.GetContextInfo() != nil {
			quoted := UnwrapMessage(ext.GetContextInfo().GetQuotedMessage())
			if quoted != nil {
				if qImg := quoted.GetImageMessage(); qImg != nil {
					mediaMsg = qImg
				} else if qSticker := quoted.GetStickerMessage(); qSticker != nil {
					mediaMsg = qSticker
				} else if qDoc := quoted.GetDocumentMessage(); qDoc != nil && strings.HasPrefix(qDoc.GetMimetype(), "image/") {
					mediaMsg = qDoc
				}
			}
		}
	}

	if mediaMsg == nil {
		sendMessage(ctx, "أرسل صورة فيها QR Code مع `.فك qr` أو رد على صورة/ملصق بـ `.فك qr`")
		return
	}

	data, err := ctx.Client.Download(context.Background(), mediaMsg)
	if err != nil || len(data) == 0 {
		sendMessage(ctx, "فشل تحميل الصورة.")
		return
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		sendMessage(ctx, "تعذر قراءة صيغة الصورة.")
		return
	}

	results := decodeQRStrong(img)
	if len(results) == 0 {
		sendMessage(ctx, "ما لقيت أي QR Code واضح في الصورة.")
		return
	}

	if len(results) == 1 {
		sendMessage(ctx, results[0])
		return
	}

	var sb strings.Builder
	sb.WriteString("تم استخراج رموز QR التالية:\n\n")
	for i, res := range results {
		sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, res))
	}
	sendMessage(ctx, strings.TrimSpace(sb.String()))
}

func tryDecodeWithZXing(img image.Image) []string {
	hints := map[gozxing.DecodeHintType]interface{}{
		gozxing.DecodeHintType_TRY_HARDER:    true,
		gozxing.DecodeHintType_ALSO_INVERTED: true,
	}
	src := gozxing.NewLuminanceSourceFromImage(img)

	multiReader := multiqr.NewQRCodeMultiReader()
	singleReader := zxqr.NewQRCodeReader()

	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}

	binarizers := []gozxing.Binarizer{
		gozxing.NewHybridBinarizer(src),
		gozxing.NewGlobalHistgramBinarizer(src),
	}
	for _, bin := range binarizers {
		bmp, err := gozxing.NewBinaryBitmap(bin)
		if err != nil {
			continue
		}
		if resList, err := multiReader.DecodeMultiple(bmp, hints); err == nil {
			for _, r := range resList {
				if r != nil {
					add(r.GetText())
				}
			}
		}
		if len(out) == 0 {
			if r, err := singleReader.Decode(bmp, hints); err == nil && r != nil {
				add(r.GetText())
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return out
}

func scaleImage(src image.Image, newW, newH int, interp xdraw.Interpolator) image.Image {
	if newW <= 0 || newH <= 0 {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	interp.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	return dst
}

func cropImage(src image.Image, rect image.Rectangle) image.Image {
	b := src.Bounds()
	r := rect.Intersect(b)
	if r.Empty() {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	xdraw.Copy(dst, image.Point{}, src, r, xdraw.Src, nil)
	return dst
}

func binarizeGray(src image.Image, threshold uint8) *image.Gray {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	gray := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			lum := uint8((299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000)
			if lum >= threshold {
				gray.Pix[y*gray.Stride+x] = 255
			} else {
				gray.Pix[y*gray.Stride+x] = 0
			}
		}
	}
	return gray
}

func decodeQRStrong(img image.Image) []string {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil
	}

	// Pass 1: Original image
	if res := tryDecodeWithZXing(img); len(res) > 0 {
		return res
	}

	// Pass 2: Upscale whole image (catches small QR codes cleanly)
	for _, factor := range []int{2, 3} {
		if w*factor <= 3600 && h*factor <= 3600 {
			if res := tryDecodeWithZXing(scaleImage(img, w*factor, h*factor, xdraw.NearestNeighbor)); len(res) > 0 {
				return res
			}
			if res := tryDecodeWithZXing(scaleImage(img, w*factor, h*factor, xdraw.BiLinear)); len(res) > 0 {
				return res
			}
		}
	}

	// Pass 3: High-contrast thresholds on original and 2x image (handles low-contrast / colored QR)
	for _, th := range []uint8{115, 145, 175} {
		if res := tryDecodeWithZXing(binarizeGray(img, th)); len(res) > 0 {
			return res
		}
		if w*2 <= 3200 && h*2 <= 3200 {
			up2 := scaleImage(img, w*2, h*2, xdraw.BiLinear)
			if res := tryDecodeWithZXing(binarizeGray(up2, th)); len(res) > 0 {
				return res
			}
		}
	}

	// Pass 4: Overlapping tiles (center + 2x2 quadrants + 3x3 fine grid) upscaled 3x
	// Crucial when a tiny QR code sits in the corner of a big screenshot or poster
	var regions []image.Rectangle
	// Center 50% crop
	regions = append(regions, image.Rect(b.Min.X+w/4, b.Min.Y+h/4, b.Min.X+3*w/4, b.Min.Y+3*h/4))
	// 2x2 overlapping quadrants (55% each)
	qw, qh := (w*55)/100, (h*55)/100
	for _, ox := range []int{0, w - qw} {
		for _, oy := range []int{0, h - qh} {
			regions = append(regions, image.Rect(b.Min.X+ox, b.Min.Y+oy, b.Min.X+ox+qw, b.Min.Y+oy+qh))
		}
	}
	// 3x3 overlapping tiles (40% each)
	tw, th := (w*40)/100, (h*40)/100
	if tw > 20 && th > 20 {
		xs := []int{0, (w - tw) / 2, w - tw}
		ys := []int{0, (h - th) / 2, h - th}
		for _, ox := range xs {
			for _, oy := range ys {
				regions = append(regions, image.Rect(b.Min.X+ox, b.Min.Y+oy, b.Min.X+ox+tw, b.Min.Y+oy+th))
			}
		}
	}

	for _, r := range regions {
		crop := cropImage(img, r)
		cw, ch := crop.Bounds().Dx(), crop.Bounds().Dy()
		if cw < 10 || ch < 10 {
			continue
		}
		if res := tryDecodeWithZXing(crop); len(res) > 0 {
			return res
		}
		upScale := 3
		if cw*upScale > 1800 {
			upScale = 2
		}
		if up := scaleImage(crop, cw*upScale, ch*upScale, xdraw.BiLinear); up != nil {
			if res := tryDecodeWithZXing(up); len(res) > 0 {
				return res
			}
			if res := tryDecodeWithZXing(binarizeGray(up, 135)); len(res) > 0 {
				return res
			}
		}
	}

	return nil
}
