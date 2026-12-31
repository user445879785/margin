package main

import (
	"context"
	"fmt"
	"image"
	"strings"
	"time"

	"margin-init/ui"
)

// Playbox's pages one over another (NavigationStack on the iPhone): what's opened from a tab
// lies on a stack, and back shows the page under it where it was left. Also its small menus,
// and what moves by itself on a page (the slides, a loading bar, more titles near the end).

type pbNav struct {
	n    int // which one this is, ever: its kept view's name
	kind string
	y    int // where it was scrolled to, while another page lies over it
	d    *pbDetail

	title  string
	pager  *pbPager
	shows  *pbPager // a genre's series
	series bool

	who    person
	work   *personWork
	part   string
	newest bool
	all    bool // the whole text shows
	err    string

	list filmList
}

var pbNavCount int

// pbTop: a tab's own page is on screen, nothing opened over it.
func (c *console) pbTop() bool { return c.pb.sel == nil && len(c.pb.nav) == 0 }

func (c *console) pbNavTop() *pbNav {
	if n := len(c.pb.nav); n > 0 {
		return c.pb.nav[n-1]
	}
	return nil
}

func (c *console) pbSync() {
	c.pb.sel = nil
	for _, n := range c.pb.nav {
		if n.d != nil {
			c.pb.sel = n.d
		}
	}
}

// pbOpenHere: the title is still open, on screen or under another page.
func (c *console) pbHas(d *pbDetail) bool {
	if c.pb.sel == d {
		return true
	}
	for _, n := range c.pb.nav {
		if n.d == d {
			return true
		}
	}
	return false
}

// pbPut lays a page over the one on screen, without showing it. Caller holds drawMu.
func (c *console) pbPut(n *pbNav) {
	pb := &c.pb
	if t := c.pbNavTop(); t != nil {
		t.y = c.scroll0()
		if t.d != nil && t.d != n.d {
			c.pbDropWarm(t.d)
		}
	} else {
		pb.rootY = c.scroll0()
	}
	pbNavCount++
	n.n = pbNavCount
	c.pbMenuDrop()
	pb.nav = append(pb.nav, n)
	c.pbSync()
	c.setScroll(modePlaybox, 0)
}

func (c *console) scroll0() int { return max(c.sc.y[modePlaybox], 0) }

// pbPush opens a page with the slide forward. Caller holds drawMu.
func (c *console) pbPush(n *pbNav) {
	c.transition("push", image.Rectangle{}, func() {
		c.pbPut(n)
		c.showPage()
	})
}

// pbPop leaves the page on top. Caller holds drawMu.
func (c *console) pbPop() {
	pb := &c.pb
	if len(pb.nav) == 0 { // a page put there by hand (tests), or none
		if pb.sel != nil {
			c.pbDropWarm(pb.sel)
		}
		pb.sel = nil
		c.showPage()
		return
	}
	c.transition("pop", image.Rectangle{}, func() {
		t := c.pbNavTop()
		c.pbMenuDrop()
		pb.nav = pb.nav[:len(pb.nav)-1]
		if t.d != nil {
			if t.kind == "sources" {
				t.d.playsWhenFound = false
			}
			if !c.pbInNav(t.d) {
				c.pbDropWarm(t.d)
			}
		}
		c.pbSync()
		if t = c.pbNavTop(); t != nil {
			c.setScroll(modePlaybox, t.y)
			if t.d != nil && t.d.done {
				c.pbWarmUp(t.d)
			}
		} else {
			c.setScroll(modePlaybox, pb.rootY)
		}
		c.showPage()
	})
}

func (c *console) pbInNav(d *pbDetail) bool {
	for _, n := range c.pb.nav {
		if n.d == d {
			return true
		}
	}
	return false
}

// pbRoot goes to a tab's own page. Caller holds drawMu.
func (c *console) pbRoot(view string) {
	pb := &c.pb
	if pb.sel != nil {
		c.pbDropWarm(pb.sel)
	}
	for _, n := range pb.nav {
		if n.d != nil {
			c.pbDropWarm(n.d)
		}
	}
	c.pbMenuDrop()
	pb.view, pb.sel, pb.nav = view, nil, nil
	c.setScroll(modePlaybox, 0)
}

// pbViewName names what Playbox shows, to keep its picture (viewKey); "" keeps none.
func (c *console) pbViewName() string {
	pb := &c.pb
	if pb.menu != nil {
		return ""
	}
	if n := c.pbNavTop(); n != nil {
		s := ""
		if n.d != nil {
			s = fmt.Sprintf("%d|%s|%v", n.d.season, n.d.episode, n.d.allText)
		}
		return fmt.Sprintf("nav%d-%d|%s|%s|%v|%v|%v", bootMark, n.n, s, n.part, n.newest, n.all, n.series)
	}
	if pb.sel != nil {
		return fmt.Sprintf("sel%p|%d", pb.sel, pb.sel.season)
	}
	return fmt.Sprintf("%v|%s|%s|%s|%s|%d", pb.filter, pb.query, pb.listFind, pb.libKind, pb.store.cat+pb.store.sort+pb.addonFind, pb.store.limit)
}

// bootMark tells this run's pages from those of the run before, kept on the tablet.
var bootMark = time.Now().Unix()

// pbRun does what a button of the page does, then shows the page again unless that did.
// Caller holds drawMu.
func (c *console) pbRun(id string) {
	fn := c.page.acts[id]
	gen, menu := c.pageGen, c.pb.menu
	if fn == nil { // a page kept from before: drawn again, it knows what to do
		c.showPage()
		return
	}
	fn()
	if c.mode == modePlaybox && c.pageGen == gen && c.pb.menu == menu {
		c.showPage()
	}
}

// --- titles that come page by page --------------------------------------------------------------

type pbPager struct {
	items          []metaItem
	loading, ended bool
	err            string
	from           int // the first one shown: a long list shows a part at a time
	next           func(ctx context.Context, have []metaItem) (more []metaItem, ended bool, err error)
}

func skipExtra(extra string, n int) string {
	if n == 0 {
		return extra
	}
	if extra != "" {
		extra += "&"
	}
	return extra + fmt.Sprintf("skip=%d", n)
}

// pagerOf lists everything of a catalog, beginning with what's known.
func pagerOf(h homeSource, items []metaItem) *pbPager {
	return &pbPager{items: items, ended: !h.paged && len(items) > 0, next: func(ctx context.Context, have []metaItem) ([]metaItem, bool, error) {
		got, err := fetchCatalogExtra(ctx, h.base, h.typ, h.catalog, skipExtra(h.extra, len(have)))
		for i := range got {
			got[i].Origin = h.base
		}
		return got, !h.paged || len(got) == 0, err
	}}
}

func genrePager(genre, typ string) *pbPager {
	return pagerOf(homeSource{base: cinemetaBase, typ: typ, catalog: "top", extra: "genre=" + genre, paged: true}, nil)
}

// pbMore asks for a pager's next titles. Caller holds drawMu.
func (c *console) pbMore(g *pbPager) {
	if g == nil || g.loading || g.ended {
		return
	}
	g.loading, g.err = true, ""
	have := g.items
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		got, ended, err := g.next(ctx, have)
		drawMu.Lock()
		defer drawMu.Unlock()
		g.loading, g.ended = false, ended
		if err != nil {
			g.err = "Couldn't load: " + shortErr(err)
		}
		seen := map[string]bool{}
		for _, m := range g.items {
			seen[m.Type+":"+m.ID] = true
		}
		n := len(g.items)
		items := append([]metaItem(nil), g.items...)
		for _, m := range got {
			if k := m.Type + ":" + m.ID; !seen[k] && (pbSettingsNow().AdultHome || !m.adult()) {
				seen[k] = true
				items = append(items, m)
			}
		}
		g.items = items
		if len(items) == n && err == nil && len(got) > 0 {
			g.ended = true // the same ones again
		}
		c.pbRedraw()
	}()
}

const pbPageTall = 9400 // a page's titles stop here; the rest are a button away

// pagerGrid shows a pager's titles, and what there is to say when there are none.
func (p *pxPage) pagerGrid(g *pbPager, none string) {
	c := p.c
	w, h, _ := c.posterSize()
	_ = w
	cols := pbSettingsNow().PosterCols
	most := max((pbPageTall-p.y)/(h+pxPosterText+20), 1) * cols
	if g.from >= len(g.items) {
		g.from = 0
	}
	shown := g.items[g.from:]
	if len(shown) > most {
		shown = shown[:most]
	}
	if g.from > 0 {
		p.button("Back to the Start", p.w/2, pxPill, pxWhite, func() { g.from = 0; c.setScroll(modePlaybox, 0) })
	}
	p.grid(shown, 0, nil, c.pbShow)
	switch {
	case g.err != "":
		p.y += 30
		p.y = pxLinesCenter(p.img, p.f.sub, g.err, p.w/2, p.y, p.w-200, 5, pxGrey) + 20
		p.button("Try Again", p.w/2, pxPill, pxPink, func() { c.pbMore(g) })
	case len(g.items) > g.from+len(shown):
		n := len(shown)
		p.button("Show More", p.w/2, pxPill, pxWhite, func() { g.from += n; c.setScroll(modePlaybox, 0) })
	case g.loading || len(g.items) == 0 && !g.ended:
		p.loading(map[bool]int{true: 300, false: 120}[len(g.items) == 0])
		if len(g.items) == 0 && !g.loading {
			c.pbMore(g)
		}
	case len(g.items) == 0:
		p.empty("video", none, "", "", nil)
	}
	if !g.ended && g.err == "" && len(g.items) == g.from+len(shown) && len(shown) < most {
		p.nearEnd = func() { c.pbMore(g) }
	}
}

// --- small menus -------------------------------------------------------------------------------

type pbMenuItem struct {
	label string
	icon  string
	on    bool
	red   bool
	head  bool // names the ones under it
	fn    func()
}

type pbMenu struct {
	at    image.Rectangle // the button it opened from, on the page
	items []pbMenuItem
	cols  int
	under *image.RGBA // the page behind it
	r     image.Rectangle
	page  *page
}

// pbMenuOpen shows a small menu under r at once: only the menu is drawn. Caller holds drawMu.
func (c *console) pbMenuOpen(r image.Rectangle, cols int, items []pbMenuItem) {
	c.pb.menu = &pbMenu{at: r, items: items, cols: max(cols, 1)}
	if c.page == nil {
		return
	}
	c.page = c.pbMenuOver(c.page)
	c.pbMenuBlit()
}

func (c *console) pbMenuBlit() {
	c.pagePainted(0, c.page.img.Rect.Dy())
	c.blitPage()
	c.s.Flush()
}

// pbMenuShut takes the menu away: what was behind it is put back. Caller holds drawMu.
func (c *console) pbMenuShut() {
	m := c.pb.menu
	c.pb.menu = nil
	if m == nil || m.under == nil || m.page == nil || c.page == nil || c.page.img != m.page.img {
		c.showPage()
		return
	}
	pxCopy(m.page.img, m.under, m.r.Min)
	c.page = m.page
	c.pbMenuBlit()
}

// pbMenuDrop forgets the menu as its page is left: the page's picture may be kept.
func (c *console) pbMenuDrop() {
	if m := c.pb.menu; m != nil && m.under != nil {
		pxCopy(m.page.img, m.under, m.r.Min)
	}
	c.pb.menu = nil
}

func pxCopy(dst, src *image.RGBA, at image.Point) {
	for y := range src.Rect.Dy() {
		copy(dst.Pix[dst.PixOffset(at.X, at.Y+y):][:4*src.Rect.Dx()], src.Pix[y*src.Stride:][:4*src.Rect.Dx()])
	}
}

// pbMenuOver draws the open menu over page p and gives the page that takes its taps.
func (c *console) pbMenuOver(p *page) *page {
	m, f := c.pb.menu, pxf()
	const rh, pad = 78, 14
	rows, col, colW := 0, 0, 0
	type spot struct{ row, col int }
	at := make([]spot, len(m.items))
	for i, it := range m.items {
		if it.head {
			if col > 0 {
				rows++
			}
			at[i], col = spot{rows, 0}, 0
			rows++
			continue
		}
		at[i] = spot{rows, col}
		if col++; col == m.cols {
			rows, col = rows+1, 0
		}
		w := ui.TextWidth(f.sub, it.label) + 100
		if it.icon != "" {
			w += 50
		}
		colW = max(colW, w)
	}
	if col > 0 {
		rows++
	}
	colW = min(max(colW, 330/m.cols), (c.s.W-60)/m.cols)
	w, h := colW*m.cols, rows*rh+2*pad
	vh := c.viewH()
	top := 0
	if p.img.Rect.Dy() > vh {
		top = min(max(c.scrollY(), 0), p.img.Rect.Dy()-vh)
	}
	x := min(max(m.at.Min.X, 20), c.s.W-20-w)
	y := m.at.Max.Y + 12
	if y+h > top+vh-20 {
		if y = m.at.Min.Y - 12 - h; y < top+20 {
			y = max(top+vh-20-h, top+10)
		}
	}
	r := image.Rect(x, y, x+w, y+h).Intersect(p.img.Rect)
	m.r, m.page = r.Inset(-2).Intersect(p.img.Rect), p
	m.under = cloneRGBA(p.img.SubImage(m.r).(*image.RGBA))
	ui.RoundRect(p.img, r, 28, rgb(0x262628))
	pxRim(p.img, r, 28, 1, pxWhite, 0.14)
	np := *p
	np.rows, np.rowBtns, np.slots, np.buttons, np.tick, np.nearEnd, np.spins = nil, nil, nil, nil, nil, nil, nil
	np.acts, np.holds = map[string]func(){}, nil
	for i, it := range m.items {
		cx, cy := x+at[i].col*colW, y+pad+at[i].row*rh+rh/2
		if it.head {
			apText(p.img, f.capSemi, cx+34, cy+14, pxGrey, it.label)
			continue
		}
		col := pxWhite
		if it.red {
			col = pxRed
		}
		tx := cx + 34
		if it.icon != "" {
			lucideIcon(p.img, it.icon, tx+14, cy, 32, col)
			tx += 50
		}
		apText(p.img, f.sub, tx, cy+11, col, clip(f.sub, it.label, cx+colW-tx-50))
		if it.on {
			iconCheck(p.img, cx+colW-44, cy, pxPink)
		}
		id := fmt.Sprintf("px:m%d", i)
		np.buttons = append(np.buttons, button{id, image.Rect(cx, cy-rh/2, cx+colW, cy+rh/2)})
		np.acts[id] = func() {
			c.pbMenuShut()
			if it.fn != nil {
				gen, menu := c.pageGen, c.pb.menu
				if it.fn(); (c.mode == modePlaybox || c.mode == modePins || c.mode == modeVault) && c.pageGen == gen && c.pb.menu == menu {
					c.showPage()
				}
			}
		}
	}
	np.acts["px:mx"] = c.pbMenuShut
	np.buttons = append(np.buttons, button{"px:m-", r}, button{"px:mx", p.img.Rect})
	np.acts["px:m-"] = func() { c.pageGen++ } // beside the lines: nothing
	return &np
}

// --- what moves by itself ------------------------------------------------------------------------

// pbTicker lets the page on screen move what it has to: every 50 ms while something loads in
// view, else four times a second.
func (c *console) pbTicker() {
	wait := 250 * time.Millisecond
	for {
		time.Sleep(wait)
		drawMu.Lock()
		wait = 250 * time.Millisecond
		if c.mode == modePlaybox && c.screenOn && !c.locked && c.page != nil && !c.sc.drag && !c.sc.cpuOn && !c.sc.gpuOn && !c.pb.typing {
			if c.page.tick != nil && c.page.tick() {
				wait = 50 * time.Millisecond
			}
			if c.page != nil && c.spin() {
				wait = min(wait, spinStep)
			}
			if p := c.page; p != nil && p.nearEnd != nil && p.img.Rect.Dy()-c.scroll0()-c.viewH() < 1500 {
				p.nearEnd()
			}
		}
		drawMu.Unlock()
	}
}

// pageTop is the page row under the status bar.
func (c *console) pageTop() int {
	if img, vh := c.page.img, c.viewH(); img.Rect.Dy() > vh {
		return min(max(c.scrollY(), 0), img.Rect.Dy()-vh)
	}
	return 0
}

// pbBlit shows what was drawn again in r of the page. Caller holds drawMu.
func (c *console) pbBlit(rs ...image.Rectangle) {
	for _, r := range rs {
		c.pbBlitAt(image.Rect(0, r.Min.Y, c.s.W, r.Max.Y))
	}
	c.s.Flush()
}

// pbBlitAt puts r of the page, drawn again, on the screen (the caller flushes). Caller holds
// drawMu.
func (c *console) pbBlitAt(r image.Rectangle) {
	sy := c.pageTop()
	c.pagePainted(r.Min.Y, r.Max.Y)
	if c.disp != nil {
		c.uploadStrip(r.Min.Y, r.Max.Y) // the GPU's picture of the page too, or a scroll shows the old one
	}
	if r.Min.Y >= c.page.header {
		r = r.Intersect(image.Rect(0, sy+c.page.header, c.s.W, sy+c.viewH()-c.page.footer))
	} else { // in the part that stays put
		sy = 0
	}
	if !r.Empty() {
		c.s.blitRGBA(c.page.img.SubImage(r).(*image.RGBA), r.Min.X, c.barH+r.Min.Y-sy)
	}
}

// pbLater redraws the page a moment from now, once for everything that came meanwhile.
// Caller holds drawMu.
func (c *console) pbLater() {
	pb := &c.pb
	if pb.later {
		return
	}
	pb.later = true
	time.AfterFunc(220*time.Millisecond, func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		pb.later = false
		c.pbRedraw()
	})
}

// pbClear empties a search field. Caller holds drawMu.
func (c *console) pbClear(field string) {
	pb := &c.pb
	switch field {
	case "search":
		c.pbSearch("")
	case "listfind":
		c.listFind("")
	case "addonfind":
		pb.addonFind = ""
	}
	c.setScroll(modePlaybox, 0)
}

// pbHold is a finger held on something of Playbox's page: its small menu. Caller holds drawMu.
func (c *console) pbHold(id string, x, y int) bool {
	fn := c.page.holds[id]
	if fn == nil {
		return false
	}
	c.liftAt(x, y)
	vibrate(20)
	c.pb.holdAt = image.Rect(x-20, c.pageYAt(x, y)-20, x+20, c.pageYAt(x, y)+20)
	fn()
	return true
}

// pxKind: "Movie", "Series", "TV"...
func pxKind(m metaItem) string {
	switch strings.ToLower(m.Type) {
	case "movie", "":
		return "Movie"
	case "tv":
		return "TV"
	}
	return strings.Title(m.Type)
}

func dotted(parts ...string) string {
	var out []string
	for _, s := range parts {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, " · ")
}
