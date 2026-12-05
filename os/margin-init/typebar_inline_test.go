package main

import (
	"bytes"
	"testing"
)

// YouTube's search is typed into the field itself: each key draws only the field's strip, the
// same as the page draws it, and no bar shows above the keyboard.
func TestSearchTypedInPlace(t *testing.T) {
	c := testConsole(t)
	playboxTestData(t)
	runYtdlpHook = func(args []string) ([]byte, error) { return []byte(`{"entries":[]}`), nil }
	drawMu.Lock()
	defer drawMu.Unlock()
	c.pb.view = "youtube"
	c.setMode(modePlaybox)
	c.tapID("pb:type:ytsearch")
	if !c.pb.typing || !c.skb.visible {
		t.Fatal("not typing")
	}
	r, ok := c.inlineRect()
	if !ok {
		t.Fatalf("the field isn't typed in place: %+v", c.inField)
	}
	barTop := c.skb.y0 - typeBarH
	for _, k := range []string{"l", "o", "f", "i", "\x7f", "i"} {
		before := bytes.Clone(c.s.buf)
		c.pbKey([]byte(k))
		// only the field's rows changed
		for y := 0; y < c.s.H; y++ {
			if y >= r.Min.Y && y < r.Max.Y {
				continue
			}
			if !bytes.Equal(logicalRow(c.s, before, y), logicalRow(c.s, c.s.buf, y)) {
				t.Fatalf("after %q row %d changed outside the field (bar top %d)", k, y, barTop)
			}
		}
		got := bytes.Clone(c.s.buf)
		c.showPage() // the page drawn whole shows the field the same way
		if !bytes.Equal(logicalRow(c.s, got, r.Min.Y+r.Dy()/2), logicalRow(c.s, c.s.buf, r.Min.Y+r.Dy()/2)) {
			t.Fatalf("after %q the field drawn alone differs from the page's", k)
		}
	}
	shot(t, c, "yt-typing-inline")
	c.pb.typing, c.skb.visible = false, false
}

// logicalRow is screen row y (portrait) as bytes, read from buf (the native layout).
func logicalRow(s *Screen, buf []byte, y int) []byte {
	out := make([]byte, 0, s.W*3)
	for x := 0; x < s.W; x++ {
		fx, fy := s.rot.toFB(x, y, s.fbW, s.fbH)
		o := fy*s.stride + fx*4
		out = append(out, buf[o], buf[o+1], buf[o+2])
	}
	return out
}

// The refresh button asks every row again, though they're new.
func TestYouTubeRefresh(t *testing.T) {
	c := testConsole(t)
	playboxTestData(t)
	asked := 0
	runYtdlpHook = func(args []string) ([]byte, error) {
		asked++
		return []byte(`{"entries":[{"id":"ccccccccccc","title":"Trend","duration":300,"channel":"T"}]}`), nil
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	c.pb.view = "youtube"
	c.setMode(modePlaybox)
	waitHeld(t, func() bool { return ytPending.Load() == 0 && len(c.yt.loading) == 0 })
	before := asked
	if _, ok := findBtn(c, "pb:yt:refresh"); !ok {
		t.Fatal("no refresh button")
	}
	c.tapID("pb:yt:refresh")
	waitHeld(t, func() bool { return asked > before && ytPending.Load() == 0 && len(c.yt.loading) == 0 })
	if len(c.yt.refresh) != 0 {
		t.Fatalf("rows still marked: %v", c.yt.refresh)
	}
	shot(t, c, "yt-refresh")
}

// While YouTube's rows load, their cards' shadows show (saved with MARGIN_SHOTS).
func TestYouTubeLoadingShadows(t *testing.T) {
	c := testConsole(t)
	playboxTestData(t)
	release := make(chan struct{})
	runYtdlpHook = func(args []string) ([]byte, error) {
		<-release
		return []byte(`{"entries":[]}`), nil
	}
	defer close(release)
	drawMu.Lock()
	defer drawMu.Unlock()
	ytData.addTopic("Lofi")
	c.pb.view = "youtube"
	c.setMode(modePlaybox)
	shot(t, c, "yt-loading-shadows")
}
