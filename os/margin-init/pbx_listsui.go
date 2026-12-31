package main

import (
	"context"
	"fmt"
	"image"
	"net/url"
	"strconv"
	"strings"
	"time"

	"margin-init/ui"
)

// The Lists tab (ListsView): a member's own lists, watchlist and latest films, the lists kept,
// the famous ones, and any list by its name.

// pbConnect reads the member's lists. Caller holds drawMu.
func (c *console) pbConnect(name string) {
	pb := &c.pb
	if name == "" || pb.lbAsking {
		return
	}
	pb.lbAsking, pb.lbAsked, pb.lbProblem = true, true, ""
	go func() {
		ctx, cancel := contextFor(60 * time.Second)
		defer cancel()
		problem := filmLists.connect(ctx, name)
		drawMu.Lock()
		defer drawMu.Unlock()
		pb.lbAsking, pb.lbProblem = false, problem
		cfg := pbSettingsNow()
		if problem == "" && cfg.LBName != name {
			cfg.LBName = name
			cfg.save()
			c.toastMsg("Connected to Letterboxd")
		}
		c.pbRedraw()
	}()
}

func (c *console) pbConnectTyped() {
	name := letterboxdName(c.pb.lbName)
	if name == "" {
		c.pb.lbProblem = "That isn't a Letterboxd name. It's the last part of your profile's address."
		return
	}
	c.pbConnect(name)
}

func (c *console) pbOpenList(l filmList) {
	c.pbPush(&pbNav{kind: "list", title: l.Title, list: l, pager: &pbPager{next: listPager(l)}})
}

// listPager reads a list a page at a time.
func listPager(l filmList) func(context.Context, []metaItem) ([]metaItem, bool, error) {
	n := 1
	return func(ctx context.Context, _ []metaItem) ([]metaItem, bool, error) {
		got, more, err := listPage(ctx, l, n)
		if err != nil {
			return nil, false, err
		}
		n++
		var out []metaItem
		for _, t := range got {
			out = append(out, t.item())
		}
		return out, !more, nil
	}
}

func (c *console) pbListPage(n *pbNav) *page {
	p := c.px("", 9000)
	l := n.list
	title := l.Title
	if title == "" {
		title = "List"
	}
	p.nav(title)
	r := image.Rect(p.w-pageGutter-76, marginTabsH+12, p.w-pageGutter, marginTabsH+88)
	ui.RoundRect(p.img, r, 38, pxCard)
	col := pxWhite
	if filmLists.isAdded(l) {
		col = pxPink
	}
	iconBookmark(p.img, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, col, filmLists.isAdded(l))
	p.actID("pb:keep", r.Inset(-16), func() {
		filmLists.toggle(l)
		if filmLists.isAdded(l) {
			c.toastMsg("Kept in Lists")
		}
	})
	if n.pager.err != "" {
		n.pager.err = strings.Replace(n.pager.err, "Couldn't load:", "Couldn't load this list:", 1)
	}
	p.pagerGrid(n.pager, "This list is empty or private.")
	return p.done()
}

// listFind looks a list up by name: the ones known here at once, then MDBList's. Caller holds
// drawMu.
func (c *console) listFind(q string) {
	pb := &c.pb
	q = strings.TrimSpace(q)
	pb.listFind, pb.listFound, pb.listErr, pb.listBusy = q, nil, "", false
	c.setScroll(modePlaybox, 0)
	key := pbSettingsNow().MDBKey
	if len([]rune(q)) < 2 || key == "" {
		return
	}
	pb.listBusy = true
	go func() {
		ctx, cancel := contextFor(30 * time.Second)
		defer cancel()
		got, err := mdblistSearch(ctx, q, key)
		drawMu.Lock()
		defer drawMu.Unlock()
		if pb.listFind != q {
			return
		}
		pb.listBusy, pb.listFound = false, got
		if err != nil {
			pb.listErr = "MDBList: " + shortErr(err)
		}
		c.pbLater()
	}()
}

func (p *pxPage) listTiles(lists []filmList) {
	c := p.c
	const cols, gapX, gapY, h = 3, 28, 40, 236
	w := (p.w - 2*pageGutter - gapX*(cols-1)) / cols
	rowH := h + 90 + gapY
	p.need((len(lists)+cols-1)/cols*rowH + 40)
	for i, l := range lists {
		x, y := pageGutter+i%cols*(w+gapX), p.y+i/cols*rowH
		r := image.Rect(x, y, x+w, y+h)
		posters := l.Posters[:min(len(l.Posters), 3)]
		p.art(r, posters, func(img *image.RGBA) {
			if len(posters) == 0 {
				pxGradient(img, r, 28, pxBlack, rgb(0x3a3a3c), rgb(0x1c1c1e))
				lucideIcon(img, "list", (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, 64, pxGrey)
				return
			}
			n := len(posters)
			for k, u := range posters {
				pxArt(img, image.Rect(r.Min.X+k*w/n, r.Min.Y, r.Min.X+(k+1)*w/n, r.Max.Y), 0, pxBlack, u)
			}
			pxCut(img, r, 28, pxBlack)
		})
		p.text(p.f.subSemi, x, y+h+38, pxWhite, clip(p.f.subSemi, l.Title, w))
		fx := x
		if l.Likes > 0 {
			pxHeart(p.img, fx+10, y+h+62, 10, pxPink)
			s := shortCount(l.Likes)
			p.text(p.f.cap2, fx+26, y+h+70, pxPink, s)
			fx += 38 + ui.TextWidth(p.f.cap2, s)
		}
		sub := l.Owner
		if l.Count > 0 {
			sub = dotted(strconv.Itoa(l.Count)+" titles", l.Owner)
		}
		p.text(p.f.cap2, fx, y+h+70, pxGrey, clip(p.f.cap2, sub, x+w-fx))
		id := p.act(image.Rect(x, y, x+w, y+h+86), func() { c.pbOpenList(l) })
		p.holds[id] = func() {
			it := pbMenuItem{label: "Keep", icon: "plus", fn: func() { filmLists.toggle(l) }}
			if filmLists.isAdded(l) {
				it.label, it.icon = "Remove from Kept", "x"
			}
			c.pbMenuOpen(c.pb.holdAt, 1, []pbMenuItem{it})
		}
	}
	p.y += (len(lists)+cols-1)/cols*rowH + 10
}

func (c *console) pbListsPage() *page {
	pb := &c.pb
	cfg := pbSettingsNow()
	if homeLoads && cfg.LBName != "" && !pb.lbAsked {
		c.pbConnect(cfg.LBName)
	}
	now := filmLists.now()
	if homeLoads && now.stale && !now.loading && time.Since(pb.famousAt) > 5*time.Minute {
		pb.famousAt = time.Now()
		go func() {
			ctx, cancel := contextFor(60 * time.Second)
			defer cancel()
			filmLists.loadFamous(ctx)
			drawMu.Lock()
			defer drawMu.Unlock()
			if pb.view == "lists" {
				c.pbLater()
			}
		}()
	}
	p := c.px("pbt:lists", 6000)
	p.big("Lists")
	p.field("listfind", "Search lists by name", pb.listFind, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+80), true)
	p.y += 116
	if pb.listFind != "" {
		p.listResults(now)
		return p.done()
	}
	if cfg.LBName == "" {
		p.letterboxdCard()
	} else {
		p.rowTitle("Letterboxd · "+cfg.LBName, false, nil)
		if pb.lbAsking && len(now.mine) == 0 {
			p.loading(160)
		}
		p.listTiles(append([]filmList{watchlistOf(cfg.LBName)}, now.mine...))
		if pb.lbProblem != "" {
			p.note(pb.lbProblem)
		}
		if len(now.recent) > 0 {
			p.rowTitle("Logged Lately", false, nil)
			var cells []pxCell
			for _, t := range now.recent {
				cells = append(cells, p.posterCell(t.item(), 208, 312))
			}
			p.row("logged", 312+pxPosterText, 24, cells, 232)
			p.y += 30
		}
	}
	if len(now.added) > 0 {
		p.rowTitle("Kept", false, nil)
		p.listTiles(now.added)
	}
	p.rowTitle("Famous Lists", false, nil)
	p.listTiles(append(append([]filmList{}, officialLists...), now.famous...))
	if now.loading && len(now.famous) == 0 {
		p.loading(160)
	}
	if now.problem != "" {
		p.note(now.problem)
	}
	return p.done()
}

func (p *pxPage) letterboxdCard() {
	c := p.c
	const h = 372
	r := image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+h)
	pxGradient(p.img, r, 40, pxBlack, rgb(0xff5740), rgb(0xd61c5c), rgb(0x4a1278))
	x := r.Min.X + 40
	p.text(p.f.cap2Semi, x, p.y+60, rgb(0xffdcd8), "LETTERBOXD")
	p.text(p.f.title, x, p.y+122, pxWhite, "See Your Watchlist Here")
	pxLines(p.img, p.f.sub, "Connect your Letterboxd name to bring your lists, watchlist and latest films.", x, p.y+146, r.Dx()-80, 3, rgb(0xf4e4ea))
	br := image.Rect(x, r.Max.Y-112, x+230, r.Max.Y-36)
	ui.RoundRect(p.img, br, 38, pxWhite)
	apTextCenter(p.img, p.f.subSemi, (br.Min.X+br.Max.X)/2, (br.Min.Y+br.Max.Y)/2, pxBlack, "Connect")
	p.actID("pb:lbopen", r, func() { c.pbPush(&pbNav{kind: "letterboxd"}) })
	p.y = r.Max.Y + 44
}

func (p *pxPage) listResults(now listsNow) {
	c, pb := p.c, &p.c.pb
	q := pb.listFind
	p.group([]pxLineItem{{id: "pb:lbpeople", icon: "globe", label: "People's lists on Letterboxd for “" + q + "”", opens: true, fn: func() {
		c.setMode(modeBrowser)
		c.brGo("https://letterboxd.com/search/lists/" + url.PathEscape(q) + "/")
	}}})
	p.groupFooter("Opens Letterboxd's own search in the Browser tab.")
	seen := map[string]bool{}
	var found []filmList
	add := func(ls []filmList, all bool) {
		for _, l := range ls {
			if !seen[l.key()] && (all || strings.Contains(strings.ToLower(l.Title+" "+l.Owner), strings.ToLower(q))) {
				seen[l.key()] = true
				found = append(found, l)
			}
		}
	}
	add(now.added, false)
	add(now.mine, false)
	add(officialLists, false)
	add(now.famous, false)
	add(pb.listFound, true)
	p.rowTitle("Lists", false, nil)
	if len(found) > 0 {
		p.listTiles(found)
	}
	switch {
	case pb.listBusy:
		p.loading(140)
	case pb.listErr != "":
		p.note(pb.listErr)
	case len(found) == 0:
		p.note("No list with this name.")
	}
	if pbSettingsNow().MDBKey == "" {
		p.note("Looks through the famous lists. With your free MDBList key in Settings, it searches every public list there.")
	}
}

// pbLetterboxdPage: the member's name and the key for MDBList's search.
func (c *console) pbLetterboxdPage() *page {
	pb := &c.pb
	cfg := pbSettingsNow()
	p := c.px("", 2400)
	p.nav("Letterboxd & Lists")
	p.groupHeader("Letterboxd")
	if cfg.LBName != "" {
		p.group([]pxLineItem{{label: "Connected as", value: cfg.LBName}, {id: "pb:lbforget", label: "Disconnect", col: pxRed, fn: func() {
			cfg.LBName, pb.lbName, pb.lbAsked = "", "", false
			cfg.save()
			filmLists.forgetMember()
		}}})
	} else {
		p.field("lbname", "Your Letterboxd name", pb.lbName, image.Rect(pageGutter, p.y, p.w-pageGutter-250, p.y+84), false)
		label := "Connect"
		if pb.lbAsking {
			label = "Connecting…"
		}
		r := image.Rect(p.w-pageGutter-226, p.y, p.w-pageGutter, p.y+84)
		ui.RoundRect(p.img, r, 42, pxPink)
		apTextCenter(p.img, p.f.subSemi, (r.Min.X+r.Max.X)/2, p.y+42, pxWhite, label)
		p.actID("pb:lbconnect", r, c.pbConnectTyped)
		p.y += 96
	}
	if pb.lbProblem != "" {
		p.y = pxLines(p.img, p.f.cap, pb.lbProblem, pageGutter+30, p.y+14, p.w-2*pageGutter-60, 3, pxOrange) + 6
	}
	p.groupFooter("Your watchlist, lists and latest films then show in the Lists tab. Only what's public on your profile can be read; Playbox never asks for your password.")
	p.groupHeader("List search")
	p.field("mdbkey", "MDBList key (optional)", cfg.MDBKey, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+84), false)
	p.y += 96
	p.groupFooter("Lets the Lists tab search every public MDBList list by name. It stays on this tablet and is only sent to MDBList.")
	return p.done()
}

// contextFor is a deadline for something asked in the background.
func contextFor(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

// --- the library -------------------------------------------------------------------------------

func (c *console) pbLibraryPage() *page {
	pb := &c.pb
	saved, _, _ := pbLib.lists()
	p := c.px("pbt:library", 6000)
	p.big("Library")
	p.continueRow("library")
	ready, coming := len(pbLib.downloads()), len(engine.downloadsRunning())
	for _, d := range pb.httpDL {
		if d.running() {
			coming++
		}
	}
	var words []string
	if ready > 0 {
		words = append(words, fmt.Sprintf("%d ready to watch offline", ready))
	}
	if coming > 0 {
		words = append(words, fmt.Sprintf("%d on the way", coming))
	}
	line := strings.Join(words, " · ")
	if line == "" {
		line = "Watch without internet"
	}
	r := image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+140)
	cy := p.y + 70
	ui.RoundRect(p.img, r, 36, pxCard)
	ui.Circle(p.img, r.Min.X+76, cy, 42, rgb(0x3a1420))
	lucideIcon(p.img, "arrow-down-to-line", r.Min.X+76, cy, 42, pxPink)
	p.text(p.f.head, r.Min.X+146, cy-6, pxWhite, "Downloads")
	p.text(p.f.cap, r.Min.X+146, cy+34, pxGrey, line)
	iconChevronRight(p.img, r.Max.X-44, cy, pxDim)
	p.buttons = append(p.buttons, button{"pbt:downloads", r})
	p.y = r.Max.Y + 50
	p.rowTitle("Saved", false, nil)
	if len(saved) == 0 {
		p.empty("plus", "Nothing Saved Yet", "Tap + on a movie or series to keep it here.", "", nil)
		return p.done()
	}
	kinds := []string{"", "movie", "series"}
	on := 0
	for i, k := range kinds {
		if k == pb.libKind {
			on = i
		}
	}
	p.choice([]string{"All", "Movies", "Series"}, on, func(i int) { pb.libKind = kinds[i] })
	var items []metaItem
	for _, e := range saved {
		if pb.libKind == "" || e.Type == pb.libKind {
			items = append(items, e.item())
		}
	}
	if len(items) == 0 {
		p.note("None saved.")
	}
	g := &pb.savedPager
	g.items, g.ended = items, true
	p.pagerGrid(g, "None Saved")
	return p.done()
}
