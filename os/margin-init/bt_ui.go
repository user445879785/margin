package main

import (
	"encoding/json"
	"image"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Settings > Bluetooth (2026-12-05): a switch, the devices that answer, tap one to pair and connect
// it (earbuds: the sound of films played on the video chip goes to them). The work is done by
// marginbt (os/margin-gl/marginbt.c, bt_linux.go), Android's own Bluetooth stack on Android's side.

type btDev struct{ mac, name string }

var bt struct {
	sync.Mutex
	p        *btProc
	on       bool
	ready    bool
	scanning bool
	devs     []btDev
	pending  string // address being paired / connected
	conn     string // address with the sound link up
	held     bool   // we hold Android's media server for the sound
	msg      string
	redraw   bool            // a redraw is already waiting
	known    []btDev         // devices that connected before: they reconnect by themselves
	noauto   map[string]bool // ones the user disconnected: left alone until restart or a tap
	speaker  bool            // the player's Sound switch: the speaker while earbuds are connected
	tryNext  int             // the known device to call next (btTryKnown)
}

// btFile keeps the switch and the known devices across restarts.
var btFile = marginHome + "/bluetooth.json"

type btSaved struct {
	On    bool        `json:"on"`
	Known [][2]string `json:"known"`
}

func btSave() {
	bt.Lock()
	d := btSaved{On: bt.on}
	for _, k := range bt.known {
		d.Known = append(d.Known, [2]string{k.mac, k.name})
	}
	bt.Unlock()
	b, _ := json.Marshal(d)
	if err := os.WriteFile(btFile, b, 0o600); err != nil {
		log.Printf("bt: saving: %v", err)
	}
}

// btAutostart (at boot): put the known devices back and turn Bluetooth on if it was on.
func (c *console) btAutostart() {
	b, err := os.ReadFile(btFile)
	if err != nil {
		return
	}
	var d btSaved
	if json.Unmarshal(b, &d) != nil {
		return
	}
	bt.Lock()
	for _, k := range d.Known {
		bt.known = append(bt.known, btDev{k[0], k[1]})
	}
	bt.Unlock()
	log.Printf("bt: at start: switch %v, %d known devices", d.On, len(d.Known))
	go func() {
		if d.On {
			time.Sleep(20 * time.Second) // let the tablet finish starting
			c.btTurnOn()
		}
		// The earbuds may be switched on later: call the known ones now and then (whenever
		// Bluetooth is on, also if it was turned on after the start).
		for range time.Tick(btRetryEvery) {
			bt.Lock()
			if bt.on && bt.ready && bt.p != nil {
				c.btTryKnown(bt.p)
			}
			bt.Unlock()
		}
	}()
}

var btRetryEvery = 20 * time.Second

// btTryKnown calls the next known device directly (2026-12-05, user: "after restart connect
// automatically"). Earbuds out of their case answer a call from a device they were paired with,
// but don't show up in a scan unless they are in pairing mode, so waiting to find them in a
// scan never connected them. Caller holds bt's lock.
func (c *console) btTryKnown(p *btProc) {
	if bt.conn != "" || bt.pending != "" {
		return
	}
	for range bt.known {
		k := bt.known[bt.tryNext%len(bt.known)]
		bt.tryNext++
		if bt.noauto[k.mac] {
			continue
		}
		mac := k.mac
		bt.pending, bt.msg = mac, "Connecting to "+k.name+"…"
		if bt.scanning {
			p.send("stop")
		}
		p.send("connect " + mac)
		go func() {
			time.Sleep(15 * time.Second)
			bt.Lock()
			if bt.pending == mac && bt.conn == "" {
				bt.pending, bt.msg = "", ""
				if bt.p == p && bt.on && !bt.scanning { // it didn't answer: look for others again
					bt.scanning = true
					p.send("scan")
				}
			}
			bt.Unlock()
			c.btRedrawSoon()
		}()
		return
	}
}

// btForget removes a device: disconnected, its pairing deleted in Android's stack, out of My
// Devices (2026-12-05, user: earbuds wouldn't connect and couldn't be deleted). Tapping it after
// pairs it from scratch.
func btForget(mac string) {
	bt.Lock()
	defer bt.Unlock()
	p := bt.p
	if p != nil {
		if bt.conn == mac {
			p.send("unroute " + mac)
			p.send("disconnect " + mac)
		}
		p.send("unbond " + mac)
	}
	if bt.conn == mac {
		bt.conn = ""
	}
	if bt.pending == mac {
		bt.pending = ""
	}
	var keep []btDev
	for _, k := range bt.known {
		if k.mac != mac {
			keep = append(keep, k)
		}
	}
	bt.known = keep
	delete(bt.noauto, mac)
	bt.msg = "Forgotten. To use it again, put it in pairing mode and tap it under Other Devices."
}

// btSpeaker: the player's Sound switch is on the speaker (earbuds connected but not used).
func btSpeaker() bool {
	bt.Lock()
	defer bt.Unlock()
	return bt.speaker
}

// btSetSpeaker moves Android's sound between the earbuds and the speaker without disconnecting
// them: Android's audio policy is told the earbuds went away (unroute) or came back (route).
func btSetSpeaker(on bool) {
	bt.Lock()
	defer bt.Unlock()
	bt.speaker = on
	if bt.p == nil || bt.conn == "" {
		return
	}
	if on {
		bt.p.send("unroute " + bt.conn)
	} else {
		bt.p.send("route " + bt.conn)
	}
}

func btIsKnown(mac string) bool {
	for _, k := range bt.known {
		if k.mac == mac {
			return true
		}
	}
	return false
}

// btRows: the known devices first, then the others that were found.
func btRows(v btView) (rows []btDev, nKnown int) {
	for _, k := range v.known {
		for _, d := range v.devs {
			if d.mac == k.mac && d.name != "" {
				k.name = d.name
			}
		}
		rows = append(rows, k)
	}
	nKnown = len(rows)
	for _, d := range v.devs {
		known := false
		for _, k := range v.known {
			known = known || k.mac == d.mac
		}
		if !known {
			rows = append(rows, d)
		}
	}
	return rows, nKnown
}

type btView struct {
	on, ready, scanning bool
	devs                []btDev
	pending, conn, msg  string
	known               []btDev
}

func btSnapshot() btView {
	bt.Lock()
	defer bt.Unlock()
	return btView{bt.on, bt.ready, bt.scanning, append([]btDev(nil), bt.devs...), bt.pending, bt.conn, bt.msg, append([]btDev(nil), bt.known...)}
}

// btRedrawSoon redraws Settings > Bluetooth if it's on screen (at most every 250 ms).
func (c *console) btRedrawSoon() {
	bt.Lock()
	if bt.redraw {
		bt.Unlock()
		return
	}
	bt.redraw = true
	bt.Unlock()
	time.AfterFunc(250*time.Millisecond, func() {
		bt.Lock()
		bt.redraw = false
		bt.Unlock()
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.mode == modeSettings && c.setPane == "bluetooth" && c.screenOn && !c.locked {
			c.showPage()
		}
		c.drawBar() // the bar's Bluetooth icon follows the link
		c.s.Flush()
	})
}

// btConnected: earbuds are linked for sound.
func btConnected() bool {
	bt.Lock()
	defer bt.Unlock()
	return bt.conn != ""
}

// btMediaStarted: Android's media server was just (re)started; its audio policy forgets where the
// sound goes, so tell it the earbuds are there again.
func btMediaStarted() {
	bt.Lock()
	p, mac := bt.p, bt.conn
	speaker := bt.speaker
	bt.Unlock()
	if p != nil && mac != "" && !speaker {
		p.send("route " + mac)
		// The media server's audio policy may still be starting (or an older one
		// still answering): say it again a little later.
		for _, d := range []time.Duration{2 * time.Second, 6 * time.Second} {
			time.AfterFunc(d, func() {
				if btConnected() {
					p.send("route " + mac)
				}
			})
		}
	}
}

// btWatchMedia keeps Android's media server running while the earbuds are connected and routes
// the sound to them again whenever a new one starts (it forgets the earbuds when it restarts:
// 2026-12-05, the tablet's logcat showed it dying and coming back with the speaker only).
func btWatchMedia(p *btProc, mac string) {
	var last []int
	for {
		time.Sleep(btWatchEvery)
		bt.Lock()
		still := bt.p == p && bt.conn == mac
		bt.Unlock()
		if !still {
			return
		}
		pids := mediaServerPids()
		if len(pids) == 0 {
			log.Printf("bt: Android's media server is gone: starting it again for the earbuds")
			if _, err := os.Stat(androidSetprop); err == nil {
				exec.Command(androidSetprop, "ctl.start", "media").Run()
			}
			last = nil
			continue
		}
		if last != nil && !sameInts(pids, last) && !btSpeaker() {
			log.Printf("bt: Android's media server restarted (%v): routing the sound to the earbuds again", pids)
			time.Sleep(time.Second) // its services register
			p.send("route " + mac)
		}
		last = pids
	}
}

var btWatchEvery = 3 * time.Second

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// btTurnOn starts the helper and the chip. Called from a tap (drawMu held): all slow work is in
// the goroutine.
func (c *console) btTurnOn() {
	bt.Lock()
	bt.on, bt.msg, bt.devs, bt.ready = true, "Turning on…", nil, false
	bt.Unlock()
	go func() {
		p, err := btStart()
		if err != nil {
			log.Printf("bt: %v", err)
			bt.Lock()
			bt.on, bt.msg = false, "Bluetooth couldn't start: "+err.Error()
			bt.Unlock()
			c.btRedrawSoon()
			return
		}
		bt.Lock()
		bt.p = p
		bt.Unlock()
		for line := range p.lines {
			c.btEvent(p, line)
			c.btRedrawSoon()
		}
		// the helper ended
		bt.Lock()
		held := bt.held
		if bt.p == p {
			bt.p, bt.on, bt.ready, bt.scanning, bt.conn, bt.pending, bt.held = nil, false, false, false, "", "", false
			if bt.msg == "" || bt.msg == "Turning on…" {
				bt.msg = "Bluetooth stopped."
			}
		}
		bt.Unlock()
		if held {
			hwMediaDone()
			hwMediaIdle()
		}
		c.btRedrawSoon()
	}()
}

// btTurnOff switches the chip off and ends the helper (in the background).
func (c *console) btTurnOff() {
	bt.Lock()
	p, conn := bt.p, bt.conn
	bt.on, bt.ready, bt.scanning, bt.pending, bt.msg = false, false, false, "", ""
	bt.Unlock()
	if p == nil {
		return
	}
	go func() {
		if conn != "" {
			p.send("unroute " + conn) // the sound back on the speaker
			time.Sleep(500 * time.Millisecond)
		}
		p.send("stop")
		p.send("disable")
		time.Sleep(time.Second)
		p.stop()
	}()
}

// btEvent handles one line from the helper.
func (c *console) btEvent(p *btProc, line string) {
	log.Printf("bt: %s", line)
	f := strings.Fields(line)
	if len(f) == 0 {
		return
	}
	bt.Lock()
	defer bt.Unlock()
	switch f[0] {
	case "error":
		bt.on, bt.msg = false, "Bluetooth: "+strings.TrimPrefix(line, "error ")
	case "ready":
		p.send("enable")
	case "state":
		if len(f) > 1 && f[1] == "1" {
			bt.ready, bt.scanning, bt.msg = true, true, ""
			p.send("scan")
			c.btTryKnown(p) // known earbuds: call them at once
		} else {
			bt.ready = false
		}
	case "disc":
		bt.scanning = len(f) > 1 && f[1] == "1"
	case "found":
		if len(f) < 5 {
			return
		}
		mac, name := f[1], strings.Join(f[4:], " ")
		if name == "-" {
			name = ""
		}
		seen := false
		for i := range bt.devs {
			if bt.devs[i].mac == mac {
				if name != "" {
					bt.devs[i].name = name
				}
				seen = true
			}
		}
		if !seen {
			bt.devs = append(bt.devs, btDev{mac, name})
		}
		if btIsKnown(mac) && bt.conn == "" && bt.pending == "" && !bt.noauto[mac] {
			bt.pending, bt.msg = mac, "Connecting to "+name+"…"
			p.send("stop")
			p.send("connect " + mac)
			go func() {
				time.Sleep(25 * time.Second)
				bt.Lock()
				if bt.pending == mac && bt.conn == "" {
					bt.pending, bt.msg = "", ""
				}
				bt.Unlock()
				c.btRedrawSoon()
			}()
		}
	case "bond":
		if len(f) < 3 || f[1] != bt.pending {
			return
		}
		switch f[2] {
		case "2":
			bt.msg = "Paired. Connecting the sound…"
			p.send("connect " + f[1])
		case "0":
			bt.pending, bt.msg = "", "Pairing didn't work. Put the device in pairing mode and tap it again."
		}
	case "a2dp":
		if len(f) < 3 {
			return
		}
		switch f[2] {
		case "2":
			bt.conn, bt.pending, bt.msg, bt.speaker = f[1], "", "Connected. Sound of films on the video chip goes to it.", false
			if !btIsKnown(f[1]) {
				name := ""
				for _, d := range bt.devs {
					if d.mac == f[1] {
						name = d.name
					}
				}
				bt.known = append(bt.known, btDev{f[1], name})
				go btSave()
			}
			if !bt.held {
				bt.held = true
				mac := f[1]
				go func() { // Android's media server must be up for the audio policy to know the device
					if err := hwMediaAcquire(); err != nil {
						log.Printf("bt: media server: %v", err)
					}
					p.send("route " + mac)
					btWatchMedia(p, mac)
				}()
			} else {
				p.send("route " + f[1])
			}
		case "0":
			if bt.conn == f[1] {
				p.send("unroute " + f[1]) // the sound back on the speaker
			}
			if bt.conn == f[1] || bt.pending == f[1] {
				bt.conn, bt.pending, bt.msg = "", "", "Disconnected."
			}
		}
	}
}

// btTap handles the pane's buttons. Caller holds drawMu.
func (c *console) btTap(id string) bool {
	if !strings.HasPrefix(id, "bt:") {
		return false
	}
	v := btSnapshot()
	switch {
	case id == "bt:switch":
		if v.on {
			c.btTurnOff()
		} else {
			c.btTurnOn()
		}
		go func() { time.Sleep(200 * time.Millisecond); btSave() }()
	case id == "bt:scan":
		bt.Lock()
		p := bt.p
		if bt.ready && !bt.scanning && p != nil {
			bt.scanning, bt.devs = true, nil
			p.send("scan")
		}
		bt.Unlock()
	case strings.HasPrefix(id, "bt:forget:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "bt:forget:"))
		rows, nKnown := btRows(v)
		if i < 0 || i >= nKnown {
			break
		}
		btForget(rows[i].mac)
		go btSave()
	case strings.HasPrefix(id, "bt:dev:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "bt:dev:"))
		rows, _ := btRows(v)
		if i < 0 || i >= len(rows) || v.pending != "" {
			break
		}
		mac := rows[i].mac
		bt.Lock()
		p := bt.p
		if p == nil {
			bt.Unlock()
			break
		}
		if bt.noauto == nil {
			bt.noauto = map[string]bool{}
		}
		if bt.conn == mac {
			bt.noauto[mac] = true
			bt.msg = "Disconnecting…"
			p.send("disconnect " + mac)
			bt.Unlock()
			break
		}
		delete(bt.noauto, mac)
		bt.pending, bt.msg = mac, "Pairing… (the device must be in pairing mode)"
		p.send("stop")
		p.send("bond " + mac)
		bt.Unlock()
		go func() { // already paired earlier: no bond event comes, so connect after a moment
			time.Sleep(10 * time.Second)
			bt.Lock()
			if bt.pending == mac && bt.conn == "" && bt.p == p {
				p.send("connect " + mac)
			}
			bt.Unlock()
			time.Sleep(20 * time.Second)
			bt.Lock()
			if bt.pending == mac && bt.conn == "" {
				bt.pending, bt.msg = "", "It didn't connect. Put the device in pairing mode and tap it again."
			}
			bt.Unlock()
			c.btRedrawSoon()
		}()
	default:
		return false
	}
	c.showPage()
	return true
}

// btPane draws Settings > Bluetooth. Returns the y under it.
func (c *console) btPane(p *page, x, y, pw int) int {
	f := apple()
	img := p.img
	v := btSnapshot()
	const rh = 88
	btn := func(id string, r image.Rectangle) { p.buttons = append(p.buttons, button{id, r}) }
	footer := func(s string) {
		y = drawParagraphs(img, f.caption, s, x+30, y+14, pw-60, 34, y+200, apSecondary) + 30
	}
	rows := groupRows(img, x, y, pw, 1, rh)
	apText(img, f.body, rows[0].Min.X+30, rows[0].Min.Y+56, apLabel, "Bluetooth")
	iosSwitch(img, rows[0].Max.X-24, (rows[0].Min.Y+rows[0].Max.Y)/2, v.on, apDark)
	btn("bt:switch", rows[0])
	y += rh + 20
	if !v.on {
		if v.msg != "" {
			footer(v.msg)
		}
		footer("Turn it on, put your earbuds in pairing mode and tap them in the list.")
		return y
	}
	rowsAll, nKnown := btRows(v)
	row := func(i int, r image.Rectangle, near bool) {
		d := rowsAll[i]
		name := d.name
		if name == "" {
			name = d.mac
		}
		state := ""
		switch {
		case d.mac == v.conn:
			state = "Connected"
		case d.mac == v.pending:
			state = "Connecting…"
		case i < nKnown && near:
			state = "Nearby"
		case i < nKnown:
			state = "Not in range"
		}
		if i < nKnown { // a known device can be forgotten (then paired again from scratch)
			fr := image.Rect(r.Max.X-170, r.Min.Y, r.Max.X, r.Max.Y)
			apTextRight(img, f.body, fr.Max.X-30, r.Min.Y+56, apRed, "Forget")
			btn("bt:forget:"+strconv.Itoa(i), fr)
			r.Max.X = fr.Min.X
		}
		apText(img, f.body, r.Min.X+30, r.Min.Y+56, apLabel, clip(f.body, name, pw-520))
		apTextRight(img, f.body, r.Max.X-20, r.Min.Y+56, apSecondary, state)
		btn("bt:dev:"+strconv.Itoa(i), r)
	}
	inList := func(mac string) bool {
		for _, d := range v.devs {
			if d.mac == mac {
				return true
			}
		}
		return false
	}
	if nKnown > 0 {
		apText(img, f.caption, x+30, y+40, apSecondary, "MY DEVICES")
		y += 56
		rows = groupRows(img, x, y, pw, nKnown, rh)
		for i := 0; i < nKnown; i++ {
			row(i, rows[i], inList(rowsAll[i].mac))
		}
		y += nKnown*rh + 20
	}
	head := "DEVICES"
	if nKnown > 0 {
		head = "OTHER DEVICES"
	}
	apText(img, f.caption, x+30, y+40, apSecondary, head)
	label := "Scan Again"
	if v.scanning || !v.ready {
		label = "Searching…"
	}
	apTextRight(img, f.caption, x+pw-30, y+40, apBlue, label)
	btn("bt:scan", image.Rect(x+pw-300, y, x+pw, y+60))
	y += 56
	if len(rowsAll) == nKnown {
		rows = groupRows(img, x, y, pw, 1, rh)
		text := "No other devices found"
		if v.scanning || !v.ready {
			text = "Looking for devices…"
		}
		apText(img, f.body, rows[0].Min.X+30, rows[0].Min.Y+56, apSecondary, text)
		y += rh
	} else {
		n := min(len(rowsAll)-nKnown, 12)
		rows = groupRows(img, x, y, pw, n, rh)
		for i := 0; i < n; i++ {
			row(nKnown+i, rows[i], true)
		}
		y += n * rh
	}
	if v.msg != "" {
		footer(v.msg)
	}
	footer("Put earbuds in pairing mode (case open, button held until the light flashes) and tap them. This uses Android's own Bluetooth: films played on the video chip send their sound to the earbuds; Margin's own sound player does not.")
	return y
}
