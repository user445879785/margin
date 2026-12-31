package main

import (
	"fmt"
	"image"
	"image/color"
	"log"
	"net"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/go-fonts/dejavu/dejavusansmono"
	"github.com/go-fonts/dejavu/dejavusansmonobold"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"

	"margin-init/vt"
)

// consoleAddr is where `margin term` connects: input goes into the shell on the tablet's
// screen, and the shell's output is copied back, so the PC and the tablet show one session.
const consoleAddr = "127.0.0.1:2323"

const consoleFontSize = 26 // ~73x57 cells on the 1200x1920 portrait screen

// Colours: black background, and Apple's dark-mode system colours for the 16 ANSI ones
// (red, green, yellow, blue, purple, teal...), so the terminal matches the rest of Margin.
var (
	consoleFG = rgb(0xe5e5ea)
	consoleBG = rgb(0x000000)
	ansi      = [16]color.RGBA{
		rgb(0x48484a), rgb(0xff453a), rgb(0x32d74b), rgb(0xffd60a),
		rgb(0x0a84ff), rgb(0xbf5af2), rgb(0x64d2ff), rgb(0xe5e5ea),
		rgb(0x8e8e93), rgb(0xff6961), rgb(0x30db5b), rgb(0xffd426),
		rgb(0x409cff), rgb(0xda8fff), rgb(0x70d7ff), rgb(0xffffff),
	}
)

// console is the terminal shown on the tablet's screen.
type console struct {
	s                *Screen
	t                *vt.Term
	reg, bold        font.Face
	cw, ch, asc      int // cell width, cell height, baseline offset
	offX, offY       int // grid origin, centring the grid on the screen
	mu               sync.Mutex
	master           *os.File        // the pty of the Terminal tab on show (termtabs.go), nil between programs
	terms            [2]*termSession // the Terminal's tabs: Shell and Claude
	cur              int             // the tab on show
	claudeOnce       sync.Once       // Claude starts the first time its tab opens
	kb               *keyboard
	tu               termUI      // scrollback, selection, copy and paste (termui.go)
	ts               termScroll  // the scrollback moving with the finger (termscroll.go)
	selJob, swipeJob frameJob    // a selection being dragged, a card swiped: the latest move per frame
	wcal             calMotion   // the Planner's week moving (work_calweek.go)
	cb               clipState   // the Clipboard over the keyboard: commands from GitHub (clipboard.go)
	termDrawn        []termRow   // what render last drew on each terminal row
	xapp             *xapp       // a desktop app open full screen (desktop.go)
	locked           bool        // the lock screen is up (lock.go)
	pinMode          string      // the passcode keypad is up: "unlock", "set", "confirm", "off" (passcode.go)
	pinEntry         string      // the digits typed so far
	pinFirst         string      // a new passcode, the first time
	pinMsg           string      // "Wrong passcode"
	pinBG            *image.RGBA // the keypad, drawn once (passcode.go)
	pinBGKey         string
	pinBlur          *image.RGBA     // what was on the screen when the keypad opened, blurred and dimmed
	lockBlur         *image.RGBA     // the lock screen blurred, made once it's up so the keypad opens at once
	walls            wallState       // Settings > Wallpaper (wallpaper.go)
	alarm            string          // the alarm is up: "sunrise", "ringing", "morning" (sleep.go)
	alarmDay         string          // the day it was last dismissed
	winding          bool            // wind-down: warm and dim
	weather          weatherNow      // Algiers, for the morning
	somaReadSecs     float64         // reading time not yet added to Soma (reader.go)
	fieldBack        int             // the cursor in the field being typed in, from its end (lineedit.go)
	ringsDay         string          // the day the rings card shows ("" for today)
	homeEdit         bool            // Home's widgets are being rearranged (a long press)
	lastMargin       mode            // the Margin page last open (Home, Library, Store, Words)
	tasks            taskState       // Settings > Task Manager (taskman.go)
	apps             appsState       // Settings > Linux Apps (apps.go)
	df               dictFetch       // the open book's words, saved for offline Look Up (dict.go)
	sc               scrollState     // pages and rows scrolled by a finger (scroll.go)
	press            pressState      // the button under a finger, shown pressed (press.go)
	edge             edgeState       // a swipe in from the left edge, going back (edgeback.go)
	tapFrom          image.Rectangle // the button being tapped, on the screen (a book opens out of it)
	wifi             wifiUI          // Settings > Wi-Fi: networks around, a password being typed (wifiui.go)
	tabsOn           string          // the selected tab of the page on screen ("" if it has no tab bar)
	drag             dragState       // a to-do being dragged (work_drag.go)
	viewOn           string          // the kept view on screen (views.go)
	viewFresh        bool            // showPage is drawing it fresh, not showing what was kept
	viewRefreshGen   int
	wkFresh          bool                     // the page under a sheet is drawn fresh (work.go)
	wkRefreshOn      bool                     // ...and waits for a quiet moment to be
	termBar          *page                    // the tab bar over the terminal, as a page (its taps)
	glyphs           map[glyphKey]*image.RGBA // rendered cells, reused (fonts are slow to rasterize)
	barH             int                      // status bar height at the top
	screenOn         bool
	mode             mode  // launcher, terminal or settings
	page             *page // the launcher/settings page on screen, for taps
	pf               *pageFonts
	cfg              savedSettings // brightness, screen-off timeout
	confirm          string        // power button waiting for its second tap
	wifiBusy         bool
	lastInput        time.Time // for the screen-off timeout
	stats            barStats  // the memory and processor readout in the status bar (barstats.go)
	lib              *library  // reader prefs + progress per book
	rf               *readerFonts
	book             *openBook
	shelf            []shelfBook
	store            storeState
	skb              *keyboard         // the store's search keyboard
	typeGen          int               // the page redraw a pause in typing is waiting for (typebar.go)
	tbar             typeBarCache      // the bar (or composer) above the keyboard, drawn without its text
	inField          inlineField       // a search field typed into in place (typebar_inline.go)
	cmpBare          bool              // composerLayout leaves the title out (typebar.go keeps it that way)
	kbFingers        map[int]*keyboard // fingers that came down on a keyboard
	fromStore        bool              // the open book came from the store (a preview or a download)
	rd               readerUI          // the reader's selection, menus, panels, gestures
	pcache           pageCache         // the current book page, drawn once
	marksVersion     int
	lastRead         time.Time
	words            *wordBook
	shelfFrom        int // first book on the library page
	shelfPer         int
	homePop          []*storeItem // Home: Gutenberg\'s most read
	homePopLoading   bool
	homePopErr       time.Time
	homePopAt        time.Time               // when homePop was fetched (kept on the tablet: homekeep.go)
	homeShelf        map[int]*homeShelfState // Home's store rows (bookshome.go)
	homeKept         bool                    // the kept rows have been read back (homeRestore)
	arrived          map[string]bool         // covers loaded since Home's rows were last repainted
	arrivedQueued    bool
	redrawQueued     bool // a redraw for arrivals (redrawSoon) is coming
	homeRedrawQueued bool
	setPane          string     // Settings: the pane shown
	readerFrom       mode       // where the open book was opened from, for "Library"
	animA, animB     []byte     // the screen before and after a transition (native layout)
	gpu              gpuDev     // animations on the GPU (gpu.go), nil when they're on the CPU
	somaUI           somaUI     // the Soma tab (soma.go)
	disp             gpuDisplay // the GPU showing the screen (gpu.go), nil when it's the framebuffer
	pageGen          int        // bumped whenever the page is drawn (the GPU's copy is then stale)
	gpuStarting      bool
	gpuFailed        bool
	wui              wordsUI
	pb               pbUI          // the Playbox tab (playbox.go)
	vid              *videoPlayer  // the film playing (video.go), nil when none
	aud              *listenPlayer // what's being listened to (listen.go), nil when nothing
	yt               ytUI          // Playbox's YouTube tab (youtube.go)
	pc               pcUI          // Playbox's Podcasts tab (podcasts.go)
	dl               dlUI          // Playbox's Downloads tab (downloads_tab.go)
	br               browserUI     // the Browser tab (browser.go)
	vlt              vltUI         // ...and Obsidian (vault_ui.go)
	wheels           bool          // wheelTicker runs
	pins             pinsUI        // ...and Pinterest beside it (pins_ui.go)
	lastWeb          mode          // which of the two the Browser tab opens
	tapAt            image.Point   // where the last tap was, on the page
	clients          map[net.Conn]bool
}

func newConsole(s *Screen) (*console, error) {
	mk := func(ttf []byte) (font.Face, error) {
		f, err := opentype.Parse(ttf)
		if err != nil {
			return nil, err
		}
		return opentype.NewFace(f, &opentype.FaceOptions{Size: consoleFontSize, DPI: 72, Hinting: font.HintingFull})
	}
	reg, err := mk(dejavusansmono.TTF) // Menlo, macOS Terminal's font, is drawn from DejaVu Sans Mono
	if err != nil {
		return nil, err
	}
	bold, err := mk(dejavusansmonobold.TTF)
	if err != nil {
		return nil, err
	}
	adv, _ := reg.GlyphAdvance('M')
	m := reg.Metrics()
	c := &console{s: s, reg: reg, kbFingers: map[int]*keyboard{}, bold: bold, cw: adv.Ceil(),
		ch: (m.Ascent + m.Descent).Ceil() + 2, asc: m.Ascent.Ceil() + 1, clients: map[net.Conn]bool{}}
	c.glyphs = map[glyphKey]*image.RGBA{}
	c.barH = c.ch + 8
	c.screenOn, c.mode, c.cfg, c.lastInput = true, modeBooksHome, loadSettings(), time.Now()
	c.locked = c.cfg.PinHash != "" // a restart asks for the passcode too
	setTextScale(c.cfg.TextSize)
	if c.pf, err = loadPageFonts(); err != nil {
		return nil, err
	}
	c.lib = loadLibrary()
	setPalette(!c.cfg.Light)
	if c.lib.Prefs.ThemeSet < 3 { // the system went dark (Kindle style): books open dark too
		if !c.cfg.Light {
			c.lib.Prefs.Theme = themeNight
		}
		c.lib.Prefs.ThemeSet = 3
		c.lib.save()
	}
	c.rf = c.readerFontsNow()
	c.words = loadWords()
	cols, rows := (s.W-2*consolePad)/c.cw, c.rowsFor(s.H-kbHeight-accH)
	c.offX, c.offY = (s.W-cols*c.cw)/2, c.barH+termTabsH+consolePad/2
	c.newTermSessions(cols, rows)
	if c.kb, err = newKeyboard(s, c.input, c.keyboardShown); err != nil {
		return nil, err
	}
	c.kb.dark = true                                 // the terminal's keyboard
	c.skb, err = newTextKeyboard(s, func(b []byte) { // typing on a page: the store's search, a word's meaning
		if c.xapp != nil {
			c.xappKey(b)
		} else if c.mode == modeWords {
			c.wordsKey(b)
		} else if c.mode == modeSoma {
			c.somaKey(b)
		} else if c.mode == modeSettings && c.wifi.typing {
			c.wifiKey(b)
		} else if c.mode == modeSettings {
			c.appsKey(b)
		} else if c.mode == modePlaybox {
			c.pbKey(b)
		} else if c.mode == modeBrowser {
			c.brKey(b)
		} else if c.mode == modePins {
			c.pinKey(b)
		} else if c.mode == modeVault {
			c.vltKey(b)
		} else {
			c.storeKey(b)
		}
	}, func(visible bool) {
		if !visible { // its hide key: stop typing
			if c.somaUI.typing && c.somaUI.sheetBack != "" { // back to the sheet it was typed from
				c.somaUI.sheet, c.somaUI.sheetBack = c.somaUI.sheetBack, ""
			}
			c.somaUI.prompt = ""
			c.store.typing, c.wui.edit, c.somaUI.typing, c.apps.typing, c.wifi.typing = false, false, false, false, false
			c.pb.typing, c.br.typing, c.pins.typing, c.vlt.typing = false, false, false, false
			c.showPage()
		}
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// consolePad keeps text off the bezel.
const consolePad = 16

// rowsFor is how many text rows fit in a console area h pixels tall.
func (c *console) rowsFor(h int) int { return (h - c.barH - termTabsH - consolePad) / c.ch }

// keyboardShown resizes the console around the on-screen keyboard (shown or hidden): the
// grid of both Terminal tabs, their programs' window size (they get SIGWINCH), and a full
// redraw. Caller holds drawMu (the keyboard calls it from a touch).
func (c *console) keyboardShown(visible bool) {
	rows := c.rowsFor(c.termAreaH())
	c.mu.Lock()
	for _, s := range c.terms {
		s.t.Resize(s.t.Cols, rows)
		if s.master != nil {
			setWinsize(s.master, s.t.Cols, s.t.Rows)
		}
	}
	if c.master != nil && c.master != c.terms[c.cur].master {
		setWinsize(c.master, c.t.Cols, c.t.Rows)
	}
	c.mu.Unlock()
	c.redrawAll()
}

// touchLoop feeds touches to the on-screen keyboard. It doesn't return.
func (c *console) touchLoop() {
	for {
		err := readTouch("Goodix", c.s.fbW, c.s.fbH, c.s.rot, func(string, ...any) {}, func(pts []TouchPoint) {
			got := touchWaits() // a drawing nobody's waiting for gives way (views.go)
			drawMu.Lock()
			got()
			defer drawMu.Unlock()
			// A bug in what a tap does must not take Margin down: that left the last picture
			// frozen on the screen until a restart. Logged, and the next touch goes on.
			defer func() {
				if r := recover(); r != nil {
					log.Printf("touch: panic: %v\n%s", r, debug.Stack())
				}
			}()
			c.lastInput = time.Now()
			if !c.screenOn {
				return // only the power button wakes the screen
			}
			for _, p := range pts {
				if c.alarm == "" && c.pinMode == "" && !c.locked && c.mode == modeVideo && c.vid != nil {
					c.videoTouch(p) // a film: the whole screen is the player's
					continue
				}
				if c.alarm == "" && c.pinMode == "" && !c.locked && c.mode == modePlaybox && c.vid != nil && c.vid.mini && c.videoMiniTouch(p) {
					continue // the mini player's card (video_mini.go)
				}
				if c.alarm != "" {
					c.alarmTouch(p)
					continue
				}
				if c.pinMode != "" {
					c.pinTouch(p)
					continue
				}
				if c.locked { // the lock screen: a tap opens Margin where it was (after the passcode)
					if p.Up {
						if c.cfg.PinHash != "" {
							c.startPin("unlock")
						} else {
							c.unlock()
						}
					}
					continue
				}
				if c.xapp != nil { // a desktop app has the screen
					c.xappTouch(p)
					continue
				}
				// The left of the status bar ("‹ Books" in Terminal and Settings) goes back to
				// the Books app from any screen.
				if p.Up && p.Y < c.barH && p.X < c.s.W/3 {
					if c.mode != modeBooksHome {
						c.transition("pop", image.Rectangle{}, func() { c.setMode(modeBooksHome) })
					}
					continue
				}
				// A finger that touched a keyboard stays its, even once its key (Enter, say)
				// has put the keyboard away.
				if kb := c.kbFingers[p.Slot]; kb != nil && !p.Down {
					if p.Up {
						delete(c.kbFingers, p.Slot)
					}
					if kb.visible {
						kb.touch(p)
					}
					continue
				}
				if p.Down {
					switch {
					case c.mode == modeTerminal && c.kb.visible && p.Y >= c.kb.y0:
						c.kbFingers[p.Slot] = c.kb
					case c.skb.visible && p.Y >= c.skb.y0 && c.mode != modeTerminal:
						if _, ok := c.pageTyping(); ok || (c.mode == modeStore && c.store.typing) || c.vltTyping() {
							c.kbFingers[p.Slot] = c.skb
						}
					}
				}
				switch {
				case c.mode == modeTerminal && (p.Down && p.Y < c.barH+termTabsH || !p.Down && c.sc.drag && c.page == c.termBar):
					c.pageTouch(p) // the tab bar above the shell
				case c.mode == modeTerminal && c.kb.visible && p.Y >= c.kb.y0:
					c.kb.touch(p)
				case c.mode == modeTerminal:
					c.termTouch(p) // scrollback, selection, the shortcuts bar
				case c.mode == modeStore && c.store.typing && c.skb.visible && p.Y >= c.skb.y0:
					c.skb.touch(p)
				case c.mode == modeWords && c.wui.edit && c.skb.visible && p.Y >= c.skb.y0:
					c.skb.touch(p)
				case c.mode == modeSettings && (c.apps.typing || c.wifi.typing) && c.skb.visible && p.Y >= c.skb.y0:
					c.skb.touch(p)
				case c.mode == modeSoma && c.somaUI.typing && c.skb.visible && p.Y >= c.skb.y0:
					c.skb.touch(p)
				case c.mode == modePlaybox && c.pb.typing && c.skb.visible && p.Y >= c.skb.y0:
					c.skb.touch(p)
				case c.mode == modeBrowser && c.br.typing && c.skb.visible && p.Y >= c.skb.y0,
					c.mode == modePins && c.pins.typing && c.skb.visible && p.Y >= c.skb.y0,
					c.vltTyping() && c.skb.visible && p.Y >= c.skb.y0:
					c.skb.touch(p)
				case c.mode == modeReader && c.book != nil:
					c.readerTouch(p)
				default:
					c.pageTouch(p) // scroll the page or a row, or tap
				}
			}
		})
		log.Printf("touch: %v; retrying in 2s", err)
		time.Sleep(2 * time.Second)
	}
}

func colorOf(i uint8, def color.RGBA, bold bool) color.RGBA {
	if i == vt.Default {
		return def
	}
	if bold && i < 8 {
		i += 8 // bold ANSI colours are drawn bright, like a Linux tty
	}
	return ansi[i]
}

// termRow is a terminal row as last drawn.
type termRow struct {
	cells  []vt.Cell
	cursor int
}

// render draws the rows that changed and writes them to the screen. Callers hold drawMu.
func (c *console) render() {
	if !c.screenOn || c.mode != modeTerminal {
		return // dirty marks stay; redrawAll repaints everything when the terminal shows again
	}
	if c.tu.back > 0 || c.ts.on {
		return // reading the scrollback: new output waits until the view goes live again
	}
	if c.tu.selOn {
		c.t.TakeDirty()
		c.renderView()
		c.s.Flush()
		return
	}
	rows := c.t.TakeDirty()
	if len(rows) == 0 {
		return
	}
	if len(c.termDrawn) != c.t.Rows {
		c.termDrawn = make([]termRow, c.t.Rows)
	}
	for _, y := range rows {
		cells, cursor := c.t.Snapshot(y)
		// Only the cells that changed since this row was drawn: a typed character is one
		// cell, and the screen sends far less (turned a quarter, a whole row is all of it).
		d := &c.termDrawn[y]
		a, b := 0, len(cells)-1
		if d.cells != nil && len(d.cells) == len(cells) {
			same := func(x int) bool { return cells[x] == d.cells[x] && (x == cursor) == (x == d.cursor) }
			for a <= b && same(a) {
				a++
			}
			for b >= a && same(b) {
				b--
			}
		}
		d.cells, d.cursor = cells, cursor
		if a > b {
			continue
		}
		if c.cb.open && c.offY+(y+1)*c.ch > c.cb.rect.Min.Y {
			continue // under the Clipboard: drawn again when it closes
		}
		line := image.NewRGBA(image.Rect(0, 0, (b-a+1)*c.cw, c.ch))
		for x := a; x <= b; x++ {
			cell := cells[x]
			fg, bg := colorOf(cell.FG, consoleFG, cell.Bold), colorOf(cell.BG, consoleBG, false)
			if x == cursor {
				fg, bg = bg, consoleFG
			}
			c.putGlyph(line, (x-a)*c.cw, cell.Ch, fg, bg, cell.Bold)
		}
		c.s.blitRGBA(line, c.offX+a*c.cw, c.offY+y*c.ch)
	}
	if err := c.s.Flush(); err != nil {
		log.Printf("flush: %v", err)
	}
}

// input types p into the Terminal tab on show (the keyboard, the shortcuts bar).
func (c *console) input(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.master != nil {
		c.master.Write(p)
	}
}

func banner() string {
	rel, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	system := "Android shell (install Alpine: margin alpine install)"
	if v := alpineVersion(); v != "" {
		system = "Alpine Linux " + v
	}
	return fmt.Sprintf("\r\n\x1b[1;36mMargin\x1b[0m   \x1b[32m%s\x1b[0m   \x1b[90mkernel %s\x1b[0m\r\n"+
		"\x1b[90mswipe to scroll back · hold a finger to select text\x1b[0m\r\n\r\n",
		system, strings.TrimSpace(string(rel)))
}

// run keeps the Shell tab's shell running (termtabs.go: runSession). It doesn't return.
func (c *console) run() {
	c.runSession(c.terms[termShell], startShell, banner())
}

// serve accepts `margin term` connections and joins them to the screen's session.
func (c *console) serve() {
	for {
		ln, err := net.Listen("tcp", consoleAddr)
		if err != nil {
			log.Printf("listen %s: %v; retrying", consoleAddr, err)
			time.Sleep(2 * time.Second)
			continue
		}
		log.Printf("console listening on %s", consoleAddr)
		for {
			conn, err := ln.Accept()
			if err != nil {
				break
			}
			log.Printf("console client %s", conn.RemoteAddr())
			c.mu.Lock()
			c.clients[conn] = true
			c.mu.Unlock()
			c.inputTo(c.terms[termShell], []byte("\n")) // fresh prompt for the newcomer
			go func() {
				buf := make([]byte, 1024)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						c.inputTo(c.terms[termShell], buf[:n]) // the PC shares the Shell tab
					}
					if err != nil {
						break
					}
				}
				c.mu.Lock()
				delete(c.clients, conn)
				c.mu.Unlock()
				conn.Close()
			}()
		}
		ln.Close()
	}
}
