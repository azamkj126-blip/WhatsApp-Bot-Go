package telegram

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"whatsapp-bot/internal/games"
)

const playersStorePath = "telegram_players.json"

var reValidPlayerName = regexp.MustCompile(`^[a-zA-Z0-9_]{3,20}$`)

// PlayerProfile persists a player's chosen username, chat ID, and game stats.
type PlayerProfile struct {
	UserID      int64  `json:"user_id"`
	ChatID      int64  `json:"chat_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	ChessELO    int    `json:"chess_elo"`
}

// OnlineRoom tracks an active 2-player online Chess or X-O match on the bot.
type OnlineRoom struct {
	Code        string
	GameType    string // "chess" or "xo"
	HostID      int64
	HostChatID  int64
	HostMsgID   int64
	HostName    string
	GuestID     int64
	GuestChatID int64
	GuestMsgID  int64
	GuestName   string
	Chess       *games.ChessGame
	XO          *games.XOGame
}

type playerStore struct {
	mu      sync.RWMutex
	players map[int64]PlayerProfile
	rooms   map[string]*OnlineRoom
}

var globalPlayers = newPlayerStore()

func newPlayerStore() *playerStore {
	ps := &playerStore{
		players: make(map[int64]PlayerProfile),
		rooms:   make(map[string]*OnlineRoom),
	}
	ps.load()
	return ps
}

func (ps *playerStore) load() {
	raw, err := os.ReadFile(playersStorePath)
	if err != nil {
		return
	}
	var list []PlayerProfile
	if err := json.Unmarshal(raw, &list); err != nil {
		return
	}
	for _, p := range list {
		if p.UserID != 0 {
			ps.players[p.UserID] = p
		}
	}
}

func (ps *playerStore) saveLocked() {
	list := make([]PlayerProfile, 0, len(ps.players))
	for _, p := range ps.players {
		list = append(list, p)
	}
	if b, err := json.MarshalIndent(list, "", "  "); err == nil {
		_ = os.WriteFile(playersStorePath, b, 0644)
	}
}

func (ps *playerStore) TouchChat(userID, chatID int64, displayName string) {
	if userID == 0 || chatID == 0 {
		return
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p, ok := ps.players[userID]
	if !ok {
		p = PlayerProfile{UserID: userID, ChatID: chatID, DisplayName: displayName, ChessELO: 1200}
		ps.players[userID] = p
		ps.saveLocked()
		return
	}
	changed := false
	if p.ChatID != chatID {
		p.ChatID = chatID
		changed = true
	}
	if displayName != "" && p.DisplayName != displayName {
		p.DisplayName = displayName
		changed = true
	}
	if changed {
		ps.players[userID] = p
		ps.saveLocked()
	}
}

func (ps *playerStore) SetUsername(userID, chatID int64, raw string) (PlayerProfile, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if !reValidPlayerName.MatchString(clean) {
		return PlayerProfile{}, fmt.Errorf("اسم المستخدم يجب أن يكون بالإنجليزية (3 إلى 20 حرفاً أو أرقاماً أو _)")
	}
	low := strings.ToLower(clean)

	ps.mu.Lock()
	defer ps.mu.Unlock()
	for uid, p := range ps.players {
		if uid != userID && strings.EqualFold(p.Username, low) {
			return PlayerProfile{}, fmt.Errorf("هذا اليوزرنيم (%s) محجوز للاعب آخر، اختر اسماً مختلفاً", clean)
		}
	}
	p := ps.players[userID]
	p.UserID = userID
	if chatID != 0 {
		p.ChatID = chatID
	}
	p.Username = low
	if p.DisplayName == "" {
		p.DisplayName = clean
	}
	if p.ChessELO == 0 {
		p.ChessELO = 1200
	}
	ps.players[userID] = p
	ps.saveLocked()
	return p, nil
}

func (ps *playerStore) Get(userID int64) (PlayerProfile, bool) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	p, ok := ps.players[userID]
	return p, ok
}

func (ps *playerStore) FindByUsername(raw string) (PlayerProfile, bool) {
	low := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
	if low == "" {
		return PlayerProfile{}, false
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	for _, p := range ps.players {
		if strings.EqualFold(p.Username, low) {
			return p, true
		}
	}
	return PlayerProfile{}, false
}

func generateRoomCode() string {
	const chars = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b)
}

func (ps *playerStore) CreateRoom(gameType string, hostID, hostChatID int64, hostName string) *OnlineRoom {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	code := generateRoomCode()
	for ps.rooms[code] != nil {
		code = generateRoomCode()
	}
	room := &OnlineRoom{
		Code:       code,
		GameType:   gameType,
		HostID:     hostID,
		HostChatID: hostChatID,
		HostName:   hostName,
	}
	if gameType == "chess" {
		room.Chess = games.NewChessGame("pvp", hostID)
	} else {
		room.XO = games.NewXOGame("pvp", hostID)
	}
	ps.rooms[code] = room
	return room
}

func (ps *playerStore) GetRoom(code string) *OnlineRoom {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.rooms[strings.ToUpper(strings.TrimSpace(code))]
}
