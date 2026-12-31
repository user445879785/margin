package main

import (
	"image"
	"image/color"
	"strconv"
	"testing"
	"time"
)

// pinFill gives a feed n pins whose pictures are in memory.
func pinFill(c *console, n int) *pinFeed {
	f := newPinFeed()
	f.ended = true
	for i := range n {
		f.pins = append(f.pins, pin{ID: strconv.Itoa(i), Title: "A pin with a name", W: 474, H: 500 + i%5*90, Thumb: "https://i.pinimg.com/" + strconv.Itoa(i)})
	}
	c.pins.feed, c.pins.feedFor = f, pinTopics[0]
	pinWarm(f.pins)
	return f
}

func pinWarm(pins []pin) {
	places, _ := pinColumns(pins, 1200, 0, pinPageTall)
	for i, pl := range places {
		img := image.NewRGBA(image.Rect(0, 0, pl.r.Dx(), pl.r.Dy()))
		for j := range img.Pix {
			img.Pix[j] = uint8(j*7 + i)
		}
		img.SetRGBA(0, 0, color.RGBA{255, 0, 0, 255})
		pinCovers.mu.Lock()
		pinCovers.keep(coverKey{pins[i].Thumb, pl.r.Dx(), pl.r.Dy()}, img)
		pinCovers.mu.Unlock()
	}
}

// TestPinsSpeed: a page of pins whose pictures are in memory is drawn in a few frames' time.
func TestPinsSpeed(t *testing.T) {
	c := pinConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	c.locked, c.screenOn, c.mode = false, true, modePins
	for _, n := range []int{25, 75} {
		pinFill(c, n)
		c.showPage()
		const times = 20
		began := time.Now()
		for range times {
			c.showPage()
		}
		t.Logf("%d pins, page %d tall: %v", n, c.page.img.Rect.Dy(), time.Since(began)/times)
	}
}
