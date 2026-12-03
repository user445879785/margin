package main

import (
	"context"
	"image"
	"strings"
	"time"

	"margin-init/ui"
)

// Suggestions while typing a YouTube or podcast search (2026-12-03): a strip of chips just
// above the typed-text bar, like iOS's predictive bar. Only the strip is drawn when
// suggestions come (never the page), and a key never waits for them: they're asked 150 ms
// after the last key, in the background. Tapping one searches it.

const suggestH = 96

// suggesting: a field with suggestions is being typed into. Caller holds drawMu.
func (c *console) suggesting() bool {
	return c.mode == modePlaybox && c.pb.typing && c.skb != nil && c.skb.visible &&
		(c.pb.field == "ytsearch" || c.pb.field == "pcsearch")
}

// suggestRect is where the strip goes on the screen.
func (c *console) suggestRect() image.Rectangle {
	y1 := c.skb.y0 - typeBarH
	return image.Rect(0, y1-suggestH, c.s.W, y1)
}

// drawSuggest draws the strip onto the screen (the caller flushes). Caller holds drawMu.
func (c *console) drawSuggest() {
	if !c.suggesting() || !c.screenOn {
		return
	}
	f := apple()
	r := c.suggestRect()
	img := image.NewRGBA(r)
	ui.Fill(img, r, apBG)
	ui.Fill(img, image.Rect(r.Min.X, r.Max.Y-1, r.Max.X, r.Max.Y), apSeparator)
	pb := &c.pb
	pb.suggR = pb.suggR[:0]
	x := pageGutter
	for _, s := range pb.sugg {
		w := min(ui.TextWidth(f.callout, s)+56, c.s.W-2*pageGutter)
		if x+w > c.s.W-pageGutter {
			break
		}
		cr := image.Rect(x, r.Min.Y+14, x+w, r.Max.Y-14)
		ui.RoundRect(img, cr, cr.Dy()/2, apCard2)
		apTextCenter(img, f.callout, (cr.Min.X+cr.Max.X)/2, (cr.Min.Y+cr.Max.Y)/2, apLabel, clip(f.callout, s, w-40))
		pb.suggR = append(pb.suggR, suggChip{cr, s})
		x += w + 14
	}
	if len(pb.sugg) == 0 {
		hint := "Type to search"
		if strings.TrimSpace(pb.editing) != "" {
			hint = "Press return to search"
		}
		apText(img, f.callout, pageGutter+10, (r.Min.Y+r.Max.Y)/2+12, apSecondary, hint)
	}
	c.s.blitRGBA(img, r.Min.X, r.Min.Y)
}

type suggChip struct {
	r image.Rectangle
	s string
}

// suggestTap: a finger on the strip. True if it was on it (a chip searches its words).
// Caller holds drawMu.
func (c *console) suggestTap(x, y int) bool {
	if !c.suggesting() || !(image.Point{x, y}).In(c.suggestRect()) {
		return false
	}
	for _, ch := range c.pb.suggR {
		if (image.Point{x, y}).In(ch.r.Inset(-6)) {
			c.pb.editing = ch.s
			c.fieldBack = 0
			c.pbDone(true)
			c.showPage()
			break
		}
	}
	return true
}

// suggestHook lets tests answer instead of YouTube / Apple.
var suggestHook func(field, q string) []string

// suggestSoon asks for suggestions for what's typed, once typing pauses. Caller holds drawMu.
func (c *console) suggestSoon() {
	pb := &c.pb
	field, q := pb.field, strings.TrimSpace(pb.editing)
	if q == "" {
		pb.sugg, pb.suggFor = nil, ""
		c.drawSuggest()
		return
	}
	pb.suggGen++
	gen := pb.suggGen
	time.AfterFunc(150*time.Millisecond, func() {
		drawMu.Lock()
		stale := gen != pb.suggGen || !pb.typing || pb.field != field
		drawMu.Unlock()
		if stale {
			return
		}
		var list []string
		if suggestHook != nil {
			list = suggestHook(field, q)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			list = fetchSuggest(ctx, field, q)
			cancel()
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		if gen != pb.suggGen || !pb.typing || pb.field != field || len(list) == 0 && len(pb.sugg) > 0 {
			return // typed again, or done (or nothing new: keep what's shown)
		}
		pb.sugg, pb.suggFor = list, q
		c.drawSuggest()
		c.s.Flush()
	})
}

func fetchSuggest(ctx context.Context, field, q string) []string {
	switch field {
	case "ytsearch":
		l, _ := ytSuggest(ctx, q)
		return l
	case "pcsearch": // the shows Apple finds, by name
		shows, _ := pcSearch(ctx, q)
		var out []string
		seen := map[string]bool{}
		for _, s := range shows {
			if k := strings.ToLower(s.Title); !seen[k] {
				seen[k] = true
				out = append(out, s.Title)
			}
			if len(out) == 6 {
				break
			}
		}
		return out
	}
	return nil
}
