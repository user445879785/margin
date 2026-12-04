package main

import (
	"strings"
	"testing"
)

// The quality pill lists the film's sources, best playable first, and a row plays that source
// from where the film is.
func TestVideoQualitySwitch(t *testing.T) {
	c := testConsole(t)
	src := func(title string) *addonStream {
		return &addonStream{Name: "Torrentio", Title: title, InfoHash: strings.Repeat(string(rune('a'+len(title)%26)), 40)}
	}
	s720 := src("Film.720p.x264 👤 300 💾 900 MB")
	s1080 := src("Film.1080p.x264 👤 120 💾 2.1 GB")
	s480 := src("Film.480p 👤 50 💾 400 MB")
	s4k := src("Film.2160p.HEVC 👤 900 💾 14 GB")
	var got *videoReq
	videoOpenHook = func(_ *console, r videoReq) { got = &r }
	defer func() { videoOpenHook = nil }()

	drawMu.Lock()
	defer drawMu.Unlock()
	c.mode, c.screenOn = modeVideo, true
	v := &videoPlayer{req: videoReq{title: "Film", streams: []*addonStream{s4k, s480, s720, s1080}, cur: s720},
		state: "playing", speed: 1, scrub: -1, controls: true, frame: hwFrame, pos: 42,
		probe: &videoProbe{duration: 5400}}
	c.vid = v
	has := func(id string) bool {
		for _, b := range v.buttons {
			if b.id == id {
				return true
			}
		}
		return false
	}
	c.videoOverlay()
	if !has("v:quality") || c.videoQualityLabel() != "720p" {
		t.Fatalf("no quality pill (label %q)", c.videoQualityLabel())
	}
	c.videoTap("v:quality")
	c.videoOverlay()
	if !v.qualityOpen || !has("v:q:3") {
		t.Fatalf("the list didn't open: %v", v.buttons)
	}
	order := []string{}
	for _, s := range v.qualityList {
		order = append(order, s.quality())
	}
	if strings.Join(order, " ") != "1080p 720p 480p 4K" {
		t.Fatalf("order %v, want the best the tablet plays first, 4K last", order)
	}
	c.videoTap("v:q:0")
	if got == nil || got.cur != s1080 || got.start != 42 || got.src != s1080 {
		t.Fatalf("switch request %+v", got)
	}
	for _, a := range got.alts {
		if a == s1080 {
			t.Fatal("the new source is among its own alternatives")
		}
	}
	if v.qualityOpen {
		t.Fatal("the list stayed open")
	}
}
