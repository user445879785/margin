package main

import (
	"image"
	"testing"
	"time"
)

// Rows too big to be kept together are not painted ahead again and again: each is painted once,
// and none while a film plays. (Three long YouTube rows went over the budget, and the first that
// didn't fit was painted for ever with the screen's lock held: everything lagged, 2026-12-23.)
func TestRowsAheadPaintedOnce(t *testing.T) {
	c := testConsole(t)
	old := rowsAhead
	rowsAhead = true
	defer func() { rowsAhead = old }()
	paints := 0
	drawMu.Lock()
	c.mode, c.screenOn = modePlaybox, true
	p := &page{img: canvas(c.s.W, c.viewH()), rowBtns: map[string][]button{}}
	for i := 0; i < 3; i++ {
		p.rows = append(p.rows, hrow{id: string(rune('a' + i)), r: image.Rect(0, i*400, c.s.W, i*400+400), contentW: rowStripCols,
			paint: func(*image.RGBA) { paints++ }})
	}
	c.page, c.sc.x = p, map[string]int{}
	c.prefetchRows()
	drawMu.Unlock()
	time.Sleep(2500 * time.Millisecond)
	drawMu.Lock()
	n := paints
	drawMu.Unlock()
	if n > 3 {
		t.Fatalf("3 rows were painted %d times in 2.5 s", n)
	}
	drawMu.Lock()
	paints, c.mode = 0, modeVideo
	c.pageGen++
	c.prefetchRows()
	drawMu.Unlock()
	time.Sleep(900 * time.Millisecond)
	drawMu.Lock()
	defer drawMu.Unlock()
	if paints > 0 {
		t.Fatalf("%d rows painted under a film", paints)
	}
	c.page = nil
}
