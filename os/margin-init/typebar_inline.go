package main

import (
	"image"

	"margin-init/ui"
)

// Search fields typed into in place (2026-12-05, the user: the bar above the keyboard that showed
// the typed text "disappears and reappears, take it off, just leave the YouTube search", typing as
// fast as the terminal's). Each key draws only the field's own strip on the screen from a kept
// picture of the empty field, as the terminal draws only the cells that changed; the page
// (suggestions, results) follows after a pause as before.

// inlineField is the search field being typed into, as its page drew it.
type inlineField struct {
	mode   mode
	field  string
	r      image.Rectangle // on the page
	x      int             // where its text starts
	header int             // the page's fixed header (rows above it don't scroll)
	dark   bool            // on one of Playbox's black pages (pbx_ui.go)
	plain  bool            // no magnifier: a name, not a search
}

// inlineRect is the field on the screen, when typing into it in place and it shows whole
// between the status bar and the keyboard.
func (c *console) inlineRect() (image.Rectangle, bool) {
	f := c.inField
	typing, field := c.mode == modePlaybox && c.pb.typing, c.pb.field
	if c.mode == modePins {
		typing, field = c.pins.typing, c.pins.field
	}
	if c.mode == modeVault {
		typing, field = c.vlt.typing, c.vlt.field
	}
	if !typing || f.field != field || f.mode != c.mode || f.r.Empty() || c.page == nil {
		return image.Rectangle{}, false
	}
	y := c.barH + f.r.Min.Y
	if f.r.Min.Y >= f.header && c.page.img.Rect.Dy() > c.viewH() {
		y -= min(max(c.scrollY(), 0), c.page.img.Rect.Dy()-c.viewH())
	}
	r := image.Rect(f.r.Min.X, y, f.r.Max.X, y+f.r.Dy())
	top := c.barH + f.header
	if f.r.Min.Y < f.header {
		top = c.barH
	}
	if r.Min.Y < top || (c.skb.visible && r.Max.Y > c.skb.y0) || r.Max.Y > c.s.H {
		return image.Rectangle{}, false
	}
	return r, true
}

// inlineBare draws the empty field (its capsule and magnifier) into img, whose bounds are the
// field on the screen.
func (c *console) inlineBare(img *image.RGBA) {
	r := img.Rect
	if c.inField.dark {
		ui.Fill(img, r, pxBlack)
		ui.RoundRect(img, r, 24, pxPill)
		if !c.inField.plain {
			iconMagnifier(img, r.Min.X+42, (r.Min.Y+r.Max.Y)/2, pxGrey)
		}
		return
	}
	ui.Fill(img, r, apBG)
	ui.RoundRect(img, r, r.Dy()/2, apCard2)
	iconMagnifier(img, r.Min.X+40, (r.Min.Y+r.Max.Y)/2, apSecondary)
}

// inlineText draws the text being typed into img (the field's strip, screen coordinates), as
// pbField draws it.
func (c *console) inlineText(img *image.RGBA, text string) {
	fr, _ := c.inlineRect()
	f := apple()
	x := fr.Min.X + (c.inField.x - c.inField.r.Min.X)
	text = withCursor(text, c.fieldBack)
	for text != "" && ui.TextWidth(f.body, text) > fr.Max.X-x-30 {
		text = string([]rune(text)[1:])
	}
	ink := apLabel
	if c.inField.dark {
		ink = pxWhite
	}
	apText(img, f.body, x, (fr.Min.Y+fr.Max.Y)/2+12, ink, text)
}
