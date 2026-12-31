package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"

	"github.com/go-fonts/liberation/liberationserifbold"
	"golang.org/x/image/font"

	"margin-init/fonts"
	"margin-init/ui"
)

// The Books app's look, after Apple Books on iPad (iPadOS 18): white pages, system blue,
// serif titles (New York there, Liberation Serif here), San Francisco text (Liberation Sans,
// same metrics as Helvetica), a floating tab bar, the reading-goal ring in the corner,
// covers with soft shadows, sheets and popovers with rounded corners. DejaVu covers Arabic.

// The system colours, set by setAppearance: dark (the default, like a Kindle's dark mode)
// or light (Apple Books' white).
var (
	apBG        color.RGBA // the page
	apGrouped   color.RGBA // behind grouped rows (Settings)
	apBand      color.RGBA // a raised band or card on the page: "Want to Read", Words
	apCard      color.RGBA // cards and grouped rows
	apCard2     color.RGBA // fills: search field, capsules
	apSeparator color.RGBA
	apLabel     color.RGBA
	apSecondary color.RGBA
	apBlue      color.RGBA
	apRingBlue  color.RGBA // the reading goal
	apRingTrack color.RGBA
	apNewBadge  color.RGBA
	apTabBG     color.RGBA
	apTabOn     color.RGBA
	apMenuBG    color.RGBA
	apRed       color.RGBA
	apDark      bool
)

// apOnBlue is text on a blue button, in both looks.
var apOnBlue = rgb(0xffffff)

func init() { setPalette(true) }

// setPalette picks iOS's dark or light system colours.
func setPalette(dark bool) {
	apDark = dark
	if dark {
		apBG, apGrouped, apBand, apCard, apCard2 = rgb(0x000000), rgb(0x000000), rgb(0x1c1c1e), rgb(0x1c1c1e), rgb(0x2c2c2e)
		apSeparator, apLabel, apSecondary = rgb(0x38383a), rgb(0xffffff), rgb(0x8d8d93)
		apBlue, apRingBlue, apRingTrack, apNewBadge = rgb(0x0a84ff), rgb(0x64d2ff), rgb(0x1f3a47), rgb(0x0a84ff)
		apTabBG, apTabOn, apMenuBG, apRed = rgb(0x1c1c1e), rgb(0x3a3a3c), rgb(0x2c2c2e), rgb(0xff453a)
		return
	}
	apBG, apGrouped, apBand, apCard, apCard2 = rgb(0xffffff), rgb(0xf2f2f7), rgb(0xf2f2f7), rgb(0xffffff), rgb(0xefeff0)
	apSeparator, apLabel, apSecondary = rgb(0xd1d1d6), rgb(0x000000), rgb(0x8a8a8e)
	apBlue, apRingBlue, apRingTrack, apNewBadge = rgb(0x007aff), rgb(0x32ade6), rgb(0xd7eef8), rgb(0x0b3d91)
	apTabBG, apTabOn, apMenuBG, apRed = rgb(0xf0f0f2), rgb(0xdcdce0), rgb(0xf9f9f9), rgb(0xff3b30)
}

// setAppearance switches the whole system, books included, to dark or light. Caller holds
// drawMu and redraws.
func (c *console) setAppearance(dark bool) {
	c.cfg.Light = !dark
	setPalette(dark)
	if dark {
		c.lib.Prefs.Theme = themeNight
	} else if c.lib.Prefs.Theme == themeNight {
		c.lib.Prefs.Theme = 0 // Original
	}
	c.lib.save()
	if c.book != nil {
		c.invalidatePage()
		c.relayout()
	}
}

type appleFonts struct {
	largeTitle, title, headline, body, callout, caption, captionBold font.Face
	serifLarge, serifTitle                                           font.Face
}

var apFonts *appleFonts

// textScale is Settings > Display > Text Size, 0.9 to 1.15 (layouts are drawn for 1).
var textScale = 1.0

func setTextScale(s float64) {
	if s < 0.85 || s > 1.2 {
		s = 1
	}
	if s != textScale {
		textScale, apFonts = s, nil
	}
}

func apple() *appleFonts {
	if apFonts == nil {
		k := textScale
		reg := func(s float64) font.Face { return textFace("inter", fonts.InterRegular, false, s*k) }
		semi := func(s float64) font.Face { return textFace("inter-semibold", fonts.InterSemiBold, true, s*k) }
		bold := func(s float64) font.Face { return textFace("inter-bold", fonts.InterBold, true, s*k) }
		serif := func(s float64) font.Face { return textFace("libserif-bold", liberationserifbold.TTF, true, s*k) }
		apFonts = &appleFonts{largeTitle: bold(68), title: bold(44), headline: semi(33), body: reg(33),
			callout: reg(30), caption: reg(25), captionBold: semi(25), serifLarge: serif(80), serifTitle: serif(48)}
	}
	return apFonts
}

func apText(img *image.RGBA, f font.Face, x, y int, c color.Color, s string) {
	ui.DrawText(img, f, x, y, c, visual(s))
}

func apTextRight(img *image.RGBA, f font.Face, right, y int, c color.Color, s string) {
	s = visual(s)
	ui.DrawText(img, f, right-ui.TextWidth(f, s), y, c, s)
}

func apTextCenter(img *image.RGBA, f font.Face, cx, cy int, c color.Color, s string) {
	ui.DrawTextCentered(img, f, cx, cy, c, visual(s))
}

// --- icons, drawn with strokes ---------------------------------------------------------------

func line(img *image.RGBA, x0, y0, x1, y1, w int, c color.RGBA) {
	steps := max(abs(x1-x0), abs(y1-y0), 1)
	for i := 0; i <= steps; i += 2 {
		ui.Circle(img, x0+(x1-x0)*i/steps, y0+(y1-y0)*i/steps, w/2+1, c)
	}
}

func iconBack(img *image.RGBA, x, cy int, c color.RGBA) {
	line(img, x+16, cy-18, x, cy, 5, c)
	line(img, x, cy, x+16, cy+18, 5, c)
}

func iconChevronRight(img *image.RGBA, x, cy int, c color.RGBA) {
	line(img, x, cy-11, x+10, cy, 4, c)
	line(img, x+10, cy, x, cy+11, 4, c)
}

// iconList: three dots and three lines (contents).
func iconList(img *image.RGBA, cx, cy int, c color.RGBA) {
	for i := -1; i <= 1; i++ {
		y := cy + i*14
		ui.Circle(img, cx-20, y, 4, c)
		ui.RoundRect(img, image.Rect(cx-9, y-2, cx+24, y+3), 2, c)
	}
}

// iconPen: a highlighter pen (highlights).
func iconPen(img *image.RGBA, cx, cy int, c color.RGBA) {
	line(img, cx-12, cy+12, cx+14, cy-14, 9, c)
	line(img, cx-18, cy+18, cx-12, cy+12, 4, c)
}

// iconLines: a page of lines with the middle one lit (line by line).
func iconLines(img *image.RGBA, cx, cy int, c, lit color.RGBA) {
	ui.RoundRect(img, image.Rect(cx-22, cy-18, cx+18, cy-14), 2, c)
	ui.RoundRect(img, image.Rect(cx-26, cy-6, cx+26, cy+6), 4, lit)
	ui.RoundRect(img, image.Rect(cx-22, cy+14, cx+12, cy+18), 2, c)
}

func iconAa(img *image.RGBA, cx, cy int, c color.RGBA) {
	f := apple()
	ui.DrawText(img, f.caption, cx-24, cy+11, c, "A")
	ui.DrawText(img, f.headline, cx-6, cy+13, c, "A")
}

// iconMagnifier: search.
func iconMagnifier(img *image.RGBA, cx, cy int, c color.RGBA) {
	ring(img, cx-4, cy-4, 12, 5, 1, c, c)
	line(img, cx+5, cy+5, cx+15, cy+15, 5, c)
}

// iconBookmark: a ribbon, filled or outlined.
func iconBookmark(img *image.RGBA, cx, cy int, c color.RGBA, filled bool) {
	r := image.Rect(cx-13, cy-18, cx+13, cy+18)
	if filled {
		ui.Fill(img, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Max.Y-10), c)
		for i := 0; i < 12; i++ {
			ui.Fill(img, image.Rect(r.Min.X, r.Max.Y-10+i, r.Min.X+13-i, r.Max.Y-9+i), c)
			ui.Fill(img, image.Rect(r.Max.X-13+i, r.Max.Y-10+i, r.Max.X, r.Max.Y-9+i), c)
		}
		return
	}
	line(img, r.Min.X, r.Min.Y, r.Max.X, r.Min.Y, 4, c)
	line(img, r.Min.X, r.Min.Y, r.Min.X, r.Max.Y, 4, c)
	line(img, r.Max.X, r.Min.Y, r.Max.X, r.Max.Y, 4, c)
	line(img, r.Min.X, r.Max.Y, cx, r.Max.Y-12, 4, c)
	line(img, cx, r.Max.Y-12, r.Max.X, r.Max.Y, 4, c)
}

// iconBook: an open book (look up).
func iconBook(img *image.RGBA, cx, cy int, c color.RGBA) {
	line(img, cx-20, cy-12, cx-2, cy-8, 4, c)
	line(img, cx+20, cy-12, cx+2, cy-8, 4, c)
	line(img, cx-20, cy-12, cx-20, cy+12, 4, c)
	line(img, cx+20, cy-12, cx+20, cy+12, 4, c)
	line(img, cx-20, cy+12, cx, cy+16, 4, c)
	line(img, cx+20, cy+12, cx, cy+16, 4, c)
	line(img, cx, cy-8, cx, cy+16, 3, c)
}

// iconGlobe: translate.
func iconGlobe(img *image.RGBA, cx, cy int, c color.RGBA) {
	ring(img, cx, cy, 17, 4, 1, c, c)
	line(img, cx-17, cy, cx+17, cy, 3, c)
	for _, dx := range []int{-7, 7} {
		line(img, cx, cy-17, cx+dx, cy, 3, c)
		line(img, cx+dx, cy, cx, cy+17, 3, c)
	}
}

// iconTrash: remove.
func iconTrash(img *image.RGBA, cx, cy int, c color.RGBA) {
	line(img, cx-16, cy-12, cx+16, cy-12, 4, c)
	line(img, cx-6, cy-17, cx+6, cy-17, 4, c)
	line(img, cx-12, cy-10, cx-9, cy+16, 4, c)
	line(img, cx+12, cy-10, cx+9, cy+16, 4, c)
	line(img, cx-9, cy+16, cx+9, cy+16, 4, c)
}

func iconCheck(img *image.RGBA, x, cy int, c color.RGBA) {
	line(img, x, cy, x+10, cy+11, 5, c)
	line(img, x+10, cy+11, x+28, cy-12, 5, c)
}

// iconHalfMoon: the light/dark appearance button.
func iconHalfMoon(img *image.RGBA, cx, cy int, c color.RGBA) {
	ring(img, cx, cy, 16, 4, 1, c, c)
	for y := -16; y <= 16; y++ {
		w := int(math.Sqrt(float64(256 - y*y)))
		ui.Fill(img, image.Rect(cx, cy+y, cx+w, cy+y+1), c)
	}
}

func iconDots(img *image.RGBA, cx, cy int, c color.RGBA) {
	for i := -1; i <= 1; i++ {
		ui.Circle(img, cx+i*13, cy, 4, c)
	}
}

// --- surfaces --------------------------------------------------------------------------------

// shadow draws a soft drop shadow under a card (before the card itself).
func shadow(img *image.RGBA, r image.Rectangle, rad int, strength float64) {
	for i := 1; i <= 14; i += 2 {
		blendRect(img, image.Rect(r.Min.X+rad/2-i/2, r.Max.Y-rad/2+i, r.Max.X-rad/2+i/2, r.Max.Y-rad/2+i+2), rgb(0x000000), strength/2)
		blendRect(img, image.Rect(r.Min.X-i/2, r.Min.Y+rad/2, r.Min.X-i/2+1, r.Max.Y-rad/2), rgb(0x000000), strength/3)
		blendRect(img, image.Rect(r.Max.X+i/2-1, r.Min.Y+rad/2, r.Max.X+i/2, r.Max.Y-rad/2), rgb(0x000000), strength/3)
	}
}

// shadowRect is a cover's shadow.
func shadowRect(img *image.RGBA, r image.Rectangle) {
	for i := 1; i <= 12; i++ {
		blendRect(img, image.Rect(r.Min.X-i/2+4, r.Max.Y+i-2, r.Max.X+i/2-4, r.Max.Y+i-1), rgb(0x000000), 0.06)
		blendRect(img, image.Rect(r.Max.X+i-1, r.Min.Y+8, r.Max.X+i, r.Max.Y), rgb(0x000000), 0.035)
	}
}

// sheet dims what's behind and draws a sheet rising from the bottom to top, with rounded top
// corners and a grabber; it returns the sheet's rectangle.
func sheet(img *image.RGBA, top int, bg color.RGBA) image.Rectangle {
	b := img.Rect
	blendRect(img, image.Rect(0, 0, b.Dx(), top), rgb(0x000000), 0.25)
	r := image.Rect(0, top, b.Dx(), b.Max.Y)
	ui.RoundRect(img, image.Rect(0, top, b.Dx(), b.Max.Y+40), 36, bg)
	ui.RoundRect(img, image.Rect(b.Dx()/2-36, top+14, b.Dx()/2+36, top+22), 4, blend(bg, apSecondary, 0.6))
	return r
}

// segmented draws an iOS segmented control and registers its segments.
func segmented(p *page, r image.Rectangle, ids, labels []string, on string, bg, fg color.RGBA) {
	f := apple()
	ui.RoundRect(p.img, r, 20, blend(bg, fg, 0.07))
	w := r.Dx() / len(ids)
	for i, id := range ids {
		sr := image.Rect(r.Min.X+i*w+4, r.Min.Y+4, r.Min.X+(i+1)*w-4, r.Max.Y-4)
		face := f.callout
		if id == on {
			knob := rgb(0xffffff)
			if bg.R < 128 {
				knob = blend(bg, fg, 0.25)
			}
			ui.RoundRect(p.img, sr, 16, knob)
			face = f.captionBold
		}
		apTextCenter(p.img, face, (sr.Min.X+sr.Max.X)/2, (sr.Min.Y+sr.Max.Y)/2, fg, labels[i])
		p.buttons = append(p.buttons, button{id, sr})
	}
}

// ring draws a progress ring (the reading goal).
func ring(img *image.RGBA, cx, cy, rad, width int, frac float64, track, c color.RGBA) {
	for a := 0.0; a < 360; a += 1.2 {
		col := track
		if a/360 < frac {
			col = c
		}
		t := (a - 90) * math.Pi / 180
		ui.Circle(img, cx+int(float64(rad)*math.Cos(t)), cy+int(float64(rad)*math.Sin(t)), width/2, col)
	}
}

// --- the Books app's tab bar --------------------------------------------------------------

// booksTabs is the floating tab bar of Apple Books on iPad, with the reading goal ring.
// The tab bar, on every screen but a book: the main tabs in a floating capsule (Margin,
// Soma, Playbox, Browser, Settings, Terminal) and, under Margin, Playbox and Terminal, their
// own pages as pills, with room between the two rows. The selected tab sits on a lighter pill; a
// finger on another tab slides that pill over to it at once (tabPress), before the page
// behind is drawn, so a tap always shows where it's going.

const (
	tabBarTop, tabBarBot = 18, 94   // the capsule
	subTop, subBot       = 114, 160 // the pills under it
)

type tabItem struct {
	id, label string
	r         image.Rectangle
	icon      bool          // the search pill
	lucide    string        // a symbol in place of its name
	island    *listenPlayer // the Playbox tab while something plays (listen.go)
}

// tabLayout places the tabs for a page whose selected tab is on: the main row, the row under
// it (none for most tabs), and which of each is selected (-1: none).
func (c *console) tabLayout(on string) (main, sub []tabItem, mainOn, subOn int) {
	f := apple()
	margin := on == "tab:home" || on == "tab:library" || on == "tab:store" || on == "tab:words"
	playbox := strings.HasPrefix(on, "pbt:")
	terminal := strings.HasPrefix(on, "tt:")
	web := strings.HasPrefix(on, "brt:")
	tabs := []tabItem{{id: "tab:margin", label: "Margin"}, {id: "tab:soma", label: "Soma"}, {id: "tab:playbox", label: "Playbox"},
		{id: "tab:browser", label: "Browser"}, {id: "tab:settings", label: "Settings"}, {id: "tab:terminal", label: "Terminal"}}
	widths := make([]int, len(tabs))
	total := 0
	isl := c.islandOn()
	for pad := 56; pad >= 16; pad -= 4 { // as roomy as fits beside the reading goal
		total = 0
		for i, t := range tabs {
			widths[i] = ui.TextWidth(f.callout, t.label) + pad
			if isl != nil && t.id == "tab:playbox" {
				widths[i] = islandWidth()
			}
			total += widths[i]
		}
		if total <= c.s.W-2*140 {
			break
		}
	}
	x := (c.s.W - total) / 2
	mainOn, subOn = -1, -1
	for i := range tabs {
		tabs[i].r = image.Rect(x, tabBarTop+8, x+widths[i], tabBarBot-8)
		if isl != nil && tabs[i].id == "tab:playbox" {
			tabs[i].island = isl
		}
		if id := tabs[i].id; id == on || id == "tab:margin" && margin || id == "tab:playbox" && playbox || id == "tab:terminal" && terminal || id == "tab:browser" && web {
			mainOn = i
		}
		x += widths[i]
	}
	var names []tabItem
	search := ""
	switch {
	case margin:
		names = []tabItem{{id: "tab:home", label: "Home"}, {id: "tab:library", label: "Library"}, {id: "tab:store", label: "Store"}, {id: "tab:words", label: "Words"}}
		search = "tab:search"
	case playbox:
		names = []tabItem{{id: "pbt:discover", label: "Home"}, {id: "pbt:search", label: "Search"}, {id: "pbt:lists", label: "Lists"}, {id: "pbt:library", label: "Library"},
			{id: "pbt:addons", label: "Add-ons"}, {id: "pbt:youtube", label: "YouTube"}, {id: "pbt:podcasts", label: "Podcasts"}, {id: "pbt:settings", lucide: "settings"}}
		if on == "pbt:youtube" || on == "pbt:podcasts" {
			search = "pb:search"
		}
		if on == "pbt:downloads" { // opened from the Library
			on = "pbt:library"
		}
	case web: // the web, Pinterest (pins_ui.go) and Obsidian (vault_ui.go)
		names = []tabItem{{id: "brt:web", label: "Web"}, {id: "brt:pins", label: "Pinterest"}, {id: "brt:vault", label: "Obsidian"}}
	case terminal: // the Terminal's two tabs (termtabs.go)
		names = []tabItem{{id: termTabIDs[termShell], label: "Shell"}, {id: termTabIDs[termClaude], label: "Claude"}}
	}
	sx, pad := 48, 48
	if playbox { // more tabs than the others: closer when they don't fit
		total := 48 + 78 + 12*len(names)
		for _, t := range names {
			total += ui.TextWidth(f.caption, t.label)
		}
		pad = min(pad, (c.s.W-48-total)/len(names))
	}
	for _, t := range names {
		w := ui.TextWidth(f.caption, t.label) + pad
		if t.lucide != "" {
			w = 66
		}
		t.r = image.Rect(sx, subTop, sx+w, subBot)
		if t.id == on {
			subOn = len(sub)
		}
		sub = append(sub, t)
		sx += w + 12
	}
	if search != "" {
		sub = append(sub, tabItem{id: search, r: image.Rect(sx, subTop, sx+66, subBot), icon: true})
	}
	return tabs, sub, mainOn, subOn
}

// pillHit is where a pill takes a tap: a little bigger than it looks (a fingertip is bigger
// than 46 pixels), up to the gaps beside it.
func pillHit(r image.Rectangle) image.Rectangle {
	return image.Rect(r.Min.X-6, r.Min.Y-10, r.Max.X+6, r.Max.Y+10)
}

// drawTabs draws the tab bar on img: the selected pills at mainPill and subPill (nil: none),
// which tabPress moves while a finger is on a tab.
func drawTabs(img *image.RGBA, main, sub []tabItem, mainPill, subPill *image.Rectangle, bold map[string]bool) {
	f := apple()
	if len(main) > 0 {
		bar := image.Rect(main[0].r.Min.X-10, tabBarTop, main[len(main)-1].r.Max.X+10, tabBarBot)
		shadow(img, bar, 40, 0.10)
		ui.RoundRect(img, bar, (tabBarBot-tabBarTop)/2, apTabBG)
	}
	if mainPill != nil {
		ui.RoundRect(img, *mainPill, mainPill.Dy()/2, apTabOn)
	}
	for _, t := range main {
		if t.island != nil {
			drawIsland(img, t.r, t.island)
			continue
		}
		face := f.callout
		if bold[t.id] {
			face = textFace("inter-semibold", fonts.InterSemiBold, true, 30*textScale)
		}
		apTextCenter(img, face, (t.r.Min.X+t.r.Max.X)/2, (t.r.Min.Y+t.r.Max.Y)/2, apLabel, t.label)
	}
	for _, t := range sub {
		ui.RoundRect(img, t.r, t.r.Dy()/2, apTabBG)
	}
	if subPill != nil {
		ui.RoundRect(img, *subPill, subPill.Dy()/2, apTabOn)
	}
	for _, t := range sub {
		if t.icon {
			iconMagnifier(img, (t.r.Min.X+t.r.Max.X)/2, (t.r.Min.Y+t.r.Max.Y)/2, apLabel)
			continue
		}
		if t.lucide != "" {
			lucideIcon(img, t.lucide, (t.r.Min.X+t.r.Max.X)/2, (t.r.Min.Y+t.r.Max.Y)/2, 32, apLabel)
			continue
		}
		face := f.caption
		if bold[t.id] {
			face = f.captionBold
		}
		apTextCenter(img, face, (t.r.Min.X+t.r.Max.X)/2, (t.r.Min.Y+t.r.Max.Y)/2, apLabel, t.label)
	}
}

var tabCanvas *image.RGBA // withTabBar's picture, reused like pageCanvas

// withTabBar puts the tab bar over a page drawn without one (Settings): the page moves down
// under a band with the bar, its buttons with it. Caller holds drawMu.
func (c *console) withTabBar(p *page, on string) *page {
	src := p.img
	const top = tabBarBot + 10 // the page's own top is empty: it tucks up under the bar
	w, h := src.Rect.Dx(), src.Rect.Dy()+top
	if tabCanvas == nil || tabCanvas.Rect.Dx() != w || tabCanvas.Rect.Dy() != h {
		tabCanvas = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	img := tabCanvas
	ui.Fill(img, image.Rect(0, 0, w, top), src.RGBAAt(w-2, 2))
	copy(img.Pix[top*img.Stride:], src.Pix)
	np := &page{img: img, header: top}
	for _, b := range p.buttons {
		np.buttons = append(np.buttons, button{b.id, b.r.Add(image.Pt(0, top))})
	}
	c.booksTabs(np, on)
	return np
}

func (c *console) booksTabs(p *page, on string) {
	f := apple()
	img := p.img
	main, sub, mi, si := c.tabLayout(on)
	var mp, sp *image.Rectangle
	bold := map[string]bool{}
	if mi >= 0 {
		mp = &main[mi].r
		bold[main[mi].id] = true
	}
	if si >= 0 {
		sp = &sub[si].r
		bold[sub[si].id] = true
	}
	drawTabs(img, main, sub, mp, sp, bold)
	for _, t := range main {
		if t.island != nil { // its play button first: it wins over the tab
			p.buttons = append([]button{{"isl:play", islandPlayRect(t.r).Inset(-8)}}, p.buttons...)
		}
		p.buttons = append(p.buttons, button{t.id, image.Rect(t.r.Min.X, tabBarTop, t.r.Max.X, tabBarBot+6)})
	}
	for _, t := range sub {
		p.buttons = append(p.buttons, button{t.id, pillHit(t.r)})
	}
	if len(sub) > 0 {
		p.header = marginTabsH
	}
	c.tabsOn = on
	// The reading goal, top right: minutes today in a ring, the goal under it.
	mins, goal := c.lib.readingToday(), c.lib.Prefs.GoalMinutes
	cx, cy := c.s.W-70, (tabBarTop+tabBarBot)/2
	ring(img, cx, cy, 30, 7, float64(mins)/float64(max(goal, 1)), apRingTrack, apRingBlue)
	apTextCenter(img, f.captionBold, cx, cy-4, apRingBlue, fmt.Sprint(mins))
	apTextCenter(img, textFace("inter", fonts.InterRegular, false, 15), cx, cy+16, apSecondary, fmt.Sprint(goal))
	p.buttons = append(p.buttons, button{"r:goal", image.Rect(cx-50, 10, cx+60, 120)})
}

// booksTap handles the tab bar. Caller holds drawMu.
func (c *console) booksTap(id string) bool {
	switch id {
	case "books": // from the home screen
		c.transition("push", image.Rectangle{}, func() { c.setMode(modeBooksHome) })
	case "tab:margin": // where Margin was last
		switch c.lastMargin {
		case modeBooks, modeStore, modeWords:
			c.setMode(c.lastMargin)
		default:
			c.setMode(modeBooksHome)
		}
	case "tab:home":
		c.setMode(modeBooksHome)
	case "tab:library":
		c.setMode(modeBooks)
	case "tab:store":
		c.store.sel = nil
		c.setMode(modeStore)
	case "tab:search":
		c.store.sel = nil
		c.mode = modeStore
		c.storeTap("s:search")
		return true
	case "tab:words":
		c.wui = wordsUI{}
		c.setMode(modeWords)
	case "tab:soma":
		c.setMode(modeSoma)
		go soma.sync()
	case "isl:play":
		return c.npTap(id)
	case "tab:playbox":
		if c.islandOn() != nil { // the island: it opens Now Playing
			c.yt.sel, c.yt.channel, c.pc.show, c.pc.ep = nil, "", "", nil
			c.pbRoot("nowplaying")
			c.setMode(modePlaybox)
			return true
		}
		if c.mode == modePlaybox && !c.pbTop() { // Playbox again: back to its tab's top
			c.pbRoot(c.pb.view)
		}
		c.setMode(modePlaybox)
	case "tab:browser": // the one of its three that was open last
		switch {
		case c.mode == modePins: // again: back to its top
			c.pinDoneIfTyping()
			c.pinRoot(c.pins.view)
			c.setMode(modePins)
		case c.mode == modeVault:
			c.vltHome()
			c.setMode(modeVault)
		case c.lastWeb == modePins, c.lastWeb == modeVault:
			c.setMode(c.lastWeb)
		default:
			c.setMode(modeBrowser)
		}
	case "brt:web", "brt:pins", "brt:vault":
		if c.br.typing {
			c.brDone(false)
		}
		if id == "brt:web" {
			c.setMode(modeBrowser)
			return true
		}
		if id == "brt:vault" {
			if c.mode == modeVault {
				c.vltHome()
			}
			c.setMode(modeVault)
			return true
		}
		c.pinDoneIfTyping()
		if c.mode == modePins {
			c.pinRoot(c.pins.view)
		}
		c.setMode(modePins)
	case "tab:terminal":
		c.setMode(modeTerminal)
	case "tt:shell":
		c.switchTerm(termShell)
	case "tt:claude":
		c.switchTerm(termClaude)
	case "tab:settings":
		c.setMode(modeSettings)
	default:
		return false
	}
	return true
}

// glass frosts a rounded rectangle of what's already drawn: the pixels behind show through,
// lifted toward tint by a (0 to 1), as iOS's widgets and sheets do.
func glass(img *image.RGBA, r image.Rectangle, rad int, tint color.RGBA, a float64) {
	r = r.Intersect(img.Rect)
	k := int(a * 256)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			// Outside the rounded corners: leave it.
			dx := max(r.Min.X+rad-x, x-(r.Max.X-1-rad), 0)
			dy := max(r.Min.Y+rad-y, y-(r.Max.Y-1-rad), 0)
			if dx*dx+dy*dy > rad*rad {
				continue
			}
			o := img.PixOffset(x, y)
			p := img.Pix[o : o+3 : o+3]
			p[0] = byte((int(p[0])*(256-k) + int(tint.R)*k) >> 8)
			p[1] = byte((int(p[1])*(256-k) + int(tint.G)*k) >> 8)
			p[2] = byte((int(p[2])*(256-k) + int(tint.B)*k) >> 8)
		}
	}
}

// Layout tokens: the page's side margin, and the corner radii of cards and rows, so screens
// line up with each other.
const (
	pageGutter = 48
	radiusCard = 22
	radiusPill = 42
)

// iconRefresh: an open circle with an arrowhead (↻), radius r.
func iconRefresh(img *image.RGBA, cx, cy, r int, c color.RGBA) {
	for a := -60.0; a <= 230; a += 2 {
		th := a * math.Pi / 180
		ui.Circle(img, cx+int(float64(r)*math.Cos(th)), cy+int(float64(r)*math.Sin(th)), 3, c)
	}
	th := -60 * math.Pi / 180 // the arrowhead at the arc's end, pointing along it
	ex, ey := cx+int(float64(r)*math.Cos(th)), cy+int(float64(r)*math.Sin(th))
	line(img, ex, ey, ex-14, ey-2, 5, c)
	line(img, ex, ey, ex+2, ey+14, 5, c)
}

// iconReload: a round arrow turning clockwise (lucide's rotate-ccw, mirrored), size pixels.
func iconReload(img *image.RGBA, cx, cy, size int, c color.RGBA) {
	m := lucideMask("rotate-ccw", size)
	if m == nil {
		iconRefresh(img, cx, cy, size/2, c)
		return
	}
	x0, y0 := cx-size/2, cy-size/2
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			a := m.Pix[y*m.Stride+(size-1-x)]
			if a == 0 {
				continue
			}
			px, py := x0+x, y0+y
			if !(image.Point{px, py}).In(img.Rect) {
				continue
			}
			o := img.PixOffset(px, py)
			k := uint32(a)
			for i, v := range []uint8{c.R, c.G, c.B} {
				img.Pix[o+i] = uint8((uint32(v)*k + uint32(img.Pix[o+i])*(255-k)) / 255)
			}
			img.Pix[o+3] = 255
		}
	}
}
