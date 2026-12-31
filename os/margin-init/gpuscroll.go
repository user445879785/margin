package main

import (
	"image"
	"log"
	"math"
	"slices"
	"strconv"
	"time"
)

// Scrolling on the GPU. With the GPU showing the screen (gpu.go), a page taller than the
// screen is uploaded to it once, and scrolling only moves a picture of it: each finger move
// becomes an overlay (the page's window, and the scroll bar) drawn over the screen, 60 frames a
// second, coalesced so the latest position always wins. A sideways row repaints just that row
// (on the CPU) and uploads its strip. Lifting the finger with speed flings the page, slowing
// like iOS's; when it stops, the window is drawn into the screen for real and the overlay goes.

type scrollSample struct {
	t time.Time
	y int
}

const (
	flingTau      = 0.45 // seconds: how quickly a fling slows down
	flingMinSpeed = 250  // pixels a second: slower lifts just stop
	flingStop     = 20   // pixels a second: a fling this slow is over
)

// gpuScrolls: the GPU can scroll the current page.
func (c *console) gpuScrolls() bool {
	return c.disp != nil && c.page != nil && c.page.img.Rect.Dy() <= pageMaxRows &&
		c.page.img.Rect.Dx() == c.s.W
}

// ensureRows puts the slices of the current page holding rows y0..y1-1 on the GPU (the
// first time, and after the page is redrawn), freeing the least recently used beyond
// pageResident. False if the GPU can't: this page then scrolls on the processor. Caller
// holds drawMu.
func (c *console) ensureRows(y0, y1 int) bool {
	if !c.gpuScrolls() || c.sc.texFail == c.pageGen {
		return false
	}
	start := time.Now()
	img := c.page.img
	h := img.Rect.Dy()
	if c.sc.texGen != c.pageGen {
		if err := c.disp.pageNew(h); err != nil {
			return c.texFailed(err)
		}
		c.sc.texGen, c.sc.resident = c.pageGen, nil
	}
	sent := 0
	for k := max(y0, 0) / pageSlice; k*pageSlice < min(y1, h); k++ {
		if i := slices.Index(c.sc.resident, k); i >= 0 {
			c.sc.resident = append(slices.Delete(c.sc.resident, i, i+1), k) // most recent last
			continue
		}
		if len(c.sc.resident) >= pageResident {
			if err := c.disp.pageFree(c.sc.resident[0]); err != nil {
				return c.texFailed(err)
			}
			c.sc.resident = c.sc.resident[1:]
		}
		if err := c.disp.pageRows(img, k*pageSlice, min((k+1)*pageSlice, h)); err != nil {
			return c.texFailed(err)
		}
		c.sc.resident = append(c.sc.resident, k)
		sent++
	}
	if d := time.Since(start); sent > 0 && d > 30*time.Millisecond {
		log.Printf("GPU: %d page slices sent in %v", sent, d.Round(time.Millisecond))
	}
	return true
}

func (c *console) texFailed(err error) bool {
	log.Printf("GPU: page: %v; this page scrolls on the processor", err)
	c.sc.texFail, c.sc.texGen, c.sc.resident = c.pageGen, 0, nil
	if c.disp.failed() != nil {
		c.gpuLost(err)
	}
	return false
}

// uploadStrip sends rows y0..y1-1 again after they were repainted, where they're on the GPU.
func (c *console) uploadStrip(y0, y1 int) bool {
	for _, k := range c.sc.resident {
		a, b := max(y0, k*pageSlice), min(y1, (k+1)*pageSlice)
		if a < b {
			if err := c.disp.pageRows(c.page.img, a, b); err != nil {
				return c.texFailed(err)
			}
		}
	}
	return true
}

// visible: the page's rows on screen at scroll sy (under the fixed header).
func (c *console) visible(sy int) (int, int) {
	return sy + c.page.header, sy + c.viewH()
}

// pageQuad shows the page's rows from srcY on at logical screen rect dst.
func pageQuad(dst frect, srcY int) quad {
	return quad{kind: gpuPage,
		x0: float32(dst.x0), y0: float32(dst.y0), x1: float32(dst.x1), y1: float32(dst.y1),
		u0: float32(dst.x0), v0: float32(srcY), u1: float32(dst.x1), v1: float32(srcY + dst.y1 - dst.y0),
		mul: 1}
}

// colourQuad fills logical rect r with an opaque colour.
func (c *console) colourQuad(r frect, cr, cg, cb uint8) quad {
	h := float32(c.s.fbH)
	return quad{kind: 3, x0: float32(r.y0), y0: h - float32(r.x0), x1: float32(r.y1), y1: h - float32(r.x1),
		a0: 1, a1: 1, r: float32(cr) / 255, g: float32(cg) / 255, b: float32(cb) / 255}
}

// scrollQuads is the overlay for the page scrolled to sy: what blitPage would draw under the
// fixed header, plus the scroll bar while it moves.
func (c *console) scrollQuads(sy int, bar bool) []quad {
	img, vh, hh, w, fh := c.page.img, c.viewH(), c.page.header, c.s.W, c.page.footer
	// From the rail on (page.left): the screen under the overlay keeps the rail where
	// blitPage drew it, so it stays put while the page moves (it moved along before).
	y0, y1, st := c.barH+hh, c.barH+vh-fh, 0
	if c.sc.vert {
		st = min(max(c.sc.stretch, y0-y1), y1-y0)
	}
	var q []quad
	switch { // past an end: the page's background in the gap
	case st < 0:
		b := img.RGBAAt(c.page.left+1, hh)
		q = []quad{c.colourQuad(frect{c.page.left, y0, w, y0 - st}, b.R, b.G, b.B), pageQuad(frect{c.page.left, y0 - st, w, y1}, sy+hh)}
	case st > 0:
		b := img.RGBAAt(c.page.left+1, img.Rect.Dy()-fh-1)
		q = []quad{pageQuad(frect{c.page.left, y0, w, y1 - st}, sy+hh+st), c.colourQuad(frect{c.page.left, y1 - st, w, y1}, b.R, b.G, b.B)}
	default:
		q = []quad{pageQuad(frect{c.page.left, y0, w, y1}, sy+hh)}
	}
	if fh > 0 { // the fixed footer, from the page's last rows
		q = append(q, pageQuad(frect{0, c.barH + vh - fh, w, c.barH + vh}, img.Rect.Dy()-fh))
	}
	if bar && img.Rect.Dy() > vh {
		track := vh - hh - 40
		thumb := max(track*vh/img.Rect.Dy(), 60)
		ty := c.barH + hh + 20 + (track-thumb)*sy/max(img.Rect.Dy()-vh, 1)
		col := blend(apBG, apLabel, 0.45)
		q = append(q, c.colourQuad(frect{w - scrollbarWide - 6, ty, w - 6, ty + thumb}, col.R, col.G, col.B))
	}
	return q
}

// gpuOverlay is what the GPU draws over the screen now: the page at its scroll, the scroll
// bar if asked, and the row being slid sideways, from its strip.
func (c *console) gpuOverlay(bar bool) []quad {
	sy := c.scrollY()
	q := c.scrollQuads(sy, bar)
	if c.sc.stripOn {
		if r := c.rowByID(c.sc.strip); r != nil {
			q = append(q, c.stripQuads(r, sy)...)
		}
	}
	return q
}

func (c *console) rowByID(id string) *hrow {
	if c.page == nil {
		return nil
	}
	for i := range c.page.rows {
		if c.page.rows[i].id == id {
			return &c.page.rows[i]
		}
	}
	return nil
}

// stripQuads show row r from its strip, at its offset, where it is on screen at scroll sy;
// past its ends, its background.
func (c *console) stripQuads(r *hrow, sy int) []quad {
	vis := r.r.Intersect(image.Rect(0, sy+c.page.header, c.s.W, sy+c.viewH()))
	if vis.Empty() {
		return nil
	}
	off := c.rowOffset(r.id)
	if !c.sc.vert {
		off += c.sc.stretch
	}
	y0 := c.barH + vis.Min.Y - sy
	x0, x1 := min(max(-off, 0), c.s.W), max(min(r.contentW-off, c.s.W), 0)
	b := c.page.img.RGBAAt(r.r.Min.X+1, r.r.Min.Y+1)
	var q []quad
	if x0 > 0 {
		q = append(q, c.colourQuad(frect{0, y0, x0, y0 + vis.Dy()}, b.R, b.G, b.B))
	}
	if x1 < c.s.W {
		q = append(q, c.colourQuad(frect{x1, y0, c.s.W, y0 + vis.Dy()}, b.R, b.G, b.B))
	}
	if x0 >= x1 {
		return q
	}
	return append(q, quad{kind: gpuStrip,
		x0: float32(x0), y0: float32(y0), x1: float32(x1), y1: float32(y0 + vis.Dy()),
		u0: float32(off + x0), v0: float32(vis.Min.Y - r.r.Min.Y), u1: float32(off + x1), v1: float32(vis.Max.Y - r.r.Min.Y),
		mul: 1})
}

// ensureStrip puts row r on the GPU drawn whole (every cover), once per drawing of the page.
// Caller holds drawMu.
func (c *console) ensureStrip(r *hrow) bool {
	if c.sc.strip == r.id && c.sc.stripGen == c.pageGen {
		return true
	}
	if c.sc.stripFail == r.id+"@"+strconv.Itoa(c.pageGen) {
		return false
	}
	if r.contentW > rowStripCols || r.r.Dy() > rowStripRows || r.contentW < c.s.W {
		return false
	}
	start := time.Now()
	img := c.rowWhole(r) // every cover, offset 0 (painted ahead when the tablet was idle)
	if err := c.disp.rowStrip(img); err != nil {
		log.Printf("GPU: row %s: %v; it slides on the processor", r.id, err)
		c.sc.stripFail = r.id + "@" + strconv.Itoa(c.pageGen)
		if c.disp.failed() != nil {
			c.gpuLost(err)
		}
		return false
	}
	c.sc.strip, c.sc.stripGen = r.id, c.pageGen
	if d := time.Since(start); d > 30*time.Millisecond {
		log.Printf("GPU: row %s (%dx%d) drawn and sent in %v", r.id, r.contentW, r.r.Dy(), d.Round(time.Millisecond))
	}
	return true
}

// gpuScrollTo shows the page at y, under the finger or flinging; past an end, stretched.
// Caller holds drawMu.
func (c *console) gpuScrollTo(y int) bool {
	in := min(max(y, 0), max(c.page.img.Rect.Dy()-c.viewH(), 0))
	if !c.ensureRows(c.visible(in)) || !c.ensureFooter() {
		return false
	}
	down := in > c.scrollY()
	c.sc.y[c.mode], c.sc.stretch, c.sc.vert = in, y-in, true
	c.sc.gpuOn = true
	c.disp.overlay(c.gpuOverlay(true))
	// The next slice ahead, one a frame, before it's needed.
	y0, y1 := c.visible(in)
	for k := 1; k <= 3; k++ {
		at := y1 + k*pageSlice - 1
		if !down {
			at = y0 - k*pageSlice
		}
		if at < 0 || at >= c.page.img.Rect.Dy() {
			break
		}
		if !slices.Contains(c.sc.resident, at/pageSlice) {
			return c.ensureRows(at, at+1)
		}
	}
	return true
}

// gpuRowTo slides a sideways row to offset off: on the GPU from its strip, every move; or, if
// the row can't go there whole, repainted on the processor (a few times a second). Caller
// holds drawMu.
func (c *console) gpuRowTo(r *hrow, off int) bool {
	if !c.ensureRows(c.visible(c.scrollY())) || !c.ensureFooter() {
		return false
	}
	in := min(max(off, 0), max(r.contentW-r.r.Dx(), 0))
	c.sc.stretch = off - in
	off = in
	if c.ensureStrip(r) {
		c.sc.x[r.id], c.sc.vert = off, false
		c.sc.stripOn, c.sc.gpuOn = true, true
		c.disp.overlay(c.gpuOverlay(false))
		return true
	}
	if time.Since(c.sc.last) < scrollEvery {
		return true
	}
	c.sc.last = time.Now()
	if off != c.rowOffset(r.id) {
		c.sc.x[r.id] = off
		r.paint(c.page.img)
		if !c.uploadStrip(r.r.Min.Y, r.r.Max.Y) {
			return false
		}
	}
	c.sc.gpuOn = true
	c.disp.overlay(c.gpuOverlay(false))
	return true
}

// gpuSettle ends a GPU scroll: a row slid on the GPU is painted into the page where it
// stopped, the page's window is drawn into the screen for real (it looks the same) and the
// overlay goes. Caller holds drawMu.
func (c *console) gpuSettle() {
	if !c.sc.gpuOn {
		return
	}
	c.sc.gpuOn = false
	c.sc.fling++
	c.sc.stretch, c.sc.glide, c.sc.goalRow = 0, nil, ""
	if c.sc.stripStale {
		defer func() { c.sc.stripStale, c.sc.strip = false, "" }()
	}
	if c.disp == nil || c.page == nil {
		c.sc.stripOn = false
		return
	}
	if c.sc.stripOn {
		c.sc.stripOn = false
		if r := c.rowByID(c.sc.strip); r != nil {
			r.paint(c.page.img)
			c.uploadStrip(r.r.Min.Y, r.r.Max.Y)
		}
	}
	c.blitPage()
	c.disp.overlayOff()
	c.s.Flush()
	c.prefetchRows() // the rows now on screen, painted whole ahead of a slide
}

// endGPUScroll drops the overlay before something else is drawn. Caller holds drawMu.
func (c *console) endGPUScroll() {
	if !c.sc.gpuOn {
		return
	}
	c.sc.gpuOn, c.sc.stripOn = false, false
	c.sc.stretch, c.sc.glide = 0, nil
	c.sc.fling++
	if c.disp != nil {
		c.disp.overlayOff()
	}
}

// sample notes where the page is, for the fling's speed.
func (c *console) sample(y int) {
	now := time.Now()
	c.sc.samples = append(c.sc.samples, scrollSample{now, y})
	for len(c.sc.samples) > 2 && now.Sub(c.sc.samples[0].t) > 100*time.Millisecond {
		c.sc.samples = c.sc.samples[1:]
	}
}

// speed is how fast the page was moving as the finger lifted, pixels a second.
func (c *console) speed() float64 {
	s := c.sc.samples
	if len(s) < 2 {
		return 0
	}
	a, b := s[0], s[len(s)-1]
	dt := b.t.Sub(a.t).Seconds()
	if dt <= 0 || time.Since(b.t) > 80*time.Millisecond {
		return 0 // the finger stopped before lifting
	}
	return float64(b.y-a.y) / dt
}

// gpuRelease ends a GPU drag, up and down or sideways: fling, spring back from past an end,
// rest on a cover, or stop. Caller holds drawMu.
func (c *console) gpuRelease() {
	sc := &c.sc
	v := c.speed()
	if !sc.vert && !sc.stripOn {
		c.gpuSettle()
		return
	}
	lo, hi := 0.0, float64(max(c.page.img.Rect.Dy()-c.viewH(), 0))
	in, move := c.scrollY(), c.gpuScrollTo
	var r *hrow
	if !sc.vert {
		if r = c.rowByID(sc.strip); r == nil {
			c.gpuSettle()
			return
		}
		in, hi = c.rowOffset(r.id), float64(max(r.contentW-r.r.Dx(), 0))
		move = func(x int) bool { return c.gpuRowTo(r, x) }
	}
	at := float64(in + sc.stretch)
	switch {
	case r != nil && r.snap > 0:
		to := c.rowRest(r, at, v, lo, hi)
		c.gpuMotion(springTo(at, v, to, rowSpring), move)
		sc.goalRow, sc.goal = r.id, int(to)
	case sc.stretch != 0:
		c.gpuMotion(springBack(float64(sc.stretch), float64(in)), move)
	case math.Abs(v) >= flingMinSpeed:
		c.gpuMotion(flingMotion(at, v, lo, hi), move)
	default:
		c.gpuSettle()
	}
}

// gpuMotion moves the page (or a row) by itself: move shows each position (the GPU paces it:
// the overlay waits for the panel). A touch, a redraw or another screen stops it. Caller
// holds drawMu.
func (c *console) gpuMotion(at func(t float64) (float64, bool), move func(int) bool) {
	c.sc.fling++
	gen, m, p, start := c.sc.fling, c.mode, c.page, time.Now()
	c.sc.glide, c.sc.glideT = at, start
	go func() {
		for {
			time.Sleep(8 * time.Millisecond)
			drawMu.Lock()
			if c.sc.fling != gen || c.mode != m || c.page != p || c.disp == nil {
				drawMu.Unlock()
				return
			}
			x, done := at(time.Since(start).Seconds())
			if !move(int(math.Round(x))) || done {
				c.gpuSettle()
				done = true
			}
			drawMu.Unlock()
			if done {
				return
			}
		}
	}()
}

// prefetchPage sends the page's slices around the screen to the GPU a moment after it's
// drawn, while nothing else happens, so the first swipe moves at once. Caller holds drawMu.
func (c *console) prefetchPage() {
	if c.disp == nil || !c.gpuScrolls() || c.page.img.Rect.Dy() <= c.viewH() {
		return
	}
	gen := c.pageGen
	time.AfterFunc(300*time.Millisecond, func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.pageGen != gen || c.sc.drag || c.sc.gpuOn || !c.gpuScrolls() {
			return
		}
		y0, y1 := c.visible(c.scrollY())
		c.ensureRows(y0, y1+pageSlice/2)
	})
}

// ensureFooter puts the page's fixed footer rows on the GPU too. Caller holds drawMu.
func (c *console) ensureFooter() bool {
	if c.page.footer == 0 {
		return true
	}
	dy := c.page.img.Rect.Dy()
	return c.ensureRows(dy-c.page.footer, dy)
}
