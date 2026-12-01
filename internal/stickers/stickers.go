package stickers

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var reCropDetect = regexp.MustCompile(`crop=(\d+:\d+:\d+:\d+)`)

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

// detectBlackBarCrop runs a quick cropdetect pass (up to 2s) to strip black letterbox/pillarbox bars.
func detectBlackBarCrop(ff, inputPath string) string {
	out, _ := exec.Command(ff, "-hide_banner", "-i", inputPath, "-t", "2", "-vf", "cropdetect=24:16:0", "-f", "null", "-").CombinedOutput()
	matches := reCropDetect.FindAllStringSubmatch(string(out), -1)
	if len(matches) == 0 {
		return ""
	}
	cropExpr := matches[len(matches)-1][1]
	parts := strings.Split(cropExpr, ":")
	if len(parts) != 4 {
		return ""
	}
	w, _ := strconv.Atoi(parts[0])
	h, _ := strconv.Atoi(parts[1])
	if w < 64 || h < 64 {
		return ""
	}
	return "crop=" + cropExpr + ","
}

func injectWebpExif(webpmux, exifPath, webpPath string) {
	exifOut := webpPath + ".exif.webp"
	if _, err := exec.Command(webpmux, "-set", "exif", exifPath, webpPath, "-o", exifOut).CombinedOutput(); err == nil {
		_ = os.Rename(exifOut, webpPath)
	}
}

func GenerateSticker(inputData []byte, isVideo bool, pack string, author string) ([]byte, error) {
	isWebp := len(inputData) > 12 && string(inputData[0:4]) == "RIFF" && string(inputData[8:12]) == "WEBP"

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

	if err := ioutil.WriteFile(inputPath, inputData, 0644); err != nil {
		return nil, err
	}

	exifBytes := createExif(pack, author)
	_ = ioutil.WriteFile(exifPath, exifBytes, 0644)

	defer os.Remove(inputPath)
	defer os.Remove(outputPath)
	defer os.Remove(exifPath)

	ff := binOrPath("./ffmpeg", "ffmpeg")
	wm := binOrPath("./webpmux", "webpmux")

	if isWebp {
		out, errWebp := exec.Command(wm, "-set", "exif", exifPath, inputPath, "-o", outputPath).CombinedOutput()
		if errWebp != nil {
			return nil, fmt.Errorf("webpmux failed: %v (%s)", errWebp, string(out))
		}
		return ioutil.ReadFile(outputPath)
	}

	// Strip black bars first, then center-crop to 1:1 square and scale crisply to 512x512
	barCrop := detectBlackBarCrop(ff, inputPath)
	squareVF := barCrop + `crop='min(iw,ih)':'min(iw,ih)':'(iw-min(iw,ih))/2':'(ih-min(iw,ih))/2',scale=512:512:flags=lanczos,format=rgba`

	if isVideo {
		// Adaptive quality ladder: crisp 15fps q=70 -> 12fps q=45 -> 10fps q=28 to stay under WhatsApp's 1MB WebP limit
		profiles := []struct {
			fps string
			q   string
		}{
			{"15", "70"},
			{"12", "45"},
			{"10", "28"},
		}
		var lastErr error
		for _, prof := range profiles {
			vf := squareVF + ",fps=" + prof.fps
			cmd := exec.Command(ff, "-y", "-i", inputPath,
				"-vcodec", "libwebp",
				"-vf", vf,
				"-lossless", "0",
				"-compression_level", "4",
				"-q:v", prof.q,
				"-loop", "0",
				"-preset", "default",
				"-threads", "2",
				"-an",
				"-t", "00:00:05.000",
				outputPath,
			)
			if err := cmd.Run(); err != nil {
				lastErr = err
				continue
			}
			if st, err := os.Stat(outputPath); err == nil && st.Size() > 0 && st.Size() <= 960*1024 {
				break
			}
		}
		if st, err := os.Stat(outputPath); err != nil || st.Size() == 0 {
			if lastErr != nil {
				return nil, fmt.Errorf("ffmpeg failed: %v", lastErr)
			}
			return nil, fmt.Errorf("ffmpeg failed to generate animated webp")
		}
	} else {
		cmd := exec.Command(ff, "-y", "-i", inputPath,
			"-vcodec", "libwebp",
			"-vf", squareVF,
			"-lossless", "0",
			"-q:v", "90",
			outputPath,
		)
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("ffmpeg failed: %v", err)
		}
	}

	injectWebpExif(wm, exifPath, outputPath)
	return ioutil.ReadFile(outputPath)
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

	aProbe, err := exec.Command(fp, "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=codec_name", "-of", "csv=p=0", inPath).Output()
	if err != nil || strings.TrimSpace(string(aProbe)) == "" {
		return nil, 0, nil
	}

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
