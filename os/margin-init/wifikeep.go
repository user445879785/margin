package main

import (
	"fmt"
	"log"
	"os"
	"strings"
	"time"
)

// The Wi-Fi keeper (2026-12-31, the user: "fix all this wifi issue once for all"). The bar's Wi-Fi
// sign only means joined with an address; that evening the tablet had both and nothing came
// through, and only a restart helped. The keeper asks the router itself every 30 s while the
// screen is on, starts the chip again when it stops answering, and writes what it saw to init.log
// ("wifi link: ..."), so the next bad spell leaves its signal, speed and battery behind.

const wifiKeepEvery = 30 * time.Second

// wifiKeep decides when the link needs starting again.
type wifiKeep struct {
	dead   int       // checks in a row the router answered nothing
	fixes  int       // repairs since it last answered
	next   time.Time // no repair before this
	logged time.Time
}

// wifiFixAfter: how long to leave the link alone after each repair; the last one repeats.
var wifiFixAfter = []time.Duration{time.Minute, 3 * time.Minute, 10 * time.Minute}

// see takes one check (answers got of sent) and says whether to start the chip again: three
// dead checks in a row, and ever more rarely if that doesn't help (the router may be off).
func (k *wifiKeep) see(now time.Time, got, sent int) bool {
	if got > 0 || sent == 0 {
		k.dead, k.fixes = 0, 0
		return false
	}
	k.dead++
	if k.dead < 3 || now.Before(k.next) {
		return false
	}
	k.next = now.Add(wifiFixAfter[min(k.fixes, len(wifiFixAfter)-1)])
	k.fixes++
	k.dead = 0
	return true
}

// parseWifiCheck reads the last line of `wifi check`: "check GOT SENT STATE SIGNAL RATE".
func parseWifiCheck(out string) (got, sent int, rest string, ok bool) {
	l := wifiLastLine([]byte(out))
	if _, err := fmt.Sscanf(l, "check %d %d", &got, &sent); err != nil {
		return 0, 0, "", false
	}
	if f := strings.Fields(l); len(f) > 3 {
		rest = strings.Join(f[3:], " ")
	}
	return got, sent, rest, true
}

// wifiKeeper runs the checks. It doesn't return.
func (c *console) wifiKeeper() {
	var k wifiKeep
	for range time.Tick(wifiKeepEvery) {
		c.wifiKeepOnce(&k, time.Now())
	}
}

// wifiIdle says whether Wi-Fi is meant to be on and nothing else is at work on it. Caller holds
// drawMu.
func (c *console) wifiIdle() bool {
	w := &c.wifi
	return c.screenOn && !w.off && !w.stopping && !w.scanning && w.joining == "" && !c.wifiBusy
}

func (c *console) wifiKeepOnce(k *wifiKeep, now time.Time) {
	drawMu.Lock()
	idle, turn := c.wifiIdle(), c.wifi.turn
	drawMu.Unlock()
	if !idle {
		k.dead = 0
		return
	}
	out, err := wifiCmd("check")
	got, sent, rest, ok := parseWifiCheck(string(out))
	if err != nil || !ok {
		return // off from the Terminal, no saved network, or never joined
	}
	if got < sent || now.Sub(k.logged) > 10*time.Minute {
		k.logged = now
		volt, _ := os.ReadFile("/sys/class/power_supply/cw2015_battery/voltage_now")
		log.Printf("wifi link: router answered %d of %d, %s, battery %s uV", got, sent, rest, strings.TrimSpace(string(volt)))
	}
	if !k.see(now, got, sent) {
		return
	}
	drawMu.Lock()
	if !c.wifiIdle() || c.wifi.turn != turn {
		drawMu.Unlock()
		return // the user changed something meanwhile
	}
	c.wifiBusy = true
	c.wifi.turn++
	turn = c.wifi.turn
	drawMu.Unlock()
	out, err = wifiCmd("repair")
	log.Printf("wifi link: dead, chip started again: %v: %s", err, wifiLastLine(out))
	drawMu.Lock()
	defer drawMu.Unlock()
	if c.wifi.turn != turn {
		return
	}
	c.wifiBusy = false
	c.drawBar()
	c.wifiRedraw()
}

// wifiRxBytes is what wlan0 has received so far.
func wifiRxBytes() (int64, bool) {
	b, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, false
	}
	return parseRx(string(b), "wlan0")
}

func parseRx(dev, ifc string) (int64, bool) {
	for _, l := range strings.Split(dev, "\n") {
		name, rest, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok || name != ifc {
			continue
		}
		var n int64
		_, err := fmt.Sscan(rest, &n)
		return n, err == nil
	}
	return 0, false
}
