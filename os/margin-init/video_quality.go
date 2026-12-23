package main

import (
	"fmt"
	"image"
	"sort"
	"strconv"
	"strings"

	"margin-init/ui"
)

// Changing the quality while a film plays, as Stremio does (2026-12-04, user: "add quality
// changing meanwhile playing like the stremio does"): the top bar's "1080p ▾" pill opens a
// list of the film's other sources, best picture first; picking one plays it from where the
// film is. Sources the tablet can't play well (4K, HEVC, AV1) are listed last, marked.

const qualityRows = 7

// videoQualityLabel is the pill's label: the quality of the source playing, or "" when the film
// has no other source to change to. Caller holds drawMu.
func (c *console) videoQualityLabel() string {
	v := c.vid
	if v != nil && v.req.ytHeight > 0 && len(v.req.ytHeights) >= 2 {
		return strconv.Itoa(v.req.ytHeight) + "p"
	}
	if v == nil || v.req.cur == nil || len(c.videoQualityChoices()) < 2 {
		return ""
	}
	return v.req.cur.quality()
}

// choicesKey is what videoQualityChoices was made from.
type choicesKey struct {
	first, last, cur *addonStream
	n                int
}

// videoQualityChoices: the sources to choose from (the one playing included), best first. Every
// frame asks (videoOverlayKey), so the list is kept: a film has hundreds of sources, and putting
// them in order at each step of the volume or the timeline froze the player (2026-12-23).
// Caller holds drawMu.
func (c *console) videoQualityChoices() []*addonStream {
	v := c.vid
	if v == nil || len(v.req.streams) == 0 {
		return nil
	}
	n := len(v.req.streams)
	k := choicesKey{v.req.streams[0], v.req.streams[n-1], v.req.cur, n}
	if v.choicesOf != k {
		v.choicesOf, v.choices = k, c.videoSortChoices()
	}
	return v.choices
}

func (c *console) videoSortChoices() []*addonStream {
	v := c.vid
	var out []*addonStream
	seen := map[string]bool{}
	for _, s := range v.req.streams {
		if s == nil || seen[s.key()] || !s.isTorrent() && s.playableURL() == "" {
			continue
		}
		if s != v.req.cur && s.isTorrent() && s.seeders() == 0 {
			continue // nobody has it
		}
		seen[s.key()] = true
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.heavy() != b.heavy() {
			return !a.heavy()
		}
		if a.qualityRank() != b.qualityRank() {
			return a.qualityRank() > b.qualityRank()
		}
		return a.seeders() > b.seeders()
	})
	if len(out) > qualityRows {
		// Keep the one playing in the list.
		cut := out[:qualityRows]
		for _, s := range out[qualityRows:] {
			if s == v.req.cur {
				cut[qualityRows-1] = s
			}
		}
		out = cut
	}
	return out
}

// videoQualityParts draws the open list, centred over the film. Caller holds drawMu.
func (c *console) videoQualityParts() []*ovPart {
	v := c.vid
	if v == nil || !v.qualityOpen {
		return nil
	}
	if v.req.ytHeight > 0 && len(v.req.ytHeights) >= 2 {
		return c.ytQualityParts()
	}
	list := c.videoQualityChoices()
	v.qualityList, v.ytQualities = list, nil
	f := apple()
	W, H := c.videoAreaW(), c.s.fbH
	const rowH, pad, pw = 110, 30, 1100
	ph := pad*2 + 80 + rowH*len(list)
	x0, y0 := (W-pw)/2, (H-ph)/2
	cur := ""
	if v.req.cur != nil {
		cur = v.req.cur.key()
	}
	var b strings.Builder
	for _, s := range list {
		fmt.Fprint(&b, s.key(), "|")
	}
	return []*ovPart{c.ovKeep("quality", cur+"/"+b.String(), func(add func(string, image.Rectangle)) *ovPart {
		p := newOvPart(pw, ph, x0, y0)
		ovRound(p.img, p.img.Rect, 40, ovGlass)
		ovRound(p.img, p.img.Rect, 40, ovGlass) // twice: darker, so the rows read over a bright film
		ovText(p.img, f.headline, pad+20, pad+55, "Quality", false)
		for i, s := range list {
			ry := pad + 80 + rowH*i
			r := image.Rect(pad, ry, pw-pad, ry+rowH-10)
			if s.key() == cur {
				ovRound(p.img, r, 30, ovGlass)
			}
			label := s.summary()
			if label == "" {
				label = s.quality()
			}
			if s.heavy() {
				label += " · slow here"
			}
			ovText(p.img, f.headline, r.Min.X+30, r.Min.Y+62, clip(f.headline, label, pw-500), false)
			right := ""
			if n := s.seeders(); n > 0 {
				right = groupDigits(n) + " seeders"
			} else if !s.isTorrent() {
				right = "Direct"
			}
			if s.key() == cur {
				right = "Playing"
			}
			if right != "" {
				ovText(p.img, f.callout, r.Max.X-30-ui.TextWidth(f.callout, right), r.Min.Y+62, right, false)
			}
			add("v:q:"+strconv.Itoa(i), r.Add(image.Pt(x0, y0)))
		}
		return p.seal()
	})}
}

// videoSwitchSource plays the film from another source, from where it is now. Caller holds
// drawMu.
func (c *console) videoSwitchSource(s *addonStream) {
	v := c.vid
	if v == nil || s == nil || s == v.req.cur {
		return
	}
	req := v.req
	req.start = v.pos
	req.cur, req.src, req.job, req.direct = s, nil, nil, ""
	req.alts = alternatives(req.streams, s)
	req.speed = v.speed
	req.subLang = v.subLang
	if u := s.playableURL(); u != "" {
		req.direct = u
	} else {
		req.src = s
		if j := engine.jobFor(s.key()); j != nil {
			req.job = j
		}
	}
	if videoOpenHook != nil {
		videoOpenHook(c, req)
		return
	}
	c.openVideo(req)
	c.toastVideo("Changing to " + s.quality() + "…")
}

// videoOpenHook, in tests, takes the request instead of opening it.
var videoOpenHook func(*console, videoReq)

// --- YouTube --------------------------------------------------------------------------------------

// ytHeights are the picture heights a video has that the tablet can play (H.264 preferred, as
// the player picks), best first.
func ytHeights(fs []ytFormat) []int {
	var out []int
	seen := map[int]bool{}
	for _, h := range []int{1080, 720, 480, 360, 240, 144} {
		if p, ok := pickFormats(fs, h, false); ok && p.height > 0 && p.height <= 1080 && !seen[p.height] {
			seen[p.height] = true
			out = append(out, p.height)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	return out
}

// ytSmoothMax is the tallest picture that plays smoothly: the video chip's 1080p, else 480p.
func ytSmoothMax() int {
	if chipReady() {
		return 1080
	}
	return 480
}

// ytQualityParts draws the list of a YouTube video's heights. Caller holds drawMu.
func (c *console) ytQualityParts() []*ovPart {
	v := c.vid
	hs := v.req.ytHeights
	v.qualityList, v.ytQualities = nil, hs
	f := apple()
	W, H := c.videoAreaW(), c.s.fbH
	const rowH, pad, pw = 110, 30, 900
	ph := pad*2 + 80 + rowH*len(hs)
	x0, y0 := (W-pw)/2, (H-ph)/2
	cur := v.req.ytHeight
	return []*ovPart{c.ovKeep("quality", fmt.Sprint("yt", cur, hs), func(add func(string, image.Rectangle)) *ovPart {
		p := newOvPart(pw, ph, x0, y0)
		ovRound(p.img, p.img.Rect, 40, ovGlass)
		ovRound(p.img, p.img.Rect, 40, ovGlass)
		ovText(p.img, f.headline, pad+20, pad+55, "Quality", false)
		for i, h := range hs {
			ry := pad + 80 + rowH*i
			r := image.Rect(pad, ry, pw-pad, ry+rowH-10)
			if h == cur {
				ovRound(p.img, r, 30, ovGlass)
			}
			label := strconv.Itoa(h) + "p"
			if h > ytSmoothMax() {
				label += " · slow here"
			}
			ovText(p.img, f.headline, r.Min.X+30, r.Min.Y+62, label, false)
			if h == cur {
				ovText(p.img, f.callout, r.Max.X-30-ui.TextWidth(f.callout, "Playing"), r.Min.Y+62, "Playing", false)
			}
			add("v:q:"+strconv.Itoa(i), r.Add(image.Pt(x0, y0)))
		}
		return p.seal()
	})}
}

// ytSwitchQuality plays the YouTube video at height h from where it is (YouTube's answer is
// kept, so no new yt-dlp run: the change takes as long as opening the new stream). Caller
// holds drawMu.
func (c *console) ytSwitchQuality(h int) {
	v := c.vid
	if v == nil || h == v.req.ytHeight || v.req.prepare == nil {
		c.videoRedraw()
		return
	}
	req := v.req
	req.start, req.speed, req.subLang = v.pos, v.speed, v.subLang
	req.ytWant = h
	req.direct, req.audioURL, req.lower = "", "", nil
	if videoOpenHook != nil {
		videoOpenHook(c, req)
		return
	}
	c.openVideo(req)
	c.toastVideo("Changing to " + strconv.Itoa(h) + "p…")
}
