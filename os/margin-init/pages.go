package main

import (
	"encoding/json"
	"image"
	"image/color"
	"os"
	"path/filepath"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"

	"github.com/go-fonts/dejavu/dejavusans"
	"github.com/go-fonts/dejavu/dejavusansbold"

	"margin-init/fonts"
	"margin-init/ui"
)

// Full-screen pages (the launcher and settings) drawn under the status bar. A page is an
// image plus the buttons on it; taps are matched against the buttons when the finger lifts.

type mode int

const (
	modeBooksHome mode = iota // where Margin starts: the Books app is the whole system
	modeTerminal
	modeSettings
	modeBooks   // the shelf
	modeReader  // a book open
	modeStore   // free books to download
	modeWords   // the word book
	modeSoma    // Soma: habits, to-dos, calendar, reports (soma.go)
	modePlaybox // Playbox: films and series from add-ons, torrents (playbox.go)
	modeVideo   // a film playing, full screen (video.go)
	modeBrowser // the web browser (browser.go)
	modePins    // Pinterest, beside it (pins_ui.go)
	modeVault   // Obsidian, beside them (vault_ui.go)
)

type button struct {
	id string
	r  image.Rectangle // page coordinates
}

type page struct {
	img     *image.RGBA
	buttons []button
	header  int                 // rows at the top that stay put when the page scrolls (the tab bar)
	footer  int                 // rows at the page's end shown fixed at the screen's bottom (a dock)
	left    int                 // columns at the left that stay put when it scrolls (the workstation's rail)
	drops   []dropZone          // where a dragged to-do can be let go (work_drag.go)
	rows    []hrow              // rows that scroll sideways (scroll.go)
	rowBtns map[string][]button // their buttons, replaced when a row moves
	swipes  []swipeZone         // where a sideways swipe turns a page (the next week, say)
	cal     *calView            // the Planner's endless week (work_calweek.go)
	owned   bool                // img is this page's alone (not a shared canvas): kept as it is
	slots   []coverSlot         // pictures painted in place when they arrive (paintArrived)
	acts    map[string]func()   // what its own buttons do, by id (Playbox's pages, pbx_ui.go)
	holds   map[string]func()   // ...and holding a finger on them
	tick    func() bool         // moves what moves by itself (pbTicker); true: often
	nearEnd func()              // scrolled near its end: asks for more
	spins   []pageSpin          // the loading wheels on it (pbx_ui.go)
}

// coverSlot is where a picture still loading goes on a page: when it arrives it's copied
// there alone, instead of the whole page being drawn again (2026-12-03: a series' episode
// thumbnails came in one by one, each batch redrawing the tall page).
type coverSlot struct {
	url  string
	r    image.Rectangle
	draw func(img *image.RGBA) // paints it (else the cover is copied in)
}

func (p *page) hit(x, y int) string {
	for _, btns := range p.rowBtns {
		for _, b := range btns {
			if (image.Point{x, y}).In(b.r) {
				return b.id
			}
		}
	}
	for _, b := range p.buttons {
		if (image.Point{x, y}).In(b.r) {
			return b.id
		}
	}
	return ""
}

// Theme: dark, monospace, like the console.
var (
	pgBG     = color.RGBA{29, 31, 33, 255}
	pgCard   = color.RGBA{40, 42, 46, 255}
	pgBtn    = color.RGBA{55, 59, 65, 255}
	pgSel    = color.RGBA{129, 162, 190, 255}
	pgWarn   = color.RGBA{204, 102, 102, 255}
	pgText   = color.RGBA{220, 223, 221, 255}
	pgMuted  = color.RGBA{130, 138, 146, 255}
	pgAccent = color.RGBA{181, 189, 104, 255}
	pgDark   = color.RGBA{20, 20, 24, 255}
)

type pageFonts struct{ title, body, bold, small font.Face }

func loadPageFonts() (*pageFonts, error) {
	reg, err := opentype.Parse(fonts.InterRegular)
	if err != nil {
		return nil, err
	}
	bold, err := opentype.Parse(fonts.InterSemiBold)
	if err != nil {
		return nil, err
	}
	// Go Mono, with DejaVu Sans for what it lacks (Arabic titles in the store and on the shelf).
	sans, sansBold := parseFont("dejavusans", dejavusans.TTF), parseFont("dejavusansbold", dejavusansbold.TTF)
	mk := func(f *opentype.Font, size float64) font.Face {
		fb := sans
		if f == bold {
			fb = sansBold
		}
		face, _ := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
		fbFace, _ := opentype.NewFace(fb, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
		return ui.Cache(ui.Fallback([]font.Face{face, fbFace}, []*sfnt.Font{f, fb}))
	}
	return &pageFonts{title: mk(bold, 64), body: mk(reg, 36), bold: mk(bold, 38), small: mk(reg, 28)}, nil
}

// pageCanvas is reused for every page: a fresh 9 MB image per tap kept the garbage collector
// busy on the tablet. Pages are drawn and blitted under drawMu, one at a time.
var pageCanvas *image.RGBA

func canvas(w, h int) *image.RGBA {
	if pageCanvas == nil || pageCanvas.Rect.Dx() != w || pageCanvas.Rect.Dy() != h {
		pageCanvas = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	return pageCanvas
}

// pen is a small helper for laying out text and buttons on a page.
type pen struct {
	p  *page
	f  *pageFonts
	W  int
	y  int // next baseline
	mx int // left margin
}

func newPen(w, h int, f *pageFonts) *pen {
	img := canvas(w, h)
	ui.Fill(img, img.Rect, pgBG)
	return &pen{p: &page{img: img}, f: f, W: w, mx: 48}
}

func (pn *pen) text(face font.Face, c color.Color, x, baseline int, s string) {
	ui.DrawText(pn.p.img, face, x, baseline, c, visual(s))
}

// heading writes a section title and moves down.
func (pn *pen) heading(s string) {
	pn.y += 70
	pn.text(pn.f.small, pgAccent, pn.mx, pn.y, s)
	pn.y += 16
}

// line writes a line of body text and moves down.
func (pn *pen) line(face font.Face, c color.Color, s string) {
	pn.y += 52
	pn.text(face, c, pn.mx, pn.y, s)
}

// btn draws a button at r with a centred label and registers it.
func (pn *pen) btn(id, label string, r image.Rectangle, bg, fg color.RGBA) {
	ui.RoundRect(pn.p.img, r, 18, bg)
	ui.DrawTextCentered(pn.p.img, pn.f.bold, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, fg, visual(label))
	pn.p.buttons = append(pn.p.buttons, button{id, r})
}

// row lays out labels as equal buttons across the page at the current position; selected is
// highlighted (in red when warn is set).
func (pn *pen) row(ids, labels []string, selected string, warn bool) {
	pn.y += 24
	n := len(ids)
	gap := 20
	w := (pn.W - 2*pn.mx - gap*(n-1)) / n
	for i := range ids {
		x := pn.mx + i*(w+gap)
		bg, fg := pgBtn, pgText
		if ids[i] == selected {
			bg, fg = pgSel, pgDark
			if warn { // a dangerous action waiting for its confirming tap
				bg = pgWarn
			}
		}
		pn.btn(ids[i], labels[i], image.Rect(x, pn.y, x+w, pn.y+100), bg, fg)
	}
	pn.y += 100
}

// settings stored in /data/condor/settings.json.
type savedSettings struct {
	Brightness int `json:"brightness"`
	ScreenOff  int `json:"screen_off_minutes"` // 0 = never
	// Animations: screens slide, sheets rise, pages glide (Settings > Display & Brightness >
	// Animations). On by default since frames are composed from copies (anim.go,
	// fastscroll.go) rather than redrawn; off, screens change at once, as on e-readers.
	Animations bool `json:"animations"`
	// Light: the light look (Apple Books' white). Dark, like a Kindle's dark mode, is the
	// default.
	Light bool `json:"light"`
	// NoLock: wake straight into Margin, without the lock screen (cover, time).
	NoLock bool `json:"no_lock_screen"`
	// PinHash: the passcode's hash (passcode.go); "" for none.
	PinHash string `json:"passcode,omitempty"`
	// TextSize: the interface's text, 0.9 to 1.15 (0 = 1).
	TextSize float64 `json:"text_size,omitempty"`
	// Wallpaper: the lock screen's photo (wallpaper.go); "" for the book's cover.
	Wallpaper string `json:"wallpaper,omitempty"`
	// The alarm (sleep.go): on, its time in minutes after midnight, no sunrise before it.
	AlarmOn   bool `json:"alarm_on,omitempty"`
	AlarmMin  int  `json:"alarm_minutes"`
	NoSunrise bool `json:"no_sunrise,omitempty"`
	// Wind-down: warm and dim from WindMin (minutes after midnight) until 5 am.
	WindOn  bool `json:"wind_down_on,omitempty"`
	WindMin int  `json:"wind_down_minutes"`
	// Home's widgets: their order, and the hidden ones (bookshome.go).
	HomeOrder  []string        `json:"home_order,omitempty"`
	HomeHidden map[string]bool `json:"home_hidden,omitempty"`
	// SomaHidden: the workstation Overview's cards switched off (Customize).
	SomaHidden map[string]bool `json:"soma_hidden,omitempty"`
	// SmoothScroll: pages follow the finger and fling (the default). Off: a swipe jumps a
	// screen, as on a Kindle.
	SmoothScroll bool `json:"smooth_scroll"`
	// Motion: the settings have had motion (animations, following the finger) turned on once,
	// when it became the default; after that the switches are the person's.
	Motion int `json:"motion,omitempty"`
}

var settingsPath = marginHome + "/settings.json" // tests use a temp file

func loadSettings() savedSettings {
	s := savedSettings{Brightness: 80, ScreenOff: 5, AlarmMin: 7 * 60, WindMin: 22*60 + 30}
	if b, err := os.ReadFile(settingsPath); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.Motion < 1 { // motion became the default: once, for settings saved before
		s.Animations, s.SmoothScroll, s.Motion = true, true, 1
	}
	s.Brightness = min(max(s.Brightness, 10), 100)
	return s
}

func (s savedSettings) save() {
	b, _ := json.MarshalIndent(s, "", "  ")
	os.MkdirAll(filepath.Dir(settingsPath), 0o755)
	os.WriteFile(settingsPath, b, 0o644)
}
