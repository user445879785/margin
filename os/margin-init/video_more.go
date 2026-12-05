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
	off     int // how far the row is slid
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
	if m.open {
		v.ctlUntil = time.Now().Add(time.Hour) // controls stay while the sheet is up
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
	c.videoTap("v:close")
	c.ytPlay(next, -1)
	return true
}

// videoMoreClamp keeps the row's slide within its cards.
func (c *console) videoMoreClamp(off int) int {
	v := c.vid
	n := len(v.more.list)
	most := max(0, 80+n*(moreCardW+moreGap)-moreGap+80-c.s.fbW)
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
	return fmt.Sprint("more", v.more.loading, v.more.err, len(v.more.list), v.more.off, thumbs)
}

// videoMoreParts draws the sheet. Caller holds drawMu.
func (c *console) videoMoreParts() []*ovPart {
	v := c.vid
	if v == nil || !v.more.open {
		return nil
	}
	f := apple()
	W, H := c.s.fbW, c.s.fbH
	p := newOvPart(W, moreSheetH, 0, H-moreSheetH)
	ovRound(p.img, image.Rect(40, 0, W-40, moreSheetH+60), 40, color.RGBA{18, 18, 18, 235})
	ovText(p.img, f.title, 90, 70, "More videos", false)
	v.buttons = append(v.buttons, button{"v:more", image.Rect(W-200, H-moreSheetH, W-40, H-moreSheetH+110)})
	line(p.img, W-130, 30, W-100, 60, 5, ovWhite) // a chevron down: close
	line(p.img, W-100, 60, W-70, 30, 5, ovWhite)
	switch {
	case v.more.loading:
		ovText(p.img, f.headline, 90, 200, "Finding videos like this one…", false)
	case v.more.err != "":
		ovText(p.img, f.headline, 90, 200, clip(f.headline, "Couldn't find any: "+v.more.err, W-200), false)
	case len(v.more.list) == 0:
		ovText(p.img, f.headline, 90, 200, "Nothing like this one found.", false)
	}
	y := 110
	for i, x := range v.more.list {
		cx := 80 + i*(moreCardW+moreGap) - v.more.off
		if cx+moreCardW < 0 || cx > W {
			continue
		}
		r := image.Rect(cx, y, cx+moreCardW, y+moreCardH)
		if cv := covers.get(x.thumb(), moreCardW, moreCardH); cv != nil {
			for k := 0; k < moreCardH; k++ {
				for j := 0; j < moreCardW; j++ {
					px, py := cx+j, y+k
					if px < 0 || px >= W {
						continue
					}
					o := cv.PixOffset(j, k)
					d := p.img.PixOffset(px, py)
					copy(p.img.Pix[d:d+3], cv.Pix[o:o+3])
					p.img.Pix[d+3] = 255
				}
			}
		} else {
			ovRound(p.img, r, 16, color.RGBA{60, 60, 60, 255})
		}
		if x.Duration > 0 {
			d := clockText(x.Duration)
			dw := ui.TextWidth(f.caption, d) + 20
			dr := image.Rect(r.Max.X-dw-10, r.Max.Y-50, r.Max.X-10, r.Max.Y-10)
			ovRound(p.img, dr, 8, color.RGBA{0, 0, 0, 200})
			ovText(p.img, f.caption, dr.Min.X+10, dr.Max.Y-11, d, false)
		}
		lines := wrapText(f.headline, x.Title, moreCardW)
		for k, l := range lines[:min(len(lines), 2)] {
			ovText(p.img, f.headline, cx, r.Max.Y+44+k*36, clip(f.headline, l, moreCardW), false)
		}
		ovText(p.img, f.caption, cx, r.Max.Y+44+min(len(lines), 2)*36, clip(f.caption, x.Channel, moreCardW), false)
		v.buttons = append(v.buttons, button{"v:more:" + strconv.Itoa(i), image.Rect(cx, H-moreSheetH+y, cx+moreCardW, H)})
	}
	return []*ovPart{p.seal()}
}
