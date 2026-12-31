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
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/image/font"
	"margin-init/fonts"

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
	ua         string                 // the User-Agent the web address wants (YouTube's)
	audioURL   string                 // the sound, when it's a stream of its own
	lower      *ytPick                // a smaller picture to fall back on if this one can't keep up
	prepare    func(*videoReq) error  // fills in direct/audioURL off the screen's lock (asks YouTube)
	ytWant     int                    // YouTube: the picture height asked for (0: the best that plays smoothly)
	audioPick  int                    // the sound track picked in the player: 1 = the first (0: the film's default)
	noHW       bool                   // the player's settings asked for the processor (not the video chip)
	ytHeight   int                    // YouTube: the height playing
	ytHeights  []int                  // YouTube: the heights it has, best first
	upgrade    func() (int, []int)    // YouTube started on the quick 360p: waits for every height, gives the one to change to (0: stay) and the list
	speed      float64                // the speed to start at (0 = 1x)
	onSpeed    func(float64)          // keeps a speed chosen (per channel)
	chapters   []ytChapter            // marks on the timeline
	segs       []sbSegment            // sponsor segments skipped (SponsorBlock)
	segsGet    func() []sbSegment     // asks for them, off the screen's lock
	hasNext    bool                   // another episode comes after this one
	onEnd      func()                 // after the end: the next in Up Next
	onPos      func(pos, dur float64) // where it is, every 10 s and at the end (podcast places)
	yt         ytVideo                // YouTube: the video (its channel, for the comments panel and the mini player)
	ytLikes    int64                  // YouTube: its likes, as yt-dlp read them
	probe      *videoProbe            // YouTube: what the stream is, from yt-dlp (no ffprobe needed)
	storyboard *storyboard            // YouTube: the seek bar's little pictures (video_storyboard.go)
	infoHow    string                 // YouTube: "kept" (asked ahead) or "asked" when tapped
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
	audios     []audioTrack
	format     string // ffprobe's format_name: "mov,mp4,m4a,3gp,3g2,mj2", "matroska,webm"...
}

// audioTrack is one of a film's sounds (⚙ > Audio lists them).
type audioTrack struct {
	index             int // ffprobe's stream index
	codec, lang, name string
}

type videoPlayer struct {
	req       videoReq
	state     string          // "install", "torrent", "probing", "starting", "playing", "paused", "seeking", "ended", "failed"
	loadAt    time.Time       // when loading began (the loading screen's clock)
	openAt    time.Time       // the tap that opened it (the open's timeline in init.log)
	infoAt    time.Time       // its addresses were known (YouTube: yt-dlp's answer, or kept)
	startAt   time.Time       // the player (ffmpeg or the video chip) was started
	infoHow   string          // how the addresses came: "kept" (asked ahead) or "asked"
	openLog   bool            // the timeline was written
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
	more                  videoMore          // the More videos sheet (video_more.go)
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
	press                 button // the control under the finger, lit from the touch (video_press.go)
	nudging               bool   // taps on ±10 being added up (videoNudge)
	nudgeTo               float64
	nudgeBy               int
	nudgeGen              int
	warmed                bool // the controls were drawn ahead (videoWarm)
	drops                 int  // frames skipped in the last stretch, to see whether it keeps up
	shown                 int
	keepSince             time.Time // when the current stretch of drops/shown began
	scrub                 float64   // the timeline's finger: the time it points at (-1: none)
	touch                 videoTouch
	ticker                bool
	pauseNext             bool           // show the next frame, then pause (a seek while paused)
	hw                    *hwPlayer      // the film is on the video chip (hwvideo.go)
	choices               []*addonStream // videoQualityChoices, kept while choicesOf is the same
	choicesOf             choicesKey
	hwTries               int       // times in a row it was opened again on the chip (hwLost)
	hwLostAt              time.Time // the last of them
	wantBT                string    // earbuds picked in ⚙ > Sound, still connecting: the film goes to them (soundArrived)
	overlay               []*ovPart
	ovKey                 string   // what the overlay shows (videoOverlayKey): same key = the same parts
	ovBuilds              int      // overlays drawn, for the frame log
	gest                  frameJob // a finger's slide (timeline, brightness, volume), drawn once a frame
	bar                   string   // "bright" or "volume": the vertical bar on show (video_gestures.go)
	barVal                int
	barUntil              time.Time
	menuOpen              bool         // the ⚙ settings panel (video_gestures.go)
	menuPage              string       // its page: "" (settings) or "subs" (subtitle style)
	side                  videoSide    // the comments beside the film (video_side.go)
	mini                  bool         // shrunk to a corner over Playbox's pages (video_mini.go)
	miniPart              *ovPart      // the mini card as last drawn (on the controls layer)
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
	lx, ly          int       // the last move, for the finger's speed (noteMove)
	lastAt          time.Time // when it was
	vx, vy          float64   // the finger's speed, pixels a second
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

// probeFrom picks the picture and the sound to play: the first picture (not a cover), and
// the sound marked default, else the first.
func probeFrom(streams []probeStream, duration string) (*videoProbe, error) {
	p := &videoProbe{audio: -1, sar: 1}
	p.duration, _ = strconv.ParseFloat(duration, 64)
	found, audioDef := false, false
	for _, s := range streams {
		switch s.CodecType {
		case "video":
			if found || s.Disposition["attached_pic"] == 1 || s.Width == 0 {
				continue
			}
			found = true
			p.w, p.h, p.videoCodec, p.pixFmt = s.Width, s.Height, s.CodecName, s.PixFmt
			if a, b, ok := strings.Cut(s.SAR, ":"); ok {
				x, _ := strconv.ParseFloat(a, 64)
				y, _ := strconv.ParseFloat(b, 64)
				if x > 0 && y > 0 {
					p.sar = x / y
				}
			}
			p.rate, p.rateVal = outputRate(s.AvgRate, s.RRate)
		case "audio":
			p.audios = append(p.audios, audioTrack{s.Index, s.CodecName, s.Tags["language"], s.Tags["title"]})
			def := s.Disposition["default"] == 1
			if p.audio < 0 || def && !audioDef {
				p.audio, audioDef, p.audioCodec = s.Index, def, s.CodecName
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("no picture in this file")
	}
	return p, nil
}

// outputRate is the frame rate shown: the film's own, at most 30 (this processor), as
// ffmpeg's fraction and as a number.
func outputRate(avg, r string) (string, float64) {
	parse := func(s string) float64 {
		a, b, ok := strings.Cut(s, "/")
		x, _ := strconv.ParseFloat(a, 64)
		if !ok {
			return x
		}
		y, _ := strconv.ParseFloat(b, 64)
		if y == 0 {
			return 0
		}
		return x / y
	}
	for _, s := range []string{avg, r} {
		switch v := parse(s); {
		case v >= 10 && v <= 31:
			return s, v
		case v > 31 && v <= 61: // 50 and 60 frames a second: every other one
			return strconv.FormatFloat(v/2, 'f', 3, 64), v / 2
		}
	}
	return "25", 25
}

// fitFrame is the size ffmpeg makes the frames: the film's shape, as large as fits w x h,
// in even numbers.
func fitFrame(p *videoProbe, w, h int) (int, int) {
	dw := float64(p.w) * p.sar
	dh := float64(p.h)
	if dw <= 0 || dh <= 0 {
		return w &^ 1, h &^ 1
	}
	k := math.Min(float64(w)/dw, float64(h)/dh)
	fw, fh := int(dw*k)&^1, int(dh*k)&^1
	return max(fw, 2), max(fh, 2)
}

// --- a run: one ffmpeg for the picture, one for the sound -----------------------------------
//
// Two processes, each reading the film: one ffmpeg feeding both would stop decoding sound
// while the picture waits for the sound's clock (its frames are 8 MB, its pipes 64 KB).

const (
	audioRate      = 48000
	audioBytesSec  = audioRate * 4 // 16-bit stereo
	audioLatency   = 0.3           // seconds between handing sound to aplay and hearing it
	aplayBufferUS  = "250000"
	aplayPeriodUS  = "50000"
	maxFrameDrops  = 4
	ctlShowFor     = 4 * time.Second
	videoSaveEvery = 10 * time.Second
)

type videoRun struct {
	vcmd    *exec.Cmd // the picture
	acmd    *exec.Cmd // the sound
	aplay   *exec.Cmd
	vout    io.ReadCloser
	aout    io.ReadCloser
	aplayW  *os.File
	fw, fh  int
	half    bool
	rate    float64
	base    float64 // the film's time where this run starts
	speed   float64
	written atomic.Int64 // sound bytes handed to aplay
	audio   atomic.Bool  // the sound is playing (and sets the clock)
	volume  atomic.Int32
	mu      sync.Mutex
	cond    *sync.Cond
	paused  bool
	killed  bool
	t0      time.Time
	started bool
	pausedT time.Duration
	pauseAt time.Time
	errs    lineRing
	frames  int // shown, under drawMu
	// The frame log (under drawMu): every 10 s, frames shown, what a redraw cost.
	statAt     time.Time
	statFrames int
	statBuilds int
	statRead   int     // frames read from ffmpeg by then
	statCPU    float64 // ffmpeg's processor seconds by then
	drawT      time.Duration
	done       chan struct{}
	soundErr   string
	soundEnd   atomic.Bool  // the sound's ffmpeg has finished (not an error)
	writing    atomic.Int64 // when the write to aplay now under way began (unix ns), 0 if none

	// Instant pause (2026-11-08; user: pause and play took ~1 s): the chip holds ~0.5 s of sound
	// queued, so pausing kills aplay (the queue is dropped at once) and playing starts a new one
	// from the moment last heard, resent from ring. Under mu.
	ctx          context.Context
	ring         []byte // the last soundRing bytes read from ffmpeg, by stream offset
	read         int64  // sound bytes read from ffmpeg (the ring's end)
	aplayGen     int    // bumped when an aplay is dropped or started
	aplayBase    int64  // written when the current aplay started
	statusPath   string // /proc/asound/cardC/pcmDp/sub0/status of the sound device ("" = unknown)
	hwFrames     int64  // the chip's hw_ptr (frames played by the current aplay)
	hwAt         time.Time
	hwOK         bool    // hwFrames/hwAt are read from statusPath
	dropped      bool    // paused with the sound's aplay dropped: a new one starts on play
	pauseClock   float64 // the clock while paused with the sound dropped
	recovering   bool    // a stuck aplay is being replaced (sound_recover.go)
	recoverTries int

	// Skip silences (podcasts): quiet stretches past silenceKeep are left out of what goes to
	// aplay; marks note how much was left out up to each point of the output, so the time in
	// the episode is still known (srcClock). Written by pumpSound, under mu.
	skipSilence bool
	silent      int64
	skipped     int64
	marks       []silenceMark
}

type silenceMark struct{ out, skipped int64 }

// silenceKeep: a pause shorter than this is kept as it is (speech needs its breaths).
const silenceKeep = audioBytesSec * 35 / 100

// silenceLevel: a block whose loudest sample stays under this is quiet (about -42 dB).
const silenceLevel = 260

// dropSilence returns the block without its part of a long quiet stretch. Called by pumpSound
// only (r.read is its own).
func (r *videoRun) dropSilence(b []byte) []byte {
	peak := 0
	for i := 0; i+1 < len(b); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(b[i:])))
		if v < 0 {
			v = -v
		}
		peak = max(peak, v)
	}
	if peak >= silenceLevel {
		r.silent = 0
		return b
	}
	r.silent += int64(len(b))
	if r.silent <= silenceKeep {
		return b
	}
	r.mu.Lock()
	r.skipped += int64(len(b))
	if n := len(r.marks); n > 0 && r.marks[n-1].out == r.read {
		r.marks[n-1].skipped = r.skipped
	} else {
		r.marks = append(r.marks, silenceMark{r.read, r.skipped})
	}
	r.mu.Unlock()
	return b[:0]
}

// skippedBefore is how much quiet was left out before output offset out. Caller holds mu.
func (r *videoRun) skippedBefore(out int64) int64 {
	i := sort.Search(len(r.marks), func(i int) bool { return r.marks[i].out > out })
	if i == 0 {
		return 0
	}
	return r.marks[i-1].skipped
}

// srcClock is the run's time in the source (before the speed): what was heard, with the quiet
// stretches left out added back.
func (r *videoRun) srcClock() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.clockLocked()
	if r.skipSilence && r.audio.Load() {
		out := int64(t * audioBytesSec)
		t += float64(r.skippedBefore(out)) / audioBytesSec
	}
	return t
}

// soundRing is how much sound is kept to resend after a pause (well over the chip's queue).
const soundRing = audioBytesSec * 2

// soundStuckAfter: a write to aplay blocked this long means the output has stopped taking
// sound (a call output, a wedged driver). The first write waits for the device to open,
// which can take a moment the first time (the sound DSP's firmware loads).
var soundStuckAfter = 4 * time.Second // (tests make it shorter)

type lineRing struct {
	mu    sync.Mutex
	lines []string
}

func (l *lineRing) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, s)
	if len(l.lines) > 12 {
		l.lines = l.lines[1:]
	}
}

func (l *lineRing) last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(l.lines[i]); s != "" {
			return s
		}
	}
	return ""
}

func seekArgs(url string, base float64) []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	if base > 0.5 {
		args = append(args, "-ss", strconv.FormatFloat(base, 'f', 3, 64))
	}
	return append(args, "-i", url)
}

// ffmpegVideoArgs: the picture from base seconds, as raw frames of fw x fh (the panel's
// pixel layout, bgr0), at the output frame rate.
func ffmpegVideoArgs(url string, p *videoProbe, base, speed float64, fw, fh int) []string {
	var vf []string
	if speed != 1 {
		vf = append(vf, "setpts=PTS/"+strconv.FormatFloat(speed, 'f', 2, 64))
	}
	vf = append(vf, "fps="+p.rate, fmt.Sprintf("scale=%d:%d:flags=fast_bilinear", fw, fh), "setsar=1", "format=bgr0")
	// Decoder options go before -i: skipping the loop filter and the fast flag cost a little
	// sharpness and save a lot of time on this processor.
	in := seekArgs(url, base)
	args := append(in[:4:4], "-flags2", "+fast", "-skip_loop_filter", "all")
	args = append(args, in[4:]...)
	return append(args, "-map", "0:v:0", "-an", "-sn", "-dn", "-vf", strings.Join(vf, ","), "-f", "rawvideo", "pipe:1")
}

// ffmpegAudioArgs: the sound from base seconds, as 16-bit stereo at 48 kHz.
func ffmpegAudioArgs(url string, p *videoProbe, base, speed float64) []string {
	m := "0:" + strconv.Itoa(p.audio)
	if p.audio < 0 { // a stream of its own, or an audio file (its cover can be stream 0)
		m = "0:a:0"
	}
	args := append(seekArgs(url, base), "-map", m, "-vn", "-sn", "-dn")
	if f := atempo(speed); f != "" {
		args = append(args, "-af", f)
	}
	return append(args, "-ac", "2", "-ar", strconv.Itoa(audioRate), "-f", "s16le", "pipe:1")
}

// atempo is ffmpeg's filter for a speed (one atempo goes from 0.5 to 2: 3x is two).
func atempo(speed float64) string {
	if speed == 1 || speed <= 0 {
		return ""
	}
	var parts []string
	for speed > 2.0001 {
		parts = append(parts, "atempo=2")
		speed /= 2
	}
	for speed < 0.4999 {
		parts = append(parts, "atempo=0.5")
		speed /= 0.5
	}
	return strings.Join(append(parts, "atempo="+strconv.FormatFloat(speed, 'f', 3, 64)), ",")
}

// aplayArgs plays raw 16-bit stereo from its input through ALSA's default device.
var aplayArgs = []string{"-q", "-t", "raw", "-f", "S16_LE", "-c", "2", "-r", strconv.Itoa(audioRate),
	"-B", aplayBufferUS, "-F", aplayPeriodUS, "-"}

// aplayPath is the program the sound goes to (tests replace it).
var aplayPath = "/usr/bin/aplay"

func startRun(ctx context.Context, url, audioURL string, p *videoProbe, base, speed float64, fw, fh int, half bool, volume int) (*videoRun, error) {
	run := &videoRun{fw: fw, fh: fh, half: half, rate: p.rateVal, base: base, speed: speed, done: make(chan struct{})}
	run.cond = sync.NewCond(&run.mu)
	run.volume.Store(int32(volume))
	vcmd := alpineCtxCmd(ctx, ffmpegPath(), ffmpegVideoArgs(url, p, base, speed, fw, fh)...)
	out, err := vcmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if f, ok := out.(*os.File); ok {
		setPipeSize(f, 1<<20) // a frame in a few reads, not 128 (the default pipe holds 64 KB)
	}
	stderr, _ := vcmd.StderrPipe()
	if err := vcmd.Start(); err != nil {
		return nil, fmt.Errorf("can't start ffmpeg: %v", err)
	}
	run.vcmd, run.vout = vcmd, out
	go logLines(stderr, "ffmpeg", &run.errs)
	switch {
	case audioURL != "":
		ap := *p
		ap.audio = -1
		run.startSound(ctx, audioURL, &ap)
	case p.audio >= 0:
		run.startSound(ctx, url, p)
	}
	return run, nil
}

// startSoundRun plays a sound alone (a podcast, a video listened to): the run has no picture,
// its clock is the sound's. skipSilence shortens the quiet stretches (pumpSound).
func startSoundRun(ctx context.Context, url string, base, speed float64, volume int, skipSilence bool) (*videoRun, error) {
	run := &videoRun{base: base, speed: speed, done: make(chan struct{}), skipSilence: skipSilence}
	run.cond = sync.NewCond(&run.mu)
	run.volume.Store(int32(volume))
	close(run.done)
	run.startSound(ctx, url, &videoProbe{audio: -1})
	if run.soundErr != "" {
		run.kill()
		return nil, errors.New(run.soundErr)
	}
	return run, nil
}

func logLines(r io.Reader, who string, ring *lineRing) {
	if r == nil {
		return
	}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		t := sc.Text()
		if strings.Contains(t, "underrun") {
			continue
		}
		if ring != nil {
			ring.add(t)
		}
		log.Printf("%s: %s", who, t)
	}
}

// startSound starts the sound's ffmpeg and aplay; if they can't play, the film goes on
// without sound.
func (r *videoRun) startSound(ctx context.Context, url string, p *videoProbe) {
	if _, err := os.Stat(alpineRoot + aplayPath); err != nil {
		r.soundErr = "no sound: aplay isn't installed"
		return
	}
	r.ctx, r.statusPath = ctx, soundStatusPath(soundDev())
	r.mu.Lock()
	err := r.openAplayLocked()
	r.mu.Unlock()
	if err != nil {
		r.soundErr = "no sound: " + err.Error()
		return
	}
	acmd := alpineCtxCmd(ctx, ffmpegPath(), ffmpegAudioArgs(url, p, r.base, r.speed)...)
	aout, err := acmd.StdoutPipe()
	if err == nil {
		aerr, _ := acmd.StderrPipe()
		if err = acmd.Start(); err == nil {
			go logLines(aerr, "ffmpeg (sound)", nil)
		}
	}
	if err != nil {
		r.mu.Lock()
		if r.aplay != nil && r.aplay.Process != nil {
			r.aplay.Process.Kill()
		}
		r.aplayW.Close()
		r.mu.Unlock()
		r.soundErr = "no sound: " + err.Error()
		return
	}
	r.acmd, r.aout = acmd, aout
	r.audio.Store(true)
	go r.pumpSound()
	go r.soundWatch()
	go r.watchChip()
	go acmd.Wait()
}

// openAplayLocked starts an aplay on a fresh short pipe; the sound written from now on goes to
// it. Its end is reported (no sound) unless it was dropped on purpose (a pause, a newer one).
// Caller holds mu.
func (r *videoRun) openAplayLocked() error {
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	setPipeSize(pw, 16<<10) // a short pipe: what's heard is close to what was written
	ctx := r.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	a := alpineCtxCmd(ctx, aplayPath, filmAplayArgs(soundDev())...)
	a.Stdin = pr
	var errs lineRing
	ep, _ := a.StderrPipe()
	if err := a.Start(); err != nil {
		pr.Close()
		pw.Close()
		return err
	}
	pr.Close()
	r.aplayGen++
	gen := r.aplayGen
	r.aplay, r.aplayW, r.aplayBase = a, pw, r.written.Load()
	r.hwFrames, r.hwAt, r.hwOK = 0, time.Now(), r.statusPath != "" && chipStatusReadable(r.statusPath)
	go func() {
		logLines(ep, "aplay", &errs)
		a.Wait()
		r.mu.Lock()
		ours := gen == r.aplayGen
		if ours && !r.killed && r.audio.Load() && !r.soundEnd.Load() {
			r.soundErr = "no sound: " + strings.TrimPrefix(errs.last(), "aplay: ")
			if errs.last() == "" {
				r.soundErr = "no sound: the sound device didn't open"
			}
		}
		r.mu.Unlock()
		if ours {
			r.soundLost()
		}
	}()
	return nil
}

// heardLocked is how much of the sound has been heard, in bytes of the stream: from the chip's
// play position (hw_ptr, which moves a period at a time, filled in with the wall clock up to one
// period) when it can be read, else written minus the usual latency. Never past what was
// written. Caller holds mu.
func (r *videoRun) heardLocked() int64 {
	w := r.written.Load()
	var h int64
	if r.hwOK {
		extra := math.Min(time.Since(r.hwAt).Seconds(), chipPeriod)
		h = r.aplayBase + r.hwFrames*4 + int64(extra*audioBytesSec)&^3
	} else {
		h = w - int64(audioLatency*audioBytesSec)&^3
		h = max(h, r.aplayBase)
	}
	return max(min(h, w), 0)
}

// chipPeriod is how far the clock runs on between two reads of the chip's position (its period
// is 6000 frames, 0.125 s, on this tablet).
const chipPeriod = 0.15

// soundStatusPath is where the kernel shows a device's play position: plughw:4,0 →
// /proc/asound/card4/pcm0p/sub0/status.
func soundStatusPath(dev string) string {
	d := strings.TrimPrefix(strings.TrimPrefix(dev, "plughw:"), "hw:")
	card, devn, ok := strings.Cut(d, ",")
	if !ok || card == "" || devn == "" {
		return ""
	}
	return "/proc/asound/card" + card + "/pcm" + devn + "p/sub0/status"
}

func chipStatusReadable(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// chipHwPtr reads hw_ptr from a status file ("closed" or unreadable: false).
func chipHwPtr(path string) (int64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(k) == "hw_ptr" {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// watchChip reads the chip's play position every 20 ms, for the clock.
func (r *videoRun) watchChip() {
	if r.statusPath == "" {
		return
	}
	for !r.isKilled() && !r.soundEnd.Load() {
		time.Sleep(20 * time.Millisecond)
		r.mu.Lock()
		gen := r.aplayGen
		r.mu.Unlock()
		n, ok := chipHwPtr(r.statusPath)
		r.mu.Lock()
		if ok && gen == r.aplayGen && !r.dropped && n != r.hwFrames {
			r.hwFrames, r.hwAt, r.hwOK = n, time.Now(), true
		}
		r.mu.Unlock()
	}
}

// soundWatch drops the sound when the output stops taking it: the sound is the clock, so
// a stuck output froze the film (2026-10-29). The film carries on silent, on the wall clock.
func (r *videoRun) soundWatch() {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for range t.C {
		if r.isKilled() || !r.audio.Load() || r.soundEnd.Load() {
			return
		}
		w := r.writing.Load()
		if w == 0 || time.Since(time.Unix(0, w)) < soundStuckAfter {
			continue
		}
		if r.recoverSound() { // set up again, as picking an output in Settings does
			continue
		}
		log.Printf("playbox: %s stopped taking sound: carrying on without it", soundDev())
		r.mu.Lock()
		r.soundErr = "no sound: the output stopped taking sound (stuck); pick another in Playbox > Settings"
		r.mu.Unlock()
		r.soundLost()
		r.mu.Lock()
		ap, aw := r.aplay, r.aplayW
		r.mu.Unlock()
		if ap != nil && ap.Process != nil {
			ap.Process.Kill()
		}
		if aw != nil {
			aw.Close() // the blocked write returns
		}
		return
	}
}

// soundLost switches the clock from the sound to the wall, without a jump.
func (r *videoRun) soundLost() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.audio.Load() {
		return
	}
	now := r.clockLocked()
	r.audio.Store(false)
	r.t0, r.started, r.pausedT = time.Now().Add(-time.Duration(now*float64(time.Second))), true, 0
	if r.paused {
		r.pauseAt = time.Now()
	}
}

// clock is the run's time: what has reached the speaker, or the wall clock since the first
// frame (pauses taken out).
func (r *videoRun) clock() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.clockLocked()
}

func (r *videoRun) clockLocked() float64 {
	if r.audio.Load() {
		if r.dropped {
			return r.pauseClock
		}
		return float64(r.heardLocked()) / audioBytesSec
	}
	if !r.started {
		return 0
	}
	d := time.Since(r.t0) - r.pausedT
	if r.paused {
		d -= time.Since(r.pauseAt)
	}
	return d.Seconds()
}

// wait blocks while the run is paused. False once it's killed.
func (r *videoRun) wait() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for r.paused && !r.killed {
		r.cond.Wait()
	}
	return !r.killed
}

func (r *videoRun) setPaused(p bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p == r.paused {
		return
	}
	if p && r.audio.Load() && r.aplay != nil && !r.killed {
		// What was handed to the chip but not heard yet is dropped with its aplay, and resent to
		// the next one: the sound stops at once and comes back where it stopped.
		heard := r.heardLocked()
		r.pauseClock = float64(heard) / audioBytesSec
		r.written.Store(heard)
		r.aplayGen++
		r.dropped = true
		if r.aplay.Process != nil {
			r.aplay.Process.Kill()
		}
		r.aplayW.Close()
		r.aplay, r.aplayW = nil, nil
	}
	r.paused = p
	if p {
		r.pauseAt = time.Now()
	} else {
		if !r.pauseAt.IsZero() {
			r.pausedT += time.Since(r.pauseAt)
		}
		if r.dropped && r.audio.Load() && !r.killed && !r.recovering {
			r.dropped = false
			if err := r.openAplayLocked(); err != nil {
				r.soundErr = "no sound: " + err.Error()
				r.mu.Unlock()
				r.soundLost()
				r.mu.Lock()
			}
		}
	}
	r.cond.Broadcast()
}

// kill stops the run's programs; it doesn't wait for them.
func (r *videoRun) kill() {
	r.mu.Lock()
	if r.killed {
		r.mu.Unlock()
		return
	}
	r.killed = true
	r.cond.Broadcast()
	ap, aw := r.aplay, r.aplayW
	r.mu.Unlock()
	r.audio.Store(false)
	for _, cmd := range []*exec.Cmd{r.vcmd, r.acmd, ap} {
		if cmd != nil && cmd.Process != nil {
			cmd.Process.Kill()
		}
	}
	if aw != nil {
		aw.Close()
	}
}

func (r *videoRun) isKilled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.killed
}

// pumpSound copies the sound to aplay at the volume chosen.
func (r *videoRun) pumpSound() {
	buf := make([]byte, 4096)
	r.mu.Lock()
	if r.ring == nil {
		r.ring = make([]byte, soundRing)
	}
	r.mu.Unlock()
	ended := false
	for r.wait() {
		// After a pause, first what was handed over but not heard (from the ring), then on.
		r.mu.Lock()
		w, rd := r.written.Load(), r.read
		var chunk []byte
		if w < rd && rd-w <= int64(len(r.ring)) {
			o := int(w % int64(len(r.ring)))
			n := int(min(rd-w, int64(len(buf)), int64(len(r.ring)-o)))
			chunk = buf[:copy(buf, r.ring[o:o+n])]
		}
		r.mu.Unlock()
		if chunk == nil {
			if ended {
				break
			}
			n, err := io.ReadFull(r.aout, buf)
			n &^= 3
			if n > 0 && r.skipSilence {
				n = len(r.dropSilence(buf[:n]))
				if n == 0 && err == nil {
					continue
				}
			}
			if n > 0 {
				vol := int(r.volume.Load())
				if vol != 100 {
					for i := 0; i+1 < n; i += 2 {
						v := int(int16(binary.LittleEndian.Uint16(buf[i:]))) * vol / 100
						binary.LittleEndian.PutUint16(buf[i:], uint16(int16(min(max(v, -32768), 32767))))
					}
				}
				r.mu.Lock()
				for k := 0; k < n; {
					o := int(r.read % int64(len(r.ring)))
					c := copy(r.ring[o:], buf[k:n])
					k += c
					r.read += int64(c)
				}
				r.mu.Unlock()
				chunk = buf[:n]
			}
			if err != nil {
				ended = true
			}
			if len(chunk) == 0 {
				continue
			}
		}
		r.mu.Lock()
		aw, gen, dropped := r.aplayW, r.aplayGen, r.dropped
		r.mu.Unlock()
		if dropped {
			if !r.isPaused() {
				time.Sleep(10 * time.Millisecond) // the sound being set up again (recoverSound)
			}
			continue // paused just now: this goes to the next aplay (wait blocks until play)
		}
		if r.audio.Load() && aw != nil {
			r.writing.Store(time.Now().UnixNano())
			_, werr := aw.Write(chunk)
			r.writing.Store(0)
			r.mu.Lock()
			ours := gen == r.aplayGen
			r.mu.Unlock()
			if !ours {
				continue // a pause dropped that aplay: this goes again to the next one
			}
			if werr != nil {
				r.soundLost()
			}
		}
		r.mu.Lock()
		if gen == r.aplayGen {
			r.written.Add(int64(len(chunk)))
		}
		r.mu.Unlock()
	}
	r.soundEnd.Store(true)
	r.aout.Close()
	r.mu.Lock()
	aw := r.aplayW
	r.mu.Unlock()
	if aw != nil {
		aw.Close() // aplay plays what it has, then ends
	}
	// The sound ran out before the picture (or failed): the wall clock carries on.
	if !r.isKilled() {
		time.Sleep(time.Duration(audioLatency * float64(time.Second)))
		r.soundLost()
	}
}

// --- opening and closing ----------------------------------------------------------------------

// openVideo opens the player at once and gets the film ready in the background. Caller
// holds drawMu.
func (c *console) openVideo(req videoReq) {
	from := c.mode
	if c.vid != nil {
		from = c.vid.req.from
		c.stopVideo()
	}
	if from == modeVideo {
		from = modePlaybox
	}
	req.from = from
	if a := c.aud; a != nil && a.state == "playing" { // a film's sound and an episode's don't mix
		c.listenPause(a, true)
	}
	cfg := pbSettingsNow()
	ctx, cancel := context.WithCancel(context.Background())
	// Half size, doubled on the screen, unless Sharp picture is on (2026-12-03: films at full
	// size played at ~5 frames a second; making and moving 8 MB a frame is too much for the Atom).
	v := &videoPlayer{req: req, state: "starting", speed: 1, light: !cfg.Sharp, ctx: ctx, cancel: cancel, scrub: -1, pos: req.start, loadAt: time.Now(), openAt: time.Now()}
	if req.speed > 0 {
		v.speed = req.speed
	}
	if get := req.segsGet; get != nil {
		go func() {
			segs := get()
			drawMu.Lock()
			if c.vid == v {
				v.req.segs = segs
			}
			drawMu.Unlock()
		}()
	}
	v.subLangs = subLangs(req.subs)
	c.vid = v
	c.mode = modeVideo
	c.endGPUScroll()
	c.skb.visible = false
	if req.subLang != "" {
		c.videoSetSubs(req.subLang)
	}
	c.videoRedraw()
	go c.videoPrepare(v)
	c.videoTicker(v)
}

// videoPrepare installs ffmpeg if needed, waits for the torrent, reads what the film is, and
// starts it.
func (c *console) videoPrepare(v *videoPlayer) {
	set := func(state, msg string) bool {
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.vid != v {
			return false
		}
		v.state, v.msg = state, msg
		c.videoRedraw()
		return true
	}
	fail := func(msg string) {
		set("failed", msg)
		drawMu.Lock()
		pbLastProblem = msg
		drawMu.Unlock()
	}
	// A YouTube video asks YouTube for its addresses first (yt-dlp: a few seconds).
	if prep := v.req.prepare; prep != nil && v.req.direct == "" && v.req.local == "" {
		if !set("probing", "Asking YouTube…") {
			return
		}
		drawMu.Lock()
		r := v.req
		drawMu.Unlock()
		if err := prep(&r); err != nil {
			if v.ctx.Err() == nil {
				fail(err.Error())
			}
			return
		}
		drawMu.Lock()
		if c.vid != v {
			drawMu.Unlock()
			return
		}
		v.infoAt, v.infoHow = time.Now(), r.infoHow
		v.req.direct, v.req.audioURL, v.req.ua, v.req.lower = r.direct, r.audioURL, r.ua, r.lower
		v.req.ytHeight, v.req.ytHeights, v.req.probe = r.ytHeight, r.ytHeights, r.probe
		if r.storyboard != nil {
			v.req.storyboard = r.storyboard
		}
		if r.yt.ID != "" {
			v.req.yt, v.req.ytLikes = r.yt, r.ytLikes
		}
		if up := r.upgrade; up != nil {
			go func() { // the other heights arrive while it plays (youtube.go: ytPrepare)
				h, hs := up()
				drawMu.Lock()
				defer drawMu.Unlock()
				if c.vid != v || v.req.ytWant > 0 || len(hs) == 0 {
					return
				}
				v.req.ytHeights = hs
				if h > v.req.ytHeight && v.state != "ended" && v.state != "failed" {
					log.Printf("youtube: changing to %dp now that every height is known", h)
					c.ytSwitchQuality(h)
					return
				}
				c.videoRedraw()
			}()
		}
		if len(r.chapters) > 0 {
			v.req.chapters = r.chapters
		}
		if len(r.subs) > 0 && len(v.req.subs) == 0 {
			v.req.subs, v.subLangs = r.subs, subLangs(r.subs)
			if r.subLang != "" && v.subLang == "" {
				c.videoSetSubs(r.subLang)
			}
		}
		if r.item.Name != "" && v.req.title == "" {
			v.req.title = r.item.Name
		}
		drawMu.Unlock()
	}
	// The torrent starts here, not when the source was tapped: starting the client and adding
	// the magnet can take seconds, and the player is already on screen meanwhile.
	if j := v.req.job; j != nil && v.req.src != nil && engine.jobDead(j) {
		drawMu.Lock()
		v.req.job = nil // closed under us (a page left, an earlier film's drop): start it again
		drawMu.Unlock()
	}
	if v.req.job == nil && v.req.src != nil {
		if !set("torrent", "") {
			return
		}
		j, err := engine.start(v.req.src, false, "", v.req.item)
		drawMu.Lock()
		if c.vid != v {
			drawMu.Unlock()
			if err == nil {
				engine.stopPlay(j)
			}
			return
		}
		if err == nil {
			v.req.job = j
		}
		drawMu.Unlock()
		if err != nil {
			fail(err.Error())
			return
		}
	}
	if !ffmpegInstalled() || !aplayInstalled() || !fastFFmpegReady() && !fastTried {
		if !set("install", "Getting the video player ready (once)…") {
			return
		}
		if err := ensurePlayer(func(msg string) { set("install", msg) }); err != nil {
			fail(err.Error())
			return
		}
	}
	setupSound()
	j := v.req.job
	if j != nil {
		if !set("torrent", "") {
			return
		}
		since := time.Now()
		for {
			st := engine.status(j)
			if st.State == "ready" || st.State == "downloading" || st.State == "saved" {
				break
			}
			// No peers after a while (or a failure): the next best source, by itself.
			stuck := st.State == "resolving" && (time.Since(since) > 25*time.Second && st.All == 0 || time.Since(since) > 50*time.Second && st.Peers == 0)
			if (stuck || st.State == "failed") && len(v.req.alts) > 0 {
				next := v.req.alts[0]
				nj, err := engine.start(next, false, "", v.req.item)
				drawMu.Lock()
				if c.vid != v {
					drawMu.Unlock()
					if err == nil {
						engine.stopPlay(nj)
					}
					return
				}
				v.req.alts = v.req.alts[1:]
				if err == nil {
					engine.stopPlay(j)
					j, v.req.job, since = nj, nj, time.Now()
					seeds := "seeders unknown"
					if n := next.seeders(); n >= 0 {
						seeds = groupDigits(n) + " seeders"
					}
					c.toastVideo("No peers: trying " + next.quality() + " · " + seeds)
					log.Printf("playbox: no peers for %s: trying the next source", st.Name)
				}
				drawMu.Unlock()
				continue
			}
			if st.State == "failed" {
				fail(st.Err)
				return
			}
			select {
			case <-v.ctx.Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
	var url string
	var err error
	if j != nil && engine.status(j).State == "saved" { // it finished downloading meanwhile
		url, err = engine.streamURL(nil, "", engine.status(j).Saved)
	} else if v.req.ua != "" && v.req.local == "" && j == nil {
		url, err = engine.relayURL(v.req.direct, v.req.ua)
	} else {
		url, err = engine.streamURL(j, v.req.direct, v.req.local)
	}
	var audioURL string
	if err == nil && v.req.audioURL != "" && v.req.local == "" {
		audioURL, err = engine.relayURL(v.req.audioURL, v.req.ua)
	}
	if err != nil {
		fail(err.Error())
		return
	}
	if !set("probing", "") {
		return
	}
	var p *videoProbe
	if yp := v.req.probe; yp != nil && j == nil { // YouTube said what it is: no second read
		cp := *yp
		p = &cp
		log.Printf("playbox: %dx%d %s at %s from YouTube's answer (no ffprobe)", p.w, p.h, p.videoCodec, p.rate)
	} else {
		p, err = c.probeOrNextSource(v, &j, &url)
	}
	// A torrent read can fail at the start (its data still arriving, the torrent closed and
	// opened again): try again a few times before saying the film can't be played.
	for try := 1; err != nil && j != nil && try <= 3 && v.ctx.Err() == nil; try++ {
		log.Printf("playbox: reading the film failed (%v): try %d again", err, try)
		if !set("probing", fmt.Sprintf("Trying again (%d of 3)…", try)) {
			return
		}
		select {
		case <-v.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		if engine.jobDead(j) && v.req.src != nil {
			nj, serr := engine.start(v.req.src, false, "", v.req.item)
			if serr != nil {
				err = serr
				break
			}
			drawMu.Lock()
			if c.vid != v {
				drawMu.Unlock()
				engine.stopPlay(nj)
				return
			}
			j, v.req.job = nj, nj
			drawMu.Unlock()
			for st := engine.status(j); st.State == "resolving" && v.ctx.Err() == nil; st = engine.status(j) {
				time.Sleep(300 * time.Millisecond)
			}
			if url, err = engine.streamURL(j, "", ""); err != nil {
				break
			}
		}
		p, err = c.probeOrNextSource(v, &j, &url)
	}
	if v.ctx.Err() != nil {
		return
	}
	if err != nil {
		log.Printf("playbox: can't play: %v", err)
		fail("This film can't be played: " + videoErr(err))
		return
	}
	if k := v.req.audioPick; k > 0 && k <= len(p.audios) {
		p.audio, p.audioCodec = p.audios[k-1].index, p.audios[k-1].codec
	}
	// The tablet's video chip, the way Android played films (hwvideo.go); else the processor.
	if c.hwTry(v, p, url, audioURL) {
		return
	}
	hwMediaIdle()
	drawMu.Lock()
	defer drawMu.Unlock()
	if c.vid != v {
		return
	}
	v.url, v.audioURL, v.probe = url, audioURL, p
	if p.h > 720 || strings.Contains(strings.ToLower(p.videoCodec), "hevc") {
		v.light = true
	}
	// A film no bigger than half the panel (480p, 576p) is made at half size and doubled on
	// the screen: the same picture for a quarter of the work (ffmpeg scaled 480p up to
	// 1920x1080: 8 MB a frame through the pipe, too much for the Atom).
	if dw := float64(p.w) * p.sar; dw > 0 && dw <= float64(c.s.fbW)/2*1.1 && p.h <= c.s.fbH/2 {
		v.light = true
	}
	if p.duration > 0 && v.pos > p.duration-10 {
		v.pos = 0 // it had ended: from the start
	}
	c.videoStart(v.pos, false)
}

// videoStart starts ffmpeg at t seconds; with keepPaused, the first frame shows and the film
// stays paused. Caller holds drawMu.
func (c *console) videoStart(t float64, keepPaused bool) {
	v := c.vid
	if v == nil || v.probe == nil {
		return
	}
	if v.startAt.IsZero() {
		v.startAt = time.Now()
	}
	if v.hw != nil {
		c.hwStart(t, keepPaused)
		return
	}
	if v.run != nil {
		v.run.kill()
		v.run = nil
	}
	tw, th := c.s.fbW, c.s.fbH
	if v.light {
		tw, th = tw/2, th/2
	}
	fw, fh := fitFrame(v.probe, tw, th)
	p := v.probe
	if v.halfRate {
		hp := *p
		hp.rateVal = p.rateVal / 2
		hp.rate = strconv.FormatFloat(hp.rateVal, 'f', 4, 64)
		p = &hp
	}
	run, err := startRun(v.ctx, v.url, v.audioURL, p, t, v.speed, fw, fh, v.light, pbSettingsNow().Volume)
	if err != nil {
		v.state, v.msg = "failed", err.Error()
		c.videoRedraw()
		return
	}
	v.run, v.pos, v.pauseNext = run, t, keepPaused
	if v.frame == nil {
		v.state = "starting"
	} else {
		v.state = "seeking"
	}
	v.drops, v.shown, v.keepSince = 0, 0, time.Time{}
	go c.videoFrames(v, run)
	go c.videoWait(v, run)
}

// videoFrames reads the run's frames and shows each at its time.
func (c *console) videoFrames(v *videoPlayer, run *videoRun) {
	defer close(run.done)
	size := run.fw * run.fh * 4
	bufs := [2][]byte{make([]byte, size), make([]byte, size)}
	dropped := 0
	for i := 0; ; i++ {
		if !run.wait() {
			return
		}
		buf := bufs[i%2]
		if _, err := io.ReadFull(run.vout, buf); err != nil {
			return
		}
		run.mu.Lock()
		if !run.started && !run.audio.Load() {
			run.t0, run.started = time.Now(), true
		}
		run.mu.Unlock()
		ft := float64(i) / run.rate
		for i > 0 {
			now := run.clock()
			if now >= ft-0.004 || run.isKilled() {
				break
			}
			if !run.wait() {
				return
			}
			time.Sleep(time.Duration(math.Min(ft-now, 0.04) * float64(time.Second)))
		}
		late := run.clock() - ft
		drop := late > 2/run.rate && dropped < maxFrameDrops && i > 0
		drawMu.Lock()
		if c.vid != v || v.run != run {
			drawMu.Unlock()
			return
		}
		if drop {
			dropped++
			v.drops++
			drawMu.Unlock()
			continue
		}
		dropped = 0
		v.shown++
		run.frames++
		v.frame, v.fw, v.fh, v.fhalf = buf, run.fw, run.fh, run.half
		v.pos = run.base + ft*run.speed
		if to, cat := skipTo(v.req.segs, v.pos); to > 0 && v.state == "playing" {
			c.toastVideo("Skipped " + sbNames[cat])
			c.videoSeek(to)
			drawMu.Unlock()
			return
		}
		if v.state == "starting" || v.state == "seeking" {
			v.state = "playing"
			c.videoSeekDone(v)
		}
		if v.pauseNext { // a seek while paused: this frame, then paused again
			v.pauseNext = false
			v.state = "paused"
			run.setPaused(true)
		}
		if run.soundErr != "" && v.noSound == "" {
			v.noSound = run.soundErr
			pbLastProblem = run.soundErr + " (on " + soundDev() + ")"
			log.Printf("playbox: %s", run.soundErr)
		}
		c.lastInput = time.Now() // a film playing keeps the screen on
		t0 := time.Now()
		c.videoCompose()
		run.drawT += time.Since(t0)
		if run.statAt.IsZero() {
			run.statAt, run.statRead, run.statCPU = t0, i, procCPU(run.vcmd)
		}
		if d := time.Since(run.statAt); d >= 10*time.Second {
			// What the tablet keeps up with: frames shown and dropped, and what a redraw costs.
			// Decoded vs shown, and how busy ffmpeg was, tell a slow processor (ffmpeg near
			// 100% per thread) from a slow download (ffmpeg idle, waiting for the film).
			n := run.frames - run.statFrames
			cpu := procCPU(run.vcmd)
			dl := ""
			if v.req.job != nil {
				st := engine.shownStatus(v.req.job)
				dl = fmt.Sprintf(", download %s/s from %d peers", humanBytes(st.Speed), st.Peers)
			}
			log.Printf("playbox: picture %dx%d%s at %.1f of %.0f frames a second (decoded %.1f, %d dropped), redraw %.0f ms, overlay drawn %d times, %s ffmpeg busy %.0f%%%s",
				run.fw, run.fh, map[bool]string{true: " doubled", false: ""}[run.half], float64(n)/d.Seconds(), run.rate,
				float64(i-run.statRead)/d.Seconds(), v.drops, float64(run.drawT.Milliseconds())/float64(max(n, 1)), v.ovBuilds-run.statBuilds,
				map[bool]string{true: "fast", false: "Alpine's"}[fastFFmpegReady()], (cpu-run.statCPU)/d.Seconds()*100, dl)
			run.statAt, run.statFrames, run.statBuilds, run.drawT, run.statRead, run.statCPU = time.Now(), run.frames, v.ovBuilds, 0, i, cpu
		}
		c.videoKeepUp(v)
		if time.Since(v.lastSave) > videoSaveEvery {
			c.videoSavePos()
		}
		drawMu.Unlock()
	}
}

// videoKeepUp watches how many frames are skipped: if more than a third over ten seconds,
// the picture goes lighter (half the resolution), at the same time. Caller holds drawMu.
func (c *console) videoKeepUp(v *videoPlayer) {
	if v.halfRate || v.state != "playing" || v.run == nil {
		return
	}
	if v.keepSince.IsZero() {
		v.keepSince = time.Now()
	}
	if time.Since(v.keepSince) < 6*time.Second {
		return
	}
	n := v.drops + v.shown
	if n >= 3 && v.drops*3 > n && v.req.lower != nil {
		low := v.req.lower
		v.req.lower = nil
		u, err := engine.relayURL(low.video.URL, v.req.ua)
		au := ""
		if err == nil && low.audio.URL != "" {
			au, err = engine.relayURL(low.audio.URL, v.req.ua)
		}
		if err == nil {
			log.Printf("playbox: %d of %d frames late: %dp instead", v.drops, n, low.height)
			v.url, v.audioURL = u, au
			c.toastVideo(fmt.Sprintf("%dp, to keep up", low.height))
			c.videoStart(v.pos, false)
			return
		}
	}
	if n >= 3 && v.drops*3 > n && !v.light {
		log.Printf("playbox: %d of %d frames late: lighter picture", v.drops, n)
		v.light = true
		c.toastVideo("Lighter picture, to keep up")
		c.videoStart(v.pos, false)
		return
	}
	if n >= 3 && v.drops*3 > n && v.probe != nil && v.probe.rateVal > 15 {
		// Half size and still behind: half the frames, each one shown on time, rather than
		// a few at random.
		log.Printf("playbox: %d of %d frames late at half size: half the frame rate", v.drops, n)
		v.halfRate = true
		c.toastVideo("Fewer frames, to keep up")
		c.videoStart(v.pos, false)
		return
	}
	v.drops, v.shown, v.keepSince = 0, 0, time.Time{}
}

// videoWait waits for the picture's ffmpeg to end and says how: the end of the film, or a
// failure (a broken stream starts again where it stopped).
func (c *console) videoWait(v *videoPlayer, run *videoRun) {
	err := run.vcmd.Wait()
	<-run.done
	drawMu.Lock()
	defer drawMu.Unlock()
	if c.vid != v || v.run != run {
		run.kill()
		return
	}
	if err == nil && run.audio.Load() { // the picture ended: let the sound finish its last moment
		drawMu.Unlock()
		time.Sleep(time.Duration(audioLatency * float64(time.Second)))
		drawMu.Lock()
		if c.vid != v || v.run != run {
			run.kill()
			return
		}
	}
	run.kill()
	v.run = nil
	near := v.probe.duration <= 0 || v.pos >= v.probe.duration-8
	switch {
	case err == nil && near:
		c.videoEnded()
	case run.frames > 0 && v.restarts < 3 && !near:
		// The stream broke off (a torrent stalling, a connection dropped): carry on.
		v.restarts++
		log.Printf("playbox: ffmpeg stopped at %s (%v): starting again", clockText(v.pos), err)
		c.videoStart(v.pos, false)
		return
	case err == nil:
		c.videoEnded()
	default:
		msg := run.errs.last()
		if msg == "" {
			msg = err.Error()
		}
		v.state, v.msg = "failed", "Playback failed: "+msg
		pbLastProblem = v.msg
		v.controls = true
	}
	c.videoRedraw()
}

func (c *console) videoEnded() {
	v := c.vid
	v.state = "ended"
	if v.probe.duration > 0 {
		v.pos = v.probe.duration
	}
	c.videoSavePos()
	v.controls = true
	if next := v.req.onEnd; next != nil { // Up Next: the next one, after a moment
		time.AfterFunc(1500*time.Millisecond, func() {
			drawMu.Lock()
			defer drawMu.Unlock()
			if c.vid == v && v.state == "ended" {
				next()
			}
		})
	}
}

// videoTicker redraws the player while no picture is moving: about 30 times a second while it
// loads or seeks (the spinner turns, the clock and the numbers update live), slower if a redraw
// takes longer, so touches still get the screen; otherwise four times a second, to hide the
// controls and the HUD on time.
func (c *console) videoTicker(v *videoPlayer) {
	if v.ticker {
		return
	}
	v.ticker = true
	go func() {
		for {
			wait := 250 * time.Millisecond
			vsync := false
			drawMu.Lock()
			if c.vid != v {
				drawMu.Unlock()
				return
			}
			if v.hw != nil {
				c.hwTick(v)
				wait = 100 * time.Millisecond
			}
			c.soundArrived(v)
			if c.vid != v { // it was opened again for the earbuds
				drawMu.Unlock()
				return
			}
			c.videoPreviewsAhead(v)
			c.videoWarm(v)
			if v.state == "playing" && time.Since(v.loadAt) > 3*time.Second {
				c.videoMoreLoad(v) // ready before the sheet opens
			}
			switch {
			case v.frame == nil && v.state != "failed" || v.state == "seeking" || v.state == "starting":
				// The spinner alone at every step; the text (and everything live) 4 times a second.
				t0 := time.Now()
				every := 250 * time.Millisecond
				if v.frame != nil { // seeking over the picture: the whole controls are drawn again
					every = time.Second
				}
				text := time.Since(v.textAt) >= every
				if text {
					v.textAt = t0
				}
				if text && v.frame == nil && v.overlay != nil {
					// The words: drawn off the lock when they changed, then swapped in (drawing
					// them under it stalled the spinner four times a second on the tablet).
					c.videoLoadingText(v)
					text = false
				}
				c.videoLoadingFrame(text)
				v.noteSpinFrame(time.Since(t0))
				// The next frame at the panel's next refresh; a slow frame leaves the touches
				// as much time again before the next.
				wait, vsync = max(time.Since(t0)-8*time.Millisecond, 0), true
			case v.controls && v.state == "playing" && time.Now().After(v.ctlUntil) && !v.touch.down && !v.menuOpen && !v.qualityOpen && !v.ccOpen:
				v.controls = false
				c.videoRedraw()
			case v.hud != "" && time.Now().After(v.hudUntil):
				v.hud = ""
				c.videoRedraw()
			case v.bar != "" && time.Now().After(v.barUntil) && !v.touch.down:
				v.bar = ""
				c.videoRedraw()
			}
			drawMu.Unlock()
			time.Sleep(wait)
			if vsync && !waitVsync(c.s) {
				time.Sleep(16 * time.Millisecond)
			}
		}
	}()
}

// closeVideo stops the film and goes back to where it was opened. Caller holds drawMu.
func (c *console) closeVideo() {
	v := c.vid
	if v == nil {
		return
	}
	from := v.req.from
	if from == modeVideo {
		from = modePlaybox
	}
	c.stopVideo()
	c.setMode(from)
}

// stopVideo stops the film (where it is is kept), without changing the screen. Caller holds
// drawMu.
func (c *console) stopVideo() {
	v := c.vid
	if v == nil {
		return
	}
	c.videoSavePos()
	if v.run != nil {
		v.run.kill()
	}
	c.hwStop(v)
	v.cancel()
	c.vid = nil
	engine.stopPlay(v.req.job)
	c.s.shadowStale = true // the frames went out without it
}

// videoSavePos keeps where the film is, for Continue Watching. Caller holds drawMu.
func (c *console) videoSavePos() {
	v := c.vid
	if v == nil || v.probe == nil || v.probe.duration <= 0 {
		return
	}
	v.lastSave = time.Now()
	it, ep, label, pos, dur := v.req.item, v.req.episode, v.req.epLabel, v.pos, v.probe.duration
	if f := v.req.onPos; f != nil {
		go f(pos, dur)
	}
	if it.ID != "" {
		go pbLib.record(it, ep, label, pos, dur, v.req.hasNext)
	}
}

// chapterAt is the chapter playing at t (-1: none).
func chapterAt(chs []ytChapter, t float64) int {
	k := -1
	for i, ch := range chs {
		if ch.Start <= t+0.5 {
			k = i
		}
	}
	return k
}

// --- controls -------------------------------------------------------------------------------

func (c *console) videoShowControls(on bool) {
	v := c.vid
	v.controls = on
	v.ctlUntil = time.Now().Add(ctlShowFor)
}

func (c *console) videoTogglePause() {
	v := c.vid
	switch {
	case v.state == "ended":
		v.restarts = 0
		c.videoStart(0, false)
	case v.state == "failed":
		v.restarts, v.msg = 0, ""
		if v.probe == nil {
			v.state, v.loadAt = "starting", time.Now()
			go c.videoPrepare(v)
		} else {
			c.videoStart(v.pos, false)
		}
	case v.state == "paused" && v.hw != nil:
		v.state = "playing"
		v.hw.send("start")
		v.hw.lastMove = time.Now()
		v.ctlUntil = time.Now().Add(ctlShowFor)
	case v.hw != nil && (v.state == "playing" || v.state == "seeking"):
		v.state = "paused"
		v.hw.send("pause")
		c.videoSavePos()
	case v.state == "paused":
		v.state = "playing"
		if v.run == nil {
			c.videoStart(v.pos, false)
		} else {
			v.run.setPaused(false)
		}
		v.ctlUntil = time.Now().Add(ctlShowFor)
	case v.run != nil:
		v.state = "paused"
		v.run.setPaused(true)
		c.videoSavePos()
	}
}

// videoSeek goes to t seconds (paused stays paused, on the new frame). Caller holds drawMu.
func (c *console) videoSeek(t float64) {
	v := c.vid
	if v.probe == nil || v.state == "failed" && v.frame == nil {
		return
	}
	if v.probe.duration > 0 {
		t = min(t, v.probe.duration-1)
	}
	t = max(t, 0)
	if videoSeekHook != nil {
		v.nudging, v.nudgeGen = false, v.nudgeGen+1
		videoSeekHook(t)
		return
	}
	v.nudging, v.nudgeGen = false, v.nudgeGen+1 // a newer place than the taps on ±10
	v.restarts = 0
	c.videoStart(t, v.state == "paused")
	v.ctlUntil = time.Now().Add(ctlShowFor)
}

// videoSeekDone: the film plays (or holds) at its new place: the controls go away soon, as
// nobody asked for them since the finger lifted. Caller holds drawMu.
func (c *console) videoSeekDone(v *videoPlayer) {
	if !v.openLog && v.state == "playing" || !v.openLog && v.state == "paused" {
		v.openLog = true
		c.videoOpenedLog(v)
	}
	if v.state == "playing" && v.controls && !v.touch.down {
		if soon := time.Now().Add(1500 * time.Millisecond); v.ctlUntil.After(soon) {
			v.ctlUntil = soon
		}
	}
}

// videoSeekHook, in tests, takes a seek instead of doing it.
var videoSeekHook func(float64)

// videoRestart starts the film again where it is (after a change of speed or picture),
// paused if it was. Caller holds drawMu.
func (c *console) videoRestart() {
	v := c.vid
	if v.probe == nil || v.state == "ended" || v.state == "failed" {
		return
	}
	if v.hw != nil {
		if v.speed != 1 { // the chip's player has no speeds (Android 4.2)
			c.hwFallback(v, "speed "+strconv.FormatFloat(v.speed, 'g', -1, 64))
		}
		return
	}
	c.videoStart(v.pos, v.state == "paused")
}

// videoSetSubs picks a subtitle language and loads its first file. Caller holds drawMu.
func (c *console) videoSetSubs(lang string) {
	v := c.vid
	v.subLang, v.cues, v.subMsg, v.subText = lang, nil, "", ""
	if lang == "" {
		return
	}
	files := subsFor(v.req.subs, lang)
	if len(files) == 0 {
		return
	}
	v.subMsg = "Loading subtitles…"
	go func() {
		var cues []subCue
		var err error
		for _, f := range files[:min(len(files), 3)] { // the first that reads
			if cues, err = loadSubtitles(f); err == nil && len(cues) > 0 {
				break
			}
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.vid != v || v.subLang != lang {
			return
		}
		v.cues, v.subMsg = cues, ""
		if len(cues) == 0 {
			v.subMsg = "Subtitle failed to load"
			if err == nil {
				v.subMsg = "No readable subtitle cues"
			}
		}
		c.videoRedraw()
	}()
}

func (c *console) toastVideo(s string) {
	v := c.vid
	if v == nil {
		return
	}
	v.hud, v.hudUntil = s, time.Now().Add(2500*time.Millisecond)
}

var videoSpeeds = []float64{1, 1.25, 1.5, 2, 0.5, 0.75}

// videoTap handles a control. Caller holds drawMu.
func (c *console) videoTap(id string) {
	if c.videoMoreTap(id) {
		return
	}
	v := c.vid
	v.ctlUntil = time.Now().Add(ctlShowFor)
	if i, ok := strings.CutPrefix(id, "v:q:"); ok {
		v.qualityOpen = false
		if k, err := strconv.Atoi(i); err == nil && k >= 0 && k < len(v.ytQualities) {
			c.ytSwitchQuality(v.ytQualities[k])
			return
		}
		if k, err := strconv.Atoi(i); err == nil && k >= 0 && k < len(v.qualityList) {
			c.videoSwitchSource(v.qualityList[k])
			return
		}
		c.videoRedraw()
		return
	}
	if id == "v:c:style" { // the CC list's last row: the style page of the settings panel
		v.ccOpen, v.menuOpen, v.menuPage = false, true, "subs"
		c.videoRedraw()
		return
	}
	if i, ok := strings.CutPrefix(id, "v:c:"); ok {
		v.ccOpen = false
		langs := append([]string{""}, v.subLangs...)
		if k, err := strconv.Atoi(i); err == nil && k >= 0 && k < len(langs) && langs[k] != v.subLang {
			if v.req.item.Type == "youtube" { // kept: the next videos start the same way
				cfg := pbSettingsNow()
				cfg.NoAutoCC = langs[k] == ""
				cfg.save()
			}
			c.videoSetSubs(langs[k])
			if langs[k] == "" {
				c.toastVideo("Subtitles off")
			} else {
				c.toastVideo("Subtitles: " + langName(langs[k]))
			}
		}
		c.videoRedraw()
		return
	}
	if c.videoMenuTap(id) {
		return
	}
	switch id {
	case "v:quality":
		v.qualityOpen = !v.qualityOpen
		v.ccOpen, v.menuOpen = false, false
	case "v:close":
		c.closeVideo()
		return
	case "v:play":
		c.videoTogglePause()
	case "v:back":
		c.videoNudge(-10)
	case "v:fwd":
		c.videoNudge(10)
	case "v:cc": // the CC icon: a short list, Off and the languages (videoCCParts)
		v.ccOpen = !v.ccOpen
		v.qualityOpen, v.menuOpen = false, false
	case "v:speed": // its list
		c.videoChoiceTap("v:m:pg:speed")
		return
	case "v:more":
		v.side.open = false
		if v.hw != nil {
			c.hwPlace(v)
		}
		c.videoMoreToggle()
	case "v:comments", "v:side:close":
		c.videoSideToggle()
		return
	case "v:channel":
		c.videoToChannel()
		return
	case "v:nextch":
		if k := chapterAt(v.req.chapters, v.pos); k+1 < len(v.req.chapters) {
			c.videoSeek(v.req.chapters[k+1].Start)
			c.toastVideo(v.req.chapters[k+1].Title)
		}
	case "v:flip":
		cfg := pbSettingsNow()
		cfg.Flip = !cfg.Flip
		cfg.save()
		if v.hw != nil {
			c.hwPlace(v)
		}
	case "v:light":
		v.light = !v.light
		c.videoRestart()
		c.toastVideo(map[bool]string{true: "Lighter picture", false: "Full picture"}[v.light])
	}
	c.videoRedraw()
}

// videoKey: the volume keys change the volume while a film plays. Caller holds drawMu.
func (c *console) videoKey(up bool) {
	cfg := pbSettingsNow()
	cfg.Volume = min(max(cfg.Volume+map[bool]int{true: 10, false: -10}[up], 0), 150)
	cfg.save()
	if c.vid.run != nil {
		c.vid.run.volume.Store(int32(cfg.Volume))
	}
	if h := c.vid.hw; h != nil {
		h.send("vol %d", min(cfg.Volume, 100)*10)
	}
	c.toastVideo(fmt.Sprintf("Volume %d%%", cfg.Volume))
	c.videoRedraw()
}

// landscape turns a touch (portrait) into the picture's own coordinates.
func (c *console) landscape(x, y int) (int, int) {
	fx, fy := c.s.rot.toFB(x, y, c.s.fbW, c.s.fbH)
	if pbSettingsNow().Flip {
		return c.s.fbW - 1 - fx, c.s.fbH - 1 - fy
	}
	return fx, fy
}

// videoTouch handles a finger on the player. Caller holds drawMu.
func (c *console) videoTouch(p TouchPoint) {
	v := c.vid
	if v == nil {
		return
	}
	t := &v.touch
	x, y := c.landscape(p.X, p.Y)
	W, H := c.s.fbW, c.s.fbH
	switch {
	case p.Down:
		*t = videoTouch{down: true, x0: x, y0: y, x: x, y: y, slot: p.Slot, lastTapAt: t.lastTapAt, lastTapX: t.lastTapX}
		t.noteMove(x, y)
		t.startBrightness, t.startVolume = c.cfg.Brightness, pbSettingsNow().Volume
		v.more.glide.drop()
		if c.videoSideTouch(p, x, y) {
			return
		}
		if v.controls && !v.menuOpen && !v.qualityOpen && !v.ccOpen && v.probe != nil && v.probe.duration > 0 {
			// The whole timeline band answers (the line itself is thin), from the first touch.
			if tr := c.videoTrack(); (image.Point{x, y}).In(image.Rect(tr.Min.X-80, tr.Min.Y-30, tr.Max.X+80, H)) && !v.more.open {
				t.kind, t.scrubbing = "scrub", true
				v.scrub = c.trackTime(x)
				c.videoWantPreview(v, v.scrub)
				c.onFrame(&v.gest, func() { c.videoGestureFrame("scrub") })
			}
		}
		if t.kind == "" {
			c.videoPress(x, y)
		}
	case p.Moved && t.down:
		t.x, t.y = x, y
		t.noteMove(x, y)
		if t.kind == "side" {
			c.videoSideTouch(p, x, y)
			return
		}
		dx, dy := x-t.x0, y-t.y0
		if v.more.open && t.y0 >= H-moreSheetH && (t.kind == "more" || abs(dx) >= 12) {
			if t.kind != "more" {
				v.press = button{}
				t.kind, t.moved, t.startVal = "more", true, v.more.off
			}
			v.more.off = c.videoMoreClamp(t.startVal - dx)
			c.onFrame(&v.gest, c.videoMoreFrame)
			return
		}
		if t.kind == "scrub" { // follows the finger from the first pixel (no slop)
			t.moved = t.moved || abs(dx) >= 6
			v.scrub = c.trackTime(x)
			v.ctlUntil = time.Now().Add(ctlShowFor)
			c.videoWantPreview(v, v.scrub)
			c.onFrame(&v.gest, func() { c.videoGestureFrame("scrub") })
			return
		}
		if !t.moved && abs(dx) < 24 && abs(dy) < 24 {
			return
		}
		if !t.moved {
			t.moved = true
			if v.press.id != "" { // a slide, not a tap
				v.press = button{}
				c.videoRedraw()
			}
			if t.kind == "" && !pbSettingsNow().NoGestures && !v.menuOpen && !v.qualityOpen && !v.ccOpen && abs(dy) > abs(dx) {
				if t.x0 < c.videoAreaW()/2 {
					t.kind = "bright"
				} else {
					t.kind = "volume"
				}
			}
			// Count from where the slop ended: no jump when the bar appears.
			t.y0, dy = y, 0
		}
		// Half the screen's height is the whole brightness range, 100 points (2026-12-05: a whole
		// screen was too much sliding). The move only records the value; the backlight, the
		// sound and the bar are set once a frame, from the latest (videoBarFrame).
		switch t.kind {
		case "bright":
			b := min(max(t.startBrightness-dy*barPoints/H, 5), 100)
			v.bar, v.barVal, v.barUntil = "bright", b, time.Now().Add(900*time.Millisecond)
			c.onFrame(&v.gest, c.videoBarFrame)
		case "volume":
			vol := min(max(t.startVolume-dy*barPoints/H, 0), 150)
			v.bar, v.barVal, v.barUntil = "volume", vol, time.Now().Add(900*time.Millisecond)
			c.onFrame(&v.gest, c.videoBarFrame)
		}
	case p.Up && t.down:
		t.down = false
		pressed := v.press.id != ""
		v.press = button{}
		if t.kind == "side" {
			v.gest.flush()
			c.videoSideTouch(p, x, y)
			return
		}
		if t.kind == "more" {
			v.gest.flush()
			if vel := -t.velX(); abs(int(vel)) > 200 {
				c.videoGlideWith(&v.more.glide, c.videoMoreFrame, flingMotion(float64(v.more.off), vel, 0, float64(c.videoMoreClamp(1<<30))), func(o int) {
					v.more.off = c.videoMoreClamp(o)
				})
			}
			return
		}
		v.gest.drop()
		switch {
		case t.kind == "scrub":
			// The film played on while the finger slid; it goes to the new place now.
			at := v.scrub
			v.scrub = -1
			if at >= 0 {
				c.videoSeek(at)
			}
			c.videoRedraw()
			return
		case t.kind == "bright":
			c.videoBarApply()
			c.cfg.save()
			c.videoGestureFrame("bar")
			return
		case t.kind == "volume":
			c.videoBarApply()
			pbSettingsNow().save()
			c.videoGestureFrame("bar")
			return
		case t.moved:
			if pressed {
				c.videoRedraw()
			}
			return
		}
		// A tap: a control, or the controls shown/hidden. With a panel open only its own rows
		// answer (videoHit); anywhere else closes it.
		if b, ok := c.videoHit(x, y); ok {
			c.videoTap(b.id)
			return
		}
		switch {
		case v.menuOpen:
			v.menuOpen = false
			c.videoRedraw()
			return
		case v.more.open:
			v.more.open = false
			v.ctlUntil = time.Now().Add(ctlShowFor)
			c.videoRedraw()
			return
		case v.ccOpen:
			v.ccOpen = false
			c.videoRedraw()
			return
		case v.qualityOpen:
			v.qualityOpen = false
			c.videoRedraw()
			return
		}
		// Two quick taps on a side: back or forward 10 seconds; each tap more while they are
		// being added up, 10 more.
		if side := map[bool]int{true: -10, false: 10}[x < W/3]; v.probe != nil && (x < W/3 || x > W*2/3) {
			again := v.nudging && (v.nudgeBy < 0) == (side < 0)
			if again || time.Since(t.lastTapAt) < 350*time.Millisecond && (x < W/3) == (t.lastTapX < W/3) {
				t.lastTapAt = time.Time{}
				c.videoNudge(side)
				c.videoRedraw()
				return
			}
		}
		t.lastTapAt, t.lastTapX = time.Now(), x
		if v.state == "playing" || v.state == "seeking" || v.state == "starting" {
			c.videoShowControls(!v.controls)
		} else {
			c.videoShowControls(true)
		}
		c.videoRedraw()
	}
}

// --- drawing --------------------------------------------------------------------------------

// The overlay is drawn in small transparent pictures (the bars, the buttons, a subtitle)
// in landscape coordinates, laid over each frame where they have ink.

type ovSpan struct{ x0, x1 int }

type ovPart struct {
	img       *image.RGBA // premultiplied
	x, y      int
	spans     [][]ovSpan
	solid     bool // every pixel in spans is opaque, from row solidFrom down
	solidFrom int
	live      bool // part of the loading screen, redrawn alone a few times a second
	spin      bool // the spinner, redrawn alone at every frame
	clock     bool // the loading screen's running clock, redrawn with it

	redrawn bool // its picture is drawn again in place: never taken for the one drawn before
}

func newOvPart(w, h, x, y int) *ovPart {
	return &ovPart{img: image.NewRGBA(image.Rect(0, 0, w, h)), x: x, y: y}
}

// seal works out where the part has ink, row by row, so blending skips the rest.
func (o *ovPart) seal() *ovPart {
	b := o.img.Rect
	o.spans = make([][]ovSpan, b.Dy())
	for y := 0; y < b.Dy(); y++ {
		row := o.img.Pix[y*o.img.Stride:]
		in := -1
		for x := 0; x <= b.Dx(); x++ {
			ink := x < b.Dx() && row[4*x+3] != 0
			if ink && in < 0 {
				in = x
			} else if !ink && in >= 0 {
				o.spans[y] = append(o.spans[y], ovSpan{in, x})
				in = -1
			}
		}
	}
	return o
}

// ovRound fills a rounded rectangle with a translucent colour (premultiplied), anti-aliased.
func ovRound(img *image.RGBA, r image.Rectangle, rad int, c color.RGBA) {
	r = r.Intersect(img.Rect)
	rad = min(rad, r.Dx()/2, r.Dy()/2)
	full := float64(c.A) / 255
	put := func(p []byte, a float64) {
		k := 1 - a
		p[0] = uint8(float64(c.R)*a + float64(p[0])*k)
		p[1] = uint8(float64(c.G)*a + float64(p[1])*k)
		p[2] = uint8(float64(c.B)*a + float64(p[2])*k)
		p[3] = uint8(255*a + float64(p[3])*k)
	}
	var onClear [4]byte // the colour over nothing: most of a shape, worked out once
	put(onClear[:], full)
	ink := binary.LittleEndian.Uint32(onClear[:])
	solid := func(y, x0, x1 int) {
		if x0 >= x1 {
			return
		}
		row := img.Pix[img.PixOffset(x0, y):][:4*(x1-x0)]
		for ; len(row) >= 4; row = row[4:] {
			if c.A == 255 || binary.LittleEndian.Uint32(row) == 0 {
				binary.LittleEndian.PutUint32(row, ink)
			} else {
				put(row[:4:4], full)
			}
		}
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		if y >= r.Min.Y+rad && y < r.Max.Y-rad {
			solid(y, r.Min.X, r.Max.X)
			continue
		}
		cy := float64(y) + 0.5
		dy := cy - math.Max(float64(r.Min.Y+rad), math.Min(cy, float64(r.Max.Y-rad)))
		corner := func(x0, x1, ccx int) { // only the corners need the distance
			for x := x0; x < x1; x++ {
				cov := 1.0
				if d := math.Hypot(float64(x)+0.5-float64(ccx), dy); d > float64(rad)-0.5 {
					cov = math.Max(0, float64(rad)+0.5-d)
				}
				if cov > 0 {
					o := img.PixOffset(x, y)
					put(img.Pix[o:o+4:o+4], full*cov)
				}
			}
		}
		corner(r.Min.X, r.Min.X+rad, r.Min.X+rad)
		solid(y, r.Min.X+rad, r.Max.X-rad)
		corner(r.Max.X-rad, r.Max.X, r.Max.X-rad)
	}
}

func ovCircle(img *image.RGBA, cx, cy, rad int, c color.RGBA) {
	ovRound(img, image.Rect(cx-rad, cy-rad, cx+rad, cy+rad), rad, c)
}

var (
	ovGlass = color.RGBA{0, 0, 0, 150}
	ovWhite = rgb(0xffffff)
)

// ovText draws white text with a soft dark edge (readable on any picture).
func ovText(img *image.RGBA, f font.Face, x, y int, s string, edge bool) {
	s = visual(s)
	if edge {
		for _, d := range [][2]int{{-2, 0}, {2, 0}, {0, -2}, {0, 2}, {-2, -2}, {2, 2}, {-2, 2}, {2, -2}} {
			ui.DrawText(img, f, x+d[0], y+d[1], color.RGBA{0, 0, 0, 200}, s)
		}
	}
	ui.DrawText(img, f, x, y, ovWhite, s)
}

func ovTextCenter(img *image.RGBA, f font.Face, cx, cy int, s string) {
	m := f.Metrics()
	h := (m.Ascent + m.Descent).Ceil()
	ovText(img, f, cx-ui.TextWidth(f, visual(s))/2, cy-h/2+m.Ascent.Ceil(), s, false)
}

// videoTrack is the timeline's rectangle (landscape).
func (c *console) videoTrack() image.Rectangle {
	W, H := c.videoAreaW(), c.s.fbH
	return image.Rect(150, H-ovTrackY-5, W-150, H-ovTrackY+5) // 10 px, almost the whole width
}

// videoTrackPart is the timeline's line alone, a thin part (redrawn at every frame while a
// finger slides it, so it's made of fills, not per-pixel round shapes): grey, lighter where
// the film is downloaded, red where played, gaps at chapters, the red knob. tr in landscape
// screen pixels; have and kx from tr's left edge (have -1: unknown). Caller holds drawMu.
func (c *console) videoTrackPart(tr image.Rectangle, have, kx int, dur float64) *ovPart {
	const knob = 20
	p := newOvPart(c.videoAreaW(), 2*knob+8, 0, (tr.Min.Y+tr.Max.Y)/2-knob-4)
	cy := knob + 4
	r := image.Rect(tr.Min.X, cy-tr.Dy()/2, tr.Max.X, cy+tr.Dy()/2)
	bar := func(x0, x1 int, col color.RGBA) {
		if x1 <= x0 {
			return
		}
		rad := r.Dy() / 2
		ui.Fill(p.img, image.Rect(x0+rad, r.Min.Y, max(x1-rad, x0+rad), r.Max.Y), col)
		ovCircle(p.img, x0+rad, cy, rad, col)
		ovCircle(p.img, max(x1-rad, x0+rad), cy, rad, col)
	}
	bar(r.Min.X, r.Max.X, color.RGBA{125, 125, 125, 255}) // solid: the caps are blended over the fill
	if have >= 0 {
		bar(r.Min.X, r.Min.X+max(have, r.Dy()), color.RGBA{200, 200, 200, 255})
	}
	v := c.vid
	if dur > 0 && len(v.req.chapters) > 1 { // chapters: a gap in the line where each starts
		for _, ch := range v.req.chapters[1:] {
			if ch.Start > 0 && ch.Start < dur {
				x := r.Min.X + int(float64(r.Dx())*ch.Start/dur)
				ui.Fill(p.img, image.Rect(x-3, r.Min.Y, x+3, r.Max.Y), color.RGBA{})
			}
		}
	}
	if dur > 0 {
		x := r.Min.X + kx
		bar(r.Min.X, max(x, r.Min.X+r.Dy()), ovRed)
		ovCircle(p.img, x, cy, knob, ovRed)
	}
	return p.seal()
}

// The overlay's bands (landscape): the top row's height and centre, the bottom band's height,
// and the timeline's centre above the bottom edge. Inside a 16:9 film's picture (60 px of black
// above and below it on this panel), so nothing hangs into the black bands.
const (
	ovTopH   = 230
	ovTopRow = 130
	ovBotH   = 250
	ovTrackY = 100
)

// ovRed is the played part of the timeline (YouTube's red).
var ovRed = color.RGBA{255, 40, 40, 255}

// ovFade darkens a band softly towards the screen's edge (top: fading downwards), so white
// text and buttons read on any picture.
func ovFade(img *image.RGBA, top bool) {
	h := img.Rect.Dy()
	for y := 0; y < h; y++ {
		d := y
		if !top {
			d = h - 1 - y
		}
		a := uint8(150 * (h - d) * (h - d) / (h * h)) // strongest at the edge
		if a == 0 {
			continue
		}
		row := img.Pix[y*img.Stride : y*img.Stride+4*img.Rect.Dx()]
		for x := 0; x < len(row); x += 4 {
			row[x], row[x+1], row[x+2], row[x+3] = 0, 0, 0, a
		}
	}
}

func (c *console) trackTime(x int) float64 {
	v := c.vid
	tr := c.videoTrack()
	f := float64(x-tr.Min.X) / float64(tr.Dx())
	return min(max(f, 0), 1) * v.probe.duration
}

// videoOverlay draws the controls and the rest over the picture, as parts.
func (c *console) videoOverlay() []*ovPart {
	v := c.vid
	f := apple()
	W, H := c.videoAreaW(), c.s.fbH
	var parts []*ovPart
	v.buttons = v.buttons[:0]
	loading := v.frame == nil
	if loading || v.controls || v.state == "paused" || v.state == "ended" || v.state == "failed" {
		// The top: close, the title; CC, speed, turn, on the right. Kept while its labels stay.
		topKey := fmt.Sprint(loading, v.req.title, loading, len(v.req.chapters) > 1, v.hw == nil, v.light, v.speed, v.subLangs, v.subLang, c.videoQualityLabel(), W, v.req.yt.ChannelID)
		parts = append(parts, c.ovKeep("top", topKey, func(add func(string, image.Rectangle)) *ovPart {
			// A clean row like a modern landscape player (2026-12-05, the user's marked photo):
			// close on the left, the title in one line, the buttons on the right with even gaps,
			// all on a soft fade so the text reads on any picture. Laid out right to left first,
			// so the title stops before the buttons instead of running under them.
			top := newOvPart(W, ovTopH, 0, 0)
			ovFade(top.img, true)
			const cy, ph, gap = ovTopRow, 84, 34
			line(top.img, 63, cy-19, 101, cy+19, 6, ovWhite) // close: a plain cross, as the YouTube app
			line(top.img, 101, cy-19, 63, cy+19, 6, ovWhite)
			add("v:close", image.Rect(20, cy-70, 150, cy+70))
			rx := W - 70
			box := func(w int) image.Rectangle {
				r := image.Rect(rx-w, cy-ph/2, rx, cy+ph/2)
				rx -= w + gap
				return r
			}
			pill := func(id, label string) { // a plain icon or word, no capsule behind it
				r := box(max(ui.TextWidth(f.title, visual(label)), 56))
				m := f.title.Metrics()
				ovText(top.img, f.title, (r.Min.X+r.Max.X)/2-ui.TextWidth(f.title, visual(label))/2, cy-(m.Ascent+m.Descent).Ceil()/2+m.Ascent.Ceil(), label, true)
				add(id, r.Inset(-gap/2))
			}
			// iconPill: a badge drawn like the CC sign (a rounded box with letters; filled when
			// on), with a short label after it when there is one.
			iconPill := func(id, badge, label string, on bool) {
				bw := ui.TextWidth(f.callout, badge) + 26
				w := bw
				if label != "" {
					w += ui.TextWidth(f.callout, label) + 14
				}
				r := box(w)
				b := image.Rect(r.Min.X, cy-24, r.Min.X+bw, cy+24)
				ovRound(top.img, b, 9, ovWhite)
				ink := color.RGBA{0, 0, 0, 255}
				if !on {
					ovRound(top.img, b.Inset(4), 6, color.RGBA{0, 0, 0, 255})
					ink = ovWhite
				}
				m := f.callout.Metrics()
				ty := cy - (m.Ascent+m.Descent).Ceil()/2 + m.Ascent.Ceil()
				ui.DrawText(top.img, f.callout, b.Min.X+13, ty, ink, badge)
				if label != "" {
					ovText(top.img, f.callout, b.Max.X+14, ty, label, true)
				}
				add(id, r.Inset(-gap/2))
			}
			// Right to left, as the YouTube app: settings last, then subtitles and quality, then
			// turning and speed. The picture's size (SD/HD) is in ⚙ (Picture).
			if !loading {
				pill("v:menu", "⚙")
			}
			if !loading && len(v.subLangs) > 0 {
				iconPill("v:cc", "CC", "", v.subLang != "")
			}
			if q := c.videoQualityLabel(); !loading && q != "" {
				iconPill("v:quality", qualityBadge(q), q, false)
			}
			pill("v:flip", "⟲")
			if !loading {
				pill("v:speed", strconv.FormatFloat(v.speed, 'g', -1, 64)+"×")
			}
			// The title in bold, the channel under it, from after the cross to before the icons.
			tx, tw := 150, rx+gap-50-150
			if tw > 120 {
				sub := ""
				if v.req.item.Type == "youtube" {
					sub = v.req.item.ReleaseInfo
					if v.req.yt.Channel != "" {
						sub = v.req.yt.Channel
					}
				}
				ty := cy + 8
				if sub != "" {
					ty = cy - 6
					if v.req.yt.ChannelID != "" { // the channel: its page, the film in a mini player
						sub += "  ›"
						add("v:channel", image.Rect(tx-10, cy+10, tx+min(ui.TextWidth(f.callout, sub)+30, tw), cy+70))
					}
					ovText(top.img, f.callout, tx, cy+44, clip(f.callout, sub, tw), true)
				}
				ovText(top.img, f.title, tx, ty, clip(f.title, v.req.title, tw), true)
			}
			return top.seal()
		}))
	}
	if !loading && (v.controls || v.state == "paused" || v.state == "ended" || v.state == "failed") {
		st := videoStatusNow()
		parts = append(parts, c.ovKeep("status", st.key()+fmt.Sprint(W), func(func(string, image.Rectangle)) *ovPart {
			return c.videoStatusPart(st)
		}))
	}
	if loading {
		parts = append(parts, c.videoLoadingParts()...)
	} else if (v.controls || v.state == "paused" || v.state == "ended" || v.state == "failed") && !v.more.open {
		// The middle: back 10, play or pause, forward 10. Not while it loads a new place: the
		// spinner alone shows there, and the film plays by itself when it's ready.
		midY := H / 2
		if v.side.open {
			_, bh := c.videoFilmBox()
			midY = sideFilmY + min(bh, (W-60)*9/16)/2
		}
		loadingHere := v.state == "seeking" || v.state == "starting"
		still := v.state == "paused" || v.state == "ended" || v.state == "failed"
		if !loadingHere && !v.menuOpen && !v.ccOpen { // nothing under the panels shows through
			parts = append(parts, c.ovKeep(fmt.Sprint("mid", still), fmt.Sprint(W, midY), func(add func(string, image.Rectangle)) *ovPart {
				H := 2 * midY // the buttons' rectangles below are about H/2
				mid := newOvPart(760, 240, W/2-380, H/2-120)
				cy := 120
				ovCircle(mid.img, 150, cy, 64, ovGlass)
				ovTextCenter(mid.img, f.headline, 150, cy, "−10")
				ovCircle(mid.img, 380, cy, 86, ovGlass)
				switch v.state {
				case "paused", "ended", "failed":
					iconPlayTriangle(mid.img, 380, cy, 40, ovWhite)
				default:
					ui.RoundRect(mid.img, image.Rect(355, cy-36, 371, cy+36), 4, ovWhite)
					ui.RoundRect(mid.img, image.Rect(389, cy-36, 405, cy+36), 4, ovWhite)
				}
				ovCircle(mid.img, 610, cy, 64, ovGlass)
				ovTextCenter(mid.img, f.headline, 610, cy, "+10")
				add("v:back", image.Rect(W/2-330, H/2-100, W/2-130, H/2+100))
				add("v:play", image.Rect(W/2-110, H/2-110, W/2+110, H/2+110))
				add("v:fwd", image.Rect(W/2+130, H/2-100, W/2+330, H/2+100))
				return mid.seal()
			}))
		}
		// The bottom: the time, the timeline, what's left. Kept while what it shows stays. While
		// a finger is on the line the capsules keep the playing time (the preview shows where the
		// finger is): only the line's own thin part is drawn again each frame.
		pos := v.pos
		if v.nudging {
			pos = v.nudgeTo // the taps on ±10 so far: the film goes there when they stop
		}
		kpos := pos // where the knob is
		if v.scrub >= 0 {
			kpos = v.scrub
		}
		dur := 0.0
		if v.probe != nil {
			dur = v.probe.duration
		}
		left := "Live"
		if dur > 0 {
			left = "−" + clockText(max(dur-pos, 0))
		}
		tr := c.videoTrack().Sub(image.Pt(0, H-ovBotH))
		have := -1 // how much of the torrent is here, in pixels of the line
		if j := v.req.job; j != nil && dur > 0 {
			if st := engine.shownStatus(j); st.Size > 0 {
				have = int(float64(tr.Dx()) * float64(st.Done) / float64(st.Size))
			}
		}
		kx := tr.Min.X
		if dur > 0 {
			kp := float64(int(kpos)) // whole seconds while playing, as the overlay is kept
			if v.scrub >= 0 {
				kp = kpos // the finger's own place: the knob stays under it
			}
			kx = tr.Min.X + int(float64(tr.Dx())*min(kp/dur, 1))
		}
		chName := ""
		if k := chapterAt(v.req.chapters, pos); k >= 0 && dur > 0 && len(v.req.chapters) > 1 {
			chName = v.req.chapters[k].Title
		}
		// The times sit above the line, never on it, as the YouTube app: the time in a capsule, the
		// chapter in another (tap: next chapter), "More videos" on the right; under them the line,
		// red where played, with a red knob. The band with its buttons is one part and the capsules
		// that change every second another: a second of the clock draws two small shapes.
		const ph = 72
		py := tr.Min.Y - 34 - ph
		capsuleW := func(label string, fc font.Face) int { return ui.TextWidth(fc, visual(label)) + 56 }
		capsule := func(img *image.RGBA, x, y int, label string, fc font.Face) image.Rectangle {
			r := image.Rect(x, y, x+capsuleW(label, fc), y+ph)
			ovRound(img, r, ph/2, ovGlass)
			m := fc.Metrics()
			ovText(img, fc, x+28, y+ph/2-(m.Ascent+m.Descent).Ceil()/2+m.Ascent.Ceil(), label, false)
			return r
		}
		type cap struct {
			id, label string
			x         int
		}
		var caps []cap
		rightEdge := tr.Max.X
		if t := v.req.item.Type; t == "youtube" || t == "movie" || t == "series" {
			label := "More videos"
			if t != "youtube" {
				label = "More like this"
			}
			x := rightEdge - capsuleW(label, f.headline)
			caps = append(caps, cap{"v:more", label, x})
			rightEdge = x - 20
			if !v.side.open && t == "youtube" { // Comments: the panel beside the film
				x = rightEdge - capsuleW("Comments", f.headline)
				caps = append(caps, cap{"v:comments", "Comments", x})
				rightEdge = x - 20
			}
		}
		parts = append(parts, c.ovKeep("bottom", fmt.Sprint(caps, W), func(add func(string, image.Rectangle)) *ovPart {
			bot := newOvPart(W, ovBotH, 0, H-ovBotH)
			ovFade(bot.img, false)
			for _, k := range caps {
				add(k.id, capsule(bot.img, k.x, py, k.label, f.headline).Add(image.Pt(0, H-ovBotH)).Inset(-8))
			}
			return bot.seal()
		}))
		now := left
		if dur > 0 {
			now = clockText(pos) + " / " + clockText(dur)
		}
		parts = append(parts, c.ovKeep("times", fmt.Sprint(now, chName, rightEdge, W), func(add func(string, image.Rectangle)) *ovPart {
			p := newOvPart(max(rightEdge-tr.Min.X, capsuleW(now, f.headline)), ph, tr.Min.X, H-ovBotH+py)
			tp := capsule(p.img, 0, 0, now, f.headline)
			if chName != "" {
				label := clip(f.callout, chName, rightEdge-tr.Min.X-tp.Max.X-20-100) + "  ›"
				add("v:nextch", capsule(p.img, tp.Max.X+16, 0, label, f.callout).Add(image.Pt(p.x, p.y)).Inset(-8))
			}
			return p.seal()
		}))
		parts = append(parts, c.ovKeep("track", fmt.Sprint(have, kx, len(v.req.chapters), dur > 0, W), func(func(string, image.Rectangle)) *ovPart {
			return c.videoTrackPart(tr.Add(image.Pt(0, H-ovBotH)), have, kx-tr.Min.X, dur)
		}))
		// What isn't right: no sound, a subtitle that didn't load, a failure.
		note := v.noSound
		if v.subMsg != "" {
			note = v.subMsg
		}
		switch v.state {
		case "failed":
			note = v.msg
		case "ended":
			note = "The end. Tap ▶ to play it again."
		}
		if note != "" {
			nw := min(ui.TextWidth(f.callout, visual(note))+60, W-200)
			n := newOvPart(nw, 70, (W-nw)/2, H-300)
			ovRound(n.img, n.img.Rect, 35, ovGlass)
			ovText(n.img, f.callout, 30, 47, clip(f.callout, note, nw-60), false)
			parts = append(parts, n.seal())
		}
	}
	if v.state == "seeking" || (v.state == "starting" && !loading) {
		parts = append(parts, c.videoSpinnerPart())
	}
	// The subtitle at this time, low on the picture (above the timeline when it shows).
	if text := cueAt(v.cues, subDelayed(v.pos)); text != "" && !loading && !(v.menuOpen && v.menuPage != "subs") {
		if text != v.subText || v.subImg == nil || v.subImg.img.Rect.Dx() != W {
			v.subText, v.subImg = text, c.subtitlePart(text)
		}
		sp := *v.subImg
		sp.y = H - 70 - sp.img.Rect.Dy()
		switch {
		case v.menuOpen && v.menuPage == "subs": // between the style page and the timeline
			sp.y = min(sp.y-170, 940)
		case v.controls:
			sp.y -= 170 // just above the time and More videos capsules
		}
		parts = append(parts, &sp)
	}
	if v.hud != "" && time.Now().Before(v.hudUntil) {
		low := loading || !v.controls
		parts = append(parts, c.ovKeep("hud", fmt.Sprint(v.hud, low), func(func(string, image.Rectangle)) *ovPart {
			// Never wider than the screen: a long video title ran off both edges (2026-12-11).
			hw := min(ui.TextWidth(f.title, visual(v.hud))+100, W-120)
			hp := newOvPart(hw, 110, (W-hw)/2, H/2+150)
			if low {
				hp.y = H/2 - 55
			}
			ovRound(hp.img, hp.img.Rect, 40, ovGlass)
			ovTextCenter(hp.img, f.title, hw/2, 55, clip(f.title, v.hud, hw-80))
			return hp.seal()
		}))
	}
	if q := c.videoQualityParts(); q != nil {
		parts = append(parts, q...)
	}
	parts = append(parts, c.videoCCParts()...)
	parts = append(parts, c.videoMoreParts()...)
	parts = append(parts, c.videoSideParts()...)
	parts = append(parts, c.videoGestureParts()...)
	if p := c.videoPressPart(); p != nil {
		parts = append(parts, p)
	}
	return parts
}

// ovKeep returns the overlay part called name as drawn last time if key is the same, else draws
// it again (draw gets an add for the buttons on it, kept with the part). The controls are
// rebuilt on every change (a volume step, a second of the clock): redrawing only the bar that
// changed keeps a finger's slide followed. Caller holds drawMu.
func (c *console) ovKeep(name, key string, draw func(add func(string, image.Rectangle)) *ovPart) *ovPart {
	v := c.vid
	if v.ovKept == nil {
		v.ovKept = map[string]*ovKept{}
	}
	if k := v.ovKept[name]; k != nil && k.key == key {
		v.buttons = append(v.buttons, k.btns...)
		return k.part
	}
	k := &ovKept{key: key}
	k.part = draw(func(id string, r image.Rectangle) { k.btns = append(k.btns, button{id, r}) })
	v.ovKept[name] = k
	v.buttons = append(v.buttons, k.btns...)
	return k.part
}

type ovKept struct {
	key  string
	part *ovPart
	btns []button
}

// subtitlePart draws a cue's lines, centred, with a dark edge.
func (c *console) subtitlePart(text string) *ovPart {
	W := c.videoAreaW()
	// White text with a soft shadow, no black block or heavy outline (2026-12-05, the user
	// didn't like "the font with the black underneath"): Inter SemiBold, a thin dark rim only
	// where the text meets a bright picture.
	st := subStyleNow()
	face := st.face()
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		lines = append(lines, wrapText(face, l, W-300)...)
	}
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	lh := face.Metrics().Height.Ceil() + 6
	if subBGs[st.bg] != "Shadow" {
		lh += face.Metrics().Height.Ceil() / 4 // room for the boxes
	}
	p := newOvPart(W, lh*len(lines)+24, 0, 0)
	for i, l := range lines {
		vl := visual(l)
		w := ui.TextWidth(face, vl)
		x, y := (W-w)/2, 10+lh*i+face.Metrics().Ascent.Ceil()
		st.drawLine(p.img, face, x, y, vl)
	}
	return p.seal()
}

var subFace font.Face

// subtitleFace is the subtitles' font: Inter SemiBold, 46 px (a little larger than a title's
// weight would allow without looking heavy).
func subtitleFace() font.Face {
	if subFace == nil {
		subFace = textFace("inter-semibold", fonts.InterSemiBold, true, 46)
	}
	return subFace
}

// videoRedraw draws the player again (a new overlay over the last frame). Caller holds drawMu.
func (c *console) videoRedraw() {
	if c.vid == nil || c.mode != modeVideo || !c.screenOn || c.locked || c.pinMode != "" || c.alarm != "" {
		return
	}
	c.videoCompose()
}

// videoCompose lays the frame and the overlay into the screen, in the panel's own layout,
// and sends it. Caller holds drawMu.
func (c *console) videoCompose() {
	v := c.vid
	if !c.screenOn || c.locked || c.pinMode != "" || c.alarm != "" || c.mode != modeVideo {
		return
	}
	// The overlay is rebuilt only when what it shows changes (its drawing cost more than the
	// frame itself on the tablet: a film with the controls up played at ~5 frames a second).
	key := c.videoOverlayKey()
	parts := v.overlay
	if key == "" || key != v.ovKey || parts == nil {
		parts = c.videoOverlay()
		v.overlay, v.ovKey = parts, key
		v.ovBuilds++
	}
	c.videoRecompose(0, c.s.fbH, parts)
}

// videoOverlayKey sums up everything the overlay shows; "" = always draw it again (the
// spinner turning over a picture). Caller holds drawMu.
// videoStatusKey: the status bar's values while the controls show.
func (c *console) videoStatusKey() string {
	v := c.vid
	if v.controls || v.state == "paused" || v.state == "ended" || v.state == "failed" {
		return videoStatusNow().key()
	}
	return ""
}

func (c *console) videoOverlayKey() string {
	v := c.vid
	if v.frame == nil || v.state == "seeking" || v.state == "starting" {
		return ""
	}
	pos := v.pos
	if v.nudging {
		pos = v.nudgeTo
	}
	if v.scrub >= 0 {
		pos = v.scrub
	}
	hud := ""
	if v.hud != "" && time.Now().Before(v.hudUntil) {
		hud = v.hud
	}
	return fmt.Sprintf("%s|%v|%v|%v|%s|%d|%s|%d|%.0f|%v|%s|%s|%s|%s|%s|%s|%v|%dx%d|%v|%s",
		v.state, v.controls, v.light, v.speed, v.subLang, len(v.subLangs), v.req.title, int(pos),
		v.scrub, v.scrub >= 0, v.noSound, v.subMsg, v.msg, hud, cueAt(v.cues, subDelayed(v.pos)), subStyleNow().key(),
		pbSettingsNow().Flip, c.s.fbW, c.s.fbH, v.qualityOpen, c.videoQualityLabel()) + fmt.Sprint(v.ccOpen) + c.videoGestureKey() + c.videoMoreKey() + c.videoStatusKey() + c.sideKey() + v.press.id
}

// videoRecompose puts landscape rows y0..y1-1 together again (the frame, black around it, and
// the overlay parts that cross them) and sends just those rows. The loading screen's spinner and
// text are redrawn this way alone, so a step costs a strip, not the whole panel (on the Atom a
// whole redraw took long enough for the spinner to jump several spokes). Caller holds drawMu.
func (c *console) videoRecompose(y0, y1 int, parts []*ovPart) {
	if !c.videoRecomposeRows(y0, y1, parts) {
		return
	}
	if err := c.s.FlushFrame(); err != nil {
		log.Printf("flush: %v", err)
	}
}

// videoRecomposeRows is videoRecompose without the flush; false if there was nothing to do.
func (c *console) videoRecomposeRows(y0, y1 int, parts []*ovPart) bool {
	v := c.vid
	if v.hw != nil { // the film is on the chip's layer: the overlay goes to the layer above it
		c.hwCompose(v, parts)
		return false
	}
	s := c.s
	flip := pbSettingsNow().Flip
	W, H := s.fbW, s.fbH
	y0, y1 = max(y0, 0), min(y1, H)
	if y0 >= y1 {
		return false
	}
	dst := words(s.buf)
	ds := s.stride / 4
	xrgb := s.bpp == 32 && s.red.offset == 16 && s.green.offset == 8 && s.blue.offset == 0
	// The frame, centred, black around it. With the comments open it shows at half the size
	// (a doubled picture undoubled, a whole one every other pixel), in the left part.
	fw, fh, scale, sub := v.fw, v.fh, 1, 1
	if v.fhalf {
		scale = 2
	}
	if v.side.open {
		if scale == 2 {
			scale = 1
		} else {
			sub = 2
		}
	}
	dw, dh := fw*scale/sub, fh*scale/sub
	var src []uint32
	if v.frame != nil && xrgb {
		src = words(v.frame)
	}
	at := c.videoFilmAt(dw, dh)
	ox, oy := max(at.X, 0), at.Y
	dw = min(dw, W-ox)
	// srcRow is the film's line for screen row fy (0 = the film's top).
	srcRow := func(fy int) []uint32 {
		l := fy * sub / scale
		return src[l*fw : (l+1)*fw]
	}
	// put writes one film line into out (dw pixels): straight, doubled or every other pixel.
	put := func(out, line []uint32) {
		switch {
		case scale == 1 && sub == 1:
			copy(out, line)
		case scale == 2:
			for i := 0; i+1 < len(out) && i/2 < len(line); i += 2 {
				out[i], out[i+1] = line[i/2], line[i/2]
			}
		default:
			for i := range out {
				if k := i * sub; k < len(line) {
					out[i] = line[k]
				}
			}
		}
	}
	band := func(y0, y1 int) {
		rowBuf := make([]uint32, W)
		for y := y0; y < y1; y++ {
			fy := y - oy
			if !flip { // straight into the screen's row, no copy in between (every frame: keep it lean)
				row := dst[y*ds : y*ds+W]
				switch {
				case src == nil || fy < 0 || fy >= dh:
					clear(row)
				case scale == 2 && fy%2 == 1 && y > y0: // a doubled picture: the same as the row above
					clear(row[:ox])
					copy(row[ox:ox+dw], dst[(y-1)*ds+ox:(y-1)*ds+ox+dw])
					clear(row[ox+dw:])
				default:
					clear(row[:ox])
					put(row[ox:ox+dw], srcRow(fy))
					clear(row[ox+dw:])
				}
				continue
			}
			clear(rowBuf)
			if src != nil && fy >= 0 && fy < dh {
				put(rowBuf[ox:ox+dw], srcRow(fy))
			}
			row := dst[(H-1-y)*ds : (H-1-y)*ds+W]
			for i, px := range rowBuf {
				row[W-1-i] = px
			}
		}
		// The overlay.
		for _, p := range parts {
			blendPartRows(s, p, flip, y0, y1)
		}
	}
	inBands(y0, y1, band)
	if !xrgb && v.frame != nil { // another pixel format: slow but right (tests use the tablet's)
		c.videoSlowFrame(flip)
	}
	if flip {
		s.markRows(H-y1, H-1-y0)
	} else {
		s.markRows(y0, y1-1)
	}
	return true
}

// inBands runs f over rows y0..y1-1 cut into a piece per processor (a whole picture; a strip is
// done here): with the controls up a frame took longer than the film allows, and the touches
// waited for it. f must keep to its rows.
func inBands(y0, y1 int, f func(y0, y1 int)) {
	n := min(runtime.NumCPU(), 4, (y1-y0)/150)
	if n < 2 {
		f(y0, y1)
		return
	}
	var wg sync.WaitGroup
	for i := 1; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f(y0+(y1-y0)*i/n, y0+(y1-y0)*(i+1)/n)
		}()
	}
	f(y0, y0+(y1-y0)/n)
	wg.Wait()
}

// videoLoadingFrame redraws the loading screen's live parts alone: the spinner at every step,
// and (text) the whole loading screen's parts every quarter second. Caller holds drawMu.
func (c *console) videoLoadingFrame(text bool) {
	v := c.vid
	if c.vid == nil || c.mode != modeVideo || !c.screenOn || c.locked || c.pinMode != "" || c.alarm != "" {
		return
	}
	if v.overlay == nil {
		c.videoCompose()
		return
	}
	rows := func(ps []*ovPart, want func(*ovPart) bool, lo, hi int) (int, int) {
		for _, p := range ps {
			if want(p) {
				lo, hi = min(lo, p.y), max(hi, p.y+p.img.Rect.Dy())
			}
		}
		return lo, hi
	}
	if text {
		isLive := func(p *ovPart) bool { return p.live || p.spin || p.clock }
		lo, hi := rows(v.overlay, isLive, c.s.fbH, 0)
		parts := c.videoOverlay()
		lo, hi = rows(parts, isLive, lo, hi)
		v.overlay, v.ovKey = parts, ""
		c.videoRecompose(lo, hi, parts)
		return
	}
	// A frame: the spinner at its place in the turn and the running clock, their rows alone.
	lo, hi := c.s.fbH, 0
	for i, p := range v.overlay {
		var np *ovPart
		switch {
		case p.spin:
			np = c.videoSpinnerPartAt(p.x+p.img.Rect.Dx()/2, p.y+p.img.Rect.Dy()/2, p.live)
		case p.clock && !v.clockAt.Empty():
			np = c.videoClockPart()
		default:
			continue
		}
		v.overlay[i] = np
		lo, hi = min(lo, p.y, np.y), max(hi, p.y+p.img.Rect.Dy(), np.y+np.img.Rect.Dy())
	}
	if lo >= hi {
		return
	}
	c.videoRecomposeRows(lo, min(lo+spinRowsMax, hi), v.overlay)
	if hi-lo > spinRowsMax { // the clock far below the spinner: its rows too, not those between
		for _, p := range v.overlay {
			if p.clock {
				c.videoRecomposeRows(p.y, p.y+p.img.Rect.Dy(), v.overlay)
			}
		}
	}
	if err := c.s.FlushFrame(); err != nil {
		log.Printf("flush: %v", err)
	}
}

// spinRowsMax: a spinner frame recomposes at most this many rows in one piece.
const spinRowsMax = 120

func (c *console) videoSlowFrame(flip bool) {}

// blendPart lays an overlay part over the screen's back buffer (XRGB, the panel's layout).
func blendPart(s *Screen, p *ovPart, flip bool) { blendPartRows(s, p, flip, 0, s.fbH) }

// blendPartRows is blendPart for landscape rows y0..y1-1 only.
func blendPartRows(s *Screen, p *ovPart, flip bool, y0, y1 int) {
	W, H := s.fbW, s.fbH
	dst := words(s.buf)
	ds := s.stride / 4
	pix := p.img.Pix
	for y, spans := range p.spans {
		ly := p.y + y
		if ly < 0 || ly >= H || ly < y0 || ly >= y1 {
			continue
		}
		ny := ly
		if flip {
			ny = H - 1 - ly
		}
		row := dst[ny*ds : ny*ds+W]
		src := pix[y*p.img.Stride:]
		for _, sp := range spans {
			// The span clipped to the screen once, not per pixel.
			x0, x1 := max(sp.x0, -p.x), min(sp.x1, W-p.x)
			for x := x0; x < x1; x++ {
				nx := p.x + x
				if flip {
					nx = W - 1 - nx
				}
				px := binary.LittleEndian.Uint32(src[4*x:]) // one load: A B G R from the top
				a := px >> 24
				c := px&0x00ff00 | px&0xff<<16 | px>>16&0xff
				if a == 255 {
					row[nx] = c
					continue
				}
				// premultiplied "over", red and blue together, then green: d*k/255 with
				// (v + 1 + v>>8) >> 8, exact enough for 8 bits.
				d := row[nx]
				k := 255 - a
				rb := (d & 0xff00ff) * k
				rb = (rb + 0x010001 + (rb>>8)&0xff00ff) >> 8 & 0xff00ff
				g := (d & 0xff00) * k
				g = (g + 0x0100 + (g>>8)&0xff00) >> 8 & 0xff00
				row[nx] = c + rb + g
			}
		}
	}
}

// --- sound setup -------------------------------------------------------------------------------

// soundCardNo is the number of the tablet's own audio chip in ALSA ("cloverview_audio"):
// card 0 here is the Loopback card, which ALSA's default device points at.
func soundCardNo() string {
	if b, err := os.ReadFile("/proc/asound/cards"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 1 && strings.Contains(l, "cloverview") {
				if _, err := strconv.Atoi(f[0]); err == nil {
					return f[0]
				}
			}
		}
	}
	return "0"
}

// cloverviewCard: the tablet's own audio chip is there (/proc/asound/cards).
func cloverviewCard() bool {
	b, _ := os.ReadFile("/proc/asound/cards")
	return strings.Contains(string(b), "cloverview")
}

// soundDev is the ALSA device films play through: the chip's first playback device (on this
// tablet "Headset", which the speaker is routed from), with ALSA converting formats.
// /data/condor/sounddev ("4,1": card,device) overrides it.
func soundDev() string {
	if d := currentSoundDev(); d != "" && d != soundHeadphones {
		return "plughw:" + d
	}
	return "plughw:" + soundCardNo() + ",0"
}

// soundHeadphones is the output "Headphones (the jack)": the chip's first device, routed to
// the jack instead of the speaker.
const soundHeadphones = "headphones"

// The chip's routes, as Android sets them before playing (its /system/etc/asound.conf,
// pcm.speaker and pcm.headphone hooks; found 2026-10-29). Without them the DSP's output
// mixers are "None" and the speaker amplifier is off: the chip takes one period of sound and
// stalls, and aplay hangs. Alpine's alsa-lib can't write these controls on kernel 3.4 (its
// newer ioctl structs get ENOTTY), so Android's own alsa_amixer sets them.
var (
	cloverviewSpeaker = [][2]string{
		{"SPK Amp Switch", "on"}, {"SPKLO Amp Switch", "on"}, {"HP Amp Switch", "off"}, {"EAR Amp Switch", "off"},
		{"LPE IHF mixer", "3"}, {"ESL-ASP Mux", "1"}, {"SPK-ASP Mux", "0"}, {"IHFAMP_SD_N Switch", "on"},
	}
	cloverviewHeadphones = [][2]string{
		{"HP Amp Switch", "on"}, {"SPK Amp Switch", "off"}, {"SPKLO Amp Switch", "off"}, {"EAR Amp Switch", "off"},
		{"LPE headset mixer", "3"}, {"IHFAMP_SD_N Switch", "off"},
	}
)

// androidAmixer is Android's alsa_amixer (bionic, made for this kernel); tests replace it.
var androidAmixer = "/system/bin/alsa_amixer"

// routeCloverview sets the chip's speaker or headphone route with Android's alsa_amixer, run
// on Android's side (not in Alpine). It's quick, so it's done before every sound. Best effort:
// it says what failed.
func routeCloverview(card string, headphones bool) error {
	if _, err := os.Stat(androidAmixer); err != nil {
		return err
	}
	route := cloverviewSpeaker
	if headphones {
		route = cloverviewHeadphones
	}
	var failed []string
	for _, c := range route {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := exec.CommandContext(ctx, androidAmixer, "-q", "-c", card, "cset", "name="+c[0], c[1]).CombinedOutput()
		cancel()
		if err != nil {
			failed = append(failed, c[0]+": "+lastLines(string(out), 1))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s", strings.Join(failed, "; "))
	}
	return nil
}

// setupSound turns the speaker and headphone outputs on and up (ALSA's mixer), once: without
// Android's audio service nothing has. Best effort.
func setupSound() {
	card := soundCardNo()
	d := currentSoundDev()
	if d != "" && d != soundHeadphones {
		card = strings.Split(d, ",")[0]
	}
	if card == soundCardNo() && cloverviewCard() { // the tablet's own chip: Android's routes
		stopAndroidMedia() // its idle stream stalls every sound (sound_media.go)
		hwMediaIdle()      // ...also when a film on the video chip started it again (hwvideo.go)
		if err := routeCloverview(card, d == soundHeadphones); err != nil {
			log.Printf("playbox: sound route on card %s: %v", card, err)
		} else {
			log.Printf("playbox: sound routed to the %s", map[bool]string{true: "headphones", false: "speaker"}[d == soundHeadphones])
		}
	}
	soundSetMu.Lock()
	defer soundSetMu.Unlock()
	if soundSet[card] {
		return
	}
	soundSet[card] = true
	if _, err := os.Stat(alpineRoot + "/usr/bin/amixer"); err != nil {
		return
	}
	amixer := func(args ...string) ([]byte, error) {
		return alpineCtxCmd(context.Background(), "/usr/bin/amixer", append([]string{"-c", card}, args...)...).Output()
	}
	want := regexp.MustCompile(`(?i)speaker|headphone|headset|master|pcm|dac|line ?out|playback|spk|hp|media|ihf|earpiece`)
	skip := regexp.MustCompile(`(?i)capture|mic|boost|adc|record|input|loopback`)
	out, err := amixer("scontrols")
	if err != nil {
		log.Printf("playbox: amixer: %v", err)
		return
	}
	log.Printf("playbox: sound card %s controls: %s", card, strings.ReplaceAll(strings.TrimSpace(string(out)), "\n", " | "))
	re := regexp.MustCompile(`Simple mixer control '([^']+)',(\d+)`)
	for _, m := range re.FindAllStringSubmatch(string(out), -1) {
		if !want.MatchString(m[1]) || skip.MatchString(m[1]) {
			continue
		}
		ctl := m[1] + "," + m[2]
		if _, err := amixer("-q", "sset", ctl, "85%", "unmute"); err != nil {
			amixer("-q", "sset", ctl, "on")
		}
	}
	// The chip's switches that aren't simple controls (routes): on, for playback ones.
	if out, err := amixer("contents"); err == nil {
		reCtl := regexp.MustCompile(`numid=(\d+),iface=MIXER,name='([^']+)'\s*\n\s*; type=BOOLEAN`)
		for _, m := range reCtl.FindAllStringSubmatch(string(out), -1) {
			if want.MatchString(m[2]) && !skip.MatchString(m[2]) {
				amixer("-q", "cset", "numid="+m[1], "on")
			}
		}
	}
	log.Printf("playbox: mixer of card %s set up", card)
}

var (
	soundSetMu sync.Mutex
	soundSet   = map[string]bool{}
)

// testSound plays a short chime the way films play, and says how it went. The chime lasts
// about a second: an output still busy after 6 s is stuck (a call output), and is let go of
// without waiting for it (a program blocked in the driver can't be stopped).
func testSound() string {
	if !aplayInstalled() {
		out, err := apkOut("apk", "add", "alsa-utils")
		if err != nil {
			return "Couldn't install aplay: " + lastLines(string(out), 1)
		}
	}
	setupSound()
	wav := alpineRoot + "/tmp/playbox-test.wav"
	if err := os.WriteFile(wav, alarmWAV(), 0o644); err != nil {
		return err.Error()
	}
	dev := soundDev()
	cmd := alpineCtxCmd(context.Background(), "/usr/bin/aplay", "-q", "-D", dev, "/tmp/playbox-test.wav")
	var out lineRing
	ep, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return "No sound: " + err.Error()
	}
	go logLines(ep, "aplay (chime)", &out)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			why := out.last()
			if why == "" {
				why = err.Error()
			}
			return "No sound from " + dev + ": " + strings.TrimPrefix(why, "aplay: ")
		}
		return "Played on " + dev + ": did you hear a chime?"
	case <-time.After(6 * time.Second):
		cmd.Process.Kill()
		log.Printf("playbox: %s got stuck playing the chime", dev)
		if strings.TrimPrefix(dev, "plughw:") == currentSoundDev() {
			os.Remove(marginHome + "/sounddev")
		}
		return dev + " got stuck: it's an output for calls, not for films. Back to Automatic. " +
			"If nothing plays now, restart the tablet: a stuck output can hold the sound chip."
	}
}

// procCPU is the processor time a running program has used, in seconds (0 if unknown).
func procCPU(cmd *exec.Cmd) float64 {
	if cmd == nil || cmd.Process == nil {
		return 0
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/stat")
	if err != nil {
		return 0
	}
	_, rest, ok := strings.Cut(string(b), ") ")
	f := strings.Fields(rest)
	if !ok || len(f) < 13 {
		return 0
	}
	ut, _ := strconv.ParseFloat(f[11], 64) // utime and stime: fields 14 and 15, in ticks of 1/100 s
	st, _ := strconv.ParseFloat(f[12], 64)
	return (ut + st) / 100
}

// errAddr matches web addresses in an error, which ffmpeg prints whole (a YouTube address is
// ~1500 characters: it filled the failure screen, 2026-12-05).
var errAddr = regexp.MustCompile(`(?i)\b(https?|file)://\S+`)

// videoErr is a player error as shown on screen: addresses cut out (the log keeps them whole).
func videoErr(err error) string {
	s := errAddr.ReplaceAllStringFunc(err.Error(), func(a string) string {
		core := strings.TrimRight(a, ":,.")
		tail := a[len(core):]
		if u, e := url.Parse(core); e == nil && u.Host != "" {
			if strings.HasPrefix(u.Host, "127.0.0.1") {
				return "the stream" + tail
			}
			return u.Host + tail
		}
		return "the address" + tail
	})
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// videoOpenedLog writes how long the open took, step by step (2026-12-11, user: "make YouTube
// open in 2 seconds"): from the tap to the addresses, to the player started, to the first
// picture. ytOpenDone (margin-init ytopen) gets it too. Caller holds drawMu.
func (c *console) videoOpenedLog(v *videoPlayer) {
	sec := func(a, b time.Time) string {
		if a.IsZero() || b.IsZero() {
			return "-"
		}
		return fmt.Sprintf("%.2f", b.Sub(a).Seconds())
	}
	now := time.Now()
	path := "processor"
	if v.hw != nil {
		path = "video chip"
	}
	how := v.infoHow
	if how == "" {
		how = "none needed"
	}
	line := fmt.Sprintf("opened %q in %s s: addresses %s s (%s), player started %s s later, first picture %s s after that (%s, %dp)",
		v.req.title, sec(v.openAt, now), sec(v.openAt, v.infoAt), how, sec(v.infoAt, v.startAt), sec(v.startAt, now), path, v.req.ytHeight)
	log.Printf("playbox: %s", line)
	ytOpenDone(v.req.item.ID, line)
}
