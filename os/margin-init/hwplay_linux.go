package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
	// Android's root: this runs inside Alpine (Clipboard) or on Android's side. Inside Alpine
	// /system is bind-mounted, so /system/bin/linker alone doesn't say which side this is
	// (2026-12-03: taken for Android's side, the helper went to Alpine's missing /data/condor).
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
	// The file as Android sees it.
	file, _ := filepath.Abs(args[0])
	if rest, ok := strings.CutPrefix(file, "/proc/1/root/"); ok {
		file = "/" + rest // already one of Android's own files
	} else if root != "/" {
		file = "/data/alpine" + file // one of Alpine's
	}
	if _, err := os.Stat(filepath.Join(root, file)); err != nil {
		fmt.Println("hwplay: no such file:", file)
		return 1
	}
	helper := "/data/condor/marginplay"
	if old, err := os.ReadFile(root + helper); err != nil || !bytes.Equal(old, marginplayBin) {
		if err := os.WriteFile(root+helper, marginplayBin, 0o755); err != nil {
			fmt.Println("hwplay:", err)
			return 1
		}
	}
	android := func(name string, a ...string) *exec.Cmd {
		cmd := exec.Command(name, a...)
		cmd.Env, cmd.Dir = env, "/"
		if root != "/" {
			cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: root}
		}
		return cmd
	}
	started := false
	if len(mediaServerPids()) == 0 {
		fmt.Println("hwplay: starting Android's media server")
		if out, err := android("/system/bin/setprop", "ctl.start", "media").CombinedOutput(); err != nil {
			fmt.Printf("hwplay: setprop: %v %s\n", err, out)
			return 1
		}
		started = true
		for i := 0; i < 50 && len(mediaServerPids()) == 0; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if len(mediaServerPids()) == 0 {
			fmt.Println("hwplay: the media server didn't start")
			return 1
		}
		time.Sleep(time.Second) // its services register
	}
	if started {
		defer func() {
			android("/system/bin/setprop", "ctl.stop", "media").Run()
			fmt.Println("hwplay: media server stopped again (Margin's own sound needs the chip)")
		}()
	}
	secs := "30"
	if len(args) > 1 {
		secs = args[1]
	}
	fmt.Println("hwplay: playing", file, "for up to", secs, "s")
	cmd := android(helper, file, secs)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stdout
	t0 := time.Now()
	if err := cmd.Start(); err != nil {
		fmt.Println("hwplay:", err)
		return 1
	}
	// Whatever happens (a player stuck preparing), the layer over Margin's screen goes: the
	// helper is stopped 40 s after it should have finished.
	n, _ := strconv.Atoi(secs)
	limit := time.AfterFunc(time.Duration(n+40)*time.Second, func() {
		fmt.Println("hwplay: the helper took too long: stopped")
		cmd.Process.Kill()
	})
	err := cmd.Wait()
	limit.Stop()
	fmt.Printf("hwplay: helper ended after %.1f s: %v\n", time.Since(t0).Seconds(), err)
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				fmt.Println("hwplay: it crashed (signal", int(ws.Signal()), "); see /data/tombstones")
			}
		}
		return 1
	}
	return 0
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
