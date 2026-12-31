package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"margin-init/ui"
)

// The Pinterest tab, beside the web in Browser: Explore (topics and a search), the lists kept on
// the tablet, and a member's own public boards. Pages are laid out with Playbox's pieces
// (pbx_ui.go); a list's collage is in pins_board.go.

type pinsUI struct {
	view    string // explore, lists, mine
	typing  bool
	field   string // search, member, listname, title
	editing string
	query   string
	feed    *pinFeed // Explore's
	feedFor string
	nav     []*pinNav
	rootY   map[string]int
	shelf   *pinShelf

	mine      []pinBoard
	mineFor   string
	mineBusy  bool
	mineErr   string
	member    string // typed, not found yet
	ticking   bool
	queued    bool
	searchGen int
}

// pinNav is a page opened over a tab's own.
type pinNav struct {
	kind  string // pin, board, list, save, name, collage, choose, look
	y     int
	pin   pin
	board pinBoard
	feed  *pinFeed
	list  string // its list's id
	name  string // being typed
	busy  bool
	cgUI
}

var pinRed = rgb(0xe60023)

var pinTopics = []string{"Vision board", "Home decor", "Travel", "Food", "Outfits", "Architecture", "Quotes", "Nature", "Art", "Fitness", "Cars", "Wallpapers", "Garden", "DIY"}

func (c *console) pinShelfNow() *pinShelf {
	if c.pins.shelf == nil {
		s := loadPinShelf()
		c.pins.shelf = s
		if backgroundRedraws {
			keep := s.kept()
			go func() {
				time.Sleep(20 * time.Second) // not while the tablet is starting the page
				if n := pinPrune(pinPicsDir(), keep, pinPicsMax); n > 0 {
					log.Printf("pins: %d old pictures cleared", n)
				}
			}()
		}
	}
	return c.pins.shelf
}

func (c *console) pinSave() {
	if err := c.pinShelfNow().save(); err != nil {
		c.toastMsg("Couldn't save: " + shortErr(err))
	}
}

// --- moving about --------------------------------------------------------------------------------------

func (c *console) pinTop() *pinNav {
	if n := len(c.pins.nav); n > 0 {
		return c.pins.nav[n-1]
	}
	return nil
}

func (c *console) pinPut(n *pinNav) {
	u := &c.pins
	if t := c.pinTop(); t != nil {
		t.y = c.scrollY()
	} else {
		if u.rootY == nil {
			u.rootY = map[string]int{}
		}
		u.rootY[u.view] = c.scrollY()
	}
	c.pbMenuDrop()
	u.nav = append(u.nav, n)
	c.setScroll(modePins, 0)
}

func (c *console) pinPush(n *pinNav) {
	c.transition("push", image.Rectangle{}, func() {
		c.pinPut(n)
		c.showPage()
	})
}

// pinDrop takes the top page off, without showing the one under it.
func (c *console) pinDrop() {
	u := &c.pins
	c.pbMenuDrop()
	if t := c.pinTop(); t != nil {
		if t.feed != nil {
			t.feed.stop()
		}
		t.leave()
		u.nav = u.nav[:len(u.nav)-1]
	}
	if t := c.pinTop(); t != nil {
		c.setScroll(modePins, t.y)
	} else {
		c.setScroll(modePins, u.rootY[u.view])
	}
}

func (c *console) pinPop() {
	if c.pinTop() == nil {
		c.showPage()
		return
	}
	c.transition("pop", image.Rectangle{}, func() {
		c.pinDrop()
		c.showPage()
	})
}

// pinRoot goes to a tab's own page.
func (c *console) pinRoot(view string) {
	u := &c.pins
	for len(u.nav) > 0 {
		c.pinDrop()
	}
	if u.rootY == nil {
		u.rootY = map[string]int{}
	}
	if u.view != view {
		u.rootY[u.view] = c.scrollY()
	}
	u.view = view
	c.setScroll(modePins, u.rootY[view])
}

// pinRedraw shows the page again when an answer came in, once the page rests. Caller holds drawMu.
func (c *console) pinRedraw() {
	u := &c.pins
	if c.sc.drag || c.sc.gpuOn || c.sc.cpuOn {
		if !u.queued {
			u.queued = true
			time.AfterFunc(300*time.Millisecond, func() {
				drawMu.Lock()
				defer drawMu.Unlock()
				u.queued = false
				c.pinRedraw()
			})
		}
		return
	}
	if c.mode != modePins || !c.screenOn || c.locked || c.alarm != "" || c.pinMode != "" || u.typing && u.field != "search" {
		return
	}
	c.showPage()
}

// pinMore asks for a feed's next pins. Caller holds drawMu.
func (c *console) pinMore(f *pinFeed) {
	if f == nil || f.loading || f.ended || f.next == nil {
		return
	}
	f.loading, f.err = true, ""
	go func() {
		got, ended, err := f.next(f.ctx)
		drawMu.Lock()
		defer drawMu.Unlock()
		f.loading = false
		if f.ctx.Err() != nil {
			return
		}
		if f.found != nil {
			f.boards = f.found()
		}
		if err != nil {
			f.err = pinTrouble(err)
		} else {
			f.ended = ended
			seen := map[string]bool{}
			for _, p := range f.pins {
				seen[p.key()] = true
			}
			for _, p := range got {
				if !seen[p.key()] {
					seen[p.key()] = true
					f.pins = append(f.pins, p)
				}
			}
		}
		c.pinRedraw()
	}()
}

func pinTrouble(err error) string {
	switch {
	case errors.Is(err, errPinNone):
		return "Pinterest has no such page, or it's private."
	case answered(err):
		return "Pinterest didn't answer properly (" + shortErr(err) + ")."
	}
	return "Can't reach Pinterest: " + shortErr(err) + ". Is Wi-Fi on?"
}

// pinTicker asks for more as the page nears its end.
func (c *console) pinTicker() {
	for {
		time.Sleep(250 * time.Millisecond)
		drawMu.Lock()
		if p := c.page; c.mode == modePins && c.screenOn && !c.locked && p != nil && p.nearEnd != nil && c.pb.menu == nil &&
			p.img.Rect.Dy()-c.scrollY()-c.viewH() < 1800 {
			p.nearEnd()
		}
		drawMu.Unlock()
	}
}

// --- taps and typing -------------------------------------------------------------------------------------

func (c *console) pinsTap(id string) bool {
	if c.mode != modePins {
		return false
	}
	u := &c.pins
	if u.typing && id != "pin:type:"+u.field {
		c.pinTypedDone(false) // a tap elsewhere: what was typed stays
	}
	if f, ok := strings.CutPrefix(id, "pin:type:"); ok {
		if !u.typing || u.field != f {
			u.typing, u.field, u.editing, c.fieldBack = true, f, c.pinFieldValue(f), 0
		}
		c.skb.visible = true
		c.showPage()
		return true
	}
	if id == "pb:back" {
		c.pinPop()
		return true
	}
	if fn := c.page.acts[id]; fn != nil {
		c.pinRun(fn)
		return true
	}
	return strings.HasPrefix(id, "px:")
}

// pinRun does what a button does, then shows the page again unless that did.
func (c *console) pinRun(fn func()) {
	gen, menu := c.pageGen, c.pb.menu
	fn()
	if c.mode == modePins && c.pageGen == gen && c.pb.menu == menu {
		c.showPage()
	}
}

func (c *console) pinHold(id string, x, y int) bool {
	fn := c.page.holds[id]
	if fn == nil || c.pins.typing {
		return false
	}
	c.liftAt(x, y)
	vibrate(20)
	py := c.pageYAt(x, y)
	c.pb.holdAt = image.Rect(x-20, py-20, x+20, py+20)
	fn()
	return true
}

func (c *console) pinFieldValue(f string) string {
	t := c.pinTop()
	switch f {
	case "search":
		return c.pins.query
	case "member":
		return c.pins.member
	case "listname":
		if t != nil {
			return t.name
		}
	case "title":
		if l := c.pinTopList(); l != nil && l.Collage != nil {
			return l.Collage.Title
		}
	}
	return ""
}

// pinKey takes the keyboard while typing. Caller holds drawMu.
func (c *console) pinKey(b []byte) {
	u := &c.pins
	if len(b) == 0 || !u.typing {
		return
	}
	limit := 80
	if u.field == "search" {
		limit = 200
	}
	var done bool
	if u.editing, done = editLine(u.editing, &c.fieldBack, b, limit); done {
		c.pinTypedDone(true)
		if c.mode == modePins {
			c.showPage()
		}
		return
	}
	c.fieldTyped()
	if u.field != "search" {
		return
	}
	u.searchGen++
	gen := u.searchGen
	time.AfterFunc(600*time.Millisecond, func() { // results come in under the keyboard
		drawMu.Lock()
		defer drawMu.Unlock()
		if q := strings.TrimSpace(u.editing); gen == u.searchGen && u.typing && u.field == "search" && len([]rune(q)) >= 3 && q != u.query {
			c.pinSearch(q)
			c.pinRedraw()
		}
	})
}

// pinDone ends typing; enter: with the return key.
func (c *console) pinTypedDone(enter bool) {
	u := &c.pins
	text := strings.TrimSpace(u.editing)
	field := u.field
	u.typing, u.editing = false, ""
	u.searchGen++
	c.skb.visible = false
	switch field {
	case "search":
		if text != u.query {
			c.pinSearch(text)
		}
	case "member":
		u.member = text
		if enter {
			c.pinConnect()
		}
	case "listname":
		if t := c.pinTop(); t != nil && t.kind == "name" {
			t.name = text
			if enter && text != "" {
				c.pinNamed(t)
			}
		}
	case "title":
		if l := c.pinTopList(); l != nil && l.Collage != nil && l.Collage.Title != text {
			l.Collage.Title = text
			c.collageChanged(l, true)
		}
	}
}

func (c *console) pinSearch(q string) {
	c.pins.query = strings.TrimSpace(q)
	c.setScroll(modePins, 0)
	c.sc.x["pin:boards"] = 0
}

// --- the pages ---------------------------------------------------------------------------------------------

func (c *console) pinsPage() *page {
	u := &c.pins
	if u.view == "" {
		u.view = "explore"
	}
	c.rowOffset("")
	c.pinShelfNow()
	pinCovers.mu.Lock()
	pinCovers.loaded = func(url string) {
		drawMu.Lock()
		c.coverLoaded(url)
		drawMu.Unlock()
	}
	pinCovers.mu.Unlock()
	if backgroundRedraws && !u.ticking {
		u.ticking = true
		go c.pinTicker()
	}
	p := c.pinPage()
	if c.pb.menu != nil {
		p = c.pbMenuOver(p)
	}
	return p
}

func (c *console) pinPage() *page {
	if n := c.pinTop(); n != nil {
		l := c.pinShelfNow().list(n.list)
		switch {
		case n.kind == "pin":
			return c.pinPinPage(n)
		case n.kind == "board":
			return c.pinBoardPage(n)
		case n.kind == "save":
			return c.pinSavePage(n)
		case n.kind == "name":
			return c.pinNamePage(n)
		case l == nil:
		case n.kind == "list":
			return c.pinListPage(n, l)
		case n.kind == "collage":
			return c.collagePage(n, l)
		case n.kind == "choose":
			return c.collageChoosePage(l)
		case n.kind == "look":
			return c.collageLookPage(n, l)
		}
	}
	switch c.pins.view {
	case "lists":
		return c.pinListsPage()
	case "mine":
		return c.pinMinePage()
	}
	return c.pinExplorePage()
}

func (c *console) pinPx(h int) *pxPage { return c.px("brt:pins", h) }

// pinField is a text field of the tab's pages, typed into in place.
func (p *pxPage) pinField(id, placeholder, value string, r image.Rectangle, search bool) {
	c, u := p.c, &p.c.pins
	ui.RoundRect(p.img, r, 24, pxPill)
	x := r.Min.X + 28
	if search {
		iconMagnifier(p.img, r.Min.X+42, (r.Min.Y+r.Max.Y)/2, pxGrey)
		x += 48
	}
	on := u.typing && u.field == id
	if on {
		c.inField = inlineField{mode: c.mode, field: id, r: r, x: x, header: p.header, dark: true, plain: !search}
	}
	face := apple().body
	text, col := value, pxWhite
	switch {
	case on:
		text = withCursor(u.editing, c.fieldBack)
	case text == "":
		text, col = placeholder, pxGrey
	case search:
		ui.Circle(p.img, r.Max.X-46, (r.Min.Y+r.Max.Y)/2, 17, pxDim)
		lucideIcon(p.img, "x", r.Max.X-46, (r.Min.Y+r.Max.Y)/2, 20, pxBlack)
		p.act(image.Rect(r.Max.X-90, r.Min.Y, r.Max.X, r.Max.Y), func() { c.pinSearch("") })
	}
	for text != "" && ui.TextWidth(face, text) > r.Max.X-x-60 {
		text = string([]rune(text)[1:])
	}
	p.text(face, x, (r.Min.Y+r.Max.Y)/2+12, col, text)
	p.buttons = append(p.buttons, button{"pin:type:" + id, r})
}

// pinTabs is the row under the tab bar: Explore, Lists, My Boards.
func (p *pxPage) pinTabs() {
	c := p.c
	var items []pxPillItem
	for _, v := range [][2]string{{"explore", "Explore"}, {"lists", "Lists"}, {"mine", "My Boards"}} {
		items = append(items, pxPillItem{id: "pin:view:" + v[0], label: v[1], on: c.pins.view == v[0], fn: func(image.Rectangle) {
			if c.pins.view == v[0] {
				c.setScroll(modePins, 0)
				return
			}
			c.pinRoot(v[0])
		}})
	}
	p.pills("pin:views", items)
	p.y += 24
}

func (c *console) pinExplorePage() *page {
	u, s := &c.pins, c.pinShelfNow()
	p := c.pinPx(1200)
	p.pinTabs()
	p.pinField("search", "Search Pinterest", u.query, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+84), true)
	p.y += 108
	about := u.query
	if about == "" {
		s.Topic = min(max(s.Topic, 0), len(pinTopics)-1)
		about = pinTopics[s.Topic]
		var items []pxPillItem
		for i, t := range pinTopics {
			items = append(items, pxPillItem{id: "pin:topic:" + strconv.Itoa(i), label: t, on: i == s.Topic, fn: func(image.Rectangle) {
				s.Topic = i
				c.pinSave()
				c.setScroll(modePins, 0)
			}})
		}
		p.pills("pin:topics", items)
		p.y += 28
	}
	if u.feed == nil || u.feedFor != about {
		if u.feed != nil {
			u.feed.stop()
		}
		u.feed, u.feedFor = pinSearchFeed(about), about
	}
	f := u.feed
	if len(f.boards) > 0 {
		p.rowTitle("Boards", false, nil)
		var cells []pxCell
		for _, b := range f.boards[:min(len(f.boards), 20)] {
			cells = append(cells, p.boardCell(b, 330, 220))
		}
		p.row("pin:boards", 220+86, 24, cells, 354)
		p.y += 26
		if len(f.pins) > 0 {
			p.rowTitle("Pins", false, nil)
		}
	}
	p.feed(f, "Nothing Found", "Try other words.")
	return p.done()
}

func pinCount(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return shortCount(n) + " " + one + "s"
}

// pinArt draws a pin's picture, or its colour while it loads.
func pinArt(img *image.RGBA, r image.Rectangle, rad int, hold, u string) bool {
	if u != "" {
		if cv := pinCovers.get(u, r.Dx(), r.Dy()); cv != nil {
			pxPut(img, r, rad, cv, pxBlack)
			return true
		}
	}
	col := pxHold
	var v uint32
	if n, _ := fmt.Sscanf(hold, "#%06x", &v); n == 1 {
		col = blend(pxBlack, color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}, 0.45)
	}
	ui.RoundRect(img, r, rad, col)
	return false
}

// pinTile is up to three pictures in one rounded box: a big one and two beside it.
func pinTile(img *image.RGBA, r image.Rectangle, urls []string) {
	switch {
	case len(urls) == 0:
		ui.RoundRect(img, r, 26, pxCard)
		lucideIcon(img, "image", (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, 60, pxDim)
		return
	case len(urls) < 3:
		pinArt(img, r, 26, "", urls[0])
		return
	}
	x := r.Min.X + r.Dx()*2/3
	mid := (r.Min.Y + r.Max.Y) / 2
	ui.Fill(img, r, pxBlack)
	pinArt(img, image.Rect(r.Min.X, r.Min.Y, x-2, r.Max.Y), 0, "", urls[0])
	pinArt(img, image.Rect(x+2, r.Min.Y, r.Max.X, mid-2), 0, "", urls[1])
	pinArt(img, image.Rect(x+2, mid+2, r.Max.X, r.Max.Y), 0, "", urls[2])
	pxCut(img, r, 26, pxBlack)
}

func (p *pxPage) boardCell(b pinBoard, w, h int) pxCell {
	c := p.c
	return pxCell{w: w, urls: b.Covers, tap: func() { c.pinOpenBoard(b) }, draw: func(img *image.RGBA, x, y int) {
		f := pxf()
		pinTile(img, image.Rect(x, y, x+w, y+h), b.Covers)
		apText(img, f.subSemi, x+4, y+h+38, pxWhite, clip(f.subSemi, b.Name, w-8))
		sub := b.Owner
		if b.Count > 0 {
			sub = dotted(pinCount(b.Count, "pin"), b.Owner)
		}
		apText(img, f.cap2, x+4, y+h+70, pxGrey, clip(f.cap2, sub, w-8))
	}}
}

// tiles lays boards or lists out, three a row.
func (p *pxPage) tiles(cells []func(w, h int) pxCell) {
	const cols, gap, h, rowH = 3, 28, 236, 236 + 112
	w := (p.w - 2*pageGutter - gap*(cols-1)) / cols
	rows := (len(cells) + cols - 1) / cols
	p.need(rows*rowH + 40)
	for i, mk := range cells {
		cl := mk(w, h)
		x, y := pageGutter+i%cols*(w+gap), p.y+i/cols*rowH
		cl.draw(p.img, x, y)
		r := image.Rect(x, y, x+w, y+h+86)
		for _, u := range cl.urls {
			p.slots = append(p.slots, coverSlot{url: u, r: r, draw: func(img *image.RGBA) {
				ui.Fill(img, img.Rect, pxBlack)
				cl.draw(img, x, y)
			}})
		}
		id := p.act(r, cl.tap)
		if cl.hold != nil {
			p.holds[id] = cl.hold
		}
	}
	p.y += rows * rowH
}

const pinPageTall = 7600 // a feed's pins stop here; the rest are a button away

type pinPlace struct {
	r    image.Rectangle
	text string
}

// pinColumns places pins in three columns, each under the shortest, down to tall.
func pinColumns(pins []pin, w, y, tall int) (out []pinPlace, bottom int) {
	const cols, gap = 3, 20
	cw := (w - 2*pageGutter - gap*(cols-1)) / cols
	var at [cols]int
	for i := range at {
		at[i] = y
	}
	for _, p := range pins {
		k := 0
		for i := range at {
			if at[i] < at[k] {
				k = i
			}
		}
		if at[k] > tall && len(out) > 0 {
			break
		}
		h := min(max(cw*p.H/max(p.W, 1), cw/2), cw*2)
		x := pageGutter + k*(cw+gap)
		out = append(out, pinPlace{image.Rect(x, at[k], x+cw, at[k]+h), p.Title})
		at[k] += h + gap
		if p.Title != "" {
			at[k] += 34
		}
	}
	return out, max(at[0], at[1], at[2])
}

// roomFor makes the page h tall, to the pixel: these are the tallest pages there are, and one
// made taller than it needs is cleared and copied for nothing (done).
func (p *pxPage) roomFor(h int) {
	if h <= p.img.Rect.Dy() {
		return
	}
	img := image.NewRGBA(image.Rect(0, 0, p.w, h))
	n := copy(img.Pix, p.img.Pix[:min(len(p.img.Pix), p.y*p.img.Stride)])
	ui.Fill(img, image.Rect(0, n/img.Stride, p.w, h), pxBlack)
	p.img, p.owned = img, true
}

// pinWall draws pins in columns from y down, and gives how many it had room for.
func (p *pxPage) pinWall(pins []pin, tap, hold func(pin), marked func(pin) int) int {
	places, bottom := pinColumns(pins, p.w, p.y, pinPageTall)
	p.roomFor(bottom + 230) // (the button or the wait under them, and the page's end)
	for i, pl := range places {
		pn := pins[i]
		draw := func(img *image.RGBA) {
			pinArt(img, pl.r, 24, pn.Color, pn.Thumb)
			if pl.text != "" {
				f := pxf()
				apText(img, f.cap, pl.r.Min.X+6, pl.r.Max.Y+32, pxGrey, clip(f.cap, pl.text, pl.r.Dx()-12))
			}
			if marked != nil {
				n := marked(pn)
				cx, cy := pl.r.Max.X-40, pl.r.Min.Y+40
				if n >= 0 {
					ui.Circle(img, cx, cy, 25, pinRed)
					iconCheck(img, cx-14, cy, pxWhite)
				} else {
					pxRound(img, image.Rect(cx-25, cy-25, cx+25, cy+25), 25, pxBlack, 0.45)
					pxRim(img, image.Rect(cx-25, cy-25, cx+25, cy+25), 25, 3, pxWhite, 0.9)
				}
			}
		}
		draw(p.img)
		r := pl.r
		r.Max.Y += 38
		p.slots = append(p.slots, coverSlot{url: pn.Thumb, r: r, draw: func(img *image.RGBA) {
			if pl.text == "" { // the pin under it starts within the room for a title
				img = img.SubImage(pl.r).(*image.RGBA)
			}
			ui.Fill(img, img.Rect, pxBlack)
			draw(img)
		}})
		id := p.act(pl.r, func() { tap(pn) })
		if hold != nil {
			p.holds[id] = func() { hold(pn) }
		}
	}
	p.y = bottom + 10
	return len(places)
}

// feed shows a feed's pins and what there is to say when there are none.
func (p *pxPage) feed(f *pinFeed, none, why string) {
	c := p.c
	if f.from >= len(f.pins) {
		f.from = 0
	}
	if f.from > 0 {
		p.button("Back to the Start", p.w/2, pxPill, pxWhite, func() { f.from = 0; c.setScroll(modePins, 0) })
		p.y += 10
	}
	shown := f.pins[f.from:]
	if t := c.pinTop(); t != nil && t.kind == "pin" { // not the pin itself again
		shown = slices.DeleteFunc(slices.Clone(shown), func(q pin) bool { return q.key() == t.pin.key() })
	}
	n := p.pinWall(shown, c.pinOpen, c.pinMenu, nil)
	switch {
	case f.err != "":
		p.need(400)
		p.y = pxLinesCenter(p.img, p.f.sub, f.err, p.w/2, p.y+40, p.w-200, 5, pxGrey) + 20
		p.button("Try Again", p.w/2, pxPill, pxWhite, func() { c.pinMore(f) })
	case n < len(shown):
		p.button("Show More", p.w/2, pxPill, pxWhite, func() { f.from += n; c.setScroll(modePins, 0) })
	case !f.ended:
		p.loading(map[bool]int{true: 400, false: 140}[len(f.pins) == 0])
		if len(f.pins) == 0 {
			c.pinMore(f)
		} else {
			p.nearEnd = func() { c.pinMore(f) }
		}
	case len(f.pins) == 0:
		p.empty("image", none, why, "", nil)
	}
}

// --- a pin ---------------------------------------------------------------------------------------------------

func (c *console) pinOpen(pn pin) {
	n := &pinNav{kind: "pin", pin: pn}
	if pn.Board != nil && pn.Board.ID != "" {
		n.board = *pn.Board
		n.feed = pinBoardFeed(n.board)
	}
	c.pinPush(n)
}

// pinMenu is what holding a finger on a pin offers: the last list at once, or another.
func (c *console) pinMenu(pn pin) {
	s := c.pinShelfNow()
	var items []pbMenuItem
	if l := s.list(s.Last); l != nil && l.find(pn.key()) < 0 {
		items = append(items, pbMenuItem{label: "Save to " + l.Name, icon: "plus", fn: func() { c.pinAdd(l, pn) }})
	}
	items = append(items, pbMenuItem{label: "Save to List…", icon: "list-plus", fn: func() { c.pinPush(&pinNav{kind: "save", pin: pn}) }})
	if pn.Link != "" {
		items = append(items, pbMenuItem{label: "Open " + pn.Site, icon: "globe", fn: func() { c.pinWeb(pn.Link) }})
	}
	c.pbMenuOpen(c.pb.holdAt, 1, items)
}

func (c *console) pinWeb(link string) {
	c.setMode(modeBrowser)
	c.brGo(link)
	c.showPage()
}

func (c *console) pinAdd(l *pinList, pn pin) {
	if l.find(pn.key()) < 0 {
		l.Pins = append(l.Pins, pn)
		pinKeep(pn)
	}
	c.pinShelfNow().Last = l.ID
	c.pinSave()
	c.toastMsg("Saved to " + l.Name)
}

func (c *console) pinIn(pn pin) (n int) {
	for _, l := range c.pinShelfNow().Lists {
		if l.find(pn.key()) >= 0 {
			n++
		}
	}
	return n
}

func (c *console) pinPinPage(n *pinNav) *page {
	pn := n.pin
	p := c.pinPx(1200)
	p.nav("Pin")
	// The picture, whole, no taller than leaves its buttons on the screen.
	w := p.w - 2*pageGutter
	h := w * pn.H / max(pn.W, 1)
	if most := c.viewH() - p.y - 330; h > most {
		h = most
		w = h * pn.W / max(pn.H, 1)
	}
	r := image.Rect((p.w-w)/2, p.y, (p.w-w)/2+w, p.y+h)
	draw := func(img *image.RGBA) { pinArt(img, r, 32, pn.Color, pn.Big) }
	draw(p.img)
	p.slots = append(p.slots, coverSlot{url: pn.Big, r: r, draw: draw})
	p.y += h + 28
	label := "Save to List"
	if k := c.pinIn(pn); k > 0 {
		label = "Saved in " + pinCount(k, "List")
	}
	y := p.y
	x := pageGutter + ui.TextWidth(p.f.subSemi, label)/2 + 36
	p.button(label, x, pinRed, pxWhite, func() { c.pinPush(&pinNav{kind: "save", pin: pn}) })
	if pn.Link != "" {
		site := clip(p.f.subSemi, "Open "+pn.Site, 520)
		p.y = y
		x += ui.TextWidth(p.f.subSemi, label)/2 + 36 + 20 + ui.TextWidth(p.f.subSemi, site)/2 + 36
		p.button(site, x, pxPill, pxWhite, func() { c.pinWeb(pn.Link) })
	}
	p.need(900)
	if pn.Title != "" {
		p.y = pxLines(p.img, p.f.title, pn.Title, pageGutter, p.y+4, p.w-2*pageGutter, 3, pxWhite) + 4
	}
	if pn.By != "" {
		p.y = pxLines(p.img, p.f.sub, "Pinned by "+pn.By, pageGutter, p.y, p.w-2*pageGutter, 1, pxGrey) + 4
	}
	if pn.Desc != "" && pn.Desc != pn.Title {
		p.y = pxLines(p.img, p.f.sub, pn.Desc, pageGutter, p.y+6, p.w-2*pageGutter, 5, pxGrey) + 4
	}
	p.y += 24
	if n.feed != nil {
		p.rowTitle(clip(p.f.row, "More from "+n.board.Name, p.w-200), true, func() { c.pinOpenBoard(n.board) })
		p.feed(n.feed, "Nothing More Here", "")
	}
	return p.done()
}

// --- a board ---------------------------------------------------------------------------------------------------

func (c *console) pinOpenBoard(b pinBoard) {
	c.pinPush(&pinNav{kind: "board", board: b, feed: pinBoardFeed(b)})
}

func (c *console) pinBoardPage(n *pinNav) *page {
	b := n.board
	p := c.pinPx(1200)
	p.nav(b.Name)
	p.y = pxLines(p.img, p.f.large, b.Name, pageGutter, p.y, p.w-2*pageGutter, 2, pxWhite) + 2
	count := ""
	if b.Count > 0 {
		count = pinCount(b.Count, "pin")
	}
	if sub := dotted(count, b.Owner); sub != "" {
		p.y = pxLines(p.img, p.f.sub, sub, pageGutter, p.y, p.w-2*pageGutter, 1, pxGrey) + 4
	}
	p.y += 16
	label := "Keep as a List"
	if n.busy {
		label = "Keeping…"
	}
	p.button(label, pageGutter+ui.TextWidth(p.f.subSemi, label)/2+36, pinRed, pxWhite, func() { c.pinCopyBoard(n) })
	p.y += 10
	p.feed(n.feed, "This Board Is Empty", "")
	return p.done()
}

// pinCopyBoard makes a list of a board: its first pins, up to pinBoardMax.
func (c *console) pinCopyBoard(n *pinNav) {
	if n.busy {
		return
	}
	n.busy = true
	b := n.board
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		l := &pinList{}
		mark := ""
		var err error
		for len(l.Pins) < pinBoardMax {
			var got []pin
			if got, mark, err = pinBoardPins(ctx, b, mark); err != nil {
				break
			}
			for _, pn := range got {
				if len(l.Pins) < pinBoardMax && l.find(pn.key()) < 0 {
					l.Pins = append(l.Pins, pn)
				}
			}
			if mark == "" {
				break
			}
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		n.busy = false
		switch {
		case len(l.Pins) == 0 && err != nil:
			c.toastMsg(pinTrouble(err))
		case len(l.Pins) == 0:
			c.toastMsg("This board is empty")
		default:
			kept := c.pinShelfNow().add(b.Name)
			kept.Pins = l.Pins
			c.pinSave()
			pinKeep(kept.Pins...)
			msg := fmt.Sprintf("%s kept in Lists: %s", kept.Name, pinCount(len(kept.Pins), "pin"))
			if err != nil {
				msg += " (Pinterest stopped answering before the end)"
			}
			c.toastMsg(msg)
		}
		c.pinRedraw()
	}()
}

// --- the lists ---------------------------------------------------------------------------------------------------

func (l *pinList) thumbs() []string {
	var out []string
	for _, p := range l.Pins[:min(len(l.Pins), 3)] {
		out = append(out, p.Thumb)
	}
	return out
}

func (c *console) pinListsPage() *page {
	s := c.pinShelfNow()
	p := c.pinPx(4000)
	p.pinTabs()
	p.big("Lists")
	newList := func() { c.pinPush(&pinNav{kind: "name"}) }
	if len(s.Lists) == 0 {
		p.empty("list-plus", "No Lists Yet", "Make a list, then hold a finger on any pin to save it there. A list can become a collage.", "New List", newList)
		return p.done()
	}
	label := "New List"
	r := image.Rect(p.w-pageGutter-ui.TextWidth(p.f.subSemi, label)-60, p.y-92, p.w-pageGutter, p.y-20)
	ui.RoundRect(p.img, r, 36, pinRed)
	apTextCenter(p.img, p.f.subSemi, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, pxWhite, label)
	p.actID("pin:new", r, newList)
	var cells []func(w, h int) pxCell
	for i, l := range s.Lists {
		cells = append(cells, func(w, h int) pxCell {
			urls := l.thumbs()
			return pxCell{w: w, urls: urls, tap: func() { c.pinPush(&pinNav{kind: "list", list: l.ID}) },
				hold: func() { c.pinListMenu(l, i, c.pb.holdAt) },
				draw: func(img *image.RGBA, x, y int) {
					f := pxf()
					pinTile(img, image.Rect(x, y, x+w, y+h), urls)
					apText(img, f.subSemi, x+4, y+h+38, pxWhite, clip(f.subSemi, l.Name, w-8))
					sub := pinCount(len(l.Pins), "pin")
					if l.Collage != nil {
						sub += " · collage"
					}
					apText(img, f.cap2, x+4, y+h+70, pxGrey, sub)
				}}
		})
	}
	p.tiles(cells)
	return p.done()
}

// pinListMenu renames, moves or deletes a list; at is its place in Lists, or -1 from its own page.
func (c *console) pinListMenu(l *pinList, at int, r image.Rectangle) {
	s := c.pinShelfNow()
	items := []pbMenuItem{{label: "Rename", icon: "pencil", fn: func() { c.pinPush(&pinNav{kind: "name", list: l.ID, name: l.Name}) }}}
	if at > 0 {
		items = append(items, pbMenuItem{label: "Move to the Front", icon: "arrow-up", fn: func() {
			s.drop(l.ID)
			s.Lists = append([]*pinList{l}, s.Lists...)
			c.pinSave()
		}})
	}
	items = append(items, pbMenuItem{label: "Delete…", icon: "trash-2", red: true, fn: func() {
		c.pbMenuOpen(r, 1, []pbMenuItem{{label: "Delete “" + l.Name + "” for good", icon: "trash-2", red: true, fn: func() {
			if t := c.pinTop(); t != nil && t.list == l.ID {
				c.pinDrop()
			}
			s.drop(l.ID)
			c.pinSave()
			c.toastMsg("Deleted " + l.Name)
		}}, {label: "Keep It", icon: "x"}})
	}})
	c.pbMenuOpen(r, 1, items)
}

func (c *console) pinListPage(n *pinNav, l *pinList) *page {
	p := c.pinPx(1200)
	p.nav(l.Name)
	mr := image.Rect(p.w-pageGutter-76, marginTabsH+12, p.w-pageGutter, marginTabsH+88)
	ui.RoundRect(p.img, mr, 38, pxCard)
	lucideIcon(p.img, "ellipsis", (mr.Min.X+mr.Max.X)/2, (mr.Min.Y+mr.Max.Y)/2, 36, pxWhite)
	p.actID("pin:listmenu", mr.Inset(-12), func() {
		at := mr // the button stays while the page scrolls under it
		if c.page.img.Rect.Dy() > c.viewH() {
			at = at.Add(image.Pt(0, c.scrollY()))
		}
		c.pinListMenu(l, -1, at)
	})
	p.y = pxLines(p.img, p.f.large, l.Name, pageGutter, p.y, p.w-2*pageGutter, 2, pxWhite) + 2
	p.y = pxLines(p.img, p.f.sub, pinCount(len(l.Pins), "pin"), pageGutter, p.y, p.w-2*pageGutter, 1, pxGrey) + 20
	if len(l.Pins) == 0 {
		p.empty("image", "Nothing Here Yet", "Hold a finger on a pin in Explore and choose Save to List.", "Explore", func() { c.pinRoot("explore") })
		return p.done()
	}
	label := "Make a Collage"
	if l.Collage != nil {
		label = "Open the Collage"
	}
	r := image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+92)
	ui.RoundRect(p.img, r, 46, pinRed)
	apTextCenter(p.img, p.f.subSemi, p.w/2, p.y+46, pxWhite, label)
	p.actID("pin:collage", r, func() { c.collageOpen(l) })
	p.y += 124
	if n.from() >= len(l.Pins) {
		n.first = 0
	}
	if n.first > 0 {
		p.button("Back to the Start", p.w/2, pxPill, pxWhite, func() { n.first = 0; c.setScroll(modePins, 0) })
	}
	shown := l.Pins[n.first:]
	got := p.pinWall(shown, c.pinOpen, func(pn pin) { c.pinInListMenu(l, pn) }, nil)
	if got < len(shown) {
		p.button("Show More", p.w/2, pxPill, pxWhite, func() { n.first += got; c.setScroll(modePins, 0) })
	}
	return p.done()
}

func (c *console) pinInListMenu(l *pinList, pn pin) {
	items := []pbMenuItem{{label: "Save to Another List…", icon: "list-plus", fn: func() { c.pinPush(&pinNav{kind: "save", pin: pn}) }}}
	if i := l.find(pn.key()); i > 0 {
		items = append(items, pbMenuItem{label: "Make It the Cover", icon: "image", fn: func() {
			l.remove(pn.key())
			l.Pins = append([]pin{pn}, l.Pins...)
			c.pinSave()
		}})
	}
	items = append(items, pbMenuItem{label: "Remove from " + l.Name, icon: "trash-2", red: true, fn: func() {
		l.remove(pn.key())
		c.pinSave()
	}})
	c.pbMenuOpen(c.pb.holdAt, 1, items)
}

// --- saving, naming -------------------------------------------------------------------------------------------------

func (c *console) pinSavePage(n *pinNav) *page {
	s, pn := c.pinShelfNow(), n.pin
	p := c.pinPx(3000)
	p.nav("Save to List")
	h := min(300*pn.H/max(pn.W, 1), 420)
	r := image.Rect(p.w/2-150, p.y+10, p.w/2+150, p.y+10+h)
	draw := func(img *image.RGBA) { pinArt(img, r, 28, pn.Color, pn.Thumb) }
	draw(p.img)
	p.slots = append(p.slots, coverSlot{url: pn.Thumb, r: r, draw: draw})
	p.y = r.Max.Y + 40
	p.group([]pxLineItem{{id: "pin:savenew", icon: "plus", label: "New List…", opens: true, fn: func() { c.pinPush(&pinNav{kind: "name", pin: pn}) }}})
	p.y += 30
	var items []pxLineItem
	for _, l := range s.Lists {
		in := l.find(pn.key()) >= 0
		items = append(items, pxLineItem{id: "pin:saveto:" + l.ID, label: l.Name, value: pinCount(len(l.Pins), "pin"), check: in, fn: func() {
			if in {
				l.remove(pn.key())
				c.pinSave()
				c.toastMsg("Removed from " + l.Name)
				return
			}
			c.pinAdd(l, pn)
			c.pinPop()
		}})
	}
	if len(items) > 0 {
		p.group(items)
	}
	return p.done()
}

func (c *console) pinNamePage(n *pinNav) *page {
	p := c.pinPx(1200)
	title, label := "New List", "Create"
	if n.list != "" {
		title, label = "Rename List", "Done"
	}
	p.nav(title)
	p.y += 20
	p.pinField("listname", "Name, for instance Vision Board 2027", n.name, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+92), false)
	p.y += 124
	bg, fg := pinRed, pxWhite
	if n.name == "" && !c.pins.typing {
		bg, fg = pxPill, pxGrey
	}
	p.actButton("pin:named", label, bg, fg, func() {
		if n.name == "" {
			c.toastMsg("Give the list a name first")
			return
		}
		c.pinNamed(n)
	})
	return p.done()
}

// actButton is button with an id of its own.
func (p *pxPage) actButton(id, label string, bg, fg color.RGBA, fn func()) {
	p.button(label, p.w/2, bg, fg, nil)
	b := &p.buttons[len(p.buttons)-1]
	b.id = id
	p.acts[id] = fn
}

// pinNamed makes (or renames) the list named on page n, and saves the pin it was made for.
func (c *console) pinNamed(n *pinNav) {
	s := c.pinShelfNow()
	if l := s.list(n.list); l != nil {
		l.Name = n.name
		c.pinSave()
		c.pinPop()
		return
	}
	l := s.add(n.name)
	c.transition("pop", image.Rectangle{}, func() {
		c.pinDrop()
		if n.pin.ID != "" {
			c.pinAdd(l, n.pin)
			if t := c.pinTop(); t != nil && t.kind == "save" {
				c.pinDrop()
			}
		} else {
			s.Last = l.ID
			c.pinSave()
			c.pinPut(&pinNav{kind: "list", list: l.ID})
		}
		c.showPage()
	})
}

// --- the member's own boards ---------------------------------------------------------------------------------------------

func (c *console) pinConnect() {
	name := pinMember(c.pins.member)
	if name == "" {
		c.pins.mineErr = "That isn't a Pinterest name. It's the last part of your profile's address: pinterest.com/name"
		return
	}
	c.pinLoadMine(name)
}

func (c *console) pinLoadMine(name string) {
	u := &c.pins
	if u.mineBusy {
		return
	}
	u.mineBusy, u.mineErr, u.mineFor = true, "", name
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		got, err := pinMemberBoards(ctx, name)
		drawMu.Lock()
		defer drawMu.Unlock()
		u.mineBusy = false
		switch {
		case errors.Is(err, errPinNone):
			u.mineErr = "Pinterest knows nobody called " + name + "."
		case err != nil:
			u.mineErr = pinTrouble(err)
		}
		if err == nil || len(got) > 0 {
			u.mine = got
			if s := c.pinShelfNow(); s.User != name {
				s.User = name
				c.pinSave()
			}
		}
		c.pinRedraw()
	}()
}

func (c *console) pinMinePage() *page {
	u, s := &c.pins, c.pinShelfNow()
	p := c.pinPx(4000)
	p.pinTabs()
	p.big("My Boards")
	if s.User == "" {
		p.pinField("member", "Your Pinterest name", u.member, image.Rect(pageGutter, p.y, p.w-pageGutter-230, p.y+88), false)
		r := image.Rect(p.w-pageGutter-206, p.y+2, p.w-pageGutter, p.y+86)
		ui.RoundRect(p.img, r, 42, pinRed)
		label := "Show"
		if u.mineBusy {
			label = "Looking…"
		}
		apTextCenter(p.img, p.f.subSemi, (r.Min.X+r.Max.X)/2, p.y+44, pxWhite, label)
		p.actID("pin:connect", r, c.pinConnect)
		p.y += 112
		if u.mineErr != "" {
			p.y = pxLines(p.img, p.f.cap, u.mineErr, pageGutter, p.y, p.w-2*pageGutter, 3, pxOrange) + 12
		}
		p.note("Shows your public boards; secret ones need a sign-in, which this tab doesn't do. It never asks for your password.")
		return p.done()
	}
	if u.mineFor != s.User && !u.mineBusy {
		c.pinLoadMine(s.User)
	}
	p.text(p.f.sub, pageGutter, p.y+20, pxGrey, clip(p.f.sub, "@"+s.User, 700))
	apTextRight(p.img, p.f.sub, p.w-pageGutter, p.y+20, pxWhite, "Change")
	p.actID("pin:forget", image.Rect(p.w-pageGutter-160, p.y-30, p.w, p.y+50), func() {
		u.member, u.mine, u.mineFor, u.mineErr = s.User, nil, "", ""
		s.User = ""
		c.pinSave()
	})
	p.y += 56
	var cells []func(w, h int) pxCell
	for _, b := range u.mine {
		cells = append(cells, func(w, h int) pxCell { return p.boardCell(b, w, h) })
	}
	p.tiles(cells)
	switch {
	case u.mineErr != "":
		p.need(400)
		p.y = pxLinesCenter(p.img, p.f.sub, u.mineErr, p.w/2, p.y+40, p.w-200, 4, pxGrey) + 20
		p.button("Try Again", p.w/2, pxPill, pxWhite, func() { c.pinLoadMine(s.User) })
	case u.mineBusy:
		p.loading(300)
	case len(u.mine) == 0:
		p.empty("folder-open", "No Public Boards", "This member has none that everyone can see.", "", nil)
	}
	return p.done()
}

// pinDoneIfTyping ends typing as a tap elsewhere does. Caller holds drawMu.
func (c *console) pinDoneIfTyping() {
	if c.pins.typing {
		c.pinTypedDone(false)
	}
}

// pinsLeft tidies up as another tab opens: no typing, no menu, no pictures kept for a collage.
func (c *console) pinsLeft() {
	c.pinDoneIfTyping()
	c.pbMenuDrop()
	for _, n := range c.pins.nav {
		n.leave()
	}
}
