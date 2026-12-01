package commands

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	_ "image/png"
	"testing"

	qrcode "github.com/skip2/go-qrcode"
)

func TestDecodeQRStrong_TinyCornerQR(t *testing.T) {
	expected := "https://example.com/tiny-qr-test"
	pngBytes, err := qrcode.Encode(expected, qrcode.Medium, 58)
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}
	qrImg, _, err := image.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("decode png failed: %v", err)
	}

	// Place the tiny 58x58 QR code in the bottom-right corner of a 1200x1200 image
	canvas := image.NewRGBA(image.Rect(0, 0, 1200, 1200))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{color.RGBA{235, 235, 235, 255}}, image.Point{}, draw.Src)
	targetRect := image.Rect(1110, 1110, 1110+58, 1110+58)
	draw.Draw(canvas, targetRect, qrImg, image.Point{}, draw.Over)

	results := decodeQRStrong(canvas)
	if len(results) == 0 || results[0] != expected {
		t.Fatalf("expected %q, got %v", expected, results)
	}
}
