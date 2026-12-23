package main

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// The lists behind the rows of the player's settings (⚙): each row opens its choices, the one in
// use ticked, instead of stepping to the next at every tap (2026-12-23, user: "every tab when
// clicking it should list the available choices, like the Bluetooth device or the speaker").
//
// v.menuPage is the list on show; a row's id is "v:m:pg:<page>" (opens a list) or
// "v:m:pick:<page>:<choice>".

var menuTitles = map[string]string{"": "Settings", "subs": "Subtitle style", "sound": "Sound", "decode": "Decoding",
	"speed": "Speed", "picture": "Picture", "audio": "Audio track", "ss-size": "Text size", "ss-colour": "Colour",
	"ss-bg": "Background", "ss-font": "Font"}

// videoChoiceRows are the rows of list page (nil: page isn't one). Caller holds drawMu.
func (c *console) videoChoiceRows(page string) []videoMenuRow {
	v := c.vid
	rows := []videoMenuRow{{name: "‹ Back", id: "v:m:back"}}
	add := func(key, name, value string, on bool) {
		rows = append(rows, videoMenuRow{name: name, value: value, id: "v:m:pick:" + page + ":" + key, on: on})
	}
	info := func(name, value string) { rows = append(rows, videoMenuRow{name: name, value: value}) }
	list := func(names []string, cur int) {
		for i, n := range names {
			add(strconv.Itoa(i), n, "", i == cur)
		}
	}
	st := subStyleNow()
	switch page {
	case "sound":
		b := btSnapshot()
		buds := b.conn != "" && v.hw != nil && !btSpeaker()
		add("speaker", "Speaker", "", !buds)
		known, n := btRows(b)
		for _, d := range known[:min(n, 6)] {
			note := "Tap to connect"
			switch {
			case d.mac == b.conn && buds:
				note = ""
			case d.mac == b.conn:
				note = "Connected"
			case d.mac == b.pending || d.mac == v.wantBT:
				note = "Connecting…"
			case !b.on:
				note = "Turns Bluetooth on"
			}
			add(d.mac, btLabel(d.name, d.mac), note, d.mac == b.conn && buds)
		}
		if n == 0 {
			info("No Bluetooth devices yet", "")
		}
		info("New ones: Settings › Bluetooth", "")
	case "decode":
		if why := c.chipWhyNot(); why != "" {
			info("Video chip", "Not for this: "+why)
		} else {
			add("chip", "Video chip", "Smoothest", v.hw != nil)
		}
		add("cpu", "Processor", "Up to 480p", v.hw == nil)
	case "speed":
		s := append([]float64(nil), videoSpeeds...)
		sort.Float64s(s)
		for _, x := range s {
			k := strconv.FormatFloat(x, 'g', -1, 64)
			name := k + "×"
			if x == 1 {
				name = "Normal"
			}
			add(k, name, "", x == v.speed)
		}
	case "picture":
		list([]string{"Sharp", "Half size (faster)"}, map[bool]int{true: 1}[v.light])
	case "audio":
		if v.probe != nil {
			for i, a := range v.probe.audios[:min(len(v.probe.audios), 9)] {
				name := "Track " + strconv.Itoa(i+1)
				if a.lang != "" && a.lang != "und" {
					name = langName(a.lang)
				}
				if a.name != "" {
					name += " · " + a.name
				}
				add(strconv.Itoa(i+1), name, strings.ToUpper(a.codec), a.index == v.probe.audio)
			}
		}
	case "ss-size":
		var names []string
		for _, s := range subSizes {
			names = append(names, s.name)
		}
		list(names, st.size)
	case "ss-colour":
		var names []string
		for _, s := range subColours {
			names = append(names, s.name)
		}
		list(names, st.colour)
	case "ss-bg":
		list(subBGs, st.bg)
	case "ss-font":
		list(subFonts, st.font)
	default:
		return nil
	}
	return rows
}

// menuParent is where a list goes back to.
func menuParent(page string) string {
	if strings.HasPrefix(page, "ss-") {
		return "subs"
	}
	return ""
}

// videoChoiceTap handles the lists' rows. Caller holds drawMu.
func (c *console) videoChoiceTap(id string) bool {
	v := c.vid
	if page, ok := strings.CutPrefix(id, "v:m:pg:"); ok {
		v.menuOpen, v.menuPage = true, page
		v.qualityOpen, v.ccOpen = false, false
		c.videoRedraw()
		return true
	}
	rest, ok := strings.CutPrefix(id, "v:m:pick:")
	if !ok {
		return false
	}
	page, key, _ := strings.Cut(rest, ":")
	n, _ := strconv.Atoi(key)
	v.menuPage = menuParent(page)
	switch page {
	case "sound":
		v.menuPage = page // it shows the earbuds connecting
		c.videoPickSound(key)
	case "decode":
		if noHW := key == "cpu"; noHW != (v.hw == nil) {
			hwFails = 0 // asked for: earlier failures don't count
			c.videoReopen(noHW)
			c.toastVideo(map[bool]string{true: "Decoding on the processor…", false: "Decoding on the video chip…"}[noHW])
			return true
		}
	case "speed":
		if s, err := strconv.ParseFloat(key, 64); err == nil {
			c.videoSetSpeed(s)
		}
	case "picture":
		if light := n == 1; light != v.light {
			v.light = light
			c.videoRestart()
		}
	case "audio":
		if p := v.probe; p != nil && n > 0 && n <= len(p.audios) && p.audios[n-1].index != p.audio {
			v.req.audioPick = n
			c.videoReopen(v.req.noHW)
			return true
		}
	case "ss-size", "ss-colour", "ss-bg", "ss-font":
		s := pbSettingsNow()
		switch page {
		case "ss-size":
			s.SubSize = n - 1
		case "ss-colour":
			s.SubColour = n
		case "ss-bg":
			s.SubBG = n
		case "ss-font":
			s.SubFont = n
		}
		s.save()
		c.subStyleChanged()
	}
	if c.vid == v {
		c.videoRedraw()
	}
	return true
}

// chipWhyNot says why the video chip can't be picked for this film ("" = it can). Caller holds
// drawMu.
func (c *console) chipWhyNot() string {
	v := c.vid
	if v.hw != nil {
		return ""
	}
	req, fails := v.req.noHW, hwFails
	v.req.noHW, hwFails = false, 0
	why := c.hwEligibleBase(v)
	v.req.noHW, hwFails = req, fails
	if why == "" && v.probe != nil {
		why = hwPictureOK(v.probe)
	}
	return why
}

// videoReopen opens the film again from where it is, on the chip or the processor. Caller holds
// drawMu.
func (c *console) videoReopen(noHW bool) {
	v := c.vid
	req := v.req
	req.start, req.speed, req.subLang, req.noHW = v.pos, v.speed, v.subLang, noHW
	if req.prepare != nil { // YouTube: the height that suits it is picked again
		req.direct, req.audioURL, req.lower = "", "", nil
	}
	if videoOpenHook != nil {
		videoOpenHook(c, req)
		return
	}
	c.openVideo(req)
}

// videoSetSpeed plays at s. The chip has only the normal speed: others go to the processor, and
// back. Caller holds drawMu.
func (c *console) videoSetSpeed(s float64) {
	v := c.vid
	if s <= 0 || s == v.speed {
		return
	}
	v.speed = s
	if v.req.onSpeed != nil {
		v.req.onSpeed(s)
	}
	if s == 1 && v.hw == nil && !v.req.noHW && v.probe != nil && v.frame != nil && c.chipWhyNot() == "" {
		c.videoReopen(false)
	} else {
		c.videoRestart()
	}
	c.toastVideo(strconv.FormatFloat(s, 'g', -1, 64) + "×")
}

// videoPickSound sends the sound to the speaker or to the earbuds with address key (connecting
// them, and turning Bluetooth on, if need be). Caller holds drawMu.
func (c *console) videoPickSound(key string) {
	v := c.vid
	v.wantBT = ""
	if key == "speaker" {
		btSetSpeaker(true)
		c.toastVideo("Sound: speaker")
		return
	}
	if v.hw == nil {
		if why := c.chipWhyNot(); why != "" { // Android's sound goes to them, Margin's own doesn't
			c.toastVideo("Earbuds need the video chip: " + why)
			return
		}
	}
	btSetSpeaker(false)
	v.wantBT = key
	if btSnapshot().conn != key {
		c.btPick(key)
		c.toastVideo("Connecting to " + btLabel(btKnownName(key), key) + "…")
		return
	}
	c.soundArrived(v)
}

// soundArrived: the earbuds picked are connected: a film on the processor goes to the chip, whose
// sound reaches them. Called by the player's ticker. Caller holds drawMu.
func (c *console) soundArrived(v *videoPlayer) {
	if v.wantBT == "" || v.frame == nil || btSnapshot().conn != v.wantBT {
		return
	}
	name := btLabel(btKnownName(v.wantBT), v.wantBT)
	v.wantBT = ""
	if v.hw == nil {
		hwFails = 0
		c.videoReopen(false)
	}
	c.toastVideo("Sound: " + name)
}

func btKnownName(mac string) string {
	bt.Lock()
	defer bt.Unlock()
	return btNameOf(mac)
}

// btPick connects a known device now, whatever else was connected; Bluetooth is turned on first
// if it's off (it calls the device once it's ready).
func (c *console) btPick(mac string) {
	bt.Lock()
	delete(bt.noauto, mac)
	for i, k := range bt.known {
		if k.mac == mac {
			bt.tryNext = i
		}
	}
	p, on := bt.p, bt.on
	if p != nil && bt.ready && bt.pending != mac {
		if old := bt.conn; old != "" && old != mac {
			if bt.noauto == nil {
				bt.noauto = map[string]bool{}
			}
			bt.noauto[old] = true
			bt.conn = ""
			p.send("unroute " + old)
			p.send("disconnect " + old)
		}
		c.btArm(p, mac, "", "connect")
	}
	bt.Unlock()
	if !on {
		c.btTurnOn()
		go func() { time.Sleep(200 * time.Millisecond); btSave() }()
	}
}
