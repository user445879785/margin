package main

// The bridge in the background (2026-12-03, user: "start it by itself after every restart, with
// an on/off switch"). `margin-bridge on` leaves a flag in Margin's folder; margin-init starts the
// bridge inside Alpine whenever the flag is there and no bridge runs (bridgeKeeper), so it comes
// back after `update` and after a restart. Its screen output goes to
// /root/.margin-bridge/bridge.log (`margin-bridge log` follows it). `margin-bridge off` removes
// the flag and margin-init stops it. One bridge at a time: a lock in /root/.margin-bridge.

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// bridgeFlag is the same file seen from Android's side and from Alpine (/proc/1/root is init's
// root, Android's, from both).
var bridgeFlag = "/proc/1/root" + marginHome + "/bridge-on"

const bridgeLogMax = 2 << 20

// bridgeLock takes the bridge's lock, held as long as the file stays open; nil if another
// bridge holds it.
func bridgeLock(dir string) *os.File {
	os.MkdirAll(dir, 0o700)
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil
	}
	return f
}

// bridgeRunning says whether a bridge holds the lock in dir.
func bridgeRunning(dir string) bool {
	f := bridgeLock(dir)
	if f == nil {
		return true
	}
	f.Close()
	return false
}

// bridgeCommand answers margin-bridge on|off|status|log; false if args isn't one of those.
func bridgeCommand(args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "on":
		if err := os.WriteFile(bridgeFlag, []byte("on\n"), 0o644); err != nil {
			fmt.Println(bRed+"couldn't turn the bridge on:", err, bOff)
			return 1, true
		}
		fmt.Println("The bridge is on: Margin starts it in the background within a few seconds, and again after")
		fmt.Println("every update or restart. " + bGrey + "margin-bridge log" + bOff + " shows what it does, " +
			bGrey + "margin-bridge off" + bOff + " stops it.")
		return 0, true
	case "off":
		os.Remove(bridgeFlag)
		fmt.Println("The bridge is off: Margin stops it within a few seconds and won't start it again.")
		if !bridgeRunning(bridgeHome()) {
			return 0, true
		}
		for i := 0; i < 40 && bridgeRunning(bridgeHome()); i++ {
			time.Sleep(500 * time.Millisecond)
		}
		if bridgeRunning(bridgeHome()) {
			fmt.Println(bGrey + "(it's still running: if it was started by hand, Ctrl-C it in its tab)" + bOff)
		} else {
			fmt.Println("Stopped.")
		}
		return 0, true
	case "status":
		on := "off"
		if fileExists(bridgeFlag) {
			on = "on (starts by itself)"
		}
		run := "not running"
		if bridgeRunning(bridgeHome()) {
			run = "running"
		}
		fmt.Printf("Bridge: %s, %s.\n", on, run)
		if st := loadBridgeState(); st.Running != nil {
			fmt.Printf("Order %s was cut off (%d tries so far): it carries on when the bridge runs.\n", st.Running.Ref.Name, st.Running.Tries)
		}
		return 0, true
	case "log":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		followLog(ctx, filepath.Join(bridgeHome(), "bridge.log"), os.Stdout)
		return 0, true
	}
	return 0, false
}

// followLog prints the end of a log file, then what's added to it, until ctx ends.
func followLog(ctx context.Context, path string, w io.Writer) {
	var off int64 = -1
	for {
		if fi, err := os.Stat(path); err == nil {
			if off < 0 {
				off = max(0, fi.Size()-6000)
			}
			if fi.Size() < off { // started again from empty
				off = 0
			}
			if fi.Size() > off {
				if f, err := os.Open(path); err == nil {
					f.Seek(off, io.SeekStart)
					n, _ := io.Copy(w, f)
					f.Close()
					off += n
				}
			}
		} else if off < 0 {
			fmt.Fprintln(w, bGrey+"(nothing written yet)"+bOff)
			off = 0
		}
		select {
		case <-ctx.Done():
			fmt.Fprintln(w, "\n"+bGrey+"(the bridge goes on in the background)"+bOff)
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// bridgeKeeper runs in margin-init for as long as Margin runs: the bridge is started while
// the flag is there, stopped when it goes.
func bridgeKeeper() {
	k := &bridgeKeep{dir: alpineRoot + "/root/.margin-bridge", every: 5 * time.Second}
	for {
		k.tick()
		time.Sleep(k.every)
	}
}

type bridgeKeep struct {
	dir     string
	every   time.Duration
	start   func() (*exec.Cmd, error) // tests
	ready   func() bool               // tests
	cmd     *exec.Cmd
	done    chan struct{}
	err     error
	began   time.Time
	wait    time.Duration // before the next start after a quick end
	next    time.Time
	stopped time.Time // when it was asked to stop
}

// running says whether the bridge it started still runs; one that ended is noted here.
func (k *bridgeKeep) running() bool {
	if k.cmd == nil {
		return false
	}
	select {
	case <-k.done:
	default:
		return true
	}
	ran := time.Since(k.began)
	if ran < 2*time.Minute {
		k.wait = min(max(2*k.wait, 10*time.Second), 5*time.Minute)
	} else {
		k.wait = 0
	}
	k.next = time.Now().Add(k.wait)
	log.Printf("bridge: ended after %s (%v)", ran.Round(time.Second), k.err)
	k.cmd = nil
	return false
}

func (k *bridgeKeep) tick() {
	on := fileExists(bridgeFlag)
	if k.running() {
		if on {
			k.stopped = time.Time{}
			return
		}
		pid := k.cmd.Process.Pid
		if k.stopped.IsZero() {
			k.stopped = time.Now()
			syscall.Kill(-pid, syscall.SIGTERM)
			log.Printf("bridge: turned off, stopping it")
		} else if time.Since(k.stopped) > 15*time.Second {
			syscall.Kill(-pid, syscall.SIGKILL)
		}
		return
	}
	if !on || time.Now().Before(k.next) {
		return
	}
	ready := k.ready
	if ready == nil {
		ready = func() bool { return fileExists(alpineRoot+claudeCodeCLI()) && loadGitHubLink().Token != "" }
	}
	if !ready() || bridgeRunning(k.dir) {
		return // not ready, or one runs already (started by hand, or left by the Margin before)
	}
	start := k.start
	if start == nil {
		start = k.startBridge
	}
	cmd, err := start()
	if err != nil {
		log.Printf("bridge: couldn't start: %v", err)
		k.next = time.Now().Add(time.Minute)
		return
	}
	log.Printf("bridge: started in the background (pid %d)", cmd.Process.Pid)
	k.cmd, k.done, k.began = cmd, make(chan struct{}), time.Now()
	go func(cmd *exec.Cmd, done chan struct{}) {
		k.err = cmd.Wait() // read by tick only once done is closed
		close(done)
	}(cmd, k.done)
}

// startBridge starts `margin-bridge --background` inside Alpine, its output to bridge.log.
func (k *bridgeKeep) startBridge() (*exec.Cmd, error) {
	os.MkdirAll(k.dir, 0o700)
	lp := filepath.Join(k.dir, "bridge.log")
	if fi, err := os.Stat(lp); err == nil && fi.Size() > bridgeLogMax {
		os.Rename(lp, lp+".1")
	}
	lf, err := os.OpenFile(lp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer lf.Close()
	fmt.Fprintf(lf, "\n%s── started by Margin %s ──%s\n", bGrey, time.Now().Format("2006-01-02 15:04:05"), bOff)
	cmd := exec.Command("/proc/1/root"+marginHome+"/condor-init", "bridge", "--background")
	cmd.Dir = "/root"
	proxy := "http://" + proxyAddr
	cmd.Env = []string{"HOME=/root", "TERM=xterm", "USER=root", "LANG=C.UTF-8",
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"http_proxy=" + proxy, "https_proxy=" + proxy, "HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy,
		"no_proxy=localhost,127.0.0.1"}
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: alpineRoot, Setpgid: true}
	return cmd, cmd.Start()
}
