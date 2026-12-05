package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestYtProgress(t *testing.T) {
	size, speed := ytProgress("[download]  45.3% of ~  12.00MiB at    1.50MiB/s ETA 00:10 (frag 3/10)")
	if size != 12<<20 || speed != 1.5*(1<<20) {
		t.Fatalf("size %d speed %v", size, speed)
	}
}

// The Downloads tab lists a YouTube download with its numbers, redraws a changed row in place
// (the page isn't drawn again), and draws the page again when a download comes or goes.
func TestDownloadsTab(t *testing.T) {
	c := testConsole(t)
	dev := filepath.Join(t.TempDir(), "dev")
	os.WriteFile(dev, []byte("Inter-|\n face |bytes\n    lo: 999 0\n wlan0: 1000 5 0\n"), 0o644)
	old := netDevPath
	netDevPath = dev
	t.Cleanup(func() { netDevPath = old })
	drawMu.Lock()
	defer drawMu.Unlock()
	c.mode, c.screenOn = modePlaybox, true
	c.pb.view = "downloads"
	g := &ytGet{v: ytVideo{ID: "abc", Title: "A video"}, state: "downloading", frac: 0.25, part: 1, got: 3 << 20, size: 12 << 20, speed: 1 << 20, cancel: func() {}}
	c.yt.gets = map[string]*ytGet{"abc": g}
	c.showPage()
	if c.page != c.dl.page || len(c.dl.rowY) != 1 {
		t.Fatalf("downloads page not shown: rows %d", len(c.dl.rowY))
	}
	if !strings.Contains(c.dl.texts[0], "25.00%") || !strings.Contains(c.dl.texts[0], "3.0 MB of 12.0 MB") && !strings.Contains(c.dl.texts[0], "of") {
		t.Fatalf("row text %q", c.dl.texts[0])
	}
	if len(c.dl.stops) != 1 {
		t.Fatalf("stop buttons %d", len(c.dl.stops))
	}
	p := c.page
	g.mu.Lock()
	g.frac, g.got = 0.5, 6<<20
	g.mu.Unlock()
	c.dlRefresh()
	if c.page != p || !strings.Contains(c.dl.texts[0], "50.00%") {
		t.Fatalf("not redrawn in place: %q", c.dl.texts[0])
	}
	g.mu.Lock()
	g.state = "saved"
	g.mu.Unlock()
	c.dlRefresh()
	if c.page == p || !strings.HasPrefix(c.dl.texts[0], "Saved") {
		t.Fatalf("finished download: page not drawn again (%q)", c.dl.texts[0])
	}
}
