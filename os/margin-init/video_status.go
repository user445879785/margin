package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"sync"
	"time"

	"margin-init/ui"
)

// The status bar inside the player (2026-12-05, the user: "when I watch a video I don't know if
// the tablet is full battery or not"): when the controls show, the time and date on the left and
// Bluetooth, Wi-Fi, the battery's percentage and the battery on the right, across the top of the
// landscape screen (in the black band above a 16:9 picture).

type videoStatus struct {
	clock, date string
	pct         int
	charging    bool
	wifi, bt    bool
}

var vidStatus struct {
	sync.Mutex
	at time.Time
	s  videoStatus
}

// videoStatusNow reads the bar's values at most every 5 seconds (the overlay's key asks every
// frame).
func videoStatusNow() videoStatus {
	vidStatus.Lock()
	defer vidStatus.Unlock()
	if time.Since(vidStatus.at) < 5*time.Second {
		now := time.Now().In(displayZone)
		vidStatus.s.clock, vidStatus.s.date = now.Format("15:04"), now.Format("Mon 2 Jan")
		return vidStatus.s
	}
	now := time.Now().In(displayZone)
	pct, ch := ui.ReadBattery()
	vidStatus.s = videoStatus{clock: now.Format("15:04"), date: now.Format("Mon 2 Jan"), pct: pct, charging: ch,
		wifi: wifiAddr() != "", bt: btConnected()}
	vidStatus.at = time.Now()
	return vidStatus.s
}

func (s videoStatus) key() string { return fmt.Sprint(s) }

// videoStatusPart draws the bar: 56 px tall across the top.
func (c *console) videoStatusPart(s videoStatus) *ovPart {
	W := c.videoAreaW()
	f := apple()
	p := newOvPart(W, 56, 0, 0)
	cy := 38
	ovText(p.img, f.captionBold, 40, cy, s.clock, true)
	ovText(p.img, f.caption, 40+ui.TextWidth(f.captionBold, s.clock)+14, cy, s.date, true)
	x := W - 40
	white, faint := ovWhite, color.RGBA{255, 255, 255, 110}
	// The battery: outline, the charge inside (green charging, red low), a nub.
	br := image.Rect(x-50, 28-11, x-6, 28+11)
	ovRound(p.img, br, 7, white)
	ovRound(p.img, br.Inset(2), 5, color.RGBA{0, 0, 0, 255})
	ovRound(p.img, image.Rect(br.Max.X+2, br.Min.Y+7, br.Max.X+6, br.Max.Y-7), 2, white)
	if s.pct >= 0 {
		fill := white
		switch {
		case s.charging:
			fill = color.RGBA{52, 199, 89, 255}
		case s.pct <= 20:
			fill = color.RGBA{255, 59, 48, 255}
		}
		in := br.Inset(4)
		ovRound(p.img, image.Rect(in.Min.X, in.Min.Y, in.Min.X+max(in.Dx()*s.pct/100, 4), in.Max.Y), 3, fill)
		label := fmt.Sprintf("%d%%", s.pct)
		if s.charging {
			label = "⚡ " + label
		}
		x = br.Min.X - 12 - ui.TextWidth(f.caption, visual(label))
		ovText(p.img, f.caption, x, cy, label, true)
	} else {
		x = br.Min.X
	}
	// Wi-Fi: three arcs and a dot, faint when not connected.
	wc := white
	if !s.wifi {
		wc = faint
	}
	wx, wy := x-34, 28+10
	for _, rad := range []int{8, 16, 24} {
		for a := 225.0; a <= 315; a += 3 {
			th := a * math.Pi / 180
			ovCircle(p.img, wx+int(float64(rad)*math.Cos(th)), wy+int(float64(rad)*math.Sin(th)), 2, wc)
		}
	}
	ovCircle(p.img, wx, wy, 3, wc)
	if s.bt { // the Bluetooth rune, left of the Wi-Fi
		bx, by := wx-48, 28
		pts := [][2]int{{-6, -6}, {6, 6}, {0, 12}, {0, -12}, {6, -6}, {-6, 6}}
		for i := 0; i+1 < len(pts); i++ {
			for t := 0.0; t <= 1; t += 0.04 {
				ovCircle(p.img, bx+pts[i][0]+int(t*float64(pts[i+1][0]-pts[i][0])), by+pts[i][1]+int(t*float64(pts[i+1][1]-pts[i][1])), 1, white)
			}
		}
	}
	return p.seal()
}
