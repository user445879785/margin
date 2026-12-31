package main

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"

	"margin-init/fonts"
	"margin-init/ui"
)

// What Playbox's pages are drawn with: the iPhone app's look (Theme.swift), two pixels for
// each of its points. Always dark, whatever Margin's own appearance.

var (
	pxBlack  = rgb(0x000000)
	pxCard   = rgb(0x171717) // white at 9%
	pxPill   = rgb(0x212121) // white at 13%
	pxHold   = rgb(0x1c1c1c) // a picture still loading
	pxGrey   = rgb(0x8d8d93)
	pxDim    = rgb(0x5a5a5e)
	pxLine   = rgb(0x2c2c2e)
	pxPink   = rgb(0xff4d6e)
	pxWhite  = rgb(0xffffff)
	pxYellow = rgb(0xffd60a)
	pxRed    = rgb(0xff453a)
	pxOrange = rgb(0xff9f0a)
	pxGreen  = rgb(0x30d158)
)

type pxFonts struct {
	large, title, row, head, sub, subSemi, foot, footSemi, cap, capSemi, cap2, cap2Semi font.Face
}

var pxFontSet struct {
	sync.Mutex
	scale float64
	f     *pxFonts
}

func pxf() *pxFonts {
	pxFontSet.Lock()
	defer pxFontSet.Unlock()
	if pxFontSet.f == nil || pxFontSet.scale != textScale {
		k := textScale
		reg := func(s float64) font.Face { return textFace("inter", fonts.InterRegular, false, s*k) }
		semi := func(s float64) font.Face { return textFace("inter-semibold", fonts.InterSemiBold, true, s*k) }
		bold := func(s float64) font.Face { return textFace("inter-bold", fonts.InterBold, true, s*k) }
		pxFontSet.scale = k
		pxFontSet.f = &pxFonts{large: bold(68), title: bold(44), row: bold(40), head: semi(33), sub: reg(30), subSemi: semi(30),
			foot: reg(26), footSemi: semi(26), cap: reg(24), capSemi: semi(24), cap2: reg(21), cap2Semi: semi(21)}
	}
	return pxFontSet.f
}

// pxDigits is the big number beside a ranked poster.
func pxDigits(size int) font.Face {
	return textFace("inter-bold", fonts.InterBold, true, float64(size))
}

// pxPage is a page being laid out from the top down. What a button does goes with it (act),
// so a page kept for later still does it.
type pxPage struct {
	*page
	c    *console
	f    *pxFonts
	w, y int
	n    int
}

// px begins a page of the tab on, about h tall (it grows when more is drawn).
func (c *console) px(on string, h int) *pxPage {
	img := canvas(c.s.W, max(h, c.viewH()))
	ui.Fill(img, img.Rect, pxBlack)
	p := &pxPage{page: &page{img: img, acts: map[string]func(){}, holds: map[string]func(){}}, c: c, f: pxf(), w: c.s.W}
	if on == "" { // opened over a tab: that one stays chosen
		on = "pbt:" + c.pb.view
	}
	c.booksTabs(p.page, on)
	p.y = marginTabsH + 16
	return p
}

// pxWhole begins a page that takes the whole screen, without the tabs.
func (c *console) pxWhole(h int) *pxPage {
	img := canvas(c.s.W, max(h, c.viewH()))
	ui.Fill(img, img.Rect, pxBlack)
	c.tabsOn = ""
	return &pxPage{page: &page{img: img, acts: map[string]func(){}, holds: map[string]func(){}}, c: c, f: pxf(), w: c.s.W}
}

// need makes sure h more pixels fit under y.
func (p *pxPage) need(h int) {
	if p.y+h <= p.img.Rect.Dy() {
		return
	}
	img := image.NewRGBA(image.Rect(0, 0, p.w, p.y+h+1200))
	n := copy(img.Pix, p.img.Pix)
	ui.Fill(img, image.Rect(0, n/img.Stride, p.w, img.Rect.Dy()), pxBlack)
	p.img = img
}

// done cuts the page under what was drawn.
func (p *pxPage) done() *page {
	h := max(p.y+60, p.c.viewH())
	if h < p.img.Rect.Dy() {
		p.img = p.img.SubImage(image.Rect(0, 0, p.w, h)).(*image.RGBA)
	} else if h > p.img.Rect.Dy() {
		p.need(h - p.y)
		p.img = p.img.SubImage(image.Rect(0, 0, p.w, h)).(*image.RGBA)
	}
	// Kept as it is, the page would hold all of the taller picture it was drawn in, and push
	// other tabs out of memory (viewMemBytes): it gets one of its own size.
	if n := 4 * p.w * h; cap(p.img.Pix) > n+n/16 {
		p.img, p.owned = cloneRGBA(p.img), true
	}
	return p.page
}

func (p *pxPage) newID() string {
	p.n++
	return "px:" + strconv.Itoa(p.n)
}

// act registers a button that does fn.
func (p *pxPage) act(r image.Rectangle, fn func()) string { return p.actID(p.newID(), r, fn) }

func (p *pxPage) actID(id string, r image.Rectangle, fn func()) string {
	p.buttons = append(p.buttons, button{id, r})
	if fn != nil {
		p.acts[id] = fn
	}
	return id
}

// --- drawing ---------------------------------------------------------------------------------

func (p *pxPage) text(f font.Face, x, y int, c color.Color, s string) { apText(p.img, f, x, y, c, s) }

func pxLH(f font.Face) int { return f.Metrics().Height.Ceil() + 4 }

// lines writes s in at most n lines (0: all) from the top y; the last one says it goes on.
func pxLines(img *image.RGBA, f font.Face, s string, x, y, width, n int, c color.Color) int {
	ls := wrapText(f, s, width)
	if n > 0 && len(ls) > n {
		ls = ls[:n]
		ls[n-1] = clip(f, ls[n-1]+" ...........", width)
		ls[n-1] = strings.TrimRight(ls[n-1], ". ") + "…"
	}
	asc := f.Metrics().Ascent.Ceil()
	for _, l := range ls {
		apText(img, f, x, y+asc, c, l)
		y += pxLH(f)
	}
	return y
}

func pxLinesCenter(img *image.RGBA, f font.Face, s string, cx, y, width, n int, c color.Color) int {
	ls := wrapText(f, s, width)
	if n > 0 && len(ls) > n {
		ls = ls[:n]
		ls[n-1] = clip(f, ls[n-1]+" ...........", width)
		ls[n-1] = strings.TrimRight(ls[n-1], ". ") + "…"
	}
	for _, l := range ls {
		apTextCenter(img, f, cx, y+pxLH(f)/2, c, l)
		y += pxLH(f)
	}
	return y
}

var pxCorners struct {
	sync.Mutex
	m map[int][]uint8
}

// pxCorner is how much of each pixel of a top-left corner of radius rad is inside, 0 to 255.
func pxCorner(rad int) []uint8 {
	pxCorners.Lock()
	defer pxCorners.Unlock()
	if t := pxCorners.m[rad]; t != nil || rad <= 0 {
		return t
	}
	t := make([]uint8, rad*rad)
	for y := range rad {
		for x := range rad {
			a := float64(rad) + 0.5 - math.Hypot(float64(x)+0.5-float64(rad), float64(y)+0.5-float64(rad))
			t[y*rad+x] = uint8(min(max(a, 0), 1) * 255)
		}
	}
	if pxCorners.m == nil {
		pxCorners.m = map[int][]uint8{}
	}
	pxCorners.m[rad] = t
	return t
}

// inside is how much of the pixel (x, y) of a w x h rounded rectangle is inside it.
func pxInside(cov []uint8, x, y, w, h, rad int) int {
	if x >= rad && x < w-rad || y >= rad && y < h-rad {
		return 255
	}
	if x >= rad {
		x = w - 1 - x
	}
	if y >= rad {
		y = h - 1 - y
	}
	return int(cov[y*rad+x])
}

func pxMix(d []uint8, c color.RGBA, a int) {
	d[0] = uint8((int(d[0])*(255-a) + int(c.R)*a) / 255)
	d[1] = uint8((int(d[1])*(255-a) + int(c.G)*a) / 255)
	d[2] = uint8((int(d[2])*(255-a) + int(c.B)*a) / 255)
}

// pxRound paints a rounded rectangle that lets a part of what's under it through.
func pxRound(img *image.RGBA, r image.Rectangle, rad int, c color.RGBA, alpha float64) {
	if alpha >= 1 {
		ui.RoundRect(img, r, rad, c)
		return
	}
	rad = max(min(rad, r.Dx()/2, r.Dy()/2), 0)
	cov, a := pxCorner(rad), int(alpha*255)
	v := r.Intersect(img.Rect)
	for y := v.Min.Y; y < v.Max.Y; y++ {
		row := img.Pix[img.PixOffset(v.Min.X, y):]
		for x := v.Min.X; x < v.Max.X; x++ {
			if k := pxInside(cov, x-r.Min.X, y-r.Min.Y, r.Dx(), r.Dy(), rad); k > 0 {
				pxMix(row[4*(x-v.Min.X):], c, a*k/255)
			}
		}
	}
}

// pxPut copies the picture cv into r with round corners; bg shows outside them.
func pxPut(img *image.RGBA, r image.Rectangle, rad int, cv *image.RGBA, bg color.RGBA) {
	v := r.Intersect(img.Rect)
	if v.Empty() {
		return
	}
	for y := v.Min.Y; y < v.Max.Y; y++ {
		copy(img.Pix[img.PixOffset(v.Min.X, y):][:4*v.Dx()], cv.Pix[(y-r.Min.Y)*cv.Stride+4*(v.Min.X-r.Min.X):][:4*v.Dx()])
	}
	pxCut(img, r, rad, bg)
}

// pxCut rounds the corners of what's drawn in r: bg shows outside them.
func pxCut(img *image.RGBA, r image.Rectangle, rad int, bg color.RGBA) {
	rad = min(rad, r.Dx()/2, r.Dy()/2)
	cov := pxCorner(rad)
	for y := 0; y < rad; y++ {
		for x := 0; x < rad; x++ {
			a := 255 - int(cov[y*rad+x])
			if a == 0 {
				continue
			}
			for _, pt := range [4]image.Point{{r.Min.X + x, r.Min.Y + y}, {r.Max.X - 1 - x, r.Min.Y + y}, {r.Min.X + x, r.Max.Y - 1 - y}, {r.Max.X - 1 - x, r.Max.Y - 1 - y}} {
				if pt.In(img.Rect) {
					pxMix(img.Pix[img.PixOffset(pt.X, pt.Y):], bg, a)
				}
			}
		}
	}
}

// pxRim outlines a rounded rectangle.
func pxRim(img *image.RGBA, r image.Rectangle, rad, w int, c color.RGBA, alpha float64) {
	rad = min(rad, r.Dx()/2, r.Dy()/2)
	cov, a := pxCorner(rad), int(alpha*255)
	in, irad := r.Inset(w), max(rad-w, 0)
	icov := pxCorner(irad)
	v := r.Intersect(img.Rect)
	for y := v.Min.Y; y < v.Max.Y; y++ {
		for x := v.Min.X; x < v.Max.X; x++ {
			if y >= r.Min.Y+rad && y < r.Max.Y-rad && x >= r.Min.X+w && x < r.Max.X-w {
				x = r.Max.X - w - 1
				continue
			}
			k := pxInside(cov, x-r.Min.X, y-r.Min.Y, r.Dx(), r.Dy(), rad)
			if (image.Point{x, y}).In(in) {
				k -= pxInside(icov, x-in.Min.X, y-in.Min.Y, in.Dx(), in.Dy(), irad)
			}
			if k > 0 {
				pxMix(img.Pix[img.PixOffset(x, y):], c, a*k/255)
			}
		}
	}
}

// pxShade darkens r from top to bottom through the stops (where, how dark).
func pxShade(img *image.RGBA, r image.Rectangle, stops ...[2]float64) {
	for y := max(r.Min.Y, img.Rect.Min.Y); y < min(r.Max.Y, img.Rect.Max.Y); y++ {
		t := float64(y-r.Min.Y) / float64(r.Dy())
		a := stops[len(stops)-1][1]
		for i := 1; i < len(stops); i++ {
			if t <= stops[i][0] {
				p, q := stops[i-1], stops[i]
				a = p[1]
				if q[0] > p[0] {
					a += (q[1] - p[1]) * max(t-p[0], 0) / (q[0] - p[0])
				}
				break
			}
		}
		if a > 0.004 {
			blendRect(img, image.Rect(r.Min.X, y, r.Max.X, y+1), pxBlack, a)
		}
	}
}

// pxGradient fills r from one colour at the top left to another at the bottom right.
func pxGradient(img *image.RGBA, r image.Rectangle, rad int, bg color.RGBA, cols ...color.RGBA) {
	const n = 1024 // its colours, worked out once: a tile has a hundred thousand dots
	var ramp [n][4]uint8
	for i := range ramp {
		t := i * (len(cols) - 1) * 256 / n
		a, b, k := cols[t>>8], cols[t>>8+1], t&255
		ramp[i] = [4]uint8{uint8((int(a.R)*(256-k) + int(b.R)*k) >> 8), uint8((int(a.G)*(256-k) + int(b.G)*k) >> 8),
			uint8((int(a.B)*(256-k) + int(b.B)*k) >> 8), 255}
	}
	v := r.Intersect(img.Rect)
	dx, dy := n<<15/max(r.Dx(), 1), n<<15/max(r.Dy(), 1)
	for y := v.Min.Y; y < v.Max.Y; y++ {
		row := img.Pix[img.PixOffset(v.Min.X, y):][:4*v.Dx()]
		at := (y-r.Min.Y)*dy + (v.Min.X-r.Min.X)*dx
		for x := 0; x+4 <= len(row); x += 4 {
			copy(row[x:x+4], ramp[at>>16&(n-1)][:])
			at += dx
		}
	}
	pxCut(img, r, rad, bg)
}

// pxArt draws the first of the addresses there is a picture at, with round corners. It gives
// the addresses to repaint for.
func pxArt(img *image.RGBA, r image.Rectangle, rad int, bg color.RGBA, urls ...string) (ok bool) {
	for i, u := range urls {
		if u == "" {
			continue
		}
		if cv := covers.get(u, r.Dx(), r.Dy()); cv != nil {
			pxPut(img, r, rad, cv, bg)
			return true
		}
		if i < len(urls)-1 && !covers.missing(u) {
			break // it may still come
		}
	}
	ui.RoundRect(img, r, rad, pxHold)
	return false
}

// missing: url couldn't be had, so another picture may take its place; if it's still on its
// way, those showing it hear of a failure too.
func (cc *coverCache) missing(url string) bool {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if f := cc.failed[url]; f != nil && f.gone { // a slow network isn't "no picture": it's asked for again
		return true
	}
	if cc.tell == nil || len(cc.tell) > 500 {
		cc.tell = map[string]bool{}
	}
	cc.tell[url] = true
	return false
}

// pxShapes are the little shapes already worked out: how much of each dot they cover, in
// quarters. Every poster has a star, and working one out takes longer than the poster.
var pxShapes sync.Map

func pxShape(img *image.RGBA, cx, cy, r int, c color.RGBA, name string, dot func(x, y, r int) int) {
	key := name + strconv.Itoa(r)
	kept, ok := pxShapes.Load(key)
	if !ok {
		m := make([]uint8, 0, (2*r+1)*(2*r+1))
		for y := -r; y <= r; y++ {
			for x := -r; x <= r; x++ {
				m = append(m, uint8(dot(x, y, r)))
			}
		}
		kept = m
		pxShapes.Store(key, m)
	}
	for i, in := range kept.([]uint8) {
		if pt := image.Pt(cx-r+i%(2*r+1), cy-r+i/(2*r+1)); in > 0 && pt.In(img.Rect) {
			pxMix(img.Pix[img.PixOffset(pt.X, pt.Y):], c, int(in)*255/4)
		}
	}
}

func pxStar(img *image.RGBA, cx, cy, r int, c color.RGBA) {
	pxShape(img, cx, cy, r, c, "star", pxStarDot)
}

func pxStarDot(x, y, r int) int {
	in := 0
	for s := range 4 {
		fx, fy := float64(x)+0.25+float64(s%2)*0.5, float64(y)+0.25+float64(s/2)*0.5
		ang := math.Mod(math.Atan2(fx, -fy)+4*math.Pi, 2*math.Pi/5)
		ang = math.Abs(ang - math.Pi/5)
		// The edge between a point (radius 1) and a notch (radius 0.45).
		d := math.Hypot(fx, fy) / float64(r)
		n := 0.45 * math.Sin(math.Pi/5) / (math.Sin(ang)*(1-0.45*math.Cos(math.Pi/5)) + math.Cos(ang)*0.45*math.Sin(math.Pi/5))
		if t := math.Pi/5 - ang; t >= 0 {
			n = 0.45 * math.Sin(math.Pi/5) / (0.45*math.Sin(math.Pi/5-t) + math.Sin(t))
		}
		if d <= n {
			in++
		}
	}
	return in
}

func pxHeart(img *image.RGBA, cx, cy, r int, c color.RGBA) {
	pxShape(img, cx, cy, r, c, "heart", pxHeartDot)
}

func pxHeartDot(x, y, r int) int {
	in := 0
	for s := range 4 {
		fx := (float64(x) + 0.25 + float64(s%2)*0.5) / float64(r) * 1.2
		fy := -(float64(y)+0.25+float64(s/2)*0.5)/float64(r)*1.2 + 0.1
		k := fx*fx + fy*fy - 1
		if k*k*k-fx*fx*fy*fy*fy <= 0 {
			in++
		}
	}
	return in
}

// pxPlay: a triangle with its weight in the middle.
func pxPlay(img *image.RGBA, cx, cy, r int, c color.RGBA) {
	for y := -r; y <= r; y++ {
		w := float64(2*r) * 0.88 * (1 - math.Abs(float64(y))/float64(r))
		x0 := cx - r*2/3
		ui.Fill(img, image.Rect(x0, cy+y, x0+int(w), cy+y+1), c)
		if pt := image.Pt(x0+int(w), cy+y); pt.In(img.Rect) {
			pxMix(img.Pix[img.PixOffset(pt.X, pt.Y):], c, int((w-math.Floor(w))*255))
		}
	}
}

// pxSpinner: loading.
func pxSpinner(img *image.RGBA, cx, cy, r int, c color.RGBA) { pxSpinnerAt(img, cx, cy, r, c, 7) }

// pxSpinnerAt: spoke lit is the brightest, the ones before it fade.
func pxSpinnerAt(img *image.RGBA, cx, cy, r int, c color.RGBA, lit int) {
	for i := range 8 {
		t := float64(i) * math.Pi / 4
		k := 0.25 + 0.75*float64((i+15-lit)%8)/7
		for s := 0.55; s <= 1; s += 0.08 {
			ui.Circle(img, cx+int(float64(r)*s*math.Sin(t)), cy-int(float64(r)*s*math.Cos(t)), max(r/9, 2), blend(img.RGBAAt(cx, cy), c, k))
		}
	}
}

// pxClapper: a film clapper (trailers).
func pxClapper(img *image.RGBA, cx, cy int, c color.RGBA) {
	r := image.Rect(cx-19, cy-4, cx+19, cy+18)
	pxRim(img, r, 5, 4, c, 1)
	line(img, cx-18, cy-9, cx+16, cy-17, 5, c)
	line(img, cx-6, cy-11, cx-2, cy-3, 3, c)
	line(img, cx+7, cy-14, cx+11, cy-3, 3, c)
}

// --- pieces ----------------------------------------------------------------------------------

// rowTitle writes a row's title at y, with a chevron when it opens. Gives the x after it.
func (p *pxPage) rowTitle(s string, opens bool, fn func()) int {
	p.need(80)
	p.text(p.f.row, pageGutter, p.y+40, pxWhite, s)
	x := pageGutter + ui.TextWidth(p.f.row, visual(s))
	if opens {
		iconChevronRight(p.img, x+18, p.y+27, pxGrey)
		x += 40
	}
	if fn != nil {
		p.act(image.Rect(0, p.y-14, x+20, p.y+64), fn)
	}
	p.y += 68
	return x
}

// big is a page's large title.
func (p *pxPage) big(s string) {
	p.text(p.f.large, pageGutter, p.y+64, pxWhite, s)
	p.y += 104
}

// nav is an opened page's bar: back, its title in the middle.
func (p *pxPage) nav(title string) {
	cy := p.y + 34
	p.back(cy, pxCard, 1)
	p.text2Center(p.f.head, cy, clip(p.f.head, title, p.w-480))
	p.y += 92
	p.header = p.y - 6 // it stays while the page scrolls under it
}

func (p *pxPage) text2Center(f font.Face, cy int, s string) {
	apTextCenter(p.img, f, p.w/2, cy, pxWhite, s)
}

// back is the round chevron that leaves the page.
func (p *pxPage) back(cy int, bg color.RGBA, alpha float64) {
	cx := pageGutter + 38
	pxRound(p.img, image.Rect(cx-38, cy-38, cx+38, cy+38), 38, bg, alpha)
	iconBack(p.img, cx-10, cy, pxWhite)
	p.actID("pb:back", image.Rect(0, cy-56, cx+70, cy+56), nil)
}

// pill draws a capsule with its label; what it's drawn with says whether it's chosen.
func pxPillDraw(img *image.RGBA, r image.Rectangle, label string, on bool, f font.Face) {
	bg, fg := pxPill, pxWhite
	if on {
		bg, fg = pxWhite, pxBlack
	}
	ui.RoundRect(img, r, r.Dy()/2, bg)
	apTextCenter(img, f, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, fg, label)
}

// button draws a wide capsule in the page's middle column.
func (p *pxPage) button(label string, cx int, bg, fg color.RGBA, fn func()) string {
	p.need(110)
	w := ui.TextWidth(p.f.subSemi, label) + 72
	r := image.Rect(cx-w/2, p.y, cx+w/2, p.y+80)
	ui.RoundRect(p.img, r, 40, bg)
	apTextCenter(p.img, p.f.subSemi, cx, p.y+40, fg, label)
	p.y += 100
	return p.act(r, fn)
}

// empty says there's nothing here, and what to do about it.
func (p *pxPage) empty(icon, title, text, action string, fn func()) {
	p.need(520)
	p.y += 120
	lucideIcon(p.img, icon, p.w/2, p.y+30, 84, pxGrey)
	p.y += 110
	p.y = pxLinesCenter(p.img, p.f.title, title, p.w/2, p.y, p.w-240, 2, pxWhite) + 12
	if text != "" {
		p.y = pxLinesCenter(p.img, p.f.sub, text, p.w/2, p.y, p.w-260, 8, pxGrey) + 30
	}
	if action != "" {
		p.button(action, p.w/2, pxPill, pxPink, fn)
	}
}

// spinner shows something loading, turning for as long as the page is on screen (wheelTicker).
func (p *pxPage) spinner(cx, cy, r int, c color.RGBA) {
	if backgroundRedraws && !p.c.wheels {
		p.c.wheels = true
		go p.c.wheelTicker()
	}
	at := image.Rect(cx-r-6, cy-r-6, cx+r+7, cy+r+7).Intersect(p.img.Rect)
	p.spins = append(p.spins, pageSpin{at: at, cx: cx, cy: cy, r: r, col: c, under: cloneRGBA(p.img.SubImage(at).(*image.RGBA))})
	pxSpinnerAt(p.img, cx, cy, r, c, spinPhase())
}

type pageSpin struct {
	at        image.Rectangle
	cx, cy, r int
	col       color.RGBA
	under     *image.RGBA // the page behind it
}

const spinStep = 90 * time.Millisecond

func spinPhase() int { return int(time.Now().UnixMilli()/spinStep.Milliseconds()) % 8 }

// wheelTicker turns the loading wheels of whatever page is on screen, in every tab. (Until
// 2026-12-31 Playbox's ticker did, so Pinterest's and Obsidian's wheels were still pictures.)
func (c *console) wheelTicker() {
	for {
		time.Sleep(spinStep)
		drawMu.Lock()
		if c.page != nil && c.screenOn && !c.locked && c.alarm == "" && c.pinMode == "" && c.xapp == nil &&
			c.mode != modeVideo && c.mode != modeTerminal && !c.sc.drag && !c.sc.cpuOn && !c.sc.gpuOn {
			c.spin()
		}
		drawMu.Unlock()
	}
}

// spin turns the page's loading wheels that are in view. Caller holds drawMu.
func (c *console) spin() bool {
	if len(c.page.spins) == 0 {
		return false
	}
	sy := c.pageTop()
	bottom := c.viewH()
	if c.skb.visible {
		bottom = min(bottom, c.skb.y0-c.barH)
	}
	view := image.Rect(0, sy+c.page.header, c.s.W, sy+bottom)
	any := false
	for _, s := range c.page.spins {
		if !s.at.Overlaps(view) && s.at.Min.Y >= c.page.header {
			continue
		}
		if c.skb.visible && s.at.Min.Y >= c.page.header && s.at.Max.Y > view.Max.Y {
			continue // partly under the keyboard, which it would be drawn over
		}
		pxCopy(c.page.img, s.under, s.at.Min)
		pxSpinnerAt(c.page.img, s.cx, s.cy, s.r, s.col, spinPhase())
		c.pbBlitAt(s.at)
		any = true
	}
	if any {
		c.s.Flush()
	}
	return any
}

func (p *pxPage) loading(h int) {
	p.need(h)
	p.spinner(p.w/2, p.y+h/2, 26, pxWhite)
	p.y += h
}

// note is small grey text under something.
func (p *pxPage) note(s string) {
	p.need(400)
	p.y = pxLines(p.img, p.f.cap, s, pageGutter, p.y, p.w-2*pageGutter, 0, pxGrey) + 8
}

// field is a text field; search ones are typed into in place.
func (p *pxPage) field(id, placeholder, value string, r image.Rectangle, search bool) {
	c := p.c
	ui.RoundRect(p.img, r, 24, pxPill)
	x := r.Min.X + 28
	if search {
		iconMagnifier(p.img, r.Min.X+42, (r.Min.Y+r.Max.Y)/2, pxGrey)
		x += 48
		if c.pb.typing && c.pb.field == id {
			c.inField = inlineField{mode: c.mode, field: id, r: r, x: x, header: p.header, dark: true}
		}
	}
	text, col := value, pxWhite
	if c.pb.typing && c.pb.field == id {
		text = withCursor(c.pb.editing, c.fieldBack)
	} else if text == "" {
		text, col = placeholder, pxGrey
	} else if search {
		cr := image.Rect(r.Max.X-90, r.Min.Y, r.Max.X, r.Max.Y)
		ui.Circle(p.img, r.Max.X-46, (r.Min.Y+r.Max.Y)/2, 17, pxDim)
		lucideIcon(p.img, "x", r.Max.X-46, (r.Min.Y+r.Max.Y)/2, 20, pxBlack)
		p.actID("pb:clear:"+id, cr, func() { c.pbClear(id) })
	}
	face := p.f.sub
	if search {
		face = apple().body
	}
	for text != "" && ui.TextWidth(face, text) > r.Max.X-x-60 {
		text = string([]rune(text)[1:])
	}
	p.text(face, x, (r.Min.Y+r.Max.Y)/2+12, col, text)
	p.buttons = append(p.buttons, button{"pb:type:" + id, r})
}

// --- rows that slide sideways ------------------------------------------------------------------

// pxCell is one thing in a sliding row, drawn with its left top corner at (x, y).
type pxCell struct {
	w    int
	draw func(img *image.RGBA, x, y int)
	urls []string // the pictures it waits for
	id   string   // "" = one of its own
	tap  func()
	hold func()
	hits []pxHit // smaller buttons on it
}

type pxHit struct {
	r  image.Rectangle // from the cell's corner
	fn func()
}

// row adds a sliding row of cells, h tall, at y.
func (p *pxPage) row(id string, h, gap int, cells []pxCell, snap int) {
	p.need(h + 40)
	y := p.y
	band := image.Rect(0, y-6, p.w, y+h+6)
	xs := make([]int, len(cells))
	hits := make([][]string, len(cells))
	urls := map[string]bool{}
	x := pageGutter
	for i := range cells {
		cl := &cells[i]
		xs[i] = x
		x += cl.w + gap
		if cl.id == "" {
			cl.id = p.newID()
		}
		if cl.tap != nil {
			p.acts[cl.id] = cl.tap
		}
		if cl.hold != nil {
			p.holds[cl.id] = cl.hold
		}
		for _, hit := range cl.hits {
			hid := p.newID()
			p.acts[hid] = hit.fn
			hits[i] = append(hits[i], hid)
		}
		for _, u := range cl.urls {
			if u != "" {
				urls[u] = true
			}
		}
	}
	contentW := x - gap + pageGutter
	c, pg := p.c, p.page
	paint := func(img *image.RGBA) {
		ui.Fill(img, image.Rect(img.Rect.Min.X, band.Min.Y, img.Rect.Max.X, band.Max.Y), pxBlack)
		off := c.rowOffset(id)
		var btns []button
		for i, cl := range cells {
			cx := xs[i] - off
			if cx+cl.w < img.Rect.Min.X || cx > img.Rect.Max.X {
				continue
			}
			cl.draw(img, cx, y)
			for k, hit := range cl.hits {
				btns = append(btns, button{hits[i][k], hit.r.Add(image.Pt(cx, y))})
			}
			btns = append(btns, button{cl.id, image.Rect(cx, y, cx+cl.w, y+h)})
		}
		pg.setRowButtons(id, btns)
	}
	if c.sc.goalRow == id { // drawn again on its way somewhere: it's there
		c.sc.x[id], c.sc.goalRow = c.sc.goal, ""
	}
	if off := c.rowOffset(id); off > max(contentW-p.w, 0) { // the row got shorter
		c.sc.x[id] = max(contentW-p.w, 0)
	}
	paint(p.img)
	p.addRow(id, band, contentW, paint)
	r := &p.rows[len(p.rows)-1]
	r.covers, r.snap, r.spots = urls, snap, map[string][]image.Rectangle{}
	for i, cl := range cells {
		for _, u := range cl.urls {
			if u != "" {
				r.spots[u] = append(r.spots[u], image.Rect(xs[i], band.Min.Y, xs[i]+cl.w, band.Max.Y))
			}
		}
	}
	p.y += h
}

type pxPillItem struct {
	id, label string
	icon      string // after the label
	on        bool
	fn        func(r image.Rectangle)
}

// pills is a sliding row of capsules.
func (p *pxPage) pills(id string, items []pxPillItem) {
	const h = 72
	cells := make([]pxCell, len(items))
	pg := p.page
	for i, it := range items {
		w := ui.TextWidth(p.f.subSemi, it.label) + 56
		if it.icon != "" {
			w += 32
		}
		if it.label == "" {
			w = h
		}
		cid := it.id
		if cid == "" {
			cid = p.newID()
		}
		cells[i] = pxCell{w: w, id: cid, draw: func(img *image.RGBA, x, y int) {
			bg, fg := pxPill, pxWhite
			if it.on {
				bg, fg = pxWhite, pxBlack
			}
			ui.RoundRect(img, image.Rect(x, y, x+w, y+h), h/2, bg)
			cx := x + w/2
			if it.icon != "" && it.label != "" {
				lucideIcon(img, it.icon, x+w-38, y+h/2+1, 24, fg)
				cx -= 16
			} else if it.icon != "" {
				lucideIcon(img, it.icon, cx, y+h/2, 28, fg)
			}
			apTextCenter(img, pxf().subSemi, cx, y+h/2, fg, it.label)
		}}
		if it.fn != nil {
			cells[i].tap = func() {
				r := image.Rect(0, 0, 0, 0)
				for _, b := range pg.rowBtns[id] { // where it is now: a menu opens under it
					if b.id == cid {
						r = b.r
					}
				}
				it.fn(r)
			}
		}
	}
	p.row(id, h, 16, cells, 0)
}

// --- posters -----------------------------------------------------------------------------------

// pxPosterSize is a poster's size; in a sliding row it stays low enough to slide smoothly.
func (c *console) pxPosterSize(row bool) (w, h, gap int) {
	w, h, gap = c.posterSize()
	if row && h > 390 {
		w, h = 260, 390
	}
	return w, h, gap
}

// pxPoster draws a poster, its rating and its title.
func pxPoster(img *image.RGBA, x, y, w, h int, it metaItem) {
	f := pxf()
	r := image.Rect(x, y, x+w, y+h)
	if !pxArt(img, r, 20, pxBlack, it.Poster) {
		pxLinesCenter(img, f.capSemi, it.Name, x+w/2, y+h/3, w-24, 4, pxGrey)
	}
	if it.IMDbRating != "" && w >= 140 {
		tw := ui.TextWidth(f.cap2Semi, it.IMDbRating)
		br := image.Rect(r.Max.X-tw-50, r.Min.Y+10, r.Max.X-10, r.Min.Y+46)
		pxRound(img, br, 18, pxBlack, 0.6)
		pxStar(img, br.Min.X+20, br.Min.Y+18, 9, pxYellow)
		apTextCenter(img, f.cap2Semi, br.Max.X-10-tw/2, br.Min.Y+18, pxWhite, it.IMDbRating)
	}
	apText(img, f.cap, x, r.Max.Y+34, pxGrey, clip(f.cap, it.Name, w))
}

const pxPosterText = 50 // the title's room under a poster

func (p *pxPage) posterCell(it metaItem, w, h int) pxCell {
	c := p.c
	return pxCell{w: w, urls: []string{it.Poster}, tap: func() { c.pbShow(it) }, draw: func(img *image.RGBA, x, y int) { pxPoster(img, x, y, w, h, it) }}
}

// grid lays posters out in rows; under says a second line for each ("" for none).
func (p *pxPage) grid(items []metaItem, cols int, under func(metaItem) string, tap func(metaItem)) {
	w, h, gap := p.c.posterSize()
	if cols > 0 {
		gap = 28
		w = (p.w - 2*pageGutter - gap*(cols-1)) / cols
		h = w * 3 / 2
	} else {
		cols = pbSettingsNow().PosterCols
	}
	rowH := h + pxPosterText + 20
	if under != nil {
		rowH += 30
	}
	p.need((len(items)+cols-1)/cols*rowH + 40)
	for i, it := range items {
		x, y := pageGutter+i%cols*(w+gap), p.y+i/cols*rowH
		pxPoster(p.img, x, y, w, h, it)
		if it.Poster != "" {
			p.slots = append(p.slots, coverSlot{url: it.Poster, r: image.Rect(x, y, x+w, y+h+pxPosterText), draw: func(img *image.RGBA) {
				ui.Fill(img, img.Rect, pxBlack)
				pxPoster(img, x, y, w, h, it)
			}})
		}
		if under != nil {
			p.text(p.f.cap2, x, y+h+64, pxDim, under(it))
		}
		p.act(image.Rect(x, y, x+w, y+h+pxPosterText), func() { tap(it) })
	}
	p.y += (len(items) + cols - 1) / cols * rowH
}

// --- settings-like groups ------------------------------------------------------------------------

type pxLineItem struct {
	id, label, value string
	icon             string
	col              color.RGBA // the label's (zero: white)
	on               *bool      // a switch
	check, opens     bool
	steps            [2]string // the ids of − and +
	fn               func()
}

func (p *pxPage) groupHeader(s string) {
	p.need(80)
	p.text(p.f.foot, pageGutter+30, p.y+44, pxGrey, s)
	p.y += 62
}

func (p *pxPage) groupFooter(s string) {
	p.need(300)
	p.y = pxLines(p.img, p.f.cap, s, pageGutter+30, p.y+14, p.w-2*pageGutter-60, 0, pxGrey) + 26
}

// group is a rounded card of lines.
func (p *pxPage) group(items []pxLineItem) {
	const rh = 100
	p.need(len(items)*rh + 40)
	x, w := pageGutter, p.w-2*pageGutter
	ui.RoundRect(p.img, image.Rect(x, p.y, x+w, p.y+len(items)*rh), 24, pxCard)
	for i, it := range items {
		r := image.Rect(x, p.y+i*rh, x+w, p.y+(i+1)*rh)
		cy := (r.Min.Y + r.Max.Y) / 2
		if i > 0 {
			ui.Fill(p.img, image.Rect(x+30, r.Min.Y, x+w, r.Min.Y+1), pxLine)
		}
		tx, right := x+30, r.Max.X-30
		if it.icon != "" {
			lucideIcon(p.img, it.icon, tx+20, cy, 38, pxPink)
			tx += 62
		}
		switch {
		case it.on != nil:
			sw := iosSwitch(p.img, right, cy, *it.on, true)
			right = sw.Min.X - 20
		case it.steps[0] != "":
			for k, id := range it.steps {
				br := image.Rect(right-230+k*120, cy-34, right-120+k*120, cy+34)
				ui.RoundRect(p.img, br, 34, pxLine)
				ui.Fill(p.img, image.Rect(br.Min.X+42, cy-2, br.Max.X-42, cy+2), pxWhite)
				if k == 1 {
					ui.Fill(p.img, image.Rect(br.Min.X+53, cy-13, br.Min.X+57, cy+13), pxWhite)
				}
				p.buttons = append(p.buttons, button{id, br})
			}
			right -= 250
		case it.check:
			iconCheck(p.img, right-34, cy, pxPink)
			right -= 60
		case it.opens:
			iconChevronRight(p.img, right-14, cy, pxDim)
			right -= 40
		}
		col := it.col
		if col.A == 0 {
			col = pxWhite
		}
		label := clip(p.f.sub, it.label, right-tx)
		p.text(p.f.sub, tx, cy+11, col, label)
		if it.value != "" {
			apTextRight(p.img, p.f.sub, right, cy+11, pxGrey, clip(p.f.sub, it.value, right-tx-ui.TextWidth(p.f.sub, label)-24))
		}
		if it.id != "" || it.fn != nil {
			id := it.id
			if id == "" {
				id = p.newID()
			}
			p.actID(id, r, it.fn)
		}
	}
	p.y += len(items) * rh
}
