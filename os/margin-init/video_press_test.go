package main

import (
	"image"
	"image/color"
	"math"
	"testing"
	"time"
)

// layerIs: where the controls' layer shows, it's the overlay laid over nothing; and nothing of
// the overlay is outside it. Caller holds drawMu.
func layerIs(t *testing.T, what string, c *console, g *fakeCtlGPU) {
	t.Helper()
	h := c.vid.hw
	for i := 0; ; i++ { // everything on its way arrives
		drawMu.Unlock()
		time.Sleep(2 * time.Millisecond)
		drawMu.Lock()
		h.qmu.Lock()
		idle := h.uiLeft == 0 && !h.uiLate
		h.qmu.Unlock()
		if idle {
			break
		}
		if i > 2000 {
			t.Fatalf("%s: the layer never caught up", what)
		}
	}
	flip := pbSettingsNow().Flip
	s := newScreen(nil, 1920, 1200, 7680, 32, bitfield{16, 8, 0}, bitfield{8, 8, 0}, bitfield{0, 8, 0}, Rot90)
	for _, p := range c.vid.overlay {
		blendPart(s, p, flip)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, px := range words(s.buf) {
		var got uint32
		if (image.Point{i % 1920, i / 1920}).In(g.shown) {
			m := g.mirror[4*i:]
			got = uint32(m[0])<<16 | uint32(m[1])<<8 | uint32(m[2])
			if px == 0 && got == 0 && m[3] != h.ui[4*i+3] { // black ink differs only in its alpha
				t.Fatalf("%s: alpha %d at %d,%d, want %d", what, m[3], i%1920, i/1920, h.ui[4*i+3])
			}
		}
		if got != px {
			t.Fatalf("%s: layer has %06x at %d,%d, want %06x (shows %v)", what, got, i%1920, i/1920, px, g.shown)
		}
	}
}

// The controls over a chip film are sent in pieces, what goes away is cropped instead of
// cleared: whatever was done, the layer shows the overlay as it is.
func TestChipLayerFollowsOverlay(t *testing.T) {
	c := testConsole(t)
	g := &fakeCtlGPU{}
	drawMu.Lock()
	defer drawMu.Unlock()
	v := chipPlayer(t, c, g)
	v.req.item.ID, v.req.item.Type = "yt:abc", "youtube"
	old := *pbSettingsNow()
	defer func() { *pbSettingsNow() = old }()
	step := func(what string, f func()) {
		f()
		c.videoRedraw()
		layerIs(t, what, c, g)
	}
	bar := func(on bool) {
		v.bar, v.barVal, v.barUntil = "volume", 40, time.Now().Add(time.Hour)
		if !on {
			v.bar = ""
		}
	}
	step("controls", func() {})
	step("hidden", func() { v.controls = false })
	step("the bar alone, over where the controls were", func() { bar(true) })
	step("subtitle", func() { bar(false); v.cues = []subCue{{0, 1e6, "Hello there"}} })
	step("controls again, later", func() { v.controls, v.pos = true, 555 })
	step("paused", func() { v.state = "paused" })
	step("settings", func() { v.menuOpen = true })
	step("turned", func() { v.menuOpen = false; pbSettingsNow().Flip = true })
	step("turned, hidden", func() { v.state, v.controls, v.cues = "playing", false, nil })
	step("turned back", func() { v.controls = true; pbSettingsNow().Flip = false })
	step("more videos", func() {
		v.more.list = []ytVideo{{ID: "a", Title: "One", Duration: 60}, {ID: "b", Title: "Two", Duration: 60}}
		v.more.open, v.more.rise = true, 1
	})
	step("more videos slid", func() { v.more.off = 90 })
	step("closed", func() { v.more.open = false })
	step("screen lock hides it, unlock shows it", func() { c.locked = true; c.hwSync(v); v.pos = 700; c.locked = false; c.hwSync(v) })
}

// slowCtl is a graphics chip that takes its time.
type slowCtl struct {
	fakeCtlGPU
	wait time.Duration
}

func (g *slowCtl) controls(x, y, w, h int, pix []byte) error {
	time.Sleep(g.wait)
	return g.fakeCtlGPU.controls(x, y, w, h, pix)
}

// On a slow way to the chip the frames of a slide don't queue up behind the finger: they are
// skipped, and the last one gets there.
func TestChipLayerNeverFallsBehind(t *testing.T) {
	c := testConsole(t)
	g := &slowCtl{wait: 20 * time.Millisecond}
	drawMu.Lock()
	defer drawMu.Unlock()
	v := chipPlayer(t, c, g)
	c.videoRedraw()
	layerIs(t, "start", c, &g.fakeCtlGPU)
	shows := g.shows
	tr := c.videoTrack()
	for i := 0; i < 40; i++ {
		v.scrub = c.trackTime(tr.Min.X + 30*i)
		c.videoGestureFrame("scrub")
		v.hw.qmu.Lock()
		n := len(v.hw.queue)
		v.hw.qmu.Unlock()
		if n > 8 {
			t.Fatalf("%d pictures waiting after %d frames", n, i)
		}
	}
	layerIs(t, "the last frame", c, &g.fakeCtlGPU)
	if n := g.shows - shows; n > 20 {
		t.Fatalf("%d of 40 frames went out on a chip that can't take them", n)
	}
}

// A control lights up on the touch, and not any more once the finger slides or lifts.
func TestVideoPressLights(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	c.videoRedraw()
	W, H := c.s.fbW, c.s.fbH
	lit := func() bool { return c.videoPressPart() != nil }
	c.touchAt(W/2, H/2, true, false, false)
	if v.press.id != "v:play" || !lit() {
		t.Fatalf("pressed %q on the touch, want v:play", v.press.id)
	}
	c.touchAt(W/2+60, H/2, false, true, false)
	if lit() {
		t.Fatal("still lit under a sliding finger")
	}
	c.touchAt(W/2+60, H/2, false, false, true)
	c.touchAt(W/2, 350, true, false, false) // nothing there
	if lit() {
		t.Fatal("lit where there's no control")
	}
	c.touchAt(W/2, 350, false, false, true)
}

// Taps on +10 add up: the clock shows where at once, the film plays on and goes there once.
func TestVideoNudgesAddUp(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	var seeks []float64
	videoSeekHook = func(to float64) { seeks = append(seeks, to) }
	defer func() { videoSeekHook = nil }()
	c.videoRedraw()
	for i := 0; i < 3; i++ {
		c.videoTap("v:fwd")
	}
	if len(seeks) != 0 || v.state != "playing" || v.nudgeTo != 130 || v.hud != "+30 s" {
		t.Fatalf("seeks %v, state %s, to %v, %q", seeks, v.state, v.nudgeTo, v.hud)
	}
	wait := func() {
		drawMu.Unlock()
		time.Sleep(nudgeWait + 150*time.Millisecond)
		drawMu.Lock()
	}
	wait()
	if len(seeks) != 1 || seeks[0] != 130 || v.nudging {
		t.Fatalf("seeks %v, want one to 130", seeks)
	}
	// Two taps on the left side, then one more: 20 back.
	v.controls = false
	c.videoRedraw()
	for i := 0; i < 3; i++ {
		c.touchAt(200, 600, true, false, false)
		c.touchAt(200, 600, false, false, true)
	}
	wait()
	if len(seeks) != 2 || seeks[1] != 80 {
		t.Fatalf("seeks %v, want a second to 80", seeks)
	}
	// A place picked on the timeline wins over taps still adding up.
	c.videoTap("v:fwd")
	c.videoSeek(500)
	wait()
	if len(seeks) != 3 || seeks[2] != 500 {
		t.Fatalf("seeks %v, want only 500 after", seeks)
	}
}

// The shapes drawn the short way are the ones drawn pixel by pixel.
func TestOvRoundSame(t *testing.T) {
	slow := func(img *image.RGBA, r image.Rectangle, rad int, c color.RGBA) {
		r = r.Intersect(img.Rect)
		rad = min(rad, r.Dx()/2, r.Dy()/2)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				cx, cy, cov := float64(x)+0.5, float64(y)+0.5, 1.0
				ccx := math.Max(float64(r.Min.X+rad), math.Min(cx, float64(r.Max.X-rad)))
				ccy := math.Max(float64(r.Min.Y+rad), math.Min(cy, float64(r.Max.Y-rad)))
				if d := math.Hypot(cx-ccx, cy-ccy); d > float64(rad)-0.5 {
					cov = math.Max(0, float64(rad)+0.5-d)
				}
				if cov <= 0 {
					continue
				}
				a := float64(c.A) / 255 * cov
				p := img.Pix[img.PixOffset(x, y):]
				for i, v := range []uint8{c.R, c.G, c.B, 255} {
					p[i] = uint8(float64(v)*a + float64(p[i])*(1-a))
				}
			}
		}
	}
	a, b := image.NewRGBA(image.Rect(0, 0, 220, 140)), image.NewRGBA(image.Rect(0, 0, 220, 140))
	for _, k := range []struct {
		r   image.Rectangle
		rad int
		c   color.RGBA
	}{{image.Rect(3, 5, 200, 130), 40, ovGlass}, {image.Rect(20, 20, 161, 91), 99, color.RGBA{255, 255, 255, 70}},
		{image.Rect(90, 30, 260, 99), 9, ovWhite}, {image.Rect(1, 1, 5, 4), 1, ovRed}, {image.Rect(40, 40, 107, 107), 33, ovRed}} {
		ovRound(a, k.r, k.rad, k.c)
		slow(b, k.r, k.rad, k.c)
		for i := range a.Pix {
			if d := int(a.Pix[i]) - int(b.Pix[i]); d < -1 || d > 1 { // 386 rounds its floats its own way
				t.Fatalf("%v: %d at %d,%d, want %d", k, a.Pix[i], i/4%220, i/880, b.Pix[i])
			}
		}
	}
}
