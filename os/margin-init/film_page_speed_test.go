package main

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// A popular film's page, with hundreds of sources, is drawn fast enough that nothing waits for
// it (2026-12-23: Dune's took 3 seconds on the tablet, with the screen's lock held).
func TestFilmPageManySources(t *testing.T) {
	playboxTestData(t)
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	d := &pbDetail{item: metaItem{ID: "tt1", Type: "movie", Name: "Dune: Part Two", Description: "Paul Atreides unites with the Fremen."}, limit: 25, loaded: true}
	for i := 0; i < 600; i++ {
		q := []string{"1080p", "2160p", "720p", "480p"}[i%4]
		d.streams = append(d.streams, &addonStream{Name: "Torrentio\n" + q, InfoHash: fmt.Sprintf("%040d", i), Addon: "Torrentio",
			Title: fmt.Sprintf("Dune.Part.Two.2024.%s.WEBRip.x265.10bit.HDR.DDP5.1.Atmos-GROUP%d\n👤 %d 💾 %d.4 GB ⚙️ ThePirateBay", q, i, (i*7919)%3000, 1+i%30)})
	}
	for i := 0; i < 300; i++ {
		d.subs = append(d.subs, addonSubtitle{URL: "u", Lang: fmt.Sprintf("l%d", i%45)})
	}
	c.mode, c.screenOn = modePlaybox, true
	c.pb.sel = d
	c.pbDetailPage()
	c.pbPut(&pbNav{kind: "sources", d: d})
	c.pbSourcesPage(d)
	t0 := time.Now()
	for i := 0; i < 5; i++ {
		c.pbDetailPage()
		c.pbSourcesPage(d)
	}
	per := time.Since(t0) / 5
	if os.Getenv("MARGIN_SPEED") != "" {
		t.Logf("a film's page with %d sources: %v", len(d.streams), per)
	}
	reads := d.streams[0].facts
	c.pbSourcesPage(d)
	if reads == nil || d.streams[0].facts != reads {
		t.Fatal("the sources' text is read again at every drawing")
	}
	c.pb.sel, c.pb.nav = nil, nil
}
