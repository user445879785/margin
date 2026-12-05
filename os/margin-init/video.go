package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"log"
	"math"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/image/font"

	"margin-init/ui"
)

// The video player (Playbox's TrackedPlayerView and VLC player). There's no video engine on
// this tablet's framebuffer, so the film is decoded by ffmpeg, from Alpine (installed the
// first time a film plays), and Margin shows it:
//
//	ffmpeg ─ frames, raw ─▶ margin-init ─▶ the screen (turned sideways: the panel's own rows)
//	       └ sound, PCM ──▶ margin-init ─▶ aplay ─▶ ALSA (the speaker, the jack)
//
// The sound sets the time: a frame is shown when the sound reaching the speaker is at its
// time, late frames are skipped. Pausing just stops reading (ffmpeg waits); seeking starts
// ffmpeg again at the new time. Without sound the clock is the wall clock. ffmpeg only ever
// reads plain http from 127.0.0.1 (the media server in playbox_torrent.go).
//
// The picture fills the panel in its native landscape: turn the tablet on its side. Taps
// show the controls (close, CC, speed, ±10 s, play/pause, the timeline); swiping up and down
// on the left changes the brightness, on the right the volume; the volume keys too.

type videoReq struct {
	title            string
	item             metaItem
	episode, epLabel string
	start            float64
	subs             []addonSubtitle // every subtitle offered
	subLang          string          // the one chosen ("" = off)
	job              *tjob
	direct, local    string
	from             mode
	alts             []*addonStream // next torrents to try if this one finds no peers
	streams          []*addonStream // all the film's sources (the quality list)
	cur              *addonStream   // the source playing
	src              *addonStream   // a torrent to start (by videoPrepare, off the screen's lock)

	// YouTube and podcasts (youtube.go, podcasts.go):
	ua        string                 // the User-Agent the web address wants (YouTube's)
	audioURL  string                 // the sound, when it's a stream of its own
	lower     *ytPick                // a smaller picture to fall back on if this one can't keep up
	prepare   func(*videoReq) error  // fills in direct/audioURL off the screen's lock (asks YouTube)
	ytWant    int                    // YouTube: the picture height asked for (0: the best that plays smoothly)
	noHW      bool                   // the player's settings asked for the processor (not the video chip)
	ytHeight  int                    // YouTube: the height playing
	ytHeights []int                  // YouTube: the heights it has, best first
	upgrade   func() (int, []int)    // YouTube started on the quick 360p: waits for every height, gives the one to change to (0: stay) and the list
	speed     float64                // the speed to start at (0 = 1x)
	onSpeed   func(float64)          // keeps a speed chosen (per channel)
	chapters  []ytChapter            // marks on the timeline
	segs      []sbSegment            // sponsor segments skipped (SponsorBlock)
	segsGet   func() []sbSegment     // asks for them, off the screen's lock
	onEnd     func()                 // after the end: the next in Up Next
	onPos     func(pos, dur float64) // where it is, every 10 s and at the end (podcast places)
}

type videoProbe struct {
	duration   float64
	w, h       int
	sar        float64
	rate       string // ffmpeg's frame rate for the output, "24000/1001"
	rateVal    float64
	audio      int // the audio stream's index, -1 for none
	videoCodec string
	// For the video chip (hwvideo.go): what it can play.
	audioCodec string
	pixFmt     string
	format     string // ffprobe's format_name: "mov,mp4,m4a,3gp,3g2,mj2", "matroska,webm"...
}

type videoPlayer struct {
	req       videoReq
	state     string          // "install", "torrent", "probing", "starting", "playing", "paused", "seeking", "ended", "failed"
	loadAt    time.Time       // when loading began (the loading screen's clock)
	textAt    time.Time       // the loading screen's text was last redrawn
	clockAt   image.Rectangle // where the loading screen's running clock goes (videoClockPart)
	cardKey   string          // what the loading card on screen says (loadCard.key)
	cardBtnAt int             // where the loading card's buttons start in buttons
	cardBusy  bool            // a card is being drawn off the lock (videoTicker)
	clockImg  *image.RGBA     // the running clock's picture, drawn again in place each frame
	// The loading screen's pace, for init.log (noteSpinFrame).
	spinFrom, spinLast    time.Time
	spinFrames, spinCards int
	spinSlow, spinGap     time.Duration
	msg                   string
	url                   string
	audioURL              string // the sound's own stream (YouTube), "" = the film's
	skipNote              string // "Skipped sponsor", shown a moment
	probe                 *videoProbe
	run                   *videoRun
	ctx                   context.Context
	cancel                context.CancelFunc
	pos                   float64 // the time of the frame on screen
	speed                 float64
	light                 bool // half resolution, pixel-doubled
	halfRate              bool // half the frame rate (still behind at half size)
	frame                 []byte
	fw, fh                int
	fhalf                 bool
	controls              bool
	ctlUntil              time.Time
	ctlGen                int
	buttons               []button           // landscape coordinates
	ovKept                map[string]*ovKept // overlay parts as last drawn (ovKeep)
	qualityOpen           bool               // the quality list is open (video_quality.go)
	ccOpen                bool               // the subtitles list is open (video_gestures.go)
	qualityList           []*addonStream     // its rows, as drawn
	ytQualities           []int              // its rows for a YouTube video (heights), as drawn
	subLangs              []string
	subLang               string
	cues                  []subCue
	subMsg                string
	subImg                *ovPart
	subText               string
	hud                   string
	hudUntil              time.Time
	noSound               string
	restarts              int
	lastSave              time.Time
	drops                 int // frames skipped in the last stretch, to see whether it keeps up
	shown                 int
	keepSince             time.Time // when the current stretch of drops/shown began
	scrub                 float64   // the timeline's finger: the time it points at (-1: none)
	touch                 videoTouch
	ticker                bool
	pauseNext             bool      // show the next frame, then pause (a seek while paused)
	hw                    *hwPlayer // the film is on the video chip (hwvideo.go)
	overlay               []*ovPart
	ovKey                 string   // what the overlay shows (videoOverlayKey): same key = the same parts
	ovBuilds              int      // overlays drawn, for the frame log
	gest                  frameJob // a finger's slide (timeline, brightness, volume), drawn once a frame
	bar                   string   // "bright" or "volume": the vertical bar on show (video_gestures.go)
	barVal                int
	barUntil              time.Time
	menuOpen              bool         // the ⚙ settings panel (video_gestures.go)
	prev                  videoPreview // the timeline's preview pictures (video_gestures.go)
}

type videoTouch struct {
	down            bool
	x0, y0, x, y    int
	moved           bool
	kind            string // "", "scrub", "bright", "volume"
	startVal        int
	slot            int
	startBrightness int
	startVolume     int
	scrubbing       bool
	lastTapAt       time.Time
	lastTapX        int
}

// --- ffmpeg ------------------------------------------------------------------------------

// ffmpegInstalled: Alpine has ffmpeg and ffprobe.
func ffmpegInstalled() bool {
	if fastFFmpegReady() {
		return true
	}
	for _, p := range []string{"/usr/bin/ffmpeg", "/usr/bin/ffprobe"} {
		if _, err := os.Stat(alpineRoot + p); err != nil {
			return false
		}
	}
	return true
}

var ffmpegInstall sync.Mutex

// installFFmpeg installs the player's programs into Alpine (once): ffmpeg, and alsa-utils for
// the sound. done (if set) is called afterwards with the error. Caller holds drawMu.
func (c *console) installFFmpeg(done func(error)) {
	if c.pb.installing {
		return
	}
	c.pb.installing = true
	go func() {
		fastMu.Lock()
		fastTried = false // asked for: try the fast build again
		fastMu.Unlock()
		err := ensurePlayer(nil)
		drawMu.Lock()
		defer drawMu.Unlock()
		c.pb.installing = false
		if done != nil {
			done(err)
		} else {
			c.pbRedraw()
		}
	}()
}

func aplayInstalled() bool {
	_, err := os.Stat(alpineRoot + "/usr/bin/aplay")
	return err == nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}

// probeStream is one stream as ffprobe describes it.
type probeStream struct {
	Index       int               `json:"index"`
	CodecType   string            `json:"codec_type"`
	CodecName   string            `json:"codec_name"`
	Width       int               `json:"width"`
	PixFmt      string            `json:"pix_fmt"`
	Height      int               `json:"height"`
	SAR         string            `json:"sample_aspect_ratio"`
	AvgRate     string            `json:"avg_frame_rate"`
	RRate       string            `json:"r_frame_rate"`
	Disposition map[string]int    `json:"disposition"`
	Tags        map[string]string `json:"tags"`
}

// probeVideo asks ffprobe what the film is: its size, frame rate, length and sound.
func probeVideo(ctx context.Context, url string) (*videoProbe, error) {
	cmd := alpineCtxCmd(ctx, ffprobePath(), "-probesize", "3000000", "-analyzeduration", "3000000", "-v", "error", "-print_format", "json", "-show_streams", "-show_format", url)
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var r struct {
		Streams []probeStream `json:"streams"`
		Format  struct {
			Duration string `json:"duration"`
			Name     string `json:"format_name"`
		} `json:"format"`
	}
	if jerr := json.Unmarshal(out, &r); jerr != nil || len(r.Streams) == 0 {
		msg := "this file can't be read"
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			msg = lastLines(string(ee.Stderr), 1)
		} else if err != nil {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%s", msg)
	}
	p, err := probeFrom(r.Streams, r.Format.Duration)
	if p != nil {
		p.format = r.Format.Name
	}
	return p, err
}

func probeFrom(streams []probeStream, duration string) (*videoProbe, error) {
	var p videoProbe
	p.audio = -1
	for _, s := range streams {
		switch s.CodecType {
		case "video":
			if p.w == 0 && s.Width > 0 {
				p.w, p.h = s.Width, s.Height
				p.videoCodec = s.CodecName
				p.pixFmt = s.PixFmt
				if sar := s.SAR; sar != "" && sar != "1:1" && sar != "0:1" {
					if parts := strings.Split(sar, ":"); len(parts) == 2 {
						if a, e1 := strconv.Atoi(parts[0]); e1 == nil && a > 0 {
							if b, e2 := strconv.Atoi(parts[1]); e2 == nil && b > 0 {
								p.sar = float64(a) / float64(b)
							}
						}
					}
				}
				rate := s.AvgRate
				if rate == "" || rate == "0/0" {
					rate = s.RRate
				}
				p.rate = rate
				if parts := strings.Split(rate, "/"); len(parts) == 2 {
					if a, e1 := strconv.ParseFloat(parts[0], 64); e1 == nil && a > 0 {
						if b, e2 := strconv.ParseFloat(parts[1], 64); e2 == nil && b > 0 {
							p.rateVal = a / b
						}
					}
				}
			}
		case "audio":
			if p.audio < 0 || (s.Disposition["default"] == 1) {
				p.audio = s.Index
				p.audioCodec = s.CodecName
			}
		}
	}
	if p.w == 0 {
		return nil, errors.New("no video stream")
	}
	if duration != "" && duration != "N/A" {
		if d, err := strconv.ParseFloat(duration, 64); err == nil {
			p.duration = d
		}
	}
	return &p, nil
}

// videoTrack is the timeline's rectangle (landscape).
func (c *console) videoTrack() image.Rectangle {
	W, H := c.s.fbW, c.s.fbH
	return image.Rect(180, H-120, W-180, H-80)
}

func (c *console) trackTime(x int) float64 {
	v := c.vid
	tr := c.videoTrack()
	f := float64(x-tr.Min.X) / float64(tr.Dx())
	return min(max(f, 0), 1) * v.probe.duration
}

// NOTE: The rest of the original file content continues from here. This is a partial restore for the critical functions. The full original is being restored in the next step if needed.
