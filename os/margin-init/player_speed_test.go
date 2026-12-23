package main

import (
	"image"
	"os"
	"sort"
	"sync/atomic"
	"testing"
	"time"
)

// ctlCount stands for the controls' layer over a chip film: it counts what is sent to it.
type ctlCount struct{ rects, bytes, shows atomic.Int64 }

func (k *ctlCount) controls(x, y, w, h int, pix []byte) error {
	k.rects.Add(1)
	k.bytes.Add(int64(len(pix)))
	return nil
}
func (k *ctlCount) controlsShow(image.Rectangle) error { k.shows.Add(1); return nil }
func (k *ctlCount) controlsOff() error                 { return nil }

// chipPlayer: gestPlayer with its film on a pretend video chip. Caller holds drawMu.
func chipPlayer(t *testing.T, c *console, k hwControls) *videoPlayer {
	v := gestPlayer(t, c)
	h := &hwPlayer{poke: make(chan struct{}, 1), wdone: make(chan struct{}), ctl: k, shown: true, vw: 1280, vh: 720}
	h.in = nopWriteCloser{}
	go h.writeLoop()
	t.Cleanup(func() {
		h.qmu.Lock()
		h.qclosed = true
		h.qmu.Unlock()
		h.wake()
		<-h.wdone
	})
	v.hw, v.frame, v.fhalf = h, hwFrame, false
	return v
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(b []byte) (int, error) { return len(b), nil }
func (nopWriteCloser) Close() error                { return nil }

// What each touch in the player costs before its picture is out, on both ways of playing.
// MARGIN_SPEED=1 prints it (the tablet's Atom is roughly 10-15x slower).
func TestPlayerTouchSpeed(t *testing.T) {
	if os.Getenv("MARGIN_SPEED") == "" {
		t.Skip("set MARGIN_SPEED=1")
	}
	for _, chip := range []bool{false, true} {
		c := testConsole(t)
		drawMu.Lock()
		k := &ctlCount{}
		var v *videoPlayer
		if chip {
			v = chipPlayer(t, c, k)
		} else {
			v = gestPlayer(t, c)
		}
		v.req.item.ID, v.req.item.Type = "yt:abc", "youtube"
		c.videoRedraw()
		measure := func(name string, prep, do func()) {
			var ds []time.Duration
			b0 := k.bytes.Load()
			for i := 0; i < 9; i++ {
				prep()
				t0 := time.Now()
				do()
				ds = append(ds, time.Since(t0))
			}
			sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
			drawMu.Unlock()
			time.Sleep(20 * time.Millisecond)
			drawMu.Lock()
			t.Logf("chip %-5v %-22s %8v   sent %d KB", chip, name, ds[4].Round(10*time.Microsecond), (k.bytes.Load()-b0)/9/1024)
		}
		tap := func(x, y int) func() {
			return func() {
				v.touch.lastTapAt = time.Time{}
				c.touchAt(x, y, true, false, false)
				c.touchAt(x, y, false, false, true)
			}
		}
		W, H := c.s.fbW, c.s.fbH
		empty := tap(W/2, 350)
		measure("show controls", func() { v.controls = false; v.pos += 7; c.videoRedraw() }, empty)
		measure("hide controls", func() { v.controls = true; c.videoRedraw() }, empty)
		v.controls = true
		measure("play/pause", func() {}, func() {
			v.state = map[string]string{"playing": "paused", "paused": "playing"}[v.state]
			c.videoRedraw()
		})
		v.state = "playing"
		measure("a second of the clock", func() { v.pos++ }, c.videoRedraw)
		measure("settings opens", func() { v.menuOpen = false; c.videoRedraw() }, func() { v.menuOpen = true; c.videoRedraw() })
		v.menuOpen = false
		c.videoRedraw()
		tr := c.videoTrack()
		n := 0
		measure("scrub frame", func() { n++ }, func() { v.scrub = c.trackTime(tr.Min.X + 100*n); c.videoGestureFrame("scrub") })
		v.scrub = -1
		c.videoRedraw()
		measure("volume bar frame", func() { n++ }, func() {
			v.bar, v.barVal, v.barUntil = "volume", n%100, time.Now().Add(time.Second)
			c.videoGestureFrame("bar")
		})
		v.bar = ""
		for i := 0; i < 16; i++ {
			v.more.list = append(v.more.list, ytVideo{ID: "v" + string(rune('a'+i)), Title: "A video like this one", Duration: 100})
		}
		v.more.open, v.more.rise = true, 1
		c.videoRedraw()
		measure("more videos slide", func() { n++ }, func() { v.more.off = 37 * (n % 50); c.videoMoreFrame() })
		v.more.open = false
		c.videoRedraw()
		if !chip {
			measure("film frame, controls", func() {}, c.videoCompose)
		}
		_ = H
		drawMu.Unlock()
	}
}
