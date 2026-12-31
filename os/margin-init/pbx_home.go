package main

import (
	"context"
	"fmt"
	"image"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"margin-init/ui"
)

// Playbox's Home and Search (CatalogView, HomeSlides, HomeFilter and HomeListsPage).

const homeFresh = 30 * time.Minute // Home's lists are asked for again after this

// homeKept is the last Home, shown at once at the next start while the new one loads.
type homeKept struct {
	Adult    bool        `json:"adult"`
	Sections []keptShelf `json:"sections"`
}

type keptShelf struct {
	ID, Title, Base, Typ, Catalog, Addon, Extra string
	Paged, Adult, Ranked                        bool
	Items                                       []metaItem
}

var homeWriter laterWrite

func homeFile() string { return filepath.Join(playboxDir, "home.json") }

func (c *console) homeRead() {
	var k homeKept
	if !readJSONFile(homeFile(), &k) || k.Adult != pbSettingsNow().AdultHome {
		return
	}
	for _, s := range k.Sections {
		for i := range s.Items {
			s.Items[i].Origin = s.Base
		}
		c.pb.disc = append(c.pb.disc, pbSection{id: s.ID, title: s.Title, items: s.Items, typ: s.Typ,
			src: homeSource{title: s.Title, base: s.Base, typ: s.Typ, catalog: s.Catalog, addon: s.Addon, extra: s.Extra, paged: s.Paged, adult: s.Adult, ranked: s.Ranked}})
	}
}

func homeWrite(secs []pbSection, adult bool) {
	k := homeKept{Adult: adult}
	for _, s := range secs {
		items := s.items[:min(len(s.items), 40)]
		for i := range items {
			items[i].Videos = nil
		}
		k.Sections = append(k.Sections, keptShelf{s.id, s.title, s.src.base, s.src.typ, s.src.catalog, s.src.addon, s.src.extra, s.src.paged, s.src.adult, s.src.ranked, items})
	}
	writeJSONLater(&homeWriter, homeFile(), k)
}

// loadDiscover fetches Home's lists, all at once: the first time each shows as it comes,
// later the page changes once. Caller holds drawMu.
func (c *console) loadDiscover() {
	pb := &c.pb
	if pb.discLoading {
		return
	}
	cfg := pbSettingsNow()
	pb.discLoading, pb.discErr = true, ""
	first := len(pb.disc) == 0
	adult := cfg.AdultHome
	var srcs []homeSource
	for i, s := range allHomeSources(addons.all()) {
		// The two most popular fill the slides, also when their rows are taken away.
		if i < 2 || !containsStr(cfg.HiddenLists, s.key()) && (adult || !s.adult) {
			srcs = append(srcs, s)
		}
	}
	go func() {
		out := make([]*pbSection, len(srcs))
		var lastErr error
		now := func() []pbSection {
			var secs []pbSection
			for _, s := range out {
				if s != nil {
					secs = append(secs, *s)
				}
			}
			return secs
		}
		var wg sync.WaitGroup
		for i, s := range srcs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				got, err := fetchCatalogExtra(ctx, s.base, s.typ, s.catalog, s.extra)
				var items []metaItem
				for _, m := range got {
					if adult || !m.adult() {
						m.Origin = s.base
						items = append(items, m)
					}
				}
				drawMu.Lock()
				defer drawMu.Unlock()
				if err != nil {
					lastErr = err
				}
				if len(items) == 0 {
					return
				}
				id := s.key()
				if s.ranked {
					id = strconv.Itoa(i)
				}
				out[i] = &pbSection{id: id, title: s.title, items: items, typ: s.typ, src: s}
				if first {
					pb.disc = now()
					c.pbLater()
				}
			}()
		}
		wg.Wait()
		drawMu.Lock()
		defer drawMu.Unlock()
		pb.discLoading, pb.discAt = false, time.Now()
		if secs := now(); len(secs) > 0 {
			pb.disc = secs
			homeWrite(secs, adult)
		} else if len(pb.disc) == 0 {
			pb.discErr = "No catalog data was returned."
			if lastErr != nil {
				pb.discErr = shortErr(lastErr)
			}
		}
		c.pbRedraw()
	}()
}

// popular are the ten most popular titles, films and series in turn.
func (pb *pbUI) popular() []metaItem {
	var lists [2][]metaItem
	for _, s := range pb.disc {
		if s.id == "0" || s.id == "1" {
			lists[s.id[0]-'0'] = s.items[:min(len(s.items), 5)]
		}
	}
	var out []metaItem
	for i := range 5 {
		for _, l := range lists {
			if i < len(l) {
				out = append(out, l[i])
			}
		}
	}
	return out
}

func (c *console) pbHomePage() *page {
	pb := &c.pb
	cfg := pbSettingsNow()
	if pb.disc == nil && !pb.homeAsked {
		pb.homeAsked = true
		c.homeRead()
	}
	if !pb.discLoading && time.Since(pb.discAt) > homeFresh && (homeLoads || pb.discAt.IsZero() && len(pb.disc) == 0) {
		c.loadDiscover()
	}
	p := c.px("pbt:discover", 9000)
	p.y += 8
	p.filterBar()
	p.y += 28
	if !pb.filter.empty() {
		if pb.filtered == nil {
			f := newFilterSource(pb.filter)
			pb.filtered = &pbPager{next: func(ctx context.Context, _ []metaItem) ([]metaItem, bool, error) {
				got, err := f.more(ctx, 30)
				return got, f.ended, err
			}}
			c.pbMore(pb.filtered)
		}
		g := pb.filtered
		if len(g.items) > 0 || g.err != "" || g.loading {
			p.pagerGrid(g, "")
		} else {
			title := "Nothing found yet."
			if g.ended {
				title = "Nothing fits all of these."
			}
			p.empty("video", title, "", "", nil)
			if !g.ended {
				p.button("Look Further", p.w/2, pxPill, pxPink, func() { c.pbMore(g) })
			}
			p.button("Clear Filters", p.w/2, pxPill, pxPink, func() { c.pbFilter(filmFilter{}) })
		}
		return p.done()
	}
	if len(pb.disc) == 0 {
		if pb.discErr != "" && !pb.discLoading {
			p.empty("globe", "Couldn't Load Home", pb.discErr, "Try Again", func() { pb.discAt = time.Time{}; c.loadDiscover() })
			return p.done()
		}
		ui.RoundRect(p.img, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+slideH), 40, pxHold)
		p.y += slideH + 70
		w, h, gap := c.pxPosterSize(true)
		for range 3 {
			p.need(h + 160)
			ui.RoundRect(p.img, image.Rect(pageGutter, p.y+8, pageGutter+340, p.y+42), 12, pxHold)
			for x := pageGutter; x < p.w; x += w + gap {
				ui.RoundRect(p.img, image.Rect(x, p.y+70, x+w, p.y+70+h), 20, pxHold)
			}
			p.y += h + 160
		}
		return p.done()
	}
	p.slides(pb.popular())
	p.continueRow("home")
	for _, s := range pb.disc {
		if containsStr(cfg.HiddenLists, s.src.key()) {
			continue
		}
		p.shelf(s, true)
		if p.y > 14000 { // a page has an end: the rest are under Edit Lists and Search
			break
		}
	}
	p.need(140)
	r := image.Rect(p.w/2-140, p.y, p.w/2+140, p.y+80)
	ui.RoundRect(p.img, r, 40, pxCard)
	lucideIcon(p.img, "settings", r.Min.X+56, p.y+40, 32, pxWhite)
	p.text(p.f.subSemi, r.Min.X+86, p.y+51, pxWhite, "Edit Lists")
	p.actID("pb:editlists", r, func() { c.pbPush(&pbNav{kind: "homelists"}) })
	p.y += 110
	return p.done()
}

// shelf is a list's title and its posters in a row.
func (p *pxPage) shelf(s pbSection, home bool) {
	c := p.c
	open := func() {
		title := s.title
		if s.src.ranked {
			title = strings.Replace(title, "Top 10", "Popular", 1)
		}
		g := pagerOf(s.src, s.items)
		if s.src.base == "" {
			g.ended = true
		}
		c.pbPush(&pbNav{kind: "grid", title: title, pager: g})
	}
	x := p.rowTitle(s.title, true, open)
	if home && s.src.base != "" {
		cy := p.y - 38
		for k := range 3 {
			ui.Circle(p.img, x+34+k*13, cy, 4, pxGrey)
		}
		r := image.Rect(x+10, cy-36, x+90, cy+36)
		p.actID("pb:list:"+s.id, r, func() { c.pbListMenu(s, r) })
	}
	w, h, gap := c.pxPosterSize(true)
	items := s.items
	cells := make([]pxCell, 0, len(items))
	if s.src.ranked && home {
		size := min(w*78/100*14/10, 300)
		over := w * 12 / 100
		for i, it := range items[:min(len(items), 10)] {
			face := pxDigits(size)
			n := strconv.Itoa(i + 1)
			dw := ui.TextWidth(face, n) - over
			cells = append(cells, pxCell{w: dw + w, urls: []string{it.Poster}, tap: func() { c.pbShow(it) }, draw: func(img *image.RGBA, x, y int) {
				apText(img, face, x-8, y+h-10, rgb(0xeaeaea), n)
				pxPoster(img, x+dw, y, w, h, it)
			}})
		}
		p.row("shelf:"+s.id, h+pxPosterText, 14, cells, 0)
	} else {
		for _, it := range items {
			cells = append(cells, p.posterCell(it, w, h))
		}
		p.row("shelf:"+s.id, h+pxPosterText, gap, cells, w+gap)
	}
	p.y += 40
}

// pbListMenu takes a list off Home, or everything its add-on brings there.
func (c *console) pbListMenu(s pbSection, at image.Rectangle) {
	hide := func(keys ...string) func() {
		return func() {
			cfg := pbSettingsNow()
			cfg.HiddenLists = setHidden(cfg.HiddenLists, keys, true)
			cfg.save()
		}
	}
	items := []pbMenuItem{{label: "Remove from Home", icon: "trash-2", red: true, fn: hide(s.src.key())}}
	if s.src.addon != "" {
		var keys []string
		for _, h := range allHomeSources(addons.all()) {
			if h.base == s.src.base {
				keys = append(keys, h.key())
			}
		}
		items = append(items, pbMenuItem{label: "Remove All from " + s.src.addon, icon: "trash-2", red: true, fn: hide(keys...)})
	}
	c.pbMenuOpen(at, 1, items)
}

// --- the drop-downs ----------------------------------------------------------------------------------

// pbFilter changes what Home is narrowed to. Caller holds drawMu.
func (c *console) pbFilter(f filmFilter) {
	c.pb.filter, c.pb.filtered = f, nil
	c.setScroll(modePlaybox, 0)
}

func (p *pxPage) filterBar() {
	c := p.c
	f := c.pb.filter
	var items []pxPillItem
	if !f.empty() {
		items = append(items, pxPillItem{id: "pb:filter:x", icon: "x", fn: func(image.Rectangle) { c.pbFilter(filmFilter{}) }})
	}
	drop := func(name, chosen, none string, cols int, set func(*filmFilter, string), groups ...pbMenuGroup) {
		label := name
		if chosen != "" {
			label = chosen
		}
		items = append(items, pxPillItem{id: "pb:filter:" + name, label: label, icon: "chevron-down", on: chosen != "", fn: func(r image.Rectangle) {
			choose := func(v string) func() {
				return func() { g := c.pb.filter; set(&g, v); c.pbFilter(g) }
			}
			menu := []pbMenuItem{{label: none, on: chosen == "", fn: choose("")}}
			for _, g := range groups {
				if g.name != "" {
					menu = append(menu, pbMenuItem{label: g.name, head: true})
				}
				for _, v := range g.items {
					menu = append(menu, pbMenuItem{label: v, on: v == chosen, fn: choose(v)})
				}
			}
			c.pbMenuOpen(r, cols, menu)
		}})
	}
	drop("Type", f.kind, "All", 1, func(f *filmFilter, v string) { f.kind = v }, pbMenuGroup{items: filmKinds})
	var cats, lengths []string
	for _, x := range filmCategories {
		cats = append(cats, x.name)
	}
	for _, x := range filmLengths {
		lengths = append(lengths, x.name)
	}
	drop("Category", f.category, "All", 2, func(f *filmFilter, v string) { f.category = v }, pbMenuGroup{items: cats})
	drop("Made By", f.maker, "Anyone", 3, func(f *filmFilter, v string) { f.maker = v }, pbMenuGroup{"Streaming & TV", filmServices}, pbMenuGroup{"Studios", filmStudios})
	drop("Length", f.length, "Any", 1, func(f *filmFilter, v string) { f.length = v }, pbMenuGroup{items: lengths})
	drop("Year", f.years, "Any", 1, func(f *filmFilter, v string) { f.years = v }, pbMenuGroup{items: filmYears})
	p.pills("filters", items)
}

type pbMenuGroup struct {
	name  string
	items []string
}

// --- the slides ------------------------------------------------------------------------------------

const (
	slideH   = 480
	slideGap = 20
	slideFor = 6 * time.Second
)

func (p *pxPage) slides(titles []metaItem) {
	if len(titles) == 0 {
		return
	}
	c := p.c
	w := p.w - 2*pageGutter
	for _, it := range titles { // their scores, once
		if id := imdbOf(it.ID); id != "" && homeLoads && !scoreBook.fresh(id, it.Type == "series") && !c.pb.scoreAsked[id] {
			if c.pb.scoreAsked == nil {
				c.pb.scoreAsked = map[string]bool{}
			}
			c.pb.scoreAsked[id] = true
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				scoreBook.get(ctx, it)
				drawMu.Lock()
				defer drawMu.Unlock()
				if c.pb.view == "discover" && c.pbTop() {
					c.pbLater()
				}
			}()
		}
	}
	cells := make([]pxCell, len(titles))
	for i, it := range titles {
		cells[i] = p.slide(it, w)
	}
	const id = "slides"
	pitch := w + slideGap
	p.row(id, slideH, slideGap, cells, pitch)
	row := len(p.rows) - 1
	p.rows[row].paged = true
	dots := image.Rect(0, p.y+8, p.w, p.y+34)
	n := len(titles)
	drawn := -1
	draw := func(img *image.RGBA, at int) {
		ui.Fill(img, dots, pxBlack)
		x := p.w/2 - (n*10+22+(n-1)*10)/2
		for i := range n {
			dw, col := 10, rgb(0x474747)
			if i == at {
				dw, col = 32, pxWhite
			}
			ui.RoundRect(img, image.Rect(x, dots.Min.Y+8, x+dw, dots.Min.Y+18), 5, col)
			x += dw + 10
		}
		drawn = at
	}
	at := func() int { return min(max((c.rowOffset(id)+pitch/2)/pitch, 0), n-1) }
	draw(p.img, at())
	if c.pb.slideAt.IsZero() {
		c.pb.slideAt = time.Now()
	}
	p.tick = func() bool {
		if k := at(); k != drawn { // slid by a finger, or on its own
			c.pb.slideAt = time.Now()
			draw(c.page.img, k)
			c.pbBlit(dots)
			return false
		}
		if n < 2 || time.Since(c.pb.slideAt) < slideFor || time.Since(c.lastInput) < slideFor-time.Second || c.scroll0() > dots.Max.Y || row >= len(c.page.rows) {
			return false
		}
		c.pb.slideAt = time.Now()
		if at() == n-1 {
			return false // the last one stays: running back through them all looked broken
		}
		to := (at() + 1) * pitch
		r := &c.page.rows[row]
		if c.animOK() && c.rowGlide(r, to, ownSpring) {
			return false
		}
		c.sc.x[id] = to
		r.paint(c.page.img)
		draw(c.page.img, at())
		c.pbBlit(r.r.Union(dots))
		return false
	}
	p.y = dots.Max.Y + 30
}

func (p *pxPage) slide(it metaItem, w int) pxCell {
	c := p.c
	urls := wideArt(it)
	logo := metahub("logo", it.ID)
	const by = slideH - 28 - 72
	playW := ui.TextWidth(p.f.subSemi, "Play") + 114
	saved := pbLib.contains(it.ID)
	label, icon := "Save", "plus"
	if saved {
		label, icon = "Saved", "check"
	}
	saveW := ui.TextWidth(p.f.subSemi, label) + 108
	pr := image.Rect(28, by, 28+playW, by+72)
	sr := image.Rect(pr.Max.X+16, by, pr.Max.X+16+saveW, by+72)
	return pxCell{w: w, urls: append(append([]string{}, urls...), logo), tap: func() { c.pbShow(it) },
		hits: []pxHit{{pr, func() { c.pbShowTo(it, true) }}, {sr, func() { pbLib.toggle(it) }}},
		draw: func(img *image.RGBA, x, y int) {
			f := pxf()
			r := image.Rect(x, y, x+w, y+slideH)
			pxArt(img, r, 0, pxBlack, urls...)
			pxShade(img, r.Intersect(img.Rect.Union(image.Rect(img.Rect.Min.X, r.Min.Y, img.Rect.Max.X, r.Max.Y))), [2]float64{0, 0.1}, [2]float64{0.35, 0.35}, [2]float64{1, 0.92})
			pxCut(img, r, 40, pxBlack)
			pxRim(img, r, 40, 1, pxWhite, 0.12)
			tx, tw := x+28, w-56
			yy := y + by - 24
			if it.Description != "" {
				ls := wrapText(f.cap, it.Description, tw)
				n := min(len(ls), 2)
				yy -= n * pxLH(f.cap)
				pxLines(img, f.cap, it.Description, tx, yy, tw, 2, rgb(0xd0d0d0))
				yy -= 14
			}
			fx := tx
			say := func(s string, col [3]uint8) {
				if s != "" {
					apText(img, f.capSemi, fx, yy-8, rgb(uint32(col[0])<<16|uint32(col[1])<<8|uint32(col[2])), s)
					fx += ui.TextWidth(f.capSemi, s) + 20
				}
			}
			if it.IMDbRating != "" {
				pxStar(img, fx+10, yy-17, 11, pxYellow)
				fx += 28
				say(it.IMDbRating, [3]uint8{0xff, 0xd6, 0x0a})
			}
			if s := scoreBook.kept(imdbOf(it.ID)); s != nil {
				if s.Critics >= 0 {
					say("RT "+strconv.Itoa(s.Critics)+"%", [3]uint8{0xff, 0x55, 0x4a})
				}
				if s.Letterboxd > 0 {
					say(fmt.Sprintf("LB %.1f", s.Letterboxd), [3]uint8{0x30, 0xd1, 0x58})
				}
			}
			genre := ""
			if len(it.Genres) > 0 {
				genre = it.Genres[0]
			}
			say(clip(f.capSemi, dotted(pxKind(it), it.ReleaseInfo, genre), max(x+w-28-fx, 10)), [3]uint8{0xb8, 0xb8, 0xba})
			yy -= 46
			pxLogo(img, it, logo, image.Rect(tx, yy-104, tx+440, yy), true)
			a, b := pr.Add(image.Pt(x, y)), sr.Add(image.Pt(x, y))
			ui.RoundRect(img, a, 36, pxWhite)
			pxPlay(img, a.Min.X+46, a.Min.Y+36, 13, pxBlack)
			apText(img, f.subSemi, a.Min.X+72, a.Min.Y+47, pxBlack, "Play")
			pxRound(img, b, 36, pxWhite, 0.2)
			lucideIcon(img, icon, b.Min.X+44, b.Min.Y+36, 32, pxWhite)
			apText(img, f.subSemi, b.Min.X+70, b.Min.Y+47, pxWhite, label)
		}}
}

// --- Continue Watching --------------------------------------------------------------------------------

func (p *pxPage) continueRow(where string) {
	_, recent, _ := pbLib.lists()
	if len(recent) == 0 {
		return
	}
	c := p.c
	p.rowTitle("Continue Watching", false, nil)
	const w, h = 472, 266
	cells := make([]pxCell, len(recent))
	for i, e := range recent {
		it := e.item()
		urls := wideArt(it)
		small := e.EpLabel
		if e.Next {
			small = dotted(small, "Next Episode")
		}
		cells[i] = pxCell{w: w, id: "pb:go:" + e.ID, urls: urls, tap: func() { c.pbShowTo(it, true) }, hold: func() {
			c.pbMenuOpen(c.pb.holdAt, 1, []pbMenuItem{{label: "Details", icon: "file-text", fn: func() { c.pbShow(it) }},
				{label: "Remove", icon: "x", red: true, fn: func() { pbLib.removeRecent(e.ID) }}})
		}, draw: func(img *image.RGBA, x, y int) {
			f := pxf()
			r := image.Rect(x, y, x+w, y+h)
			pxArt(img, r, 0, pxBlack, urls...)
			pxShade(img, image.Rect(max(r.Min.X, img.Rect.Min.X), r.Max.Y-100, min(r.Max.X, img.Rect.Max.X), r.Max.Y), [2]float64{0, 0}, [2]float64{1, 0.8})
			pxCut(img, r, 28, pxBlack)
			by := r.Max.Y - 30
			pxPlay(img, x+34, by, 10, pxWhite)
			fx := x + 58
			if e.Progress > 0 {
				pxRound(img, image.Rect(fx, by-4, fx+120, by+4), 4, pxWhite, 0.3)
				ui.RoundRect(img, image.Rect(fx, by-4, fx+max(int(120*min(e.Progress, 1)), 8), by+4), 4, pxWhite)
				fx += 136
			}
			if e.Duration > e.Position && e.Position > 0 {
				apText(img, f.capSemi, fx, by+9, pxWhite, strconv.Itoa(max(int((e.Duration-e.Position)/60), 1))+" min left")
			}
			apText(img, f.subSemi, x, r.Max.Y+42, pxWhite, clip(f.subSemi, e.Name, w))
			if small != "" {
				apText(img, f.cap, x, r.Max.Y+76, pxGrey, clip(f.cap, small, w))
			}
		}}
	}
	p.row("continue:"+where, h+88, 24, cells, w+24)
	p.y += 34
}

// --- opened lists of titles ------------------------------------------------------------------------------

func (c *console) pbGridPage(n *pbNav) *page {
	p := c.px("", 9000)
	p.nav(n.title)
	g := n.pager
	if n.shows != nil { // a genre: films or series
		p.choice([]string{"Movies", "Series"}, map[bool]int{true: 1}[n.series], func(i int) { n.series = i == 1 })
		if n.series {
			g = n.shows
		}
	}
	p.pagerGrid(g, "No Titles Found")
	return p.done()
}

// choice is a few words side by side, one of them chosen.
func (p *pxPage) choice(labels []string, on int, fn func(int)) {
	r := image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+72)
	ui.RoundRect(p.img, r, 22, pxPill)
	w := r.Dx() / len(labels)
	for i, l := range labels {
		q := image.Rect(r.Min.X+i*w, r.Min.Y, r.Min.X+(i+1)*w, r.Max.Y)
		if i == on {
			ui.RoundRect(p.img, q.Inset(4), 18, rgb(0x636366))
		}
		apTextCenter(p.img, p.f.subSemi, (q.Min.X+q.Max.X)/2, p.y+36, pxWhite, l)
		p.act(q, func() { fn(i) })
	}
	p.y += 104
}

// pbHomeListsPage: every list there is for Home, each with a switch.
func (c *console) pbHomeListsPage() *page {
	p := c.px("", 4000)
	p.nav("Lists on Home")
	cfg := pbSettingsNow()
	var names []string
	groups := map[string][]pxLineItem{}
	for _, h := range allHomeSources(addons.all()) {
		name := h.addon
		if name == "" {
			name = "Playbox"
		}
		if groups[name] == nil {
			names = append(names, name)
		}
		it := pxLineItem{label: h.title}
		if h.adult && !cfg.AdultHome {
			it.value, it.col = "18+, off", pxGrey
		} else {
			if h.typ != "movie" && h.typ != "series" {
				it.label += " · " + pxKind(metaItem{Type: h.typ})
			}
			on := !containsStr(cfg.HiddenLists, h.key())
			it.on, it.id = &on, "pb:show:"+h.key()
			it.fn = func() {
				cfg.HiddenLists = setHidden(cfg.HiddenLists, []string{h.key()}, on)
				cfg.save()
				c.pb.discAt = time.Time{}
			}
		}
		groups[name] = append(groups[name], it)
	}
	for _, n := range names {
		p.groupHeader(n)
		p.group(groups[n])
		p.y += 10
	}
	p.y += 40
	on := cfg.AdultHome
	p.group([]pxLineItem{{id: "pb:adulthome", label: "Show Adult Lists on Home", on: &on, fn: func() {
		cfg.AdultHome = !on
		cfg.save()
		c.pb.discAt, c.pb.disc = time.Time{}, nil
	}}})
	p.groupFooter("Off, lists and titles marked 18+ never show on Home.")
	return p.done()
}

// --- search ------------------------------------------------------------------------------------------------

type searchSource struct {
	base, typ, catalog, extra string
	addon                     *addonManifest
	browse                    bool // it can't search: read whole and looked through here
}

func (s searchSource) key() string { return s.base + "|" + s.typ + "|" + s.catalog }

const adultGroup = "Adult 18+"

func searchSources(adult bool) []searchSource {
	out := []searchSource{{base: cinemetaBase, typ: "movie", catalog: "top"}, {base: cinemetaBase, typ: "series", catalog: "top"}}
	for _, a := range addons.all() {
		if a.Manifest.ID == "com.linvo.cinemeta" || a.Base == cinemetaBase || a.Manifest.adult() && !adult {
			continue
		}
		covered := map[string]bool{}
		for _, cat := range a.Manifest.Catalogs {
			if cat.supportsSearch() {
				covered[cat.Type] = true
				out = append(out, searchSource{base: a.Base, typ: cat.Type, catalog: cat.ID, addon: &a.Manifest})
			}
		}
		n := 0
		for _, cat := range a.Manifest.Catalogs {
			if extra, ok := cat.listExtra(); ok && !covered[cat.Type] && n < 8 {
				n++
				out = append(out, searchSource{base: a.Base, typ: cat.Type, catalog: cat.ID, extra: extra, addon: &a.Manifest, browse: true})
			}
		}
	}
	return out
}

// pbSearch asks Cinemeta and every installed add-on, and shows titles as each answers: a slow
// add-on holds nothing back. Caller holds drawMu.
func (c *console) pbSearch(q string) {
	pb := &c.pb
	q = strings.TrimSpace(q)
	pb.query, pb.searchErr, pb.notes = q, "", nil
	if pb.searchStop != nil { // a newer search replaces the one still asking
		pb.searchStop()
		pb.searchStop = nil
	}
	pb.gen++
	gen := pb.gen
	c.setScroll(modePlaybox, 0)
	if len([]rune(q)) < 2 {
		pb.searching, pb.results = false, nil
		return
	}
	memoKey := strings.ToLower(q)
	if memo, ok := pb.searchMemo[memoKey]; ok { // asked before: nothing to wait for
		pb.searching, pb.results = false, memo
		return
	}
	srcs := searchSources(!pbSettingsNow().NoAdultSearch)
	got := make([][]metaItem, len(srcs)+1)
	for _, s := range pb.disc { // at once: what Home has already
		for _, it := range s.items {
			if relevance(it.Name, q) >= 40 {
				got[len(srcs)] = append(got[len(srcs)], it)
			}
		}
	}
	pb.results = mergeSearch(got, srcs, q)
	pb.searching = true
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	pb.searchStop = cancel
	left := len(srcs)
	var failed error
	for i, s := range srcs {
		var kept []metaItem
		if s.browse {
			kept = pb.browsed[s.key()]
		}
		go func() {
			items, err := kept, error(nil)
			switch {
			case kept != nil:
			case s.browse:
				items, err = fetchCatalogExtra(ctx, s.base, s.typ, s.catalog, s.extra)
			default:
				items, err = fetchSearch(ctx, s.base, s.typ, s.catalog, q)
			}
			for k := range items {
				items[k].Origin = s.base
			}
			fits := items
			if s.browse {
				fits = nil
				for _, it := range items {
					if relevance(it.Name, q) >= 30 {
						fits = append(fits, it)
					}
				}
			}
			drawMu.Lock()
			defer drawMu.Unlock()
			if s.browse && err == nil {
				if pb.browsed == nil || len(pb.browsed) > 40 {
					pb.browsed = map[string][]metaItem{}
				}
				pb.browsed[s.key()] = items
			}
			if gen != pb.gen {
				return
			}
			got[i] = fits
			left--
			if err != nil {
				failed = err
				name := "Cinemeta"
				if s.addon != nil {
					name = s.addon.Name
				}
				if !containsStr(pb.notes, name) {
					pb.notes = append(pb.notes, name)
				}
			}
			if len(fits) > 0 || left == 0 {
				pb.results = mergeSearch(got, srcs, q)
			}
			if left == 0 {
				pb.searching = false
				cancel()
				pb.searchStop = nil
				if len(pb.results) == 0 && failed != nil {
					pb.searchErr = shortErr(failed)
				}
				if len(pb.results) > 0 {
					if failed == nil {
						if pb.searchMemo == nil || len(pb.searchMemo) > 40 {
							pb.searchMemo = map[string][]pbSection{}
						}
						pb.searchMemo[memoKey] = pb.results
					}
					time.AfterFunc(2*time.Second, func() { // kept once the typing has stopped
						drawMu.Lock()
						defer drawMu.Unlock()
						if gen == pb.gen {
							c.pbRemember(q)
						}
					})
				}
			}
			c.pbLater()
		}()
	}
}

func (c *console) pbRemember(q string) {
	cfg := pbSettingsNow()
	if q == "" || len(cfg.Searches) > 0 && cfg.Searches[0] == q {
		return
	}
	cfg.Searches = recentSearch(cfg.Searches, q)
	cfg.save()
}

// mergeSearch: one list per kind out of every answer: films, series, anime, one for each
// add-on that brings something else, and adult titles on their own at the end. No title twice,
// the best match first. The answer after the last source is Home's own titles.
func mergeSearch(got [][]metaItem, srcs []searchSource, q string) []pbSection {
	type ranked struct {
		score, order int
		group        string
		it           metaItem
	}
	var all []ranked
	seen := map[string]bool{}
	var others []string
	for i, items := range got {
		var from *addonManifest
		if i < len(srcs) {
			from = srcs[i].addon
		}
		for k, it := range items {
			if key := it.Type + ":" + it.ID; seen[key] {
				continue
			} else {
				seen[key] = true
			}
			g := searchGroup(it, from)
			if g != "Movies" && g != "Series" && g != "Anime" && g != adultGroup && !containsStr(others, g) {
				others = append(others, g)
			}
			all = append(all, ranked{relevance(it.Name, q), i*1000 + k, g, it})
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score > all[j].score
		}
		return all[i].order < all[j].order
	})
	var out []pbSection
	for _, g := range append(append([]string{"Movies", "Series", "Anime"}, others...), adultGroup) {
		s := pbSection{id: "search-" + g, title: g}
		for _, r := range all {
			if r.group == g {
				s.items = append(s.items, r.it)
			}
		}
		if len(s.items) > 0 {
			out = append(out, s)
		}
	}
	return out
}

func searchGroup(it metaItem, from *addonManifest) string {
	if from != nil && from.adult() {
		return adultGroup
	}
	anime := it.Type == "anime" || from != nil && from.anime()
	for _, g := range it.Genres {
		anime = anime || strings.EqualFold(g, "anime")
	}
	for _, pre := range []string{"kitsu:", "mal:", "anilist:", "anidb:"} {
		anime = anime || strings.HasPrefix(it.ID, pre)
	}
	switch {
	case anime:
		return "Anime"
	case it.Type == "movie":
		return "Movies"
	case it.Type == "series":
		return "Series"
	case from != nil:
		return from.Name + " · " + pxKind(it)
	}
	return "More Results"
}

var browseGenres = []struct{ name, icon string }{
	{"Action", "zap"}, {"Comedy", "smile"}, {"Drama", "heart-pulse"}, {"Horror", "moon-star"}, {"Sci-Fi", "sparkles"}, {"Thriller", "activity"},
	{"Romance", "hand-heart"}, {"Animation", "wand-sparkles"}, {"Crime", "search"}, {"Documentary", "globe"}, {"Family", "sofa"}, {"Fantasy", "wand-sparkles"},
	{"Adventure", "mountain"}, {"Mystery", "brain"}, {"History", "landmark"}, {"Sport", "trophy"}, {"War", "shield"}, {"Western", "sun"}}

func hsv(h, s, v float64) (r, g, b uint32) {
	h = math.Mod(h, 1) * 6
	i := math.Floor(h)
	f := h - i
	p, q, t := v*(1-s), v*(1-s*f), v*(1-s*(1-f))
	var x, y, z float64
	switch int(i) % 6 {
	case 0:
		x, y, z = v, t, p
	case 1:
		x, y, z = q, v, p
	case 2:
		x, y, z = p, v, t
	case 3:
		x, y, z = p, q, v
	case 4:
		x, y, z = t, p, v
	default:
		x, y, z = v, p, q
	}
	return uint32(x * 255), uint32(y * 255), uint32(z * 255)
}

func (c *console) pbSearchPage() *page {
	pb := &c.pb
	cfg := pbSettingsNow()
	p := c.px("pbt:search", 6000)
	p.big("Search")
	p.field("search", "Movies, series and add-on titles", pb.query, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+80), true)
	p.y += 110
	if len([]rune(pb.query)) < 2 {
		if len(cfg.Searches) > 0 {
			p.rowTitle("Recent", false, nil)
			apTextRight(p.img, p.f.sub, p.w-pageGutter, p.y-28, pxPink, "Clear")
			p.actID("pb:recent:clear", image.Rect(p.w-220, p.y-80, p.w, p.y), func() { cfg.Searches = nil; cfg.save() })
			var pills []pxPillItem
			for _, q := range cfg.Searches {
				pills = append(pills, pxPillItem{label: clip(p.f.subSemi, q, 500), icon: "rotate-ccw", fn: func(image.Rectangle) { c.pbSearch(q) }})
			}
			p.pills("recent", pills)
			p.y += 40
		}
		p.rowTitle("Browse", false, nil)
		const cols, h, gap = 3, 184, 24
		w := (p.w - 2*pageGutter - gap*(cols-1)) / cols
		n := len(browseGenres)
		p.need(n/cols*(h+gap) + 100)
		for i, g := range browseGenres {
			r := image.Rect(pageGutter+i%cols*(w+gap), p.y+i/cols*(h+gap), pageGutter+i%cols*(w+gap)+w, p.y+i/cols*(h+gap)+h)
			hue := float64(i) / float64(n)
			r1, g1, b1 := hsv(hue, 0.62, 0.72)
			r2, g2, b2 := hsv(hue+0.06, 0.8, 0.36)
			pxGradient(p.img, r, 32, pxBlack, rgb(r1<<16|g1<<8|b1), rgb(r2<<16|g2<<8|b2))
			ink := pxWhite
			ink.A = 56
			lucideIcon(p.img, g.icon, r.Max.X-58, r.Max.Y-52, 88, ink)
			p.text(p.f.head, r.Min.X+28, r.Min.Y+56, pxWhite, g.name)
			p.actID("pb:genre:"+g.name, r, func() {
				c.pbPush(&pbNav{kind: "grid", title: g.name, pager: genrePager(g.name, "movie"), shows: genrePager(g.name, "series")})
			})
		}
		p.y += (n + cols - 1) / cols * (h + gap)
		return p.done()
	}
	if len(pb.results) == 0 {
		switch {
		case pb.searching:
			p.loading(500)
		case pb.searchErr != "":
			p.empty("globe", "Couldn't Search", pb.searchErr, "Try Again", func() { c.pbSearch(pb.query) })
		default:
			p.empty("video", "No Titles Found", "Nothing matches “"+pb.query+"”.", "Try Again", func() { c.pbSearch(pb.query) })
		}
	}
	for _, s := range pb.results {
		p.shelf(s, false)
	}
	if len(pb.results) > 0 && pb.searching {
		p.loading(100)
	}
	if len(pb.notes) > 0 && !pb.searching {
		p.note("No answer from: " + strings.Join(pb.notes, " · "))
	}
	return p.done()
}
