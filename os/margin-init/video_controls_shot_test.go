package main

import (
	"os"
	"path/filepath"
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
	v.req.ytHeight, v.req.ytHeights = 360, []int{720, 480, 360}
	v.subLangs = []string{"en"}
	v.probe.duration = 5903
	v.pos = 754
	c.videoCompose()
	if out := os.Getenv("MARGIN_SHOTS"); out != "" {
		screenPNG(t, c.s, filepath.Join(out, "player-controls.png"))
	}
}
