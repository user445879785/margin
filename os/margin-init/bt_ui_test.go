package main

import (
	"bufio"
	"io"
	"strings"
	"testing"
	"time"
)

// The pane's reading of the helper's lines, and its commands back (a fake helper).
func TestBluetoothEvents(t *testing.T) {
	c := testConsole(t)
	btFile = t.TempDir() + "/bt.json"
	pr, pw := io.Pipe()
	got := make(chan string, 16)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := pr.Read(buf)
			if err != nil {
				return
			}
			for _, l := range strings.Split(strings.TrimSpace(string(buf[:n])), "\n") {
				got <- l
			}
		}
	}()
	p := &btProc{in: pw, lines: make(chan string)}
	bt.Lock()
	bt.p, bt.on, bt.devs, bt.pending, bt.conn, bt.held = p, true, nil, "", "", true
	bt.Unlock()
	defer func() { bt.Lock(); bt.p, bt.on, bt.held = nil, false, false; bt.Unlock() }()

	c.btEvent(p, "ready")
	if l := <-got; l != "enable" {
		t.Fatalf("after ready: %q", l)
	}
	c.btEvent(p, "state 1")
	if l := <-got; l != "scan" {
		t.Fatalf("after state 1: %q", l)
	}
	c.btEvent(p, "found 11:22:33:44:55:66 240404 -50 Soundcore K20i")
	c.btEvent(p, "found AA:BB:CC:DD:EE:FF 0 0 -")
	c.btEvent(p, "found 11:22:33:44:55:66 0 0 -") // the same device again keeps its name
	v := btSnapshot()
	if len(v.devs) != 2 || v.devs[0].name != "Soundcore K20i" || v.devs[1].name != "" {
		t.Fatalf("devices: %+v", v.devs)
	}

	drawMu.Lock()
	c.mode, c.setPane = modeSettings, "bluetooth"
	c.btTap("bt:dev:0")
	drawMu.Unlock()
	if l := <-got; l != "stop" {
		t.Fatalf("tap: %q", l)
	}
	if l := <-got; l != "bond 11:22:33:44:55:66" {
		t.Fatalf("tap: %q", l)
	}
	c.btEvent(p, "bond 11:22:33:44:55:66 2")
	if l := <-got; l != "connect 11:22:33:44:55:66" {
		t.Fatalf("after bond: %q", l)
	}
	c.btEvent(p, "a2dp 11:22:33:44:55:66 2")
	if l := <-got; l != "route 11:22:33:44:55:66" {
		t.Fatalf("after connect: %q", l)
	}
	if v := btSnapshot(); v.conn != "11:22:33:44:55:66" || v.pending != "" {
		t.Fatalf("state: %+v", v)
	}
	shot(t, c, "bluetooth")
}

func TestBluetoothAutoConnectKnown(t *testing.T) {
	c := testConsole(t)
	btFile = t.TempDir() + "/bt.json"
	pr, pw := io.Pipe()
	got := make(chan string, 16)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := pr.Read(buf)
			if err != nil {
				return
			}
			for _, l := range strings.Split(strings.TrimSpace(string(buf[:n])), "\n") {
				got <- l
			}
		}
	}()
	p := &btProc{in: pw, lines: make(chan string)}
	bt.Lock()
	bt.p, bt.on, bt.devs, bt.pending, bt.conn, bt.held = p, true, nil, "", "", true
	bt.known = []btDev{{"11:22:33:44:55:66", "Buds"}}
	bt.noauto = nil
	bt.Unlock()
	defer func() {
		bt.Lock()
		bt.p, bt.on, bt.held, bt.known, bt.pending = nil, false, false, nil, ""
		bt.Unlock()
	}()

	c.btEvent(p, "found AA:BB:CC:DD:EE:FF 0 0 Other") // not known: nothing sent
	c.btEvent(p, "found 11:22:33:44:55:66 240404 -50 Buds")
	if l := <-got; l != "stop" {
		t.Fatalf("auto: %q", l)
	}
	if l := <-got; l != "connect 11:22:33:44:55:66" {
		t.Fatalf("auto: %q", l)
	}
	rows, nKnown := btRows(btSnapshot())
	if nKnown != 1 || len(rows) != 2 || rows[0].mac != "11:22:33:44:55:66" {
		t.Fatalf("rows: %+v known %d", rows, nKnown)
	}
}

// Known earbuds are called directly as soon as the chip is on (earbuds out of pairing mode never
// show up in a scan), the player's Sound switch moves the sound, and a disconnect puts it back
// on the speaker.
func TestBluetoothCallsKnownAtOnce(t *testing.T) {
	c := testConsole(t)
	btFile = t.TempDir() + "/bt.json"
	pr, pw := io.Pipe()
	got := make(chan string, 32)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := pr.Read(buf)
			if err != nil {
				return
			}
			for _, l := range strings.Split(strings.TrimSpace(string(buf[:n])), "\n") {
				got <- l
			}
		}
	}()
	p := &btProc{in: pw, lines: make(chan string)}
	bt.Lock()
	bt.p, bt.on, bt.devs, bt.pending, bt.conn, bt.held = p, true, nil, "", "", true
	bt.known = []btDev{{"11:22:33:44:55:66", "Buds"}}
	bt.noauto = nil
	bt.Unlock()
	defer func() {
		bt.Lock()
		bt.p, bt.on, bt.held, bt.known, bt.pending, bt.conn, bt.speaker = nil, false, false, nil, "", "", false
		bt.Unlock()
	}()
	c.btEvent(p, "state 1")
	want := []string{"scan", "stop", "connect 11:22:33:44:55:66"}
	for _, w := range want {
		if l := <-got; l != w {
			t.Fatalf("after the chip came on: %q, want %q", l, w)
		}
	}
	bt.Lock()
	bt.conn, bt.pending = "11:22:33:44:55:66", ""
	bt.Unlock()
	btSetSpeaker(true)
	if l := <-got; l != "unroute 11:22:33:44:55:66" || !btSpeaker() {
		t.Fatalf("speaker: %q", l)
	}
	btSetSpeaker(false)
	if l := <-got; l != "route 11:22:33:44:55:66" {
		t.Fatalf("earbuds: %q", l)
	}
	c.btEvent(p, "a2dp 11:22:33:44:55:66 0")
	if l := <-got; l != "unroute 11:22:33:44:55:66" {
		t.Fatalf("disconnect: %q", l)
	}
	// Forget: its pairing deleted, out of My Devices.
	drawMu.Lock()
	c.btTap("bt:forget:0")
	drawMu.Unlock()
	if l := <-got; l != "unbond 11:22:33:44:55:66" {
		t.Fatalf("forget: %q", l)
	}
	if v := btSnapshot(); len(v.known) != 0 {
		t.Fatalf("still known: %+v", v.known)
	}
}

// Portrait Settings is about 620px wide. The old clip (pw-520) left ~100px, so a name like
// "Amine's AirPods Pro" was cut to a few letters and sat on top of the status and Forget.
func TestBluetoothLongNameFitsRow(t *testing.T) {
	const pw = 1200 - 500 - 80
	name := "Amine's AirPods Pro Max"
	f := apple()
	old := clip(f.body, name, pw-520)
	got := clip(f.body, name, btNameBudget(pw-btForgetW))
	if got == old || len([]rune(got)) < len([]rune(old))+8 {
		t.Fatalf("name %q, old clip %q (budget %d, old %d)", got, old, btNameBudget(pw-btForgetW), pw-520)
	}
}

// After a disconnect, tapping a known device connects it. It does not bond, so it does not
// need pairing mode or Forget.
func TestBluetoothReconnectKnownWithoutBond(t *testing.T) {
	c := testConsole(t)
	btFile = t.TempDir() + "/bt.json"
	pr, pw := io.Pipe()
	got := make(chan string, 16)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := pr.Read(buf)
			if err != nil {
				return
			}
			for _, l := range strings.Split(strings.TrimSpace(string(buf[:n])), "\n") {
				got <- l
			}
		}
	}()
	p := &btProc{in: pw, lines: make(chan string)}
	mac := "11:22:33:44:55:66"
	bt.Lock()
	bt.p, bt.on, bt.ready, bt.held = p, true, true, true
	bt.devs, bt.pending, bt.how = nil, "", ""
	bt.conn = mac
	bt.known = []btDev{{mac, "Amine's AirPods Pro"}}
	bt.noauto = nil
	bt.scanning = false
	bt.Unlock()
	oldPause, oldWait, oldDrop := btDiscoveryPause, btConnectWait, btDropRetry
	btDiscoveryPause, btConnectWait, btDropRetry = 0, time.Hour, time.Hour
	defer func() {
		btDiscoveryPause, btConnectWait, btDropRetry = oldPause, oldWait, oldDrop
		bt.Lock()
		bt.attempt++
		bt.p, bt.on, bt.held, bt.known, bt.pending, bt.conn, bt.noauto, bt.how = nil, false, false, nil, "", "", nil, ""
		bt.Unlock()
	}()

	drawMu.Lock()
	c.mode, c.setPane = modeSettings, "bluetooth"
	c.btTap("bt:dev:0")
	drawMu.Unlock()
	for _, w := range []string{"unroute " + mac, "disconnect " + mac} {
		if l := <-got; l != w {
			t.Fatalf("disconnect: %q, want %q", l, w)
		}
	}
	if v := btSnapshot(); v.conn != "" || !v.noauto[mac] || !strings.Contains(v.msg, "Tap it") {
		t.Fatalf("after disconnect: %+v", v)
	}

	drawMu.Lock()
	c.btTap("bt:dev:0")
	drawMu.Unlock()
	for _, w := range []string{"stop", "connect " + mac} {
		select {
		case l := <-got:
			if l != w {
				t.Fatalf("reconnect: %q, want %q", l, w)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %q", w)
		}
	}
	select {
	case l := <-got:
		if strings.HasPrefix(l, "bond") || strings.HasPrefix(l, "unbond") {
			t.Fatalf("reconnect asked to pair again: %q", l)
		}
	case <-time.After(200 * time.Millisecond):
	}
	if v := btSnapshot(); v.pending != mac || v.how != "connect" || !strings.Contains(v.msg, "Connecting") {
		t.Fatalf("reconnect state: %+v", v)
	}
}

// A connect that never comes up stops saying "Connecting…" and does not tell you to Forget.
// An a2dp "disconnected" while we're still trying (the profile's idle state) must not cancel it.
func TestBluetoothConnectGivesUpClearly(t *testing.T) {
	c := testConsole(t)
	btFile = t.TempDir() + "/bt.json"
	pr, pw := io.Pipe()
	got := make(chan string, 16)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := pr.Read(buf)
			if err != nil {
				return
			}
			for _, l := range strings.Split(strings.TrimSpace(string(buf[:n])), "\n") {
				got <- l
			}
		}
	}()
	p := &btProc{in: pw, lines: make(chan string)}
	mac := "11:22:33:44:55:66"
	bt.Lock()
	bt.p, bt.on, bt.ready, bt.held = p, true, true, true
	bt.devs, bt.pending, bt.conn, bt.how = nil, "", "", ""
	bt.known = []btDev{{mac, "Buds"}}
	bt.noauto = nil
	bt.scanning = false
	bt.Unlock()
	oldPause, oldWait, oldTries := btDiscoveryPause, btConnectWait, btConnectTries
	btDiscoveryPause = 0
	btConnectWait = 30 * time.Millisecond
	btConnectTries = 2
	defer func() {
		btDiscoveryPause, btConnectWait, btConnectTries = oldPause, oldWait, oldTries
		bt.Lock()
		bt.attempt++
		bt.p, bt.on, bt.held, bt.known, bt.pending, bt.conn, bt.how = nil, false, false, nil, "", "", ""
		bt.Unlock()
	}()

	c.btEvent(p, "state 1")
	c.btEvent(p, "a2dp "+mac+" 0")
	if v := btSnapshot(); v.pending != mac {
		t.Fatalf("idle a2dp cancelled the connect: %+v", v)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		v := btSnapshot()
		if v.pending == "" && strings.Contains(v.msg, "no need to forget") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no clear failure: %+v", v)
		}
		time.Sleep(10 * time.Millisecond)
	}
	nConnect := 0
	timeout := time.After(time.Second)
	for {
		select {
		case l := <-got:
			if strings.HasPrefix(l, "connect ") {
				nConnect++
				if nConnect >= 2 {
					return
				}
			}
		case <-timeout:
			if nConnect < 2 {
				t.Fatalf("retried connect %d times, want 2", nConnect)
			}
			return
		}
	}
}

// Absent earbuds are called now and then, ever more rarely, with one try and no scan after:
// Bluetooth takes the antenna from Wi-Fi (2026-12-31).
func TestBluetoothLeavesWifiAlone(t *testing.T) {
	c := testConsole(t)
	pr, pw := io.Pipe()
	got := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			got <- sc.Text()
		}
	}()
	oldWait, oldPause := btConnectWait, btDiscoveryPause
	btConnectWait, btDiscoveryPause = 30*time.Millisecond, 0
	p := &btProc{in: pw, lines: make(chan string)}
	bt.Lock()
	bt.p, bt.on, bt.ready, bt.devs, bt.pending, bt.conn = p, true, true, nil, "", ""
	bt.known, bt.noauto, bt.calls, bt.nextCall = []btDev{{"11:22:33:44:55:66", "Buds"}}, nil, 0, time.Time{}
	bt.Unlock()
	defer func() {
		bt.Lock()
		bt.p, bt.on, bt.ready, bt.known, bt.pending, bt.quiet, bt.calls, bt.nextCall = nil, false, false, nil, "", false, 0, time.Time{}
		bt.Unlock()
		btConnectWait, btDiscoveryPause = oldWait, oldPause
	}()
	now := time.Now()
	calls := 0
	for s := 0; s < 600; s += 20 { // ten minutes of ticks
		bt.Lock()
		before := bt.attempt
		c.btCallKnown(now.Add(time.Duration(s) * time.Second))
		called := bt.attempt != before
		bt.Unlock()
		if called {
			calls++
			time.Sleep(120 * time.Millisecond) // the try ends
			bt.Lock()
			if bt.pending != "" {
				t.Error("a call nobody asked for went on trying")
			}
			bt.Unlock()
		}
	}
	if calls < 3 || calls > 5 {
		t.Errorf("%d calls in ten minutes", calls)
	}
	connects := 0
	for len(got) > 0 {
		switch l := <-got; {
		case l == "scan":
			t.Error("scanned after a call nobody asked for")
		case strings.HasPrefix(l, "connect "):
			connects++
		}
	}
	if connects != calls {
		t.Errorf("%d connects for %d calls", connects, calls)
	}
	bt.Lock()
	bt.atBoot = true
	bt.Unlock()
	c.btEvent(p, "state 1") // at the start: one call, no scan
	time.Sleep(120 * time.Millisecond)
	n := 0
	for len(got) > 0 {
		switch l := <-got; {
		case l == "scan":
			t.Error("scanned at the start")
		case strings.HasPrefix(l, "connect "):
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d calls at the start", n)
	}
	btExpect()
	bt.Lock()
	defer bt.Unlock()
	before := bt.attempt
	if c.btCallKnown(now); bt.attempt == before {
		t.Error("the screen coming on should call at once")
	}
}
