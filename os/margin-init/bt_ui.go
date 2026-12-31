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
	how      string          // "connect" or "bond" while pending is set
	attempt  int             // bumped to cancel an in-flight connect or pair
	tries    int             // connect/bond commands sent for this attempt
	quiet    bool            // this attempt is a now-and-then call nobody asked for: one try, no scan after
	atBoot   bool            // turned on by the start, not by the user: no scan, one quiet call
	calls    int             // now-and-then calls since the last reason to expect the device (btCallAfter)
	nextCall time.Time       // the next one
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
			bt.Lock()
			bt.atBoot = true
			bt.Unlock()
			c.btTurnOn()
		}
		// The earbuds may be switched on later: call the known ones now and then (whenever
		// Bluetooth is on, also if it was turned on after the start).
		for range time.Tick(btRetryEvery) {
			bt.Lock()
			c.btCallKnown(time.Now())
			bt.Unlock()
		}
	}()
}

var btRetryEvery = 20 * time.Second

// btCallAfter: how long to wait before each now-and-then call; the last one repeats. Bluetooth and
// Wi-Fi share one chip and antenna: calling absent earbuds every 8 s with a scan in between, for
// ever, lost 25-80 % of the Wi-Fi's packets and kept it from joining (2026-12-31, measured on the
// tablet; with Bluetooth off none were lost).
var btCallAfter = []time.Duration{time.Minute, 2 * time.Minute, 3 * time.Minute}

// btCallKnown calls a known device if it's time to. Caller holds bt's lock.
func (c *console) btCallKnown(now time.Time) {
	if !bt.on || !bt.ready || bt.p == nil || bt.conn != "" || bt.pending != "" || now.Before(bt.nextCall) {
		return
	}
	if !c.btTryKnown(bt.p) {
		return
	}
	bt.quiet = true
	bt.nextCall = now.Add(btCallAfter[min(bt.calls, len(btCallAfter)-1)])
	bt.calls++
}

// btExpect: a good moment to find the earbuds (the screen came on): call at the next tick, then
// ever more rarely again.
func btExpect() {
	bt.Lock()
	bt.calls, bt.nextCall = 0, time.Time{}
	bt.Unlock()
}

// A link is a few short tries with a status, not one long "Connecting…" (it used to sit there
// 25–30s, then often demand pairing mode). Known devices are connected, not bonded again:
// bonding one that is already paired fails unless it is in pairing mode, which is why a
// reconnect kept needing Forget.
var (
	btConnectWait    = 8 * time.Second
	btPairWait       = 12 * time.Second
	btDiscoveryPause = 450 * time.Millisecond // cancel-discovery must finish before a page
	btDropRetry      = 3 * time.Second
	btConnectTries   = 3
)

// btForgetW is the Forget column. The name gets the rest of the row; the status sits under the
// name, so it does not take width from it. On the portrait screen the pane is ~620px, and
// clipping to pw-520 left about 100px ("Sound…").
const btForgetW = 170

func btNameBudget(textW int) int {
	w := textW - 48
	if w < 80 {
		w = 80
	}
	return w
}

// btTryKnown calls the next known device directly (earbuds out of their case answer a call from
// a device they were paired with, but don't show up in a scan unless they are in pairing mode).
// Caller holds bt's lock.
func (c *console) btTryKnown(p *btProc) bool {
	if bt.conn != "" || bt.pending != "" || len(bt.known) == 0 {
		return false
	}
	for range bt.known {
		k := bt.known[bt.tryNext%len(bt.known)]
		bt.tryNext++
		if bt.noauto[k.mac] {
			continue
		}
		c.btArm(p, k.mac, k.name, "connect")
		return true
	}
	return false
}

func btLabel(name, mac string) string {
	if name != "" {
		return name
	}
	return mac
}

// btNameOf is the best name we have. Caller holds bt's lock.
func btNameOf(mac string) string {
	for _, d := range bt.devs {
		if d.mac == mac && d.name != "" {
			return d.name
		}
	}
	for _, k := range bt.known {
		if k.mac == mac && k.name != "" {
			return k.name
		}
	}
	return ""
}

// btArm starts a connect (known device, or a bond that just finished) or a pair (a new device).
// Caller holds bt's lock. Discovery is stopped first: paging while a scan is up is how a
// reconnect dies and then only works from pairing mode.
func (c *console) btArm(p *btProc, mac, name, how string) {
	if name == "" {
		name = btNameOf(mac)
	}
	bt.attempt++
	id := bt.attempt
	bt.tries, bt.quiet = 0, false
	bt.pending = mac
	bt.how = how
	label := btLabel(name, mac)
	if how == "bond" {
		bt.msg = "Pairing " + label + "… the light should be flashing."
	} else {
		bt.msg = "Connecting to " + label + "…"
	}
	p.send("stop")
	bt.scanning = false
	go c.btIssue(p, mac, how, id, true)
	go c.btWatch(p, mac, name, how, id)
}

func (c *console) btIssue(p *btProc, mac, how string, id int, pause bool) {
	if pause && btDiscoveryPause > 0 {
		time.Sleep(btDiscoveryPause)
	}
	bt.Lock()
	defer bt.Unlock()
	if bt.p != p || bt.pending != mac || bt.attempt != id || bt.conn != "" {
		return
	}
	bt.tries++
	p.send(how + " " + mac)
}

// btWatch retries a connect that didn't come up, then says so. It does not turn a failed
// reconnect into "put it in pairing mode" — Forget stays optional.
func (c *console) btWatch(p *btProc, mac, name, how string, id int) {
	wait := btConnectWait
	if how == "bond" {
		wait = btPairWait
	}
	time.Sleep(wait)
	bt.Lock()
	if bt.p != p || bt.pending != mac || bt.attempt != id || bt.conn != "" {
		bt.Unlock()
		return
	}
	label := btLabel(name, mac)
	if how == "bond" {
		// No bond event: it may already be paired. A connect does not wipe that.
		bt.how = "connect"
		bt.tries = 0
		bt.msg = "No pairing answer from " + label + ". Trying to connect…"
		bt.Unlock()
		c.btRedrawSoon()
		go c.btIssue(p, mac, "connect", id, false)
		go c.btWatch(p, mac, name, "connect", id)
		return
	}
	if bt.tries < btConnectTries && !bt.quiet {
		n := bt.tries + 1
		bt.msg = "Still connecting to " + label + "… (" + strconv.Itoa(n) + " of " + strconv.Itoa(btConnectTries) + ")"
		bt.Unlock()
		c.btRedrawSoon()
		go c.btIssue(p, mac, "connect", id, false)
		go c.btWatch(p, mac, name, "connect", id)
		return
	}
	bt.pending, bt.how = "", ""
	if btIsKnown(mac) {
		bt.msg = "Couldn't reach " + label + ". Tap it to try again — no need to forget it. Bring it closer or take it out of the case."
	} else {
		bt.msg = "Couldn't pair " + label + ". Put it in pairing mode (light flashing) and tap it again."
	}
	if bt.on && bt.ready && bt.p == p && !bt.quiet {
		bt.scanning = true
		p.send("scan")
	}
	bt.Unlock()
	c.btRedrawSoon()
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
	bt.attempt++
	bt.how = ""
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
	how                 string
	noauto              map[string]bool
}

func btSnapshot() btView {
	bt.Lock()
	defer bt.Unlock()
	na := make(map[string]bool, len(bt.noauto))
	for mac, on := range bt.noauto {
		if on {
			na[mac] = true
		}
	}
	return btView{bt.on, bt.ready, bt.scanning, append([]btDev(nil), bt.devs...), bt.pending, bt.conn, bt.msg, append([]btDev(nil), bt.known...), bt.how, na}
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
			bt.attempt++
			bt.how = ""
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
	bt.on, bt.ready, bt.scanning, bt.pending, bt.how, bt.msg = false, false, false, "", "", ""
	bt.attempt++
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
			boot := bt.atBoot
			bt.ready, bt.scanning, bt.msg, bt.atBoot = true, !boot, "", false
			if !boot {
				p.send("scan")
			}
			c.btTryKnown(p) // known earbuds: call them at once
			bt.quiet = boot // the scan and three tries took Wi-Fi's first minute
			bt.calls, bt.nextCall = 0, time.Now().Add(btCallAfter[0])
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
			c.btArm(p, mac, name, "connect")
		}
	case "bond":
		if len(f) < 3 || f[1] != bt.pending {
			return
		}
		switch f[2] {
		case "1":
			if bt.how == "bond" {
				bt.msg = "Pairing " + btLabel(btNameOf(f[1]), f[1]) + "…"
			}
		case "2":
			if bt.how == "connect" {
				return // already paired; a bond echo must not restart the connect
			}
			bt.msg = "Paired. Connecting the sound…"
			bt.how = "connect"
			bt.tries = 0
			bt.attempt++
			id := bt.attempt
			go c.btIssue(p, f[1], "connect", id, false)
			go c.btWatch(p, f[1], btNameOf(f[1]), "connect", id)
		case "0":
			if bt.how == "bond" {
				bt.attempt++
				bt.pending, bt.how = "", ""
				bt.msg = "Pairing didn't work. Put the device in pairing mode and tap it again."
			}
		}
	case "a2dp":
		if len(f) < 3 {
			return
		}
		switch f[2] {
		case "1":
			if f[1] == bt.pending {
				bt.msg = "Connecting to " + btLabel(btNameOf(f[1]), f[1]) + "…"
			}
		case "2":
			bt.conn, bt.pending, bt.how, bt.msg, bt.speaker = f[1], "", "", "Connected. Sound of films on the video chip goes to it.", false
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
			// Disconnected is also the state a connect starts from. Clearing pending here
			// used to abort a reconnect that was still in progress (and the next tap bonded,
			// which needs pairing mode).
			if bt.conn == f[1] {
				mac := f[1]
				p.send("unroute " + mac)
				bt.conn = ""
				if bt.pending != mac {
					name := btNameOf(mac)
					if bt.noauto[mac] {
						bt.msg = "Disconnected."
					} else {
						bt.msg = "Disconnected. Trying again shortly…"
						go func() {
							time.Sleep(btDropRetry)
							bt.Lock()
							armed := false
							if bt.p == p && bt.on && bt.conn == "" && bt.pending == "" && !bt.noauto[mac] {
								c.btArm(p, mac, name, "connect")
								armed = true
							}
							bt.Unlock()
							if armed {
								c.btRedrawSoon()
							}
						}()
					}
				}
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
		if i < 0 || i >= len(rows) {
			break
		}
		mac := rows[i].mac
		name := rows[i].name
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
			// Leave it paired. The next tap connects; Forget is the only full unpair.
			bt.noauto[mac] = true
			bt.attempt++
			bt.pending, bt.how, bt.conn = "", "", ""
			bt.msg = "Disconnected. Tap it to connect again."
			p.send("unroute " + mac)
			p.send("disconnect " + mac)
			bt.Unlock()
			break
		}
		delete(bt.noauto, mac)
		how := "bond"
		if btIsKnown(mac) {
			how = "connect"
		}
		c.btArm(p, mac, name, how)
		bt.Unlock()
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
		case d.mac == v.pending && v.how == "bond":
			state = "Pairing…"
		case d.mac == v.pending:
			state = "Connecting…"
		case i < nKnown && v.noauto[d.mac]:
			state = "Tap to connect"
		case i < nKnown && near:
			state = "Nearby"
		case i < nKnown:
			state = "Not in range"
		}
		if i < nKnown { // a known device can be forgotten (then paired again from scratch)
			fr := image.Rect(r.Max.X-btForgetW, r.Min.Y, r.Max.X, r.Max.Y)
			apTextRight(img, f.body, fr.Max.X-30, r.Min.Y+56, apRed, "Forget")
			btn("bt:forget:"+strconv.Itoa(i), fr)
			r.Max.X = fr.Min.X
		}
		nameY := r.Min.Y + 56
		if state != "" {
			nameY = r.Min.Y + 40
			col := apSecondary
			if state == "Connecting…" || state == "Pairing…" {
				col = apBlue
			}
			apText(img, f.caption, r.Min.X+30, r.Min.Y+74, col, state)
		}
		apText(img, f.body, r.Min.X+30, nameY, apLabel, clip(f.body, name, btNameBudget(r.Dx())))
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
