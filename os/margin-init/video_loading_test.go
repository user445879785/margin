package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The loading screen: the iOS spinner and white text straight on black (no card), in every
// loading state, and quick enough to redraw ~30 times a second. MARGIN_SHOTS=<dir> saves PNGs.
func TestVideoLoadingScreen(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.mode, c.screenOn = modeVideo, true
	cases := []struct {
		name  string
		setup func(v *videoPlayer)
	}{
		{"starting", func(v *videoPlayer) {}},
		{"install", func(v *videoPlayer) { v.state, v.msg = "install", "Downloading ffmpeg… 42%" }},
		{"torrent-nojob", func(v *videoPlayer) { v.state = "torrent" }},
		{"probing", func(v *videoPlayer) { v.state = "probing" }},
		{"starting-probe", func(v *videoPlayer) {
			v.probe = &videoProbe{duration: 6130, w: 1920, h: 1080, rateVal: 23.976, videoCodec: "h264"}
			v.pos = 754
		}},
		{"failed", func(v *videoPlayer) { v.state, v.msg = "failed", "This film can't be played: no video stream" }},
	}
	shots := os.Getenv("MARGIN_SHOTS")
	for _, tc := range cases {
		v := &videoPlayer{req: videoReq{title: "Halloween"}, state: "starting", speed: 1, ctx: ctx, cancel: cancel,
			scrub: -1, loadAt: time.Now().Add(-7420 * time.Millisecond)}
		tc.setup(v)
		c.vid = v
		t0 := time.Now()
		c.videoCompose()
		took := time.Since(t0)
		t.Logf("%s: one redraw %v", tc.name, took)
		status, _, lines, _ := c.loadingInfo(time.Now())
		if status == "" {
			t.Fatalf("%s: no status line", tc.name)
		}
		if tc.name != "failed" && fmt.Sprint(lines) == "[]" && v.clockAt.Empty() {
			t.Fatalf("%s: no info lines", tc.name)
		}
		// No card: the corners of the loading area stay black.
		p := c.videoLoadingCard() // the text part: nothing behind the text
		for _, pt := range [][2]int{{2, p.img.Rect.Dy() / 2}, {p.img.Rect.Dx() - 3, p.img.Rect.Dy() / 2}} {
			if a := p.img.RGBAAt(pt[0], pt[1]).A; a != 0 {
				t.Fatalf("%s: something drawn behind the text at %v (alpha %d)", tc.name, pt, a)
			}
		}
		if shots != "" {
			screenPNG(t, c.s, filepath.Join(shots, "loading-"+tc.name+".png"))
		}
	}
	c.vid = nil
}

// The spinner's light goes round smoothly (a new position every 1/60 of a round, once round
// per spinTurn) over spokes that stand still.
func TestSpinnerTurns(t *testing.T) {
	base := time.UnixMilli(1_000_000_000_000)
	base = base.Add(-time.Duration(base.UnixMilli()%spinTurn.Milliseconds()) * time.Millisecond)
	if p := spinnerPos(base); p != 0 {
		t.Fatalf("at the start of a turn: position %d", p)
	}
	step := spinTurn / spinPositions
	if p := spinnerPos(base.Add(step + time.Millisecond)); p != 1 {
		t.Fatalf("one step on: position %d", p)
	}
	if p := spinnerPos(base.Add(spinTurn)); p != 0 {
		t.Fatalf("a whole turn on: position %d", p)
	}
	a, _ := spinSprite(0, 84, false)
	b, _ := spinSprite(15, 84, false)
	if string(a.Pix) == string(b.Pix) {
		t.Fatal("a quarter turn on, the spinner looks the same")
	}
	if a2, _ := spinSprite(0, 84, false); a2 != a {
		t.Fatal("the spinner's positions aren't kept")
	}
	// The spokes stand still: only how bright each one is changes.
	for i := 3; i < len(a.Pix); i += 4 {
		if (a.Pix[i] == 0) != (b.Pix[i] == 0) {
			t.Fatalf("a spoke moved (pixel %d)", i/4)
		}
	}
}

// A spinner step redraws only the spinner's rows, and the result equals a whole redraw.
func TestSpinnerFrameOnlyItsRows(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.mode, c.screenOn = modeVideo, true
	v := &videoPlayer{req: videoReq{title: "Buddy"}, state: "starting", speed: 1, ctx: ctx, cancel: cancel, scrub: -1, loadAt: time.Now()}
	c.vid = v
	c.videoCompose()
	var sp *ovPart
	for _, p := range v.overlay {
		if p.spin {
			sp = p
		}
	}
	if sp == nil {
		t.Fatal("no spinner part on the loading screen")
	}
	var ck *ovPart
	for _, p := range v.overlay {
		if p.clock {
			ck = p
		}
	}
	if ck == nil {
		t.Fatal("no running clock on the loading screen")
	}
	t0 := time.Now()
	spinNow = func() time.Time { return t0.Add(spinTurn / 4) }
	defer func() { spinNow = time.Now }()
	before := append([]byte(nil), c.s.buf...)
	c.videoLoadingFrame(false)
	H, st := c.s.fbH, c.s.stride
	changed := false
	in := func(y int, p *ovPart) bool { return y >= p.y && y < p.y+p.img.Rect.Dy() }
	for y := 0; y < H; y++ {
		same := string(before[y*st:(y+1)*st]) == string(c.s.buf[y*st:(y+1)*st])
		if !same && !in(y, sp) && !in(y, ck) {
			t.Fatalf("row %d outside the spinner (%d..%d) and the clock (%d..%d) changed", y, sp.y, sp.y+sp.img.Rect.Dy(), ck.y, ck.y+ck.img.Rect.Dy())
		}
		changed = changed || !same
	}
	if !changed {
		t.Fatal("the spinner step changed nothing")
	}
	// The strip redraw leaves the screen as a whole redraw with the same parts would.
	strip := append([]byte(nil), c.s.buf...)
	c.videoRecompose(0, H, v.overlay)
	if string(strip) != string(c.s.buf) {
		t.Fatal("redrawing the spinner's rows alone left a different screen than a whole redraw")
	}
	c.vid = nil
}

// The loading card's words are drawn off the lock and swapped in: only the rows whose words
// changed are redrawn, and the screen ends as a whole redraw would leave it.
func TestLoadingCardSwappedIn(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.mode, c.screenOn = modeVideo, true
	v := &videoPlayer{req: videoReq{title: "Buddy"}, state: "probing", msg: "Trying again (1 of 3)…", speed: 1, ctx: ctx, cancel: cancel, scrub: -1, loadAt: time.Now()}
	c.vid = v
	c.videoCompose()
	nb := len(v.buttons)
	before := append([]byte(nil), c.s.buf...)
	v.msg = "Trying again (2 of 3)…"
	c.videoLoadingText(v)
	if !v.cardBusy {
		t.Fatal("changed words didn't start a card drawing")
	}
	drawMu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		drawMu.Lock()
		if !v.cardBusy {
			break
		}
		drawMu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the card wasn't swapped in")
		}
		time.Sleep(5 * time.Millisecond)
	}
	defer drawMu.Unlock()
	if len(v.buttons) != nb {
		t.Fatalf("buttons %d after the swap, %d before", len(v.buttons), nb)
	}
	var card *ovPart
	for _, p := range v.overlay {
		if p.live && !p.spin && !p.clock {
			card = p
		}
	}
	H, st := c.s.fbH, c.s.stride
	changed := 0
	for y := 0; y < H; y++ {
		if string(before[y*st:(y+1)*st]) != string(c.s.buf[y*st:(y+1)*st]) {
			changed++
			if y < card.y || y >= card.y+card.img.Rect.Dy() {
				t.Fatalf("row %d outside the card changed", y)
			}
		}
	}
	if changed == 0 || changed > card.img.Rect.Dy()/2 {
		t.Fatalf("%d rows changed for one changed line (card %d rows)", changed, card.img.Rect.Dy())
	}
	got := append([]byte(nil), c.s.buf...)
	c.videoRecompose(0, H, v.overlay)
	if string(got) != string(c.s.buf) {
		t.Fatal("the swapped card left a different screen than a whole redraw")
	}
	// Same words again: nothing to draw.
	c.videoLoadingText(v)
	if v.cardBusy {
		t.Fatal("unchanged words drew the card again")
	}
	c.vid = nil
}
