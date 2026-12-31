package main

import (
	"image"
	"time"
)

// Sideways rows painted ahead (2026-12-03, user: "scrolling horizontally is slow and glitches
// first before becoming smooth"). Sliding a row needs it drawn whole, every cover at offset 0
// (rowWhole), which on the Atom takes a few hundred ms: done on the first move, the row stood
// still and then jumped. Now the rows on screen are painted whole while the tablet is left
// alone (one row a step, 400 ms after the page is drawn, again after each pause), kept for
// that drawing of the page, so the first move only turns or uploads what's ready.

// rowWholeBudget bounds the rows kept painted whole (bytes): a Playbox row of 20 posters is
// about 10 MB.
const rowWholeBudget = 40 << 20

type rowWholeCache struct {
	page  *page
	gen   int
	imgs  map[string]*image.RGBA
	bytes int
	tried map[string]bool // painted ahead already: one that didn't fit isn't painted again
}

// rowWhole is row r painted whole on a picture as wide as it (every cover, offset 0): kept
// from an earlier step if there is one. Caller holds drawMu.
func (c *console) rowWhole(r *hrow) *image.RGBA {
	rc := &c.sc.whole
	if rc.page != c.page || rc.gen != c.pageGen {
		*rc = rowWholeCache{page: c.page, gen: c.pageGen, imgs: map[string]*image.RGBA{}, tried: map[string]bool{}}
	}
	if img := rc.imgs[r.id]; img != nil && img.Rect.Min.Y == r.r.Min.Y && img.Rect.Dx() == r.contentW {
		return img
	}
	img := image.NewRGBA(image.Rect(0, r.r.Min.Y, r.contentW, r.r.Max.Y))
	// The paint sets the row's buttons for the offset it paints at (0): keep the ones for where
	// the row really is, or taps land where the covers were before the row moved (2026-12-05,
	// user: "clicking on a video is not clicking it, the range is offset").
	c.paintAtStart(r, func() { r.paint(img) })
	if n := len(img.Pix); rc.bytes+n <= rowWholeBudget {
		rc.imgs[r.id] = img
		rc.bytes += n
	}
	return img
}

// rowRepainted: row id changed (a cover arrived): what was kept of it whole is stale.
// Caller holds drawMu.
func (c *console) rowRepainted(id string, arrived map[string]bool) {
	rc := &c.sc.whole
	if img := rc.imgs[id]; img != nil && !c.rowPatched(id, img, arrived) {
		rc.bytes -= len(img.Pix)
		delete(rc.imgs, id)
	}
	delete(rc.tried, id)
	if c.sc.cstrip.id == id {
		c.sc.cstrip.id = ""
	}
	if c.sc.strip == id {
		if c.sc.stripOn { // on screen, sliding: sent again once it rests
			c.sc.stripStale = true
		} else {
			c.sc.strip = ""
		}
	}
}

// rowPatched draws only the covers that arrived again in img, the kept picture of row id whole:
// the slides are 11,000 pixels wide, and drawing them all for each one held everything up.
// Caller holds drawMu.
func (c *console) rowPatched(id string, img *image.RGBA, arrived map[string]bool) bool {
	r := c.rowByID(id)
	if r == nil || r.spots == nil || c.sc.whole.page != c.page || c.sc.whole.gen != c.pageGen || img.Rect.Min.Y != r.r.Min.Y || img.Rect.Dx() != r.contentW {
		return false
	}
	c.paintAtStart(r, func() {
		for u := range arrived {
			for _, at := range r.spots[u] {
				if at = at.Intersect(img.Rect); !at.Empty() {
					r.paint(img.SubImage(at).(*image.RGBA))
				}
			}
		}
	})
	return true
}

// paintAtStart runs paint with row r at offset 0, its buttons left as they are where the row
// really is. Caller holds drawMu.
func (c *console) paintAtStart(r *hrow, paint func()) {
	saved, had := c.sc.x[r.id]
	c.sc.x[r.id] = 0
	btns, hadBtns := c.page.rowBtns[r.id]
	paint()
	if hadBtns {
		c.page.rowBtns[r.id] = btns
	}
	if had {
		c.sc.x[r.id] = saved
	} else {
		delete(c.sc.x, r.id)
	}
}

// slidable: row r can be slid from a picture of it whole.
func (c *console) slidable(r *hrow) bool {
	return r.contentW <= rowStripCols && r.r.Dy() <= rowStripRows && r.contentW >= c.s.W
}

// rowsAhead is off in tests (their consoles end before the steps would run).
var rowsAhead = true

// prefetchRows paints the sideways rows on screen whole, one a step, while nothing else
// happens. Caller holds drawMu.
func (c *console) prefetchRows() {
	if !rowsAhead || c.page == nil || len(c.page.rows) == 0 {
		return
	}
	c.sc.wholeChain++
	pg, gen, chain := c.page, c.pageGen, c.sc.wholeChain
	var step func(wait time.Duration)
	step = func(wait time.Duration) {
		time.AfterFunc(wait, func() {
			drawMu.Lock()
			defer drawMu.Unlock()
			if c.page != pg || c.pageGen != gen || !c.screenOn || c.sc.wholeChain != chain || c.mode == modeVideo {
				return
			}
			if c.sc.drag || c.sc.cpuOn || c.sc.gpuOn || time.Since(c.lastInput) < 400*time.Millisecond {
				step(400 * time.Millisecond) // busy: later
				return
			}
			sy := c.scrollY()
			if c.page.img.Rect.Dy() <= c.viewH() {
				sy = 0
			}
			view := image.Rect(0, sy, c.s.W, sy+c.viewH())
			for i := range c.page.rows {
				r := &c.page.rows[i]
				if !r.r.Overlaps(view) || !c.slidable(r) {
					continue
				}
				if rc := c.sc.whole; rc.page == pg && rc.gen == gen && (rc.imgs[r.id] != nil || rc.tried[r.id]) {
					continue
				}
				if rc := &c.sc.whole; rc.page == pg && rc.gen == gen && rc.bytes+4*r.contentW*r.r.Dy() > rowWholeBudget {
					rc.tried[r.id] = true // no room to keep it: painted when a finger slides it
					continue
				}
				c.rowWhole(r)
				step(60 * time.Millisecond) // the next one, after touches have had a turn
				return
			}
			// All the rows on screen are ready; a scroll that stops starts this again. The
			// slides are sent (or turned) now too: that's too much to do under a finger.
			for i := range c.page.rows {
				if r := &c.page.rows[i]; r.paged && r.r.Overlaps(view) && c.slidable(r) {
					if c.gpuScrolls() {
						c.ensureStrip(r)
					} else if c.fastScrolls() {
						c.cpuStrip(r)
					}
				}
			}
		})
	}
	step(400 * time.Millisecond)
}
