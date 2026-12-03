package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"margin-init/ui"
)

// Listening (2026-12-03, batch 4): podcasts, and YouTube videos played as sound alone, go on
// in the background: in any tab and with the screen off. The Playbox tab in the tab bar turns
// into a Dynamic Island while something plays (a thumbnail, a short title, play/pause; a tap
// opens Now Playing). Up Next is one queue for episodes and videos. Speed 0.5x-3x (kept per
// show and per channel), skip silences, skip each show's intro, back 15 / forward 30, a sleep
// timer (then the screen goes off), chapters. Volume keys change the volume with the screen
// off.

type listenItem struct {
	Kind        string      `json:"kind"` // "podcast", "youtube"
	Key         string      `json:"key"`  // the episode's key, the video's id
	Title       string      `json:"title"`
	Sub         string      `json:"sub,omitempty"` // the show, the channel
	Art         string      `json:"art,omitempty"`
	URL         string      `json:"url,omitempty"` // a podcast's file
	Feed        string      `json:"feed,omitempty"`
	Channel     string      `json:"channel,omitempty"` // the channel's id (its speed)
	Duration    float64     `json:"duration,omitempty"`
	Video       bool        `json:"video,omitempty"` // plays in the video player
	Chapters    []ytChapter `json:"chapters,omitempty"`
	ChaptersURL string      `json:"chaptersUrl,omitempty"`
}

func episodeItem(e pcEpisode) listenItem {
	return listenItem{Kind: "podcast", Key: e.key(), Title: e.Title, Sub: e.Show, Art: e.Art, URL: e.URL, Feed: e.Feed,
		Duration: e.Duration, Video: e.video(), Chapters: e.Inline, ChaptersURL: e.Chapters}
}

func videoItem(v ytVideo, video bool) listenItem {
	return listenItem{Kind: "youtube", Key: v.ID, Title: v.Title, Sub: v.Channel, Art: v.thumb(), Channel: v.ChannelID,
		Duration: v.Duration, Video: video}
}

// --- Up Next -----------------------------------------------------------------------------------

var upNext = &upNextList{}

type upNextList struct {
	mu     sync.Mutex
	writer laterWrite
	loaded bool
	Items  []listenItem `json:"items"`
}

func (q *upNextList) path() string { return filepath.Join(playboxDir, "queue.json") }

func (q *upNextList) do(f func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.loaded {
		q.loaded = true
		if b, err := os.ReadFile(q.path()); err == nil {
			json.Unmarshal(b, q)
		}
	}
	f()
}

func (q *upNextList) saveLocked() {
	b, _ := json.Marshal(q)
	q.writer.write(q.path(), b)
}

func (q *upNextList) list() []listenItem {
	var out []listenItem
	q.do(func() { out = append(out, q.Items...) })
	return out
}

// add puts an item last (or, with first, next); an item already queued moves.
func (q *upNextList) add(it listenItem, first bool) {
	q.do(func() {
		q.removeLocked(it.Kind, it.Key)
		if first {
			q.Items = append([]listenItem{it}, q.Items...)
		} else {
			q.Items = append(q.Items, it)
		}
		q.saveLocked()
	})
}

func (q *upNextList) removeLocked(kind, key string) {
	for i, x := range q.Items {
		if x.Kind == kind && x.Key == key {
			q.Items = append(q.Items[:i], q.Items[i+1:]...)
			return
		}
	}
}

func (q *upNextList) remove(kind, key string) {
	q.do(func() {
		q.removeLocked(kind, key)
		q.saveLocked()
	})
}

func (q *upNextList) has(kind, key string) bool {
	on := false
	q.do(func() {
		for _, x := range q.Items {
			on = on || x.Kind == kind && x.Key == key
		}
	})
	return on
}

// pop takes the first item.
func (q *upNextList) pop() (listenItem, bool) {
	var it listenItem
	ok := false
	q.do(func() {
		if len(q.Items) > 0 {
			it, ok = q.Items[0], true
			q.Items = q.Items[1:]
			q.saveLocked()
		}
	})
	return it, ok
}

// --- the player --------------------------------------------------------------------------------

type listenPlayer struct {
	it        listenItem
	state     string // "loading", "playing", "paused", "ended", "failed"
	msg       string
	url       string
	run       *videoRun
	base      float64
	speed     float64
	pos, dur  float64
	ctx       context.Context
	cancel    context.CancelFunc
	segs      []sbSegment
	sleepAt   time.Time // the sleep timer ends here (zero: none)
	sleepEnd  bool      // ...or at the end of this episode
	lastSave  time.Time
	shownSec  int    // the second last drawn (the island and Now Playing redraw on a change)
	note      string // "Skipped sponsor", a moment
	noteUntil time.Time
	restarts  int
}

// listenSpeeds: the speeds offered (podcasts go to 3x, the user's choice).
var listenSpeeds = []float64{0.5, 0.75, 1, 1.25, 1.5, 1.75, 2, 2.5, 3}

func (a *listenPlayer) playing() bool { return a != nil && a.state != "ended" && a.state != "failed" }

// listen starts an item playing in the background (a video item opens the video player).
// Caller holds drawMu.
func (c *console) listen(it listenItem) {
	if it.Video {
		c.listenStop(true)
		c.playVideoItem(it)
		return
	}
	c.listenStop(true)
	ctx, cancel := context.WithCancel(context.Background())
	a := &listenPlayer{it: it, state: "loading", speed: 1, ctx: ctx, cancel: cancel, dur: it.Duration, shownSec: -1}
	switch it.Kind {
	case "podcast":
		if sh, ok := pcData.show(it.Feed); ok && sh.Speed > 0 {
			a.speed = sh.Speed
		}
		p := pcData.place(it.Key)
		a.pos = p.Pos
		if p.Played {
			a.pos = 0
		}
		if sh, ok := pcData.show(it.Feed); ok && a.pos == 0 && sh.SkipIntro > 0 {
			a.pos = float64(sh.SkipIntro)
		}
	case "youtube":
		a.speed = ytData.speed(it.Channel)
		a.pos = pbLib.resume("yt:"+it.Key, "")
	}
	if a.dur > 0 && a.pos > a.dur-10 {
		a.pos = 0
	}
	c.aud = a
	upNext.remove(it.Kind, it.Key)
	go c.listenPrepare(a)
	c.listenTicker(a)
	c.islandRedraw()
}

// listenStop stops what plays (where it was is kept). Caller holds drawMu.
func (c *console) listenStop(keepIsland bool) {
	a := c.aud
	if a == nil {
		return
	}
	c.listenSave(a)
	if a.run != nil {
		a.run.kill()
	}
	a.cancel()
	c.aud = nil
	if !keepIsland {
		c.islandRedraw()
	}
}

// listenPrepare gets the address and starts the sound.
func (c *console) listenPrepare(a *listenPlayer) {
	fail := func(msg string) {
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.aud == a {
			a.state, a.msg = "failed", msg
			c.listenRedraw(true)
		}
	}
	if !ffmpegInstalled() || !aplayInstalled() {
		if err := ensurePlayer(nil); err != nil {
			fail(err.Error())
			return
		}
	}
	setupSound()
	var src string
	var err error
	switch a.it.Kind {
	case "podcast":
		if p, ok := pcData.file(a.it.Key); ok {
			src, err = engine.streamURL(nil, "", p)
		} else {
			src, err = engine.relayURL(a.it.URL, "")
		}
		if a.it.ChaptersURL != "" && len(a.it.Chapters) == 0 {
			go func() {
				chs, cerr := pcChapters(a.ctx, a.it.ChaptersURL)
				drawMu.Lock()
				defer drawMu.Unlock()
				if cerr == nil && c.aud == a {
					a.it.Chapters = chs
					c.listenRedraw(true)
				}
			}()
		}
	case "youtube":
		var dl ytDownload
		ok := false
		ytData.do(func() { dl, ok = ytData.Files[a.it.Key] })
		if _, serr := os.Stat(dl.Path); ok && serr == nil {
			src, err = engine.streamURL(nil, "", dl.Path)
		} else {
			var in *ytInfo
			in, err = ytVideoInfo(a.ctx, a.it.Key)
			if err == nil {
				pick, ok := pickFormats(in.Formats, 480, true)
				if !ok {
					err = fmt.Errorf("YouTube offered no sound for this video")
				} else {
					src, err = engine.relayURL(pick.audio.URL, pick.audio.Headers["User-Agent"])
				}
				drawMu.Lock()
				if c.aud == a {
					a.it.Chapters, a.dur = in.Chapters, in.Duration
					if a.it.Channel == "" {
						a.it.Channel = in.ChannelID
					}
				}
				drawMu.Unlock()
			}
		}
		go func() {
			segs, _ := sponsorSegments(a.ctx, a.it.Key)
			drawMu.Lock()
			if c.aud == a {
				a.segs = segs
			}
			drawMu.Unlock()
		}()
	}
	if err != nil {
		if a.ctx.Err() == nil {
			fail(err.Error())
		}
		return
	}
	if a.dur <= 0 {
		if p, perr := probeVideo(a.ctx, src); perr == nil {
			a.dur = p.duration
		}
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	if c.aud != a {
		return
	}
	a.url = src
	c.listenStart(a, a.pos)
}

// listenStart starts the sound at t seconds. Caller holds drawMu.
func (c *console) listenStart(a *listenPlayer, t float64) {
	if a.run != nil {
		a.run.kill()
		a.run = nil
	}
	if a.url == "" {
		return
	}
	run, err := startSoundRun(a.ctx, a.url, t, a.speed, pbSettingsNow().Volume, pbSettingsNow().SkipSilence && a.it.Kind == "podcast")
	if err != nil {
		a.state, a.msg = "failed", err.Error()
		c.listenRedraw(true)
		return
	}
	a.run, a.base, a.pos, a.state = run, t, t, "playing"
	c.listenRedraw(true)
}

// listenTicker follows the sound 4 times a second: where it is, sponsor skips, the sleep
// timer, the end; the island and Now Playing are redrawn when the second shown changes.
func (c *console) listenTicker(a *listenPlayer) {
	go func() {
		for range time.Tick(250 * time.Millisecond) {
			drawMu.Lock()
			if c.aud != a {
				drawMu.Unlock()
				return
			}
			c.listenTick(a)
			drawMu.Unlock()
		}
	}()
}

func (c *console) listenTick(a *listenPlayer) {
	if run := a.run; run != nil && a.state == "playing" {
		a.pos = a.base + run.srcClock()*a.speed
		if a.dur > 0 {
			a.pos = min(a.pos, a.dur)
		}
		if to, cat := skipTo(a.segs, a.pos); to > 0 {
			a.note, a.noteUntil = "Skipped "+sbNames[cat], time.Now().Add(3*time.Second)
			c.listenStart(a, to)
			return
		}
		run.mu.Lock()
		ended, serr := run.soundEnd.Load() && !run.audio.Load(), run.soundErr
		run.mu.Unlock()
		if ended {
			if a.dur <= 0 || a.pos >= a.dur-15 {
				c.listenEnded(a)
				return
			}
			if a.restarts < 3 { // the stream broke off: carry on where it was
				a.restarts++
				log.Printf("listen: the sound stopped at %s: starting again", clockText(a.pos))
				c.listenStart(a, a.pos)
				return
			}
			a.state, a.msg = "failed", "The sound stopped: "+serr
		}
		if serr != "" && !run.audio.Load() && !ended {
			a.state, a.msg = "failed", serr
			run.kill()
		}
	}
	if !a.sleepAt.IsZero() && time.Now().After(a.sleepAt) && a.state == "playing" {
		a.sleepAt = time.Time{}
		c.listenPause(a, true)
		c.listenSleep()
		return
	}
	if time.Since(a.lastSave) > 10*time.Second && a.state == "playing" {
		c.listenSave(a)
	}
	c.listenRedraw(false)
}

// listenSleep: the sleep timer has run out: the screen goes off.
func (c *console) listenSleep() {
	log.Printf("listen: sleep timer: paused, screen off")
	if c.screenOn {
		c.setScreen(false)
	}
}

func (c *console) listenEnded(a *listenPlayer) {
	a.state = "ended"
	if a.dur > 0 {
		a.pos = a.dur
	}
	c.listenSave(a)
	if a.it.Kind == "podcast" {
		pcData.markPlayed(a.it.Key, true)
		pcData.dropFile(a.it.Key) // played: its download is deleted (the user's choice)
	}
	if a.sleepEnd {
		a.sleepEnd = false
		c.listenRedraw(true)
		c.listenSleep()
		return
	}
	if next, ok := upNext.pop(); ok {
		c.listen(next)
		return
	}
	c.listenRedraw(true)
}

// listenSave keeps where it is (the episode's place, YouTube's Continue Watching).
func (c *console) listenSave(a *listenPlayer) {
	if a.dur <= 0 || a.state == "loading" {
		return
	}
	a.lastSave = time.Now()
	it, pos, dur := a.it, a.pos, a.dur
	switch it.Kind {
	case "podcast":
		go pcData.setPlace(it.Key, pos, dur)
	case "youtube":
		v := ytVideo{ID: it.Key, Title: it.Title, Channel: it.Sub, ChannelID: it.Channel, Duration: dur}
		go pbLib.played(v.item(), "", "", pos, dur)
	}
}

func (c *console) listenPause(a *listenPlayer, p bool) {
	if a.run == nil {
		if !p && (a.state == "ended" || a.state == "failed") {
			if a.state == "ended" {
				a.pos = 0
			}
			a.restarts = 0
			if a.url == "" {
				a.state = "loading"
				go c.listenPrepare(a)
			} else {
				c.listenStart(a, a.pos)
			}
		}
		return
	}
	if p && a.state == "playing" {
		a.run.setPaused(true)
		a.state = "paused"
		c.listenSave(a)
	} else if !p && a.state == "paused" {
		a.run.setPaused(false)
		a.state = "playing"
	} else if !p && a.state == "ended" {
		c.listenStart(a, 0)
	}
	c.listenRedraw(true)
}

func (c *console) listenSeek(a *listenPlayer, t float64) {
	if a.dur > 0 {
		t = min(t, a.dur-1)
	}
	t = max(t, 0)
	paused := a.state == "paused"
	a.pos = t
	if a.url == "" {
		return
	}
	c.listenStart(a, t)
	if paused && a.run != nil {
		a.run.setPaused(true)
		a.state = "paused"
	}
	c.listenRedraw(true)
}

func (c *console) listenSetSpeed(a *listenPlayer, s float64) {
	a.speed = s
	switch a.it.Kind {
	case "podcast":
		pcData.setShow(a.it.Feed, func(sh *pcShow) { sh.Speed = s })
	case "youtube":
		ytData.setSpeed(a.it.Channel, s)
	}
	if a.run != nil && a.state != "ended" {
		c.listenSeek(a, a.pos)
	}
}

// listenVolume: the volume keys while listening with the screen off. Caller holds drawMu.
func (c *console) listenVolume(up bool) {
	cfg := pbSettingsNow()
	cfg.Volume = min(max(cfg.Volume+map[bool]int{true: 10, false: -10}[up], 0), 150)
	cfg.save()
	if a := c.aud; a != nil && a.run != nil {
		a.run.volume.Store(int32(cfg.Volume))
	}
}

// listenRedraw redraws what shows it: Now Playing's moving parts, and the island. all: the
// whole Now Playing page (state changed); otherwise only when the second shown changed.
func (c *console) listenRedraw(all bool) {
	a := c.aud
	if a == nil || !c.screenOn || c.locked {
		return
	}
	sec := int(a.pos)
	if !all && sec == a.shownSec {
		return
	}
	a.shownSec = sec
	if c.mode == modePlaybox && c.pb.view == "nowplaying" && c.pb.sel == nil && !c.pb.typing {
		if all || c.page == nil || !c.npTimeStrip() {
			c.showPage()
		}
		return
	}
	if all {
		c.islandRedraw()
	}
}

// --- the island ---------------------------------------------------------------------------------

// islandOn: what the Playbox tab shows while something plays (nil: its name).
func (c *console) islandOn() *listenPlayer {
	if a := c.aud; a != nil && a.state != "failed" {
		return a
	}
	return nil
}

const islandArt = 50 // the thumbnail's size

// islandWidth is the tab's width with the island in it.
func islandWidth() int { return 270 }

// drawIsland draws the island in the tab's place: a black capsule (iPhone's island), the
// thumbnail, the start of the title, and play/pause.
func drawIsland(img *image.RGBA, r image.Rectangle, a *listenPlayer) {
	f := apple()
	ui.RoundRect(img, r, r.Dy()/2, rgb(0x000000))
	h := r.Dy()
	ar := image.Rect(r.Min.X+10, r.Min.Y+(h-islandArt)/2, r.Min.X+10+islandArt, r.Min.Y+(h+islandArt)/2)
	if cv := covers.get(a.it.Art, ar.Dx(), ar.Dy()); cv != nil {
		roundedImage(img, ar, cv, 10)
	} else {
		ui.RoundRect(img, ar, 10, rgb(0x3a3a3c))
	}
	pr := islandPlayRect(r)
	tw := pr.Min.X - ar.Max.X - 24
	apText(img, f.caption, ar.Max.X+14, (r.Min.Y+r.Max.Y)/2+10, rgb(0xffffff), clip(f.caption, a.it.Title, tw))
	cx, cy := (pr.Min.X+pr.Max.X)/2, (pr.Min.Y+pr.Max.Y)/2
	white := rgb(0xffffff)
	if a.state == "playing" || a.state == "loading" {
		ui.RoundRect(img, image.Rect(cx-11, cy-14, cx-4, cy+14), 2, white)
		ui.RoundRect(img, image.Rect(cx+4, cy-14, cx+11, cy+14), 2, white)
	} else {
		iconPlayTriangle(img, cx+3, cy, 16, white)
	}
}

func islandPlayRect(r image.Rectangle) image.Rectangle {
	return image.Rect(r.Max.X-r.Dy()-6, r.Min.Y, r.Max.X-6, r.Max.Y)
}

// roundedImage draws src into r with rounded corners.
func roundedImage(dst *image.RGBA, r image.Rectangle, src *image.RGBA, rad int) {
	for y := 0; y < r.Dy(); y++ {
		for x := 0; x < r.Dx(); x++ {
			dx := max(rad-x, x-(r.Dx()-1-rad), 0)
			dy := max(rad-y, y-(r.Dy()-1-rad), 0)
			if dx*dx+dy*dy > rad*rad {
				continue
			}
			dst.SetRGBA(r.Min.X+x, r.Min.Y+y, src.RGBAAt(src.Rect.Min.X+x, src.Rect.Min.Y+y))
		}
	}
}

// islandRedraw draws the tab bar again on the page on screen and sends just its rows (the
// page under it isn't drawn again). Caller holds drawMu.
func (c *console) islandRedraw() {
	if c.page == nil || c.tabsOn == "" || !c.screenOn || c.locked || c.mode == modeVideo || c.sc.drag || c.sc.cpuOn {
		return
	}
	p := c.page
	if p.header < tabBarBot && c.scrollY() > 0 {
		return // the tab bar has scrolled away with the page
	}
	img := p.img
	band := image.Rect(0, 0, img.Rect.Dx(), tabBarBot+8)
	bg := img.RGBAAt(img.Rect.Dx()-2, 2)
	main, _, mi, _ := c.tabLayout(c.tabsOn)
	// The capsule lies between x 140 and W-140 (tabLayout keeps it beside the reading goal);
	// its width changes with the island, so that whole stretch is cleared.
	ui.Fill(img, image.Rect(120, 0, img.Rect.Dx()-125, band.Max.Y), bg)
	var mp *image.Rectangle
	bold := map[string]bool{}
	if mi >= 0 {
		mp = &main[mi].r
		bold[main[mi].id] = true
	}
	drawTabs(img, main, nil, mp, nil, bold)
	// The island's play button, in the page's buttons (first, so it wins over the tab).
	var btns []button
	for _, t := range main {
		if t.island != nil {
			btns = append(btns, button{"isl:play", islandPlayRect(t.r).Inset(-8)})
		}
	}
	kept := p.buttons[:0:0]
	for _, b := range p.buttons {
		if b.id != "isl:play" {
			kept = append(kept, b)
		}
	}
	for _, t := range main { // the tabs' own hit areas follow their new widths
		for i, b := range kept {
			if b.id == t.id {
				kept[i].r = image.Rect(t.r.Min.X, tabBarTop, t.r.Max.X, tabBarBot+6)
			}
		}
	}
	p.buttons = append(btns, kept...)
	c.pagePainted(0, band.Max.Y)
	c.s.blitRGBA(img.SubImage(band).(*image.RGBA), 0, c.barH)
	c.s.Flush()
}

// --- Now Playing --------------------------------------------------------------------------------

// npLayout is where Now Playing's moving parts are (page coordinates).
type npLayout struct {
	strip image.Rectangle // the timeline and the times
}

func (c *console) npRects() npLayout {
	w := c.s.W
	art := min(w-2*pageGutter-200, 760)
	top := marginTabsH + 60
	y := top + art + 210
	return npLayout{strip: image.Rect(pageGutter+40, y, w-pageGutter-40, y+120)}
}

// nowPlayingPage: the artwork, title, the timeline, -15 / play / +30, speed, sleep timer,
// chapters, Up Next.
func (c *console) nowPlayingPage() *page {
	f := apple()
	w, mx := c.s.W, pageGutter
	a := c.aud
	q := upNext.list()
	chs := []ytChapter(nil)
	if a != nil {
		chs = a.it.Chapters
	}
	h := marginTabsH + 1500 + len(chs)*96 + len(q)*130 + 600
	img := canvas(w, max(h, c.viewH()))
	ui.Fill(img, img.Rect, apBG)
	p := &page{img: img}
	c.booksTabs(p, "pbt:nowplaying")
	y := marginTabsH + 60
	if a == nil {
		apText(img, f.largeTitle, mx, y+80, apLabel, "Now Playing")
		drawParagraphs(img, f.callout, "Nothing is playing. Play a podcast episode, or Listen to a YouTube video: it goes on in every tab and with the screen off.",
			mx, y+150, w-2*mx, 44, y+400, apSecondary)
		y += 420
	} else {
		art := min(w-2*mx-200, 760)
		ar := image.Rect((w-art)/2, y, (w+art)/2, y+art)
		if a.it.Kind == "youtube" {
			ar = image.Rect(mx+40, y+art/8, w-mx-40, y+art/8+(w-2*mx-80)*9/16)
		}
		shadow(img, ar, radiusCard, 0.18)
		if cv := covers.get(a.it.Art, ar.Dx(), ar.Dy()); cv != nil {
			roundedImage(img, ar, cv, radiusCard)
		} else {
			ui.RoundRect(img, ar, radiusCard, apCard2)
		}
		y += art + 70
		apTextCenter(img, f.title, w/2, y, apLabel, clip(f.title, a.it.Title, w-2*mx))
		apTextCenter(img, f.body, w/2, y+60, apSecondary, clip(f.body, a.it.Sub, w-2*mx))
		c.npDrawStrip(img)
		y = c.npRects().strip.Max.Y + 40
		// -15, play/pause, +30
		cy := y + 90
		skip := func(id, label string, cx int) {
			r := image.Rect(cx-80, cy-80, cx+80, cy+80)
			ui.Circle(img, cx, cy, 70, apCard2)
			apTextCenter(img, f.headline, cx, cy, apLabel, label)
			p.buttons = append(p.buttons, button{id, r})
		}
		skip("pb:np:back", "−15", w/2-260)
		skip("pb:np:fwd", "+30", w/2+260)
		pr := image.Rect(w/2-100, cy-100, w/2+100, cy+100)
		what := "pause"
		if a.state != "playing" && a.state != "loading" {
			what = "play"
		}
		iconCircleButton(img, pr, apBlue, what)
		p.buttons = append(p.buttons, button{"pb:np:play", pr})
		y = cy + 150
		if a.state == "failed" || a.state == "loading" {
			msg := a.msg
			if a.state == "loading" {
				msg = "Loading…"
			}
			apTextCenter(img, f.callout, w/2, y, map[bool]color.RGBA{true: apRed, false: apSecondary}[a.state == "failed"], clip(f.callout, msg, w-2*mx))
			y += 60
		}
		// Speed, sleep timer, skip silences / intro: capsules.
		x := mx
		capsule := func(id, label string, on bool) {
			bw := ui.TextWidth(f.callout, label) + 60
			r := image.Rect(x, y, x+bw, y+80)
			bg := apCard2
			col := apLabel
			if on {
				bg, col = apBlue, apOnBlue
			}
			ui.RoundRect(img, r, 40, bg)
			apTextCenter(img, f.callout, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, col, label)
			p.buttons = append(p.buttons, button{id, r})
			x += bw + 18
		}
		capsule("pb:np:speed", strconv.FormatFloat(a.speed, 'g', -1, 64)+"×", a.speed != 1)
		sleep := "Sleep Timer"
		switch {
		case a.sleepEnd:
			sleep = "Sleep: end of episode"
		case !a.sleepAt.IsZero():
			sleep = "Sleep in " + strconv.Itoa(int(time.Until(a.sleepAt).Minutes()+0.99)) + " min"
		}
		capsule("pb:np:sleep", sleep, a.sleepEnd || !a.sleepAt.IsZero())
		if a.it.Kind == "podcast" {
			capsule("pb:np:silence", "Skip Silences", pbSettingsNow().SkipSilence)
			intro := "Skip Intro"
			if sh, ok := pcData.show(a.it.Feed); ok && sh.SkipIntro > 0 {
				intro = fmt.Sprintf("Skip Intro %d s", sh.SkipIntro)
			}
			if x+ui.TextWidth(f.callout, intro)+60 > w-mx {
				x, y = mx, y+100
			}
			capsule("pb:np:intro", intro, strings.Contains(intro, " s"))
		}
		y += 130
		if a.note != "" && time.Now().Before(a.noteUntil) {
			apTextCenter(img, f.callout, w/2, y, apSecondary, a.note)
			y += 60
		}
		if len(chs) > 0 {
			apText(img, f.title, mx, y+50, apLabel, "Chapters")
			y += 80
			cur := chapterAt(chs, a.pos)
			for i, ch := range chs {
				r := image.Rect(mx, y, w-mx, y+86)
				if i == cur {
					ui.RoundRect(img, r, 18, apCard2)
				}
				apText(img, f.callout, r.Min.X+24, r.Min.Y+56, apSecondary, clockText(ch.Start))
				apText(img, f.body, r.Min.X+190, r.Min.Y+56, apLabel, clip(f.body, ch.Title, r.Dx()-220))
				p.buttons = append(p.buttons, button{"pb:np:ch:" + strconv.Itoa(i), r})
				y += 96
			}
		}
	}
	y += 30
	apText(img, f.title, mx, y+50, apLabel, "Up Next")
	if len(q) > 0 {
		apTextRight(img, f.body, w-mx, y+50, apBlue, "Clear")
		p.buttons = append(p.buttons, button{"pb:np:clear", image.Rect(w-mx-180, y, w-mx, y+80)})
	}
	y += 80
	if len(q) == 0 {
		apText(img, f.callout, mx, y+40, apSecondary, "Add episodes and videos with “Up Next” on their pages.")
		y += 80
	}
	for i, it := range q {
		r := image.Rect(mx, y, w-mx, y+118)
		ui.RoundRect(img, r, radiusCard, apCard)
		ar := image.Rect(r.Min.X+14, r.Min.Y+14, r.Min.X+14+90, r.Max.Y-14)
		if it.Kind == "youtube" {
			ar.Max.X = ar.Min.X + 160
		}
		if cv := covers.get(it.Art, ar.Dx(), ar.Dy()); cv != nil {
			roundedImage(img, ar, cv, 10)
		} else {
			ui.RoundRect(img, ar, 10, apCard2)
		}
		tx := ar.Max.X + 24
		apText(img, f.headline, tx, r.Min.Y+50, apLabel, clip(f.headline, it.Title, r.Max.X-tx-120))
		sub := it.Sub
		if it.Video {
			sub = "Video · " + sub
		}
		apText(img, f.caption, tx, r.Min.Y+92, apSecondary, clip(f.caption, sub, r.Max.X-tx-120))
		p.buttons = append(p.buttons, button{"pb:np:q:" + strconv.Itoa(i), image.Rect(r.Min.X, r.Min.Y, r.Max.X-110, r.Max.Y)})
		xr := image.Rect(r.Max.X-100, r.Min.Y+19, r.Max.X-20, r.Max.Y-19)
		line(img, xr.Min.X+26, xr.Min.Y+26, xr.Max.X-26, xr.Max.Y-26, 5, apSecondary)
		line(img, xr.Max.X-26, xr.Min.Y+26, xr.Min.X+26, xr.Max.Y-26, 5, apSecondary)
		p.buttons = append(p.buttons, button{"pb:np:qx:" + strconv.Itoa(i), xr})
		y += 130
	}
	return p
}

// npDrawStrip draws the timeline and the times into Now Playing's strip.
func (c *console) npDrawStrip(img *image.RGBA) {
	a := c.aud
	if a == nil {
		return
	}
	f := apple()
	r := c.npRects().strip
	ui.Fill(img, r, apBG)
	tr := image.Rect(r.Min.X, r.Min.Y+30, r.Max.X, r.Min.Y+42)
	ui.RoundRect(img, tr, 6, apCard2)
	if a.dur > 0 {
		frac := min(max(a.pos/a.dur, 0), 1)
		kx := tr.Min.X + int(float64(tr.Dx())*frac)
		ui.RoundRect(img, image.Rect(tr.Min.X, tr.Min.Y, max(kx, tr.Min.X+12), tr.Max.Y), 6, apLabel)
		for _, ch := range a.it.Chapters {
			if ch.Start > 1 && ch.Start < a.dur {
				x := tr.Min.X + int(float64(tr.Dx())*ch.Start/a.dur)
				ui.Fill(img, image.Rect(x-2, tr.Min.Y, x+2, tr.Max.Y), apBG)
			}
		}
		ui.Circle(img, kx, (tr.Min.Y+tr.Max.Y)/2, 14, apLabel)
	}
	apText(img, f.caption, r.Min.X, r.Min.Y+96, apSecondary, clockText(a.pos))
	left := "−" + clockText(max(a.dur-a.pos, 0))
	if a.dur <= 0 {
		left = ""
	}
	apTextRight(img, f.caption, r.Max.X, r.Min.Y+96, apSecondary, left)
	if k := chapterAt(a.it.Chapters, a.pos); k >= 0 {
		apTextCenter(img, f.caption, (r.Min.X+r.Max.X)/2, r.Min.Y+88, apSecondary, clip(f.caption, a.it.Chapters[k].Title, r.Dx()/2))
	}
}

// npTimeStrip redraws only the strip on the page on screen. False if it can't (the page
// scrolled, something moves): then the page is drawn.
func (c *console) npTimeStrip() bool {
	p := c.page
	if p == nil || c.tabsOn != "pbt:nowplaying" || c.sc.drag || c.sc.cpuOn {
		return false
	}
	r := c.npRects().strip
	sy := c.scrollY()
	top := r.Min.Y - sy
	if top < p.header || r.Max.Y-sy > c.viewH() {
		return true // off screen: nothing to draw
	}
	c.npDrawStrip(p.img)
	c.pagePainted(r.Min.Y, r.Max.Y)
	band := p.img.SubImage(image.Rect(0, r.Min.Y, p.img.Rect.Dx(), r.Max.Y)).(*image.RGBA)
	c.s.blitRGBA(band, 0, c.barH+top)
	c.s.Flush()
	return true
}

// npTap handles Now Playing's buttons. Caller holds drawMu.
func (c *console) npTap(id string) bool {
	a := c.aud
	switch {
	case id == "isl:play":
		if a != nil {
			c.listenPause(a, a.state == "playing")
			c.islandRedraw()
		}
	case id == "pb:np:play" && a != nil:
		c.listenPause(a, a.state == "playing" || a.state == "loading")
	case id == "pb:np:back" && a != nil:
		c.listenSeek(a, a.pos-15)
	case id == "pb:np:fwd" && a != nil:
		c.listenSeek(a, a.pos+30)
	case id == "pb:np:speed" && a != nil:
		next := 1.0
		for i, s := range listenSpeeds {
			if s == a.speed && i+1 < len(listenSpeeds) {
				next = listenSpeeds[i+1]
			}
			if s == a.speed && i+1 == len(listenSpeeds) {
				next = listenSpeeds[0]
			}
		}
		if a.it.Kind == "youtube" && next > 2 { // YouTube goes to 2x
			next = 0.5
		}
		c.listenSetSpeed(a, next)
		c.showPage()
	case id == "pb:np:sleep" && a != nil:
		// Off → 15 → 30 → 60 min → end of episode → off.
		switch {
		case a.sleepEnd:
			a.sleepEnd = false
		case a.sleepAt.IsZero():
			a.sleepAt = time.Now().Add(15 * time.Minute)
		default:
			left := time.Until(a.sleepAt)
			switch {
			case left <= 15*time.Minute:
				a.sleepAt = time.Now().Add(30 * time.Minute)
			case left <= 30*time.Minute:
				a.sleepAt = time.Now().Add(60 * time.Minute)
			default:
				a.sleepAt, a.sleepEnd = time.Time{}, true
			}
		}
		c.showPage()
	case id == "pb:np:silence":
		cfg := pbSettingsNow()
		cfg.SkipSilence = !cfg.SkipSilence
		cfg.save()
		if a != nil && a.run != nil && a.it.Kind == "podcast" {
			c.listenSeek(a, a.pos)
		}
		c.showPage()
	case id == "pb:np:intro" && a != nil:
		// Off → 15 → 30 → 60 → 90 s → off.
		pcData.setShow(a.it.Feed, func(sh *pcShow) {
			steps := []int{0, 15, 30, 60, 90}
			for i, s := range steps {
				if s == sh.SkipIntro {
					sh.SkipIntro = steps[(i+1)%len(steps)]
					return
				}
			}
			sh.SkipIntro = 0
		})
		if _, ok := pcData.show(a.it.Feed); !ok {
			c.toastMsg("Follow the show to skip its intro")
		}
		c.showPage()
	case strings.HasPrefix(id, "pb:np:ch:") && a != nil:
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:np:ch:"))
		if i >= 0 && i < len(a.it.Chapters) {
			c.listenSeek(a, a.it.Chapters[i].Start)
			if a.state == "paused" {
				c.listenPause(a, false)
			}
		}
	case id == "pb:np:clear":
		upNext.do(func() {
			upNext.Items = nil
			upNext.saveLocked()
		})
		c.showPage()
	case strings.HasPrefix(id, "pb:np:qx:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:np:qx:"))
		if q := upNext.list(); i >= 0 && i < len(q) {
			upNext.remove(q[i].Kind, q[i].Key)
		}
		c.showPage()
	case strings.HasPrefix(id, "pb:np:q:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:np:q:"))
		if q := upNext.list(); i >= 0 && i < len(q) {
			c.listen(q[i])
			if c.mode == modePlaybox {
				c.showPage()
			}
		}
	default:
		return false
	}
	return true
}

// queueNext is what plays after a video in the player: Up Next's first. Caller holds drawMu.
func (c *console) queueNext() func() {
	return func() {
		next, ok := upNext.pop()
		if !ok {
			return
		}
		if !next.Video { // sound alone: back to Playbox's Now Playing, and it plays there
			c.closeVideo()
			c.pb.view, c.pb.sel = "nowplaying", nil
			c.listen(next)
			c.setMode(modePlaybox)
			return
		}
		c.listen(next)
	}
}
