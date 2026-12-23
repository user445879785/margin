package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Films whose picture the video chip decodes but whose sound (or container) Android's player
// can't take: most 1080p releases (H.264 with DDP5.1/AC3/DTS sound in Matroska; 2026-12-04,
// the user's 1080p film lagged on the processor). ffmpeg copies the picture as it is and makes
// the sound AAC stereo, as an MPEG-TS stream on a local address Android's player opens like
// any other: the picture stays on the chip, the processor only converts the sound. An MPEG-TS
// stream can't seek, so going somewhere else starts a new stream from there (hwRemuxSeek) and
// the helper's positions are counted from where it starts (hwPlayer.base).

type hwRemux struct {
	ln    net.Listener
	srv   *http.Server
	src   string // the film's address, for ffmpeg
	asrc  string // the sound's own address (YouTube), or ""
	audio int    // the sound stream's index in src (-1: none)

	mu    sync.Mutex
	start float64 // where the stream starts
	run   *remuxRun
}

// hwRemuxCmd makes ffmpeg's command (Alpine's, as for the processor's path); tests replace it.
var hwRemuxCmd = func(ctx context.Context, args []string) *exec.Cmd {
	return alpineCtxCmd(ctx, ffmpegPath(), args...)
}

func hwRemuxArgs(src, asrc string, audio int, start float64) []string {
	ss := strconv.FormatFloat(start, 'f', 3, 64)
	// A read that breaks is taken up again where it was, instead of ending the film there.
	again := func(u string) []string {
		if !strings.HasPrefix(u, "http://") {
			return nil
		}
		return []string{"-reconnect", "1", "-reconnect_delay_max", "20"}
	}
	a := append([]string{"-nostdin", "-loglevel", "error"}, again(src)...)
	a = append(a, "-ss", ss, "-i", src)
	switch {
	case asrc != "": // the sound is a stream of its own (YouTube)
		a = append(append(a, again(asrc)...), "-ss", ss, "-i", asrc, "-map", "0:v:0", "-map", "1:a:0")
	case audio >= 0:
		a = append(a, "-map", "0:v:0", "-map", "0:"+strconv.Itoa(audio))
	default:
		a = append(a, "-map", "0:v:0")
	}
	return append(a, "-c:v", "copy", "-c:a", "aac", "-ac", "2", "-b:a", "160k",
		"-f", "mpegts", "-muxdelay", "0", "pipe:1")
}

func startRemux(src, asrc string, audio int, start float64) (*hwRemux, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	r := &hwRemux{ln: ln, src: src, asrc: asrc, audio: audio, start: start}
	r.srv = &http.Server{Handler: http.HandlerFunc(r.serve)}
	go r.srv.Serve(ln)
	return r, nil
}

// url is what the helper opens (scheme in capitals: see hwSource).
func (r *hwRemux) url() string {
	return fmt.Sprintf("HTTP://%s/film.ts", r.ln.Addr())
}

// setStart: the next request gets a new stream, from t.
func (r *hwRemux) setStart(t float64) {
	r.mu.Lock()
	r.start = t
	old := r.run
	r.run = nil
	r.mu.Unlock()
	if old != nil {
		old.stop()
	}
}

// remuxRun is one ffmpeg and what it made that may still be wanted. Android's player fills its
// own store, stops reading for minutes, and may ask for the stream again from a byte it hasn't
// had ("Range: bytes=N-"): answering that with the film from the start again broke it.
type remuxRun struct {
	cancel context.CancelFunc

	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	base   int64 // the stream's byte buf starts at
	want   int64 // the next byte the player takes
	reader int   // the request being answered: a newer one takes over
	ended  bool
	closed bool
}

const (
	remuxAhead = 1 << 20 // made before the player asks
	remuxBack  = 4 << 20 // kept after it was sent
)

func (r *hwRemux) startRun(start float64) (*remuxRun, error) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := hwRemuxCmd(ctx, hwRemuxArgs(r.src, r.asrc, r.audio, start))
	out, err := cmd.StdoutPipe()
	if err == nil {
		cmd.Stderr = &logWriter{prefix: "playbox: sound conversion: "}
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	q := &remuxRun{cancel: cancel}
	q.cond = sync.NewCond(&q.mu)
	go func() {
		q.pump(out)
		cancel()
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
		err := cmd.Wait()
		q.mu.Lock()
		closed, made := q.closed, q.base+int64(len(q.buf))
		q.mu.Unlock()
		if !closed {
			log.Printf("playbox: sound conversion ended after %d MB (%v)", made>>20, err)
		}
	}()
	return q, nil
}

// pump keeps what ffmpeg makes, a little ahead of the player.
func (q *remuxRun) pump(out io.Reader) {
	b := make([]byte, 64<<10)
	for {
		n, err := out.Read(b)
		q.mu.Lock()
		for !q.closed && q.base+int64(len(q.buf))-q.want > remuxAhead {
			q.cond.Wait()
		}
		if old := q.want - q.base; old > 2*remuxBack { // now and then, not at every read
			k := copy(q.buf, q.buf[old-remuxBack:])
			q.buf, q.base = q.buf[:k], q.want-remuxBack
		}
		q.buf = append(q.buf, b[:n]...)
		q.ended = q.ended || err != nil
		done := q.ended || q.closed
		q.cond.Broadcast()
		q.mu.Unlock()
		if done {
			return
		}
	}
}

func (q *remuxRun) stop() {
	q.mu.Lock()
	q.closed = true
	q.cond.Broadcast()
	q.mu.Unlock()
	q.cancel()
}

// take answers a request from byte from on; false if that is gone (or never was).
func (q *remuxRun) take(from int64) (reader int, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || from < q.base || from > q.base+int64(len(q.buf)) {
		return 0, false
	}
	q.reader++
	q.want = from
	q.cond.Broadcast()
	return q.reader, true
}

// next is the bytes at from (waiting for them), nil at the end or once another request took over.
func (q *remuxRun) next(reader int, from int64, b []byte) []byte {
	q.mu.Lock()
	defer q.mu.Unlock()
	for !q.closed && q.reader == reader && !q.ended && from >= q.base+int64(len(q.buf)) {
		q.cond.Wait()
	}
	if q.closed || q.reader != reader || from >= q.base+int64(len(q.buf)) {
		return nil
	}
	n := copy(b, q.buf[from-q.base:])
	q.want = from + int64(n)
	q.cond.Broadcast()
	return b[:n]
}

// serve answers the player: the stream from where it starts, or carried on from the byte it asks.
func (r *hwRemux) serve(w http.ResponseWriter, req *http.Request) {
	var from int64
	fmt.Sscanf(req.Header.Get("Range"), "bytes=%d-", &from)
	r.mu.Lock()
	q := r.run
	var reader int
	ok := false
	if q != nil {
		reader, ok = q.take(from)
	}
	if !ok && from == 0 { // a stream of its own
		if q != nil {
			q.stop()
		}
		var err error
		if q, err = r.startRun(r.start); err != nil {
			r.run = nil
			r.mu.Unlock()
			log.Printf("playbox: sound conversion: %v", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		r.run = q
		reader, ok = q.take(0)
	}
	start := r.start
	r.mu.Unlock()
	log.Printf("playbox: sound conversion for the chip from %s (range %q, had %v)", clockText(start), req.Header.Get("Range"), ok)
	if !ok {
		http.Error(w, "that part is gone", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	stop := context.AfterFunc(req.Context(), func() { // the player went: don't wait for bytes for it
		q.mu.Lock()
		if q.reader == reader {
			q.reader++
		}
		q.cond.Broadcast()
		q.mu.Unlock()
	})
	defer stop()
	w.Header().Set("Content-Type", "video/mp2t")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 64<<10)
	for {
		b := q.next(reader, from, buf)
		if b == nil {
			return
		}
		if _, err := w.Write(b); err != nil {
			return
		}
		if fl != nil {
			fl.Flush()
		}
		from += int64(len(b))
	}
}

func (r *hwRemux) close() {
	r.srv.Close()
	r.mu.Lock()
	q := r.run
	r.run = nil
	r.mu.Unlock()
	if q != nil {
		q.stop()
	}
}

// logWriter sends a command's error lines to init.log.
type logWriter struct{ prefix string }

func (l *logWriter) Write(b []byte) (int, error) {
	log.Printf("%s%s", l.prefix, lastLines(string(b), 3))
	return len(b), nil
}

var _ io.Writer = (*logWriter)(nil)

// rx is the stream's converter (nil: the film plays as it is).
func (h *hwPlayer) rx() *hwRemux {
	h.qmu.Lock()
	defer h.qmu.Unlock()
	return h.remux
}

// hwRemuxSeek goes to t in a film whose sound is converted: a new helper on a stream from t,
// the old one kept on screen (its last picture, the spinner over it) until the new one is
// ready. Caller holds drawMu.
func (c *console) hwRemuxSeek(v *videoPlayer, t float64, keepPaused bool) {
	old := v.hw
	rx := old.rx()
	old.gen++
	gen := old.gen
	old.leaving = true // its stream ends now: what it reports no longer counts
	old.target, old.seekAt, old.keepPaused, old.notPlaying = t, time.Now(), keepPaused, 0
	v.pos, v.state = t, "seeking"
	c.videoRedraw()
	go func() {
		rx.setStart(t)
		nh, err := startHW(rx.url())
		if err == nil {
			err = nh.waitPrepared(v.ctx, hwPrepareStream)
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.vid != v || v.hw != old || old.gen != gen { // closed, or another seek since
			if nh != nil {
				go nh.close()
			}
			return
		}
		if err != nil {
			if nh != nil {
				go nh.close()
			}
			c.hwLost(v, "going to "+clockText(t)+": "+err.Error())
			return
		}
		old.qmu.Lock()
		old.remux = nil // the converter goes with the new helper
		old.qmu.Unlock()
		nh.qmu.Lock()
		nh.remux = rx
		nh.qmu.Unlock()
		nh.base = t
		nh.ctl = old.ctl // the same controls layer: its picture and what was sent go along
		nh.ui, nh.sent, nh.ink, nh.crop = old.ui, old.sent, old.ink, old.crop
		nh.pend, nh.parts, nh.flip = old.pend, old.parts, old.flip
		nh.pos, nh.lastPos, nh.lastMove = t, t, time.Now()
		go old.close()
		v.hw = nh
		c.hwPlace(v)
		nh.send("vol %d", min(pbSettingsNow().Volume, 100)*10)
		if keepPaused {
			nh.send("pause")
		} else {
			nh.send("start")
		}
		nh.target, nh.seekAt, nh.keepPaused = t, time.Now(), keepPaused
		v.state = "seeking"
		go c.hwEvents(v, nh)
		c.hwSync(v)
		c.videoRedraw()
	}()
}
