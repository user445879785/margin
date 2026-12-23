package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fakeScan = "-48.00\t1\tHome Net\n-80.00\t1\tHome Net\n-67.00\t0\tCafé\n-85.00\t1\tNeighbour\n-90.00\t0\t\n"

func TestParseScan(t *testing.T) {
	nets := parseScan(fakeScan)
	if len(nets) != 3 || nets[0].ssid != "Home Net" || nets[0].dbm != -48 || !nets[0].lock ||
		nets[1].ssid != "Café" || nets[1].lock || nets[2].ssid != "Neighbour" {
		t.Fatalf("%+v", nets)
	}
}

// Settings > Wi-Fi lists the networks around; an open one joins at a tap; a locked one asks
// for its password, typed on the keyboard, then joins with it; a failure says why.
func TestWifiPaneJoins(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	var calls []string
	joinErr := error(nil)
	old := wifiCmd
	wifiCmd = func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch args[0] {
		case "scan":
			return []byte(fakeScan), nil
		case "connect":
			if joinErr != nil {
				return []byte("joining...\ncouldn't join: wrong password, or the network is out of range (wifi debug)\n"), joinErr
			}
			return []byte("online: 192.168.1.20/24  ssid: " + args[1]), nil
		}
		return nil, nil
	}
	defer func() { wifiCmd = old }()
	wait := func(what string, done func() bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); !done(); {
			if time.Now().After(end) {
				t.Fatalf("timed out: %s (calls %q)", what, calls)
			}
			drawMu.Unlock()
			time.Sleep(10 * time.Millisecond)
			drawMu.Lock()
		}
	}
	c.setMode(modeSettings)
	c.setPane = "wifi"
	c.wifiScan(true)
	wait("the scan", func() bool { return len(c.wifi.nets) == 3 })
	c.showPage()
	shot(t, c, "settings-wifi-list")

	tapButton(t, c, "wifi:net:1") // Café: open
	wait("joining Café", func() bool { return c.wifi.joining == "" && len(calls) >= 2 })
	if calls[1] != "connect Café" {
		t.Fatalf("calls %q", calls)
	}

	tapButton(t, c, "wifi:net:2") // Neighbour: asks for a password
	if c.wifi.join != "Neighbour" || !c.wifi.typing || !c.skb.visible {
		t.Fatalf("no password asked: %+v", c.wifi)
	}
	if text, ok := c.pageTyping(); !ok || text != "" {
		t.Fatalf("typing %q %v", text, ok)
	}
	c.wifiKey([]byte("secret12"))
	if text, _ := c.pageTyping(); text != "•••••••2" {
		t.Fatalf("the type bar shows %q, want the password hidden", text)
	}
	shot(t, c, "settings-wifi-password")
	joinErr = errors.New("exit 1")
	c.wifiKey([]byte("\r"))
	wait("joining Neighbour", func() bool { return c.wifi.joining == "" && len(calls) >= 3 })
	if calls[2] != "connect Neighbour secret12" {
		t.Fatalf("calls %q", calls)
	}
	if !strings.Contains(c.wifi.msg, "wrong password") {
		t.Fatalf("a failed join should say why: %q", c.wifi.msg)
	}
	// Too short: asked again, nothing run.
	tapButton(t, c, "wifi:net:2")
	c.wifiKey([]byte("short\r"))
	if len(calls) != 3 || !strings.Contains(c.wifi.msg, "8 characters") {
		t.Fatalf("a short password: %q, %q", calls, c.wifi.msg)
	}
	tapButton(t, c, "wifi:cancel")
	if c.wifi.join != "" || c.wifi.typing {
		t.Fatal("cancel should close the password card")
	}
}

// The switch turns Wi-Fi off even while it's still connecting (a reconnect that waits long on
// a network with no DHCP/DNS used to make every tap do nothing, 2026-12-11).
func TestWifiSwitchOffWhileConnecting(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	offs := make(chan bool, 4)
	old := wifiCmd
	wifiCmd = func(args ...string) ([]byte, error) {
		if args[0] == "off" {
			offs <- true
		}
		return nil, nil
	}
	defer func() { wifiCmd = old }()
	c.setMode(modeSettings)
	c.setPane = "wifi"
	c.wifiBusy = true // a reconnect still running
	c.showPage()
	tapButton(t, c, "wifi:switch")
	if !c.wifi.stopping {
		t.Fatal("the tap didn't start turning Wi-Fi off")
	}
	shot(t, c, "settings-wifi-turning-off")
	drawMu.Unlock()
	select {
	case <-offs:
	case <-time.After(3 * time.Second):
		drawMu.Lock()
		t.Fatal("wifi off never ran")
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		drawMu.Lock()
		done := !c.wifi.stopping && !c.wifiBusy
		drawMu.Unlock()
		if done {
			break
		}
	}
	drawMu.Lock()
	if c.wifi.stopping || c.wifiBusy {
		t.Fatal("still busy after turning off")
	}
}

// Off stays off and the next tap turns it on again. A link that is down kept its address, so
// the switch jumped back to on and every tap ran "wifi off" (2026-12-23).
func TestWifiSwitchOffThenOn(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	oldRoot := alpineRoot
	alpineRoot = t.TempDir()
	defer func() { alpineRoot = oldRoot }()
	conf := alpineRoot + "/etc/margin/wpa.conf"
	os.MkdirAll(filepath.Dir(conf), 0o755)
	os.WriteFile(conf, []byte("network={\n\tssid=\"Home Net\"\n}\n"), 0o600)
	calls := make(chan string, 20)
	release := []chan error{make(chan error), make(chan error)} // one for each "wifi on"
	ons := make(chan int, 2)
	ons <- 0
	ons <- 1
	old, oldScan := wifiCmd, wifiAutoScan
	wifiAutoScan = true
	wifiCmd = func(args ...string) ([]byte, error) {
		calls <- args[0]
		if args[0] == "on" {
			err := <-release[<-ons]
			return []byte("joining...\nno address from DHCP\n"), err
		}
		return []byte(fakeScan), nil
	}
	defer func() { wifiCmd, wifiAutoScan = old, oldScan }()
	next := func(want string) {
		t.Helper()
		drawMu.Unlock()
		defer drawMu.Lock()
		select {
		case got := <-calls:
			if got != want {
				t.Fatalf("ran wifi %s, want %s", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("wifi %s never ran", want)
		}
	}
	settle := func(done func() bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); !done(); {
			if time.Now().After(end) {
				t.Fatalf("timed out: %+v", c.wifi)
			}
			drawMu.Unlock()
			time.Sleep(10 * time.Millisecond)
			drawMu.Lock()
		}
	}
	c.wifi.scanned = time.Now() // the pane needn't scan as it opens
	c.setMode(modeSettings)
	c.setPane = "wifi"
	c.showPage()

	tapButton(t, c, "wifi:switch")
	next("off")
	settle(func() bool { return !c.wifi.stopping })
	c.wifi.scanned = time.Time{}
	c.showPage() // must not scan: a scan brings the interface up again
	c.wifiScan(true)
	if !c.wifi.off || c.wifi.scanning {
		t.Fatalf("not off: %+v", c.wifi)
	}
	for _, b := range c.page.buttons {
		if strings.HasPrefix(b.id, "wifi:net:") || b.id == "wifi:scan" {
			t.Fatalf("%s offered while Wi-Fi is off", b.id)
		}
	}
	shot(t, c, "settings-wifi-off")

	tapButton(t, c, "wifi:switch")
	next("on")
	if c.wifi.off || !c.wifiBusy {
		t.Fatalf("not turning on: %+v", c.wifi)
	}
	// Off and on again while the first "on" is still waiting: its end changes nothing.
	tapButton(t, c, "wifi:switch")
	next("off")
	settle(func() bool { return !c.wifi.stopping })
	tapButton(t, c, "wifi:switch")
	next("on")
	drawMu.Unlock()
	release[0] <- errors.New("killed")
	time.Sleep(50 * time.Millisecond)
	drawMu.Lock()
	if !c.wifiBusy || c.wifi.msg != "" {
		t.Fatalf("the first on, overtaken, changed the second: %+v", c.wifi)
	}
	drawMu.Unlock()
	release[1] <- errors.New("exit 1")
	drawMu.Lock()
	settle(func() bool { return !c.wifiBusy })
	if c.wifi.off || !strings.Contains(c.wifi.msg, "DHCP") {
		t.Fatalf("a failed on should say why: %+v", c.wifi)
	}
}
