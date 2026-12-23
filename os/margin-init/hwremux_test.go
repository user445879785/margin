package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A film whose picture the chip decodes but whose sound Android can't (Matroska, E-AC3) goes to
// the chip through the converter: the helper opens a local MPEG-TS address, positions count from
// where the stream starts, and a seek starts a new stream (and helper) from there.
func TestHWRemuxSoundConverted(t *testing.T) {
	c := testConsole(t)
	f := hwTestSetup(t, "MARGIN_FAKE_DUR=600000")
	ffLog := filepath.Join(t.TempDir(), "ffmpeg.log")
	oldCmd := hwRemuxCmd
	hwRemuxCmd = func(ctx context.Context, args []string) *exec.Cmd {
		return exec.CommandContext(ctx, "sh", append([]string{"-c", `printf '%s\n' "$*" >> ` + ffLog + `; head -c 4096 /dev/zero`, "sh"}, args...)...)
	}
	defer func() { hwRemuxCmd = oldCmd }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := mp4Probe()
	p.format, p.audioCodec, p.audio, p.duration = "matroska,webm", "eac3", 2, 5400
	drawMu.Lock()
	c.mode, c.screenOn = modeVideo, true
	v := &videoPlayer{req: videoReq{title: "Film"}, state: "probing", speed: 1, ctx: ctx, cancel: cancel, scrub: -1, pos: 100, loadAt: time.Now()}
	c.vid = v
	drawMu.Unlock()
	if !c.hwTry(v, p, "http://127.0.0.1:9/t/abc/0", "") {
		t.Fatal("the chip wasn't used")
	}
	state := func() (string, float64) {
		drawMu.Lock()
		defer drawMu.Unlock()
		return v.state, v.pos
	}
	hwWait(t, "playing", 3*time.Second, func() bool { s, _ := state(); return s == "playing" })
	if _, pos := state(); pos < 100 || pos > 103 {
		t.Fatalf("position %.1f: the stream's positions don't count from where it started (100)", pos)
	}
	var src string
	for _, l := range f.lines() {
		if strings.HasPrefix(l, "src ") {
			src = strings.TrimPrefix(l, "src ")
		}
	}
	if !strings.HasPrefix(src, "HTTP://127.0.0.1:") || !strings.HasSuffix(src, "/film.ts") || f.has("seek") {
		t.Fatalf("helper opened %q (lines %q)", src, f.lines())
	}
	get := func(u string) {
		t.Helper()
		resp, err := http.Get("http://" + strings.TrimPrefix(u, "HTTP://"))
		if err != nil {
			t.Fatal(err)
		}
		n, _ := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.Header.Get("Content-Type") != "video/mp2t" || n != 4096 {
			t.Fatalf("stream: %s, %d bytes", resp.Header.Get("Content-Type"), n)
		}
	}
	get(src)
	drawMu.Lock()
	c.videoSeek(1800)
	drawMu.Unlock()
	hwWait(t, "a second helper", 3*time.Second, func() bool {
		n := 0
		for _, l := range f.lines() {
			if strings.HasPrefix(l, "src ") {
				n++
			}
		}
		return n == 2
	})
	hwWait(t, "playing after the seek", 3*time.Second, func() bool { s, pos := state(); return s == "playing" && pos >= 1800 && pos < 1803 })
	get(src)
	b, _ := os.ReadFile(ffLog)
	runs := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(runs) != 2 || !strings.Contains(runs[0], "-ss 100.000 -i http://127.0.0.1:9/t/abc/0") ||
		!strings.Contains(runs[1], "-ss 1800.000") || !strings.Contains(runs[0], "-map 0:2 -c:v copy -c:a aac") ||
		!strings.Contains(runs[0], "-f mpegts") {
		t.Fatalf("ffmpeg runs:\n%s", b)
	}
	drawMu.Lock()
	c.stopVideo()
	drawMu.Unlock()
	hwWait(t, "the media server to stop", 5*time.Second, func() bool { return !mediaRunning(f) })
	time.Sleep(300 * time.Millisecond)
	hwMediaMu.Lock() // the stop has finished (the test's fakes go after this)
	hwMediaMu.Unlock()
}

// YouTube's picture and sound come apart: both go into the stream.
func TestHWRemuxArgsTwoInputs(t *testing.T) {
	a := strings.Join(hwRemuxArgs("http://v", "http://a", -1, 12.5), " ")
	if !strings.Contains(a, "-reconnect 1 -reconnect_delay_max 20 -ss 12.500 -i http://v -reconnect 1 -reconnect_delay_max 20 -ss 12.500 -i http://a -map 0:v:0 -map 1:a:0") {
		t.Fatal(a)
	}
}

// Optimal: what the tablet plays smoothly, with enough seeders, best quality, then seeders.
func TestOptimalSort(t *testing.T) {
	mk := func(title string) *addonStream { return &addonStream{Name: "Torrentio", Title: title, InfoHash: title} }
	hevc := mk("Film.1080p.WEBRip.10Bit.DDP5.1.x265 👤 9280")
	h264 := mk("Film.1080p.AMZN.WEB-DL.DDP5.1.H.264 👤 2109")
	h264b := mk("Film 1080p AMZN WEB-DL DDP5 1 H 264 👤 1613")
	hi10 := mk("Film.1080p.Hi10P.x264 👤 4000")
	s720 := mk("Film.720p.x264 👤 500")
	few := mk("Film.1080p.x264.REMUX 👤 3")
	old := chipReady
	defer func() { chipReady = old }()
	order := func() string {
		l := []*addonStream{hevc, few, s720, hi10, h264b, h264}
		sortTorrents(l, "optimal")
		var out []string
		for _, s := range l {
			out = append(out, s.Title[:strings.Index(s.Title, " 👤")])
		}
		return strings.Join(out, " | ")
	}
	chipReady = func() bool { return true }
	want := "Film.1080p.AMZN.WEB-DL.DDP5.1.H.264 | Film 1080p AMZN WEB-DL DDP5 1 H 264 | Film.720p.x264 | Film.1080p.x264.REMUX | Film.1080p.WEBRip.10Bit.DDP5.1.x265 | Film.1080p.Hi10P.x264"
	if got := order(); got != want {
		t.Fatalf("with the chip:\n%s\nwant\n%s", got, want)
	}
	chipReady = func() bool { return false }
	if got := order(); !strings.HasPrefix(got, "Film.720p.x264 | ") {
		t.Fatalf("on the processor 720p comes first: %s", got)
	}
	chipReady = func() bool { return true }
	if q := quickPick([]*addonStream{hevc, s720, h264}); q != h264 {
		t.Fatalf("Quick Play picked %s", q.Title)
	}
}
