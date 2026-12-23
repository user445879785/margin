package main

import (
	"bufio"
	"context"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test binary plays marginplay's part when MARGIN_FAKE_PLAY names a log file: the same
// protocol (hwvideo.go), a film of MARGIN_FAKE_DUR ms that plays in real time.
func init() {
	if log := os.Getenv("MARGIN_FAKE_PLAY"); log != "" {
		fakeMarginplay(log)
		os.Exit(0)
	}
}

func fakeMarginplay(logPath string) {
	lf, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	note := func(s string) { fmt.Fprintln(lf, s) }
	note("src " + os.Args[len(os.Args)-1])
	fmt.Println("ready")
	fmt.Println("# music volume index 0 -> 15")
	if os.Getenv("MARGIN_FAKE_FAIL") == "prepare" {
		fmt.Println("error prepare: -38")
		return
	}
	dur, _ := strconv.Atoi(os.Getenv("MARGIN_FAKE_DUR"))
	fmt.Printf("prepared 1280 720 %d 5\n", dur)
	const W, H = 1920, 1200
	mirror := make([]byte, W*H*4)
	cmds := make(chan string)
	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	go func() {
		defer close(cmds)
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			if f := strings.Fields(line); len(f) == 5 && f[0] == "ui" {
				x, _ := strconv.Atoi(f[1])
				y, _ := strconv.Atoi(f[2])
				w, _ := strconv.Atoi(f[3])
				h, _ := strconv.Atoi(f[4])
				for r := 0; r < h; r++ {
					if _, err := io.ReadFull(in, mirror[((y+r)*W+x)*4:((y+r)*W+x+w)*4]); err != nil {
						return
					}
				}
			}
			cmds <- line
		}
	}()
	pos, playing := 0, false
	tick := time.NewTicker(40 * time.Millisecond)
	last := time.Now()
	for {
		select {
		case line, ok := <-cmds:
			if !ok || line == "quit" {
				note("quit")
				os.WriteFile(logPath+".ui", mirror, 0o644)
				return
			}
			note(line)
			f := strings.Fields(line)
			switch f[0] {
			case "start":
				playing = pos < dur
			case "pause":
				playing = false
			case "seek":
				pos, _ = strconv.Atoi(f[1])
			}
		case now := <-tick.C:
			if playing {
				pos += int(now.Sub(last).Milliseconds())
				if pos >= dur {
					pos, playing = dur, false
				}
			}
			last = now
			if mark := os.Getenv("MARGIN_FAKE_DIE"); mark != "" && playing && pos > 400 {
				// Android's player dying mid-film: it says it's at 0 and stopped. Once a mark file
				// (always with "always").
				if _, err := os.Stat(mark); err != nil || mark == "always" {
					if mark != "always" {
						os.WriteFile(mark, nil, 0o644)
					}
					pos, playing = 0, false
				}
			}
			p := 0
			if playing {
				p = 1
			}
			fmt.Printf("pos %d %d\n", pos, p)
		}
	}
}

type hwFake struct {
	log  string
	flag string // the media server "runs" while this file exists
}

func (f *hwFake) lines() []string {
	b, _ := os.ReadFile(f.log)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (f *hwFake) has(prefix string) bool {
	for _, l := range f.lines() {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

func mediaRunning(f *hwFake) bool {
	_, err := os.Stat(f.flag)
	return err == nil
}

// hwTestSetup puts a fake helper, a fake media server and a fake codec list in place.
func hwTestSetup(t *testing.T, env ...string) *hwFake {
	dir := t.TempDir()
	f := &hwFake{log: filepath.Join(dir, "play.log"), flag: filepath.Join(dir, "media-running")}
	setprop := filepath.Join(dir, "setprop")
	os.WriteFile(setprop, []byte("#!/bin/sh\ncase \"$1 $2\" in\n\"ctl.start media\") touch "+f.flag+";;\n\"ctl.stop media\") rm -f "+f.flag+";;\nesac\n"), 0o755)
	codecs := filepath.Join(dir, "media_codecs.xml")
	os.WriteFile(codecs, []byte(`<MediaCodecs><Decoders>
<MediaCodec name="OMX.Intel.VideoDecoder.AVC" type="video/avc"/>
<MediaCodec name="OMX.google.mpeg4.decoder" type="video/mp4v-es"/>
<MediaCodec name="OMX.google.aac.decoder" type="audio/mp4a-latm"/>
</Decoders><Encoders/></MediaCodecs>`), 0o644)
	oldCmd, oldAvail, oldGPU, oldPids, oldProp := hwCommand, hwAvailable, hwGPU, mediaServerPids, androidSetprop
	oldPath, oldFails := hwCodecsPath, hwFails
	hwCommand = func(src string) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^$", src)
		cmd.Env = append(append(os.Environ(), "MARGIN_FAKE_PLAY="+f.log), env...)
		return cmd, nil
	}
	hwAvailable = func() bool { return true }
	hwGPU = func(*console) bool { return true }
	mediaServerPids = func() []int {
		if mediaRunning(f) {
			return []int{1 << 30} // no such process: stopMediaServer's kill does nothing
		}
		return nil
	}
	androidSetprop = setprop
	hwCodecsPath, hwFails = codecs, 0
	hwCodecsMu.Lock()
	hwCodecsRead = false
	hwCodecsMu.Unlock()
	pbCfgMu.Lock()
	oldCfg := pbCfg
	pbCfg = &pbSettings{PosterCols: 5, Volume: 100}
	pbCfgMu.Unlock()
	t.Cleanup(func() {
		hwCommand, hwAvailable, hwGPU, mediaServerPids, androidSetprop = oldCmd, oldAvail, oldGPU, oldPids, oldProp
		hwCodecsPath, hwFails = oldPath, oldFails
		hwCodecsMu.Lock()
		hwCodecsRead = false
		hwCodecsMu.Unlock()
		pbCfgMu.Lock()
		pbCfg = oldCfg
		pbCfgMu.Unlock()
	})
	return f
}

func hwWait(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func mp4Probe() *videoProbe {
	return &videoProbe{w: 1280, h: 720, sar: 1, videoCodec: "h264", pixFmt: "yuv420p", format: "mov,mp4,m4a,3gp,3g2,mj2", audio: 1, audioCodec: "aac", duration: 2.5}
}

func TestHWCodecsOK(t *testing.T) {
	hwTestSetup(t)
	for _, tc := range []struct {
		mod  func(*videoProbe)
		want string
	}{
		{func(*videoProbe) {}, ""},
		{func(p *videoProbe) { p.format, p.audioCodec = "matroska,webm", "aac" }, ""},
		{func(p *videoProbe) { p.audio = -1 }, ""},
		{func(p *videoProbe) { p.videoCodec = "hevc" }, "picture in hevc"},
		{func(p *videoProbe) { p.videoCodec = "mpeg4" }, "no hardware decoder for mpeg4"},
		{func(p *videoProbe) { p.pixFmt = "yuv420p10le" }, "picture format yuv420p10le"},
		{func(p *videoProbe) { p.w, p.h = 3840, 2160 }, "picture 3840x2160"},
		{func(p *videoProbe) { p.format, p.audioCodec = "matroska,webm", "ac3" }, "sound in ac3"},
		{func(p *videoProbe) { p.format = "avi" }, "container avi"},
		{func(p *videoProbe) { p.audioCodec = "mp3" }, "no decoder for the sound (mp3)"},
	} {
		p := mp4Probe()
		tc.mod(p)
		if got := hwCodecsOK(p); got != tc.want {
			t.Errorf("%+v: %q, want %q", *p, got, tc.want)
		}
	}
	for in, want := range map[string]string{
		"http://127.0.0.1:5/t/ab/0":              "HTTP://127.0.0.1:5/t/ab/0",
		"http://127.0.0.1:5/f?p=%2Fdata%2Fa.mp4": "/data/a.mp4",
	} {
		if got := hwSource(in); got != want {
			t.Errorf("hwSource(%q) = %q, want %q", in, got, want)
		}
	}
}

// A film on the (fake) chip: placed, shown, played; the controls go to the layer above it and
// Margin's own screen stays black; pause, resume, the end, and closing stops the media server.
func TestHWVideoPlays(t *testing.T) {
	c := testConsole(t)
	f := hwTestSetup(t, "MARGIN_FAKE_DUR=2500")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	drawMu.Lock()
	c.mode, c.screenOn = modeVideo, true
	v := &videoPlayer{req: videoReq{title: "Big Buck Bunny"}, state: "probing", speed: 1, ctx: ctx, cancel: cancel, scrub: -1, loadAt: time.Now()}
	c.vid = v
	drawMu.Unlock()
	if !c.hwTry(v, mp4Probe(), "http://127.0.0.1:9/t/abc/0", "") {
		t.Fatal("the chip wasn't used")
	}
	state := func() string {
		drawMu.Lock()
		defer drawMu.Unlock()
		return v.state
	}
	hwWait(t, "playing", 3*time.Second, func() bool { return state() == "playing" })
	for _, want := range []string{"src HTTP://127.0.0.1:9/t/abc/0", "rect 0 60 1920 1080 0", "vol 1000", "start", "show"} {
		if !f.has(want) {
			t.Fatalf("the helper didn't get %q: %q", want, f.lines())
		}
	}
	if !mediaRunning(f) {
		t.Fatal("the media server isn't running while a film is on the chip")
	}
	drawMu.Lock()
	c.videoShowControls(true)
	c.videoRedraw()
	black := true
	for _, b := range c.s.buf {
		black = black && b == 0
	}
	drawMu.Unlock()
	if !black {
		t.Fatal("the controls were drawn on Margin's own screen (under the film) instead of the layer above")
	}
	hwWait(t, "controls on the layer", 2*time.Second, func() bool { return f.has("ui ") && f.has("uicrop 0 ") })
	drawMu.Lock()
	c.videoTogglePause()
	drawMu.Unlock()
	hwWait(t, "pause", 2*time.Second, func() bool { return f.has("pause") })
	time.Sleep(150 * time.Millisecond)
	if s := state(); s != "paused" {
		t.Fatalf("state %q after pause", s)
	}
	drawMu.Lock()
	c.videoTogglePause()
	drawMu.Unlock()
	hwWait(t, "the end", 5*time.Second, func() bool { return state() == "ended" })
	// What the layer holds equals the overlay laid over black (as the processor's path draws it).
	drawMu.Lock()
	c.videoRedraw()
	parts := v.overlay
	c.stopVideo()
	drawMu.Unlock()
	hwWait(t, "the helper to stop and the media server to go", 4*time.Second, func() bool { return f.has("quit") && !mediaRunning(f) })
	mirror, err := os.ReadFile(f.log + ".ui")
	if err != nil {
		t.Fatal(err)
	}
	s := newScreen(nil, 1920, 1200, 7680, 32, bitfield{16, 8, 0}, bitfield{8, 8, 0}, bitfield{0, 8, 0}, Rot90)
	for _, p := range parts {
		blendPart(s, p, false)
	}
	ws := words(s.buf)
	for i, px := range ws {
		r, g, b := byte(px>>16), byte(px>>8), byte(px)
		if mirror[4*i] != r || mirror[4*i+1] != g || mirror[4*i+2] != b {
			t.Fatalf("controls layer differs at x %d y %d: %v, want %d %d %d", i%1920, i/1920, mirror[4*i:4*i+4], r, g, b)
		}
	}
}

// A film the chip can't open goes to the processor, and the media server is stopped again.
func TestHWVideoFailsToProcessor(t *testing.T) {
	c := testConsole(t)
	f := hwTestSetup(t, "MARGIN_FAKE_FAIL=prepare")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	drawMu.Lock()
	c.mode, c.screenOn = modeVideo, true
	v := &videoPlayer{state: "probing", speed: 1, ctx: ctx, cancel: cancel, scrub: -1, loadAt: time.Now()}
	c.vid = v
	drawMu.Unlock()
	if c.hwTry(v, mp4Probe(), "http://127.0.0.1:9/t/abc/0", "") {
		t.Fatal("a film the chip couldn't open was taken as playing")
	}
	if hwFails != 1 || mediaRunning(f) {
		t.Fatalf("fails %d, media server running %v", hwFails, mediaRunning(f))
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	if v.hw != nil {
		t.Fatal("v.hw left set")
	}
	// And films the chip doesn't play never start it.
	p := mp4Probe()
	p.videoCodec = "hevc"
	var once sync.Once
	if why := c.hwEligible(v, p, ""); why == "" {
		once.Do(func() { t.Fatal("hevc taken for the chip") })
	}
	c.vid = nil
}

// fakeCtlGPU stands for marginsf's controls layer (commands 11-13).
type fakeCtlGPU struct {
	mu        sync.Mutex
	mirror    []byte
	shown     image.Rectangle
	shows     int
	offs      int
	lastWhole []byte // the picture when it was last turned off
}

func (g *fakeCtlGPU) images() (old, nu []byte)        { return nil, nil }
func (g *fakeCtlGPU) load() error                     { return nil }
func (g *fakeCtlGPU) frame(q []quad, last bool) error { return nil }
func (g *fakeCtlGPU) close()                          {}
func (g *fakeCtlGPU) controls(x, y, w, h int, pix []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.mirror == nil {
		g.mirror = make([]byte, 1920*1200*4)
	}
	for r := 0; r < h; r++ {
		copy(g.mirror[((y+r)*1920+x)*4:((y+r)*1920+x+w)*4], pix[r*w*4:(r+1)*w*4])
	}
	return nil
}
func (g *fakeCtlGPU) controlsShow(r image.Rectangle) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.shown = r
	g.shows++
	return nil
}
func (g *fakeCtlGPU) controlsOff() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.offs++
	if g.mirror != nil {
		g.lastWhole = g.mirror
	}
	g.mirror, g.shown = nil, image.Rectangle{}
	return nil
}

// With Margin's GPU helper there, the controls over a chip film go to its layer (not to
// marginplay, which can't draw them on the tablet), and the layer goes when the film closes.
func TestHWControlsOnGPULayer(t *testing.T) {
	c := testConsole(t)
	f := hwTestSetup(t, "MARGIN_FAKE_DUR=2500")
	g := &fakeCtlGPU{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	drawMu.Lock()
	c.gpu = g
	c.mode, c.screenOn = modeVideo, true
	v := &videoPlayer{req: videoReq{title: "Big Buck Bunny"}, state: "probing", speed: 1, ctx: ctx, cancel: cancel, scrub: -1, loadAt: time.Now()}
	c.vid = v
	drawMu.Unlock()
	t.Cleanup(func() { drawMu.Lock(); c.gpu = nil; drawMu.Unlock() })
	if !c.hwTry(v, mp4Probe(), "http://127.0.0.1:9/t/abc/0", "") {
		t.Fatal("the chip wasn't used")
	}
	hwWait(t, "playing", 3*time.Second, func() bool { drawMu.Lock(); defer drawMu.Unlock(); return v.state == "playing" })
	drawMu.Lock()
	c.videoShowControls(true)
	c.videoRedraw()
	parts := v.overlay
	drawMu.Unlock()
	hwWait(t, "controls shown on the GPU layer", 2*time.Second, func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.shows > 0 && !g.shown.Empty()
	})
	if f.has("ui ") {
		t.Fatal("controls were sent to marginplay too")
	}
	drawMu.Lock()
	c.stopVideo()
	drawMu.Unlock()
	hwWait(t, "the layer to go", 3*time.Second, func() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.offs >= 2 })
	s := newScreen(nil, 1920, 1200, 7680, 32, bitfield{16, 8, 0}, bitfield{8, 8, 0}, bitfield{0, 8, 0}, Rot90)
	for _, p := range parts {
		blendPart(s, p, false)
	}
	g.mu.Lock()
	mirror := g.lastWhole
	g.mu.Unlock()
	for i, px := range words(s.buf) {
		r, gg, b := byte(px>>16), byte(px>>8), byte(px)
		if mirror[4*i] != r || mirror[4*i+1] != gg || mirror[4*i+2] != b {
			t.Fatalf("GPU controls layer differs at x %d y %d: %v, want %d %d %d", i%1920, i/1920, mirror[4*i:4*i+4], r, gg, b)
		}
	}
}
