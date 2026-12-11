package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"io"
	"strconv"
	"strings"
	"time"

	"margin-init/ui"
)

// The player's finger work and its settings panel (2026-12-05, user: "the sliding isn't smooth,
// it's not following my finger"; "brightness and volume move way more than I slide, I want a
// vertical bar like most players"; "a small preview when sliding on the progress bar, and the
// video keeps playing until I take my finger out at the new place"; "options in the player:
// quality, CC, codec and audio settings on the spot, switch from the earbuds to the speaker").
//
// A slide only records where the finger is; videoGestureFrame draws the latest once a frame
// (frameJob), and only the rows that change: the timeline band with its preview, or the bar.

const (
	prevW     = 320 // the preview picture, landscape pixels
	barW      = 150 // the brightness/volume bar's part: a thin line, its % above, its icon below
	barLine   = 360 // the line's length
	barH      = 70 + barLine + 90
	barPoints = 80 // points a whole screen's height of sliding moves (less sensitive, follows the finger)
	menuW     = 1040
	menuRow   = 92
)

// videoPreview keeps the timeline's preview pictures, one per stretch of the film.
type videoPreview struct {
	pics map[int]*image.RGBA // stretch → picture (nil: it couldn't be had)
	want int                 // the stretch the finger is on
	busy bool                // a picture is being fetched
	gen  int                 // counts pictures that arrived (the overlay's key)
}

// previewStep is the length of a stretch: one picture for every ~1% of the film.
func previewStep(dur float64) float64 { return min(max(dur/120, 2), 30) }

// previewSize: the picture's size, the film's shape at prevW wide.
func previewSize(p *videoProbe) (int, int) {
	h := prevW * 9 / 16
	if p != nil && p.w > 0 && p.h > 0 {
		h = min(max(prevW*p.h/p.w, 120), 320)
	}
	return prevW, h &^ 1
}

// videoWantPreview asks for the picture at t (fetched in the background, one at a time; the
// finger's latest place wins). Caller holds drawMu.
func (c *console) videoWantPreview(v *videoPlayer, t float64) {
	if v.probe == nil || v.probe.duration <= 0 || v.url == "" || previewGrab == nil {
		return
	}
	step := previewStep(v.probe.duration)
	v.prev.want = int(t / step)
	if v.prev.pics == nil {
		v.prev.pics = map[int]*image.RGBA{}
	}
	if _, ok := v.prev.pics[v.prev.want]; ok || v.prev.busy {
		return
	}
	v.prev.busy = true
	go func() {
		for {
			drawMu.Lock()
			k := v.prev.want
			_, have := v.prev.pics[k]
			if c.vid != v || have || v.ctx.Err() != nil {
				v.prev.busy = false
				drawMu.Unlock()
				return
			}
			url, w, h := v.url, 0, 0
			w, h = previewSize(v.probe)
			drawMu.Unlock()

			img := previewGrab(v.ctx, url, (float64(k)+0.5)*step, w, h)

			drawMu.Lock()
			if len(v.prev.pics) > 200 { // a long film slid end to end: start again
				v.prev.pics = map[int]*image.RGBA{}
			}
			v.prev.pics[k] = img
			v.prev.gen++
			if c.vid == v && v.scrub >= 0 && img != nil {
				c.onFrame(&v.gest, func() { c.videoGestureFrame("scrub") })
			}
			drawMu.Unlock()
		}
	}()
}

// previewGrab fetches one picture of the film at t, w x h (nil if it can't); tests replace it.
var previewGrab = func(ctx context.Context, url string, t float64, w, h int) *image.RGBA {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error",
		"-skip_frame", "nokey", // the key picture before t: no decoding up to t (fast)
		"-ss", strconv.FormatFloat(t, 'f', 2, 64), "-i", url,
		"-frames:v", "1", "-an", "-sn", "-dn",
		"-vf", fmt.Sprintf("scale=%d:%d:flags=fast_bilinear,format=rgba", w, h),
		"-f", "rawvideo", "pipe:1"}
	cmd := alpineCtxCmd(ctx, ffmpegPath(), args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	if cmd.Start() != nil {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	_, err = io.ReadFull(out, img.Pix)
	cmd.Process.Kill()
	cmd.Wait()
	if err != nil {
		return nil
	}
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	return img
}

// videoGestureFrame draws what a slide changed, only its rows. Caller holds drawMu.
func (c *console) videoGestureFrame(kind string) {
	v := c.vid
	if v == nil || c.mode != modeVideo || !c.screenOn || c.locked || c.pinMode != "" || c.alarm != "" {
		return
	}
	key := c.videoOverlayKey()
	parts := v.overlay
	if key == "" || key != v.ovKey || parts == nil {
		parts = c.videoOverlay()
		v.overlay, v.ovKey = parts, key
		v.ovBuilds++
	}
	H := c.s.fbH
	y0, y1 := 0, H
	switch kind {
	case "scrub": // the bottom bar and the preview over it
		y0 = H - 200 - 320 - 140
	case "bar": // only the bar's own rows
		y0, y1 = (H-barH)/2, (H+barH)/2
	}
	c.videoRecompose(y0, y1, parts)
}

// videoBarApply sets what the bar shows: the backlight or the sound's volume. Caller holds
// drawMu.
func (c *console) videoBarApply() {
	v := c.vid
	if v == nil {
		return
	}
	switch v.bar {
	case "bright":
		if v.barVal != c.cfg.Brightness {
			c.cfg.Brightness = v.barVal
			setBacklightQuiet(v.barVal)
		}
	case "volume":
		cfg := pbSettingsNow()
		if v.barVal != cfg.Volume {
			cfg.Volume = v.barVal
			if v.run != nil {
				v.run.volume.Store(int32(v.barVal))
			}
			if v.hw != nil {
				v.hw.send("vol %d", min(v.barVal, 100)*10)
			}
		}
	}
}

// videoBarFrame: once a frame while a finger slides brightness or volume, the latest value is
// set and the bar's rows drawn. Caller holds drawMu.
func (c *console) videoBarFrame() {
	c.videoBarApply()
	c.videoGestureFrame("bar")
}

// videoGestureKey: what the parts below show, for the overlay's key. Caller holds drawMu.
func (c *console) videoGestureKey() string {
	v := c.vid
	bar := ""
	if v.bar != "" && (time.Now().Before(v.barUntil) || v.touch.down) {
		bar = fmt.Sprint(v.bar, v.barVal)
	}
	prev := ""
	if v.scrub >= 0 {
		prev = fmt.Sprint(int(v.scrub*4), v.prev.gen)
	}
	menu := ""
	if v.menuOpen {
		menu = fmt.Sprint(c.videoMenuRows())
	}
	return "|" + bar + "|" + prev + "|" + menu
}

// videoGestureParts: the vertical bar, the timeline's preview, the settings panel.
func (c *console) videoGestureParts() []*ovPart {
	v := c.vid
	W, H := c.videoAreaW(), c.s.fbH
	f := apple()
	var parts []*ovPart
	if v.bar != "" && (time.Now().Before(v.barUntil) || v.touch.down) {
		parts = append(parts, c.ovKeep("bar", fmt.Sprint(v.bar, v.barVal), func(func(string, image.Rectangle)) *ovPart {
			// A thin line like YouTube's or MX Player's (2026-12-05, user: the capsule was too
			// thick; show the number): the % over it, the icon under it.
			x := 150
			if v.bar == "volume" {
				x = W - 150 - barW
			}
			p := newOvPart(barW, barH, x, (H-barH)/2)
			full := 100
			if v.bar == "volume" {
				full = 150
			}
			label := strconv.Itoa(v.barVal) + "%"
			lw := ui.TextWidth(f.headline, label) + 36
			ovRound(p.img, image.Rect((barW-lw)/2, 0, (barW+lw)/2, 56), 28, color.RGBA{0, 0, 0, 140})
			ovTextCenter(p.img, f.headline, barW/2, 28, label)
			cx, top, bot := float64(barW)/2, 70.0+4, 70.0+barLine-4
			ovCapsule(p.img, cx, top, cx, bot, 12, color.RGBA{0, 0, 0, 110}) // a dark edge: reads over white
			ovCapsule(p.img, cx, top, cx, bot, 6, color.RGBA{110, 110, 110, 180})
			if fill := float64(min(v.barVal, full)) / float64(full); fill > 0 {
				ovCapsule(p.img, cx, bot-(bot-top)*fill, cx, bot, 6, color.RGBA{255, 255, 255, 255})
			}
			if v.bar == "volume" { // a tick where 100% is: above it the sound is made louder
				y := int(bot - (bot-top)*100/150)
				ui.Fill(p.img, image.Rect(barW/2-14, y-1, barW/2+14, y+2), color.RGBA{255, 255, 255, 200})
			}
			icon := "☀"
			if v.bar == "volume" {
				icon = "♪"
			}
			ovCircle(p.img, barW/2, 70+barLine+45, 34, color.RGBA{0, 0, 0, 120})
			ovTextCenter(p.img, f.headline, barW/2, 70+barLine+45, icon)
			return p.seal()
		}))
	}
	if v.scrub >= 0 && v.probe != nil && v.probe.duration > 0 {
		step := previewStep(v.probe.duration)
		pic := v.prev.pics[int(v.scrub/step)]
		w, h := previewSize(v.probe)
		if pic == nil {
			h = 0 // no picture yet: just the time
		}
		tr := c.videoTrack()
		kx := tr.Min.X + int(float64(tr.Dx())*min(v.scrub/v.probe.duration, 1))
		label := clockText(v.scrub)
		if k := chapterAt(v.req.chapters, v.scrub); k >= 0 && len(v.req.chapters) > 1 {
			label += " · " + v.req.chapters[k].Title
		}
		pw := max(w+16, min(ui.TextWidth(f.headline, visual(label))+60, 700))
		ph := h + 16 + 76
		x := min(max(kx-pw/2, 40), W-40-pw)
		key := fmt.Sprint(int(v.scrub*4), pic != nil, x, label)
		parts = append(parts, c.ovKeep("preview", key, func(func(string, image.Rectangle)) *ovPart {
			p := newOvPart(pw, ph, x, H-200-ph-20)
			ovRound(p.img, p.img.Rect, 24, color.RGBA{0, 0, 0, 190})
			if pic != nil {
				px := (pw - w) / 2
				for yy := 0; yy < h; yy++ {
					copy(p.img.Pix[(8+yy)*p.img.Stride+px*4:], pic.Pix[yy*pic.Stride:yy*pic.Stride+w*4])
				}
			}
			ovTextCenter(p.img, f.headline, pw/2, h+16+36, clip(f.headline, label, pw-40))
			return p.seal()
		}))
	}
	if v.menuOpen {
		rows := c.videoMenuRows()
		parts = append(parts, c.ovKeep("menu", fmt.Sprint(rows), func(add func(string, image.Rectangle)) *ovPart {
			ph := 40 + 90 + menuRow*len(rows) + 30
			x0, y0 := (W-menuW)/2, max((H-ph)/2, 20)
			p := newOvPart(menuW, ph, x0, y0)
			ovRound(p.img, p.img.Rect, 40, ovGlass)
			ovRound(p.img, p.img.Rect, 40, ovGlass) // twice: reads over a bright film
			ovText(p.img, f.title, 50, 40+62, "Settings", false)
			ovCircle(p.img, menuW-80, 40+45, 36, ovGlass)
			line(p.img, menuW-94, 40+31, menuW-66, 40+59, 5, ovWhite)
			line(p.img, menuW-66, 40+31, menuW-94, 40+59, 5, ovWhite)
			add("v:menu", image.Rect(x0+menuW-140, y0+20, x0+menuW, y0+150))
			for i, r := range rows {
				ry := 40 + 90 + menuRow*i
				rr := image.Rect(30, ry, menuW-30, ry+menuRow-8)
				if r.id != "" {
					ovRound(p.img, rr, 28, color.RGBA{255, 255, 255, 30})
					add(r.id, rr.Add(image.Pt(x0, y0)))
				}
				ovText(p.img, f.headline, rr.Min.X+30, rr.Min.Y+56, r.name, false)
				val := r.value
				if r.id != "" {
					val += "  ›"
				}
				val = clip(f.headline, val, menuW-460)
				vx := rr.Max.X - 30 - ui.TextWidth(f.headline, visual(val))
				ovText(p.img, f.headline, vx, rr.Min.Y+56, val, false)
			}
			return p.seal()
		}))
	}
	return parts
}

type videoMenuRow struct{ name, value, id string }

// videoMenuRows: the settings panel's rows (id "" = information only). Caller holds drawMu.
func (c *console) videoMenuRows() []videoMenuRow {
	v := c.vid
	var rows []videoMenuRow
	if q := c.videoQualityLabel(); q != "" {
		rows = append(rows, videoMenuRow{"Quality", q, "v:m:quality"})
	} else if v.req.ytHeight > 0 {
		rows = append(rows, videoMenuRow{"Quality", strconv.Itoa(v.req.ytHeight) + "p (the only one)", ""})
	}
	cc := "Off"
	if v.subLang != "" {
		cc = langName(v.subLang)
	}
	if len(v.subLangs) > 0 {
		rows = append(rows, videoMenuRow{"Subtitles", cc, "v:m:cc"})
	} else {
		rows = append(rows, videoMenuRow{"Subtitles", "None for this video", ""})
	}
	rows = append(rows, videoMenuRow{"Speed", strconv.FormatFloat(v.speed, 'g', -1, 64) + "×", "v:m:speed"})
	// Sound: the earbuds get it only from the video chip (Android's sound goes to them).
	switch {
	case btConnected() && v.hw != nil && btSpeaker():
		rows = append(rows, videoMenuRow{"Sound", "Speaker", "v:m:sound"})
	case btConnected() && v.hw != nil:
		rows = append(rows, videoMenuRow{"Sound", "Earbuds", "v:m:sound"})
	case btConnected():
		rows = append(rows, videoMenuRow{"Sound", "Speaker (earbuds need the video chip)", ""})
	default:
		rows = append(rows, videoMenuRow{"Sound", "Speaker", ""})
	}
	// Decoding: the video chip (Android's own decoder) or the processor (ffmpeg).
	dec := "Processor"
	if v.hw != nil {
		dec = "Video chip"
	}
	if v.hw != nil || v.req.noHW {
		rows = append(rows, videoMenuRow{"Decoding", dec, "v:m:decode"})
	} else {
		why := c.hwEligible(v, v.probe, v.audioURL)
		if v.probe == nil || why == "" {
			why = "picked by Margin"
		}
		rows = append(rows, videoMenuRow{"Decoding", "Processor (" + why + ")", ""})
	}
	if v.hw == nil {
		rows = append(rows, videoMenuRow{"Picture", map[bool]string{true: "Half size (faster)", false: "Sharp"}[v.light], "v:m:light"})
	}
	if p := v.probe; p != nil {
		vid := strings.ToUpper(p.videoCodec)
		if p.w > 0 {
			vid += fmt.Sprintf(" · %d×%d", p.w, p.h)
		}
		if p.rateVal > 0 {
			vid += fmt.Sprintf(" · %.3g fps", p.rateVal)
		}
		rows = append(rows, videoMenuRow{"Video", vid, ""})
		snd := strings.ToUpper(p.audioCodec)
		switch {
		case v.audioURL != "" && snd == "":
			snd = "Its own stream"
		case snd == "":
			snd = "None"
		}
		if v.hw != nil && v.hw.remux != nil {
			snd += " → AAC for the chip"
		}
		rows = append(rows, videoMenuRow{"Audio", snd, ""})
		if p.format != "" {
			rows = append(rows, videoMenuRow{"Container", strings.Split(p.format, ",")[0], ""})
		}
	}
	return rows
}

// videoMenuTap handles the panel's rows. Caller holds drawMu.
func (c *console) videoMenuTap(id string) bool {
	v := c.vid
	switch id {
	case "v:menu":
		v.menuOpen = !v.menuOpen
		v.qualityOpen = false
	case "v:m:quality":
		v.menuOpen, v.qualityOpen = false, true
	case "v:m:cc":
		v.menuOpen, v.ccOpen = false, true
	case "v:m:speed":
		c.videoTap("v:speed")
		if c.vid == v {
			v.menuOpen = true
		}
	case "v:m:light":
		c.videoTap("v:light")
		v.menuOpen = true
	case "v:m:sound":
		speaker := !btSpeaker()
		btSetSpeaker(speaker)
		c.toastVideo(map[bool]string{true: "Sound: speaker", false: "Sound: earbuds"}[speaker])
	case "v:m:decode":
		req := v.req
		req.start, req.speed, req.subLang = v.pos, v.speed, v.subLang
		req.noHW = v.hw != nil
		if videoOpenHook != nil {
			videoOpenHook(c, req)
			return true
		}
		c.openVideo(req)
		c.toastVideo(map[bool]string{true: "Decoding on the processor…", false: "Decoding on the video chip…"}[req.noHW])
		return true
	default:
		return false
	}
	if c.vid == v {
		c.videoRedraw()
	}
	return true
}

// qualityBadge: "HD" for 720p and up (4K for 2160p), else "SD", for the quality icon.
func qualityBadge(q string) string {
	h := 0
	for _, f := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return r < '0' || r > '9' }) {
		if n, err := strconv.Atoi(f); err == nil && n > h {
			h = n
		}
	}
	switch {
	case h >= 2160 || strings.Contains(strings.ToLower(q), "4k"):
		return "4K"
	case h >= 720:
		return "HD"
	}
	return "SD"
}

// videoCCParts draws the subtitles list under the CC icon: Off, then each language. Caller holds
// drawMu.
func (c *console) videoCCParts() []*ovPart {
	v := c.vid
	if v == nil || !v.ccOpen {
		return nil
	}
	f := apple()
	W := c.videoAreaW()
	langs := append([]string{""}, v.subLangs...)
	if len(langs) > 8 {
		langs = langs[:8]
	}
	const rowH, pad, pw = 96, 24, 560
	ph := pad*2 + 70 + rowH*len(langs)
	x0, y0 := W-40-pw, 150
	return []*ovPart{c.ovKeep("cclist", fmt.Sprint(v.subLang, langs), func(add func(string, image.Rectangle)) *ovPart {
		p := newOvPart(pw, ph, x0, y0)
		ovRound(p.img, p.img.Rect, 36, ovGlass)
		ovRound(p.img, p.img.Rect, 36, ovGlass)
		ovText(p.img, f.headline, pad+20, pad+50, "Subtitles", false)
		for i, l := range langs {
			ry := pad + 70 + rowH*i
			r := image.Rect(pad, ry, pw-pad, ry+rowH-8)
			name := "Off"
			if l != "" {
				name = langName(l)
			}
			if l == v.subLang {
				ovRound(p.img, r, 28, ovGlass)
				cx, cy := r.Max.X-50, r.Min.Y+rowH/2-4
				line(p.img, cx-16, cy, cx-5, cy+12, 5, ovWhite)
				line(p.img, cx-5, cy+12, cx+16, cy-12, 5, ovWhite)
			}
			ovText(p.img, f.headline, r.Min.X+28, r.Min.Y+58, clip(f.headline, name, pw-160), false)
			add("v:c:"+strconv.Itoa(i), r.Add(image.Pt(x0, y0)))
		}
		return p.seal()
	})}
}
