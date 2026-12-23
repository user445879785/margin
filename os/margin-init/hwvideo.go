package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"math"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Films on the tablet's video chip (2026-12-04; user: Android played 1080p smoothly, "use the
// same way Android does"). Android's own media player (mediaserver: stagefright, the chip's
// decoder through OMX, AudioFlinger for the sound) decodes the film and shows it on a
// SurfaceFlinger layer the display hardware scales: the processor hardly works. marginplay
// (os/margin-gl/marginplay.cpp) drives it and stays running; this file is Playbox's side.
//
// Layers, bottom to top: Margin's screen (marginsf, 0x40000001, black under the film), the
// film (0x40000002), Margin's controls, timeline, subtitles and spinner (0x40000003, RGBA,
// sent only where they change and cropped to what shows). Touches still come to Margin.
//
// Used when: Playbox > Settings > Play films on the video chip is on, Margin draws with the GPU
// (SurfaceFlinger runs; without it nothing reaches the panel), the film's picture and sound are
// ones the chip and stagefright read (media_codecs.xml, hwCodecsOK), one stream carries both
// (not YouTube's separate sound), speed 1. Anything that fails goes to the processor
// (ffmpeg) where it was. Android's media server runs only while such a film is open: idle, it
// holds the sound chip and stalls Margin's own sound (sound_media.go).

// hwCommand makes the helper's command (hwplay_linux.go); tests replace it.
var hwCommand = hwHelperCommand

// hwFrame stands for "a picture is on screen" (v.frame != nil) while the chip shows it.
var hwFrame = []byte{}

// hwPrepareFile / hwPrepareStream: how long the chip may take to open a film.
var (
	hwPrepareFile   = 30 * time.Second
	hwPrepareStream = 90 * time.Second
)

// hwAvailable: the tablet (Android's linker is there); tests replace it.
var hwAvailable = func() bool {
	_, err := os.Stat("/system/bin/linker")
	return err == nil
}

// hwGPU: Margin draws through SurfaceFlinger (without it nothing the chip shows reaches the
// panel); tests replace it.
var hwGPU = func(c *console) bool { return c.gpu != nil }

// hwFails counts failures this run; after 3 the chip isn't tried again until a restart.
var hwFails int

type hwPlayer struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	qmu     sync.Mutex // the queue for the helper (send, sendUI, writeLoop)
	queue   []hwItem
	uiLeft  int    // pictures of the controls queued or being written
	uiLate  bool   // a newer one waits for them (hwSend)
	again   func() // sends it, once they are out
	qclosed bool
	poke    chan struct{}
	wdone   chan struct{}
	remux   *hwRemux   // the sound converted (hwremux.go): positions count from base
	ctl     hwControls // where the controls are drawn (marginsf's layer); nil: the helper's own
	ctlErr  bool       // (writeLoop) a call to it failed: said once
	base    float64
	gen     int  // under drawMu: bumped by each restart of a converted stream (hwRemuxSeek)
	leaving bool // under drawMu: being replaced (hwRemuxSeek): its reports are ignored
	lines   chan string
	exited  chan struct{}
	notes   lineRing
	vw, vh  int
	dur     float64
	stream  bool
	once    sync.Once

	// Under drawMu.
	shown           bool
	pos             float64
	playing         bool
	posAt, lastMove time.Time
	lastPos         float64
	target          float64
	seekAt          time.Time
	keepPaused      bool
	notPlaying      int
	ui, sent        []byte    // the controls layer (native landscape, RGBA premultiplied): composed, and as the helper has it
	ink             [][2]int  // per native row, the columns holding ink
	pend            [][2]int  // per native row, the columns where sent may differ from ui
	parts           []*ovPart // what ui was composed from: only rows of parts that changed are composed again
	flip            bool      // ui is composed turned half a turn
	crop            image.Rectangle
	cropSent        bool
}

// Everything for the helper goes through a queue that one goroutine writes (writeLoop): the
// screen's lock never waits on the pipe. (2026-12-04, user: after a drag through the film
// nothing answered for 10 s: Android's player can block a command for as long as the torrent
// takes to bring the data, and with it the helper's reading, the pipe, and every send made
// under drawMu.) A newer volume or seek replaces one still waiting. The controls never pile up:
// while a picture of them is on its way the next waits, and only the latest goes (hwSend), so
// they stay at the finger however slow the way to the graphics chip is.

// send queues one command line for the helper.
func (h *hwPlayer) send(format string, a ...any) error {
	line := fmt.Sprintf(format+"\n", a...)
	h.qmu.Lock()
	if h.qclosed {
		h.qmu.Unlock()
		return errors.New("the helper is closing")
	}
	if word, _, _ := strings.Cut(line, " "); word == "vol" || word == "seek" {
		for i, q := range h.queue {
			if !q.ui && strings.HasPrefix(string(q.b), word+" ") {
				h.queue = append(h.queue[:i], h.queue[i+1:]...)
				break
			}
		}
	}
	h.queue = append(h.queue, hwItem{b: []byte(line)})
	h.qmu.Unlock()
	h.wake()
	return nil
}

// sendUI queues a rectangle of the controls layer.
func (h *hwPlayer) sendUI(x, y, w, hh, W int, pix []byte) error {
	if d := h.ctl; d != nil {
		buf := make([]byte, 0, w*hh*4)
		for r := y; r < y+hh; r++ {
			buf = append(buf, pix[(r*W+x)*4:(r*W+x+w)*4]...)
		}
		h.queueCtl(func() error { return d.controls(x, y, w, hh, buf) }, true, false)
		return nil
	}
	buf := make([]byte, 0, 32+w*hh*4)
	buf = fmt.Appendf(buf, "ui %d %d %d %d\n", x, y, w, hh)
	for r := y; r < y+hh; r++ {
		buf = append(buf, pix[(r*W+x)*4:(r*W+x+w)*4]...)
	}
	return h.queueUI(buf)
}

// queueUI queues a whole "ui" command: its line, then its pixels.
func (h *hwPlayer) queueUI(buf []byte) error {
	h.qmu.Lock()
	if h.qclosed {
		h.qmu.Unlock()
		return errors.New("the helper is closing")
	}
	h.queue = append(h.queue, hwItem{b: buf, ui: true})
	h.uiLeft++
	h.qmu.Unlock()
	h.wake()
	return nil
}

type hwItem struct {
	b    []byte
	ui   bool
	fn   func() error // instead of b: a call to the controls' layer (h.ctl)
	show bool         // fn shows the layer (a newer one replaces it while waiting)
}

// hwControls draws the controls over a film on a layer above the film's (marginsf.cpp,
// commands 11-13): marginplay can't (2026-12-05, bridge order 0006: gralloc refused its
// buffers and its eglInitialize crashed). sfGPU is one.
type hwControls interface {
	controls(x, y, w, h int, pix []byte) error // a rectangle of the picture, RGBA premultiplied
	controlsShow(r image.Rectangle) error      // post the picture, showing r (empty: hide)
	controlsOff() error                        // hide it and free its picture
}

// queueCtl queues a call to the controls' layer, in order with the rest.
func (h *hwPlayer) queueCtl(fn func() error, ui, show bool) {
	h.qmu.Lock()
	if h.qclosed {
		h.qmu.Unlock()
		return
	}
	if show {
		for i, q := range h.queue {
			if q.show {
				h.queue = append(h.queue[:i], h.queue[i+1:]...)
				h.uiLeft--
				break
			}
		}
	}
	h.queue = append(h.queue, hwItem{fn: fn, ui: ui, show: show})
	if ui || show {
		h.uiLeft++
	}
	h.qmu.Unlock()
	h.wake()
}

func (h *hwPlayer) wake() {
	select {
	case h.poke <- struct{}{}:
	default:
	}
}

// writeLoop writes the queue to the helper, in order, until close.
func (h *hwPlayer) writeLoop() {
	defer close(h.wdone)
	for {
		h.qmu.Lock()
		q := h.queue
		h.queue = nil
		closing := h.qclosed
		h.qmu.Unlock()
		for _, it := range q {
			if it.fn != nil {
				if err := it.fn(); err != nil && !h.ctlErr {
					h.ctlErr = true // once a film: it would say so at every change
					log.Printf("playbox: controls layer: %v", err)
				}
			} else if _, err := h.in.Write(it.b); err != nil {
				return
			}
			if it.ui || it.show {
				h.uiDone()
			}
		}
		if len(q) > 0 {
			continue
		}
		if closing {
			return
		}
		<-h.poke
	}
}

// uiDone: a picture of the controls is out; with none left, the one that waited goes.
func (h *hwPlayer) uiDone() {
	h.qmu.Lock()
	h.uiLeft--
	var again func()
	if h.uiLeft == 0 && h.uiLate {
		h.uiLate, again = false, h.again
	}
	h.qmu.Unlock()
	if again != nil {
		go again() // takes drawMu, whose holder may be waiting for this queue to close
	}
}

// uiBusy: a picture of the controls is still on its way; again is called when it's out.
func (h *hwPlayer) uiBusy(again func()) bool {
	h.qmu.Lock()
	defer h.qmu.Unlock()
	if h.uiLeft > 0 {
		h.uiLate, h.again = true, again
		return true
	}
	return false
}

// close stops the helper (the layers go with it).
func (h *hwPlayer) close() {
	h.once.Do(func() {
		h.send("quit")
		h.qmu.Lock()
		h.qclosed = true
		h.qmu.Unlock()
		h.wake()
		select {
		case <-h.wdone:
		case <-time.After(2 * time.Second): // stuck in a write: closing the pipe ends it
		}
		h.in.Close()
		select {
		case <-h.exited:
		case <-time.After(2 * time.Second):
			if h.cmd.Process != nil {
				h.cmd.Process.Kill()
			}
			<-h.exited
		}
		h.qmu.Lock()
		rx := h.remux
		h.remux = nil
		h.qmu.Unlock()
		if rx != nil {
			rx.close()
		}
	})
}

// startHW starts the helper on src (a file, or an address with its scheme in capitals).
func startHW(src string) (*hwPlayer, error) {
	cmd, err := hwCommand(src)
	if err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h := &hwPlayer{cmd: cmd, in: in, lines: make(chan string, 64), exited: make(chan struct{}), stream: strings.Contains(src, "://"),
		poke: make(chan struct{}, 1), wdone: make(chan struct{})}
	go h.writeLoop()
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			h.lines <- sc.Text()
		}
		close(h.lines)
	}()
	go func() {
		cmd.Wait()
		close(h.exited)
	}()
	return h, nil
}

// waitPrepared reads the helper's lines until the film is open.
func (h *hwPlayer) waitPrepared(ctx context.Context, limit time.Duration) error {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("it took more than %s to open the film", limit)
		case line, ok := <-h.lines:
			if !ok {
				return fmt.Errorf("the helper stopped (%s)", h.notes.last())
			}
			word, rest, _ := strings.Cut(line, " ")
			switch word {
			case "prepared":
				f := strings.Fields(rest)
				if len(f) >= 3 {
					h.vw, _ = strconv.Atoi(f[0])
					h.vh, _ = strconv.Atoi(f[1])
					d, _ := strconv.Atoi(f[2])
					h.dur = float64(d) / 1000
				}
				log.Printf("playbox: video chip opened the film: %s", rest)
				return nil
			case "error":
				return errors.New(rest)
			case "#":
				h.notes.add(rest)
				log.Printf("playbox: video chip: %s", rest)
			}
		}
	}
}

// --- media server -------------------------------------------------------------------------

// Films on the chip that use the media server. Counted at once (hwMediaDone under drawMu);
// stopping the server (seconds) is done after, by hwMediaIdle, which looks at the count again
// under hwMediaMu: a film opened meanwhile keeps it.
var (
	hwMediaMu    sync.Mutex
	hwMediaUsers atomic.Int32
)

// hwMediaAcquire makes sure Android's media server runs while a film is on the chip.
func hwMediaAcquire() error {
	hwMediaUsers.Add(1)
	hwMediaMu.Lock()
	defer hwMediaMu.Unlock()
	if len(mediaServerPids()) > 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	out, err := exec.CommandContext(ctx, androidSetprop, "ctl.start", "media").CombinedOutput()
	cancel()
	if err != nil {
		hwMediaUsers.Add(-1)
		return fmt.Errorf("starting Android's media server: %v %s", err, lastLines(string(out), 1))
	}
	for i := 0; i < 50 && len(mediaServerPids()) == 0; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if len(mediaServerPids()) == 0 {
		hwMediaUsers.Add(-1)
		return errors.New("Android's media server didn't start")
	}
	time.Sleep(time.Second) // its services register
	btMediaStarted()        // earbuds connected: its audio policy must hear about them again
	return nil
}

// hwMediaDone: a film on the chip closed (quick: callable under drawMu).
func hwMediaDone() { hwMediaUsers.Add(-1) }

// hwMediaIdle stops the media server if no film uses it: after the last film on the chip, and
// before Margin's own sound starts (its idle stream stalls the sound chip).
func hwMediaIdle() {
	hwMediaMu.Lock()
	defer hwMediaMu.Unlock()
	if hwMediaUsers.Load() <= 0 && len(mediaServerPids()) > 0 {
		stopMediaServer()
	}
}

// --- what the chip plays ------------------------------------------------------------------

var (
	hwCodecsPath = "/system/etc/media_codecs.xml"
	hwCodecsMu   sync.Mutex
	hwCodecsRead bool
	hwDecoders   map[string]bool // mime type → a decoder is there (true: a hardware one)
)

// hwDecoderFor reads media_codecs.xml once: the decoders Android has, by mime type.
func hwDecoderFor(mime string) (have, hard bool) {
	hwCodecsMu.Lock()
	defer hwCodecsMu.Unlock()
	if !hwCodecsRead {
		hwCodecsRead = true
		hwDecoders = map[string]bool{}
		if b, err := os.ReadFile(hwCodecsPath); err == nil {
			var doc struct {
				Decoders []struct {
					Name string `xml:"name,attr"`
					Type string `xml:"type,attr"`
				} `xml:"Decoders>MediaCodec"`
			}
			if xml.Unmarshal(b, &doc) == nil {
				for _, d := range doc.Decoders {
					hw := !strings.HasPrefix(d.Name, "OMX.google.")
					hwDecoders[d.Type] = hwDecoders[d.Type] || hw
				}
			}
		}
		if len(hwDecoders) == 0 { // unreadable: Android 4.2 on this chip has these for sure
			hwDecoders = map[string]bool{"video/avc": true, "audio/mp4a-latm": false, "audio/mpeg": false}
		}
		log.Printf("playbox: video chip decoders: %v", hwDecoders)
	}
	hard, have = hwDecoders[mime]
	return have, hard
}

var hwVideoMimes = map[string]string{"h264": "video/avc", "mpeg4": "video/mp4v-es", "h263": "video/3gpp", "vp8": "video/x-vnd.on2.vp8"}

// hwFormats: the containers stagefright (Android 4.2) reads, and the sounds it reads in each.
var hwFormats = []struct {
	name   string
	sounds []string
}{
	{"mp4", []string{"aac", "mp3", "amr_nb", "amr_wb"}},
	{"mov", []string{"aac", "mp3", "amr_nb", "amr_wb"}},
	{"matroska", []string{"aac", "vorbis"}},
	{"webm", []string{"vorbis"}},
	{"mpegts", []string{"aac", "mp3"}},
}

var hwSoundMimes = map[string]string{"aac": "audio/mp4a-latm", "mp3": "audio/mpeg", "vorbis": "audio/vorbis", "amr_nb": "audio/3gpp", "amr_wb": "audio/amr-wb"}

// hwCodecsOK says why the chip can't play p as it is ("" = it can).
func hwCodecsOK(p *videoProbe) string {
	if why := hwPictureOK(p); why != "" {
		return why
	}
	return hwSoundOK(p)
}

// hwPictureOK says why the chip can't decode p's picture ("" = it can).
func hwPictureOK(p *videoProbe) string {
	mime := hwVideoMimes[p.videoCodec]
	if mime == "" {
		return "picture in " + p.videoCodec
	}
	if _, hard := hwDecoderFor(mime); !hard {
		return "no hardware decoder for " + p.videoCodec
	}
	if p.pixFmt != "" && p.pixFmt != "yuv420p" && p.pixFmt != "yuvj420p" {
		return "picture format " + p.pixFmt
	}
	if p.w*p.h > 1920*1088 {
		return fmt.Sprintf("picture %dx%d", p.w, p.h)
	}
	return ""
}

// hwSoundOK says why Android's player can't take p's container or sound ("" = it can).
func hwSoundOK(p *videoProbe) string {
	var sounds []string
	for _, f := range hwFormats {
		for _, n := range strings.Split(p.format, ",") {
			if n == f.name { // "matroska,webm": the sounds of either
				sounds = append(sounds, f.sounds...)
			}
		}
	}
	if sounds == nil {
		return "container " + p.format
	}
	if p.audio >= 0 {
		ok := false
		for _, s := range sounds {
			ok = ok || s == p.audioCodec
		}
		if !ok {
			return "sound in " + p.audioCodec
		}
		if have, _ := hwDecoderFor(hwSoundMimes[p.audioCodec]); !have {
			return "no decoder for the sound (" + p.audioCodec + ")"
		}
	}
	return ""
}

// hwEligible says why the film can't go to the chip as it is ("" = it can). Caller holds
// drawMu.
func (c *console) hwEligible(v *videoPlayer, p *videoProbe, audioURL string) string {
	if why := c.hwEligibleBase(v); why != "" {
		return why
	}
	if audioURL != "" {
		return "the sound is a stream of its own"
	}
	if v.req.audioPick > 0 {
		return "a sound track was picked" // Android's player takes the first by itself
	}
	return hwCodecsOK(p)
}

// hwRemuxable: the chip decodes the picture, and only the sound (its codec, its container, or
// a stream of its own) needs ffmpeg (hwremux.go). Caller holds drawMu.
func (c *console) hwRemuxable(v *videoPlayer, p *videoProbe) bool {
	return hwRemuxOn && c.hwEligibleBase(v) == "" && hwPictureOK(p) == ""
}

// hwRemuxOn: films whose sound Android can't play go to the chip with the sound converted.
var hwRemuxOn = true

// hwEligibleBase: the reasons that keep any film off the chip ("" = none).
func (c *console) hwEligibleBase(v *videoPlayer) string {
	switch {
	case v.req.noHW:
		return "the processor was picked in the player's settings"
	case pbSettingsNow().NoHardware && !btConnected():
		return "turned off in Playbox's settings"
	case !hwAvailable():
		return "not on the tablet"
	case !hwGPU(c):
		return "Draw With the GPU is off"
	case hwFails >= 3:
		return "it failed 3 times since Margin started"
	case v.speed != 1:
		return "speed " + strconv.FormatFloat(v.speed, 'g', -1, 64)
	}
	return ""
}

// hwSource is what the helper opens: a file, or the media server's address with its scheme in
// capitals (mediaserver's permission check reads "http://" only in small letters).
func hwSource(u string) string {
	if pu, err := url.Parse(u); err == nil && pu.Path == "/f" && pu.Query().Get("p") != "" {
		return pu.Query().Get("p")
	}
	if rest, ok := strings.CutPrefix(u, "http://"); ok {
		return "HTTP://" + rest
	}
	return u
}

// hwTry plays the film on the chip if it can; true = handled (playing, or the player closed
// meanwhile), false = carry on with the processor. Called without drawMu.
func (c *console) hwTry(v *videoPlayer, p *videoProbe, u, audioURL string) bool {
	drawMu.Lock()
	why := c.hwEligible(v, p, audioURL)
	remux := why != "" && c.hwRemuxable(v, p)
	if remux {
		log.Printf("playbox: on the video chip with the sound converted (%s)", why)
		why = ""
	}
	if p.duration > 0 && v.pos > p.duration-10 {
		v.pos = 0
	}
	start := v.pos
	if why == "" && v.startAt.IsZero() {
		v.startAt = time.Now()
	}
	if why == "" && c.vid == v {
		v.msg = "Opening on the video chip…"
		c.videoRedraw()
	}
	drawMu.Unlock()
	if why != "" {
		log.Printf("playbox: on the processor: %s", why)
		return false
	}
	var rx *hwRemux
	failed := func(err error, h *hwPlayer) bool {
		if h != nil {
			h.close()
		}
		if rx != nil {
			rx.close()
		}
		hwMediaDone()
		hwMediaIdle()
		if v.ctx.Err() != nil {
			return true
		}
		hwFails++
		log.Printf("playbox: the video chip couldn't open the film (%v): on the processor", err)
		drawMu.Lock()
		if c.vid == v {
			v.msg = ""
			c.toastVideo("Video chip: " + err.Error() + ". Playing on the processor.")
		}
		drawMu.Unlock()
		return false
	}
	if err := hwMediaAcquire(); err != nil {
		hwFails++
		log.Printf("playbox: video chip: %v", err)
		return false
	}
	src := hwSource(u)
	if remux {
		var err error
		if rx, err = startRemux(u, audioURL, p.audio, start); err != nil {
			return failed(err, nil)
		}
		src = rx.url()
	}
	h, err := startHW(src)
	if err != nil {
		return failed(err, nil)
	}
	if rx != nil {
		h.remux, h.base = rx, start
		h.pos, h.lastPos = start, start // its stream starts there: no going there again (it opened twice)
	}
	limit := hwPrepareFile
	if h.stream {
		limit = hwPrepareStream
	}
	t0 := time.Now()
	if err := h.waitPrepared(v.ctx, limit); err != nil {
		return failed(err, h)
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	if c.vid != v || v.ctx.Err() != nil {
		hwMediaDone()
		go func() { h.close(); hwMediaIdle() }()
		return true
	}
	hwFails = 0 // it works: earlier failures were those films'
	how := "as it is"
	if rx != nil {
		how = "sound converted to AAC"
	}
	log.Printf("playbox: on the video chip: %s %dx%d, %s, %s, opened in %.1f s", p.videoCodec, h.vw, h.vh, p.format, how, time.Since(t0).Seconds())
	v.url, v.audioURL, v.probe = u, audioURL, p
	if p.duration <= 0 && h.dur > 0 && rx == nil {
		p.duration = h.dur
	}
	v.pos = start
	if d, ok := c.gpu.(hwControls); ok { // the controls go to Margin's GPU helper's own layer
		h.ctl = d
	}
	v.hw, v.frame, v.fw, v.fh, v.msg, v.overlay, v.ovKey = h, hwFrame, 0, 0, "", nil, ""
	// Margin's own screen goes black under the film (the letterbox bands are it).
	if s := c.s; !v.mini {
		clear(s.buf)
		s.markRows(0, s.fbH-1)
		if err := s.FlushFrame(); err != nil {
			log.Printf("flush: %v", err)
		}
	}
	c.hwPlace(v)
	h.send("vol %d", min(pbSettingsNow().Volume, 100)*10)
	c.hwStart(v.pos, false)
	go c.hwEvents(v, h)
	c.hwSync(v)
	c.videoRedraw()
	return true
}

// hwPlace puts the film's layer: as large as fits the panel, centred, the film's own shape.
// Caller holds drawMu.
func (c *console) hwPlace(v *videoPlayer) {
	h, p := v.hw, v.probe
	W, H := c.s.fbW, c.s.fbH
	vw, vh := float64(h.vw), float64(h.vh)
	if vw <= 0 || vh <= 0 {
		vw, vh = float64(p.w), float64(p.h)
	}
	if p.sar > 0 {
		vw *= p.sar
	}
	if vw <= 0 || vh <= 0 {
		vw, vh = 16, 9
	}
	if v.mini {
		c.hwPlaceMini(v, vw, vh)
		return
	}
	bw, bh := c.videoFilmBox()
	lw, lh := bw, int(float64(bw)*vh/vw)
	if lh > bh {
		lw, lh = int(float64(bh)*vw/vh), bh
	}
	lw, lh = lw&^1, lh&^1
	at := c.videoFilmAt(lw, lh)
	flip := 0
	x, y := at.X, at.Y
	if pbSettingsNow().Flip {
		flip = 1
		x, y = W-at.X-lw, H-at.Y-lh // turned half a turn: the place turns too
	}
	h.send("rect %d %d %d %d %d", x, y, lw, lh, flip)
}

// hwStart goes to t seconds and plays (or stays paused there). Caller holds drawMu.
func (c *console) hwStart(t float64, keepPaused bool) {
	v := c.vid
	h := v.hw
	if math.Abs(t-h.pos) > 0.5 || v.state == "ended" || t < 0.5 && h.pos > 1 {
		if h.rx() != nil { // a stream can't seek: a new one from there
			c.hwRemuxSeek(v, t, keepPaused)
			return
		}
		h.send("seek %d", int(t*1000))
	}
	if keepPaused {
		h.send("pause")
	} else {
		h.send("start")
	}
	h.target, h.seekAt, h.keepPaused, h.notPlaying = t, time.Now(), keepPaused, 0
	v.pos, v.state = t, "seeking"
}

// hwEvents follows the helper: where the film is, and whether it stopped.
func (c *console) hwEvents(v *videoPlayer, h *hwPlayer) {
	for line := range h.lines {
		word, rest, _ := strings.Cut(line, " ")
		switch word {
		case "pos":
			f := strings.Fields(rest)
			if len(f) < 2 {
				continue
			}
			ms, _ := strconv.Atoi(f[0])
			drawMu.Lock()
			if c.vid == v && v.hw == h && !h.leaving {
				c.hwPos(v, h.base+float64(ms)/1000, f[1] == "1")
			}
			drawMu.Unlock()
		case "error":
			drawMu.Lock()
			if c.vid == v && v.hw == h && !h.leaving {
				c.hwLost(v, rest)
			}
			drawMu.Unlock()
		case "#":
			h.notes.add(rest)
			log.Printf("playbox: video chip: %s", rest)
		}
	}
	drawMu.Lock()
	if c.vid == v && v.hw == h && !h.leaving {
		c.hwLost(v, "the helper stopped ("+h.notes.last()+")")
	}
	drawMu.Unlock()
}

// hwPos takes a position from the helper. Caller holds drawMu.
func (c *console) hwPos(v *videoPlayer, pos float64, playing bool) {
	h := v.hw
	now := time.Now()
	h.pos, h.playing, h.posAt = pos, playing, now
	if math.Abs(pos-h.lastPos) > 0.05 {
		h.lastMove, h.lastPos = now, pos
	}
	moving := now.Sub(h.lastMove) < 600*time.Millisecond
	switch v.state {
	case "seeking", "starting":
		// Android's seekTo lands on the keyframe before the target, which in a film can be
		// several seconds early: anything from 12 s before to 2 s after counts, once the
		// helper has had a moment to take the seek (so the old position isn't taken for it).
		// A film playing again 1.5 s after the seek counts whatever position it reports (a
		// converted stream's helper can count from elsewhere: the player stayed on "seeking",
		// its spinner and buttons stuck over a playing film until pause and play, 2026-12-11).
		since := now.Sub(h.seekAt)
		near := pos > h.target-12 && pos < h.target+2 && since > 400*time.Millisecond
		if h.keepPaused && near || !h.keepPaused && near && moving ||
			!h.keepPaused && playing && moving && since > 1500*time.Millisecond ||
			since > 20*time.Second && (moving || h.keepPaused) {
			v.state, v.pos = "playing", pos
			if h.keepPaused {
				v.state = "paused"
			}
			c.videoSeekDone(v)
			c.videoRedraw()
		}
	case "playing":
		dur := v.probe.duration
		if !playing && pos < v.pos-3 {
			// A player that died says 0: taken for the place, the film started over and that was
			// kept for Continue Watching.
			pos = v.pos
		}
		v.pos = pos
		if !playing {
			h.notPlaying++
			if h.notPlaying >= 3 {
				if dur <= 0 || pos >= dur-3 {
					c.videoEnded()
					c.videoRedraw()
				} else {
					c.hwLost(v, "the video chip stopped at "+clockText(pos))
				}
			}
			return
		}
		h.notPlaying = 0
		if now.Sub(h.lastMove) > 2500*time.Millisecond { // waiting for the film's data
			h.target, h.seekAt, h.keepPaused = pos, now, false
			v.state = "seeking"
			c.videoRedraw()
		}
	case "paused":
		if pos >= v.pos-3 {
			v.pos = pos
		}
	}
	if time.Since(v.lastSave) > 10*time.Second && v.state == "playing" {
		c.videoSavePos()
	}
}

// hwTick: called by the player's ticker. The position between the helper's reports, the
// controls redrawn when what they show changed, and the layers hidden whenever the player
// isn't what's on screen (the lock screen, the screen off). Caller holds drawMu.
func (c *console) hwTick(v *videoPlayer) {
	h := v.hw
	c.hwSync(v)
	if why := hwStuck(v); why != "" {
		c.hwLost(v, why)
		return
	}
	if v.state == "playing" && h.playing && !h.posAt.IsZero() {
		v.pos = h.pos + min(time.Since(h.posAt).Seconds(), 0.5)
	}
	if v.mini {
		if v.ovKey != "mini|"+c.miniKey() {
			c.videoMiniDraw()
		}
	} else if v.state != "seeking" && v.state != "starting" && c.videoOverlayKey() != v.ovKey {
		c.videoRedraw()
	}
}

// hwSync shows or hides the layers. Caller holds drawMu.
func (c *console) hwSync(v *videoPlayer) {
	h := v.hw
	vis := (c.mode == modeVideo || v.mini && c.mode == modePlaybox) && c.screenOn && !c.locked && c.pinMode == "" && c.alarm == ""
	if vis == h.shown {
		return
	}
	h.shown, h.cropSent = vis, false
	if vis {
		h.send("show")
		c.hwSend(v)
	} else {
		h.send("hide")
		if d := h.ctl; d != nil {
			h.queueCtl(func() error { return d.controlsShow(image.Rectangle{}) }, false, true)
		}
	}
}

// hwStuckAfter: a film with no news from the chip this long is opened again.
var hwStuckAfter = 25 * time.Second

// hwStuck says why the film is taken for stuck ("" = it isn't). A torrent may wait for its data
// as long as it needs. Caller holds drawMu.
func hwStuck(v *videoPlayer) string {
	h := v.hw
	if h.leaving || v.req.job != nil || v.req.src != nil || h.seekAt.IsZero() || time.Since(h.seekAt) < hwStuckAfter {
		return ""
	}
	switch {
	case v.state == "seeking" && !h.keepPaused && time.Since(h.lastMove) > hwStuckAfter:
		return "nothing moved for " + hwStuckAfter.String()
	case v.state == "playing" && time.Since(h.posAt) > hwStuckAfter:
		return "no word from the video chip for " + hwStuckAfter.String()
	}
	return ""
}

// hwTriesMax: how often in a row a film is opened again on the chip.
const hwTriesMax = 3

// hwLost: the chip's player stopped mid-film. It's opened again on the chip where the film was
// (2026-12-23, the user's video stopped after 10 minutes and went to the processor, where it
// lagged; closing it and opening it again played fine): only a film that keeps failing goes to
// the processor. Caller holds drawMu.
func (c *console) hwLost(v *videoPlayer, why string) {
	h := v.hw
	if time.Since(v.hwLostAt) > 2*time.Minute {
		v.hwTries = 0
	}
	if v.hwTries >= hwTriesMax || v.speed != 1 || v.state == "ended" {
		c.hwFallback(v, why)
		return
	}
	v.hwTries++
	v.hwLostAt = time.Now()
	try, paused := v.hwTries, v.state == "paused"
	log.Printf("playbox: video chip: %s: opening it again from %s (try %d)", why, clockText(v.pos), try)
	wasMini := v.mini
	h.ctlOff()
	v.hw, v.frame, v.overlay, v.ovKey = nil, nil, nil, ""
	v.state, v.loadAt = "starting", time.Now()
	v.pos = max(v.pos-2, 0) // a moment again, rather than a moment missed
	c.videoSavePos()
	if !wasMini {
		c.videoRedraw()
	}
	p, u, au := v.probe, v.url, v.audioURL
	hwMediaDone()
	go func() {
		h.close()
		if try > 1 { // Android's media server itself may be stuck: a new one
			stopMediaServer()
		}
		if v.ctx.Err() != nil {
			hwMediaIdle()
			return
		}
		ok := c.hwTry(v, p, u, au)
		drawMu.Lock()
		defer drawMu.Unlock()
		switch {
		case c.vid != v:
		case !ok:
			c.hwToProcessor(v)
		case paused && v.hw != nil:
			v.hw.send("pause")
			v.hw.keepPaused = true
		}
	}()
}

// hwToProcessor plays the film on the processor from where it was. YouTube's 1080p is too much
// for it: 480p then. Caller holds drawMu.
func (c *console) hwToProcessor(v *videoPlayer) {
	v.hw = nil
	if v.mini { // only the chip floats over the pages
		v.mini, c.mode = false, modeVideo
	}
	if v.req.prepare != nil && v.req.ytHeight > 480 {
		req := v.req
		req.start, req.speed, req.subLang, req.noHW = v.pos, v.speed, v.subLang, v.speed == 1
		req.ytWant, req.direct, req.audioURL, req.lower = 0, "", "", nil
		if videoOpenHook != nil {
			videoOpenHook(c, req)
			return
		}
		c.openVideo(req)
	} else {
		c.videoStart(v.pos, false)
	}
	c.toastVideo("Playing on the processor. ⚙ › Decoding goes back to the video chip")
}

// hwFallback: the chip can't go on with the film: the processor carries on from there.
// Caller holds drawMu.
func (c *console) hwFallback(v *videoPlayer, why string) {
	h := v.hw
	h.ctlOff()
	v.hw, v.frame, v.overlay, v.ovKey = nil, nil, nil, ""
	log.Printf("playbox: video chip: %s: on the processor from %s", why, clockText(v.pos))
	ended := v.state == "ended"
	v.state = "starting"
	c.videoRedraw()
	hwMediaDone()
	go func() {
		h.close()
		hwMediaIdle()
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.vid != v || v.hw != nil {
			return
		}
		if ended {
			v.pos = 0
		}
		c.hwToProcessor(v)
	}()
}

// hwStop closes the chip's player (the film closed). Caller holds drawMu.
func (c *console) hwStop(v *videoPlayer) {
	if h := v.hw; h != nil {
		h.ctlOff()
		v.hw = nil
		hwMediaDone()
		go func() {
			h.close()
			hwMediaIdle()
		}()
	}
}

// overScale is d*k/255 for each of the 4 bytes of d, two at a time (premultiplied "over").
func overScale(d, k uint32) uint32 {
	rb := (d & 0xff00ff) * k
	rb = (rb + 0x010001 + (rb>>8)&0xff00ff) >> 8 & 0xff00ff
	ga := (d >> 8 & 0xff00ff) * k
	ga = (ga + 0x010001 + (ga>>8)&0xff00ff) >> 8 & 0xff00ff
	return rb | ga<<8
}

// hwCompose brings the controls layer to parts: the rows of parts that came, went or changed
// are composed again, and what differs inside the part of the layer that shows is sent.
// Caller holds drawMu.
func (c *console) hwCompose(v *videoPlayer, parts []*ovPart) {
	h := v.hw
	W, H := c.s.fbW, c.s.fbH
	flip := pbSettingsNow().Flip
	whole := false
	if h.ui == nil {
		if d := h.ctl; d != nil { // start from a clear layer
			h.queueCtl(d.controlsOff, false, false)
		}
		h.ui, h.sent = make([]byte, W*H*4), make([]byte, W*H*4)
		h.ink, h.pend = make([][2]int, H), make([][2]int, H)
		for i := range h.ink {
			h.ink[i], h.pend[i] = [2]int{W, 0}, [2]int{W, 0}
		}
		whole = true
	}
	whole = whole || flip != h.flip
	h.flip = flip
	rows := make([]bool, H)
	mark := func(p *ovPart) {
		for y := max(p.y, 0); y < min(p.y+p.img.Rect.Dy(), H); y++ {
			rows[y] = true
		}
	}
	for _, p := range parts {
		if whole || p.redrawn || !holdsPart(h.parts, p) {
			mark(p)
		}
	}
	for _, p := range h.parts {
		if whole || !holdsPart(parts, p) {
			mark(p)
		}
	}
	if whole {
		for y := range rows {
			rows[y] = true
		}
	}
	h.parts = append(h.parts[:0], parts...)
	for y := 0; y < H; {
		if !rows[y] {
			y++
			continue
		}
		y0 := y
		for y < H && rows[y] {
			y++
		}
		c.hwRows(h, y0, y, parts)
	}
	c.hwSend(v)
}

// holdsPart: ps has p, the same picture at the same place.
func holdsPart(ps []*ovPart, p *ovPart) bool {
	for _, q := range ps {
		if q == p || q.img == p.img && q.x == p.x && q.y == p.y {
			return true
		}
	}
	return false
}

// hwRows lays the overlay parts crossing landscape rows y0..y1-1 into h.ui. Caller holds drawMu.
func (c *console) hwRows(h *hwPlayer, y0, y1 int, parts []*ovPart) {
	W, H := c.s.fbW, c.s.fbH
	flip := h.flip
	for ly := y0; ly < y1; ly++ {
		ny := ly
		if flip {
			ny = H - 1 - ly
		}
		ink, pend := h.ink[ny], &h.pend[ny]
		if ink[0] < ink[1] {
			clear(h.ui[(ny*W+ink[0])*4 : (ny*W+ink[1])*4])
		}
		pend[0], pend[1] = min(pend[0], ink[0]), max(pend[1], ink[1])
		h.ink[ny] = [2]int{W, 0}
	}
	for _, p := range parts {
		pix := p.img.Pix
		for y, spans := range p.spans {
			ly := p.y + y
			if ly < y0 || ly >= y1 {
				continue
			}
			ny := ly
			if flip {
				ny = H - 1 - ly
			}
			row := h.ui[ny*W*4 : (ny+1)*W*4]
			ink := &h.ink[ny]
			src := pix[y*p.img.Stride:]
			for _, sp := range spans {
				// Clipped once per span; then one word per pixel (2026-12-11: byte by byte the
				// More videos sheet cost a frame's time on the Atom, so sliding stuttered).
				x0, x1 := max(sp.x0, -p.x), min(sp.x1, W-p.x)
				if x0 >= x1 {
					continue
				}
				nx0, nx1 := p.x+x0, p.x+x1
				if flip {
					nx0, nx1 = W-nx1, W-nx0
				}
				ink[0], ink[1] = min(ink[0], nx0), max(ink[1], nx1)
				if p.solid && y >= p.solidFrom && !flip { // the sliding sheets: whole rows at a time
					copy(row[nx0*4:nx1*4], src[4*x0:4*x1])
					continue
				}
				for x := x0; x < x1; x++ {
					nx := p.x + x
					if flip {
						nx = W - 1 - nx
					}
					px := binary.LittleEndian.Uint32(src[4*x:])
					d := row[nx*4 : nx*4+4]
					a := px >> 24
					if a == 255 || d[3] == 0 {
						binary.LittleEndian.PutUint32(d, px)
						continue
					}
					dv := binary.LittleEndian.Uint32(d)
					binary.LittleEndian.PutUint32(d, px+overScale(dv, 255-a))
				}
			}
		}
	}
	for ly := y0; ly < y1; ly++ {
		ny := ly
		if flip {
			ny = H - 1 - ly
		}
		ink, pend := h.ink[ny], &h.pend[ny]
		pend[0], pend[1] = min(pend[0], ink[0]), max(pend[1], ink[1])
	}
}

// hwSend sends what differs in the part of the controls layer that has ink, and shows that part.
// What went away outside it isn't sent: it's cropped away, and kept in h.pend for when it would
// show again. (Hiding the controls sent 7 MB of nothing, showing them again the same 7 MB back:
// 2026-12-23, user: "the player is so slow interactively".) Caller holds drawMu.
func (c *console) hwSend(v *videoPlayer) {
	h := v.hw
	if !h.shown || h.ui == nil {
		return
	}
	if h.uiBusy(func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.vid == v && v.hw == h {
			c.hwSend(v)
		}
	}) {
		return
	}
	W := c.s.fbW
	r := image.Rectangle{}
	for ny, ink := range h.ink {
		if ink[0] < ink[1] {
			r = r.Union(image.Rect(ink[0], ny, ink[1], ny+1))
		}
	}
	// Runs of rows that changed, each with the columns that did.
	run, rx0, rx1 := -1, W, 0
	flush := func(end int) {
		if run >= 0 {
			h.sendUI(rx0, run, rx1-rx0, end-run, W, h.ui)
			if h.ctl != nil {
				h.cropSent = false // its picture is posted with the show that follows
			}
			for y := run; y < end; y++ {
				copy(h.sent[(y*W+rx0)*4:(y*W+rx1)*4], h.ui[(y*W+rx0)*4:(y*W+rx1)*4])
			}
		}
		run, rx0, rx1 = -1, W, 0
	}
	for ny := r.Min.Y; ny < r.Max.Y; ny++ {
		pend := &h.pend[ny]
		x0, x1 := max(pend[0], r.Min.X), min(pend[1], r.Max.X)
		if pend[0] >= r.Min.X && pend[1] <= r.Max.X {
			*pend = [2]int{W, 0}
		}
		if x0 < x1 {
			x0, x1 = diffSpan(h.ui[ny*W*4:(ny+1)*W*4], h.sent[ny*W*4:(ny+1)*W*4], x0, x1)
		}
		if x0 >= x1 {
			flush(ny)
			continue
		}
		if run < 0 {
			run = ny
		}
		rx0, rx1 = min(rx0, x0), max(rx1, x1)
	}
	flush(r.Max.Y)
	if h.cropSent && r == h.crop {
		return
	}
	h.crop, h.cropSent = r, true
	if d := h.ctl; d != nil {
		h.queueCtl(func() error { return d.controlsShow(r) }, false, true)
		return
	}
	h.send("uicrop %d %d %d %d", r.Min.X, r.Min.Y, r.Dx(), r.Dy())
}

// diffSpan narrows the pixels x0..x1-1 to those where rows a and b differ (x0 >= x1: none do).
func diffSpan(a, b []byte, x0, x1 int) (int, int) {
	const step = 32 // pixels compared at once
	for x0 < x1 {
		n := min(step, x1-x0)
		if !bytes.Equal(a[x0*4:(x0+n)*4], b[x0*4:(x0+n)*4]) {
			break
		}
		x0 += n
	}
	for x0 < x1 {
		n := min(step, x1-x0)
		if !bytes.Equal(a[(x1-n)*4:x1*4], b[(x1-n)*4:x1*4]) {
			break
		}
		x1 -= n
	}
	return x0, x1
}

// ctlOff hides the controls' layer when the film closes (queued before the helper's quit).
func (h *hwPlayer) ctlOff() {
	if d := h.ctl; d != nil {
		h.queueCtl(d.controlsOff, false, false)
	}
}
