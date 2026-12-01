package stickers

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func createExif(pack, author string) []byte {
	packBytes, _ := json.Marshal(pack)
	authorBytes, _ := json.Marshal(author)

	jsonStr := fmt.Sprintf(`{"sticker-pack-id":"com.snowcorp.stickerly.android.stickercontentprovider b5e7275f-f1de-4137-961f-57becfad34f2","sticker-pack-name":%s,"sticker-pack-publisher":%s,"emojis":["🤖"]}`, string(packBytes), string(authorBytes))

	exifData := []byte{
		0x49, 0x49, 0x2A, 0x00, 0x08, 0x00, 0x00, 0x00, 0x01, 0x00, 0x41, 0x57,
		0x07, 0x00, 0x00, 0x00, 0x00, 0x00, 0x16, 0x00, 0x00, 0x00,
	}

	length := len(jsonStr)
	exifData[14] = byte(length & 0xFF)
	exifData[15] = byte((length >> 8) & 0xFF)
	exifData[16] = byte((length >> 16) & 0xFF)
	exifData[17] = byte((length >> 24) & 0xFF)

	return append(exifData, []byte(jsonStr)...)
}

func GenerateSticker(inputData []byte, isVideo bool, pack string, author string) ([]byte, error) {
	// Check if input is already a WEBP
	isWebp := false
	if len(inputData) > 12 && string(inputData[0:4]) == "RIFF" && string(inputData[8:12]) == "WEBP" {
		isWebp = true
	}

	tmpDir := os.TempDir()
	timestamp := time.Now().UnixNano()

	inputExt := ".jpg"
	if isVideo {
		inputExt = ".mp4"
	}
	if isWebp {
		inputExt = ".webp"
	}

	inputPath := filepath.Join(tmpDir, fmt.Sprintf("in_%d%s", timestamp, inputExt))
	outputPath := filepath.Join(tmpDir, fmt.Sprintf("out_%d.webp", timestamp))
	exifPath := filepath.Join(tmpDir, fmt.Sprintf("exif_%d.exif", timestamp))

	err := ioutil.WriteFile(inputPath, inputData, 0644)
	if err != nil {
		return nil, err
	}

	// Create EXIF
	exifBytes := createExif(pack, author)
	ioutil.WriteFile(exifPath, exifBytes, 0644)

	defer os.Remove(inputPath)
	defer os.Remove(outputPath)
	defer os.Remove(exifPath)

	if isWebp {
		// Just inject EXIF into the existing webp!
		out, errWebp := exec.Command("./webpmux", "-set", "exif", exifPath, inputPath, "-o", outputPath).CombinedOutput()
		if errWebp != nil {
			fmt.Printf("webpmux failed: %v, output: %s\n", errWebp, string(out))
		}
		err = errWebp
		if err != nil {
			return nil, fmt.Errorf("webpmux failed: %v", err)
		}
	} else {
		var cmd *exec.Cmd
		if isVideo {
			cmd = exec.Command("./ffmpeg", "-y", "-i", inputPath,
				"-vcodec", "libwebp",
				"-vf", "scale=512:512:force_original_aspect_ratio=decrease,format=rgba,pad=512:512:-1:-1:color=#00000000",
				"-r", "10",
				"-lossless", "0",
				"-compression_level", "6",
				"-qscale", "10",
				"-loop", "0",
				"-preset", "picture",
				"-threads", "4",
				"-an",
				"-t", "00:00:05.000",
				outputPath,
			)
		} else {
			cmd = exec.Command("./ffmpeg", "-y", "-i", inputPath,
				"-vcodec", "libwebp",
				"-vf", "scale=512:512:force_original_aspect_ratio=decrease,format=rgba,pad=512:512:-1:-1:color=#00000000",
				outputPath,
			)
		}

		err = cmd.Run()
		if err != nil {
			return nil, fmt.Errorf("ffmpeg failed: %v", err)
		}

		// Inject EXIF using webpmux
		exifOut := outputPath + ".exif.webp"
		out, errWebp := exec.Command("./webpmux", "-set", "exif", exifPath, outputPath, "-o", exifOut).CombinedOutput()
		if errWebp != nil {
			fmt.Printf("webpmux failed: %v, output: %s\n", errWebp, string(out))
		}
		err = errWebp
		if err == nil {
			os.Rename(exifOut, outputPath)
		}
	}

	webpData, err := ioutil.ReadFile(outputPath)
	if err != nil {
		return nil, err
	}

	return webpData, nil
}

func binOrPath(local string, fallback string) string {
	if _, err := os.Stat(local); err == nil {
		return local
	}
	return fallback
}

// ExtractStickerAudio extracts up to 5 seconds of mono Opus audio (.ogg) from a video if an audio stream exists.
func ExtractStickerAudio(videoData []byte) ([]byte, uint32, error) {
	if len(videoData) == 0 {
		return nil, 0, nil
	}
	tmpDir := os.TempDir()
	ts := time.Now().UnixNano()
	inPath := filepath.Join(tmpDir, fmt.Sprintf("aud_in_%d.mp4", ts))
	outPath := filepath.Join(tmpDir, fmt.Sprintf("aud_out_%d.ogg", ts))

	if err := os.WriteFile(inPath, videoData, 0644); err != nil {
		return nil, 0, err
	}
	defer os.Remove(inPath)
	defer os.Remove(outPath)

	fp := binOrPath("./ffprobe", "ffprobe")
	ff := binOrPath("./ffmpeg", "ffmpeg")

	// Check if input video has an audio stream
	aProbe, err := exec.Command(fp, "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=codec_name", "-of", "csv=p=0", inPath).Output()
	if err != nil || strings.TrimSpace(string(aProbe)) == "" {
		return nil, 0, nil
	}

	// Extract up to 5 seconds of mono Opus audio matching the animated WebP duration
	cmd := exec.Command(ff, "-y", "-i", inPath, "-t", "5", "-vn", "-ac", "1", "-ar", "48000", "-c:a", "libopus", "-b:a", "32k", outPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, 0, fmt.Errorf("ffmpeg audio extract failed: %v (%s)", err, string(out))
	}

	audioBytes, err := os.ReadFile(outPath)
	if err != nil || len(audioBytes) == 0 {
		return nil, 0, err
	}

	var sec uint32 = 1
	if dOut, err := exec.Command(fp, "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", outPath).Output(); err == nil {
		if f, err := strconv.ParseFloat(strings.TrimSpace(string(dOut)), 64); err == nil && f > 0 {
			r := uint32(math.Round(f))
			if r < 1 {
				r = 1
			} else if r > 5 {
				r = 5
			}
			sec = r
		}
	}
	return audioBytes, sec, nil
}
