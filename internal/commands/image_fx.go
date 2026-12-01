package commands

import (
	"bytes"
	"context"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"runtime/debug"
	"strconv"
	"strings"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"google.golang.org/protobuf/proto"
)

func fitImageMaxSide(src image.Image, maxSide int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxSide && h <= maxSide {
		return src
	}
	var nw, nh int
	if w >= h {
		nw = maxSide
		nh = int(math.Max(1, math.Round(float64(h)*float64(maxSide)/float64(w))))
	} else {
		nh = maxSide
		nw = int(math.Max(1, math.Round(float64(w)*float64(maxSide)/float64(h))))
	}
	return scaleImage(src, nw, nh, xdraw.CatmullRom)
}

// applyPixelArt transforms an image into crisp retro pixel art with quantized palette and nearest-neighbor scaling.
func applyPixelArt(src image.Image, gridCols int) image.Image {
	if gridCols < 16 {
		gridCols = 16
	} else if gridCols > 160 {
		gridCols = 160
	}

	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return src
	}

	var gw, gh int
	if w >= h {
		gw = gridCols
		gh = int(math.Max(1, math.Round(float64(h)*float64(gridCols)/float64(w))))
	} else {
		gh = gridCols
		gw = int(math.Max(1, math.Round(float64(w)*float64(gridCols)/float64(h))))
	}

	small := scaleImage(src, gw, gh, xdraw.BiLinear)
	quant := image.NewRGBA(image.Rect(0, 0, gw, gh))

	// Quantize to retro 6-levels-per-channel palette (~216 colors) with subtle vibrancy boost
	const step = 42.5
	for y := 0; y < gh; y++ {
		for x := 0; x < gw; x++ {
			r32, g32, b32, a32 := small.At(x, y).RGBA()
			r := float64(r32 >> 8)
			g := float64(g32 >> 8)
			bl := float64(b32 >> 8)

			// Gentle saturation boost around luminance
			avg := (r + g + bl) / 3.0
			r = clampByte(avg + (r-avg)*1.22)
			g = clampByte(avg + (g-avg)*1.22)
			bl = clampByte(avg + (bl-avg)*1.22)

			qr := uint8(math.Min(255, math.Round(r/step)*step))
			qg := uint8(math.Min(255, math.Round(g/step)*step))
			qb := uint8(math.Min(255, math.Round(bl/step)*step))
			quant.SetRGBA(x, y, color.RGBA{R: qr, G: qg, B: qb, A: uint8(a32 >> 8)})
		}
	}

	outW, outH := gw*10, gh*10
	if outW < 512 && outH < 512 {
		scale := 768.0 / math.Max(float64(gw), float64(gh))
		outW = int(math.Round(float64(gw) * scale))
		outH = int(math.Round(float64(gh) * scale))
	} else if outW > 1024 || outH > 1024 {
		scale := 960.0 / math.Max(float64(gw), float64(gh))
		outW = int(math.Round(float64(gw) * scale))
		outH = int(math.Round(float64(gh) * scale))
	}

	return scaleImage(quant, outW, outH, xdraw.NearestNeighbor)
}

func clampByte(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

// applyPencilSketch converts an image into a realistic charcoal/pencil sketch via Color Dodge blending.
func applyPencilSketch(src image.Image) image.Image {
	fitted := fitImageMaxSide(src, 1200)
	b := fitted.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return fitted
	}

	gray := make([]uint8, w*h)
	inv := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := fitted.At(b.Min.X+x, b.Min.Y+y).RGBA()
			lum := uint8((299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000)
			idx := y*w + x
			gray[idx] = lum
			inv[idx] = 255 - lum
		}
	}

	radius := int(math.Max(5, math.Min(16, float64(maxInt(w, h))/75.0)))
	blurred := separableBoxBlur(inv, w, h, radius)
	// Second pass approximates Gaussian blur for smooth shading
	blurred = separableBoxBlur(blurred, w, h, radius)

	out := image.NewGray(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		gVal := float64(gray[i])
		denom := 255.0 - float64(blurred[i])
		if denom < 1 {
			denom = 1
		}
		dodged := (gVal * 255.0) / denom
		if dodged > 255 {
			dodged = 255
		}
		// Darken strokes slightly for crisp pencil contrast on bright paper
		norm := math.Pow(dodged/255.0, 1.35) * 255.0
		out.Pix[i] = uint8(clampByte(norm))
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func separableBoxBlur(src []uint8, w, h, radius int) []uint8 {
	tmp := make([]uint8, w*h)
	dst := make([]uint8, w*h)
	win := 2*radius + 1

	// Horizontal pass with sliding sum
	for y := 0; y < h; y++ {
		row := y * w
		sum := 0
		for dx := -radius; dx <= radius; dx++ {
			x := dx
			if x < 0 {
				x = 0
			} else if x >= w {
				x = w - 1
			}
			sum += int(src[row+x])
		}
		for x := 0; x < w; x++ {
			tmp[row+x] = uint8(sum / win)
			rem := x - radius
			if rem < 0 {
				rem = 0
			}
			add := x + radius + 1
			if add >= w {
				add = w - 1
			}
			sum += int(src[row+add]) - int(src[row+rem])
		}
	}

	// Vertical pass with sliding sum
	for x := 0; x < w; x++ {
		sum := 0
		for dy := -radius; dy <= radius; dy++ {
			y := dy
			if y < 0 {
				y = 0
			} else if y >= h {
				y = h - 1
			}
			sum += int(tmp[y*w+x])
		}
		for y := 0; y < h; y++ {
			dst[y*w+x] = uint8(sum / win)
			rem := y - radius
			if rem < 0 {
				rem = 0
			}
			add := y + radius + 1
			if add >= h {
				add = h - 1
			}
			sum += int(tmp[add*w+x]) - int(tmp[rem*w+x])
		}
	}
	return dst
}

func sendProcessedImage(ctx *BotContext, outImg image.Image, usePNG bool) {
	defer debug.FreeOSMemory()

	var buf bytes.Buffer
	mime := "image/jpeg"
	if usePNG {
		mime = "image/png"
		if err := png.Encode(&buf, outImg); err != nil {
			sendMessage(ctx, "فشل حفظ الصورة المعالجة.")
			return
		}
	} else {
		if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: 92}); err != nil {
			sendMessage(ctx, "فشل حفظ الصورة المعالجة.")
			return
		}
	}

	imgBytes := buf.Bytes()
	up, err := ctx.Client.Upload(context.Background(), imgBytes, whatsmeow.MediaImage)
	if err != nil {
		sendMessage(ctx, "فشل رفع الصورة للواتساب.")
		return
	}

	ctx.Client.SendMessage(context.Background(), ctx.ChatID, &waProto.Message{
		ImageMessage: &waProto.ImageMessage{
			URL:           proto.String(up.URL),
			DirectPath:    proto.String(up.DirectPath),
			MediaKey:      up.MediaKey,
			Mimetype:      proto.String(mime),
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(imgBytes))),
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(ctx.Event.Info.ID),
				Participant:   proto.String(ctx.Event.Info.Sender.String()),
				QuotedMessage: ctx.Event.Message,
			},
		},
	})
}

// HandlePixelArt converts an attached/replied image or sticker into crisp retro pixel art (.بيكسل ارت).
func HandlePixelArt(ctx *BotContext) {
	imgData, _ := extractTargetMediaForIdentify(ctx, false)
	if len(imgData) == 0 {
		sendMessage(ctx, "أرسل صورة مع `.بيكسل ارت` أو رد على صورة/ملصق بـ `.بيكسل ارت`")
		return
	}

	gridCols := 72
	fields := strings.Fields(ctx.Text)
	if len(fields) >= 2 {
		if n, err := strconv.Atoi(fields[len(fields)-1]); err == nil && n >= 16 && n <= 160 {
			gridCols = n
		}
	}

	go func() {
		defer debug.FreeOSMemory()
		src, _, err := image.Decode(bytes.NewReader(imgData))
		imgData = nil
		if err != nil {
			sendMessage(ctx, "تعذر قراءة صيغة الصورة.")
			return
		}
		out := applyPixelArt(src, gridCols)
		src = nil
		sendProcessedImage(ctx, out, true)
	}()
}

// HandlePencilSketch converts an attached/replied image or sticker into a pencil sketch (.سكيتش).
func HandlePencilSketch(ctx *BotContext) {
	imgData, _ := extractTargetMediaForIdentify(ctx, false)
	if len(imgData) == 0 {
		sendMessage(ctx, "أرسل صورة مع `.سكيتش` أو رد على صورة/ملصق بـ `.سكيتش`")
		return
	}

	go func() {
		defer debug.FreeOSMemory()
		src, _, err := image.Decode(bytes.NewReader(imgData))
		imgData = nil
		if err != nil {
			sendMessage(ctx, "تعذر قراءة صيغة الصورة.")
			return
		}
		out := applyPencilSketch(src)
		src = nil
		sendProcessedImage(ctx, out, false)
	}()
}
