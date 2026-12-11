package main

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"

	"margin-init/ui"
)

// The mini player (2026-12-11, the user: "click on a YouTube channel and go to it, and the video
// minimizes to a small pop-up like YouTube"). Tapping the channel under the title opens its page
// in Playbox (portrait) and the film carries on in a card at the bottom right, over every page:
// on the video chip its layer is simply made small and turned upright for portrait (marginplay's
// "mat"), the card's title and buttons go to the controls layer above it. Tap the picture: the
// player again; ▶/❚❚; ✕ stops it. A film on the processor can't float over the pages (every
// frame would fight the page's drawing): it plays on as sound in the Dynamic Island instead.

const (
	miniW     = 560 // logical (portrait) pixels
	miniFilmH = 315
	miniBarH  = 104
	miniPad   = 26
)

// miniRect is the card's place on the portrait screen.
func (c *console) miniRect() image.Rectangle {
	W, H := c.s.W, c.s.H
	return image.Rect(W-miniPad-miniW, H-miniPad-miniFilmH-miniBarH, W-miniPad, H-miniPad)
}

// videoToChannel opens the playing video's channel, the film going to the mini player. Caller
// holds drawMu.
func (c *console) videoToChannel() {
	v := c.vid
	if v == nil || v.req.yt.ChannelID == "" {
		return
	}
	yv := v.req.yt
	c.yt.sel, c.yt.channel, c.yt.chName = nil, yv.ChannelID, yv.Channel
	c.pb.view = "youtube"
	c.ytNeed("ch:" + yv.ChannelID)
	c.videoMinimize()
}

// videoMinimize shrinks the player into the mini card over Playbox. Caller holds drawMu.
func (c *console) videoMinimize() {
	v := c.vid
	if v == nil {
		return
	}
	if v.hw == nil || v.state == "failed" || v.state == "ended" {
		// On the processor: the sound plays on (the island shows it), from where it was.
		yv, pos := v.req.yt, v.pos
		if yv.ID == "" {
			yv.ID, yv.Title = strings.TrimPrefix(v.req.item.ID, "yt:"), v.req.title
		}
		c.videoSavePos()
		c.stopVideo()
		c.mode = modePlaybox
		c.setScroll(modePlaybox, 0)
		if v.req.item.Type == "youtube" && v.state != "failed" {
			c.listen(videoItem(yv, false))
			if a := c.aud; a != nil {
				a.pos = pos
			}
			c.toastMsg("Playing on as sound: tap the island for the picture")
		}
		c.redrawAll()
		return
	}
	v.mini = true
	v.more.open, v.side.open, v.menuOpen, v.qualityOpen, v.ccOpen = false, false, false, false, false
	v.controls, v.touch = false, videoTouch{}
	c.mode = modePlaybox
	c.setScroll(modePlaybox, 0)
	c.redrawAll()
	c.hwPlace(v)
	c.hwSync(v)
	c.videoMiniDraw()
}

// videoExpand brings the mini player back to the whole screen. Caller holds drawMu.
func (c *console) videoExpand() {
	v := c.vid
	if v == nil || !v.mini {
		return
	}
	v.mini = false
	v.req.from = modePlaybox
	c.endGPUScroll()
	c.mode = modeVideo
	c.skb.visible = false
	s := c.s // black under the film, as when it opened (hwvideo.go)
	clear(s.buf)
	s.markRows(0, s.fbH-1)
	s.FlushFrame()
	v.overlay, v.ovKey = nil, ""
	v.controls, v.ctlUntil = true, time.Now().Add(ctlShowFor)
	c.hwPlace(v)
	c.hwSync(v)
	c.videoRedraw()
}

// hwPlaceMini puts the film's layer in the card, turned upright for the portrait screen.
func (c *console) hwPlaceMini(v *videoPlayer, vw, vh float64) {
	r := c.miniRect()
	fw, fh := miniW, int(float64(miniW)*vh/vw)
	if fh > miniFilmH {
		fw, fh = int(float64(miniFilmH)*vw/vh), miniFilmH
	}
	fw, fh = fw&^1, fh&^1
	lx, ly := r.Min.X+(miniW-fw)/2, r.Min.Y+(miniFilmH-fh)/2
	a, b, cc, d, x, y := c.miniMatrix(lx, ly)
	// mat <w> <h> <dsdx> <dtdx> <dsdy> <dtdy> <x> <y>
	v.hw.send("mat %d %d %d %d %d %d %d %d", fw, fh, a, cc, d, b, x, y)
}

// miniMatrix is the layer's transform for a picture whose top left is at logical (lx, ly):
// where a step right (u) and a step down (v) in the picture land on the panel, and where its
// corner goes. Returned as dsdx, dtdy, dtdx, dsdy (SurfaceFlinger's x' = dsdx*u + dtdy*v,
// y' = dtdx*u + dsdy*v) and the position.
func (c *console) miniMatrix(lx, ly int) (dsdx, dtdy, dtdx, dsdy, x, y int) {
	return miniMat(c.s.rot, c.s.fbW, c.s.fbH, lx, ly)
}

func miniMat(rot Rotation, W, H, lx, ly int) (dsdx, dtdy, dtdx, dsdy, x, y int) {
	ox, oy := rot.toFB(lx, ly, W, H)
	ux, uy := rot.toFB(lx+1, ly, W, H)
	vx, vy := rot.toFB(lx, ly+1, W, H)
	dsdx, dtdx = ux-ox, uy-oy
	dtdy, dsdy = vx-ox, vy-oy
	// The corner of the picture is the pixel's edge, not its centre: a step that goes back
	// (−1) puts the edge one pixel further on.
	x, y = ox, oy
	if dsdx < 0 || dtdy < 0 {
		x++
	}
	if dtdx < 0 || dsdy < 0 {
		y++
	}
	return
}

// miniKey sums up what the card shows.
func (c *console) miniKey() string {
	v := c.vid
	return fmt.Sprint(v.state, v.req.title, v.req.yt.Channel)
}

// videoMiniDraw draws the card (title, channel, ▶/❚❚, ✕; a hole where the film shows) on the
// controls layer, turned into the panel's landscape layout. Caller holds drawMu.
func (c *console) videoMiniDraw() {
	v := c.vid
	if v == nil || !v.mini || v.hw == nil {
		return
	}
	v.ovKey = "mini|" + c.miniKey()
	r := c.miniRect()
	card := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	ovRound(card, card.Rect, 22, color.RGBA{28, 28, 30, 250})
	// The film's hole (the layer under shows through).
	for y := 0; y < miniFilmH; y++ {
		clear(card.Pix[y*card.Stride : y*card.Stride+4*r.Dx()])
	}
	f := apple()
	by := miniFilmH + miniBarH/2
	tw := r.Dx() - 200
	ui.DrawText(card, f.captionBold, 24, by-6, ovWhite, visual(clip(f.captionBold, v.req.title, tw)))
	ui.DrawText(card, f.caption, 24, by+30, sideGrey, visual(clip(f.caption, v.req.yt.Channel, tw)))
	px := r.Dx() - 140
	if v.state == "paused" || v.state == "ended" {
		iconPlayTriangle(card, px+4, by, 20, ovWhite)
	} else {
		ui.Fill(card, image.Rect(px-12, by-20, px-4, by+20), ovWhite)
		ui.Fill(card, image.Rect(px+6, by-20, px+14, by+20), ovWhite)
	}
	cx := r.Dx() - 52
	line(card, cx-14, by-14, cx+14, by+14, 4, ovWhite)
	line(card, cx+14, by-14, cx-14, by+14, 4, ovWhite)
	// Turned into the panel's layout, part by part (the card is small: a pixel at a time).
	W, H := c.s.fbW, c.s.fbH
	ax, ay := c.s.rot.toFB(r.Min.X, r.Min.Y, W, H)
	bx, by2 := c.s.rot.toFB(r.Max.X-1, r.Max.Y-1, W, H)
	nb := image.Rect(min(ax, bx), min(ay, by2), max(ax, bx)+1, max(ay, by2)+1)
	p := newOvPart(nb.Dx(), nb.Dy(), nb.Min.X, nb.Min.Y)
	for y := 0; y < r.Dy(); y++ {
		for x := 0; x < r.Dx(); x++ {
			o := card.PixOffset(x, y)
			if card.Pix[o+3] == 0 {
				continue
			}
			nx, ny := c.s.rot.toFB(r.Min.X+x, r.Min.Y+y, W, H)
			d := p.img.PixOffset(nx-nb.Min.X, ny-nb.Min.Y)
			copy(p.img.Pix[d:d+4], card.Pix[o:o+4])
		}
	}
	v.miniPart = p.seal()
	c.hwRows(v, 0, H, []*ovPart{v.miniPart})
}

// videoMiniTouch: a finger on the card. Caller holds drawMu. True when the card took it.
func (c *console) videoMiniTouch(p TouchPoint) bool {
	v := c.vid
	t := &v.touch
	r := c.miniRect()
	in := (image.Point{p.X, p.Y}).In(r)
	switch {
	case p.Down:
		if !in {
			return false
		}
		*t = videoTouch{down: true, kind: "mini", x0: p.X, y0: p.Y}
		return true
	case t.kind != "mini":
		return false
	case p.Up:
		t.down, t.kind = false, ""
		if !in {
			return true
		}
		switch {
		case p.Y < r.Min.Y+miniFilmH || p.X < r.Max.X-200:
			c.videoExpand()
		case p.X >= r.Max.X-100:
			c.stopVideo()
			c.showPage()
		default:
			c.videoTogglePause()
			c.videoMiniDraw()
		}
	}
	return true
}
