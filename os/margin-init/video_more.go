package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"log"
	"strconv"
	"strings"
	"time"

	"margin-init/ui"
)

// "More videos" in the player (2026-12-05, the user: "add a similar videos button; they slide
// up and I can scroll them", and a photo of the YouTube app's player). A capsule above the
// timeline opens a sheet over the lower part of the picture: a row of videos like this one
// (YouTube's search for the title's first words, the one playing left out), slid sideways with
// the finger; a tap plays one. The film keeps playing under it.

const (
	moreSheetH = 470
	moreCardW  = 400
	moreCardH  = 225
	moreGap    = 30
)

type videoMore struct {
	open    bool
	loading bool
	err     string
	list    []ytVideo
	off     int         // how far the row is slid
	glide   frameJob    // a fling after the finger lifts
	strip   *image.RGBA // every card, drawn once (the slide copies from it)
	stripK  string      // what the strip shows
	rise    float64     // how far the sheet has come up (0..1): it slides in
	riseJob frameJob
}

// videoMoreQuery is what's searched for: the title's first six words, without "|" parts.
func videoMoreQuery(title string) string {
	title, _, _ = strings.Cut(title, "|")
	w := strings.Fields(title)
	return strings.Join(w[:min(len(w), 6)], " ")
}

// videoMoreToggle opens the sheet (fetching the list the first time) or closes it.
func (c *console) videoMoreToggle() {
	v := c.vid
	if v == nil {
		return
	}
	m := &v.more
	m.open = !m.open
	m.glide.drop()
	if m.open {
		v.ctlUntil = time.Now().Add(time.Hour) // controls stay while the sheet is up
		c.videoMoreRise()
	} else {
		v.ctlUntil = time.Now().Add(ctlShowFor)
	}
	if m.open && m.list == nil && !m.loading {
		m.loading, m.err = true, ""
		self := strings.TrimPrefix(v.req.item.ID, "yt:")
		q := videoMoreQuery(v.req.title)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			ytUserWants("") // the processor goes to this, not to asking ahead
			vs, err := ytSearch(ctx, q, 16)
			drawMu.Lock()
			defer drawMu.Unlock()
			m.loading = false
			if err != nil {
				m.err = shortErr(err)
				log.Printf("playbox: more videos: %v", err)
			} else {
				m.list = m.list[:0]
				for _, x := range vs {
					if x.ID != self {
						m.list = append(m.list, x)
						votesNeed(x.ID)
					}
				}
			}
			if c.vid == v {
				c.videoRedraw()
			}
		}()
	}
	c.videoRedraw()
}

// videoMoreTap plays a video from the sheet (v:more:<i>).
func (c *console) videoMoreTap(id string) bool {
	k, ok := strings.CutPrefix(id, "v:more:")
	if !ok {
		return false
	}
	v := c.vid
	i, err := strconv.Atoi(k)
	if v == nil || err != nil || i < 0 || i >= len(v.more.list) {
		return true
	}
	next := v.more.list[i]
	// Straight to the next video: openVideo stops this one without going back to the page
	// first (closing showed Playbox's page for a moment: the flash between videos).
	c.ytPlay(next, -1)
	return true
}

// videoMoreClamp keeps the row's slide within its cards.
func (c *console) videoMoreClamp(off int) int {
	v := c.vid
	n := len(v.more.list)
	most := max(0, 160+n*(moreCardW+moreGap)-(c.s.fbW-80))
	return min(max(off, 0), most)
}

// videoMoreKey sums up what the sheet shows, for the overlay's key.
func (c *console) videoMoreKey() string {
	v := c.vid
	if v == nil || !v.more.open {
		return ""
	}
	thumbs := 0
	for _, x := range v.more.list {
		if covers.get(x.thumb(), moreCardW, moreCardH) != nil {
			thumbs++
		}
	}
	return fmt.Sprint("more", v.more.loading, v.more.err, len(v.more.list), v.more.off, thumbs, v.more.rise)
}

// videoMoreRise slides the sheet up from the bottom edge (about a fifth of a second, easing
// out), one step a frame. Caller holds drawMu.
func (c *console) videoMoreRise() {
	v := c.vid
	m := &v.more
	m.rise = 0.01
	if animScale == 0 {
		m.rise = 1
		return
	}
	t0 := time.Now()
	var step func()
	step = func() {
		if c.vid != v || !m.open {
			return
		}
		k := min(time.Since(t0).Seconds()/(0.22*animScale), 1)
		m.rise = 1 - (1-k)*(1-k)*(1-k)
		c.videoRedraw()
		if k < 1 {
			c.onFrame(&m.riseJob, step)
		}
	}
	c.onFrame(&m.riseJob, step)
}

// videoMoreStrip draws every card once, side by side, on the sheet's colour; a slide only
// copies the part on show. Drawn again when the list or its thumbnails change.
func (c *console) videoMoreStrip() *image.RGBA {
	v := c.vid
	m := &v.more
	thumbs := 0
	for _, x := range m.list {
		if covers.get(x.thumb(), moreCardW, moreCardH) != nil {
			thumbs++
		}
	}
	key := fmt.Sprint(len(m.list), thumbs, m.list)
	if m.strip != nil && m.stripK == key {
		return m.strip
	}
	f := apple()
	n := len(m.list)
	w := max(160+n*(moreCardW+moreGap), c.s.fbW)
	img := image.NewRGBA(image.Rect(0, 0, w, moreSheetH-110))
	ui.Fill(img, img.Rect, moreBG)
	for i, x := range m.list {
		cx := 80 + i*(moreCardW+moreGap)
		r := image.Rect(cx, 0, cx+moreCardW, moreCardH)
		if cv := covers.get(x.thumb(), moreCardW, moreCardH); cv != nil {
			for k := 0; k < moreCardH; k++ {
				copy(img.Pix[img.PixOffset(cx, k):img.PixOffset(cx+moreCardW, k)], cv.Pix[k*cv.Stride:k*cv.Stride+4*moreCardW])
			}
			for k := 0; k < moreCardH; k++ { // opaque, whatever the picture says
				for j := 0; j < moreCardW; j++ {
					img.Pix[img.PixOffset(cx+j, k)+3] = 255
				}
			}
		} else {
			ovRound(img, r, 16, color.RGBA{60, 60, 60, 255})
		}
		if x.Duration > 0 {
			d := clockText(x.Duration)
			dw := ui.TextWidth(f.caption, d) + 20
			dr := image.Rect(r.Max.X-dw-10, r.Max.Y-50, r.Max.X-10, r.Max.Y-10)
			ovRound(img, dr, 8, color.RGBA{0, 0, 0, 220})
			ui.DrawText(img, f.caption, dr.Min.X+10, dr.Max.Y-11, ovWhite, d)
		}
		lines := wrapText(f.headline, x.Title, moreCardW)
		for k, l := range lines[:min(len(lines), 2)] {
			ui.DrawText(img, f.headline, cx, r.Max.Y+44+k*36, ovWhite, visual(clip(f.headline, l, moreCardW)))
		}
		ui.DrawText(img, f.caption, cx, r.Max.Y+44+min(len(lines), 2)*36, sideGrey, visual(clip(f.caption, ytCardSub(x, true), moreCardW)))
	}
	m.strip, m.stripK = img, key
	return img
}

var moreBG = color.RGBA{24, 24, 26, 255}

// videoMoreParts draws the sheet: its header, and the strip's part on show. Caller holds drawMu.
func (c *console) videoMoreParts() []*ovPart {
	v := c.vid
	if v == nil || !v.more.open {
		return nil
	}
	f := apple()
	W, H := c.s.fbW, c.s.fbH
	rise := v.more.rise
	if rise <= 0 { // opened without the slide (tests): all the way up
		rise = 1
	}
	top := H - int(float64(moreSheetH)*rise)
	p := newOvPart(W, moreSheetH, 0, top)
	ovRound(p.img, image.Rect(40, 0, W-40, moreSheetH+60), 40, moreBG)
	ovText(p.img, f.title, 90, 70, "More videos", false)
	v.buttons = append(v.buttons, button{"v:more", image.Rect(W-200, top, W-40, top+110)})
	line(p.img, W-130, 30, W-100, 60, 5, ovWhite) // a chevron down: close
	line(p.img, W-100, 60, W-70, 30, 5, ovWhite)
	switch {
	case v.more.loading:
		ovText(p.img, f.headline, 90, 200, "Finding videos like this one…", false)
	case v.more.err != "":
		ovText(p.img, f.headline, 90, 200, clip(f.headline, "Couldn't find any: "+v.more.err, W-200), false)
	case len(v.more.list) == 0:
		ovText(p.img, f.headline, 90, 200, "Nothing like this one found.", false)
	default:
		st := c.videoMoreStrip()
		off := min(max(v.more.off, 0), max(st.Rect.Dx()-(W-80), 0))
		const y = 110
		for k := 0; k < st.Rect.Dy() && y+k < moreSheetH; k++ {
			d := p.img.PixOffset(40, y+k)
			s := st.PixOffset(off, k)
			copy(p.img.Pix[d:d+4*(W-80)], st.Pix[s:s+4*min(W-80, st.Rect.Dx()-off)])
		}
		for i := range v.more.list {
			cx := 40 + 80 + i*(moreCardW+moreGap) - off
			if cx+moreCardW < 0 || cx > W {
				continue
			}
			v.buttons = append(v.buttons, button{"v:more:" + strconv.Itoa(i), image.Rect(cx, top+y, cx+moreCardW, H)})
		}
	}
	// Only the rounded top needs looking at: below it the sheet is solid from edge to edge.
	full := p.img
	p.img = full.SubImage(image.Rect(0, 0, W, 48)).(*image.RGBA)
	p.seal()
	p.img = full
	for y := 48; y < moreSheetH; y++ {
		p.spans = append(p.spans, []ovSpan{{40, W - 40}})
	}
	return []*ovPart{p}
}
