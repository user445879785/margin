package main

import (
	"bufio"
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Bluetooth (2026-12-05, user: connect the Soundcore K20i earbuds). The kernel has no Bluetooth
// stack, but Android's own is on the tablet (bluetooth.default.so + audio.a2dp.default.so), so
// marginbt (os/margin-gl/marginbt.c) drives it from Android's side, as marginplay drives the
// media player. A first test, run from the Clipboard:
//
//   margin-init bt scan [seconds]               power the chip, list devices that answer
//   margin-init bt connect <name part|address>  pair + connect the earbuds, route sound to them,
//                                               then play the test film through Android's player
//
// The earbuds must be in pairing mode (case open, button held until the light flashes).

//go:embed marginbt.bin
var marginbtBin []byte

func runBT(args []string) int {
	if len(args) < 1 || (args[0] != "scan" && args[0] != "connect") || (args[0] == "connect" && len(args) < 2) {
		fmt.Fprintln(os.Stderr, "usage: margin-init bt scan [seconds] | bt connect <name part|address> [seconds]")
		return 2
	}
	p, err := btStart()
	if err != nil {
		fmt.Println("bt:", err)
		return 1
	}
	root, env := hwplayRoot(), androidEnv()
	lines, send := p.lines, p.send
	defer func() {
		p.stop()
		fmt.Println("bt: helper ended")
	}()

	secs := 20
	want := ""
	if args[0] == "connect" {
		want, secs = strings.ToLower(args[1]), 90
	}
	if i := len(args) - 1; i >= 1 && (args[0] == "scan" || i >= 2) {
		if n, err := strconv.Atoi(args[i]); err == nil {
			secs = n
		}
	}

	// next reads one helper line (printed as it comes), "" on timeout, false if it ended.
	next := func(d time.Duration) (string, bool) {
		select {
		case l, ok := <-lines:
			if ok {
				fmt.Println("  " + l)
			}
			return l, ok
		case <-time.After(d):
			return "", true
		}
	}
	// 1. the helper is up
	for {
		l, ok := next(20 * time.Second)
		if !ok || strings.HasPrefix(l, "error") {
			fmt.Println("bt: the helper stopped before it was ready")
			return 1
		}
		if l == "ready" {
			break
		}
		if l == "" {
			fmt.Println("bt: the helper didn't get ready in 20 s")
			return 1
		}
	}
	// 2. the chip on (the stack loads the firmware: this is where it can fail)
	send("enable")
	for on := false; !on; {
		l, ok := next(40 * time.Second)
		if !ok || l == "" {
			fmt.Println("bt: the chip didn't come on in 40 s")
			return 1
		}
		on = l == "state 1"
	}
	// 3. look around, and for connect: pair, connect, route, play
	send("scan")
	deadline := time.Now().Add(time.Duration(secs) * time.Second)
	var mac, state string
	var paired, a2dp, routed bool
	for time.Now().Before(deadline) {
		l, ok := next(time.Second)
		if !ok {
			fmt.Println("bt: the helper stopped")
			return 1
		}
		f := strings.Fields(l)
		switch {
		case len(f) >= 2 && f[0] == "found" && want != "" && mac == "":
			if strings.Contains(strings.ToLower(l), want) {
				mac = f[1]
				fmt.Println("bt: found it:", mac, "- pairing")
				send("stop")
				time.Sleep(time.Second)
				send("bond " + mac)
			}
		case len(f) == 3 && f[0] == "bond" && f[1] == mac && f[2] == "2" && !paired:
			paired = true
			fmt.Println("bt: paired - connecting sound")
			send("connect " + mac)
		case len(f) == 3 && f[0] == "bond" && f[1] == mac && f[2] == "0" && state == "bonding":
			fmt.Println("bt: pairing failed (is it in pairing mode?)")
			return 1
		case len(f) == 3 && f[0] == "a2dp" && f[1] == mac && f[2] == "2" && !a2dp:
			a2dp = true
			fmt.Println("bt: sound link up - routing Android's sound to it")
			routed = btRouteAndPlay(env, root, send, mac)
			deadline = time.Now() // done
		}
		if len(f) == 3 && f[0] == "bond" {
			state = map[string]string{"1": "bonding", "2": "bonded", "0": "none"}[f[2]]
		}
	}
	if want != "" {
		switch {
		case mac == "":
			fmt.Println("bt: no device with that name answered. Put it in pairing mode and try again.")
		case !paired:
			fmt.Println("bt: found but not paired in time")
		case !a2dp:
			fmt.Println("bt: paired, but the sound link never came up")
		case !routed:
			fmt.Println("bt: connected, but the sound test could not run")
		}
	}
	send("stop")
	send("disable")
	time.Sleep(2 * time.Second)
	return 0
}

// btRouteAndPlay tells Android's audio policy the earbuds are there and plays the test film
// through Android's player so the user can hear it (needs Draw With the GPU on).
func btRouteAndPlay(env []string, root string, send func(string), mac string) bool {
	android := func(a ...string) *exec.Cmd {
		cmd := exec.Command(a[0], a[1:]...)
		cmd.Env, cmd.Dir = env, "/"
		if root != "/" {
			cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: root}
		}
		return cmd
	}
	android("/system/bin/setprop", "ctl.start", "media").Run()
	for i := 0; i < 50 && len(mediaServerPids()) == 0; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(2 * time.Second)
	send("route " + mac)
	time.Sleep(2 * time.Second)
	file := "/root/bbb-sound.mp4"
	if _, err := os.Stat(file); err != nil {
		fmt.Println("bt: no test film at", file, "- sound routed, play a film in Playbox now")
		time.Sleep(30 * time.Second)
		return true
	}
	fmt.Println("bt: playing the test film (a tone) for 12 s - listen in the earbuds")
	runHWPlay([]string{file, "12"})
	return true
}

// btProc is a running marginbt: commands go in with send, its lines come out of lines (closed
// when it ends). Used by the test above and by Settings > Bluetooth (bt_ui.go).
type btProc struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan string
}

func btStart() (*btProc, error) {
	root := hwplayRoot()
	env := androidEnv()
	if root == "" || env == nil {
		return nil, errors.New("Margin isn't running (no Android environment to borrow)")
	}
	btKillLeftovers()
	helper := "/data/condor/marginbt"
	if old, err := os.ReadFile(root + helper); err != nil || !bytes.Equal(old, marginbtBin) {
		if err := os.WriteFile(root+helper, marginbtBin, 0o755); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(helper)
	cmd.Env, cmd.Dir = env, "/"
	if root != "/" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: root}
	}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &btProc{cmd: cmd, in: in, lines: make(chan string, 64)}
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			p.lines <- sc.Text()
		}
		close(p.lines)
	}()
	return p, nil
}

func (p *btProc) send(s string) { fmt.Fprintln(p.in, s) }

// btKillLeftovers ends any marginbt still running (2026-12-05: after Bluetooth was turned off and
// on, the old helper was still there next to the new one: two stacks on one chip).
func btKillLeftovers() {
	for i := 0; i < 20; i++ {
		pids := procsNamed("marginbt")
		if len(pids) == 0 {
			return
		}
		for _, pid := range pids {
			syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// procsNamed lists the processes whose program is called name (zombies left out).
func procsNamed(name string) []int {
	ents, _ := os.ReadDir("/proc")
	var pids []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil || len(b) == 0 {
			continue
		}
		if i := bytes.IndexByte(b, 0); i >= 0 {
			b = b[:i]
		}
		if base := string(b[bytes.LastIndexByte(b, '/')+1:]); base == name {
			pids = append(pids, pid)
		}
	}
	return pids
}

func (p *btProc) stop() {
	p.send("quit")
	p.in.Close()
	done := make(chan struct{})
	go func() { p.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		p.cmd.Process.Kill()
	}
}
