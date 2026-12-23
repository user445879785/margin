package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A YouTube video with its controls up, saved with MARGIN_SHOTS=<dir> to look at the layout.
func TestVideoControlsShot(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	for i := range v.frame { // a mid-grey picture with some texture
		v.frame[i] = byte(90 + (i/4%960)/12)
	}
	v.req.title = "1 Millionaire Boss vs 20 Gen Z Workers (ft. Kevin O'Leary) | Surrounded"
	v.req.item.ID, v.req.item.Type, v.req.item.ReleaseInfo = "yt:abc", "youtube", "Jubilee"
	v.req.ytHeight, v.req.ytHeights = 360, []int{720, 480, 360}
	v.subLangs = []string{"en"}
	v.probe.duration = 5903
	v.pos = 754
	c.videoCompose()
	if out := os.Getenv("MARGIN_SHOTS"); out != "" {
		screenPNG(t, c.s, filepath.Join(out, "player-controls.png"))
		v.state = "paused"
		c.videoCompose()
		screenPNG(t, c.s, filepath.Join(out, "player-paused.png"))
		v.state = "playing"
		c.videoRedraw()
		c.touchAt(c.s.fbW/2, c.s.fbH/2, true, false, false)
		c.videoRedraw()
		screenPNG(t, c.s, filepath.Join(out, "player-pressed.png"))
	}
}

// The More videos sheet: opens over the picture, slides sideways, a tap plays that video.
func TestVideoMoreSheet(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	v.req.title = "1 Millionaire Boss vs 20 Gen Z Workers | Surrounded"
	v.req.item.ID, v.req.item.Type, v.req.item.ReleaseInfo = "yt:abc", "youtube", "Jubilee"
	v.probe.duration = 5903
	v.more.list = []ytVideo{{ID: "a1", Title: "Millionaire vs Students: who pays the rent?", Channel: "Jubilee", Duration: 3720, Views: 1800000, Uploaded: "20261201"},
		{ID: "a2", Title: "20 Gen Z vs 1 Boomer", Channel: "Jubilee", Duration: 2950, Views: 56000, Uploaded: "20261110"}, {ID: "a3", Title: "Kevin O'Leary answers", Channel: "Shark Talk", Duration: 640},
		{ID: "a4", Title: "Five", Channel: "X"}, {ID: "a5", Title: "Six", Channel: "Y"}, {ID: "a6", Title: "Seven", Channel: "Z"}}
	v.more.open = true
	c.videoCompose()
	found := 0
	for _, b := range v.buttons {
		if strings.HasPrefix(b.id, "v:more:") {
			found++
		}
	}
	if found < 3 {
		t.Fatalf("only %d cards can be tapped", found)
	}
	if out := os.Getenv("MARGIN_SHOTS"); out != "" {
		screenPNG(t, c.s, filepath.Join(out, "player-more.png"))
	}
	if m := c.videoMoreClamp(1 << 20); m <= 0 {
		t.Fatalf("six cards should slide, most %d", m)
	}
	if c.videoMoreClamp(-50) != 0 {
		t.Fatal("slid before the first card")
	}
	if q := videoMoreQuery(v.req.title); q != "1 Millionaire Boss vs 20 Gen" {
		t.Fatalf("query %q", q)
	}
}

// A subtitle over a bright picture, saved with MARGIN_SHOTS=<dir>.
func TestVideoSubtitleShot(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	for i := range v.frame {
		v.frame[i] = byte(150 + (i/4%1920)/20)
	}
	v.cues = []subCue{{start: 0, end: 100, text: "So what would you do if you had a million dollars\ntomorrow morning?"}}
	v.pos = 5
	c.videoCompose()
	if out := os.Getenv("MARGIN_SHOTS"); out != "" {
		screenPNG(t, c.s, filepath.Join(out, "player-subtitle.png"))
	}
}
