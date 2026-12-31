package main

import (
	"bytes"
	"image"
	"testing"
	"time"
)

// The rows on screen are painted whole while the tablet is idle, so the first slide paints
// nothing; the strip made from that picture is the one made by painting on the spot.
func TestRowsPaintedAhead(t *testing.T) {
	drawMu.Lock()
	c := fastConsole(t)
	c.sc.y[c.mode] = 300 // the row (at 600) on screen
	r := c.rowByID("row")
	if r == nil || !c.slidable(r) {
		drawMu.Unlock()
		t.Fatal("no slidable row")
	}
	paints := 0
	inner := r.paint
	r.paint = func(img *image.RGBA) { paints++; inner(img) }
	rowsAhead = true
	defer func() { rowsAhead = false }()
	c.lastInput = time.Now().Add(-time.Minute)
	c.prefetchRows()
	drawMu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		drawMu.Lock()
		ready := c.sc.whole.imgs["row"] != nil
		drawMu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the row wasn't painted ahead")
		}
		time.Sleep(20 * time.Millisecond)
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	before := paints
	st := c.cpuStrip(r)
	if st == nil {
		t.Fatal("no strip")
	}
	if paints != before {
		t.Fatalf("the first slide painted the row again (%d paints)", paints-before)
	}
	ahead := append([]byte(nil), st.s.buf...)
	c.rowRepainted("row", nil) // as when a cover arrives: painted afresh
	st = c.cpuStrip(r)
	if paints != before+1 {
		t.Fatalf("a repainted row wasn't painted again (%d paints)", paints-before)
	}
	if !bytes.Equal(ahead, st.s.buf) {
		t.Fatal("the strip painted ahead differs from one painted on the spot")
	}
}

// Painting a row whole ahead (at offset 0) must not move its buttons: they stay where the row
// is on screen, or taps land beside the covers (2026-12-05).
func TestRowAheadKeepsButtons(t *testing.T) {
	drawMu.Lock()
	defer drawMu.Unlock()
	c := fastConsole(t)
	p := c.page
	p.addRow("btnrow", image.Rect(0, 2000, c.s.W, 2300), 4000, func(img *image.RGBA) {
		off := c.rowOffset("btnrow")
		p.setRowButtons("btnrow", []button{{"x", image.Rect(100-off, 2000, 400-off, 2300)}})
	})
	r := &p.rows[len(p.rows)-1]
	c.sc.x["btnrow"] = 700
	r.paint(p.img)
	c.rowWhole(r)
	if got := p.rowBtns["btnrow"][0].r.Min.X; got != -600 {
		t.Fatalf("button at x %d after painting ahead, want -600 (where the row is)", got)
	}
}
