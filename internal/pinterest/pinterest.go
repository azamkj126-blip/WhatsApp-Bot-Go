package pinterest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type PinResult struct {
	ID string

	Title string
	URL   string
}

type PendingRequest struct {
	Query       string
	Count       int
	IsVisual    bool
	Base64Image string
	Bookmark    string
	Stage       string
}

var (
	PendingRequests = make(map[string]PendingRequest)
	pendingMutex    sync.RWMutex

	LastSearches = make(map[string]SearchState)
	searchMutex  sync.RWMutex

	// Store WhatsApp Message ID -> Pinterest Pin ID mapping for reactions
	MessagePinMap = make(map[string]string)
	mapMutex      sync.Mutex

	// Track recently sent matching carousel Pin IDs per chat to avoid repeats on .new / .تطقيم
	MatchingSeenPins = make(map[string][]string)
	matchingMutex    sync.RWMutex
)

// SearchState holds the state for continuing a search
type SearchState struct {
	Query       string
	Aspect      string
	Count       int
	IsVisual    bool
	Base64Image string
	Bookmark    string
	PeopleCount int
}

func SetLastSearch(chatID, query, aspect string, count int, isVisual bool, base64Image string, bookmark string) {
	searchMutex.Lock()
	defer searchMutex.Unlock()
	LastSearches[chatID] = SearchState{Query: query, Aspect: aspect, Count: count, IsVisual: isVisual, Base64Image: base64Image, Bookmark: bookmark}
}

func SetLastMatchingSearch(chatID, query string, peopleCount int, setCount int, bookmark string) {
	if setCount < 1 {
		setCount = 1
	}
	searchMutex.Lock()
	defer searchMutex.Unlock()
	LastSearches[chatID] = SearchState{
		Query:       query,
		Aspect:      "matching",
		Count:       setCount,
		Bookmark:    bookmark,
		PeopleCount: peopleCount,
	}
}

func GetLastSearch(chatID string) (SearchState, bool) {
	searchMutex.RLock()
	defer searchMutex.RUnlock()
	req, ok := LastSearches[chatID]
	return req, ok
}

func ClearPending(chatID string) {
	pendingMutex.Lock()
	defer pendingMutex.Unlock()
	delete(PendingRequests, chatID)
}

func SetPending(chatID, query string, count int, isVisual bool, base64Image string, bookmark string) {
	pendingMutex.Lock()
	defer pendingMutex.Unlock()
	PendingRequests[chatID] = PendingRequest{Query: query, Count: count, IsVisual: isVisual, Base64Image: base64Image, Bookmark: bookmark, Stage: ""}
}

func SetPendingMatchingCount(chatID string, req PendingRequest) {
	pendingMutex.Lock()
	defer pendingMutex.Unlock()
	req.Stage = "matching_count"
	PendingRequests[chatID] = req
}

func GetPending(chatID string) (PendingRequest, bool) {
	pendingMutex.RLock()
	defer pendingMutex.RUnlock()
	req, ok := PendingRequests[chatID]
	return req, ok
}

func RecordSeenMatchingPin(chatID, pinID string) {
	if chatID == "" || pinID == "" {
		return
	}
	matchingMutex.Lock()
	defer matchingMutex.Unlock()
	seen := MatchingSeenPins[chatID]
	for _, existing := range seen {
		if existing == pinID {
			return
		}
	}
	seen = append(seen, pinID)
	if len(seen) > 40 {
		seen = seen[len(seen)-40:]
	}
	MatchingSeenPins[chatID] = seen
}

func GetSeenMatchingPins(chatID string) map[string]bool {
	matchingMutex.RLock()
	defer matchingMutex.RUnlock()
	out := make(map[string]bool)
	for _, id := range MatchingSeenPins[chatID] {
		out[id] = true
	}
	return out
}

func SaveMessagePin(msgID string, pinID string) {
	mapMutex.Lock()
	defer mapMutex.Unlock()
	MessagePinMap[msgID] = pinID
}

func GetMessagePin(msgID string) (string, bool) {
	mapMutex.Lock()
	defer mapMutex.Unlock()
	val, ok := MessagePinMap[msgID]
	return val, ok
}

func setPinterestHeaders(req *http.Request) {
	rawToken := os.Getenv("PINTEREST_TOKEN")
	// Clean the token robustly
	cleanToken := ""
	if strings.Contains(rawToken, "pina_") {
		parts := strings.Split(rawToken, "pina_")
		cleaned := strings.ReplaceAll(strings.ReplaceAll(parts[1], "\n", ""), "\r", "")
		cleaned = strings.ReplaceAll(cleaned, " ", "")
		cleanToken = "Bearer pina_" + cleaned
	} else {
		cleanToken = strings.TrimSpace(rawToken)
	}

	cookie := strings.ReplaceAll(strings.ReplaceAll(os.Getenv("PINTEREST_COOKIE"), "\n", ""), "\r", "")
	cookie = strings.ReplaceAll(cookie, "  ", "")

	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("Authorization", cleanToken)
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Host", "api.pinterest.com")
	req.Header.Set("User-Agent", "Pinterest for Android Tablet/14.23.2 (Nexus 10; 11)")
	req.Header.Set("X-Pinterest-AppState", "active")
	req.Header.Set("X-Pinterest-Device", "Nexus 10")
	req.Header.Set("X-Pinterest-Device-Manufacturer", "Genymobile")
	req.Header.Set("X-Pinterest-InstallId", "29ac4b08d4c84efebbb95ac02cdd308")
	req.Header.Set("X-Pinterest-WebView-Supported", "false")
}

func extractMediaByExtension(data interface{}, ext string) string {
	switch v := data.(type) {
	case map[string]interface{}:
		if u, ok := v["url"].(string); ok && strings.HasSuffix(strings.ToLower(u), ext) {
			return u
		}
		for _, val := range v {
			if res := extractMediaByExtension(val, ext); res != "" {
				return res
			}
		}
	case []interface{}:
		for _, val := range v {
			if res := extractMediaByExtension(val, ext); res != "" {
				return res
			}
		}
	}
	return ""
}

func SearchTenorGifs(query string, count int) []PinResult {
	query = url.QueryEscape(query)
	req, _ := http.NewRequest("GET", "https://tenor.com/search/"+query+"-gifs", nil)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	body, _ := ioutil.ReadAll(resp.Body)
	mp4Regex := regexp.MustCompile(`https://media.tenor.com/[^"]*\.mp4`)
	matches := mp4Regex.FindAllString(string(body), -1)

	var results []PinResult
	unique := make(map[string]bool)
	for _, m := range matches {
		if !unique[m] {
			unique[m] = true
			results = append(results, PinResult{Title: "GIF", URL: m})
			if len(results) >= count {
				break
			}
		}
	}
	return results
}

func SearchPinterestGifs(query string, count int) []PinResult {
	if count < 1 {
		count = 4
	}
	results, _ := SearchPinterest(query+" gif", "gif", count*2, "")
	if len(results) < count {
		more, _ := SearchPinterest(query, "gif", count*2, "")
		seen := make(map[string]bool, len(results))
		for _, r := range results {
			seen[r.URL] = true
		}
		for _, m := range more {
			if !seen[m.URL] {
				seen[m.URL] = true
				results = append(results, m)
			}
		}
	}
	if len(results) >= count {
		return results[:count]
	}

	// Fallback: inspect raw pins via /v3/pins/<id>/ for embedded .mp4 or .gif media
	pins, _ := SearchPinterest(query+" gif", "all", count+12, "")
	if len(pins) == 0 {
		return results
	}

	client := &http.Client{Timeout: 10 * time.Second}
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := make(map[string]bool, len(results))
	for _, r := range results {
		seen[r.URL] = true
	}

	max := count + 10
	if len(pins) < max {
		max = len(pins)
	}
	for i := 0; i < max; i++ {
		p := pins[i]
		if p.ID == "" {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			req, _ := http.NewRequest("GET", "https://api.pinterest.com/v3/pins/"+id+"/", nil)
			setPinterestHeaders(req)
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			bodyBytes, _ := ioutil.ReadAll(resp.Body)
			resp.Body.Close()

			var respJson interface{}
			json.Unmarshal(bodyBytes, &respJson)
			mediaURL := extractMediaByExtension(respJson, ".gif")
			if mediaURL == "" {
				mediaURL = extractMediaByExtension(respJson, ".mp4")
			}
			if mediaURL != "" {
				mu.Lock()
				if !seen[mediaURL] && len(results) < count {
					seen[mediaURL] = true
					results = append(results, PinResult{ID: id, Title: "GIF", URL: mediaURL})
				}
				mu.Unlock()
			}
		}(p.ID)
	}
	wg.Wait()
	return results
}

func parsePinterestData(data []interface{}, aspect string) []PinResult {
	var results []PinResult
	for _, item := range data {
		pin, ok := item.(map[string]interface{})
		if !ok {
			continue
		}

		if promoted, ok := pin["is_promoted"].(bool); ok && promoted {
			continue
		}
		if typeStr, ok := pin["type"].(string); ok && typeStr == "ad" {
			continue
		}

		var imgUrl string
		var w, h float64

		if aspect == "video" {
			imgUrl = extractMediaByExtension(pin, ".mp4")
			if imgUrl == "" {
				continue
			}
		} else if aspect == "gif" {
			imgUrl = extractMediaByExtension(pin, ".gif")
			if imgUrl == "" {
				imgUrl = extractMediaByExtension(pin, ".mp4")
			}
			if imgUrl == "" {
				continue
			}
		}

		if imgUrl == "" {
			if images, ok := pin["images"].(map[string]interface{}); ok {
				for _, key := range []string{"originals", "orig", "736x", "474x"} {
					if imgData, ok := images[key].(map[string]interface{}); ok {
						if u, ok := imgData["url"].(string); ok {
							imgUrl = u
							if width, ok := imgData["width"].(float64); ok {
								w = width
							}
							if height, ok := imgData["height"].(float64); ok {
								h = height
							}
							break
						}
					}
				}
			}
		}

		// Fallback for search/pins/ which returns flat image_large_url
		if imgUrl == "" {
			if u, ok := pin["image_large_url"].(string); ok {
				imgUrl = u
				if sizeData, ok := pin["image_large_size_pixels"].(map[string]interface{}); ok {
					if width, ok := sizeData["width"].(float64); ok {
						w = width
					}
					if height, ok := sizeData["height"].(float64); ok {
						h = height
					}
				}
				if w == 0 {
					if sizeData, ok := pin["image_large_size_points"].(map[string]interface{}); ok {
						if width, ok := sizeData["width"].(float64); ok {
							w = width
						}
						if height, ok := sizeData["height"].(float64); ok {
							h = height
						}
					}
				}
			} else if u, ok := pin["image_medium_url"].(string); ok {
				imgUrl = strings.Replace(u, "474x", "736x", 1) // Try to get higher res
				if sizeData, ok := pin["image_medium_size_pixels"].(map[string]interface{}); ok {
					if width, ok := sizeData["width"].(float64); ok {
						w = width
					}
					if height, ok := sizeData["height"].(float64); ok {
						h = height
					}
				}
				if w == 0 {
					if sizeData, ok := pin["image_medium_size_points"].(map[string]interface{}); ok {
						if width, ok := sizeData["width"].(float64); ok {
							w = width
						}
						if height, ok := sizeData["height"].(float64); ok {
							h = height
						}
					}
				}
			}
		}

		if imgUrl == "" {
			continue
		}

		if w == 0 {
			w = 1
		}
		if h == 0 {
			h = 1
		}
		ratio := w / h

		keep := true
		if aspect == "icon" && (ratio < 0.7 || ratio > 1.3) {
			keep = false
		}
		if aspect == "wallpaper" && ratio > 0.9 {
			keep = false
		}
		if aspect == "banner" && ratio < 1.1 {
			keep = false
		}

		if keep {
			title := ""
			if t, ok := pin["title"].(string); ok {
				title = t
			} else if desc, ok := pin["description"].(string); ok {
				title = desc
			}

			id := ""
			if idStr, ok := pin["id"].(string); ok {
				id = idStr
			}

			results = append(results, PinResult{
				ID:    id,
				Title: title,
				URL:   imgUrl,
			})
		}
	}
	return results
}

func extractDataFromJSON(bodyBytes []byte) []interface{} {
	var respJson map[string]interface{}
	json.Unmarshal(bodyBytes, &respJson)

	var data []interface{}
	if d, ok := respJson["data"].([]interface{}); ok {
		data = d
	} else if d, ok := respJson["data"].(map[string]interface{}); ok {
		if res, ok := d["results"].([]interface{}); ok {
			data = res
		}
	}
	// For ForYou feed, sometimes it's under data[0] depending on API v3
	return data
}

func SearchPinterest(query string, aspect string, count int, startBookmark string) ([]PinResult, string) {
	query = url.QueryEscape(query)
	var allPins []PinResult
	currentBookmark := startBookmark

	// We need to fetch enough pages to satisfy `count` (up to 100 max for safety)
	for len(allPins) < count {
		pageSize := 250
		if count <= 35 {
			pageSize = 50
		}
		searchUrl := fmt.Sprintf("https://api.pinterest.com/v3/search/pins/?rs=typed&query=%s&page_size=%d&fields=pin.id,pin.title,pin.description,pin.images,pin.videos,pin.story_pin_data", query, pageSize)
		if aspect != "gif" && aspect != "video" {
			searchUrl += "&pinrep_img_width=474x"
		}
		if currentBookmark != "" {
			searchUrl += "&bookmark=" + url.QueryEscape(currentBookmark)
		}

		req, _ := http.NewRequest("GET", searchUrl, nil)
		setPinterestHeaders(req)

		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			break
		}

		bodyBytes, _ := ioutil.ReadAll(resp.Body)
		resp.Body.Close()

		var respJson map[string]interface{}
		json.Unmarshal(bodyBytes, &respJson)

		var data []interface{}
		if d, ok := respJson["data"].([]interface{}); ok {
			data = d
		} else if d, ok := respJson["data"].(map[string]interface{}); ok {
			if res, ok := d["results"].([]interface{}); ok {
				data = res
			}
		}

		newPins := parsePinterestData(data, aspect)
		allPins = append(allPins, newPins...)

		if bm, ok := respJson["bookmark"].(string); ok && bm != "" && bm != currentBookmark {
			currentBookmark = bm
		} else {
			break // No more pages available
		}

		if len(newPins) == 0 {
			break // No more results
		}

		// Stop if we fetched too many to prevent infinite loops
		if len(allPins) > 300 {
			break
		}
	}

	return allPins, currentBookmark
}

func GetRelatedPins(pinID string) []PinResult {
	searchUrl := fmt.Sprintf("https://api.pinterest.com/v3/pins/%s/related/pins/?pinrep_img_width=474x", pinID)
	req, _ := http.NewRequest("GET", searchUrl, nil)
	setPinterestHeaders(req)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	bodyBytes, _ := ioutil.ReadAll(resp.Body)

	// The API returns the pins inside data
	return parsePinterestData(extractDataFromJSON(bodyBytes), "all")
}

func ForYouPinterest(aspect string) []PinResult {
	searchUrl := "https://api.pinterest.com/v3/feeds/home/?item_count=0&pinrep_img_width=474x"
	req, _ := http.NewRequest("GET", searchUrl, nil)
	setPinterestHeaders(req)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	bodyBytes, _ := ioutil.ReadAll(resp.Body)
	data := extractDataFromJSON(bodyBytes)

	return parsePinterestData(data, aspect)
}

// MatchingCandidate holds the pin ID and distinct slide image URLs extracted from a single multi-image post.
type MatchingCandidate struct {
	PinID string
	URLs  []string
}

func extractBestImageFromMap(m map[string]interface{}) string {
	if m == nil {
		return ""
	}
	for _, key := range []string{"originals", "orig", "1200x", "736x", "564x", "474x"} {
		if imgData, ok := m[key].(map[string]interface{}); ok {
			if u, ok := imgData["url"].(string); ok && u != "" {
				lower := strings.ToLower(u)
				if !strings.HasSuffix(lower, ".mp4") && !strings.HasSuffix(lower, ".m3u8") {
					return u
				}
			}
		}
	}
	return ""
}

func buildPinimgURLFromSignature(sig string) string {
	sig = strings.TrimSpace(strings.ToLower(sig))
	if len(sig) < 6 {
		return ""
	}
	for _, c := range sig {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return fmt.Sprintf("https://i.pinimg.com/736x/%s/%s/%s/%s.jpg", sig[0:2], sig[2:4], sig[4:6], sig)
}

func imageDedupeKey(rawURL string) string {
	if parsed, err := url.Parse(rawURL); err == nil && parsed.Path != "" {
		idx := strings.LastIndex(parsed.Path, "/")
		if idx >= 0 && idx+1 < len(parsed.Path) {
			return parsed.Path[idx+1:]
		}
	}
	return rawURL
}

func appendUniqueSlideURL(urls []string, seen map[string]bool, rawURL string) []string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return urls
	}
	key := imageDedupeKey(rawURL)
	if seen[key] || seen[rawURL] {
		return urls
	}
	seen[key] = true
	seen[rawURL] = true
	return append(urls, rawURL)
}

// ExtractCarouselOrStoryImages extracts all distinct slide image URLs from a single Pinterest carousel or story pin.
func ExtractCarouselOrStoryImages(pin map[string]interface{}) []string {
	if pin == nil {
		return nil
	}
	if promoted, ok := pin["is_promoted"].(bool); ok && promoted {
		return nil
	}

	var urls []string
	seen := make(map[string]bool)

	if cd, ok := pin["carousel_data"].(map[string]interface{}); ok {
		if slots, ok := cd["carousel_slots"].([]interface{}); ok && len(slots) >= 2 {
			for _, rawSlot := range slots {
				slot, ok := rawSlot.(map[string]interface{})
				if !ok {
					continue
				}
				var u string
				if images, ok := slot["images"].(map[string]interface{}); ok {
					u = extractBestImageFromMap(images)
				}
				if u == "" {
					if sig, ok := slot["image_signature"].(string); ok {
						u = buildPinimgURLFromSignature(sig)
					}
				}
				urls = appendUniqueSlideURL(urls, seen, u)
			}
		}
	}

	if len(urls) >= 2 {
		return urls
	}

	// Fallback to multi-page Story / Idea Pins
	urls = nil
	seen = make(map[string]bool)
	if spd, ok := pin["story_pin_data"].(map[string]interface{}); ok {
		if pages, ok := spd["pages"].([]interface{}); ok && len(pages) >= 2 {
			for _, rawPage := range pages {
				page, ok := rawPage.(map[string]interface{})
				if !ok {
					continue
				}
				var u string
				if blocks, ok := page["blocks"].([]interface{}); ok {
					for _, rawBlock := range blocks {
						block, ok := rawBlock.(map[string]interface{})
						if !ok {
							continue
						}
						if image, ok := block["image"].(map[string]interface{}); ok {
							if imgs, ok := image["images"].(map[string]interface{}); ok {
								u = extractBestImageFromMap(imgs)
							}
							if u == "" {
								u = extractBestImageFromMap(image)
							}
							if u == "" {
								if sig, ok := image["image_signature"].(string); ok {
									u = buildPinimgURLFromSignature(sig)
								}
							}
							if u != "" {
								break
							}
						}
					}
				}
				if u == "" {
					if image, ok := page["image"].(map[string]interface{}); ok {
						if imgs, ok := image["images"].(map[string]interface{}); ok {
							u = extractBestImageFromMap(imgs)
						}
						if u == "" {
							u = extractBestImageFromMap(image)
						}
						if u == "" {
							if sig, ok := image["image_signature"].(string); ok {
								u = buildPinimgURLFromSignature(sig)
							}
						}
					}
				}
				urls = appendUniqueSlideURL(urls, seen, u)
			}
		}
	}

	if len(urls) < 2 {
		return nil
	}
	return urls
}

// SelectMatchingSets picks up to setCount distinct multi-image pins for peopleCount, prioritizing exact matches, then larger sets sliced to peopleCount, then largest smaller >=2 sets.
func SelectMatchingSets(candidates []MatchingCandidate, peopleCount int, setCount int, seenPins map[string]bool) []MatchingCandidate {
	if peopleCount < 2 {
		peopleCount = 2
	} else if peopleCount > 5 {
		peopleCount = 5
	}
	if setCount < 1 {
		setCount = 1
	} else if setCount > 10 {
		setCount = 10
	}

	pick := func(ignoreSeen bool) []MatchingCandidate {
		var exact []MatchingCandidate
		var larger []MatchingCandidate
		var smaller []MatchingCandidate
		usedIDs := make(map[string]bool)

		for _, c := range candidates {
			if len(c.URLs) < 2 {
				continue
			}
			if c.PinID != "" {
				if usedIDs[c.PinID] {
					continue
				}
				if !ignoreSeen && seenPins != nil && seenPins[c.PinID] {
					continue
				}
				usedIDs[c.PinID] = true
			}
			if len(c.URLs) == peopleCount {
				exact = append(exact, MatchingCandidate{
					PinID: c.PinID,
					URLs:  append([]string(nil), c.URLs...),
				})
			} else if len(c.URLs) > peopleCount {
				larger = append(larger, MatchingCandidate{
					PinID: c.PinID,
					URLs:  append([]string(nil), c.URLs...),
				})
			} else {
				smaller = append(smaller, MatchingCandidate{
					PinID: c.PinID,
					URLs:  append([]string(nil), c.URLs...),
				})
			}
		}

		// Sort larger by closest count above peopleCount (smallest excess first)
		for i := 1; i < len(larger); i++ {
			for j := i; j > 0 && len(larger[j].URLs) < len(larger[j-1].URLs); j-- {
				larger[j], larger[j-1] = larger[j-1], larger[j]
			}
		}
		// Sort smaller by largest available slide count first
		for i := 1; i < len(smaller); i++ {
			for j := i; j > 0 && len(smaller[j].URLs) > len(smaller[j-1].URLs); j-- {
				smaller[j], smaller[j-1] = smaller[j-1], smaller[j]
			}
		}

		var out []MatchingCandidate
		for _, c := range exact {
			out = append(out, c)
			if len(out) >= setCount {
				return out
			}
		}
		for _, c := range larger {
			out = append(out, MatchingCandidate{
				PinID: c.PinID,
				URLs:  append([]string(nil), c.URLs[:peopleCount]...),
			})
			if len(out) >= setCount {
				return out
			}
		}
		for _, c := range smaller {
			out = append(out, c)
			if len(out) >= setCount {
				return out
			}
		}
		return out
	}

	if res := pick(false); len(res) > 0 {
		return res
	}
	return pick(true)
}

// SelectBestMatchingPin picks the best unseen multi-image pin for peopleCount: exact count first, then smallest larger set trimmed to peopleCount, then largest smaller >=2 set.
func SelectBestMatchingPin(candidates []MatchingCandidate, peopleCount int, seenPins map[string]bool) (MatchingCandidate, []string) {
	sets := SelectMatchingSets(candidates, peopleCount, 1, seenPins)
	if len(sets) == 0 {
		return MatchingCandidate{}, nil
	}
	return sets[0], sets[0].URLs
}

func buildMatchingSearchQueries(query string, peopleCount int) []string {
	q := strings.TrimSpace(query)
	if strings.EqualFold(q, "Visual Search") {
		q = ""
	}
	lowerQ := strings.ToLower(q)
	hasMatchingWord := strings.Contains(lowerQ, "matching") || strings.Contains(q, "تطقيم")

	addPrefix := func(suffix string) string {
		if q == "" {
			return strings.TrimSpace(suffix)
		}
		return strings.TrimSpace(q + " " + suffix)
	}

	var queries []string
	seenQ := make(map[string]bool)
	pushQ := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seenQ[s] {
			return
		}
		seenQ[s] = true
		queries = append(queries, s)
	}

	if hasMatchingWord {
		pushQ(q)
	} else {
		pushQ(addPrefix("matching profiles"))
	}

	switch peopleCount {
	case 2:
		pushQ(addPrefix("matching icons"))
		pushQ(addPrefix("couple matching pfp"))
	case 3:
		pushQ(addPrefix("trio matching icons"))
		pushQ(addPrefix("3 matching icons"))
		pushQ(addPrefix("3 matching pfp"))
		pushQ(addPrefix("matching icons"))
	case 4:
		pushQ(addPrefix("4 matching icons"))
		pushQ(addPrefix("4 matching pfp"))
		pushQ(addPrefix("group matching pfp"))
		pushQ(addPrefix("matching icons"))
	case 5:
		pushQ(addPrefix("5 matching icons"))
		pushQ(addPrefix("5 matching pfp"))
		pushQ(addPrefix("group matching icons"))
		pushQ(addPrefix("matching icons"))
	default:
		pushQ(addPrefix(strconv.Itoa(peopleCount) + " matching icons"))
		pushQ(addPrefix(strconv.Itoa(peopleCount) + " matching pfp"))
		pushQ(addPrefix("group matching icons"))
		pushQ(addPrefix("matching icons"))
	}
	return queries
}

func fetchMatchingCarouselPage(client *http.Client, searchQuery, bookmark string) ([]MatchingCandidate, string) {
	searchURL := "https://api.pinterest.com/v3/search/pins/?rs=typed&query=" + url.QueryEscape(searchQuery) +
		"&page_size=50&add_fields=pin.carousel_data(carousel_slots(images,image_signature)),pin.story_pin_data(pages(blocks,image)),pincarouselslot.images(),pin.carousel_data&pin_image_sizes=1200x,736x,originals,orig"
	if bookmark != "" {
		searchURL += "&bookmark=" + url.QueryEscape(bookmark)
	}

	req, err := http.NewRequest("GET", searchURL, nil)
	if err != nil {
		return nil, ""
	}
	setPinterestHeaders(req)

	resp, err := client.Do(req)
	if err != nil {
		return nil, ""
	}
	bodyBytes, _ := ioutil.ReadAll(resp.Body)
	resp.Body.Close()

	var respJson map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &respJson); err != nil {
		return nil, ""
	}

	nextBookmark, _ := respJson["bookmark"].(string)
	data := extractDataFromJSON(bodyBytes)

	var candidates []MatchingCandidate
	for _, rawPin := range data {
		pin, ok := rawPin.(map[string]interface{})
		if !ok {
			continue
		}
		urls := ExtractCarouselOrStoryImages(pin)
		if len(urls) < 2 {
			continue
		}
		pinID, _ := pin["id"].(string)
		candidates = append(candidates, MatchingCandidate{
			PinID: pinID,
			URLs:  urls,
		})
	}
	return candidates, nextBookmark
}

// SearchPinterestMatchingSets searches Pinterest for multi-slide carousel/story pins and returns distinct profile URLs from up to setCount posts matching peopleCount (2..5).
func SearchPinterestMatchingSets(query string, peopleCount int, setCount int, seenPins map[string]bool, startBookmark string) ([]PinResult, string) {
	if peopleCount < 2 {
		peopleCount = 2
	} else if peopleCount > 5 {
		peopleCount = 5
	}
	if setCount < 1 {
		setCount = 1
	} else if setCount > 10 {
		setCount = 10
	}

	client := &http.Client{Timeout: 12 * time.Second}
	queries := buildMatchingSearchQueries(query, peopleCount)

	var allCandidates []MatchingCandidate
	var firstBookmark string
	var lastBM string
	exactUnseenIDs := make(map[string]bool)
	exactAnonCount := 0

	for qi, sq := range queries {
		bm := ""
		if qi == 0 && startBookmark != "" {
			bm = startBookmark
		}

		maxPages := 2
		if qi == 0 && peopleCount >= 3 {
			maxPages = 1
		}
		for page := 0; page < maxPages; page++ {
			cands, nextBM := fetchMatchingCarouselPage(client, sq, bm)
			if qi == 0 && firstBookmark == "" && nextBM != "" {
				firstBookmark = nextBM
			}
			if nextBM != "" {
				lastBM = nextBM
			}

			for _, c := range cands {
				allCandidates = append(allCandidates, c)
				if len(c.URLs) == peopleCount && (seenPins == nil || c.PinID == "" || !seenPins[c.PinID]) {
					if c.PinID == "" {
						exactAnonCount++
					} else {
						exactUnseenIDs[c.PinID] = true
					}
				}
			}

			if len(exactUnseenIDs)+exactAnonCount >= setCount {
				break
			}
			if nextBM == "" || nextBM == bm {
				break
			}
			bm = nextBM
		}
		if len(exactUnseenIDs)+exactAnonCount >= setCount {
			break
		}
	}

	chosenSets := SelectMatchingSets(allCandidates, peopleCount, setCount, seenPins)
	if len(chosenSets) == 0 {
		return nil, firstBookmark
	}

	var results []PinResult
	for setIdx, chosen := range chosenSets {
		for imgIdx, u := range chosen.URLs {
			results = append(results, PinResult{
				ID:    chosen.PinID,
				Title: fmt.Sprintf("Set %d (%d/%d)", setIdx+1, imgIdx+1, len(chosen.URLs)),
				URL:   u,
			})
		}
	}
	if lastBM != "" {
		return results, lastBM
	}
	return results, firstBookmark
}

// SearchPinterestMatchingIconsByCount searches Pinterest for a single multi-slide matching post matching peopleCount (2..5).
func SearchPinterestMatchingIconsByCount(query string, peopleCount int, seenPins map[string]bool, startBookmark string) ([]PinResult, string) {
	return SearchPinterestMatchingSets(query, peopleCount, 1, seenPins, startBookmark)
}

func SearchPinterestMatchingIcons(query string, count int) []PinResult {
	results, _ := SearchPinterestMatchingIconsByCount(query, 2, nil, "")
	return results
}

func SearchPinterestLens(base64Image string, aspect string, count int) []PinResult {
	imageBytes, err := base64.StdEncoding.DecodeString(base64Image)
	if err != nil {
		fmt.Println("Base64 decode error:", err)
		return nil
	}

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	writer.WriteField("camera_type", "0")
	writer.WriteField("source_type", "1")

	// Request slightly more than count to have enough valid results after filtering
	pageSize := count + 10
	if pageSize > 100 {
		pageSize = 100
	}
	writer.WriteField("page_size", fmt.Sprintf("%d", pageSize))

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="image"; filename="null"`)
	h.Set("Content-Type", "application/octet-stream")
	part, err := writer.CreatePart(h)
	if err == nil {
		part.Write(imageBytes)
	}
	writer.Close()

	req, _ := http.NewRequest("POST", "https://api.pinterest.com/v3/visual_search/lens/search/", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	setPinterestHeaders(req)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Println("Lens search error:", err)
		return nil
	}
	defer resp.Body.Close()

	bodyBytes, _ := ioutil.ReadAll(resp.Body)
	data := extractDataFromJSON(bodyBytes)

	return parsePinterestData(data, aspect)
}

// ParseMatchingCount parses a user count choice ("2".."5", "/3", or Arabic digits) returning 2..5 or 0 if invalid.
func ParseMatchingCount(raw string) int {
	clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
	if clean == "" {
		return 0
	}
	replacer := strings.NewReplacer(
		"٠", "0", "١", "1", "٢", "2", "٣", "3", "٤", "4", "٥", "5", "٦", "6", "٧", "7", "٨", "8", "٩", "9",
		"۰", "0", "۱", "1", "۲", "2", "۳", "3", "۴", "4", "۵", "5", "۶", "6", "۷", "7", "۸", "8", "۹", "9",
	)
	clean = replacer.Replace(clean)
	n, err := strconv.Atoi(clean)
	if err != nil || n < 2 || n > 5 {
		return 0
	}
	return n
}

// ParseMatchingQueryAndCount splits a command argument like "anime 3" or "3 anime" into (query, count). Defaults to count=2.
func ParseMatchingQueryAndCount(raw string) (string, int) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return "", 2
	}
	if len(fields) == 1 {
		if n := ParseMatchingCount(fields[0]); n > 0 {
			return "", n
		}
		return fields[0], 2
	}
	if n := ParseMatchingCount(fields[len(fields)-1]); n > 0 {
		return strings.Join(fields[:len(fields)-1], " "), n
	}
	if n := ParseMatchingCount(fields[0]); n > 0 {
		return strings.Join(fields[1:], " "), n
	}
	return strings.Join(fields, " "), 2
}

func GetMatchingPairs(results []PinResult, targetPairs int) []string {
	var urls []string
	for _, p := range results {
		urls = append(urls, p.URL)
		if len(urls) >= targetPairs*2 {
			break
		}
	}
	return urls
}

func DownloadImage(url string) ([]byte, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("bad status: %d", resp.StatusCode)
	}
	return ioutil.ReadAll(resp.Body)
}
