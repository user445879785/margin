package main

import (
	"image"
	"os"
	"testing"
	"time"
)

// One frame of a finger on the timeline: the bottom band and the preview, drawn and sent.
// MARGIN_SPEED=1 prints what it costs on this machine (the tablet is ~10-15x slower).
func TestScrubFrameSpeed(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	v.req.item.ID, v.req.item.Type = "yt:abc", "youtube"
	w, h := previewSize(v.probe)
	v.prev.pics = map[int]*image.RGBA{}
	for k := 0; k < 200; k++ {
		v.prev.pics[k] = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	c.videoCompose()
	tr := c.videoTrack()
	n := 120
	t0 := time.Now()
	for i := 0; i < n; i++ {
		v.scrub = c.trackTime(tr.Min.X + (tr.Dx()*i)/n)
		c.videoGestureFrame("scrub")
	}
	per := time.Since(t0) / time.Duration(n)
	if os.Getenv("MARGIN_SPEED") != "" {
		t.Logf("scrub frame: %v", per)
	}
	v.scrub = -1
}

// One frame of the More videos sheet sliding sideways under a finger.
func TestMoreSlideFrameSpeed(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	v.req.item.ID, v.req.item.Type = "yt:abc", "youtube"
	for i := 0; i < 14; i++ {
		v.more.list = append(v.more.list, ytVideo{ID: "vid" + string(rune('a'+i)) + "1234567", Title: "A video about something long enough to wrap", Channel: "Chan", Duration: 600})
	}
	v.more.open, v.more.rise = true, 1
	c.videoCompose()
	most := c.videoMoreClamp(1 << 30)
	n := 120
	t0 := time.Now()
	for i := 0; i < n; i++ {
		v.more.off = most * i / n
		c.videoMoreFrame()
	}
	if os.Getenv("MARGIN_SPEED") != "" {
		t.Logf("more slide frame: %v", time.Since(t0)/time.Duration(n))
	}
}
