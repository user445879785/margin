package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func srcs(f *hwFake) (n int) {
	for _, l := range f.lines() {
		if strings.HasPrefix(l, "src ") {
			n++
		}
	}
	return n
}

func hwLostPlayer(t *testing.T, c *console, pos float64) *videoPlayer {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	drawMu.Lock()
	defer drawMu.Unlock()
	c.mode, c.screenOn = modeVideo, true
	v := &videoPlayer{req: videoReq{title: "Film"}, state: "probing", speed: 1, ctx: ctx, cancel: cancel, scrub: -1, pos: pos, loadAt: time.Now()}
	c.vid = v
	return v
}

// remuxProbe: a film that goes through the sound converter, as YouTube's do.
func remuxProbe() *videoProbe {
	p := mp4Probe()
	p.format, p.audioCodec, p.audio, p.duration = "matroska,webm", "eac3", 2, 5400
	return p
}

func fakeRemux(t *testing.T, script string) {
	old := hwRemuxCmd
	hwRemuxCmd = func(ctx context.Context, args []string) *exec.Cmd {
		return exec.CommandContext(ctx, "sh", append([]string{"-c", script, "sh"}, args...)...)
	}
	t.Cleanup(func() { hwRemuxCmd = old })
}

func closeHW(t *testing.T, c *console, f *hwFake) {
	drawMu.Lock()
	c.stopVideo()
	drawMu.Unlock()
	hwWait(t, "the media server to stop", 5*time.Second, func() bool { return !mediaRunning(f) })
	time.Sleep(300 * time.Millisecond)
	hwMediaMu.Lock()
	hwMediaMu.Unlock()
}

// The chip's player dying mid-film (it then says it's at 0): the film is opened again on the chip
// where it was, not on the processor, and its place isn't lost.
func TestHWLostOpensAgainOnChip(t *testing.T) {
	c := testConsole(t)
	f := hwTestSetup(t, "MARGIN_FAKE_DUR=600000", "MARGIN_FAKE_DIE="+filepath.Join(t.TempDir(), "died"))
	fakeRemux(t, "head -c 4096 /dev/zero")
	v := hwLostPlayer(t, c, 600)
	if !c.hwTry(v, remuxProbe(), "http://127.0.0.1:9/t/abc/0", "") {
		t.Fatal("the chip wasn't used")
	}
	if n := srcs(f); n != 1 {
		t.Fatalf("opened %d times to start in the middle", n)
	}
	low := 600.0
	hwWait(t, "a second helper, playing", 10*time.Second, func() bool {
		drawMu.Lock()
		defer drawMu.Unlock()
		low = min(low, v.pos)
		return srcs(f) == 2 && v.state == "playing" && v.hw != nil
	})
	if low < 597 {
		t.Fatalf("the place went back to %.0f, from 600", low)
	}
	if hwFails != 0 {
		t.Fatalf("hwFails %d: later films would stay off the chip", hwFails)
	}
	closeHW(t, c, f)
}

// A film that keeps failing goes to the processor in the end; YouTube's 1080p at a height the
// processor can play.
func TestHWLostGivesUp(t *testing.T) {
	c := testConsole(t)
	f := hwTestSetup(t, "MARGIN_FAKE_DUR=600000", "MARGIN_FAKE_DIE=always")
	fakeRemux(t, "head -c 4096 /dev/zero")
	var got *videoReq
	videoOpenHook = func(_ *console, r videoReq) { got = &r }
	defer func() { videoOpenHook = nil }()
	v := hwLostPlayer(t, c, 600)
	v.req.prepare, v.req.ytHeight, v.req.direct = ytPrepare("abc"), 1080, "http://x/"
	if !c.hwTry(v, remuxProbe(), "http://127.0.0.1:9/t/abc/0", "") {
		t.Fatal("the chip wasn't used")
	}
	hwWait(t, "the processor", 40*time.Second, func() bool { drawMu.Lock(); defer drawMu.Unlock(); return got != nil })
	if n := srcs(f); n != 1+hwTriesMax {
		t.Fatalf("opened %d times on the chip, want %d", n, 1+hwTriesMax)
	}
	if !got.noHW || got.direct != "" || got.start < 585 {
		t.Fatalf("reopened with noHW %v direct %q start %.0f", got.noHW, got.direct, got.start)
	}
	closeHW(t, c, f)
}

// The converter's stream asked for again from a byte the player lacks carries on from there, on
// the same ffmpeg; a new start makes a new stream.
func TestRemuxCarriesOn(t *testing.T) {
	fakeRemux(t, "i=0; while [ $i -lt 40000 ]; do printf '%07d\\n' $i; i=$((i+1)); done")
	r, err := startRemux("http://v", "", 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	u := "http://" + strings.TrimPrefix(r.url(), "HTTP://")
	get := func(rng string) *http.Response {
		req, _ := http.NewRequest("GET", u, nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	a := get("")
	first := make([]byte, 80000)
	io.ReadFull(a.Body, first)
	run := r.run
	a.Body.Close() // the connection broke
	b := get("bytes=80000-")
	rest, _ := io.ReadAll(b.Body)
	b.Body.Close()
	all := append(first, rest...)
	if len(all) != 320000 || r.run != run {
		t.Fatalf("%d bytes in all, want 320000 (same ffmpeg: %v)", len(all), r.run == run)
	}
	for i := 0; i < 40000; i += 777 {
		if want := []byte(strings.Repeat("0", 7-len(strconv.Itoa(i))) + strconv.Itoa(i) + "\n"); !bytes.Equal(all[8*i:8*i+8], want) {
			t.Fatalf("line %d is %q", i, all[8*i:8*i+8])
		}
	}
	if c := get("bytes=999999-"); c.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("a part never made: %s", c.Status)
	}
	r.setStart(100)
	d := get("")
	io.Copy(io.Discard, d.Body)
	d.Body.Close()
	if r.run == run {
		t.Fatal("a new start kept the old stream")
	}
}
