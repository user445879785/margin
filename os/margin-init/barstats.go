package main

import (
	"fmt"
	"image"
	"image/color"
	"log"
	"time"

	"margin-init/ui"
)

// A small readout in the middle of the status bar: how much memory is in use (GB) and how
// busy the processor was over the last second (%). Text only (2026-12-04, user: "write how
// much RAM is used in GB and CPU usage percentage only"). Once a second statsLoop draws just
// its strip of the bar, and only when the text changed; drawBar paints the kept text with the
// rest of the bar, so a full redraw shows it too.

const (
	statsW   = 640 // the strip's width, centred on the bar (clear of the date and the Wi-Fi)
	statsGap = 200 // from where RAM's text starts to where CPU's does: fixed, so nothing jitters
)

type barStats struct {
	prev   cpuTimes
	havePr bool
	ramKB  int
	cpu    int    // percent, 0-100
	dl     string // download speed now ("DL 6.9 Mb/s"; "" = none yet), speedLoop
	text   string // what the bar shows now ("" = nothing sampled yet)
	drawn  string // what's painted on the screen
}

// barStatsText is the two readings as the bar writes them: RAM then CPU.
func barStatsText(usedKB, cpuPct int) (ram, cpu string) {
	return fmt.Sprintf("RAM %.1f GB", float64(usedKB)/(1024*1024)), fmt.Sprintf("CPU %d%%", cpuPct)
}

// sample reads the memory in use and the processor's busy share since the last sample. The
// first sample only sets the baseline (false).
func (b *barStats) sample() bool {
	cpus := readCPU()
	_, used, _ := readMem()
	if len(cpus) == 0 {
		return false
	}
	cur := cpus[0]
	ok := b.havePr && cur.total > b.prev.total
	if ok {
		b.cpu = int(100 * (cur.busy - b.prev.busy) / (cur.total - b.prev.total))
		b.cpu = min(max(b.cpu, 0), 100)
		b.ramKB = used
		r, c := barStatsText(b.ramKB, b.cpu)
		b.text = r + "  " + c + "  " + b.dl
	}
	b.prev, b.havePr = cur, true
	return ok
}

// forget drops the baseline (the screen was off: the gap isn't "the last second").
func (b *barStats) forget() { b.havePr = false }

// statsRect is the strip of the bar the readout lives in.
func (c *console) statsRect() image.Rectangle {
	x := (c.s.W - statsW) / 2
	return image.Rect(x, 0, x+statsW, c.barH)
}

// paintStats draws the readout into img with its strip starting at x = ox in img.
func (c *console) paintStats(img *image.RGBA, ox int, fg color.RGBA) {
	b := &c.stats
	if b.text == "" {
		return
	}
	ram, cpu := barStatsText(b.ramKB, b.cpu)
	f := apple()
	y := c.barH/2 + 9
	x := ox + 20 // inside the strip
	ui.DrawText(img, f.caption, x, y, fg, ram)
	ui.DrawText(img, f.caption, x+statsGap, y, fg, cpu)
	if b.dl != "" {
		ui.DrawText(img, f.caption, x+2*statsGap, y, fg, b.dl)
	}
	b.drawn = b.text
}

// barShown says whether the status bar is on the screen (a film fills it).
func (c *console) barShown() bool {
	return c.screenOn && !(c.mode == modeVideo && c.vid != nil && !c.locked && c.alarm == "" && c.pinMode == "")
}

// statsTick samples and, if the text changed and the bar is showing, draws the strip alone.
// Caller doesn't hold drawMu. A finger on the screen, a scroll or a motion has it wait a
// second (nothing is drawn behind the user's back).
func (c *console) statsTick() {
	b := &c.stats
	drawMu.Lock()
	defer drawMu.Unlock()
	if !c.screenOn {
		b.forget()
		return
	}
	if !b.sample() || b.text == b.drawn || !c.barShown() {
		return
	}
	if c.sc.drag || c.sc.cpuOn || c.sc.stripOn || c.press.on || c.s.hold || drawYield.waiting.Load() > 0 {
		return
	}
	bg, fg := c.barColours()
	r := c.statsRect()
	img := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	ui.Fill(img, img.Rect, bg)
	c.paintStats(img, 0, fg)
	c.s.blitRGBA(img, r.Min.X, 0)
	if err := c.s.Flush(); err != nil {
		log.Printf("flush: %v", err)
	}
}

// statsLoop keeps the readout current. It doesn't return.
func (c *console) statsLoop() {
	for range time.Tick(time.Second) {
		c.statsTick()
	}
}

// speedLoop keeps the bar's download speed: what is really coming in over Wi-Fi, the best second of
// the last 20. Until 2026-12-31 it downloaded a test file every 20 s (the user, 2026-12-11: "a
// speed test that updates on the top bar every 20 s for download speed"); on a weak link that
// alone filled the queue (router answers went from 5 to 900 ms) and held up films and pages. A
// real test on demand is the Terminal's `speedtest`.
func (c *console) speedLoop() {
	var last int64
	var best [20]float64
	i, have := 0, false
	at := time.Now()
	for range time.Tick(time.Second) {
		n, ok := wifiRxBytes()
		now := time.Now()
		best[i%len(best)] = 0
		if ok && have && n >= last {
			best[i%len(best)] = float64(n-last) * 8 / 1e6 / now.Sub(at).Seconds()
		}
		last, have, at = n, ok, now
		i++
		top := 0.0
		for _, b := range best {
			top = max(top, b)
		}
		if i%5 != 0 {
			continue
		}
		drawMu.Lock()
		c.stats.dl = fmt.Sprintf("DL %.1f Mb/s", top)
		drawMu.Unlock()
	}
}
