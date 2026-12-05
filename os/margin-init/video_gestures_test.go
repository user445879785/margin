package main

import (
	"context"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"
)

// gestPlayer: a playing film with the controls up, for the gesture tests. Caller holds drawMu.
func gestPlayer(t *testing.T, c *console) *videoPlayer {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c.mode, c.screenOn = modeVideo, true
	fw, fh := 960, 540
	v := &videoPlayer{req: videoReq{title: "Buddy"}, state: "playing", speed: 1, ctx: ctx, cancel: cancel, scrub: -1,
		frame: make([]byte, fw*fh*4), fw: fw, fh: fh, fhalf: true, light: true, controls: true, pos: 100,
		url: "http://127.0.0.1:1/f", probe: &videoProbe{duration: 1000, w: 1280, h: 720, rateVal: 24, videoCodec: "h264", audioCodec: "aac", format: "mov,mp4"}}
	c.vid = v
	t.Cleanup(func() { c.vid = nil })
	return v
}

// touchAt sends a finger at landscape (x, y) to the player.
func (c *console) touchAt(x, y int, down, moved, up bool) {
	lx, ly := c.s.rot.fromFB(x, y, c.s.fbW, c.s.fbH)
	c.videoTouch(TouchPoint{X: lx, Y: ly, Down: down, Moved: moved, Up: up})
}

// The timeline follows the finger from the first pixels, shows a preview picture, and the film
// keeps playing (no seek) until the finger lifts; then it goes there.
func TestVideoScrubFollowsAndPreviews(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	old := previewGrab
	grabs := 0
	previewGrab = func(ctx context.Context, url string, at float64, w, h int) *image.RGBA {
		grabs++
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := range img.Pix {
			img.Pix[i] = 200
		}
		return img
	}
	defer func() { previewGrab = old }()
	var seeks []float64
	oldHook := videoSeekHook
	videoSeekHook = func(t float64) { seeks = append(seeks, t) }
	defer func() { videoSeekHook = oldHook }()

	tr := c.videoTrack()
	y := (tr.Min.Y + tr.Max.Y) / 2
	x0 := tr.Min.X + tr.Dx()/2
	c.touchAt(x0, y, true, false, false)
	if v.touch.kind != "scrub" {
		t.Fatalf("a touch on the timeline is %q, want scrub", v.touch.kind)
	}
	c.touchAt(x0+8, y, false, true, false) // 8 px: under the old 24 px slop
	want := c.trackTime(x0 + 8)
	if v.scrub != want {
		t.Fatalf("scrub %v after 8 px, want %v (it must follow at once)", v.scrub, want)
	}
	if len(seeks) != 0 || v.state != "playing" {
		t.Fatalf("seeked %v / state %s while the finger is down", seeks, v.state)
	}
	drawMu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for {
		drawMu.Lock()
		n := v.prev.gen
		drawMu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	drawMu.Lock()
	if grabs == 0 || v.prev.gen == 0 {
		t.Fatal("no preview picture was fetched")
	}
	v.gest.flush()
	parts := c.videoOverlay()
	found := false
	for _, p := range parts {
		if p.img.Rect.Dx() >= prevW && p.y < c.s.fbH-200 && p.y > c.s.fbH-200-400 {
			found = true
		}
	}
	if !found {
		t.Fatal("no preview part over the timeline")
	}
	c.touchAt(x0+300, y, false, true, false)
	c.touchAt(x0+300, y, false, false, true)
	if len(seeks) != 1 || seeks[0] != c.trackTime(x0+300) {
		t.Fatalf("seeks %v, want one to %v at the lift", seeks, c.trackTime(x0+300))
	}
	if v.scrub != -1 {
		t.Fatal("scrub still on after the lift")
	}
}

// Brightness and volume: half the screen's height is 100 points, the slop doesn't make
// them jump, and a vertical bar shows.
func TestVideoBarsGentle(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	v.controls = false
	H, W := c.s.fbH, c.s.fbW
	cfg := pbSettingsNow()
	cfg.Volume = 50
	c.touchAt(W-300, H/2, true, false, false)
	c.touchAt(W-300, H/2-30, false, true, false) // past the slop: counted from here
	if cfg.Volume != 50 {
		t.Fatalf("volume %d just past the slop, want 50 (no jump)", cfg.Volume)
	}
	c.touchAt(W-300, H/2-30-H/8, false, true, false)
	v.gest.flush()           // set once a frame, from the latest place
	want := 50 + barPoints/8 // an eighth of the screen
	if cfg.Volume != want {
		t.Fatalf("volume %d after an eighth of the screen, want %d", cfg.Volume, want)
	}
	if v.bar != "volume" || v.barVal != want {
		t.Fatalf("bar %q %d", v.bar, v.barVal)
	}
	v.gest.flush()
	if !strings.Contains(c.videoGestureKey(), fmt.Sprintf("volume%d", want)) {
		t.Fatalf("overlay key %q doesn't show the bar", c.videoGestureKey())
	}
	c.touchAt(W-300, H/2-30-H/8, false, false, true)
}

// The settings panel lists what's playing and its rows answer; a tap outside closes it.
func TestVideoSettingsPanel(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	v.subLangs = []string{"en", "fr"}
	c.videoTap("v:menu")
	if !v.menuOpen {
		t.Fatal("the ⚙ pill didn't open the panel")
	}
	rows := c.videoMenuRows()
	text := ""
	for _, r := range rows {
		text += r.name + "=" + r.value + ";"
	}
	for _, want := range []string{"Subtitles=Off", "Speed=1×", "Video=H264 · 1280×720 · 24 fps", "Audio=AAC", "Decoding=Processor"} {
		if !strings.Contains(text, want) {
			t.Fatalf("panel rows %q lack %q", text, want)
		}
	}
	c.videoCompose()
	var cc image.Rectangle
	for _, b := range v.buttons {
		if b.id == "v:m:cc" {
			cc = b.r
		}
	}
	if cc.Empty() {
		t.Fatal("no subtitles row button")
	}
	c.touchAt(cc.Min.X+20, cc.Min.Y+20, true, false, false)
	c.touchAt(cc.Min.X+20, cc.Min.Y+20, false, false, true)
	if !v.ccOpen {
		t.Fatal("the subtitles row didn't open the subtitles list")
	}
	tapID(t, c, v, "v:c:1")
	if v.subLang != "en" || v.ccOpen {
		t.Fatalf("subtitles %q, list open %v after picking English", v.subLang, v.ccOpen)
	}
	c.videoTap("v:menu")
	c.touchAt(20, 20, true, false, false)
	c.touchAt(20, 20, false, false, true)
	if v.menuOpen {
		t.Fatal("a tap outside didn't close the panel")
	}
}

// tapID taps the player's button id where it is drawn.
func tapID(t *testing.T, c *console, v *videoPlayer, id string) {
	t.Helper()
	c.videoCompose()
	for _, b := range v.buttons {
		if b.id == id {
			c.touchAt(b.r.Min.X+20, b.r.Min.Y+20, true, false, false)
			c.touchAt(b.r.Min.X+20, b.r.Min.Y+20, false, false, true)
			return
		}
	}
	t.Fatalf("no button %s", id)
}

// The CC and quality icons sit at the top right and open their short lists.
func TestVideoCCAndQualityIcons(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	v.subLangs = []string{"en", "fr"}
	v.req.ytHeight, v.req.ytHeights = 720, []int{720, 480, 360}
	c.videoCompose()
	var ccR, qR image.Rectangle
	for _, b := range v.buttons {
		switch b.id {
		case "v:cc":
			ccR = b.r
		case "v:quality":
			qR = b.r
		}
	}
	if ccR.Empty() || qR.Empty() || ccR.Min.X < c.s.fbW/2 || qR.Min.X < c.s.fbW/2 || qR.Max.X > ccR.Min.X {
		t.Fatalf("cc %v quality %v: want both at the top right, CC rightmost", ccR, qR)
	}
	tapID(t, c, v, "v:cc")
	if !v.ccOpen {
		t.Fatal("the CC icon didn't open its list")
	}
	tapID(t, c, v, "v:c:2")
	if v.subLang != "fr" {
		t.Fatalf("subtitles %q, want fr", v.subLang)
	}
	tapID(t, c, v, "v:quality")
	if !v.qualityOpen {
		t.Fatal("the quality icon didn't open its list")
	}
	if qualityBadge("1080p") != "HD" || qualityBadge("480p") != "SD" || qualityBadge("4K") != "4K" {
		t.Fatal("quality badges")
	}
}
