package main

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// A Playbox film with hundreds of sources answers a finger like a YouTube video does: its list of
// sources isn't put in order again at every frame. (2026-12-23, "stuck at raising volume, the
// slider lags and everything lags": in films only, never on YouTube.)
func TestFilmPlayerManySources(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := chipPlayer(t, c, &ctlCount{})
	v.req.item.ID, v.req.item.Type = "tt1", "movie"
	for i := 0; i < 600; i++ {
		q := []string{"1080p", "2160p", "720p", "480p"}[i%4]
		v.req.streams = append(v.req.streams, &addonStream{Name: "Torrentio\n" + q, InfoHash: fmt.Sprintf("%040d", i), Addon: "Torrentio",
			Title: fmt.Sprintf("Dune.Part.Two.2024.%s.WEBRip.x264-GROUP%d\n👤 %d 💾 %d.4 GB ⚙️ ThePirateBay", q, i, 1+(i*7919)%3000, 1+i%30)})
	}
	v.req.cur = v.req.streams[0]
	c.videoRedraw()
	n := 60
	t0 := time.Now()
	for i := 0; i < n; i++ {
		v.bar, v.barVal, v.barUntil = "volume", i, time.Now().Add(time.Second)
		c.videoGestureFrame("bar")
	}
	if os.Getenv("MARGIN_SPEED") != "" {
		t.Logf("a frame of the volume bar, film with %d sources: %v", len(v.req.streams), time.Since(t0)/time.Duration(n))
	}
	if a := testing.AllocsPerRun(5, func() { c.videoQualityLabel() }); a > 5 {
		t.Fatalf("the sources are sorted again for every frame (%.0f allocations)", a)
	}
	// Another source playing, or more of them: the list is made again.
	if got := c.videoQualityLabel(); got != "1080p" {
		t.Fatalf("label %q", got)
	}
	v.req.cur = v.req.streams[2]
	if got := c.videoQualityLabel(); got != "720p" {
		t.Fatalf("label %q after a change of source", got)
	}
	v.req.streams = v.req.streams[2:3]
	if got := c.videoQualityLabel(); got != "" {
		t.Fatalf("label %q with one source", got)
	}
}
