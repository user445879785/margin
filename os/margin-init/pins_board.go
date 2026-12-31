package main

import (
	"context"
	"fmt"
	"image"
	"path/filepath"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"

	"margin-init/ui"
)

// A list's collage on the screen: the picture, two taps to change two pictures' places, and what
// it's made with. It's drawn in the background from small copies of its pictures, which are
// dropped when the page is left.

// cgUI is a collage page's own state (and a list page's first pin shown).
type cgUI struct {
	first   int
	sel     string // the picture chosen, "" for none
	pics    *cgPics
	shown   *image.RGBA // the collage as last drawn
	drawing bool
	again   bool // it changed while it was being drawn
	missing int  // pictures that couldn't be had
	saving  bool
	cancel  context.CancelFunc
}

func (u *cgUI) from() int { return u.first }

func (u *cgUI) leave() {
	if u.cancel != nil {
		u.cancel()
	}
	u.pics, u.shown = nil, nil
}

type cgPics struct {
	sync.Mutex
	m   map[string]image.Image
	ctx context.Context
}

const cgPicSide = 460

// load has the pictures ready, a few at a time, and gives how many are missing.
func (s *cgPics) load(keys []string) (missing int) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 2) // the tablet has two cores, and the finger wants one
	var mu sync.Mutex
	for _, k := range keys {
		s.Lock()
		have := s.m[k] != nil
		s.Unlock()
		if have {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			m, err := pinDecode(s.ctx, k)
			if err != nil {
				mu.Lock()
				missing++
				mu.Unlock()
				return
			}
			m = pinSmall(m, cgPicSide)
			s.Lock()
			s.m[k] = m
			s.Unlock()
		}()
	}
	wg.Wait()
	return missing
}

func (s *cgPics) get(k string) image.Image {
	s.Lock()
	defer s.Unlock()
	return s.m[k]
}

// pinTopList is the list whose page is on top.
func (c *console) pinTopList() *pinList {
	if n := c.pinTop(); n != nil {
		return c.pinShelfNow().list(n.list)
	}
	return nil
}

func (c *console) collageOpen(l *pinList) {
	if l.Collage == nil {
		l.Collage = newPinCollage(l)
		l.Collage.arrange(l)
		c.pinSave()
	}
	l.Collage.fit(l)
	c.pinPush(&pinNav{kind: "collage", list: l.ID})
}

// collageChanged keeps a change and has the collage drawn again. Caller holds drawMu.
func (c *console) collageChanged(l *pinList, arrange bool) {
	if arrange {
		l.Collage.arrange(l)
	}
	c.pinSave()
	for _, n := range c.pins.nav {
		if n.kind == "collage" && n.list == l.ID {
			c.collageDraw(n, l)
		}
	}
}

// collageDraw draws the collage in the background, the latest of it. Caller holds drawMu.
func (c *console) collageDraw(n *pinNav, l *pinList) {
	if n.drawing {
		n.again = true
		return
	}
	if n.pics == nil {
		ctx, cancel := context.WithCancel(context.Background())
		n.pics, n.cancel = &cgPics{m: map[string]image.Image{}, ctx: ctx}, cancel
	}
	n.drawing, n.again = true, false
	pics, cg := n.pics, l.Collage.clone()
	k := c.collageScale(cg)
	go func() {
		missing := pics.load(cg.Pins)
		img := cg.draw(k, false, pics.get)
		drawMu.Lock()
		defer drawMu.Unlock()
		n.drawing = false
		if pics.ctx.Err() != nil {
			c.pinRedraw() // left and come back to meanwhile: the page has it drawn anew
			return
		}
		n.missing = missing
		if n.again {
			c.collageDraw(n, l)
			return
		}
		n.shown = img
		c.pinRedraw()
	}()
}

const cgStage = 1010 // the most rows the collage takes on its page

func (c *console) collageScale(cg *pinCollage) float64 {
	w, h := cg.size()
	return min(float64(c.s.W-2*pageGutter)/float64(w), float64(cgStage)/float64(h))
}

func (c *console) collagePage(n *pinNav, l *pinList) *page {
	cg := l.Collage
	if cg == nil {
		return c.pinListsPage()
	}
	if n.shown == nil && !n.drawing {
		c.collageDraw(n, l)
	}
	p := c.pinPx(2400)
	p.nav(l.Name)
	w, h := cg.size()
	k := c.collageScale(cg)
	px := func(v int) int { return int(float64(v)*k + 0.5) }
	stage := image.Rect(0, 0, px(w), px(h)).Add(image.Pt((p.w-px(w))/2, p.y+(cgStage-px(h))/2))
	fresh := n.shown != nil && n.shown.Rect.Size() == stage.Size()
	switch {
	case len(cg.Pins) == 0:
		ui.RoundRect(p.img, stage, 20, pxCard)
		apTextCenter(p.img, p.f.sub, p.w/2, (stage.Min.Y+stage.Max.Y)/2, pxGrey, "No pictures chosen")
	case fresh:
		pxPut(p.img, stage, 20, n.shown, pxBlack)
	default:
		ui.RoundRect(p.img, stage, 20, pxCard)
		pxSpinner(p.img, p.w/2, (stage.Min.Y+stage.Max.Y)/2, 30, pxWhite)
	}
	sel := -1
	for i, key := range cg.Pins {
		if key == n.sel && i < len(cg.Slots) {
			sel = i
		}
	}
	if sel < 0 {
		n.sel = ""
	} else if fresh {
		s := cg.Slots[sel]
		r := image.Rect(px(s.X), px(s.Y), px(s.X+s.W), px(s.Y+s.H)).Add(stage.Min)
		pxRim(p.img, r.Inset(-3), 10, 9, pinRed, 1)
	}
	p.buttons = append(p.buttons, button{"pin:stage", stage})
	p.acts["pin:stage"] = func() {
		at := c.tapAt.Sub(stage.Min)
		c.collageTap(n, l, cg.hit(int(float64(at.X)/k), int(float64(at.Y)/k)))
	}
	p.y += cgStage + 22

	if n.sel != "" { // what can be done with the picture chosen
		key := n.sel
		p.y = pxLinesCenter(p.img, p.f.sub, "Tap another picture to swap places", p.w/2, p.y, p.w-120, 1, pxGrey) + 16
		size := func(k float64) func(image.Rectangle) {
			return func(image.Rectangle) {
				v := cg.Weights[key]
				if v == 0 {
					v = 1
				}
				if v = v * k; v < 0.3 || v > 5 {
					c.toastMsg("That's as far as it goes")
					return
				}
				if cg.Weights == nil {
					cg.Weights = map[string]float64{}
				}
				cg.Weights[key] = v
				c.collageChanged(l, true)
			}
		}
		items := []pxPillItem{{id: "pin:bigger", label: "Bigger", fn: size(1.5)}, {id: "pin:smaller", label: "Smaller", fn: size(1 / 1.5)}}
		if cg.Style == "grid" {
			items = nil // every cell is the same size
		}
		if cg.Style == "scrapbook" {
			items = append(items, pxPillItem{id: "pin:tofront", label: "To the Front", fn: func(image.Rectangle) {
				i, last := sel, len(cg.Pins)-1
				pk, ps := cg.Pins[i], cg.Slots[i]
				copy(cg.Pins[i:], cg.Pins[i+1:])
				copy(cg.Slots[i:], cg.Slots[i+1:])
				cg.Pins[last], cg.Slots[last] = pk, ps
				c.collageChanged(l, false)
			}})
		}
		items = append(items, pxPillItem{id: "pin:takeoff", label: "Take Off", fn: func(image.Rectangle) {
			cg.Pins = append(cg.Pins[:sel:sel], cg.Pins[sel+1:]...)
			n.sel = ""
			c.collageChanged(l, true)
		}}, pxPillItem{id: "pin:unsel", label: "Done", on: true, fn: func(image.Rectangle) { n.sel = "" }})
		p.pills("pin:selrow", items)
		p.y += 40
	} else {
		c.collageControls(p, n, l)
	}
	if n.missing > 0 {
		p.note(fmt.Sprintf("%s couldn't be fetched. Is Wi-Fi on?", pinCount(n.missing, "picture")))
		p.button("Try Again", p.w/2, pxPill, pxWhite, func() { c.collageDraw(n, l) })
	}
	return p.done()
}

// collageTap chooses the picture at place i, or swaps it with the one chosen.
func (c *console) collageTap(n *pinNav, l *pinList, i int) {
	cg := l.Collage
	if i < 0 || i >= len(cg.Pins) {
		n.sel = ""
		return
	}
	if n.sel == "" || n.sel == cg.Pins[i] {
		if n.sel == cg.Pins[i] {
			n.sel = ""
		} else {
			n.sel = cg.Pins[i]
		}
		return
	}
	for j, key := range cg.Pins {
		if key == n.sel {
			cg.Pins[i], cg.Pins[j] = cg.Pins[j], cg.Pins[i]
			break
		}
	}
	n.sel = ""
	c.collageChanged(l, cg.Style == "scrapbook") // prints keep their own shape; the others are cut to the place
}

func (c *console) collageControls(p *pxPage, n *pinNav, l *pinList) {
	cg := l.Collage
	// Save, and what else is done with the whole.
	save := "Save Picture"
	if n.saving {
		save = "Saving…"
	}
	bw := (p.w - 2*pageGutter - 2*20) / 3
	for i, b := range []struct {
		id, label string
		bg        bool
		fn        func()
	}{{"pin:export", save, true, func() { c.collageSave(n, l, false) }},
		{"pin:lock", "On Lock Screen", false, func() { c.collageSave(n, l, true) }},
		{"pin:look", "Full Screen", false, func() { c.pinPush(&pinNav{kind: "look", list: l.ID}) }}} {
		r := image.Rect(pageGutter+i*(bw+20), p.y, pageGutter+i*(bw+20)+bw, p.y+84)
		bg := pxPill
		if b.bg {
			bg = pinRed
		}
		ui.RoundRect(p.img, r, 42, bg)
		apTextCenter(p.img, p.f.subSemi, (r.Min.X+r.Max.X)/2, p.y+42, pxWhite, b.label)
		p.actID(b.id, r, b.fn)
	}
	p.y += 108

	var items []pxPillItem
	for _, s := range [][2]string{{"mosaic", "Mosaic"}, {"grid", "Grid"}, {"scrapbook", "Scrapbook"}} {
		items = append(items, pxPillItem{id: "pin:style:" + s[0], label: s[1], on: cg.Style == s[0], fn: func(image.Rectangle) {
			cg.Style = s[0]
			c.collageChanged(l, true)
		}})
	}
	items = append(items, pxPillItem{id: "pin:shuffle", label: "Shuffle", icon: "repeat", fn: func(image.Rectangle) {
		cg.shuffle(l)
		c.collageChanged(l, false)
	}}, pxPillItem{id: "pin:choose", label: "Pictures", icon: "image", fn: func(image.Rectangle) {
		c.pinPush(&pinNav{kind: "choose", list: l.ID})
	}})
	p.pills("pin:styles", items)
	p.y += 20

	items = nil
	for _, s := range collageShapes {
		items = append(items, pxPillItem{id: "pin:shape:" + s.id, label: s.label, on: cg.Shape == s.id, fn: func(image.Rectangle) {
			cg.Shape = s.id
			n.shown = nil
			c.collageChanged(l, true)
		}})
	}
	if cg.Style != "scrapbook" {
		items = append(items, pxPillItem{id: "pin:gap", label: "Spacing", fn: func(image.Rectangle) {
			next := map[int]int{0: 14, 14: 32}[cg.Gap]
			cg.Gap = next
			c.collageChanged(l, true)
		}}, pxPillItem{id: "pin:round", label: "Round Corners", on: cg.Round, fn: func(image.Rectangle) {
			cg.Round = !cg.Round
			c.collageChanged(l, false)
		}})
	}
	p.pills("pin:shapes", items)
	p.y += 24

	for i, b := range pinBacks {
		cx, cy := pageGutter+38+i*96, p.y+38
		if i == cg.Back {
			ui.Circle(p.img, cx, cy, 38, pinRed)
			ui.Circle(p.img, cx, cy, 33, pxBlack)
		}
		ui.Circle(p.img, cx, cy, 29, pxDim)
		ui.Circle(p.img, cx, cy, 27, b.col)
		p.actID(fmt.Sprintf("pin:back:%d", i), image.Rect(cx-48, cy-48, cx+48, cy+48), func() {
			cg.Back = i
			c.collageChanged(l, false)
		})
	}
	x := pageGutter + len(pinBacks)*96 + 16
	p.pinField("title", "Add a title", cg.Title, image.Rect(x, p.y, p.w-pageGutter, p.y+78), false)
	p.y += 100
}

// collageSave writes the picture, and puts it on the lock screen when asked.
func (c *console) collageSave(n *pinNav, l *pinList, lock bool) {
	if n.saving || len(l.Collage.Pins) == 0 {
		return
	}
	n.saving = true
	cg, name := l.Collage.clone(), l.Name
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		path, err := saveCollage(ctx, cg, name)
		drawMu.Lock()
		defer drawMu.Unlock()
		n.saving = false
		switch {
		case err != nil:
			c.toastMsg("Not saved: " + err.Error())
		case lock:
			c.cfg.Wallpaper = "file:" + path
			c.cfg.save()
			covers.get(wallURL(c.cfg.Wallpaper, c.s.W, c.s.H), c.s.W, c.s.H-c.barH) // made ready now
			c.toastMsg("On the lock screen, and saved in Pictures")
		default:
			c.toastMsg("Saved in Pictures > Margin Collages: " + filepath.Base(path))
		}
		c.pinRedraw()
	}()
}

// collageChoosePage ticks the pictures that are in the collage.
func (c *console) collageChoosePage(l *pinList) *page {
	cg := l.Collage
	p := c.pinPx(1200)
	p.nav(fmt.Sprintf("%d of %d Pictures", len(cg.Pins), len(l.Pins)))
	if len(l.Pins) > collageMost {
		p.note(fmt.Sprintf("Up to %d fit in one collage.", collageMost))
		p.y += 8
	}
	at := func(key string) int {
		for i, k := range cg.Pins {
			if k == key {
				return i
			}
		}
		return -1
	}
	n := c.pinTop()
	if n.first >= len(l.Pins) {
		n.first = 0
	}
	if n.first > 0 {
		p.button("Back to the Start", p.w/2, pxPill, pxWhite, func() { n.first = 0; c.setScroll(modePins, 0) })
	}
	shown := l.Pins[n.first:]
	got := p.pinWall(shown, func(pn pin) {
		if i := at(pn.key()); i >= 0 {
			cg.Pins = append(cg.Pins[:i:i], cg.Pins[i+1:]...)
		} else if len(cg.Pins) >= collageMost {
			c.toastMsg(fmt.Sprintf("Up to %d pictures: take one off first", collageMost))
			return
		} else {
			cg.Pins = append(cg.Pins, pn.key())
		}
		c.collageChanged(l, true)
	}, nil, func(pn pin) int { return at(pn.key()) })
	if got < len(shown) {
		p.button("Show More", p.w/2, pxPill, pxWhite, func() { n.first += got; c.setScroll(modePins, 0) })
	}
	return p.done()
}

// collageLookPage is the collage alone on the screen; a tap goes back.
func (c *console) collageLookPage(n *pinNav, l *pinList) *page {
	p := c.pxWhole(0)
	vh := c.viewH()
	w, h := l.Collage.size()
	k := min(float64(p.w)/float64(w), float64(vh)/float64(h))
	if n.shown == nil && !n.drawing {
		n.drawing = true
		if n.pics == nil {
			ctx, cancel := context.WithCancel(context.Background())
			n.pics, n.cancel = &cgPics{ctx: ctx}, cancel
		}
		pics, cg := n.pics, l.Collage.clone()
		go func() {
			img := cg.draw(k, false, func(key string) image.Image {
				m, err := pinDecode(pics.ctx, key)
				if err != nil {
					return nil
				}
				return m
			})
			drawMu.Lock()
			defer drawMu.Unlock()
			n.drawing = false
			if pics.ctx.Err() == nil {
				n.shown = img
			}
			c.pinRedraw()
		}()
	}
	if m := n.shown; m != nil {
		at := image.Pt((p.w-m.Rect.Dx())/2, (vh-m.Rect.Dy())/2)
		ui.Fill(p.img, p.img.Rect, l.Collage.back())
		xdraw.Draw(p.img, m.Rect.Add(at), m, image.Point{}, xdraw.Src)
	} else {
		pxSpinner(p.img, p.w/2, vh/2, 30, pxWhite)
	}
	p.actID("pb:back", p.img.Rect, nil)
	p.y = 0
	p.img = p.img.SubImage(image.Rect(0, 0, p.w, vh)).(*image.RGBA)
	return p.page
}
