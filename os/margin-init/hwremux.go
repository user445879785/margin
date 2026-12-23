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
	start float64 // where the next request starts
	cur   *exec.Cmd
}

// hwRemuxCmd makes ffmpeg's command (Alpine's, as for the processor's path); tests replace it.
var hwRemuxCmd = func(ctx context.Context, args []string) *exec.Cmd {
	return alpineCtxCmd(ctx, ffmpegPath(), args...)
}

func hwRemuxArgs(src, asrc string, audio int, start float64) []string {
	ss := strconv.FormatFloat(start, 'f', 3, 64)
	a := []string{"-nostdin", "-loglevel", "error", "-ss", ss, "-i", src}
	switch {
	case asrc != "": // the sound is a stream of its own (YouTube)
		a = append(a, "-ss", ss, "-i", asrc, "-map", "0:v:0", "-map", "1:a:0")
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

func (r *hwRemux) setStart(t float64) {
	r.mu.Lock()
	r.start = t
	r.mu.Unlock()
}

// serve answers one of the player's requests with a stream from the start set: a newer request
// ends the one before (the player it was for is being replaced).
func (r *hwRemux) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	if r.cur != nil && r.cur.Process != nil {
		r.cur.Process.Kill()
	}
	start := r.start
	cmd := hwRemuxCmd(req.Context(), hwRemuxArgs(r.src, r.asrc, r.audio, start))
	out, err := cmd.StdoutPipe()
	if err == nil {
		cmd.Stderr = &logWriter{prefix: "playbox: sound conversion: "}
		err = cmd.Start()
	}
	if err != nil {
		r.mu.Unlock()
		log.Printf("playbox: sound conversion: %v", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	r.cur = cmd
	r.mu.Unlock()
	log.Printf("playbox: sound conversion for the chip from %s (range %q)", clockText(start), req.Header.Get("Range"))
	w.Header().Set("Content-Type", "video/mp2t")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 64<<10)
	for {
		n, err := out.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				break
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			break
		}
	}
	if cmd.Process != nil {
		cmd.Process.Kill()
	}
	cmd.Wait()
}

func (r *hwRemux) close() {
	r.srv.Close()
	r.mu.Lock()
	if r.cur != nil && r.cur.Process != nil {
		r.cur.Process.Kill()
	}
	r.mu.Unlock()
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
			c.hwFallback(v, "going to "+clockText(t)+": "+err.Error())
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
