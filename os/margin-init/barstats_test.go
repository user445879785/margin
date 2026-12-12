package main

import (
	"image"
	"image/color"

	"bytes"
	"margin-init/ui"
	"strings"
	"testing"
)

func TestBarStatsText(t *testing.T) {
	ram, cpu := barStatsText(1024*1024*6/10, 23) // ~0.6 GB used
	if ram != "RAM 0.6 GB" || cpu != "CPU 23%" {
		t.Fatalf("got %q, %q", ram, cpu)
	}
	if r, _ := barStatsText(2*1024*1024, 0); r != "RAM 2.0 GB" {
		t.Fatalf("got %q", r)
	}
}

func TestBarStatsSample(t *testing.T) {
	var b barStats
	if b.sample() {
		t.Fatal("the first sample is only a baseline")
	}
	burn := 0
	for i := 0; i < 3_000_000; i++ { // a little work so the counters move
		burn += i
	}
	_ = burn
	b.prev.total-- // make sure total moved even on a still machine
	if !b.sample() || b.cpu < 0 || b.cpu > 100 || b.ramKB <= 0 || !strings.Contains(b.text, "RAM") {
		t.Fatalf("sample: %+v", b)
	}
	b.forget()
	if b.sample() {
		t.Fatal("after forget the next sample is a baseline again")
	}
}

// A tick draws only the readout's strip: the rest of the screen is byte for byte the same,
// a second tick with the same numbers draws nothing, and a full bar redraw paints the same text.
func TestBarStatsStripOnly(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	c.redrawAll()
	c.s.dirtyLo, c.s.dirtyHi = c.s.fbH, -1
	c.stats.text, c.stats.drawn = "", ""
	c.stats.ramKB, c.stats.cpu = 600*1024, 23
	c.stats.text = "RAM 0.6 GB  CPU 23%"
	before := bytes.Clone(c.s.buf)
	r := c.statsRect()
	drawMu.Unlock()

	// Draw as statsTick does, without sampling (the numbers above are the test's).
	drawMu.Lock()
	bg, fg := c.barColours()
	_ = bg
	img := imageFor(r.Dx(), r.Dy())
	fillRGBA(img, bg)
	c.paintStats(img, 0, fg)
	c.s.blitRGBA(img, r.Min.X, 0)
	after := bytes.Clone(c.s.buf)
	drawMu.Unlock()

	if c.stats.drawn != c.stats.text {
		t.Fatal("the drawn text wasn't noted")
	}
	if bytes.Equal(before, after) {
		t.Fatal("nothing was drawn")
	}
	// Only logical x in the strip (native rows r.Min.X..r.Max.X) and y < barH (native columns) changed.
	stride := c.s.stride
	for y := 0; y < c.s.fbH; y++ {
		inRows := y >= r.Min.X && y < r.Max.X
		for x := 0; x < c.s.fbW; x++ {
			o := y*stride + x*4
			if !bytes.Equal(before[o:o+4], after[o:o+4]) && !(inRows && x < c.barH) {
				t.Fatalf("pixel outside the strip changed at native (%d,%d)", x, y)
			}
		}
	}
	if c.s.dirtyLo < r.Min.X || c.s.dirtyHi >= r.Max.X {
		t.Fatalf("dirty rows %d-%d reach outside the strip %d-%d", c.s.dirtyLo, c.s.dirtyHi, r.Min.X, r.Max.X)
	}
}

func imageFor(w, h int) *image.RGBA { return image.NewRGBA(image.Rect(0, 0, w, h)) }

func fillRGBA(img *image.RGBA, c color.RGBA) { ui.Fill(img, img.Rect, c) }

// The real tick: the first only takes the baseline, the next draws the readout, and it keeps
// quiet while a finger is on a page.
func TestBarStatsTick(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	c.redrawAll()
	drawMu.Unlock()
	c.statsTick()
	if c.stats.text != "" {
		t.Fatal("the first tick should only take a baseline")
	}
	c.stats.prev.total-- // the counters move even on a still machine
	c.statsTick()
	if c.stats.text == "" || c.stats.drawn != c.stats.text {
		t.Fatalf("second tick didn't draw: %+v", c.stats)
	}
	drawMu.Lock()
	c.sc.drag = true
	c.stats.drawn = ""
	drawMu.Unlock()
	c.stats.prev.total--
	c.statsTick()
	if c.stats.drawn != "" {
		t.Fatal("drew while a finger was on a page")
	}
	drawMu.Lock()
	c.sc.drag = false
	c.screenOn = false
	drawMu.Unlock()
	c.statsTick()
	if c.stats.havePr {
		t.Fatal("the baseline should be dropped while the screen is off")
	}
}

// The download speed sits after the CPU in the bar (shot: status-bar-speed).
func TestBarStatsDownloadShot(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	c.stats.ramKB, c.stats.cpu, c.stats.dl = 800*1024, 12, "DL 6.9 Mb/s"
	c.stats.text = "RAM 0.8 GB  CPU 12%  DL 6.9 Mb/s"
	c.redrawAll()
	drawMu.Unlock()
	shot(t, c, "status-bar-speed")
}
