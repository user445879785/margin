package main

import (
	"bytes"
	"errors"
	"image"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// slidesPage opens Playbox's Home with its slides, with or without the GPU. Caller holds drawMu.
func slidesPage(t *testing.T, gpu bool) (c *console, y, pitch int) {
	c = playboxScreens(t)
	c.cfg.Animations, c.cfg.SmoothScroll = true, true
	oldScale := animScale
	animScale = 1
	t.Cleanup(func() { animScale = oldScale })
	var a, b []metaItem
	for i := range 5 {
		id := string(rune('0' + i))
		a = append(a, metaItem{ID: "tt000000" + id, Type: "movie", Name: "M" + id, Background: "https://pics.test/bM" + id + ".jpg"})
		b = append(b, metaItem{ID: "tt100000" + id, Type: "series", Name: "S" + id, Background: "https://pics.test/bS" + id + ".jpg"})
	}
	c.pb.disc = []pbSection{{id: "0", items: a}, {id: "1", items: b}}
	c.pb.homeAsked, c.pb.discAt = true, time.Now()
	c.pb.view = "discover"
	c.showPage()
	if gpu {
		c.useGPU(newSoftGPU(c.s))
	}
	r := c.rowByID("slides")
	if r == nil {
		t.Fatal("no slides on Home")
	}
	if !r.paged || r.contentW-r.r.Dx() < 9*r.snap {
		t.Fatalf("slides: paged %v, %d wide, pitch %d", r.paged, r.contentW, r.snap)
	}
	return c, c.barH + r.r.Min.Y + 200, r.snap
}

func still(t *testing.T, c *console) {
	t.Helper()
	for end := time.Now().Add(6 * time.Second); c.sc.gpuOn || c.sc.cpuOn; {
		if time.Now().After(end) {
			t.Fatal("still moving")
		}
		drawMu.Unlock()
		time.Sleep(10 * time.Millisecond)
		drawMu.Lock()
	}
}

func swipeSlides(c *console, y, from, to int, speed float64) {
	c.pageTouch(TouchPoint{Down: true, X: from, Y: y})
	for k := 1; k <= 5; k++ {
		c.pageTouch(TouchPoint{Moved: true, X: from + (to-from)*k/5, Y: y})
	}
	now, at := time.Now(), c.rowOffset("slides")+c.sc.stretch
	c.sc.samples = []scrollSample{{now.Add(-50 * time.Millisecond), at - int(speed/20)}, {now, at}}
	c.pageTouch(TouchPoint{Up: true, X: to, Y: y})
}

// One swipe, one film: however hard it's flicked, both ways, at both ends, and when a finger
// lands before the last one came to rest.
func TestSlidesGoOneByOne(t *testing.T) {
	for _, gpu := range []bool{true, false} {
		name := map[bool]string{true: "gpu", false: "processor"}[gpu]
		t.Run(name, func(t *testing.T) {
			drawMu.Lock()
			defer drawMu.Unlock()
			c, y, pitch := slidesPage(t, gpu)
			at := func(what string, want int) {
				t.Helper()
				still(t, c)
				if got := c.rowOffset("slides"); got != want*pitch {
					t.Fatalf("%s: at %d (%.2f films), want film %d", what, got, float64(got)/float64(pitch), want)
				}
			}
			swipeSlides(c, y, 1000, 200, 15000)
			at("a hard flick", 1)
			swipeSlides(c, y, 1100, 60, 30000)
			at("a harder one", 2)
			swipeSlides(c, y, 800, 500, 0)
			at("a slow pull past a fifth", 3)
			swipeSlides(c, y, 800, 700, 0)
			at("a small nudge", 3)
			swipeSlides(c, y, 200, 1000, -15000)
			at("back", 2)
			swipeSlides(c, y, 200, 1000, -15000)
			at("back again", 1)
			swipeSlides(c, y, 200, 1000, -15000)
			swipeSlides(c, y, 200, 1000, -15000) // at once: from the one it was going to
			at("two quick ones", 0)
			swipeSlides(c, y, 200, 1000, -15000)
			at("before the first", 0)
			for i := 1; i <= 11; i++ {
				swipeSlides(c, y, 1000, 300, 9000)
				at("through them all", min(i, 9))
			}
			if c.pbNavTop() != nil {
				t.Fatal("a swipe opened a film")
			}
		})
	}
}

// A finger that stops a gliding slide isn't a tap on it, and the slide goes on to its place.
func TestSlideCaughtIsNoTap(t *testing.T) {
	drawMu.Lock()
	defer drawMu.Unlock()
	c, y, pitch := slidesPage(t, true)
	swipeSlides(c, y, 1000, 500, 5000)
	drawMu.Unlock()
	time.Sleep(20 * time.Millisecond)
	drawMu.Lock()
	c.pageTouch(TouchPoint{Down: true, X: 600, Y: y})
	c.pageTouch(TouchPoint{Up: true, X: 600, Y: y})
	still(t, c)
	if c.pbNavTop() != nil {
		t.Fatal("it opened the film under the finger")
	}
	if got := c.rowOffset("slides"); got != pitch {
		t.Fatalf("it stopped at %d, want %d", got, pitch)
	}
}

// Left alone, the slides move on by one, and stay at the last instead of running back.
func TestSlidesMoveOnByOne(t *testing.T) {
	drawMu.Lock()
	defer drawMu.Unlock()
	c, _, pitch := slidesPage(t, true)
	step := func() {
		c.pb.slideAt = time.Now().Add(-time.Minute)
		c.lastInput = time.Now().Add(-time.Minute)
		c.page.tick()
		still(t, c)
		c.page.tick() // the dots
	}
	for want := 1; want <= 11; want++ {
		step()
		if got := c.rowOffset("slides"); got != min(want, 9)*pitch {
			t.Fatalf("step %d: at %d", want, got)
		}
	}
}

// The loading wheel turns.
func TestWheelTurns(t *testing.T) {
	drawMu.Lock()
	defer drawMu.Unlock()
	c := playboxScreens(t)
	p := c.px("", 900)
	p.loading(300)
	c.page = p.page
	c.blitPage()
	if len(c.page.spins) != 1 {
		t.Fatal("no wheel on the page")
	}
	at := c.page.spins[0].at
	seen := map[string]bool{}
	for range 8 {
		if !c.spin() {
			t.Fatal("it doesn't turn")
		}
		seen[string(cloneRGBA(c.page.img.SubImage(at).(*image.RGBA)).Pix)] = true
		time.Sleep(spinStep)
	}
	if len(seen) < 6 {
		t.Fatalf("only %d positions in a turn", len(seen))
	}
	if !bytes.Equal(c.s.buf, func() []byte { b := bytes.Clone(c.s.buf); c.blitPage(); return b }()) {
		t.Fatal("the screen isn't the page")
	}
}

type failFirst struct {
	n    atomic.Int32
	next http.RoundTripper
}

func (f *failFirst) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/stream/") && f.n.Add(1) == 1 {
		return nil, errors.New("connection reset")
	}
	return f.next.RoundTrip(r)
}

// An add-on that the network dropped is asked once more before "no sources".
func TestSourcesAskedAgain(t *testing.T) {
	drawMu.Lock()
	c := playboxScreens(t)
	addons.list = addons.list[:1]
	cl := &http.Client{Transport: &failFirst{next: pbFakeWeb(playboxWeb)}}
	webClient = func() *http.Client { return cl }
	c.pbOpen(metaItem{ID: "tt0000000", Type: "movie", Name: "M"})
	d := c.pb.sel
	drawMu.Unlock()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		drawMu.Lock()
		n, busy := len(d.playable()), d.loading
		drawMu.Unlock()
		if n > 0 {
			return
		}
		if busy == 0 {
			break
		}
	}
	t.Fatal("no sources after one dropped answer")
}

// A picture that only failed to arrive isn't "missing": the blurry poster doesn't take its place.
func TestSlowPictureIsntMissing(t *testing.T) {
	cc := newCoverCache()
	cc.failed["slow"] = &coverFail{}
	cc.failed["gone"] = &coverFail{gone: true}
	if cc.missing("slow") || !cc.missing("gone") {
		t.Fatal("slow:", cc.missing("slow"), "gone:", cc.missing("gone"))
	}
}
