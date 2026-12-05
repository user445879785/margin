//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A warm yt-dlp (2026-12-05, the user: opening a YouTube video took 40-50 s). Every run of
// yt-dlp started Python and imported yt-dlp's modules out of its zip file, which Python must
// compile again each time (a zip keeps no .pyc). ytzyg.py imports yt-dlp once, from an
// unpacked copy that keeps its compiled modules, and forks a ready child for each run; Margin
// hands it the arguments and its own pipes over a Unix socket. Anything that goes wrong falls
// back to running yt-dlp as before.

//go:embed ytzyg.py
var ytzygPy []byte

const ytzygLib = "/usr/local/lib/margin-ytdlp" // inside Alpine: ytzyg.py + one unpacked yt-dlp

// ytzygSock is the warm yt-dlp's socket inside Alpine (margin-init ytinfo uses its own).
var ytzygSock = "/run/margin-ytd.sock"

var ytz struct {
	mu      sync.Mutex
	ver     string        // the yt-dlp it runs (size + time of the zip)
	ready   chan struct{} // closed once it answers (or failed to start: ok false)
	ok      bool
	pid     int
	failed  time.Time
	started bool
}

// ytzygCmd starts a program in Alpine (tests run it on the machine itself).
var ytzygCmd = alpineCtxCmd

// ytzygOff keeps tests (and machines without Alpine) on the plain way.
// Lstat, not Stat: Alpine's /usr/bin/python3 may be a link with an absolute target, which
// only resolves inside Alpine (seen 2026-12-05: the warm yt-dlp never started on the tablet
// and nothing said why).
var ytzygOff = func() bool {
	if alpineRoot == "" {
		ytzygWhy("no Alpine")
		return true
	}
	if _, err := os.Lstat(alpineRoot + "/usr/bin/python3"); err != nil {
		ytzygWhy("no python3: " + err.Error())
		return true
	}
	return false
}

var ytzygSaid sync.Map

// ytzygWhy logs once why the warm yt-dlp isn't used.
func ytzygWhy(why string) {
	if _, dup := ytzygSaid.LoadOrStore(why, true); !dup {
		log.Printf("youtube: warm yt-dlp not used: %s", why)
	}
}

// ytzygVersion names the yt-dlp zip as it is now ("" if there's none).
func ytzygVersion() string {
	st, err := os.Stat(alpineRoot + ytdlpPath)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d-%d", st.Size(), st.ModTime().Unix())
}

// ytzygWarm starts the warm yt-dlp if it isn't running (in the background; YouTube shown).
func ytzygWarm() {
	if ytzygOff() || runYtdlpHook != nil {
		return
	}
	ytz.mu.Lock()
	running := ytz.started && ytz.ver == ytzygVersion()
	ytz.mu.Unlock()
	if !running {
		go ytzygGet(context.Background())
	}
}

// ytzygGet returns once the warm yt-dlp for the current zip is ready, false if it can't be.
func ytzygGet(ctx context.Context) bool {
	ver := ytzygVersion()
	if ver == "" {
		ytzygWhy("no yt-dlp yet")
		return false
	}
	ytz.mu.Lock()
	if ytz.started && ytz.ver != ver { // yt-dlp was updated: the old one goes
		ytzygStopLocked()
	}
	if !ytz.started {
		if time.Since(ytz.failed) < 5*time.Minute {
			ytz.mu.Unlock()
			ytzygWhy("failed to start less than 5 minutes ago")
			return false
		}
		ytz.started, ytz.ver, ytz.ok = true, ver, false
		ytz.ready = make(chan struct{})
		log.Printf("youtube: starting the warm yt-dlp (%s)", ver)
		go ytzygStart(ver, ytz.ready)
	}
	ready := ytz.ready
	ytz.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
		return false
	}
	ytz.mu.Lock()
	defer ytz.mu.Unlock()
	return ytz.ok && ytz.ready == ready
}

func ytzygStopLocked() {
	if ytz.pid > 0 {
		syscall.Kill(-ytz.pid, syscall.SIGKILL)
	}
	ytz.pid, ytz.started, ytz.ok = 0, false, false
}

// ytzygDead: a run couldn't reach it; it starts again next time.
func ytzygDead(why error) {
	log.Printf("youtube: warm yt-dlp gone (%v); starting it again", why)
	ytz.mu.Lock()
	ytzygStopLocked()
	ytz.mu.Unlock()
}

func ytzygStart(ver string, ready chan struct{}) {
	ok := false
	defer func() {
		ytz.mu.Lock()
		if ytz.ready == ready {
			ytz.ok = ok
			if !ok {
				ytz.started = false
				ytz.failed = time.Now()
			}
		}
		ytz.mu.Unlock()
		close(ready)
	}()
	t0 := time.Now()
	lib := ytzygLib + "/" + ver
	if err := ytzygUnpack(lib); err != nil {
		log.Printf("youtube: warm yt-dlp: unpacking: %v", err)
		return
	}
	script := alpineRoot + ytzygLib + "/ytzyg.py"
	if old, _ := os.ReadFile(script); !bytes.Equal(old, ytzygPy) {
		os.WriteFile(script, ytzygPy, 0o644)
	}
	cmd := ytzygCmd(context.Background(), "/usr/bin/python3", ytzygLib+"/ytzyg.py", lib, ytzygSock)
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	out, err := cmd.StdoutPipe()
	if err != nil {
		log.Printf("youtube: warm yt-dlp: %v", err)
		return
	}
	var errb strings.Builder
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		log.Printf("youtube: warm yt-dlp: %v", err)
		return
	}
	ytz.mu.Lock()
	ytz.pid = cmd.Process.Pid
	ytz.mu.Unlock()
	go func() {
		err := cmd.Wait()
		log.Printf("youtube: warm yt-dlp ended: %v %s", err, lastLines(strings.TrimSpace(errb.String()), 2))
		ytz.mu.Lock()
		if ytz.pid == cmd.Process.Pid {
			ytz.pid, ytz.started, ytz.ok = 0, false, false
		}
		ytz.mu.Unlock()
	}()
	ytzygPrune()
	line := make(chan string, 1)
	go func() {
		br := bufio.NewReader(out)
		for {
			l, err := br.ReadString('\n')
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "# ") { // its notes
				log.Printf("youtube: warm yt-dlp: %s", l[2:])
				continue
			}
			line <- l
			if err == nil {
				io.Copy(io.Discard, br)
			}
			return
		}
	}()
	select {
	case l := <-line:
		ok = l == "ready"
	case <-time.After(3 * time.Minute):
	}
	if !ok {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		log.Printf("youtube: warm yt-dlp didn't start: %s", lastLines(strings.TrimSpace(errb.String()), 2))
		return
	}
	log.Printf("youtube: warm yt-dlp ready in %.1f s", time.Since(t0).Seconds())
}

// ytzygPrune keeps the newest 3 kept players (each a few MB; YouTube changes its player
// every few days) and none older than 2 weeks.
func ytzygPrune() {
	dir := alpineRoot + "/var/cache/margin-yt-dlp/challenge-solver"
	ents, _ := os.ReadDir(dir)
	type kept struct {
		name string
		at   time.Time
	}
	var ps []kept
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "player") {
			continue
		}
		if fi, err := e.Info(); err == nil {
			ps = append(ps, kept{e.Name(), fi.ModTime()})
		}
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].at.After(ps[j].at) })
	for i, p := range ps {
		if i >= 3 || time.Since(p.at) > 14*24*time.Hour {
			os.Remove(dir + "/" + p.name)
		}
	}
}

// ytzygUnpack unpacks the yt-dlp zip into lib (inside Alpine) once, and removes older copies.
func ytzygUnpack(lib string) error {
	if _, err := os.Stat(alpineRoot + lib + "/yt_dlp/__init__.py"); err == nil {
		return nil
	}
	tmp := lib + ".new"
	os.RemoveAll(alpineRoot + tmp)
	if err := os.MkdirAll(alpineRoot+tmp, 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// Python reads the zip (it starts with a #! line, which Python's zipfile allows).
	cmd := ytzygCmd(ctx, "/usr/bin/python3", "-c",
		"import sys,zipfile;zipfile.ZipFile(sys.argv[1]).extractall(sys.argv[2])", ytdlpPath, tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		os.RemoveAll(alpineRoot + tmp)
		return fmt.Errorf("%v %s", err, lastLines(string(out), 1))
	}
	if _, err := os.Stat(alpineRoot + tmp + "/yt_dlp/__init__.py"); err != nil {
		os.RemoveAll(alpineRoot + tmp)
		return errors.New("no yt_dlp in the zip")
	}
	if err := os.Rename(alpineRoot+tmp, alpineRoot+lib); err != nil {
		return err
	}
	ents, _ := os.ReadDir(alpineRoot + ytzygLib)
	for _, e := range ents {
		if e.IsDir() && e.Name() != filepath.Base(lib) {
			os.RemoveAll(alpineRoot + ytzygLib + "/" + e.Name())
		}
	}
	return nil
}

// errYtzygUnreachable: the warm yt-dlp didn't take the run (the caller runs yt-dlp itself).
var errYtzygUnreachable = errors.New("warm yt-dlp unreachable")

// ytzygRun runs yt-dlp with args (without the program's name) in the warm process. It returns
// stdout, stderr and the exit code, or errYtzygUnreachable when it couldn't be asked.
func ytzygRun(ctx context.Context, args []string) ([]byte, string, int, error) {
	if ytzygOff() || !ytzygGet(ctx) {
		return nil, "", 0, errYtzygUnreachable
	}
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: alpineRoot + ytzygSock, Net: "unix"})
	if err != nil {
		ytzygDead(err)
		return nil, "", 0, errYtzygUnreachable
	}
	defer conn.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, "", 0, errYtzygUnreachable
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return nil, "", 0, errYtzygUnreachable
	}
	req, _ := json.Marshal(map[string]any{"args": args, "cwd": "/"})
	req = append(req, '\n')
	_, _, err = conn.WriteMsgUnix(req, syscall.UnixRights(int(outW.Fd()), int(errW.Fd())), nil)
	outW.Close()
	errW.Close()
	if err != nil {
		outR.Close()
		errR.Close()
		ytzygDead(err)
		return nil, "", 0, errYtzygUnreachable
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() }) // hang up = the run is killed
	defer stop()
	var stdout, stderr bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); io.Copy(&stderr, errR); errR.Close() }()
	io.Copy(&stdout, outR)
	outR.Close()
	wg.Wait()
	l, rerr := bufio.NewReader(conn).ReadString('\n')
	if ctx.Err() != nil {
		return stdout.Bytes(), stderr.String(), -1, ctx.Err()
	}
	code, cerr := strconv.Atoi(strings.TrimSpace(l))
	if rerr != nil || cerr != nil {
		return stdout.Bytes(), stderr.String(), -1, fmt.Errorf("warm yt-dlp: no exit code (%v)", rerr)
	}
	return stdout.Bytes(), stderr.String(), code, nil
}
