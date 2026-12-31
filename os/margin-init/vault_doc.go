package main

import (
	"bytes"
	"image"
	"image/color"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-fonts/dejavu/dejavusansmono"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"

	"margin-init/ui"
)

// A note laid out: everything has its place before anything is drawn, so a long note is drawn a
// part at a time, and a ticked to-do only where it is.

type mdOp struct {
	y0, y1 int
	back   bool // a card behind text: a page may end inside it
	draw   func(img *image.RGBA, dy int)
}

type mdHit struct {
	r         image.Rectangle
	note, web string
	tick      int    // a to-do's line + 1
	edit      int    // the empty line to write in, 1 for the first
	fold      string // a callout's
	live      string // a live block's key
}

type mdSpot struct { // where a block is: held, it can be changed
	r        image.Rectangle
	from, to int
}

type mdDoc struct {
	ops   []mdOp
	hits  []mdHit
	spots []mdSpot
	heads []mdHeading
	cuts  []int // where its parts begin
	lives []vaultLiveAsk
	h     int
}

type mdHeading struct {
	text     string
	level, y int
}

const mdPartH = 7000

var (
	obPurple = rgb(0xa88bfa)
	obCode   = rgb(0x1a1a1c)
	obMark   = rgb(0x5a4d12)
)

func mdMonoFace(size float64) font.Face {
	return textFace("dejavusansmono", dejavusansmono.TTF, false, size*textScale)
}

type mdLayout struct {
	d      *mdDoc
	f      *pxFonts
	folded func(key string, def bool) bool
	pic    func(name string, w int) (img *image.RGBA, ok bool) // ok: the vault has it
	there  func(link string) bool
	live   func(code string, w int, in []string) (vaultLiveAsk, vaultLive)
	style  func(kind string) (mdCallout, bool)
	in     []string    // the callouts around
	grow   func(y int) // makes the last card reach down to y
}

func mdLay(blocks []*mdBlock, w int, l *mdLayout) *mdDoc {
	l.d, l.f = &mdDoc{}, pxf()
	y := l.blocks(blocks, pageGutter, w-2*pageGutter, 0)
	d := l.d
	d.h = y
	d.cuts = []int{0}
	for at := 0; y-at > mdPartH+600; {
		c := at + mdPartH
		for again := true; again; {
			again = false
			for _, o := range d.ops {
				if !o.back && o.y0 < c && c < o.y1 {
					c, again = o.y0, true
				}
			}
		}
		if c < at+1000 {
			c = at + mdPartH
		}
		at = c
		d.cuts = append(d.cuts, at)
	}
	return d
}

// part is which part y is in.
func (d *mdDoc) part(y int) int {
	n := 0
	for i, c := range d.cuts {
		if y >= c {
			n = i
		}
	}
	return n
}

func (d *mdDoc) ends(part int) int {
	if part+1 < len(d.cuts) {
		return d.cuts[part+1]
	}
	return d.h
}

// draw paints the note between y0 and y1 onto img, dy lower. What's outside is cut.
func (d *mdDoc) draw(img *image.RGBA, y0, y1, dy int) {
	img = img.SubImage(image.Rect(img.Rect.Min.X, y0+dy, img.Rect.Max.X, y1+dy)).(*image.RGBA)
	for _, o := range d.ops {
		if o.y1 > y0 && o.y0 < y1 {
			drawCheck()
			o.draw(img, dy)
		}
	}
}

func (l *mdLayout) op(y0, y1 int, draw func(img *image.RGBA, dy int)) {
	l.d.ops = append(l.d.ops, mdOp{y0, y1, false, draw})
}

// behind keeps a place for a card drawn under what comes next; the caller gives its size after.
func (l *mdLayout) behind() func(r image.Rectangle, draw func(img *image.RGBA, r image.Rectangle)) {
	i := len(l.d.ops)
	l.d.ops = append(l.d.ops, mdOp{back: true, draw: func(*image.RGBA, int) {}})
	return func(r image.Rectangle, draw func(img *image.RGBA, r image.Rectangle)) {
		l.d.ops[i] = mdOp{r.Min.Y, r.Max.Y, true, func(img *image.RGBA, dy int) { draw(img, r.Add(image.Pt(0, dy))) }}
	}
}

func (l *mdLayout) spot(b *mdBlock, r image.Rectangle) {
	if b.to > b.from {
		l.d.spots = append(l.d.spots, mdSpot{r, b.from, b.to})
	}
}

func (l *mdLayout) blocks(bs []*mdBlock, x, w, y int) int {
	for i, b := range bs {
		if i > 0 {
			switch {
			case b.kind == mdHead:
				y += 34
			case b.kind == mdItem && bs[i-1].kind == mdItem:
				y += 6
			default:
				y += 20
			}
		}
		y0 := y
		y = l.block(b, x, w, y)
		l.spot(b, image.Rect(x-20, y0-3, x+w+20, y+3))
	}
	return y
}

func (l *mdLayout) block(b *mdBlock, x, w, y int) int {
	f := l.f
	switch b.kind {
	case mdHead:
		face, col := f.subSemi, pxWhite
		switch b.level {
		case 1:
			face = f.title
		case 2:
			face = f.row
		case 3:
			face = f.head
		case 4, 5, 6:
			col = rgb(0xd0d0d5)
		}
		l.d.heads = append(l.d.heads, mdHeading{mdPlain(b.text), b.level, y})
		return l.text(mdSpans(b.text), face, face, x, w, y, col)
	case mdRule:
		l.op(y+10, y+12, func(img *image.RGBA, dy int) { ui.Fill(img, image.Rect(x, y+10+dy, x+w, y+12+dy), pxLine) })
		return y + 22
	case mdItem:
		return l.item(b, x, w, y)
	case mdQuote:
		return l.quote(b, x, w, y)
	case mdTable:
		return l.table(b, x, w, y)
	case mdCode:
		return l.code(b, x, w, y)
	case mdPicture:
		return l.picture(b, x, w, y)
	case mdProps:
		card := l.behind()
		y0 := y
		y += 18
		for _, r := range b.rows {
			kw := min(w/3, 300)
			k := clip(f.cap, r[0], kw-20)
			yy := y
			l.op(y, y+pxLH(f.cap), func(img *image.RGBA, dy int) {
				apText(img, f.cap, x+26, yy+dy+f.cap.Metrics().Ascent.Ceil(), pxGrey, k)
			})
			y = max(l.text(mdSpans(r[1]), f.cap, f.capSemi, x+26+kw, w-kw-52, y, rgb(0xd0d0d5)), y+pxLH(f.cap)) + 6
		}
		y += 12
		card(image.Rect(x, y0, x+w, y), func(img *image.RGBA, r image.Rectangle) { ui.RoundRect(img, r, 20, pxCard) })
		return y
	}
	return l.text(mdSpans(b.text), f.sub, f.subSemi, x, w, y, rgb(0xe6e6ea))
}

func (l *mdLayout) item(b *mdBlock, x, w, y int) int {
	f := l.f
	x, w = x+b.level*44, w-b.level*44
	lh := pxLH(f.sub)
	col, in := rgb(0xe6e6ea), 40
	cy := y + lh/2
	switch {
	case b.task:
		in = 58
		done := b.done
		if done {
			col = pxGrey
		}
		l.op(cy-19, cy+19, func(img *image.RGBA, dy int) {
			r := image.Rect(x, cy-18+dy, x+36, cy+18+dy)
			if done {
				ui.RoundRect(img, r, 9, obPurple)
				lucideIcon(img, "check", x+18, cy+dy, 28, pxBlack)
				return
			}
			ui.RoundRect(img, r, 9, pxGrey)
			ui.RoundRect(img, r.Inset(3), 7, pxBlack)
		})
		if b.to > b.from { // first: it wins over the line's links
			l.d.hits = append(l.d.hits, mdHit{r: image.Rect(x-24, y-3, x+52, y+lh+3), tick: b.from + 1})
		}
	case b.mark == "•":
		l.op(cy-6, cy+6, func(img *image.RGBA, dy int) { ui.Circle(img, x+12, cy+dy, 6, obPurple) })
	default:
		in = max(ui.TextWidth(f.sub, b.mark)+16, 46)
		l.op(y, y+lh, func(img *image.RGBA, dy int) {
			apText(img, f.sub, x, y+dy+f.sub.Metrics().Ascent.Ceil(), obPurple, b.mark)
		})
	}
	if strings.TrimSpace(b.text) == "" && b.to > b.from { // nothing there yet: tapped, it's written in
		l.d.hits = append(l.d.hits, mdHit{r: image.Rect(x+in-6, y-3, x+w, y+lh+3), edit: b.from + 1})
	}
	return max(l.text(mdSpans(b.text), f.sub, f.subSemi, x+in, w-in, y, col), y+lh)
}

type mdCallout struct {
	col  color.RGBA
	icon string
}

var mdCallouts = map[string]mdCallout{
	"note": {rgb(0x4c9dff), "pencil"}, "info": {rgb(0x4c9dff), "bell-dot"}, "todo": {rgb(0x4c9dff), "circle-check"},
	"abstract": {rgb(0x3fd0d4), "file-text"}, "summary": {rgb(0x3fd0d4), "file-text"}, "tip": {rgb(0x3fd0d4), "flame"}, "hint": {rgb(0x3fd0d4), "flame"}, "important": {rgb(0x3fd0d4), "flame"},
	"success": {rgb(0x44cf6e), "check"}, "check": {rgb(0x44cf6e), "check"}, "done": {rgb(0x44cf6e), "check"},
	"question": {rgb(0xe9973f), "search"}, "help": {rgb(0xe9973f), "search"}, "faq": {rgb(0xe9973f), "search"}, "warning": {rgb(0xe9973f), "triangle-alert"}, "caution": {rgb(0xe9973f), "triangle-alert"}, "attention": {rgb(0xe9973f), "triangle-alert"},
	"failure": {rgb(0xfb464c), "x"}, "fail": {rgb(0xfb464c), "x"}, "missing": {rgb(0xfb464c), "x"}, "danger": {rgb(0xfb464c), "zap"}, "error": {rgb(0xfb464c), "zap"}, "bug": {rgb(0xfb464c), "triangle-alert"},
	"example": {obPurple, "list"}, "quote": {pxGrey, ""}, "cite": {pxGrey, ""},
}

func (l *mdLayout) quote(b *mdBlock, x, w, y int) int {
	f := l.f
	y0 := y
	if b.callout == "" { // a plain quote: a bar beside it
		y = l.blocks(b.kids, x+32, w-32, y)
		l.op(y0, y0, nil)
		l.d.ops[len(l.d.ops)-1] = mdOp{y0, y, true, func(img *image.RGBA, dy int) {
			ui.RoundRect(img, image.Rect(x+4, y0+dy, x+9, y+dy), 2, obPurple)
		}}
		return y
	}
	kind := b.callout
	if b.meta != "" {
		kind += "|" + b.meta
	}
	l.in = append(l.in, kind)
	defer func() { l.in = l.in[:len(l.in)-1] }()
	if strings.HasPrefix(b.callout, "col-") || b.callout == "banner" { // a part of the page, no card
		if b.text != "" {
			face := f.head
			if b.callout == "banner" {
				face = f.title
			}
			y = l.text(mdSpans(b.text), face, face, x, w, y, pxWhite) + 14
		}
		return l.blocks(b.kids, x, w, y)
	}
	if b.callout == "columns" || b.callout == "cards" || b.callout == "soma-grid" || strings.HasPrefix(b.callout, "multi-column") {
		return l.columns(b, x, w, y)
	}
	k, known := mdCallouts[b.callout]
	if l.style != nil {
		if s, ok := l.style(kind); ok {
			if !known || s.icon != "" {
				k = s
			}
			known = true
		}
	}
	if !known {
		k = mdCallout{obPurple, ""}
	}
	title := b.text
	if _, usual := mdCallouts[b.callout]; title == "" && usual {
		title = strings.ToUpper(b.callout[:1]) + b.callout[1:]
	}
	card := l.behind()
	y += 22
	folded := false
	if title != "" || b.folds {
		tx, tw := x+28, w-56
		if k.icon != "" {
			cy := y + pxLH(f.subSemi)/2
			l.op(cy-16, cy+16, func(img *image.RGBA, dy int) { lucideIcon(img, k.icon, x+44, cy+dy, 32, k.col) })
			tx, tw = tx+46, tw-46
		}
		top := y
		if b.folds {
			key := strconv.Itoa(b.from) + ":" + b.text
			folded = l.folded(key, b.fold)
			tw -= 50
			cy := y + pxLH(f.subSemi)/2
			icon := "chevron-down"
			if folded {
				icon = "chevron-right"
			}
			l.op(cy-16, cy+16, func(img *image.RGBA, dy int) { lucideIcon(img, icon, x+w-44, cy+dy, 32, pxGrey) })
			defer func() {
				l.d.hits = append(l.d.hits, mdHit{r: image.Rect(x, y0, x+w, top+pxLH(f.subSemi)+14), fold: key})
			}()
		}
		y = l.text(mdSpans(title), f.subSemi, f.subSemi, tx, tw, y, blend(k.col, pxWhite, 0.25))
	}
	if !folded && len(b.kids) > 0 {
		if y > y0+22 {
			y += 14
		}
		y = l.blocks(b.kids, x+28, w-56, y)
	}
	y += 24
	bg := blend(pxBlack, k.col, 0.11)
	if !known {
		bg = pxCard
	}
	l.grow = func(y int) {
		card(image.Rect(x, y0, x+w, y), func(img *image.RGBA, r image.Rectangle) {
			ui.RoundRect(img, r, 22, bg)
			if known {
				ui.RoundRect(img, image.Rect(r.Min.X, r.Min.Y+20, r.Min.X+5, r.Max.Y-20), 2, k.col)
			}
		})
	}
	l.grow(y)
	return y
}

// columns puts small cards two by two; what's wide on the PC goes under one another here.
func (l *mdLayout) columns(b *mdBlock, x, w, y int) int {
	const gap = 22
	if b.text != "" {
		y = l.text(mdSpans(b.text), l.f.subSemi, l.f.subSemi, x, w, y, pxWhite) + 14
	}
	two := b.callout == "cards" && w > 700
	for _, k := range b.kids { // a long card, or a table, needs the whole width
		if k.kind != mdQuote || len(k.kids) > 4 {
			two = false
		}
		for _, kk := range k.kids {
			if kk.kind == mdTable || kk.kind == mdCode || kk.kind == mdPicture {
				two = false
			}
		}
	}
	if !two {
		return l.blocks(b.kids, x, w, y)
	}
	cw := (w - gap) / 2
	for i := 0; i < len(b.kids); i += 2 {
		if i > 0 {
			y += gap
		}
		end := y
		var grow []func(int)
		for j, k := range b.kids[i:min(i+2, len(b.kids))] {
			kx, kw := x+j*(cw+gap), cw
			if i+1 == len(b.kids) {
				kw = w
			}
			l.grow = nil
			ke := l.block(k, kx, kw, y)
			if l.grow != nil {
				grow = append(grow, l.grow)
			}
			l.spot(k, image.Rect(kx, y, kx+kw, ke))
			end = max(end, ke)
		}
		for _, g := range grow { // side by side, as tall as each other
			g(end)
		}
		y = end
	}
	return y
}

func (l *mdLayout) table(b *mdBlock, x, w, y int) int {
	f := l.f
	cols := 0
	for _, r := range b.rows {
		cols = max(cols, len(r))
	}
	if cols == 0 {
		return y
	}
	const padX, padY = 14, 13
	face, semi := f.foot, f.footSemi
	want, least := make([]int, cols), make([]int, cols)
	fit := func() (sum, low int) {
		for i := range cols {
			want[i], least[i] = 40, 40
		}
		for _, r := range b.rows {
			for i, cell := range r {
				t := mdPlain(cell)
				want[i] = max(want[i], ui.TextWidth(semi, t)+2*padX+4)
				for _, word := range strings.Fields(t) {
					least[i] = max(least[i], min(ui.TextWidth(semi, word)+2*padX+4, 240))
				}
			}
		}
		for i := range cols {
			sum, low = sum+want[i], low+least[i]
		}
		return
	}
	sum, low := fit()
	if low > w {
		face, semi = f.cap2, f.cap2Semi
		sum, low = fit()
	}
	if low > w && b.head && cols > 3 { // too many columns for this width: each row a small list
		return l.records(b, x, w, y)
	}
	ws := make([]int, cols)
	for i := range cols {
		switch {
		case low >= w:
			ws[i] = least[i] * w / low
		case sum <= w:
			ws[i] = want[i] + (w-sum)/cols
		default: // everyone its longest word, the rest shared by need
			ws[i] = least[i] + (w-low)*(want[i]-least[i])/max(sum-low, 1)
		}
	}
	card := l.behind()
	y0 := y
	for ri, r := range b.rows {
		head := ri == 0 && b.head
		yy := y
		if head {
			stripe := l.behind()
			bottom := l.cells(r, ws, x, y, padX, padY, semi, semi, pxWhite)
			stripe(image.Rect(x, y, x+w, bottom), func(img *image.RGBA, r image.Rectangle) { ui.Fill(img, r.Inset(2), pxPill) })
			y = bottom
		} else {
			y = l.cells(r, ws, x, y, padX, padY, face, semi, rgb(0xe0e0e5))
		}
		if ri > 0 {
			l.op(yy, yy+1, func(img *image.RGBA, dy int) { ui.Fill(img, image.Rect(x, yy+dy, x+w, yy+1+dy), pxLine) })
		}
	}
	card(image.Rect(x, y0, x+w, y), func(img *image.RGBA, r image.Rectangle) {
		ui.RoundRect(img, r, 14, pxLine)
		ui.RoundRect(img, r.Inset(2), 12, rgb(0x0e0e10))
	})
	return y
}

func (l *mdLayout) cells(r []string, ws []int, x, y, padX, padY int, face, semi font.Face, col color.RGBA) int {
	end := y + pxLH(face) + 2*padY
	for i, cell := range r {
		if cell != "" {
			end = max(end, l.text(mdSpans(cell), face, semi, x+padX, ws[i]-2*padX, y+padY, col)+padY)
		}
		x += ws[i]
	}
	return end
}

func (l *mdLayout) records(b *mdBlock, x, w, y int) int {
	f := l.f
	names := b.rows[0]
	for i, r := range b.rows[1:] {
		if i > 0 {
			y += 14
		}
		card := l.behind()
		y0 := y
		y += 16
		for k, cell := range r {
			if cell == "" {
				continue
			}
			name := ""
			if k < len(names) {
				name = clip(f.cap, mdPlain(names[k]), w/3-30)
			}
			yy := y
			l.op(y, y+pxLH(f.cap), func(img *image.RGBA, dy int) {
				apText(img, f.cap, x+24, yy+dy+f.cap.Metrics().Ascent.Ceil(), pxGrey, name)
			})
			y = max(l.text(mdSpans(cell), f.foot, f.footSemi, x+w/3, w-w/3-24, y, pxWhite), y+pxLH(f.cap)) + 4
		}
		y += 12
		card(image.Rect(x, y0, x+w, y), func(img *image.RGBA, r image.Rectangle) { ui.RoundRect(img, r, 18, pxCard) })
	}
	return y
}

func (l *mdLayout) code(b *mdBlock, x, w, y int) int {
	f := l.f
	if b.lang == "dataviewjs" && l.live != nil {
		return l.liveBlock(b, x, w, y)
	}
	what := ""
	switch {
	case strings.HasPrefix(b.lang, "dataview") || b.lang == "base" || b.lang == "tasks":
		what = "A live view: it shows in Obsidian on the PC"
	case b.lang == "sheet" || b.lang == "univer" || len(b.text) > 60000:
		what = "A sheet: it opens in Obsidian on the PC"
	case strings.HasPrefix(b.lang, "multi"):
		what = "A layout that shows in Obsidian on the PC"
	}
	if what != "" {
		l.op(y, y+56, func(img *image.RGBA, dy int) {
			ui.RoundRect(img, image.Rect(x, y+dy, x+min(w, ui.TextWidth(f.cap, what)+84), y+56+dy), 28, obCode)
			lucideIcon(img, "monitor", x+34, y+28+dy, 26, pxDim)
			apText(img, f.cap, x+58, y+37+dy, pxDim, clip(f.cap, what, w-80))
		})
		return y + 56
	}
	face := mdMonoFace(23)
	n := max((w-48)/max(ui.TextWidth(face, "0"), 1), 8)
	card := l.behind()
	y0, lh := y, pxLH(face)
	y += 18
	for i, line := range strings.Split(b.text, "\n") {
		if i > 600 {
			break
		}
		r := []rune(strings.ReplaceAll(line, "\t", "    "))
		for {
			k := min(n, len(r))
			s, yy := string(r[:k]), y
			l.op(y, y+lh, func(img *image.RGBA, dy int) {
				apText(img, face, x+24, yy+dy+face.Metrics().Ascent.Ceil(), rgb(0xc9d1d9), s)
			})
			y += lh
			if r = r[k:]; len(r) == 0 {
				break
			}
		}
	}
	y += 18
	card(image.Rect(x, y0, x+w, y), func(img *image.RGBA, r image.Rectangle) { ui.RoundRect(img, r, 16, obCode) })
	return y
}

func (l *mdLayout) picture(b *mdBlock, x, w, y int) int {
	f := l.f
	if !mdIsPicture(b.pic) || strings.Contains(b.pic, "://") { // a note, a PDF, a picture on the web
		sp := mdSpan{text: b.pic, style: mdLink, note: b.pic}
		if strings.Contains(b.pic, "://") {
			sp.note, sp.web = "", b.pic
		}
		card := l.behind()
		y0 := y
		l.op(y+16, y+16+pxLH(f.sub), func(img *image.RGBA, dy int) {
			lucideIcon(img, "file-text", x+42, y0+16+pxLH(f.sub)/2+dy, 30, pxGrey)
		})
		y = l.text([]mdSpan{sp}, f.sub, f.subSemi, x+76, w-100, y+16, pxWhite) + 16
		card(image.Rect(x, y0, x+w, y), func(img *image.RGBA, r image.Rectangle) { ui.RoundRect(img, r, 18, pxCard) })
		return y
	}
	pw := w
	if b.width > 0 {
		pw = min(b.width*2, w)
	}
	pic, ok := l.pic(b.pic, pw)
	if pic != nil {
		r := pic.Rect
		l.op(y, y+r.Dy(), func(img *image.RGBA, dy int) {
			mdCopy(img, pic, image.Pt(x, y+dy))
			pxCut(img, image.Rect(x, y+dy, x+r.Dx(), y+dy+r.Dy()), 16, pxBlack)
		})
		return y + r.Dy()
	}
	say := "Not in the vault: " + b.pic
	if ok {
		say = b.pic[strings.LastIndex(b.pic, "/")+1:]
	}
	h := 260
	l.op(y, y+h, func(img *image.RGBA, dy int) {
		ui.RoundRect(img, image.Rect(x, y+dy, x+pw, y+h+dy), 18, pxHold)
		lucideIcon(img, "image", x+pw/2, y+100+dy, 56, pxDim)
		apTextCenter(img, f.cap, x+pw/2, y+176+dy, pxDim, clip(f.cap, say, pw-40))
	})
	return y + h
}

// mdCopy puts src on img at p, cut to img.
func mdCopy(img, src *image.RGBA, p image.Point) {
	r := src.Rect.Add(p.Sub(src.Rect.Min)).Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		o := src.PixOffset(src.Rect.Min.X+r.Min.X-p.X, src.Rect.Min.Y+y-p.Y)
		copy(img.Pix[img.PixOffset(r.Min.X, y):][:4*r.Dx()], src.Pix[o:])
	}
}

// text sets spans in lines w wide from the top y, and gives the y under them.
func (l *mdLayout) text(spans []mdSpan, reg, bold font.Face, x, w, y int, col color.RGBA) int {
	type run struct {
		s    string
		x, w int
		sp   *mdSpan
		face font.Face
	}
	w = max(w, 60)
	lh, asc := pxLH(reg), reg.Metrics().Ascent.Ceil()
	mono := mdMonoFace(float64(reg.Metrics().Ascent.Ceil()) * 0.88 / textScale)
	var all strings.Builder
	for _, s := range spans {
		all.WriteString(s.text)
	}
	rtl := isRTL(all.String())
	var line []run
	used := 0
	flush := func() {
		if len(line) > 0 {
			runs, yy := line, y
			if rtl {
				for i := range runs {
					runs[i].x = w - runs[i].x - runs[i].w
				}
			}
			for _, r := range runs {
				if r.sp.note != "" || r.sp.web != "" {
					l.d.hits = append(l.d.hits, mdHit{r: image.Rect(x+r.x-6, y-4, x+r.x+r.w+6, y+lh+4), note: r.sp.note, web: r.sp.web})
				}
			}
			l.op(y, y+lh, func(img *image.RGBA, dy int) {
				for _, r := range runs {
					c, at := col, yy+dy
					st := r.sp.style
					switch {
					case st&mdLink != 0:
						if c = obPurple; r.sp.note != "" && !l.there(r.sp.note) {
							c = blend(pxBlack, obPurple, 0.55)
						}
					case st&mdTagged != 0:
						c = obPurple
					case st&mdMono != 0:
						c = rgb(0xe0a3b5)
					case st&mdItalic != 0: // (no slanted face here)
						c = blend(c, obPurple, 0.35)
					}
					if st&mdMarked != 0 {
						ui.Fill(img, image.Rect(x+r.x-3, at+2, x+r.x+r.w+3, at+lh-4), obMark)
					}
					if st&mdMono != 0 {
						ui.RoundRect(img, image.Rect(x+r.x-4, at+3, x+r.x+r.w+4, at+lh-3), 7, rgb(0x232326))
					}
					apText(img, r.face, x+r.x, at+asc, c, r.s)
					if st&mdStruck != 0 {
						ui.Fill(img, image.Rect(x+r.x, at+lh/2+1, x+r.x+r.w, at+lh/2+3), c)
					}
				}
			})
		}
		line, used = nil, 0
		y += lh
	}
	for i := range spans {
		sp := &spans[i]
		face := reg
		if sp.style&mdBold != 0 {
			face = bold
		}
		if sp.style&mdMono != 0 {
			face = mono
		}
		space := ui.TextWidth(face, " ")
		for n, part := range strings.Split(sp.text, "\n") {
			if n > 0 {
				flush()
			}
			for part != "" {
				gap := len(part) - len(strings.TrimLeftFunc(part, unicode.IsSpace))
				part = part[gap:]
				if part == "" {
					if used > 0 {
						used += space
					}
					break
				}
				k := strings.IndexFunc(part, unicode.IsSpace)
				if k < 0 {
					k = len(part)
				}
				word := part[:k]
				part = part[k:]
				for word != "" {
					ww := ui.TextWidth(face, visual(word))
					sx := used
					if gap > 0 && used > 0 {
						sx += space
					}
					if sx+ww <= w {
						last := len(line) - 1
						if !rtl && gap > 0 && last >= 0 && line[last].sp == sp && used == line[last].x+line[last].w && !hasArabic(line[last].s+word) {
							line[last].s += " " + word
							line[last].w = sx + ww - line[last].x
						} else {
							line = append(line, run{word, sx, ww, sp, face})
						}
						used = sx + ww
						break
					}
					if len(line) > 0 && ww <= w || used > w*2/3 {
						flush()
						gap = 0
						continue
					}
					cut := 0 // longer than a line (a web address): as much as fits
					for j := range word {
						if j > 0 && sx+ui.TextWidth(face, word[:j]) > w {
							break
						}
						cut = j
					}
					if cut == 0 {
						if len(line) > 0 {
							flush()
							gap = 0
							continue
						}
						_, cut = utf8.DecodeRuneInString(word)
					}
					line = append(line, run{word[:cut], sx, ui.TextWidth(face, word[:cut]), sp, face})
					word = word[cut:]
					flush()
					gap = 0
				}
			}
		}
	}
	if len(line) > 0 {
		flush()
	}
	return y
}

func hasArabic(s string) bool { return strings.IndexFunc(s, isArabic) >= 0 }

// --- the vault's pictures ----------------------------------------------------------------------------

// vaultPicCache is the pictures shown, scaled by the PC, kept on the tablet too.
type vaultPicCache struct {
	mu     sync.Mutex
	imgs   map[string]*image.RGBA
	bytes  int
	busy   map[string]bool
	failed map[string]time.Time
}

const vaultPicBytes = 40 << 20

var vaultPics = newVaultPics()

func newVaultPics() *vaultPicCache {
	return &vaultPicCache{imgs: map[string]*image.RGBA{}, busy: map[string]bool{}, failed: map[string]time.Time{}}
}

// get gives the picture at path, w wide at most, or nil while it comes; then come is called.
func (pc *vaultPicCache) get(v *vaultStore, path string, w int, come func()) *image.RGBA {
	v.mu.Lock()
	id, stamp := v.st.Cur, int64(0)
	for _, f := range v.files {
		if f.Path == path {
			stamp = f.Mtime
		}
	}
	v.mu.Unlock()
	key := id + "|" + path + "|" + strconv.Itoa(w) + "|" + strconv.FormatInt(stamp, 10)
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if img := pc.imgs[key]; img != nil {
		return img
	}
	if pc.busy[key] || time.Since(pc.failed[key]) < 20*time.Second {
		return nil
	}
	pc.busy[key] = true
	go func() {
		img := vaultPicture(v, id, path, w, key)
		pc.mu.Lock()
		delete(pc.busy, key)
		if img == nil {
			pc.failed[key] = time.Now()
		} else {
			if pc.bytes += len(img.Pix); pc.bytes > vaultPicBytes {
				clear(pc.imgs)
				pc.bytes = len(img.Pix)
			}
			pc.imgs[key] = img
		}
		pc.mu.Unlock()
		if img != nil {
			come()
		}
	}()
	return nil
}

func vaultPicture(v *vaultStore, id, path string, w int, key string) *image.RGBA {
	file := filepath.Join(vaultDir, "pics", hash(key))
	b, err := os.ReadFile(file)
	fresh := false
	if err != nil || len(b) == 0 {
		code, got, err := v.wire.ask(1, "GET", "/pic?v="+id+"&w="+strconv.Itoa(w)+"&p="+url.QueryEscape(path), nil, 60*time.Second)
		if err != nil || code != 200 {
			return nil
		}
		b, fresh = got, true
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width*cfg.Height > 40e6 {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	if fresh {
		os.MkdirAll(filepath.Dir(file), 0o700)
		writeFileAtomic(file, b, 0o600)
	}
	sb := src.Bounds()
	dw := min(sb.Dx(), w)
	dh := max(sb.Dy()*dw/sb.Dx(), 1)
	if dh > 2400 { // a very long one: whole on the screen
		dw, dh = max(dw*2400/dh, 1), 2400
	}
	return mdScale(src, dw, dh)
}

func mdScale(src image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	ui.Fill(dst, dst.Rect, pxBlack)
	xdraw.ApproxBiLinear.Scale(dst, dst.Rect, src, src.Bounds(), xdraw.Over, nil)
	return dst
}
