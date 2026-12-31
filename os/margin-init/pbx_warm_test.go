package main

import (
	"testing"
	"time"
)

// A film's page loads its start in the background: Play then opens at once, and leaving the
// page stops it.
func TestPlayboxWarmStart(t *testing.T) {
	c := playboxScreens(t)
	testEngine(t)
	src, seeder, _ := seedFilm(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	backgroundRedraws = true
	defer func() { backgroundRedraws = false }()
	open := func() *pbDetail {
		c.pbShow(metaItem{ID: "tt0000001", Type: "movie", Name: "M Title 1"})
		d := c.pb.sel
		waitHeld(t, func() bool { return !d.asking && d.loading == 0 })
		c.pbDropWarm(d)
		d.streams = []*addonStream{src}
		c.pbWarmUp(d)
		if d.run == nil {
			t.Fatal("nothing loads in the background")
		}
		return d
	}
	d := open()
	w := d.run
	waitHeld(t, func() bool { return w.job != nil })
	j := w.job
	j.t.AddClientPeer(seeder)
	for i := 0; i < 80 && !w.ready; i++ {
		drawMu.Unlock()
		time.Sleep(100 * time.Millisecond)
		drawMu.Lock()
	}
	if !w.ready || w.part < 1 {
		t.Fatalf("ready %v at %.2f", w.ready, w.part)
	}
	if _, can, ready, _ := c.playLabel(d); !can || !ready {
		t.Fatal("Play isn't pink once the start is here")
	}
	c.showPage()
	look(t, c, "film-ready", 0)

	c.tapID("pb:back")
	waitHeld(t, func() bool { return w.over })
	drawMu.Unlock()
	waitState(t, j, "stopped", 5*time.Second)
	drawMu.Lock()
}
