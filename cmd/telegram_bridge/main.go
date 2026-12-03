package main

import (
	"log"
	"os"
	"strings"

	"whatsapp-bot/internal/telegram"
)

func loadDotEnv(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			k = strings.TrimSpace(k)
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if k != "" && os.Getenv(k) == "" {
				_ = os.Setenv(k, v)
			}
		}
	}
}

func main() {
	loadDotEnv(".env")
	addr := strings.TrimSpace(os.Getenv("TELEGRAM_BRIDGE_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8787"
	}
	log.Fatal(telegram.StartBridgeServer(addr))
}
