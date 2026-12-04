package games

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand"
	"sort"
	"strings"
)

// Piece constants: positive = White, negative = Black
const (
	Empty  int8 = 0
	Pawn   int8 = 1
	Knight int8 = 2
	Bishop int8 = 3
	Rook   int8 = 4
	Queen  int8 = 5
	King   int8 = 6
)

const (
	CastleWK uint8 = 1
	CastleWQ uint8 = 2
	CastleBK uint8 = 4
	CastleBQ uint8 = 8
)

// ChessMove represents a single legal chess move.
type ChessMove struct {
	From  int
	To    int
	Promo int8 // 0 or Queen/Rook/Bishop/Knight (always positive piece type)
}

func (m ChessMove) UCI() string {
	s := SquareName(m.From) + SquareName(m.To)
	switch m.Promo {
	case Queen:
		s += "q"
	case Rook:
		s += "r"
	case Bishop:
		s += "b"
	case Knight:
		s += "n"
	}
	return s
}

// ChessGame holds complete standard Chess state + players + last move highlight.
type ChessGame struct {
	Board       [64]int8
	Turn        int8 // 1 = White, -1 = Black
	Castle      uint8
	EnPassant   int // -1 if none
	HalfMove    int
	FullMove    int
	Mode        string // "ai" or "pvp"
	ELO         int    // target AI ELO (e.g. 400..2400)
	WhiteID     int64
	BlackID     int64
	LastFrom    int
	LastTo      int
	MoveHistory []string
	Status      string // "", "white_win", "black_win", "stalemate", "draw"
}

// NewChessGame initializes a standard starting chess board.
func NewChessGame(mode string, starterID int64) *ChessGame {
	g := &ChessGame{
		Turn:      1,
		Castle:    CastleWK | CastleWQ | CastleBK | CastleBQ,
		EnPassant: -1,
		FullMove:  1,
		Mode:      mode,
		WhiteID:   starterID,
		LastFrom:  -1,
		LastTo:    -1,
	}
	back := [8]int8{Rook, Knight, Bishop, Queen, King, Bishop, Knight, Rook}
	for c := 0; c < 8; c++ {
		g.Board[c] = -back[c]
		g.Board[8+c] = -Pawn
		g.Board[48+c] = Pawn
		g.Board[56+c] = back[c]
	}
	return g
}

func SquareName(sq int) string {
	if sq < 0 || sq >= 64 {
		return ""
	}
	r, c := sq/8, sq%8
	return fmt.Sprintf("%c%c", 'a'+c, '8'-r)
}

func ParseSquare(s string) int {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) != 2 {
		return -1
	}
	c := int(s[0] - 'a')
	r := 8 - int(s[1]-'0')
	if c < 0 || c > 7 || r < 0 || r > 7 {
		return -1
	}
	return r*8 + c
}

func PieceArabicName(p int8) string {
	switch abs8(p) {
	case Pawn:
		return "بيدق"
	case Knight:
		return "حصان"
	case Bishop:
		return "فيل"
	case Rook:
		return "قلعة"
	case Queen:
		return "وزير"
	case King:
		return "ملك"
	default:
		return ""
	}
}

func abs8(x int8) int8 {
	if x < 0 {
		return -x
	}
	return x
}

func (g *ChessGame) clone() ChessGame {
	cp := *g
	cp.MoveHistory = nil
	return cp
}

func (g *ChessGame) findKing(side int8) int {
	target := King * side
	for i := 0; i < 64; i++ {
		if g.Board[i] == target {
			return i
		}
	}
	return -1
}

// IsSquareAttacked reports whether sq is attacked by attackerSide (1 or -1).
func (g *ChessGame) IsSquareAttacked(sq int, attackerSide int8) bool {
	if sq < 0 || sq >= 64 {
		return false
	}
	r, c := sq/8, sq%8

	// Pawn attacks
	pRow := r + int(attackerSide) // White pawns sit at r+1 attacking r; Black pawns sit at r-1 attacking r
	if pRow >= 0 && pRow < 8 {
		for _, dc := range []int{-1, 1} {
			nc := c + dc
			if nc >= 0 && nc < 8 && g.Board[pRow*8+nc] == Pawn*attackerSide {
				return true
			}
		}
	}

	// Knight attacks
	for _, d := range [8][2]int{{-2, -1}, {-2, 1}, {-1, -2}, {-1, 2}, {1, -2}, {1, 2}, {2, -1}, {2, 1}} {
		nr, nc := r+d[0], c+d[1]
		if nr >= 0 && nr < 8 && nc >= 0 && nc < 8 && g.Board[nr*8+nc] == Knight*attackerSide {
			return true
		}
	}

	// King attacks
	for dr := -1; dr <= 1; dr++ {
		for dc := -1; dc <= 1; dc++ {
			if dr == 0 && dc == 0 {
				continue
			}
			nr, nc := r+dr, c+dc
			if nr >= 0 && nr < 8 && nc >= 0 && nc < 8 && g.Board[nr*8+nc] == King*attackerSide {
				return true
			}
		}
	}

	// Orthogonal sliders (Rook / Queen)
	for _, d := range [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
		nr, nc := r+d[0], c+d[1]
		for nr >= 0 && nr < 8 && nc >= 0 && nc < 8 {
			p := g.Board[nr*8+nc]
			if p != Empty {
				if p == Rook*attackerSide || p == Queen*attackerSide {
					return true
				}
				break
			}
			nr += d[0]
			nc += d[1]
		}
	}

	// Diagonal sliders (Bishop / Queen)
	for _, d := range [4][2]int{{-1, -1}, {-1, 1}, {1, -1}, {1, 1}} {
		nr, nc := r+d[0], c+d[1]
		for nr >= 0 && nr < 8 && nc >= 0 && nc < 8 {
			p := g.Board[nr*8+nc]
			if p != Empty {
				if p == Bishop*attackerSide || p == Queen*attackerSide {
					return true
				}
				break
			}
			nr += d[0]
			nc += d[1]
		}
	}
	return false
}

// InCheck returns true if side (1 or -1) currently has its King in check.
func (g *ChessGame) InCheck(side int8) bool {
	kSq := g.findKing(side)
	return g.IsSquareAttacked(kSq, -side)
}

func (g *ChessGame) applyPseudo(m ChessMove) {
	p := g.Board[m.From]
	side := g.Turn
	captured := g.Board[m.To]

	// En passant capture
	if abs8(p) == Pawn && m.To == g.EnPassant && captured == Empty {
		capSq := m.To + int(side)*8
		g.Board[capSq] = Empty
	}

	// Move piece
	g.Board[m.To] = p
	g.Board[m.From] = Empty
	if m.Promo != 0 {
		g.Board[m.To] = m.Promo * side
	}

	// Castling rook move
	if abs8(p) == King {
		if m.From == 60 && m.To == 62 { // White K-side
			g.Board[61] = g.Board[63]
			g.Board[63] = Empty
		} else if m.From == 60 && m.To == 58 { // White Q-side
			g.Board[59] = g.Board[56]
			g.Board[56] = Empty
		} else if m.From == 4 && m.To == 6 { // Black K-side
			g.Board[5] = g.Board[7]
			g.Board[7] = Empty
		} else if m.From == 4 && m.To == 2 { // Black Q-side
			g.Board[3] = g.Board[0]
			g.Board[0] = Empty
		}
		if side == 1 {
			g.Castle &^= CastleWK | CastleWQ
		} else {
			g.Castle &^= CastleBK | CastleBQ
		}
	}

	// Update castling rights on rook move/capture
	clearRook := func(sq int) {
		switch sq {
		case 63:
			g.Castle &^= CastleWK
		case 56:
			g.Castle &^= CastleWQ
		case 7:
			g.Castle &^= CastleBK
		case 0:
			g.Castle &^= CastleBQ
		}
	}
	clearRook(m.From)
	clearRook(m.To)

	// En passant target update
	g.EnPassant = -1
	if abs8(p) == Pawn && (m.To-m.From == 16 || m.From-m.To == 16) {
		g.EnPassant = (m.From + m.To) / 2
	}

	if abs8(p) == Pawn || captured != Empty {
		g.HalfMove = 0
	} else {
		g.HalfMove++
	}
	if side == -1 {
		g.FullMove++
	}
	g.LastFrom = m.From
	g.LastTo = m.To
	g.Turn = -side
}

func (g *ChessGame) pseudoMoves() []ChessMove {
	var moves []ChessMove
	side := g.Turn
	for sq := 0; sq < 64; sq++ {
		p := g.Board[sq]
		if p == Empty || p*side <= 0 {
			continue
		}
		r, c := sq/8, sq%8
		switch abs8(p) {
		case Pawn:
			dir := -int(side) // White moves row -1, Black moves row +1
			startRow := 6
			promoRow := 0
			if side == -1 {
				startRow = 1
				promoRow = 7
			}
			nr := r + dir
			if nr >= 0 && nr < 8 {
				fwd := nr*8 + c
				if g.Board[fwd] == Empty {
					if nr == promoRow {
						moves = append(moves, ChessMove{From: sq, To: fwd, Promo: Queen})
					} else {
						moves = append(moves, ChessMove{From: sq, To: fwd})
						if r == startRow {
							fwd2 := (r + 2*dir)*8 + c
							if g.Board[fwd2] == Empty {
								moves = append(moves, ChessMove{From: sq, To: fwd2})
							}
						}
					}
				}
				for _, dc := range []int{-1, 1} {
					nc := c + dc
					if nc < 0 || nc > 7 {
						continue
					}
					capSq := nr*8 + nc
					target := g.Board[capSq]
					if (target != Empty && target*side < 0) || capSq == g.EnPassant {
						if nr == promoRow {
							moves = append(moves, ChessMove{From: sq, To: capSq, Promo: Queen})
						} else {
							moves = append(moves, ChessMove{From: sq, To: capSq})
						}
					}
				}
			}

		case Knight:
			for _, d := range [8][2]int{{-2, -1}, {-2, 1}, {-1, -2}, {-1, 2}, {1, -2}, {1, 2}, {2, -1}, {2, 1}} {
				nr, nc := r+d[0], c+d[1]
				if nr >= 0 && nr < 8 && nc >= 0 && nc < 8 {
					to := nr*8 + nc
					if g.Board[to]*side <= 0 {
						moves = append(moves, ChessMove{From: sq, To: to})
					}
				}
			}

		case Bishop, Rook, Queen:
			var dirs [][2]int
			if abs8(p) != Rook {
				dirs = append(dirs, [2]int{-1, -1}, [2]int{-1, 1}, [2]int{1, -1}, [2]int{1, 1})
			}
			if abs8(p) != Bishop {
				dirs = append(dirs, [2]int{-1, 0}, [2]int{1, 0}, [2]int{0, -1}, [2]int{0, 1})
			}
			for _, d := range dirs {
				nr, nc := r+d[0], c+d[1]
				for nr >= 0 && nr < 8 && nc >= 0 && nc < 8 {
					to := nr*8 + nc
					target := g.Board[to]
					if target == Empty {
						moves = append(moves, ChessMove{From: sq, To: to})
					} else {
						if target*side < 0 {
							moves = append(moves, ChessMove{From: sq, To: to})
						}
						break
					}
					nr += d[0]
					nc += d[1]
				}
			}

		case King:
			for dr := -1; dr <= 1; dr++ {
				for dc := -1; dc <= 1; dc++ {
					if dr == 0 && dc == 0 {
						continue
					}
					nr, nc := r+dr, c+dc
					if nr >= 0 && nr < 8 && nc >= 0 && nc < 8 {
						to := nr*8 + nc
						if g.Board[to]*side <= 0 {
							moves = append(moves, ChessMove{From: sq, To: to})
						}
					}
				}
			}
			// Castling
			if !g.InCheck(side) {
				if side == 1 && sq == 60 {
					if g.Castle&CastleWK != 0 && g.Board[61] == Empty && g.Board[62] == Empty && g.Board[63] == Rook &&
						!g.IsSquareAttacked(61, -1) && !g.IsSquareAttacked(62, -1) {
						moves = append(moves, ChessMove{From: 60, To: 62})
					}
					if g.Castle&CastleWQ != 0 && g.Board[59] == Empty && g.Board[58] == Empty && g.Board[57] == Empty && g.Board[56] == Rook &&
						!g.IsSquareAttacked(59, -1) && !g.IsSquareAttacked(58, -1) {
						moves = append(moves, ChessMove{From: 60, To: 58})
					}
				} else if side == -1 && sq == 4 {
					if g.Castle&CastleBK != 0 && g.Board[5] == Empty && g.Board[6] == Empty && g.Board[7] == -Rook &&
						!g.IsSquareAttacked(5, 1) && !g.IsSquareAttacked(6, 1) {
						moves = append(moves, ChessMove{From: 4, To: 6})
					}
					if g.Castle&CastleBQ != 0 && g.Board[3] == Empty && g.Board[2] == Empty && g.Board[1] == Empty && g.Board[0] == -Rook &&
						!g.IsSquareAttacked(3, 1) && !g.IsSquareAttacked(2, 1) {
						moves = append(moves, ChessMove{From: 4, To: 2})
					}
				}
			}
		}
	}
	return moves
}

// LegalMoves returns all legal moves for the side to move.
func (g *ChessGame) LegalMoves() []ChessMove {
	pseudo := g.pseudoMoves()
	legal := make([]ChessMove, 0, len(pseudo))
	side := g.Turn
	for _, m := range pseudo {
		cp := g.clone()
		cp.applyPseudo(m)
		if !cp.InCheck(side) {
			legal = append(legal, m)
		}
	}
	return legal
}

// LegalFromSquares returns sorted squares that hold a piece with >=1 legal move.
func (g *ChessGame) LegalFromSquares() []int {
	moves := g.LegalMoves()
	seen := make(map[int]bool)
	var out []int
	for _, m := range moves {
		if !seen[m.From] {
			seen[m.From] = true
			out = append(out, m.From)
		}
	}
	sort.Ints(out)
	return out
}

// LegalMovesFrom returns all legal moves starting from square sq.
func (g *ChessGame) LegalMovesFrom(sq int) []ChessMove {
	var out []ChessMove
	for _, m := range g.LegalMoves() {
		if m.From == sq {
			out = append(out, m)
		}
	}
	return out
}

// MakeMove validates and executes move m, updating game Status.
func (g *ChessGame) MakeMove(m ChessMove) bool {
	if g.Status != "" {
		return false
	}
	for _, lm := range g.LegalMoves() {
		if lm.From == m.From && lm.To == m.To {
			if lm.Promo != 0 && m.Promo == 0 {
				m.Promo = lm.Promo
			}
			g.applyPseudo(m)
			g.MoveHistory = append(g.MoveHistory, m.UCI())
			g.updateStatus()
			return true
		}
	}
	return false
}

// PlayUCI parses e.g. "e2e4" or "e2 e4" and executes it if legal.
func (g *ChessGame) PlayUCI(raw string) bool {
	s := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), " ", ""))
	if len(s) < 4 {
		return false
	}
	from := ParseSquare(s[0:2])
	to := ParseSquare(s[2:4])
	if from < 0 || to < 0 {
		return false
	}
	var promo int8
	if len(s) >= 5 {
		switch s[4] {
		case 'q':
			promo = Queen
		case 'r':
			promo = Rook
		case 'b':
			promo = Bishop
		case 'n':
			promo = Knight
		}
	}
	return g.MakeMove(ChessMove{From: from, To: to, Promo: promo})
}

func (g *ChessGame) updateStatus() {
	if len(g.LegalMoves()) == 0 {
		if g.InCheck(g.Turn) {
			if g.Turn == 1 {
				g.Status = "black_win"
			} else {
				g.Status = "white_win"
			}
		} else {
			g.Status = "stalemate"
		}
		return
	}
	if g.HalfMove >= 100 || g.insufficientMaterial() {
		g.Status = "draw"
	}
}

func (g *ChessGame) insufficientMaterial() bool {
	var minorCount int
	for _, p := range g.Board {
		ap := abs8(p)
		if ap == Pawn || ap == Rook || ap == Queen {
			return false
		}
		if ap == Knight || ap == Bishop {
			minorCount++
		}
	}
	return minorCount <= 1
}

// --- Alpha-Beta Tactical Chess AI ---

var pieceVals = [7]int{0, 100, 320, 330, 500, 900, 20000}

var pawnPST = [64]int{
	0, 0, 0, 0, 0, 0, 0, 0,
	50, 50, 50, 50, 50, 50, 50, 50,
	10, 10, 20, 30, 30, 20, 10, 10,
	5, 5, 10, 25, 25, 10, 5, 5,
	0, 0, 0, 20, 20, 0, 0, 0,
	5, -5, -10, 0, 0, -10, -5, 5,
	5, 10, 10, -20, -20, 10, 10, 5,
	0, 0, 0, 0, 0, 0, 0, 0,
}

var knightPST = [64]int{
	-50, -40, -30, -30, -30, -30, -40, -50,
	-40, -20, 0, 0, 0, 0, -20, -40,
	-30, 0, 10, 15, 15, 10, 0, -30,
	-30, 5, 15, 20, 20, 15, 5, -30,
	-30, 0, 15, 20, 20, 15, 0, -30,
	-30, 5, 10, 15, 15, 10, 5, -30,
	-40, -20, 0, 5, 5, 0, -20, -40,
	-50, -40, -30, -30, -30, -30, -40, -50,
}

func (g *ChessGame) evaluate() int {
	score := 0
	for sq := 0; sq < 64; sq++ {
		p := g.Board[sq]
		if p == Empty {
			continue
		}
		ap := abs8(p)
		val := pieceVals[ap]
		pstIdx := sq
		if p < 0 {
			pstIdx = (7-sq/8)*8 + sq%8
		}
		switch ap {
		case Pawn:
			val += pawnPST[pstIdx]
		case Knight:
			val += knightPST[pstIdx]
		case Bishop, Queen:
			r, c := sq/8, sq%8
			if r >= 2 && r <= 5 && c >= 2 && c <= 5 {
				val += 15
			}
		}
		if p > 0 {
			score += val
		} else {
			score -= val
		}
	}
	return score * int(g.Turn)
}

func (g *ChessGame) scoreMove(m ChessMove) int {
	s := 0
	if capP := g.Board[m.To]; capP != Empty {
		s += 10*pieceVals[abs8(capP)] - pieceVals[abs8(g.Board[m.From])]
	}
	if m.Promo != 0 {
		s += pieceVals[m.Promo]
	}
	return s
}

func (g *ChessGame) alphaBeta(depth, alpha, beta int) int {
	moves := g.LegalMoves()
	if len(moves) == 0 {
		if g.InCheck(g.Turn) {
			return -100000 - depth
		}
		return 0
	}
	if depth == 0 {
		return g.evaluate()
	}

	sort.Slice(moves, func(i, j int) bool {
		return g.scoreMove(moves[i]) > g.scoreMove(moves[j])
	})

	for _, m := range moves {
		cp := g.clone()
		cp.applyPseudo(m)
		val := -cp.alphaBeta(depth-1, -beta, -alpha)
		if val >= beta {
			return beta
		}
		if val > alpha {
			alpha = val
		}
	}
	return alpha
}

// BestMove returns the strongest move using alpha-beta search at given depth (recommended: 3).
func (g *ChessGame) BestMove(depth int) (ChessMove, bool) {
	if depth < 1 {
		depth = 3
	}
	moves := g.LegalMoves()
	if len(moves) == 0 {
		return ChessMove{}, false
	}
	sort.Slice(moves, func(i, j int) bool {
		return g.scoreMove(moves[i]) > g.scoreMove(moves[j])
	})
	bestMove := moves[0]
	alpha := -999999
	beta := 999999
	for _, m := range moves {
		cp := g.clone()
		cp.applyPseudo(m)
		val := -cp.alphaBeta(depth-1, -beta, -alpha)
		if val > alpha {
			alpha = val
			bestMove = m
		}
	}
	return bestMove, true
}

// DifficultyLabelForELO returns a concise Arabic difficulty label for a given ELO rating.
func DifficultyLabelForELO(elo int) string {
	switch {
	case elo < 700:
		return "مبتدئ"
	case elo < 1100:
		return "متوسط"
	case elo < 1500:
		return "متقدم"
	case elo < 1900:
		return "خبير"
	default:
		return "أستاذ"
	}
}

// BestMoveForELO selects an AI move scaled to the requested ELO rating (300..2500).
func (g *ChessGame) BestMoveForELO(elo int) (ChessMove, bool) {
	if elo <= 0 {
		elo = g.ELO
	}
	if elo <= 0 {
		elo = 1200
	}
	moves := g.LegalMoves()
	if len(moves) == 0 {
		return ChessMove{}, false
	}
	sort.Slice(moves, func(i, j int) bool {
		return g.scoreMove(moves[i]) > g.scoreMove(moves[j])
	})

	depth := 3
	window := 0
	randomChance := 0
	switch {
	case elo < 700:
		depth = 1
		window = 280
		randomChance = 35
	case elo < 1100:
		depth = 2
		window = 130
		randomChance = 15
	case elo < 1500:
		depth = 2
		window = 45
	case elo < 1900:
		depth = 3
		window = 15
	default:
		depth = 4
		window = 0
	}

	if randomChance > 0 && rand.Intn(100) < randomChance {
		return moves[rand.Intn(len(moves))], true
	}

	type scoredMove struct {
		m   ChessMove
		val int
	}
	var scored []scoredMove
	bestVal := -999999
	for _, m := range moves {
		cp := g.clone()
		cp.applyPseudo(m)
		val := -cp.alphaBeta(depth-1, -999999, 999999)
		scored = append(scored, scoredMove{m: m, val: val})
		if val > bestVal {
			bestVal = val
		}
	}
	if window <= 0 {
		for _, s := range scored {
			if s.val == bestVal {
				return s.m, true
			}
		}
	}
	var pool []ChessMove
	for _, s := range scored {
		if bestVal-s.val <= window {
			pool = append(pool, s.m)
		}
	}
	if len(pool) == 0 {
		return moves[0], true
	}
	return pool[rand.Intn(len(pool))], true
}

// --- High-Resolution Tournament Board PNG Renderer (Zero Emojis) ---

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, col color.RGBA) {
	b := img.Bounds()
	for y := y0; y < y1; y++ {
		if y < b.Min.Y || y >= b.Max.Y {
			continue
		}
		for x := x0; x < x1; x++ {
			if x < b.Min.X || x >= b.Max.X {
				continue
			}
			img.SetRGBA(x, y, col)
		}
	}
}

func fillCircle(img *image.RGBA, cx, cy, rad float64, col color.RGBA) {
	minX := int(math.Floor(cx - rad))
	maxX := int(math.Ceil(cx + rad))
	minY := int(math.Floor(cy - rad))
	maxY := int(math.Ceil(cy + rad))
	b := img.Bounds()
	for y := minY; y <= maxY; y++ {
		if y < b.Min.Y || y >= b.Max.Y {
			continue
		}
		for x := minX; x <= maxX; x++ {
			if x < b.Min.X || x >= b.Max.X {
				continue
			}
			dx, dy := float64(x)-cx, float64(y)-cy
			if dx*dx+dy*dy <= rad*rad {
				img.SetRGBA(x, y, col)
			}
		}
	}
}

func fillPoly(img *image.RGBA, pts [][2]float64, col color.RGBA) {
	if len(pts) < 3 {
		return
	}
	minY, maxY := pts[0][1], pts[0][1]
	for _, p := range pts {
		if p[1] < minY {
			minY = p[1]
		}
		if p[1] > maxY {
			maxY = p[1]
		}
	}
	for y := int(math.Floor(minY)); y <= int(math.Ceil(maxY)); y++ {
		var xs []float64
		n := len(pts)
		for i := 0; i < n; i++ {
			p1, p2 := pts[i], pts[(i+1)%n]
			if (p1[1] <= float64(y) && p2[1] > float64(y)) || (p2[1] <= float64(y) && p1[1] > float64(y)) {
				x := p1[0] + (float64(y)-p1[1])*(p2[0]-p1[0])/(p2[1]-p1[1])
				xs = append(xs, x)
			}
		}
		sort.Float64s(xs)
		for i := 0; i+1 < len(xs); i += 2 {
			fillRect(img, int(math.Round(xs[i])), y, int(math.Round(xs[i+1]))+1, y+1, col)
		}
	}
}

func drawChessPiece(img *image.RGBA, piece int8, ox, oy, sq int) {
	ap := abs8(piece)
	isWhite := piece > 0
	fill := color.RGBA{248, 248, 248, 255}
	outline := color.RGBA{28, 28, 28, 255}
	if !isWhite {
		fill = color.RGBA{34, 34, 38, 255}
		outline = color.RGBA{235, 235, 235, 255}
	}

	drawLayer := func(col color.RGBA, pad float64) {
		cx := float64(ox) + float64(sq)/2.0
		s := float64(sq)
		baseY := float64(oy) + s*0.86 + pad

		switch ap {
		case Pawn:
			fillCircle(img, cx, float64(oy)+s*0.33, s*0.14+pad, col)
			fillPoly(img, [][2]float64{
				{cx - s*0.11 - pad, float64(oy) + s*0.44},
				{cx + s*0.11 + pad, float64(oy) + s*0.44},
				{cx + s*0.24 + pad, baseY - s*0.08},
				{cx - s*0.24 - pad, baseY - s*0.08},
			}, col)
			fillRect(img, int(cx-s*0.28-pad), int(baseY-s*0.10), int(cx+s*0.28+pad), int(baseY), col)

		case Rook:
			fillRect(img, int(cx-s*0.24-pad), int(float64(oy)+s*0.20-pad), int(cx-s*0.12+pad), int(float64(oy)+s*0.34), col)
			fillRect(img, int(cx-s*0.06-pad), int(float64(oy)+s*0.20-pad), int(cx+s*0.06+pad), int(float64(oy)+s*0.34), col)
			fillRect(img, int(cx+s*0.12-pad), int(float64(oy)+s*0.20-pad), int(cx+s*0.24+pad), int(float64(oy)+s*0.34), col)
			fillRect(img, int(cx-s*0.24-pad), int(float64(oy)+s*0.30-pad), int(cx+s*0.24+pad), int(float64(oy)+s*0.42), col)
			fillPoly(img, [][2]float64{
				{cx - s*0.18 - pad, float64(oy) + s*0.42},
				{cx + s*0.18 + pad, float64(oy) + s*0.42},
				{cx + s*0.24 + pad, baseY - s*0.08},
				{cx - s*0.24 - pad, baseY - s*0.08},
			}, col)
			fillRect(img, int(cx-s*0.30-pad), int(baseY-s*0.10), int(cx+s*0.30+pad), int(baseY), col)

		case Knight:
			fillPoly(img, [][2]float64{
				{cx - s*0.05, float64(oy) + s*0.18 - pad},
				{cx + s*0.22 + pad, float64(oy) + s*0.30},
				{cx + s*0.28 + pad, float64(oy) + s*0.48},
				{cx + s*0.08, float64(oy) + s*0.46},
				{cx + s*0.22 + pad, baseY - s*0.08},
				{cx - s*0.24 - pad, baseY - s*0.08},
				{cx - s*0.20 - pad, float64(oy) + s*0.40},
			}, col)
			fillRect(img, int(cx-s*0.29-pad), int(baseY-s*0.10), int(cx+s*0.29+pad), int(baseY), col)

		case Bishop:
			fillCircle(img, cx, float64(oy)+s*0.18, s*0.06+pad, col)
			fillPoly(img, [][2]float64{
				{cx, float64(oy) + s*0.22 - pad},
				{cx + s*0.17 + pad, float64(oy) + s*0.44},
				{cx + s*0.12 + pad, float64(oy) + s*0.58},
				{cx + s*0.24 + pad, baseY - s*0.08},
				{cx - s*0.24 - pad, baseY - s*0.08},
				{cx - s*0.12 - pad, float64(oy) + s*0.58},
				{cx - s*0.17 - pad, float64(oy) + s*0.44},
			}, col)
			fillRect(img, int(cx-s*0.29-pad), int(baseY-s*0.10), int(cx+s*0.29+pad), int(baseY), col)

		case Queen:
			for _, px := range []float64{-0.26, -0.13, 0, 0.13, 0.26} {
				fillCircle(img, cx+s*px, float64(oy)+s*0.24, s*0.045+pad, col)
			}
			fillPoly(img, [][2]float64{
				{cx - s*0.26 - pad, float64(oy) + s*0.27},
				{cx - s*0.13, float64(oy) + s*0.48},
				{cx, float64(oy) + s*0.26 - pad},
				{cx + s*0.13, float64(oy) + s*0.48},
				{cx + s*0.26 + pad, float64(oy) + s*0.27},
				{cx + s*0.22 + pad, baseY - s*0.08},
				{cx - s*0.22 - pad, baseY - s*0.08},
			}, col)
			fillRect(img, int(cx-s*0.30-pad), int(baseY-s*0.10), int(cx+s*0.30+pad), int(baseY), col)

		case King:
			fillRect(img, int(cx-s*0.045-pad), int(float64(oy)+s*0.12-pad), int(cx+s*0.045+pad), int(float64(oy)+s*0.34), col)
			fillRect(img, int(cx-s*0.13-pad), int(float64(oy)+s*0.18-pad), int(cx+s*0.13+pad), int(float64(oy)+s*0.26+pad), col)
			fillPoly(img, [][2]float64{
				{cx - s*0.24 - pad, float64(oy) + s*0.36},
				{cx + s*0.24 + pad, float64(oy) + s*0.36},
				{cx + s*0.22 + pad, baseY - s*0.08},
				{cx - s*0.22 - pad, baseY - s*0.08},
			}, col)
			fillRect(img, int(cx-s*0.30-pad), int(baseY-s*0.10), int(cx+s*0.30+pad), int(baseY), col)
		}
	}

	drawLayer(outline, 2.5)
	drawLayer(fill, 0)
}

var glyph5x7 = map[rune][7]uint8{
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0E},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x06, 0x08, 0x10, 0x1F},
	'3': {0x1E, 0x01, 0x01, 0x0E, 0x01, 0x01, 0x1E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x0E, 0x10, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
}

func drawGlyph(img *image.RGBA, ch rune, ox, oy, scale int, col color.RGBA) {
	pat, ok := glyph5x7[ch]
	if !ok {
		return
	}
	for row := 0; row < 7; row++ {
		for bit := 0; bit < 5; bit++ {
			if (pat[row]>>(4-bit))&1 == 1 {
				fillRect(img, ox+bit*scale, oy+row*scale, ox+(bit+1)*scale, oy+(row+1)*scale, col)
			}
		}
	}
}

// RenderBoardPNG renders the current Chess position as a crisp 680x680 tournament PNG with coordinates.
func (g *ChessGame) RenderBoardPNG() ([]byte, error) {
	const margin = 20
	const sqSize = 80
	const total = margin*2 + sqSize*8

	img := image.NewRGBA(image.Rect(0, 0, total, total))
	fillRect(img, 0, 0, total, total, color.RGBA{32, 34, 37, 255})

	light := color.RGBA{238, 238, 210, 255}
	dark := color.RGBA{118, 150, 86, 255}
	hiLight := color.RGBA{246, 246, 105, 255}
	hiDark := color.RGBA{186, 202, 68, 255}
	checkRed := color.RGBA{215, 65, 65, 255}

	checkKingSq := -1
	if g.InCheck(g.Turn) {
		checkKingSq = g.findKing(g.Turn)
	}

	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			sq := r*8 + c
			isLight := (r+c)%2 == 0
			col := dark
			if isLight {
				col = light
			}
			if sq == g.LastFrom || sq == g.LastTo {
				if isLight {
					col = hiLight
				} else {
					col = hiDark
				}
			}
			if sq == checkKingSq {
				col = checkRed
			}
			ox := margin + c*sqSize
			oy := margin + r*sqSize
			fillRect(img, ox, oy, ox+sqSize, oy+sqSize, col)
			if p := g.Board[sq]; p != Empty {
				drawChessPiece(img, p, ox, oy, sqSize)
			}
		}
	}

	coordCol := color.RGBA{210, 214, 220, 255}
	for c := 0; c < 8; c++ {
		ch := rune('A' + c)
		x := margin + c*sqSize + sqSize/2 - 5
		drawGlyph(img, ch, x, total-margin+3, 2, coordCol)
		drawGlyph(img, ch, x, 3, 2, coordCol)
	}
	for r := 0; r < 8; r++ {
		ch := rune('8' - r)
		y := margin + r*sqSize + sqSize/2 - 7
		drawGlyph(img, ch, 5, y, 2, coordCol)
		drawGlyph(img, ch, total-margin+5, y, 2, coordCol)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
