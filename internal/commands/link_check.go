package commands

import (
	"crypto/tls"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	reURLExtract   = regexp.MustCompile(`https?://[^\s<>"{}|\\^` + "`" + `\[\]]+`)
	reHTMLTitle    = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reMetaRefresh  = regexp.MustCompile(`(?is)<meta[^>]+http-equiv=["']?refresh["']?[^>]+content=["'][^"']*url=([^"'\s>]+)`)
	reJSRedirect   = regexp.MustCompile(`(?i)(?:window\.location(?:\.href)?|location\.replace)\s*(?:=|\()\s*["'](https?://[^"']+)["']`)

	openPhishMu      sync.RWMutex
	openPhishURLs    map[string]bool
	openPhishHosts   map[string]bool
	openPhishFetched time.Time
)

var riskyTLDs = map[string]bool{
	"tk": true, "ml": true, "ga": true, "cf": true, "gq": true,
	"top": true, "click": true, "zip": true, "mov": true, "xyz": true,
	"work": true, "buzz": true, "icu": true, "rest": true, "surf": true,
}

var brandKeywords = []string{
	"whatsapp", "paypal", "apple", "icloud", "microsoft", "office365",
	"binance", "metamask", "coinbase", "aramco", "alrajhi", "stcpay",
	"absher", "nafath", "netflix", "instagram", "facebook", "google",
}

func isPrivateOrLoopbackHost(host string) bool {
	h := host
	if strings.Contains(h, ":") {
		if splitH, _, err := net.SplitHostPort(h); err == nil {
			h = splitH
		}
	}
	low := strings.ToLower(strings.TrimSpace(h))
	if low == "" || low == "localhost" || strings.HasSuffix(low, ".local") || strings.HasSuffix(low, ".internal") {
		return true
	}
	ip := net.ParseIP(h)
	if ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
	}
	ips, err := net.LookupIP(h)
	if err == nil {
		for _, resolved := range ips {
			if resolved.IsLoopback() || resolved.IsPrivate() || resolved.IsLinkLocalUnicast() || resolved.IsUnspecified() {
				return true
			}
		}
	}
	return false
}

func refreshOpenPhishFeed() {
	openPhishMu.RLock()
	fresh := time.Since(openPhishFetched) < 6*time.Hour && len(openPhishURLs) > 0
	openPhishMu.RUnlock()
	if fresh {
		return
	}

	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get("https://raw.githubusercontent.com/openphish/public_feed/refs/heads/main/feed.txt")
	if err != nil || resp.StatusCode != 200 {
		if resp != nil {
			resp.Body.Close()
		}
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return
	}

	urls := make(map[string]bool)
	hosts := make(map[string]bool)
	for _, line := range strings.Split(string(body), "\n") {
		u := strings.TrimSpace(line)
		if u == "" {
			continue
		}
		urls[strings.ToLower(u)] = true
		if pu, pErr := url.Parse(u); pErr == nil && pu.Hostname() != "" {
			hosts[strings.ToLower(pu.Hostname())] = true
		}
	}

	openPhishMu.Lock()
	openPhishURLs = urls
	openPhishHosts = hosts
	openPhishFetched = time.Now()
	openPhishMu.Unlock()
}

func checkOpenPhish(rawURL, host string) bool {
	refreshOpenPhishFeed()
	openPhishMu.RLock()
	defer openPhishMu.RUnlock()
	if openPhishURLs[strings.ToLower(rawURL)] {
		return true
	}
	return openPhishHosts[strings.ToLower(host)]
}

type linkInspection struct {
	OriginalURL string
	FinalURL    string
	Hops        []string
	PageTitle   string
	HTTPStatus  int
	TLSValid    bool
	TLSIssuer   string
	TLSExpiry   string
	TLSErr      string
	PhishHit    bool
	Warnings    []string
	RiskLevel   string // "safe", "warn", "danger"
}

func inspectLink(rawInput string) linkInspection {
	target := strings.TrimSpace(rawInput)
	if !strings.HasPrefix(strings.ToLower(target), "http://") && !strings.HasPrefix(strings.ToLower(target), "https://") {
		target = "https://" + target
	}

	res := linkInspection{
		OriginalURL: target,
		FinalURL:    target,
		Hops:        []string{target},
	}

	// SSRF guard: never probe internal/loopback networks
	if pu, err := url.Parse(target); err != nil || pu.Hostname() == "" {
		res.RiskLevel = "warn"
		res.Warnings = append(res.Warnings, "صيغة الرابط غير صالحة.")
		return res
	} else if isPrivateOrLoopbackHost(pu.Hostname()) {
		res.RiskLevel = "danger"
		res.Warnings = append(res.Warnings, "الرابط يشير إلى عنوان داخلي/محلي (IP خاص).")
		return res
	}

	var hops []string
	hops = append(hops, target)

	client := &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			if isPrivateOrLoopbackHost(req.URL.Hostname()) {
				return fmt.Errorf("blocked internal redirect")
			}
			hops = append(hops, req.URL.String())
			return nil
		},
	}

	current := target
	var finalBody string
	for metaStep := 0; metaStep < 3; metaStep++ {
		if pu, err := url.Parse(current); err != nil || isPrivateOrLoopbackHost(pu.Hostname()) {
			break
		}
		req, err := http.NewRequest("GET", current, nil)
		if err != nil {
			break
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
		req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")

		resp, err := client.Do(req)
		if err != nil {
			res.Warnings = append(res.Warnings, "تعذر فتح الوجهة: "+err.Error())
			break
		}
		res.HTTPStatus = resp.StatusCode
		res.FinalURL = resp.Request.URL.String()

		rawBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		finalBody = string(rawBytes)

		// Follow HTML meta refresh or simple JS redirects if present
		nextURL := ""
		if m := reMetaRefresh.FindStringSubmatch(finalBody); len(m) > 1 {
			nextURL = strings.TrimSpace(html.UnescapeString(m[1]))
		} else if m := reJSRedirect.FindStringSubmatch(finalBody); len(m) > 1 {
			nextURL = strings.TrimSpace(m[1])
		}
		if nextURL != "" {
			if base, bErr := url.Parse(res.FinalURL); bErr == nil {
				if resolved, rErr := base.Parse(nextURL); rErr == nil && (resolved.Scheme == "http" || resolved.Scheme == "https") {
					if resolved.String() != current {
						current = resolved.String()
						hops = append(hops, current)
						res.FinalURL = current
						continue
					}
				}
			}
		}
		break
	}
	res.Hops = hops

	if m := reHTMLTitle.FindStringSubmatch(finalBody); len(m) > 1 {
		title := strings.TrimSpace(html.UnescapeString(reHTMLTag.ReplaceAllString(m[1], "")))
		title = strings.Join(strings.Fields(title), " ")
		if len([]rune(title)) > 90 {
			title = string([]rune(title)[:90]) + "…"
		}
		res.PageTitle = title
	}

	origU, _ := url.Parse(res.OriginalURL)
	finalU, _ := url.Parse(res.FinalURL)
	finalHost := ""
	if finalU != nil {
		finalHost = strings.ToLower(finalU.Hostname())
	}

	// Check SSL/TLS certificate on final HTTPS host
	if finalU != nil && strings.EqualFold(finalU.Scheme, "https") && finalHost != "" && !isPrivateOrLoopbackHost(finalHost) {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 6 * time.Second}, "tcp", net.JoinHostPort(finalHost, "443"), &tls.Config{
			ServerName: finalHost,
		})
		if err != nil {
			res.TLSErr = err.Error()
			res.Warnings = append(res.Warnings, "شهادة SSL غير صالحة أو غير موثوقة.")
		} else {
			state := conn.ConnectionState()
			if len(state.PeerCertificates) > 0 {
				cert := state.PeerCertificates[0]
				res.TLSValid = true
				if len(cert.Issuer.Organization) > 0 {
					res.TLSIssuer = cert.Issuer.Organization[0]
				} else {
					res.TLSIssuer = cert.Issuer.CommonName
				}
				res.TLSExpiry = cert.NotAfter.Format("2006-01-02")
			}
			conn.Close()
		}
	} else if finalU != nil && strings.EqualFold(finalU.Scheme, "http") {
		res.Warnings = append(res.Warnings, "الاتصال غير مشفر (HTTP بدون HTTPS).")
	}

	// Check OpenPhish on original & final URL/host
	if (origU != nil && checkOpenPhish(res.OriginalURL, origU.Hostname())) || checkOpenPhish(res.FinalURL, finalHost) {
		res.PhishHit = true
		res.Warnings = append(res.Warnings, "الرابط مُدرج في قائمة OpenPhish لمواقع التصيد الاحتيالي!")
	}

	// Structural & heuristic checks
	if finalU != nil {
		if finalU.User != nil {
			res.Warnings = append(res.Warnings, "الرابط يحتوي على `@` لتمويه الدومين الحقيقي.")
		}
		if net.ParseIP(finalHost) != nil {
			res.Warnings = append(res.Warnings, "الوجهة تستخدم عنوان IP مباشر بدلاً من اسم نطاق.")
		}
		if strings.Contains(finalHost, "xn--") {
			res.Warnings = append(res.Warnings, "الدومين يستخدم أحرف Punycode (قد يكون تقليداً لدومين مشهور).")
		}
		if strings.Count(finalHost, ".") >= 4 {
			res.Warnings = append(res.Warnings, "عدد النطاقات الفرعية مرتفع بشكل غير معتاد.")
		}
		if dot := strings.LastIndex(finalHost, "."); dot > 0 && dot+1 < len(finalHost) {
			tld := finalHost[dot+1:]
			if riskyTLDs[tld] {
				res.Warnings = append(res.Warnings, fmt.Sprintf("نطاق عالي المخاطر (.%s) شائع في الروابط المشبوهة.", tld))
			}
		}
		// Brand keyword impersonation check
		lowerFull := strings.ToLower(res.FinalURL)
		for _, brand := range brandKeywords {
			if strings.Contains(lowerFull, brand) && !strings.HasSuffix(finalHost, brand+".com") && !strings.HasSuffix(finalHost, brand+".sa") && !strings.HasSuffix(finalHost, brand+".gov.sa") && !strings.HasSuffix(finalHost, brand+".net") {
				res.Warnings = append(res.Warnings, fmt.Sprintf("يذكر اسم (%s) على دومين مختلف (%s) — احتمال انتحال/تصيد.", brand, finalHost))
				break
			}
		}
	}

	if res.PhishHit || res.TLSErr != "" || len(res.Warnings) >= 2 {
		if res.PhishHit {
			res.RiskLevel = "danger"
		} else {
			res.RiskLevel = "warn"
		}
	} else if len(res.Warnings) == 1 {
		res.RiskLevel = "warn"
	} else {
		res.RiskLevel = "safe"
	}
	return res
}

func formatLinkCheckReport(r linkInspection) string {
	statusBadge := "✅ *آمن ظاهرياً*"
	switch r.RiskLevel {
	case "danger":
		statusBadge = "🚨 *خطير — تحذير تصيد / رابط ضار*"
	case "warn":
		statusBadge = "⚠️ *مشبوه — انتبه قبل الفتح*"
	}

	var sb strings.Builder
	sb.WriteString("*نتيجة فحص الرابط:*\n")
	sb.WriteString("الحالة: " + statusBadge + "\n\n")
	sb.WriteString(fmt.Sprintf("🔗 *الرابط المفحوص:* %s\n", r.OriginalURL))
	sb.WriteString(fmt.Sprintf("🎯 *الوجهة النهائية:* %s\n", r.FinalURL))

	if len(r.Hops) > 1 {
		sb.WriteString(fmt.Sprintf("🔀 *عدد التحويلات:* %d\n", len(r.Hops)-1))
		for i, h := range r.Hops {
			if i > 5 {
				sb.WriteString("   …\n")
				break
			}
			sb.WriteString(fmt.Sprintf("   %d) %s\n", i+1, h))
		}
	}

	if r.PageTitle != "" {
		sb.WriteString(fmt.Sprintf("📄 *عنوان الصفحة:* %s\n", r.PageTitle))
	}
	if r.HTTPStatus > 0 {
		sb.WriteString(fmt.Sprintf("🌐 *استجابة السيرفر:* HTTP %d\n", r.HTTPStatus))
	}
	if r.TLSValid {
		sb.WriteString(fmt.Sprintf("🔒 *شهادة SSL:* صالحة (%s - تنتهي %s)\n", r.TLSIssuer, r.TLSExpiry))
	}
	if len(r.Warnings) > 0 {
		sb.WriteString("\n*ملاحظات الأمان:*\n")
		for _, w := range r.Warnings {
			sb.WriteString("• " + w + "\n")
		}
	}
	return strings.TrimSpace(sb.String())
}

func extractURLArg(ctx *BotContext, prefixes ...string) string {
	text := strings.TrimSpace(ctx.Text)
	arg := ""
	lower := strings.ToLower(text)
	for _, p := range prefixes {
		if strings.HasPrefix(lower, strings.ToLower(p)) {
			arg = strings.TrimSpace(text[len(p):])
			break
		}
	}

	if arg == "" {
		uMsg := UnwrapMessage(ctx.Event.Message)
		if uMsg != nil && uMsg.GetExtendedTextMessage() != nil && uMsg.GetExtendedTextMessage().GetContextInfo() != nil {
			quoted := UnwrapMessage(uMsg.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage())
			if quoted != nil {
				if quoted.GetConversation() != "" {
					arg = quoted.GetConversation()
				} else if quoted.GetExtendedTextMessage() != nil {
					arg = quoted.GetExtendedTextMessage().GetText()
				} else if quoted.GetImageMessage() != nil {
					arg = quoted.GetImageMessage().GetCaption()
				} else if quoted.GetVideoMessage() != nil {
					arg = quoted.GetVideoMessage().GetCaption()
				}
			}
		}
	}

	found := reURLExtract.FindString(arg)
	if found == "" {
		fields := strings.Fields(arg)
		if len(fields) > 0 && strings.Contains(fields[0], ".") {
			found = fields[0]
		}
	}
	return strings.TrimSpace(found)
}

func shortenURLWithProviders(rawTarget string) (string, error) {
	target := strings.TrimSpace(rawTarget)
	if !strings.HasPrefix(strings.ToLower(target), "http://") && !strings.HasPrefix(strings.ToLower(target), "https://") {
		target = "https://" + target
	}
	pu, err := url.Parse(target)
	if err != nil || pu.Hostname() == "" {
		return "", fmt.Errorf("صيغة الرابط غير صالحة")
	}
	if isPrivateOrLoopbackHost(pu.Hostname()) {
		return "", fmt.Errorf("لا يمكن اختصار رابط داخلي أو محلي")
	}

	client := &http.Client{Timeout: 10 * time.Second}
	encoded := url.QueryEscape(target)
	providers := []string{
		"https://is.gd/create.php?format=simple&url=" + encoded,
		"https://tinyurl.com/api-create.php?url=" + encoded,
		"https://clck.ru/--?url=" + encoded,
	}

	for _, endpoint := range providers {
		req, err := http.NewRequest("GET", endpoint, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		short := strings.TrimSpace(string(bodyBytes))
		if resp.StatusCode == 200 && (strings.HasPrefix(short, "https://") || strings.HasPrefix(short, "http://")) && !strings.ContainsAny(short, " \n\r\t") {
			return short, nil
		}
	}
	return "", fmt.Errorf("تعذر اختصار الرابط حالياً، جرب مرة أخرى")
}

func formatUnshortenReport(r linkInspection) string {
	var sb strings.Builder
	sb.WriteString("🔓 *نتيجة فك اختصار الرابط*\n\n")
	sb.WriteString(fmt.Sprintf("🔗 *الرابط المختصر:* %s\n", r.OriginalURL))
	sb.WriteString(fmt.Sprintf("🎯 *الوجهة الحقيقية:* %s\n", r.FinalURL))
	if r.PageTitle != "" {
		sb.WriteString(fmt.Sprintf("📄 *عنوان الصفحة:* %s\n", r.PageTitle))
	}
	if len(r.Hops) > 1 {
		sb.WriteString(fmt.Sprintf("↪️ *التحويلات (%d):*\n", len(r.Hops)-1))
		for i, hop := range r.Hops {
			sb.WriteString(fmt.Sprintf("  %d. %s\n", i+1, hop))
		}
	}
	if r.PhishHit || r.RiskLevel == "danger" {
		sb.WriteString("\n🚨 *تنبيه أمان:* هذا الرابط يبدو مشبوهاً أو خطيراً!")
	}
	return strings.TrimSpace(sb.String())
}

// HandleShortenURL shortens a long URL using public no-key shortening providers.
func HandleShortenURL(ctx *BotContext) {
	found := extractURLArg(ctx, ".اختصار")
	if found == "" {
		sendMessage(ctx, "أرسل الرابط بعد `.اختصار` أو رد على رسالة فيها رابط بـ `.اختصار`")
		return
	}
	go func() {
		short, err := shortenURLWithProviders(found)
		if err != nil {
			sendMessage(ctx, err.Error())
			return
		}
		sendMessage(ctx, fmt.Sprintf("✂️ *تم اختصار الرابط:*\n%s", short))
	}()
}

// HandleUnshortenURL reveals the true final destination of a shortened URL before clicking it.
func HandleUnshortenURL(ctx *BotContext) {
	found := extractURLArg(ctx, ".فك اختصار")
	if found == "" {
		sendMessage(ctx, "أرسل الرابط بعد `.فك اختصار` أو رد على رسالة فيها رابط بـ `.فك اختصار`")
		return
	}
	go func() {
		report := inspectLink(found)
		sendMessage(ctx, formatUnshortenReport(report))
	}()
}

// HandleLinkCheck inspects a URL (inline or from replied message) for redirects, SSL, and phishing threats.
func HandleLinkCheck(ctx *BotContext) {
	found := extractURLArg(ctx, ".فحص رابط")
	if found == "" {
		sendMessage(ctx, "أرسل الرابط بعد `.فحص رابط` أو رد على رسالة فيها رابط بـ `.فحص رابط`")
		return
	}

	go func() {
		report := inspectLink(found)
		sendMessage(ctx, formatLinkCheckReport(report))
	}()
}
