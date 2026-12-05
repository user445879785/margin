//go:build linux

package main

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A fake yt-dlp in a zip with a #! line in front, as GitHub's release is.
const fakeYtdlpMain = `import sys, time, os
def main(argv=None):
    argv = sys.argv[1:] if argv is None else argv
    if "sleep" in argv:
        time.sleep(60)
    if "fail" in argv:
        sys.stderr.write("ERROR: Video unavailable\n")
        sys.exit(1)
    sys.stdout.write("out:" + " ".join(argv) + ":" + os.getcwd() + "\n")
    sys.stderr.write("some warning\n")
    sys.exit(0)
`

func TestWarmYtdlp(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	root := t.TempDir()
	oldRoot, oldOff, oldCmd := alpineRoot, ytzygOff, ytzygCmd
	alpineRoot = root
	ytzygOff = func() bool { return false }
	ytzygCmd = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		for i, a := range args { // Alpine's paths are under root here
			if strings.HasPrefix(a, "/usr/") || strings.HasPrefix(a, "/run/") {
				args[i] = root + a
			}
		}
		return exec.CommandContext(ctx, "python3", args...)
	}
	t.Cleanup(func() {
		ytz.mu.Lock()
		ytzygStopLocked()
		ytz.failed = time.Time{}
		ytz.mu.Unlock()
		alpineRoot, ytzygOff, ytzygCmd = oldRoot, oldOff, oldCmd
	})
	os.MkdirAll(root+"/run", 0o755)
	os.MkdirAll(root+"/usr/bin", 0o755)
	os.WriteFile(root+"/usr/bin/python3", nil, 0o755) // ensureYtdlp looks for them
	os.WriteFile(root+"/usr/bin/qjs", nil, 0o755)
	zp := root + ytdlpPath
	os.MkdirAll(filepath.Dir(zp), 0o755)
	f, _ := os.Create(zp)
	f.WriteString("#!/usr/bin/env python3\n")
	zw := zip.NewWriter(f)
	w, _ := zw.Create("yt_dlp/__init__.py")
	w.Write([]byte(fakeYtdlpMain))
	w, _ = zw.Create("__main__.py")
	w.Write([]byte("import yt_dlp\nyt_dlp.main()\n"))
	zw.Close()
	f.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, errs, code, err := ytzygRun(ctx, []string{"-J", "x y"})
	if err != nil || code != 0 || string(out) != "out:-J x y:/\n" || !strings.Contains(errs, "some warning") {
		t.Fatalf("run: %q %q %d %v", out, errs, code, err)
	}
	if _, err := os.Stat(root + ytzygLib + "/" + ytzygVersion() + "/yt_dlp/__init__.py"); err != nil {
		t.Fatalf("not unpacked: %v", err)
	}
	_, errs, code, err = ytzygRun(ctx, []string{"fail"})
	if err != nil || code != 1 || !strings.Contains(errs, "Video unavailable") {
		t.Fatalf("fail: %q %d %v", errs, code, err)
	}
	// Several at once.
	done := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() {
			out, _, code, err := ytzygRun(ctx, []string{"a"})
			if err == nil && (code != 0 || !strings.HasPrefix(string(out), "out:a")) {
				err = errors.New("bad: " + string(out))
			}
			done <- err
		}()
	}
	for i := 0; i < 4; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	// A run given up on comes back at once (and its child is killed).
	c2, cancel2 := context.WithTimeout(ctx, 500*time.Millisecond)
	t0 := time.Now()
	_, _, _, err = ytzygRun(c2, []string{"sleep"})
	cancel2()
	if err == nil || time.Since(t0) > 5*time.Second {
		t.Fatalf("cancel: %v after %v", err, time.Since(t0))
	}
	// Through runYtdlp, as the app calls it.
	b, err := runYtdlp(ctx, "fail")
	if err == nil || err.Error() != "Video unavailable" {
		t.Fatalf("runYtdlp: %q %v", b, err)
	}
}
