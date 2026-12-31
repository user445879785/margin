package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"io"
	"log"
	"net/http"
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
	dl     string // last download speed test ("DL 6.9 Mb/s"; "" = none yet), speedLoop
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

// speedLoop measures the download speed every 20 seconds while the screen is on (2026-12-11, the
// user: "a speed test that updates on the top bar every 20 s for download speed"): 0.5 MB (2 MB until
// 2026-12-31: 360 MB an hour taken from films and downloads on a slow line) from
// Cloudflare's speed test, straight over Wi-Fi (relayClient), shown as "DL 6.9 Mb/s".
func (c *console) speedLoop() {
	for range time.Tick(20 * time.Second) {
		drawMu.Lock()
		on := c.screenOn
		drawMu.Unlock()
		if !on {
			continue
		}
		dl := "DL –"
		if mbit, err := speedProbe(500_000); err == nil {
			dl = fmt.Sprintf("DL %.1f Mb/s", mbit)
		}
		drawMu.Lock()
		c.stats.dl = dl
		drawMu.Unlock()
	}
}

// speedProbe downloads n bytes and returns the speed in megabits a second.
func speedProbe(n int) (float64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("https://speed.cloudflare.com/__down?bytes=%d", n), nil)
	t0 := time.Now()
	resp, err := relayClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	got, err := io.Copy(io.Discard, resp.Body)
	if got == 0 {
		return 0, fmt.Errorf("speed test: nothing came (%v)", err)
	}
	return float64(got) * 8 / 1e6 / time.Since(t0).Seconds(), nil
}
