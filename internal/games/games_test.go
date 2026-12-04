package games

import (
	"bytes"
	"image/png"
	"testing"
)

func TestXOWinAndMinimaxNeverLoses(t *testing.T) {
	// Test X win on top row
	g := NewXOGame("2p", 1)
	if !g.Play(0) || !g.Play(3) || !g.Play(1) || !g.Play(4) || !g.Play(2) {
		t.Fatalf("expected valid moves")
	}
	if g.Winner != "X" {
		t.Fatalf("expected winner X, got %q", g.Winner)
	}
	if g.Play(5) {
		t.Fatalf("expected no moves allowed after win")
	}

	// Test Minimax AI (O) never loses against every possible X opening
	for firstMove := 0; firstMove < 9; firstMove++ {
		sim := NewXOGame("ai", 1)
		if !sim.Play(firstMove) {
			t.Fatalf("failed first move %d", firstMove)
		}
		// Play out greedy X moves vs optimal AI O
		for sim.Winner == "" {
			if sim.Turn == "O" {
				ai := sim.BestAIMove()
				if ai < 0 || !sim.Play(ai) {
					t.Fatalf("AI returned invalid move %d", ai)
				}
			} else {
				played := false
				for i := 0; i < 9; i++ {
					if sim.Board[i] == "" && sim.Play(i) {
						played = true
						break
					}
				}
				if !played {
					break
				}
			}
		}
		if sim.Winner == "X" {
			t.Fatalf("Minimax AI lost against opening %d", firstMove)
		}
	}
}

func TestChessLegalMovesSpecialsCheckmateAndPNG(t *testing.T) {
	// 1. Fool's Mate (checkmate in 2 moves)
	g := NewChessGame("2p", 1)
	moves := []string{"f2f3", "e7e5", "g2g4", "d8h4"}
	for _, uci := range moves {
		if !g.PlayUCI(uci) {
			t.Fatalf("expected legal move %s", uci)
		}
	}
	if g.Status == "playing" {
		t.Fatalf("expected checkmate status after Fool's Mate, got %q", g.Status)
	}
	if !g.InCheck(g.Turn) {
		t.Fatalf("expected white king to be in check")
	}

	// 2. Castling kingside (White)
	c := NewChessGame("2p", 1)
	castleSeq := []string{"e2e4", "e7e5", "g1f3", "b8c6", "f1c4", "g8f6", "e1g1"}
	for _, uci := range castleSeq {
		if !c.PlayUCI(uci) {
			t.Fatalf("expected legal castling setup move %s", uci)
		}
	}

	// 3. En Passant
	ep := NewChessGame("2p", 1)
	epSeq := []string{"e2e4", "a7a6", "e4e5", "d7d5", "e5d6"}
	for _, uci := range epSeq {
		if !ep.PlayUCI(uci) {
			t.Fatalf("expected legal en passant sequence move %s", uci)
		}
	}

	// 4. Promotion
	pr := NewChessGame("2p", 1)
	prSeq := []string{"a2a4", "b7b5", "a4b5", "a7a6", "b5a6", "b8c6", "a6a7", "c6b8", "a7b8q"}
	for _, uci := range prSeq {
		if !pr.PlayUCI(uci) {
			t.Fatalf("expected legal promotion sequence move %s", uci)
		}
	}

	// 5. Depth-3 BestMove and PNG rendering
	aiGame := NewChessGame("ai", 1)
	if !aiGame.PlayUCI("e2e4") {
		t.Fatalf("expected e2e4 to be legal")
	}
	m, ok := aiGame.BestMove(3)
	if !ok {
		t.Fatalf("expected BestMove(3) to return a legal move")
	}
	if !aiGame.MakeMove(m) {
		t.Fatalf("expected BestMove result to be playable")
	}

	// 6. ELO-scaled Chess AI
	for _, elo := range []int{500, 1200, 2000} {
		eg := NewChessGame("ai", 1)
		eg.ELO = elo
		if !eg.PlayUCI("e2e4") {
			t.Fatalf("expected e2e4 legal")
		}
		em, ok := eg.BestMoveForELO(elo)
		if !ok || !eg.MakeMove(em) {
			t.Fatalf("expected legal BestMoveForELO(%d)", elo)
		}
	}

	pngData, err := aiGame.RenderBoardPNG()
	if err != nil {
		t.Fatalf("RenderBoardPNG error: %v", err)
	}
	if len(pngData) < 1000 {
		t.Fatalf("expected substantial PNG output, got %d bytes", len(pngData))
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(pngData))
	if err != nil {
		t.Fatalf("invalid PNG output: %v", err)
	}
	if cfg.Width != 680 || cfg.Height != 680 {
		t.Fatalf("expected 680x680 PNG, got %dx%d", cfg.Width, cfg.Height)
	}
}
