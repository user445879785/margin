package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"log"
	"net/url"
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
	films   []metaItem  // a film's sheet ("More like this"): the titles, by card
	off     int         // how far the row is slid
	glide   frameJob    // a fling after the finger lifts
	strip   *image.RGBA // every card, drawn once (the slide copies from it)
	stripK  string      // what the strip shows
	rise    float64     // how far the sheet has come up (0..1): it slides in
	riseJob frameJob
	bg      *image.RGBA // the sheet without its cards, drawn once
	part    *image.RGBA // the sheet's part, reused from frame to frame
	spans   [][]ovSpan  // where the sheet has ink (the same every frame)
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
	if m.open {
		c.videoMoreLoad(v)
	}
	c.videoRedraw()
}

// videoMoreLoad fetches the list once: the videos YouTube shows beside this one, else (none,
// or YouTube refused) a search for its title. Also asked a few seconds into a video, so the
// sheet opens full. Caller holds drawMu.
func (c *console) videoMoreLoad(v *videoPlayer) {
	m := &v.more
	if m.list != nil || m.loading {
		return
	}
	if t := v.req.item.Type; t == "movie" || t == "series" {
		c.videoMoreFilms(v)
		return
	}
	if v.req.item.Type != "youtube" {
		return
	}
	m.loading, m.err = true, ""
	self := strings.TrimPrefix(v.req.item.ID, "yt:")
	q := videoMoreQuery(v.req.title)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		var vs []ytVideo
		err := fmt.Errorf("not asked in tests")
		if runYtdlpHook == nil || relatedInTests { // tests fake yt-dlp: no real YouTube calls
			vs, err = ytRelatedHook(ctx, self)
		}
		if err != nil || len(vs) < 3 {
			log.Printf("playbox: more videos: beside it: %d (%v): a search instead", len(vs), err)
			ytUserWants("") // the processor goes to this, not to asking ahead
			var found []ytVideo
			if found, err = ytSearch(ctx, q, 16); err == nil {
				vs = append(vs, found...)
			}
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		m.loading = false
		if err != nil && len(vs) == 0 {
			m.err = shortErr(err)
			log.Printf("playbox: more videos: %v", err)
		} else {
			m.list = []ytVideo{}
			seen := map[string]bool{self: true}
			for _, x := range vs {
				if !seen[x.ID] {
					seen[x.ID] = true
					m.list = append(m.list, x)
					votesNeed(x.ID)
				}
			}
		}
		if c.vid == v && m.open {
			c.videoRedraw()
		}
	}()
}

// ytRelatedHook is ytRelated; tests replace it (and set relatedInTests).
var (
	ytRelatedHook  = ytRelated
	relatedInTests bool
)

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
	if i < len(v.more.films) { // a film: its page, where its sources are
		it := v.more.films[i]
		c.closeVideo()
		c.pbOpen(it)
		c.showPage()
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

// videoMoreFrame draws the sheet's rows alone (a slide or its rise): the rest of the screen
// didn't change. Caller holds drawMu.
func (c *console) videoMoreFrame() {
	v := c.vid
	if v == nil || c.mode != modeVideo || !c.screenOn || c.locked || c.pinMode != "" || c.alarm != "" {
		return
	}
	key := c.videoOverlayKey()
	parts := v.overlay
	if key == "" || key != v.ovKey || parts == nil {
		parts = c.videoOverlay()
		v.overlay, v.ovKey = parts, key
		v.ovBuilds++
	}
	c.videoRecompose(c.s.fbH-moreSheetH, c.s.fbH, parts)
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
		c.videoMoreFrame()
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
	// The sheet's own picture (rounded top, title, chevron) is drawn once and copied into a
	// part kept from frame to frame: a slide frame is copies only (it was a new 3.6 MB part
	// with a round shape drawn over it every frame: the slide lagged).
	m := &v.more
	if m.bg == nil || m.bg.Rect.Dx() != W {
		m.bg = image.NewRGBA(image.Rect(0, 0, W, moreSheetH))
		ovRound(m.bg, image.Rect(40, 0, W-40, moreSheetH+60), 40, moreBG)
		ovText(m.bg, f.title, 90, 70, map[bool]string{true: "More like this", false: "More videos"}[len(m.films) > 0 || v.req.item.Type == "movie" || v.req.item.Type == "series"], false)
		line(m.bg, W-130, 30, W-100, 60, 5, ovWhite) // a chevron down: close
		line(m.bg, W-100, 60, W-70, 30, 5, ovWhite)
		m.part, m.spans = nil, nil
	}
	if m.part == nil {
		m.part = image.NewRGBA(m.bg.Rect)
	}
	if len(m.list) > 0 && !m.loading && m.err == "" {
		copy(m.part.Pix[:110*m.part.Stride], m.bg.Pix) // the header: the cards cover the rest
	} else {
		copy(m.part.Pix, m.bg.Pix)
	}
	p := &ovPart{img: m.part, y: top, redrawn: true, solid: true, solidFrom: 48} // under its rounded top
	v.buttons = append(v.buttons, button{"v:more", image.Rect(W-200, top, W-40, top+110)})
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
	// Worked out once (the top never changes).
	if m.spans == nil {
		q := &ovPart{img: m.bg.SubImage(image.Rect(0, 0, W, 48)).(*image.RGBA)}
		q.seal()
		m.spans = q.spans
		for y := 48; y < moreSheetH; y++ {
			m.spans = append(m.spans, []ovSpan{{40, W - 40}})
		}
	}
	p.spans = m.spans
	return []*ovPart{p}
}

// videoMoreFilms fills a film's sheet: the best titles of its first genre (Cinemeta's top list
// for that genre), as YouTube's player offers more videos (2026-12-11, user: "if YouTube has
// better technology than the Playbox player, add it"). Caller holds drawMu.
func (c *console) videoMoreFilms(v *videoPlayer) {
	m := &v.more
	it := v.req.item
	m.loading, m.err = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		genres := it.Genres
		if len(genres) == 0 {
			if full, err := fetchMeta(ctx, metaBase(it.Type, it.ID), it.Type, it.ID); err == nil {
				genres = full.Genres
			}
		}
		var items []metaItem
		var err error
		if len(genres) > 0 {
			items, err = fetchCatalogExtra(ctx, filmsMoreBase, it.Type, "top", "genre="+url.PathEscape(genres[0]))
		} else {
			items, err = fetchCatalog(ctx, filmsMoreBase, it.Type, "top")
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		m.loading = false
		if err != nil && len(items) == 0 {
			m.err = shortErr(err)
		} else {
			m.list, m.films = []ytVideo{}, nil
			for _, x := range items {
				if x.ID == it.ID || len(m.films) >= 20 {
					continue
				}
				sub := x.ReleaseInfo
				if x.IMDbRating != "" {
					sub = strings.TrimPrefix(sub+" · ★ "+x.IMDbRating, " · ")
				}
				pic := x.Background
				if pic == "" {
					pic = x.Poster
				}
				m.films = append(m.films, x)
				m.list = append(m.list, ytVideo{ID: x.ID, Title: x.Name, Img: pic, Channel: sub})
			}
		}
		if c.vid == v && m.open {
			c.videoRedraw()
		}
	}()
}

// filmsMoreBase is where More like this asks (Cinemeta; tests replace it).
var filmsMoreBase = cinemetaBase
