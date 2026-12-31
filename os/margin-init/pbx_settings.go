package main

import (
	"fmt"
	"image"
	"time"

	"margin-init/ui"
)

// Playbox's settings (SettingsView), with the tablet's own: its video chip, its sound outputs.

func (c *console) pbSwitch(id, label string, on bool, set func(cfg *pbSettings, on bool)) pxLineItem {
	return pxLineItem{id: id, label: label, on: &on, fn: func() {
		cfg := pbSettingsNow()
		set(cfg, !on)
		cfg.save()
	}}
}

func (c *console) pbSettingsPage() *page {
	pb := &c.pb
	cfg := pbSettingsNow()
	p := c.px("pbt:settings", 5200)
	p.big("Settings")

	p.groupHeader("Posters")
	p.group([]pxLineItem{{label: fmt.Sprintf("Posters per row: %d", cfg.PosterCols), steps: [2]string{"pb:cols-", "pb:cols+"}}})
	p.y += 20
	pw, ph, gap := c.posterSize()
	ph = min(ph, 190)
	for k := range cfg.PosterCols { // a preview of the row
		x := pageGutter + k*(pw+gap)
		ui.RoundRect(p.img, image.Rect(x, p.y, x+pw, p.y+ph), 16, rgb(0x2e2e30))
		lucideIcon(p.img, "video", x+pw/2, p.y+ph/2, 40, pxGrey)
	}
	p.y += ph
	p.groupFooter("Applies immediately to Home, Search, Lists and Library.")

	p.groupHeader("Home")
	p.group([]pxLineItem{{id: "pb:homelists", icon: "layout-grid", label: "Lists on Home", opens: true, fn: func() { c.pbPush(&pbNav{kind: "homelists"}) }}})
	p.groupFooter("Choose which lists show. Adult ones are off.")

	p.groupHeader("Letterboxd & Lists")
	who := cfg.LBName
	if who == "" {
		who = "Not connected"
	}
	p.group([]pxLineItem{{id: "pb:letterboxd", icon: "list", label: "Letterboxd", value: who, opens: true, fn: func() { c.pbPush(&pbNav{kind: "letterboxd"}) }}})
	p.y += 24

	p.groupHeader("Adult Add-ons (18+)")
	storeY := p.y + 100
	p.group([]pxLineItem{c.pbSwitch("pb:adultsearch", "Show in search", !cfg.NoAdultSearch, func(s *pbSettings, on bool) {
		s.NoAdultSearch = !on
		pb.searchMemo = nil
	}), {id: "pb:adultstore", label: "Show in the add-on store", on: &cfg.AdultStore, fn: func() {
		if cfg.AdultStore {
			cfg.AdultStore = false
			cfg.save()
			if pb.store.cat == adultGroup {
				pb.store.cat = ""
			}
			return
		}
		c.pbMenuOpen(image.Rect(p.w-560, storeY, p.w-pageGutter, storeY+100), 1, []pbMenuItem{{label: "Are you 18 or older?", head: true},
			{label: "I'm 18 or Older", fn: func() { cfg.AdultStore = true; cfg.save() }}, {label: "Cancel"}})
	}}})
	p.groupFooter("What installed adult add-ons bring has its own list at the end of a search.")

	p.groupHeader("Player")
	p.group([]pxLineItem{
		c.pbSwitch("pb:autonext", "Play the next episode by itself", !cfg.NoAutoNext, func(s *pbSettings, on bool) { s.NoAutoNext = !on }),
		c.pbSwitch("pb:gestures", "Brightness / volume swipe", !cfg.NoGestures, func(s *pbSettings, on bool) { s.NoGestures = !on }),
		c.pbSwitch("pb:hw", "Play films on the video chip", !cfg.NoHardware, func(s *pbSettings, on bool) { s.NoHardware = !on }),
		c.pbSwitch("pb:light", "Sharp picture (slower)", cfg.Sharp, func(s *pbSettings, on bool) { s.Sharp = on }),
		c.pbSwitch("pb:flip", "Turn the picture upside down", cfg.Flip, func(s *pbSettings, on bool) { s.Flip = on }),
		{label: fmt.Sprintf("Volume: %d%%", cfg.Volume), steps: [2]string{"pb:vol-", "pb:vol+"}},
	})
	p.groupFooter("Left side: swipe up or down to change the screen's brightness. Right side: the volume. The video chip plays H.264 films smoothly when Draw With the GPU is on; the others go to the processor, where 720p plays best.")

	p.groupHeader("Subtitles & Sound")
	subName := "Off"
	if cfg.SubLang != "" {
		subName = langName(cfg.SubLang)
	}
	subY := p.y
	p.group([]pxLineItem{{id: "pb:sublang", label: "Subtitles", value: subName + "  ⌄", fn: func() {
		var items []pbMenuItem
		for _, l := range []string{"", "ara", "fre", "eng", "spa", "ger", "ita", "por", "tur"} {
			label := "Off"
			if l != "" {
				label = langName(l)
			}
			items = append(items, pbMenuItem{label: label, on: l == cfg.SubLang, fn: func() { cfg.SubLang = l; cfg.save() }})
		}
		c.pbMenuOpen(image.Rect(p.w-400, subY, p.w-pageGutter, subY+100), 1, items)
	}}})
	p.groupFooter("Used for every title that has them. CC in the player changes the language, the colour, the size and the delay.")

	p.groupHeader("Sound output")
	cur := currentSoundDev()
	outs := []soundOut{{dev: "", name: "Speaker (the tablet's own chip)"}}
	if cloverviewCard() {
		outs = append(outs, soundOut{dev: soundHeadphones, name: "Headphones (the jack)"})
	}
	// Outputs for calls (voice, VoIP, Bluetooth, the modem) aren't listed at all: one tapped
	// by mistake froze the tablet (2026-12-03), and none of them can play a film.
	for _, o := range soundOutputs() {
		if !o.call {
			outs = append(outs, o)
		}
	}
	var lines []pxLineItem
	for _, o := range outs {
		lines = append(lines, pxLineItem{id: "pb:snd:" + o.dev, label: o.name, check: o.dev == cur})
	}
	p.group(lines)
	msg := "Tap an output: it's chosen and plays a chime. Pick the one you hear."
	if pb.soundTest != "" {
		msg = pb.soundTest
	}
	p.groupFooter(msg)

	p.groupHeader("Storage & History")
	size := "…"
	if pb.cacheKnown {
		size = humanBytes(float64(pb.cacheBytes))
	}
	if time.Since(pb.cacheAt) > 20*time.Second { // measured off the screen's lock
		pb.cacheAt = time.Now()
		go func() {
			n := cacheSize()
			drawMu.Lock()
			defer drawMu.Unlock()
			if !pb.cacheKnown || n != pb.cacheBytes {
				pb.cacheBytes, pb.cacheKnown = n, true
				if pb.view == "settings" && c.pbTop() {
					c.pbLater()
				}
			}
		}()
	}
	histY := p.y + 200
	p.group([]pxLineItem{{label: "Streamed videos", value: size}, {id: "pb:emptycache", label: "Clear Streamed Videos", col: pxPink},
		{id: "pb:clearhistory", label: "Clear Watch History", col: pxRed, fn: func() {
			c.pbMenuOpen(image.Rect(pageGutter, histY, 700, histY+100), 1, []pbMenuItem{{label: "Clear what you watched, how far, and your searches?", head: true},
				{label: "Clear History", red: true, fn: func() { pbLib.clearHistory(); cfg.Searches = nil; cfg.save(); c.toastMsg("History cleared") }}, {label: "Cancel"}})
		}}})
	p.groupFooter("Streamed videos are kept (up to 4 GB) to start faster the next time. Your downloads stay, in Movies on the tablet's storage.")

	p.group([]pxLineItem{c.pbSwitch("pb:warm", "Load Films When Opened", !cfg.NoWarm, func(s *pbSettings, on bool) { s.NoWarm = !on })})
	p.groupFooter("The start of a film loads while you look at its page. Play turns pink when it opens at once.")

	p.groupHeader("Video player")
	state, tap := "Fast (ffmpeg 6, for this processor)", ""
	if !fastFFmpegReady() && !pb.installing {
		tap = "pb:install-ffmpeg"
	}
	switch {
	case pb.installing:
		state = "Installing…"
	case !ffmpegInstalled():
		state = "Not installed yet: tap to install"
	case !fastFFmpegReady():
		state = "Slow (Alpine's): tap to get the fast one"
	}
	p.group([]pxLineItem{{id: tap, label: "Player", value: state}})
	if fastFailed != "" {
		p.groupFooter("The fast player couldn't be set up: " + fastFailed)
	}
	if pbLastProblem != "" {
		p.groupHeader("Last playback problem")
		p.y = pxLines(p.img, p.f.cap, pbLastProblem, pageGutter+30, p.y, p.w-2*pageGutter-60, 7, pxOrange) + 20
	}
	if pb.msg != "" {
		p.note(pb.msg)
	}
	return p.done()
}
