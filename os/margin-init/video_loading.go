package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"

	"margin-init/fonts"
)

// The player's loading screen (2026-11-08, user: "make the loading ring like the iPhone one,
// info updating all the time, no background behind the text, white on black, 20% smaller, more
// info"): an iOS-style activity indicator (12 tapered spokes, the lit one going round once a
// second) and plain white text straight on the black screen, at 80% of the player's text sizes.
// videoTicker redraws it about 30 times a second, so the clock and the numbers move live.

type loadFonts struct{ status, big, line, small, button font.Face }

var (
	loadFontsOnce sync.Once
	loadFace      *loadFonts
)

// loadingFonts are the player's faces at 80% (apple(): title 44, headline 33, callout 30,
// caption 25).
func loadingFonts() *loadFonts {
	loadFontsOnce.Do(func() {
		k := textScale * 0.8
		loadFace = &loadFonts{
			status: textFace("inter-semibold", fonts.InterSemiBold, true, 33*k),
			big:    textFace("inter-bold", fonts.InterBold, true, 44*k),
			line:   textFace("inter", fonts.InterRegular, false, 30*k),
			small:  textFace("inter", fonts.InterRegular, false, 25*k),
			button: textFace("inter-semibold", fonts.InterSemiBold, true, 33*k),
		}
	})
	return loadFace
}

// The spinner (2026-12-03, user: "I just want the spokes to light up, not for it to spin"): 8
// spokes standing still, as on today's iPhone; the light runs round them, the lit spoke white
// and the ones behind it fading. The light moves smoothly (60 positions a round, once round
// every spinTurn) instead of a spoke at a time. Each position is drawn once and kept
// (spinSprite), so a frame is a copy of the spinner's square and its rows, at the panel's pace.
const (
	spinSpokes    = 8
	spinPositions = 60
	spinTurn      = 800 * time.Millisecond
)

// spinNow is the spinner's clock (tests set it).
var spinNow = time.Now

// spinnerPos is the spinner's position (0..spinPositions-1) at time now: wall time, so a slow
// redraw shows it where it should be by then.
func spinnerPos(now time.Time) int {
	ms := spinTurn.Milliseconds()
	return int(now.UnixMilli() % ms * spinPositions / ms) // 64-bit first: int is 32 bits on the tablet
}

var (
	spinMu      sync.Mutex
	spinSprites [2][spinPositions]*image.RGBA // [halo][position]
	spinSpans   [2][spinPositions][][]ovSpan  // where each has ink (ovPart.seal), shared read only
)

// spinSprite is the spinner at position pos drawn on a transparent square of side n, and where
// it has ink (both kept).
func spinSprite(pos, n int, halo bool) (*image.RGBA, [][]ovSpan) {
	h := 0
	if halo {
		h = 1
	}
	spinMu.Lock()
	defer spinMu.Unlock()
	if img := spinSprites[h][pos]; img != nil && img.Rect.Dx() == n {
		return img, spinSpans[h][pos]
	}
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	ovSpinner(img, float64(n)/2, float64(n)/2, loadSpin, float64(pos)/spinPositions, halo)
	spinSprites[h][pos] = img
	spinSpans[h][pos] = (&ovPart{img: img}).seal().spans
	return img, spinSpans[h][pos]
}

// ovSpinner draws the iOS activity indicator centred on (cx, cy), outer radius r, with the
// light turn (0..1) of the way round: 8 rounded spokes that don't move, each as bright as the
// light is close to it (iOS: the lit one 1, fading to about 0.3 behind it). halo draws a soft
// dark edge first, for use over a picture.
func ovSpinner(img *image.RGBA, cx, cy, r, turn float64, halo bool) {
	inner, width := r*0.42, r*0.26
	head := turn * spinSpokes // where the light is, in spokes from the top, clockwise
	for i := 0; i < spinSpokes; i++ {
		behind := math.Mod(head-float64(i)+spinSpokes, spinSpokes) // how far the light has passed it
		a := 1 - 0.72*math.Min(behind/float64(spinSpokes-1), 1)
		if behind > spinSpokes-1 { // the light arriving: from faint to lit
			a = 0.28 + 0.72*(behind-float64(spinSpokes-1))
		}
		ang := float64(i)*2*math.Pi/spinSpokes - math.Pi/2
		ca, sa := math.Cos(ang), math.Sin(ang)
		x0, y0 := cx+inner*ca, cy+inner*sa
		x1, y1 := cx+(r-width/2)*ca, cy+(r-width/2)*sa
		if halo {
			ovCapsule(img, x0, y0, x1, y1, width+4, color.RGBA{0, 0, 0, uint8(110 * a)})
		}
		v := uint8(255 * a)
		ovCapsule(img, x0, y0, x1, y1, width, color.RGBA{v, v, v, v}) // white, premultiplied
	}
}

// ovCapsule paints a line with round ends, anti-aliased, blending a premultiplied colour.
func ovCapsule(img *image.RGBA, x0, y0, x1, y1, w float64, c color.RGBA) {
	if c.A == 0 {
		return
	}
	hw := w / 2
	b := image.Rect(int(math.Min(x0, x1)-hw-1), int(math.Min(y0, y1)-hw-1),
		int(math.Max(x0, x1)+hw+2), int(math.Max(y0, y1)+hw+2)).Intersect(img.Rect)
	dx, dy := x1-x0, y1-y0
	ll := dx*dx + dy*dy
	for y := b.Min.Y; y < b.Max.Y; y++ {
		py := float64(y) + 0.5
		for x := b.Min.X; x < b.Max.X; x++ {
			px := float64(x) + 0.5
			t := 0.0
			if ll > 0 {
				t = math.Max(0, math.Min(1, ((px-x0)*dx+(py-y0)*dy)/ll))
			}
			d := math.Hypot(px-(x0+t*dx), py-(y0+t*dy))
			cov := math.Min(1, hw+0.5-d)
			if cov <= 0 {
				continue
			}
			o := img.PixOffset(x, y)
			p := img.Pix[o : o+4 : o+4]
			k := 1 - float64(c.A)/255*cov
			p[0] = uint8(float64(c.R)*cov + float64(p[0])*k)
			p[1] = uint8(float64(c.G)*cov + float64(p[1])*k)
			p[2] = uint8(float64(c.B)*cov + float64(p[2])*k)
			p[3] = uint8(float64(c.A)*cov + float64(p[3])*k)
		}
	}
}

// elapsedText is a running clock with hundredths: "0:07.42".
func elapsedText(d time.Duration) string {
	s := d.Seconds()
	return fmt.Sprintf("%d:%05.2f", int(s)/60, math.Mod(s, 60))
}

// loadingInfo is what the loading screen says: a status line, a big figure (or ""), the lines
// under it and a small last line (the file).
func (c *console) loadingInfo(now time.Time) (status, big string, lines []string, small string) {
	v := c.vid
	var st tstatus
	if v.req.job != nil {
		st = engine.shownStatus(v.req.job)
	}
	peers := func() string { return peersLine(st) }
	got := func() string {
		if st.Size <= 0 {
			return ""
		}
		left := ""
		if st.Speed > 1024 && st.Done < st.Size {
			left = " · whole file in " + clockText(float64(st.Size-st.Done)/st.Speed)
		}
		return fmt.Sprintf("%s of %s · %s/s%s", humanBytes(float64(st.Done)), humanBytes(float64(st.Size)), humanBytes(st.Speed), left)
	}
	add := func(l string) {
		if l != "" {
			lines = append(lines, l)
		}
	}
	switch v.state {
	case "install":
		status = "Getting the player ready"
		add(v.msg)
	case "torrent":
		switch {
		case v.req.job == nil:
			status = "Starting the torrent"
			add("Opening the torrent client and adding the source")
		case st.State == "resolving":
			status = "Finding the torrent"
			add("Asking trackers and the DHT for peers")
			add(peers())
		default:
			status = "Caching the start of the film"
			if st.Size > 0 {
				big = fmt.Sprintf("%.2f%%", float64(st.Done)/float64(st.Size)*100)
			}
			add(got())
			add(peers())
			add(waitingLine(st))
		}
	case "probing":
		status = "Reading the film's details"
		add(v.msg) // "Trying again (1 of 3)…" after a failed read
		add(got())
		if v.req.job != nil {
			add(peers())
			add(waitingLine(st))
		}
	case "failed":
		status = "Playback failed"
		add(v.msg)
	default: // starting
		status = "Starting the picture"
		if p := v.probe; p != nil {
			add(fmt.Sprintf("%d×%d · %s · %.2f fps · %s", p.w, p.h, strings.ToUpper(p.videoCodec), p.rateVal, clockText(p.duration)))
			if v.pos > 1 {
				add("From " + clockText(v.pos))
			}
		}
		if v.req.job != nil {
			add(fmt.Sprintf("Buffering · %s/s · %d connected", humanBytes(st.Speed), st.Peers))
		}
	}
	small = st.Name
	if small == "" && v.req.local != "" {
		small = v.req.local
	}
	return
}

// videoLoadingParts: before the first frame, the spinner and what's happening, in white on the
// black screen (no card behind it), as two parts so the spinner can be redrawn alone.
func (c *console) videoLoadingParts() []*ovPart {
	c.vid.cardBtnAt = len(c.vid.buttons)
	p := c.videoLoadingCard()
	if c.vid.state == "failed" {
		return []*ovPart{p}
	}
	cx, cy := loadingSpinnerCentre(p)
	sp := c.videoSpinnerPartAt(cx, cy, true)
	return []*ovPart{p, sp, c.videoClockPart()}
}

// videoClockPart is the loading screen's running clock ("Elapsed 0:07.42"), a part of its own
// so it's redrawn with the spinner at every frame.
func (c *console) videoClockPart() *ovPart {
	v := c.vid
	lf := loadingFonts()
	r := v.clockAt
	// The same picture every frame, cleared and drawn again (a new one each frame was ~9 MB a
	// second of garbage for the tablet's collector).
	if v.clockImg == nil || v.clockImg.Rect.Dx() != r.Dx() || v.clockImg.Rect.Dy() != r.Dy() {
		v.clockImg = image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	}
	clear(v.clockImg.Pix)
	p := &ovPart{img: v.clockImg, x: r.Min.X, y: r.Min.Y}
	ovTextCenter(p.img, lf.line, r.Dx()/2, r.Dy()/2, "Elapsed "+elapsedText(spinNow().Sub(v.loadAt)))
	p.clock = true
	return p.seal()
}

const loadSpin = 36.0 // the loading spinner's outer radius

// loadCard is what the loading screen's text says, read under drawMu; the card itself is drawn
// from it alone (renderLoadingCard), so the ticker can draw it without holding the screen.
type loadCard struct {
	W, H               int
	failed             bool
	status, big, small string
	lines              []string
}

func (in loadCard) key() string {
	return fmt.Sprint(in.W, in.H, in.failed, in.status, in.big, in.small, in.lines)
}

// loadingCardInput reads what the card says now. Caller holds drawMu.
func (c *console) loadingCardInput() loadCard {
	status, big, lines, small := c.loadingInfo(time.Now())
	return loadCard{W: c.s.fbW, H: c.s.fbH, failed: c.vid.state == "failed", status: status, big: big, small: small, lines: lines}
}

// videoLoadingCard is the loading screen's text and buttons (the spinner is its own part).
// Caller holds drawMu.
func (c *console) videoLoadingCard() *ovPart {
	v := c.vid
	in := c.loadingCardInput()
	p, clockAt, btns := renderLoadingCard(in)
	if !in.failed {
		v.clockAt = clockAt
	}
	v.buttons = append(v.buttons, btns...)
	v.cardKey = in.key()
	return p
}

// renderLoadingCard draws the card for in: its part, where the running clock goes, and its
// buttons (screen coordinates). It touches nothing shared: the ticker calls it without drawMu.
func renderLoadingCard(in loadCard) (*ovPart, image.Rectangle, []button) {
	lf := loadingFonts()
	W, H := in.W, in.H
	pw := min(W-160, 960)
	textW := pw - 40
	var wrapped []string
	for _, l := range in.lines {
		wrapped = append(wrapped, wrapText(lf.line, l, textW)...)
	}
	const spin = loadSpin
	lineH := lf.line.Metrics().Height.Ceil() + 8
	h := int(2*spin) + 40 + 50
	if in.big != "" {
		h += 62
	}
	h += lineH*(len(wrapped)+1) + 40 + 60 + 20 // +1: the clock's line (videoClockPart)
	if in.small != "" {
		h += 40
	}
	p := newOvPart(pw, h, (W-pw)/2, (H-h)/2)
	img := p.img
	cx := pw / 2
	y := int(2*spin) + 40
	ovTextCenter(img, lf.status, cx, y+20, in.status)
	y += 50
	if in.big != "" {
		ovTextCenter(img, lf.big, cx, y+28, in.big)
		y += 62
	}
	for _, l := range wrapped {
		ovTextCenter(img, lf.line, cx, y+lineH/2, l)
		y += lineH
	}
	var clockAt image.Rectangle
	if !in.failed { // the clock's line: drawn by itself (videoClockPart)
		clockAt = image.Rect(p.x+20, p.y+y, p.x+pw-20, p.y+y+lineH)
		y += lineH
	}
	if in.small != "" {
		ovTextCenter(img, lf.small, cx, y+20, clip(lf.small, in.small, textW))
		y += 40
	}
	y += 30
	bw := 200
	var btns []button
	if in.failed {
		rr := image.Rect(cx-bw-12, y, cx-12, y+60)
		ovRound(img, rr, 30, apBlue)
		ovTextCenter(img, lf.button, (rr.Min.X+rr.Max.X)/2, y+30, "Try Again")
		btns = append(btns, button{"v:play", rr.Add(image.Pt(p.x, p.y))})
		br := image.Rect(cx+12, y, cx+bw+12, y+60)
		ovRound(img, br, 30, color.RGBA{44, 44, 46, 255})
		ovTextCenter(img, lf.button, (br.Min.X+br.Max.X)/2, y+30, "Close")
		btns = append(btns, button{"v:close", br.Add(image.Pt(p.x, p.y)).Inset(-10)})
	} else {
		br := image.Rect(cx-bw/2, y, cx+bw/2, y+60)
		ovRound(img, br, 30, color.RGBA{44, 44, 46, 255})
		ovTextCenter(img, lf.button, cx, y+30, "Close")
		btns = append(btns, button{"v:close", br.Add(image.Pt(p.x, p.y)).Inset(-10)})
	}
	p.live = true
	return p.seal(), clockAt, btns
}

// loadingSpinnerCentre is where the loading screen's spinner goes over its card.
func loadingSpinnerCentre(card *ovPart) (int, int) {
	return card.x + card.img.Rect.Dx()/2, card.y + int(loadSpin) + 2
}

// swapLoadingCard puts a card drawn off the lock (renderLoadingCard) on the screen: the card,
// the spinner and the clock moved with it, the buttons, and only the rows the old and new card
// cover. False if the screen moved on meanwhile (the next text step draws it again). Caller
// holds drawMu.
func (c *console) swapLoadingCard(key string, failed bool, p *ovPart, clockAt image.Rectangle, btns []button) bool {
	v := c.vid
	if v == nil || v.frame != nil || v.overlay == nil || (v.state == "failed") != failed || c.mode != modeVideo ||
		v.cardBtnAt > len(v.buttons) {
		return false
	}
	ci := -1
	for i, q := range v.overlay {
		if q.live && !q.spin && !q.clock {
			ci = i
		}
	}
	if ci < 0 {
		return false
	}
	old := v.overlay[ci]
	lo, hi := min(old.y, p.y), max(old.y+old.img.Rect.Dy(), p.y+p.img.Rect.Dy())
	v.overlay[ci] = p
	if !failed {
		v.clockAt = clockAt
	}
	for i, q := range v.overlay {
		switch {
		case q.spin:
			cx, cy := loadingSpinnerCentre(p)
			v.overlay[i] = c.videoSpinnerPartAt(cx, cy, true)
		case q.clock && !v.clockAt.Empty():
			v.overlay[i] = c.videoClockPart()
		}
	}
	v.buttons = append(v.buttons[:v.cardBtnAt:v.cardBtnAt], btns...)
	v.cardKey = key
	if old.x != p.x || old.y != p.y || old.img.Rect != p.img.Rect {
		c.videoRecompose(lo, hi, v.overlay)
		return true
	}
	// Same place and size (the usual case: a figure changed): only the rows that differ.
	st, n := p.img.Stride, p.img.Rect.Dy()
	same := func(y int) bool { return bytes.Equal(old.img.Pix[y*st:(y+1)*st], p.img.Pix[y*st:(y+1)*st]) }
	drawn := false
	for _, q := range v.overlay { // the spinner and the clock were made again just now
		if q.spin || q.clock {
			drawn = c.videoRecomposeRows(q.y, q.y+q.img.Rect.Dy(), v.overlay) || drawn
		}
	}
	for y := 0; y < n; {
		if same(y) {
			y++
			continue
		}
		y1 := y + 1
		for y1 < n && !same(y1) {
			y1++
		}
		drawn = c.videoRecomposeRows(p.y+y, p.y+y1, v.overlay) || drawn
		y = y1
	}
	if drawn {
		if err := c.s.FlushFrame(); err != nil {
			log.Printf("flush: %v", err)
		}
	}
	return true
}

// videoSpinnerPart is the spinner alone over the picture (seeking, starting again), with a dark
// edge so it shows on bright frames.
func (c *console) videoSpinnerPart() *ovPart {
	W, H := c.s.fbW, c.s.fbH
	return c.videoSpinnerPartAt(W/2, H/2, false)
}

// videoSpinnerPartAt is the spinner centred on (cx, cy): on black for the loading screen (live),
// with a halo over a picture otherwise.
func (c *console) videoSpinnerPartAt(cx, cy int, live bool) *ovPart {
	n := int(2*loadSpin) + 12
	img, spans := spinSprite(spinnerPos(spinNow()), n, !live)
	return &ovPart{img: img, spans: spans, x: cx - n/2, y: cy - n/2, live: live, spin: true}
}

// videoLoadingText brings the loading card's words up to date: when they changed, the card is
// drawn on another goroutine, without drawMu, and swapped in (swapLoadingCard) when ready. One
// at a time. Caller holds drawMu.
func (c *console) videoLoadingText(v *videoPlayer) {
	if v.cardBusy {
		return
	}
	in := c.loadingCardInput()
	key := in.key()
	if key == v.cardKey {
		return
	}
	v.cardBusy = true
	go func() {
		p, clockAt, btns := renderLoadingCard(in)
		drawMu.Lock()
		defer drawMu.Unlock()
		v.cardBusy = false
		if c.vid == v && c.swapLoadingCard(key, in.failed, p, clockAt, btns) {
			v.spinCards++
		}
	}()
}

// noteSpinFrame counts the loading screen's frames, and every 5 s writes to init.log how many
// a second it managed and the slowest ("playbox: spinner ..."), to see on the tablet whether
// the spinner keeps the panel's pace.
func (v *videoPlayer) noteSpinFrame(d time.Duration) {
	now := time.Now()
	if v.spinFrom.IsZero() {
		v.spinFrom = now
	}
	v.spinFrames++
	v.spinSlow = max(v.spinSlow, d)
	if gap := now.Sub(v.spinLast); !v.spinLast.IsZero() {
		v.spinGap = max(v.spinGap, gap)
	}
	v.spinLast = now
	if el := now.Sub(v.spinFrom); el >= 5*time.Second {
		log.Printf("playbox: spinner %.0f frames a second, slowest frame %v, longest gap %v, card redrawn %d times",
			float64(v.spinFrames)/el.Seconds(), v.spinSlow.Round(100*time.Microsecond), v.spinGap.Round(time.Millisecond), v.spinCards)
		v.spinFrom, v.spinFrames, v.spinSlow, v.spinGap, v.spinCards = now, 0, 0, 0, 0
	}
}
