package main

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Films played the way Android played them (2026-12-03): Android's own media player decodes on
// the tablet's video hardware and shows the frames through SurfaceFlinger, so the processor
// hardly works (the user watched 1080p at 60 frames a second under Android). marginplay
// (os/margin-gl/marginplay.cpp) is that, as a helper run on Android's side.
//
//   margin-init hwplay <file> [seconds]
//
// A first test, run from the Clipboard (inside Alpine): it needs the GPU drawing on
// (SurfaceFlinger running: starting it would take the panel from the framebuffer until a
// restart), starts Android's media server if it isn't running (and stops it again after: its
// idle stream stalls Margin's own sound), and plays the file on a layer over Margin's screen.

// marginplay.bin is os/margin-gl/marginplay, built by os/margin-gl/build.sh.
//
//go:embed marginplay.bin
var marginplayBin []byte

func runHWPlay(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: margin-init hwplay <file> [seconds]")
		return 2
	}
	root := hwplayRoot()
	if root == "" {
		fmt.Println("hwplay: can't find Android's files")
		return 1
	}
	if !procRunning("surfaceflinger") {
		fmt.Println("hwplay: SurfaceFlinger isn't running. Turn on Settings > Display & Brightness > Draw With the GPU first.")
		return 1
	}
	env := androidEnv()
	if env == nil {
		fmt.Println("hwplay: Margin isn't running (no Android environment to borrow)")
		return 1
	}
	// The file as Android sees it, and as this process sees it.
	file, _ := filepath.Abs(args[0])
	if rest, ok := strings.CutPrefix(file, "/proc/1/root/"); ok {
		file = "/" + rest // already one of Android's own files
	} else if root != "/" {
		file = "/data/alpine" + file // one of Alpine's
	}
	here := filepath.Join(root, file)
	if _, err := os.Stat(here); err != nil {
		fmt.Println("hwplay: no such file:", file)
		return 1
	}
	secs := 30
	if len(args) > 1 {
		secs, _ = strconv.Atoi(args[1])
	}
	android := func(name string, a ...string) *exec.Cmd {
		cmd := exec.Command(name, a...)
		cmd.Env, cmd.Dir = env, "/"
		if root != "/" {
			cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: root}
		}
		return cmd
	}
	hwCodecsPath = filepath.Join(root, "/system/etc/media_codecs.xml")
	hwDecoderFor("video/avc")
	fmt.Println("hwplay: decoders (true = hardware):", hwDecoders)
	if len(mediaServerPids()) == 0 {
		fmt.Println("hwplay: starting Android's media server")
		if out, err := android("/system/bin/setprop", "ctl.start", "media").CombinedOutput(); err != nil {
			fmt.Printf("hwplay: setprop: %v %s\n", err, out)
			return 1
		}
		for i := 0; i < 50 && len(mediaServerPids()) == 0; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if len(mediaServerPids()) == 0 {
			fmt.Println("hwplay: the media server didn't start")
			return 1
		}
		time.Sleep(time.Second) // its services register
	}
	defer func() {
		android("/system/bin/setprop", "ctl.stop", "media").Run()
		fmt.Println("hwplay: media server stopped again (Margin's own sound needs the chip)")
	}()
	if len(args) > 2 && args[2] == "mini" { // the mini player's turned layer, with screenshots
		return hwplayMini(file, android)
	}
	ok := hwplayScript("A (file)", file, secs, true)
	// B: the same film over http, the way Playbox gives it torrents (Margin's media server).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println("hwplay:", err)
		return 1
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Printf("  http: %s %s range %q\n", r.Method, r.URL.Path, r.Header.Get("Range"))
		http.ServeFile(w, r, here)
	})}
	go srv.Serve(ln)
	defer srv.Close()
	ok = hwplayScript("B (HTTP:// address)", "HTTP://"+ln.Addr().String()+"/film.mp4", min(secs, 8), false) && ok
	if !ok {
		return 1
	}
	return 0
}

// hwplayScript plays src through the long-lived helper and tries what Playbox uses: the layer
// placed, the controls layer (a test band), pause, seek, the sound chip moving.
func hwplayScript(name, src string, secs int, full bool) bool {
	fmt.Printf("\n== %s: %s\n", name, src)
	h, err := startHW(src)
	if err != nil {
		fmt.Println("hwplay: start:", err)
		return false
	}
	defer func() {
		h.close()
		fmt.Printf("hwplay: helper ended: %v\n", h.cmd.ProcessState)
	}()
	t0 := time.Now()
	if err := h.waitPrepared(context.Background(), 30*time.Second); err != nil {
		fmt.Printf("hwplay: not prepared after %.1f s: %v\n", time.Since(t0).Seconds(), err)
		return false
	}
	fmt.Printf("hwplay: prepared in %.1f s: %dx%d, %.1f s long\n", time.Since(t0).Seconds(), h.vw, h.vh, h.dur)
	const W, H = 1920, 1200
	lw, lh := W, W*max(h.vh, 1)/max(h.vw, 1)
	if lh > H {
		lw, lh = H*h.vw/h.vh, H
	}
	h.send("rect %d %d %d %d 0", (W-lw)/2, (H-lh)/2, lw&^1, lh&^1)
	h.send("vol 1000")
	h.send("show")
	h.send("start")
	var mu sync.Mutex
	pos, playing, at := 0, false, time.Now()
	go func() {
		for line := range h.lines {
			if f := strings.Fields(line); len(f) == 3 && f[0] == "pos" {
				mu.Lock()
				pos, _ = strconv.Atoi(f[1])
				playing, at = f[2] == "1", time.Now()
				mu.Unlock()
				continue
			}
			fmt.Println("  helper:", line)
		}
	}()
	now := func() (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		return pos, playing
	}
	show := func(what string) {
		p, pl := now()
		mu.Lock()
		age := time.Since(at)
		mu.Unlock()
		fmt.Printf("  %5.1f s: %-28s position %.2f s, playing %v (reported %d ms ago)\n", time.Since(t0).Seconds(), what, float64(p)/1000, pl, age.Milliseconds())
	}
	wait := func(d time.Duration) { time.Sleep(d) }
	wait(1500 * time.Millisecond)
	show("after start")
	soundChips("  sound")
	if full {
		// A test band at the bottom, like the timeline: translucent black, a white bar.
		bw, bh := 1600, 140
		pix := make([]byte, bw*bh*4)
		for y := 0; y < bh; y++ {
			for x := 0; x < bw; x++ {
				o := (y*bw + x) * 4
				if y > 60 && y < 76 && x > 60 && x < bw*2/3 {
					pix[o], pix[o+1], pix[o+2], pix[o+3] = 255, 255, 255, 255
				} else {
					pix[o+3] = 140 // premultiplied black
				}
			}
		}
		x, y := (W-bw)/2, H-bh-80
		h.queueUI(append(fmt.Appendf(nil, "ui %d %d %d %d\n", x, y, bw, bh), pix...))
		h.send("uicrop %d %d %d %d", x, y, bw, bh)
		wait(1500 * time.Millisecond)
		show("controls band shown")
		h.send("pause")
		wait(500 * time.Millisecond)
		p1, _ := now()
		wait(1500 * time.Millisecond)
		p2, pl := now()
		fmt.Printf("  paused: position %.2f -> %.2f s over 1.5 s, playing %v\n", float64(p1)/1000, float64(p2)/1000, pl)
		h.send("start")
		wait(time.Second)
		show("resumed")
		h.send("uicrop 0 0 0 0")
		h.send("seek 2000")
		wait(1500 * time.Millisecond)
		show("after seek to 2 s")
		h.send("vol 300")
		wait(500 * time.Millisecond)
		h.send("vol 1000")
	}
	deadline := time.Now().Add(time.Duration(secs) * time.Second)
	last, still := -1, 0
	for time.Now().Before(deadline) {
		wait(500 * time.Millisecond)
		p, pl := now()
		if p == last {
			still++
		} else {
			still = 0
		}
		last = p
		if !pl && still >= 4 {
			show("stopped (end of the film?)")
			break
		}
	}
	show("done")
	select {
	case <-h.exited:
		fmt.Println("hwplay: the helper ended by itself")
		return false
	default:
	}
	return true
}

// soundChips prints every playing sound stream's hardware pointer twice, a second apart (it
// moves when sound really goes out).
func soundChips(label string) {
	read := func() map[string]string {
		m := map[string]string{}
		files, _ := filepath.Glob("/proc/asound/card*/pcm*p/sub*/status")
		for _, f := range files {
			b, _ := os.ReadFile(f)
			s := string(b)
			if !strings.Contains(s, "RUNNING") {
				continue
			}
			for _, l := range strings.Split(s, "\n") {
				if strings.HasPrefix(strings.TrimSpace(l), "hw_ptr") {
					m[f] = strings.TrimSpace(l)
				}
			}
		}
		return m
	}
	a := read()
	time.Sleep(time.Second)
	b := read()
	if len(a) == 0 && len(b) == 0 {
		fmt.Println(label + ": no sound stream running on any card")
	}
	for f, v := range b {
		fmt.Printf("%s: %s: %s -> %s\n", label, f, a[f], v)
	}
}

// hwHelperCommand is marginplay's command, run on Android's side with Android's environment
// (margin-init runs there; the hwplay test may run inside Alpine).
func hwHelperCommand(src string) (*exec.Cmd, error) {
	root := hwplayRoot()
	if root == "" {
		return nil, fmt.Errorf("can't find Android's files")
	}
	env := androidEnv()
	if env == nil {
		return nil, fmt.Errorf("no Android environment")
	}
	helper := "/data/condor/marginplay"
	if old, err := os.ReadFile(root + helper); err != nil || !bytes.Equal(old, marginplayBin) {
		if err := os.WriteFile(root+helper, marginplayBin, 0o755); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(helper, src)
	cmd.Env, cmd.Dir = env, "/"
	if root != "/" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: root}
	}
	return cmd, nil
}

// hwplayRoot is where Android's own files are seen from here: "/" on Android's side,
// /proc/1/root inside Alpine's chroot, "" if neither has them.
func hwplayRoot() string {
	_, alpine := os.Stat("/etc/alpine-release")
	if _, err := os.Stat("/system/bin/linker"); err == nil && alpine != nil {
		if _, err := os.Stat(marginHome); err == nil {
			return "/"
		}
	}
	if _, err := os.Stat("/proc/1/root/system/bin/linker"); err == nil {
		return "/proc/1/root"
	}
	return ""
}

// androidEnv is Android's environment as init gave it to margin-init (the running one's,
// /proc/<pid>/environ): ANDROID_PROPERTY_WORKSPACE, LD_LIBRARY_PATH, ANDROID_ROOT...
func androidEnv() []string {
	if os.Getenv("ANDROID_PROPERTY_WORKSPACE") != "" {
		return os.Environ()
	}
	for _, pid := range procPids("condor-init") {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
		if err != nil || !bytes.Contains(b, []byte("ANDROID_PROPERTY_WORKSPACE=")) {
			continue
		}
		var env []string
		for _, kv := range strings.Split(string(b), "\x00") {
			if kv != "" {
				env = append(env, kv)
			}
		}
		return env
	}
	return nil
}

// hwplayMini places the film's layer as the mini player does (portrait, bottom right, turned
// upright with "mat") and takes screenshots with Android's screencap: /data/condor/mini-a.png
// with Margin's transform, mini-b.png with the other diagonal (in case SurfaceFlinger reads the
// matrix the other way), mini-c.png back in landscape. `margin-init hwplay <file> 10 mini`.
func hwplayMini(file string, android func(string, ...string) *exec.Cmd) int {
	h, err := startHW(file)
	if err != nil {
		fmt.Println("hwplay: start:", err)
		return 1
	}
	defer h.close()
	if err := h.waitPrepared(context.Background(), 30*time.Second); err != nil {
		fmt.Println("hwplay: not prepared:", err)
		return 1
	}
	go func() {
		for line := range h.lines {
			if !strings.HasPrefix(line, "pos ") {
				fmt.Println("  helper:", line)
			}
		}
	}()
	const W, H, lw, lh = 1920, 1200, 1200, 1920 // native landscape; logical portrait
	fw, fh := miniW, miniW*max(h.vh, 1)/max(h.vw, 1)
	if fh > miniFilmH {
		fw, fh = miniFilmH*h.vw/h.vh, miniFilmH
	}
	fw, fh = fw&^1, fh&^1
	lx, ly := lw-miniPad-miniW+(miniW-fw)/2, lh-miniPad-miniFilmH-miniBarH+(miniFilmH-fh)/2
	a, b, cc, d, x, y := miniMat(Rot90, W, H, lx, ly)
	fmt.Printf("hwplay: film %dx%d, logical top left %d,%d\n", fw, fh, lx, ly)
	shot := func(name string) {
		time.Sleep(2500 * time.Millisecond)
		out, err := android("/system/bin/screencap", "-p", "/data/condor/"+name).CombinedOutput()
		fmt.Printf("hwplay: screencap %s: %v %s\n", name, err, out)
	}
	h.send("show")
	h.send("start")
	cmd := fmt.Sprintf("mat %d %d %d %d %d %d %d %d", fw, fh, a, cc, d, b, x, y)
	fmt.Println("hwplay: A:", cmd)
	h.send("%s", cmd)
	shot("mini-a.png")
	cmd = fmt.Sprintf("mat %d %d %d %d %d %d %d %d", fw, fh, a, b, d, cc, x, y)
	fmt.Println("hwplay: B (other diagonal):", cmd)
	h.send("%s", cmd)
	shot("mini-b.png")
	h.send("rect 0 60 1920 1080 0")
	fmt.Println("hwplay: C: rect 0 60 1920 1080 0")
	shot("mini-c.png")
	h.send("quit")
	return 0
}
