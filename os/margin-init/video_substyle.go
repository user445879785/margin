package main

import (
	"fmt"
	"image"
	"image/color"
	"strconv"

	"github.com/go-fonts/dejavu/dejavusansbold"
	"github.com/go-fonts/dejavu/dejavusansmonobold"
	"github.com/go-fonts/liberation/liberationserifbold"
	"golang.org/x/image/font"

	"margin-init/fonts"
	"margin-init/ui"
)

// How subtitles look, set from the player (⚙ > Subtitle style; 2026-12-11, user: "settings to
// adjust them from the player: colour, background, font and text size", and their timing).
// Saved with Playbox's settings, the same for every film.

var (
	subSizes = []struct {
		name string
		px   float64
	}{{"Small", 36}, {"Medium", 46}, {"Large", 58}, {"Extra large", 72}}
	subColours = []struct {
		name string
		c    color.RGBA
	}{{"White", color.RGBA{255, 255, 255, 255}}, {"Yellow", color.RGBA{255, 221, 0, 255}}, {"Cyan", color.RGBA{90, 220, 255, 255}}, {"Green", color.RGBA{120, 235, 120, 255}}}
	subBGs   = []string{"Shadow", "Dark box", "Black box", "Outline"}
	subFonts = []string{"Inter", "Inter Bold", "Serif", "Sans", "Mono"}
)

// subStyle is the settings in effect, each clamped to its list.
type subStyle struct {
	size, colour, bg, font int
	delay                  float64 // seconds: + shows each line later
}

func subStyleNow() subStyle {
	s := pbSettingsNow()
	cl := func(i, n int) int { return min(max(i, 0), n-1) }
	return subStyle{size: cl(s.SubSize+1, len(subSizes)), colour: cl(s.SubColour, len(subColours)),
		bg: cl(s.SubBG, len(subBGs)), font: cl(s.SubFont, len(subFonts)), delay: s.SubDelay}
}

func (st subStyle) key() string {
	return fmt.Sprint(st.size, st.colour, st.bg, st.font)
}

// face: the subtitles' font at their size.
func (st subStyle) face() font.Face {
	px := subSizes[st.size].px
	switch subFonts[st.font] {
	case "Inter Bold":
		return textFace("inter-bold", fonts.InterBold, true, px)
	case "Serif":
		return textFace("liberationserifbold", liberationserifbold.TTF, true, px)
	case "Sans":
		return textFace("dejavusansbold", dejavusansbold.TTF, true, px)
	case "Mono":
		return textFace("dejavusansmonobold", dejavusansmonobold.TTF, true, px*0.92)
	}
	return textFace("inter-semibold", fonts.InterSemiBold, true, px)
}

// subDrawLine draws one line of a subtitle at x, baseline y, in the style.
func (st subStyle) drawLine(img *image.RGBA, face font.Face, x, y int, text string) {
	col := subColours[st.colour].c
	switch subBGs[st.bg] {
	case "Dark box", "Black box":
		m := face.Metrics()
		w := ui.TextWidth(face, text)
		a := uint8(150)
		if subBGs[st.bg] == "Black box" {
			a = 255
		}
		pad := m.Height.Ceil() / 5
		ovRound(img, image.Rect(x-pad*2, y-m.Ascent.Ceil()-pad, x+w+pad*2, y+m.Descent.Ceil()+pad), pad, color.RGBA{0, 0, 0, a})
	case "Outline":
		for _, d := range [][2]int{{-2, 0}, {2, 0}, {0, -2}, {0, 2}, {-2, -2}, {2, 2}, {-2, 2}, {2, -2}} {
			ui.DrawText(img, face, x+d[0], y+d[1], color.RGBA{0, 0, 0, 255}, text)
		}
	default: // a soft shadow, no block (the look the user liked, 2026-12-05)
		for _, d := range [][3]int{{0, 3, 90}, {1, 2, 70}, {-1, 2, 70}, {0, -1, 45}, {1, 0, 45}, {-1, 0, 45}} {
			ui.DrawText(img, face, x+d[0], y+d[1], color.RGBA{0, 0, 0, uint8(d[2])}, text)
		}
	}
	ui.DrawText(img, face, x, y, col, text)
}

// delayText: "+0.50 s", "On time".
func delayText(d float64) string {
	if d == 0 {
		return "On time"
	}
	return fmt.Sprintf("%+.2f s", d)
}

// videoSubStyleRows: the settings panel's page for subtitles. Caller holds drawMu.
func (c *console) videoSubStyleRows() []videoMenuRow {
	st := subStyleNow()
	return []videoMenuRow{
		{"‹ Back", "", "v:m:back"},
		{"Text size", subSizes[st.size].name, "v:m:ss:size"},
		{"Colour", subColours[st.colour].name, "v:m:ss:colour"},
		{"Background", subBGs[st.bg], "v:m:ss:bg"},
		{"Font", subFonts[st.font], "v:m:ss:font"},
		{"Timing", delayText(st.delay), "v:m:ss:delay0"},
		{"Show earlier", "−0.25 s", "v:m:ss:earlier"},
		{"Show later", "+0.25 s", "v:m:ss:later"},
	}
}

// videoSubStyleTap: a row of the page: each tap moves to the next choice. Caller holds drawMu.
func (c *console) videoSubStyleTap(id string) bool {
	s := pbSettingsNow()
	next := func(i, n int) int { return (min(max(i, 0), n-1) + 1) % n }
	switch id {
	case "v:m:ss:size":
		s.SubSize = next(s.SubSize+1, len(subSizes)) - 1
	case "v:m:ss:colour":
		s.SubColour = next(s.SubColour, len(subColours))
	case "v:m:ss:bg":
		s.SubBG = next(s.SubBG, len(subBGs))
	case "v:m:ss:font":
		s.SubFont = next(s.SubFont, len(subFonts))
	case "v:m:ss:earlier":
		s.SubDelay = max(s.SubDelay-0.25, -10)
	case "v:m:ss:later":
		s.SubDelay = min(s.SubDelay+0.25, 10)
	case "v:m:ss:delay0":
		s.SubDelay = 0
	default:
		return false
	}
	s.save()
	if v := c.vid; v != nil {
		v.subImg, v.subText = nil, "" // drawn again in the new style
		if v.subLang == "" && len(v.subLangs) > 0 {
			c.toastVideo("Subtitles are off: CC turns them on")
		}
		c.videoRedraw()
	}
	return true
}

// subDelayed: the time to look up a subtitle at, with the timing setting.
func subDelayed(pos float64) float64 { return pos - pbSettingsNow().SubDelay }

var _ = strconv.Itoa
