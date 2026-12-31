package main

import (
	"fmt"
	"image"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"margin-init/ui"
)

// The launcher (home) and settings pages, and what their buttons do.

func kernelRelease() string {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return strings.TrimSpace(string(b))
}

func uptime() string {
	b, _ := os.ReadFile("/proc/uptime")
	var secs float64
	fmt.Sscan(string(b), &secs)
	d := time.Duration(secs) * time.Second
	return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
}

var reSSID = regexp.MustCompile(`(?m)^\s*ssid="([^"]*)"`)

// savedSSID is the network `wifi connect` saved, or "".
func savedSSID() string {
	b, err := os.ReadFile(alpineRoot + "/etc/margin/wpa.conf")
	if err != nil { // saved before Margin was renamed (wifi carries it over on its next run)
		if b, err = os.ReadFile(alpineRoot + "/etc/condor/wpa.conf"); err != nil {
			return ""
		}
	}
	if m := reSSID.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// batteryInfo returns e.g. "62%  charging  3.91 V".
func batteryInfo() string {
	pct, charging := ui.ReadBattery()
	if pct < 0 {
		return "no battery found"
	}
	s := fmt.Sprintf("%d%%", pct)
	if charging {
		s += "  charging"
	}
	if b, err := os.ReadFile("/sys/class/power_supply/cw2015_battery/voltage_now"); err == nil {
		var uv float64
		fmt.Sscan(strings.TrimSpace(string(b)), &uv)
		s += fmt.Sprintf("  %.2f V", uv/1e6)
	}
	return s
}

// showPage draws the current page (launcher or settings) under the bar. Caller holds drawMu.
func (c *console) showPage() {
	if !c.screenOn {
		return
	}
	if c.mode == modeVideo {
		c.videoRedraw() // the player draws itself, in landscape
		return
	}
	c.endGPUScroll()
	c.sc.cpuOn, c.sc.motion, c.sc.glide, c.press.on = false, nil, nil, false // whatever moved or was pressed, drawn again
	c.tabsOn = ""                                                            // booksTabs says which, if the page has tabs
	c.pageGen++
	covers.mu.Lock()
	covers.loaded = func(url string) { // whichever screen shows it now
		drawMu.Lock()
		c.coverLoaded(url)
		drawMu.Unlock()
	}
	covers.mu.Unlock()
	start := time.Now()
	defer func() {
		// Touches wait while a page is drawn: say when that's long enough to feel.
		if d := time.Since(start); d > 150*time.Millisecond {
			log.Printf("slow page: mode %d drawn in %v", c.mode, d.Round(time.Millisecond))
		}
	}()
	// Going to another view: what was kept of it, at once (views.go).
	vkey := c.viewKey()
	shown := vkey != "" && vkey != c.viewOn && !c.viewFresh && c.viewShow(vkey)
	if !shown {
		soma.track() // which of Soma's records the drawing reads: kept, it's redrawn when they change
	}
	switch {
	case shown:
	case c.mode == modeSettings:
		c.page = c.settingsPage()
	case c.mode == modeBooks:
		c.page = c.shelfPage()
	case c.mode == modeReader && c.book != nil:
		c.page = c.readerPage()
	case c.mode == modeStore:
		c.page = c.storePage()
	case c.mode == modeWords:
		c.page = c.wordsPage()
	case c.mode == modeSoma:
		c.page = c.somaPage()
	case c.mode == modePlaybox:
		c.page = c.playboxPage()
	case c.mode == modeBrowser:
		c.page = c.browserPage()
	case c.mode == modePins:
		c.page = c.pinsPage()
	case c.mode == modeVault:
		c.page = c.vltPage()
	default:
		c.page = c.booksHomePage()
	}
	if !shown {
		fields := soma.tracked()
		c.blitPage() // the window of a tall page that's scrolled to
		// Named as it is now (drawing may have settled the page's defaults), and kept for the
		// next time it's opened, before toasts and keyboards. A view drawn under a sheet or
		// while typing isn't kept, but stays the one on screen: back from it is drawn fresh.
		if vkey = c.viewKey(); vkey != "" {
			c.viewOn = vkey
			c.viewKeep(vkey, fields)
		}
	}
	c.prefetchPage()
	c.prefetchTurn()
	c.prefetchRows()
	if c.mode != modeReader { // the reader draws its own, under its overlays
		c.drawToast()
	}
	if (c.mode == modeStore && c.store.typing) || (c.mode == modeWords && c.wui.edit) || (c.mode == modeSoma && c.somaUI.typing) || (c.mode == modeSettings && (c.apps.typing || c.wifi.typing)) ||
		(c.mode == modePlaybox && c.pb.typing) || (c.mode == modeBrowser && c.br.typing) || (c.mode == modePins && c.pins.typing) || c.vltTyping() {
		c.skb.draw()
		c.drawTypeBar()
	}
	if c.mode == modeVault && c.vlt.ed != nil {
		c.vltEditDraw(true)
	}
	c.s.Flush()
}

// setMode switches screens. Caller holds drawMu.
func (c *console) setMode(m mode) {
	if m != modeVideo && c.vid != nil && !(c.vid.mini && m == modePlaybox) {
		c.stopVideo() // the film stops when something else takes the screen (the alarm)
	}
	if c.mode == modePins && m != modePins {
		c.pinsLeft()
	}
	if c.mode == modeVault && m != modeVault {
		c.vltLeft()
	}
	c.mode, c.confirm, c.viewOn = m, "", ""
	if m == modeBrowser || m == modePins || m == modeVault {
		c.lastWeb = m // the Browser tab goes back to it
	}
	if m == modeBooksHome || m == modeBooks || m == modeStore || m == modeWords {
		c.lastMargin = m // the Margin tab goes back to it
	}
	c.redrawAll()
}

// pageTap handles a finger lifting on the launcher or settings. Caller holds drawMu.
func (c *console) pageTap(x, y int) {
	if c.page == nil {
		return
	}
	if id, r := c.page.hitRect(x, c.pageYAt(x, y)); id != "" {
		c.tapFrom, _ = c.onScreen(r, y)
		c.tapAt = image.Pt(x, c.pageYAt(x, y))
		c.tapID(id)
		c.tapFrom = image.Rectangle{}
	}
}

// tapID does what the page's button id does, as a tap on it. Caller holds drawMu.
func (c *console) tapID(id string) {
	if id != c.confirm {
		c.confirm = ""
	}
	if c.homeEditTap(id) || c.booksTap(id) || c.pinsTap(id) || c.vltTap(id) || c.homeTap(id) || c.storeTap(id) || c.wordsTap(id) || c.readerTap(id) || c.somaTap(id) || c.wallTap(id) || c.appsTap(id) || c.appsSearchTap(id) || c.wifiTap(id) || c.btTap(id) ||
		c.playboxTap(id) || c.browserTap(id) {
		return
	}
	switch {
	case strings.HasPrefix(id, "set:pane:"):
		c.setPane = strings.TrimPrefix(id, "set:pane:")
		c.showPage()
		return
	}
	switch id {
	case "store":
		c.store.sel = nil
		c.transition("push", image.Rectangle{}, func() { c.setMode(modeStore) })
		return
	case "terminal":
		c.transition("push", image.Rectangle{}, func() { c.setMode(modeTerminal) })
		return
	case "settings":
		c.transition("push", image.Rectangle{}, func() { c.setMode(modeSettings) })
		return
	case "home":
		c.transition("pop", image.Rectangle{}, func() { c.setMode(modeBooksHome) })
		return
	case "dark":
		c.setAppearance(c.cfg.Light) // switches: light becomes dark and back
		c.cfg.save()
		c.redrawAll()
		return
	case "alarm":
		c.cfg.AlarmOn = !c.cfg.AlarmOn
		c.cfg.save()
	case "sunrise":
		c.cfg.NoSunrise = !c.cfg.NoSunrise
		c.cfg.save()
	case "wind":
		c.cfg.WindOn = !c.cfg.WindOn
		c.cfg.save()
	case "alarm-", "alarm+", "wind-", "wind+":
		m := &c.cfg.AlarmMin
		if strings.HasPrefix(id, "wind") {
			m = &c.cfg.WindMin
		}
		d := 15
		if strings.HasSuffix(id, "-") {
			d = -15
		}
		*m = ((*m+d)%(24*60) + 24*60) % (24 * 60)
		c.cfg.save()
	case "text-", "text+":
		sizes := []float64{0.9, 1, 1.1, 1.15}
		i := 1
		for k, s := range sizes {
			if s == textScale {
				i = k
			}
		}
		if id == "text+" {
			i = min(i+1, len(sizes)-1)
		} else {
			i = max(i-1, 0)
		}
		setTextScale(sizes[i])
		c.cfg.TextSize = sizes[i]
		c.cfg.save()
		c.redrawAll()
		return
	case "bright-", "bright+":
		step := 10
		if id == "bright-" {
			step = -10
		}
		c.cfg.Brightness = min(max(c.cfg.Brightness+step, 10), 100)
		setBacklight(c.cfg.Brightness)
		c.cfg.save()
	case "smoothscroll":
		c.cfg.SmoothScroll = !c.cfg.SmoothScroll
		c.cfg.save()
	case "lock":
		c.cfg.NoLock = !c.cfg.NoLock
		c.cfg.save()
	case "passcode":
		if c.cfg.PinHash == "" {
			c.startPin("set")
		} else {
			c.startPin("off")
		}
		return
	case "anim":
		c.cfg.Animations = !c.cfg.Animations
		c.cfg.save()
	case "gpu":
		if gpuEnabled() {
			os.Remove(gpuFlag)
			if c.disp != nil { // back to the framebuffer: a clean start is the sure way
				c.powerAction("restart")
				return
			}
		} else {
			os.WriteFile(gpuFlag, nil, 0o644)
			c.gpuFailed = false
			c.wantGPU()
		}
	case "off0", "off1", "off5", "off10":
		fmt.Sscanf(id, "off%d", &c.cfg.ScreenOff)
		c.cfg.save()
	case "wifi":
		c.wifiOn()
	case "restart", "poweroff", "android":
		if c.confirm != id {
			c.confirm = id // first tap: ask for a second one
			go func() {
				time.Sleep(4 * time.Second)
				drawMu.Lock()
				if c.confirm == id {
					c.confirm = ""
					if c.mode == modeSettings {
						c.showPage()
					}
				}
				drawMu.Unlock()
			}()
		} else {
			c.powerAction(id)
			return
		}
	}
	c.showPage()
}

// powerAction restarts, powers off, or goes back to Android. Android's init does the clean
// shutdown (sync, unmount) when sys.powerctl is set. Caller holds drawMu.
func (c *console) powerAction(id string) {
	what := map[string]string{"restart": "reboot", "poweroff": "shutdown", "android": "reboot"}[id]
	if id == "android" {
		os.Remove(marginHome + "/autostart")
		os.Remove(marginHome + "/takeover")
	}
	log.Printf("power: %s (%s)", id, what)
	msg := map[string]string{"restart": "restarting...", "poweroff": "powering off...", "android": "restarting into Android..."}[id]
	pn := newPen(c.s.W, c.s.H-c.barH, c.pf)
	pn.text(c.pf.title, pgText, pn.mx, 400, msg)
	c.s.blitRGBA(pn.p.img, 0, c.barH)
	c.s.Flush()
	syncDisks()
	if err := exec.Command("/system/bin/setprop", "sys.powerctl", what).Run(); err != nil {
		log.Printf("setprop sys.powerctl %s: %v", what, err)
	}
}
