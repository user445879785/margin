package main

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"
)

// Answers at once to a finger in the player (2026-12-23, user: "the player is so slow
// interactively"): a control lights up on the touch, taps on ±10 add up and the film goes there
// once, and the controls are drawn before they are first asked for.

// videoHit is the control at (x, y); with a panel open only its own rows (and the button that
// opened it) answer. Caller holds drawMu.
func (c *console) videoHit(x, y int) (button, bool) {
	v := c.vid
	mine := []string{""}
	switch {
	case v.menuOpen:
		mine = []string{"v:m:", "v:menu"}
	case v.more.open:
		mine = []string{"v:more"}
	case v.ccOpen:
		mine = []string{"v:c:", "v:cc"}
	case v.qualityOpen:
		mine = []string{"v:q:", "v:quality"}
	}
	for _, b := range v.buttons {
		if !(image.Point{x, y}).In(b.r) {
			continue
		}
		for _, m := range mine {
			if strings.HasPrefix(b.id, m) {
				return b, true
			}
		}
	}
	return button{}, false
}

// videoPress lights the control under a finger that has just come down. Caller holds drawMu.
func (c *console) videoPress(x, y int) {
	v := c.vid
	b, ok := c.videoHit(x, y)
	if !ok || v.frame == nil { // the loading screen draws itself
		return
	}
	v.press = b
	c.onFrame(&v.gest, func() {
		if c.vid == v && v.press.id == b.id {
			c.videoPartsFrame(b.r.Min.Y, b.r.Max.Y)
		}
	})
}

// videoPartsFrame draws what changed in the overlay when it's all in rows y0..y1-1. Caller
// holds drawMu.
func (c *console) videoPartsFrame(y0, y1 int) {
	v := c.vid
	if v == nil || c.mode != modeVideo || !c.screenOn || c.locked || c.pinMode != "" || c.alarm != "" {
		return
	}
	parts := c.videoOverlay()
	v.overlay, v.ovKey = parts, c.videoOverlayKey()
	v.ovBuilds++
	c.videoRecompose(y0, y1, parts)
}

// videoPressPart is the light over the control under the finger. Caller holds drawMu.
func (c *console) videoPressPart() *ovPart {
	b := c.vid.press
	r := b.r.Intersect(image.Rect(0, 0, c.s.fbW, c.s.fbH))
	if b.id == "" || r.Empty() {
		return nil
	}
	rad := 28
	switch b.id {
	case "v:play", "v:back", "v:fwd": // round, as they are
		d := 128
		if b.id == "v:play" {
			d = 172
		}
		m := r.Min.Add(r.Max).Div(2)
		r = image.Rect(m.X-d/2, m.Y-d/2, m.X+d/2, m.Y+d/2)
		rad = d / 2
	}
	return c.ovKeep("press", fmt.Sprint(b), func(func(string, image.Rectangle)) *ovPart {
		p := newOvPart(r.Dx(), r.Dy(), r.Min.X, r.Min.Y)
		ovRound(p.img, p.img.Rect, rad, color.RGBA{255, 255, 255, 70})
		return p.seal()
	})
}

// nudgeWait: how long after the last tap on ±10 the film goes there.
const nudgeWait = 350 * time.Millisecond

// videoNudge adds by seconds to where the film goes. Going somewhere starts the film's stream
// again, seconds on the tablet, and every tap did: now it plays on while the taps add up (shown
// at once on the clock and the line), and goes once. Caller holds drawMu.
func (c *console) videoNudge(by int) {
	v := c.vid
	if v.probe == nil || v.state == "failed" && v.frame == nil {
		return
	}
	if !v.nudging {
		v.nudging, v.nudgeTo, v.nudgeBy = true, v.pos, 0
	}
	v.nudgeTo = max(v.nudgeTo+float64(by), 0)
	if d := v.probe.duration; d > 0 {
		v.nudgeTo = min(v.nudgeTo, d-1)
	}
	v.nudgeBy += by
	switch {
	case v.nudgeBy > 0:
		c.toastVideo(fmt.Sprintf("+%d s", v.nudgeBy))
	case v.nudgeBy < 0:
		c.toastVideo(fmt.Sprintf("−%d s", -v.nudgeBy))
	default:
		v.hud = ""
	}
	v.nudgeGen++
	gen := v.nudgeGen
	time.AfterFunc(nudgeWait, func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.vid != v || !v.nudging || v.nudgeGen != gen {
			return
		}
		to, by := v.nudgeTo, v.nudgeBy
		v.nudging = false
		if by != 0 {
			c.videoSeek(to)
		}
		c.videoRedraw()
	})
}

// videoWarm draws the controls once, unseen, when the film has begun: the first tap finds them
// ready. Caller holds drawMu.
func (c *console) videoWarm(v *videoPlayer) {
	if v.warmed || v.mini || v.state != "playing" || v.frame == nil || v.touch.down {
		return
	}
	v.warmed = true
	if v.controls {
		return
	}
	btns := append([]button(nil), v.buttons...)
	v.controls = true
	c.videoOverlay()
	v.state = "paused" // its middle button too
	c.videoOverlay()
	v.state, v.controls = "playing", false
	v.buttons = append(v.buttons[:0], btns...)
}
