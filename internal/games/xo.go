package games

import "math/rand"

// XOGame represents an interactive 3x3 Tic-Tac-Toe game with configurable AI difficulty or 2-player PvP.
type XOGame struct {
	Board      [9]string // "", "X", "O"
	Turn       string    // "X" or "O"
	Mode       string    // "ai" or "pvp"
	Difficulty string    // "easy", "medium", "hard"
	PlayerX    int64
	PlayerO    int64
	Winner     string // "", "X", "O", "draw"
	WinLine    [3]int
}

var xoWinLines = [8][3]int{
	{0, 1, 2}, {3, 4, 5}, {6, 7, 8},
	{0, 3, 6}, {1, 4, 7}, {2, 5, 8},
	{0, 4, 8}, {2, 4, 6},
}

// NewXOGame starts a new Tic-Tac-Toe match ("ai" or "pvp").
func NewXOGame(mode string, starterID int64) *XOGame {
	return &XOGame{
		Turn:    "X",
		Mode:    mode,
		PlayerX: starterID,
		WinLine: [3]int{-1, -1, -1},
	}
}

// Play places the current player's mark at pos (0..8). Returns false if illegal or finished.
func (g *XOGame) Play(pos int) bool {
	if g.Winner != "" || pos < 0 || pos >= 9 || g.Board[pos] != "" {
		return false
	}
	g.Board[pos] = g.Turn
	g.evaluateState()
	if g.Winner == "" {
		if g.Turn == "X" {
			g.Turn = "O"
		} else {
			g.Turn = "X"
		}
	}
	return true
}

func (g *XOGame) evaluateState() {
	for _, line := range xoWinLines {
		a, b, c := g.Board[line[0]], g.Board[line[1]], g.Board[line[2]]
		if a != "" && a == b && b == c {
			g.Winner = a
			g.WinLine = line
			return
		}
	}
	for _, cell := range g.Board {
		if cell == "" {
			return
		}
	}
	g.Winner = "draw"
}

func xoCheckWinner(b *[9]string) string {
	for _, line := range xoWinLines {
		if b[line[0]] != "" && b[line[0]] == b[line[1]] && b[line[1]] == b[line[2]] {
			return b[line[0]]
		}
	}
	for _, c := range b {
		if c == "" {
			return ""
		}
	}
	return "draw"
}

func minimaxXO(b *[9]string, depth int, isMax bool, aiMark, humanMark string) int {
	w := xoCheckWinner(b)
	if w == aiMark {
		return 10 - depth
	}
	if w == humanMark {
		return depth - 10
	}
	if w == "draw" {
		return 0
	}

	if isMax {
		best := -100
		for i := 0; i < 9; i++ {
			if b[i] == "" {
				b[i] = aiMark
				val := minimaxXO(b, depth+1, false, aiMark, humanMark)
				b[i] = ""
				if val > best {
					best = val
				}
			}
		}
		return best
	}
	best := 100
	for i := 0; i < 9; i++ {
		if b[i] == "" {
			b[i] = humanMark
			val := minimaxXO(b, depth+1, true, aiMark, humanMark)
			b[i] = ""
			if val < best {
				best = val
			}
		}
	}
	return best
}

// BestAIMove computes an AI move scaled by g.Difficulty ("easy", "medium", "hard").
func (g *XOGame) BestAIMove() int {
	if g.Winner != "" {
		return -1
	}
	var avail []int
	for i := 0; i < 9; i++ {
		if g.Board[i] == "" {
			avail = append(avail, i)
		}
	}
	if len(avail) == 0 {
		return -1
	}
	switch g.Difficulty {
	case "easy":
		if rand.Intn(100) < 75 {
			return avail[rand.Intn(len(avail))]
		}
	case "medium":
		if rand.Intn(100) < 40 {
			return avail[rand.Intn(len(avail))]
		}
	}
	aiMark := g.Turn
	humanMark := "X"
	if aiMark == "X" {
		humanMark = "O"
	}
	bestScore := -100
	var bestMoves []int
	b := g.Board
	for i := 0; i < 9; i++ {
		if b[i] == "" {
			b[i] = aiMark
			score := minimaxXO(&b, 0, false, aiMark, humanMark)
			b[i] = ""
			if score > bestScore {
				bestScore = score
				bestMoves = []int{i}
			} else if score == bestScore {
				bestMoves = append(bestMoves, i)
			}
		}
	}
	if len(bestMoves) == 0 {
		return -1
	}
	return bestMoves[rand.Intn(len(bestMoves))]
}
