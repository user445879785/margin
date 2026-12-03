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
	c.rowRepainted("row") // as when a cover arrives: painted afresh
	st = c.cpuStrip(r)
	if paints != before+1 {
		t.Fatalf("a repainted row wasn't painted again (%d paints)", paints-before)
	}
	if !bytes.Equal(ahead, st.s.buf) {
		t.Fatal("the strip painted ahead differs from one painted on the spot")
	}
}
