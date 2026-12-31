package main

import (
	"fmt"
	"image"
	"math"
	"strconv"
	"strings"
	"time"

	"margin-init/ui"
)

// A title's page (DetailView): its picture, Play, the scores, who made it, its episodes, what
// people wrote of it, and more like it. Its sources have a page of their own.

// wideArt are the wide pictures of a title, best first.
func wideArt(it metaItem) []string {
	var out []string
	poster := it.Poster // the last choice fills a wide card: the big one, or it's a blur
	for _, size := range []string{"/poster/small/", "/poster/medium/"} {
		poster = strings.Replace(poster, "metahub.space"+size, "metahub.space/poster/big/", 1)
	}
	for _, u := range []string{it.Background, metahub("background", it.ID), poster} {
		if u != "" && !containsStr(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// art draws a picture with a place of its own on the page: painted alone when it arrives.
func (p *pxPage) art(r image.Rectangle, urls []string, draw func(img *image.RGBA)) {
	draw(p.img)
	for _, u := range urls {
		if u != "" {
			p.slots = append(p.slots, coverSlot{url: u, r: r, draw: draw})
		}
	}
}

func (c *console) pbDetailPage() *page {
	d := c.pb.sel
	it := d.info()
	p := c.pxWhole(5200)
	p.hero(d, it)
	p.actions(d, it)
	about := it.Description
	if about == "" && d.scores != nil {
		about = d.scores.About
	}
	if about != "" {
		p.need(2400)
		y0 := p.y
		n := 3
		if d.allText {
			n = 0
		}
		p.y = pxLines(p.img, p.f.sub, about, pageGutter, p.y, p.w-2*pageGutter, n, rgb(0xcccccc))
		p.act(image.Rect(0, y0, p.w, p.y), func() { d.allText = !d.allText })
		p.y += 36
	}
	if imdbOf(it.ID) != "" {
		p.scores(d, it)
	}
	p.cast(d)
	if it.hasEpisodes() {
		p.episodes(d, it)
	}
	if imdbOf(it.ID) != "" && !it.hasEpisodes() {
		p.comments(d)
	}
	if len(d.similar) > 0 {
		p.rowTitle("More Like This", false, nil)
		cells := make([]pxCell, len(d.similar))
		for i, m := range d.similar {
			cells[i] = p.posterCell(m, 224, 336)
		}
		p.row("similar:"+it.ID, 336+pxPosterText, 28, cells, 252)
		p.y += 30
	}
	return p.done()
}

func (p *pxPage) hero(d *pbDetail, it metaItem) {
	c := p.c
	const top = 0
	h := min(max(int(0.56*float64(c.viewH())), 640), 1060)
	r := image.Rect(0, top, p.w, top+h)
	facts := dotted(append([]string{pxKind(it), it.ReleaseInfo}, append(append([]string{}, it.Genres[:min(len(it.Genres), 2)]...), it.Runtime)...)...)
	urls := wideArt(it)
	trailer := len(it.Trailers) > 0
	logo := metahub("logo", it.ID)
	draw := func(img *image.RGBA) {
		pxArt(img, r, 0, pxBlack, urls...)
		pxShade(img, r, [2]float64{0, 0.5}, [2]float64{0.25, 0}, [2]float64{0.45, 0}, [2]float64{0.88, 0.85}, [2]float64{1, 1})
		apTextCenter(img, pxf().footSemi, p.w/2, r.Max.Y-24, rgb(0xc4c4c6), clip(pxf().footSemi, facts, p.w-120))
		pxLogo(img, it, logo, image.Rect(p.w/2-300, r.Max.Y-270, p.w/2+300, r.Max.Y-62), false)
		pxRound(img, image.Rect(pageGutter, top+20, pageGutter+76, top+96), 38, pxBlack, 0.45)
		iconBack(img, pageGutter+28, top+58, pxWhite)
		if trailer {
			x := p.w - pageGutter - 38
			pxRound(img, image.Rect(x-38, top+20, x+38, top+96), 38, pxBlack, 0.45)
			pxClapper(img, x, top+58, pxWhite)
		}
	}
	p.art(r, append(append([]string{}, urls...), logo), draw)
	p.actID("pb:back", image.Rect(0, top, pageGutter+110, top+120), nil)
	if trailer {
		p.actID("pb:trailer", image.Rect(p.w-pageGutter-110, top, p.w, top+120), func() {
			c.pbDropWarm(d)
			c.ytPlay(ytVideo{ID: it.Trailers[0], Title: it.Name + " · Trailer"}, 0)
		})
	}
	p.header = 112 // the picture's top stays with its buttons while the page scrolls under it
	p.y = r.Max.Y + 24
}

func (p *pxPage) actions(d *pbDetail, it metaItem) {
	c := p.c
	label, can, ready, busy := c.playLabel(d)
	const h = 96
	bw := min(p.w-2*pageGutter-h-24, 840)
	x := (p.w - bw - h - 24) / 2
	r := image.Rect(x, p.y, x+bw, p.y+h)
	bg, fg := pxWhite, pxBlack
	switch {
	case ready:
		bg, fg = pxPink, pxWhite
	case !can:
		bg = rgb(0x8c8c8c)
	}
	ui.RoundRect(p.img, r, h/2, bg)
	tw := ui.TextWidth(p.f.head, label)
	cx, cy := (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2
	if busy {
		p.spinner(cx-tw/2-20, cy, 18, fg)
		cx += 20
	} else if can && !strings.HasPrefix(label, "No ") {
		pxPlay(p.img, cx-tw/2-18, cy, 16, fg)
		cx += 18
	}
	apTextCenter(p.img, p.f.head, cx, cy, fg, label)
	if can {
		p.actID("pb:quick", r, func() { c.pbPlayTap(d) })
	}
	sr := image.Rect(r.Max.X+24, p.y, r.Max.X+24+h, p.y+h)
	ui.RoundRect(p.img, sr, h/2, pxPill)
	icon := "plus"
	if pbLib.contains(it.ID) {
		icon = "check"
	}
	lucideIcon(p.img, icon, (sr.Min.X+sr.Max.X)/2, cy, 44, pxWhite)
	p.actID("pb:save", sr, func() { pbLib.toggle(it) })
	p.y = r.Max.Y + 24
	if w := d.run; w != nil && !(it.hasEpisodes() && d.episode == "") {
		p.warmBar(w)
	}
	if !it.hasEpisodes() {
		p.sourcesCard(d)
	}
	p.y += 28
}

// warmBar shows how much of the film's start is here, live.
func (p *pxPage) warmBar(w *pbWarm) {
	c := p.c
	r := image.Rect(0, p.y, p.w, p.y+64)
	ready := w.ready
	draw := func(img *image.RGBA) {
		f := pxf()
		ui.Fill(img, r, pxBlack)
		x0, x1 := pageGutter+8, p.w-pageGutter-8
		part := min(w.shown, 0.9999)
		col := pxWhite
		left, right := fmt.Sprintf("Loading %05.2f %%", math.Floor(part*10000)/100), humanBytes(w.speed)+"/s · "+strconv.Itoa(w.peers)+" peers"
		if w.peers == 1 {
			right = strings.TrimSuffix(right, "s")
		}
		if ready {
			part, col, left, right = 1, pxPink, "Ready", dotted(w.s.quality(), w.s.fileSize())
		}
		ui.RoundRect(img, image.Rect(x0, r.Min.Y, x1, r.Min.Y+8), 4, rgb(0x2e2e2e))
		if part > 0 {
			ui.RoundRect(img, image.Rect(x0, r.Min.Y, x0+max(int(float64(x1-x0)*part), 8), r.Min.Y+8), 4, col)
		}
		apText(img, f.cap, x0, r.Min.Y+44, pxGrey, left)
		apTextRight(img, f.cap, x1, r.Min.Y+44, pxGrey, right)
	}
	if ready {
		w.shown = 1
	}
	draw(p.img)
	if !ready {
		p.tick = func() bool {
			if w.over || w.ready != ready {
				return false
			}
			if was := w.shown; w.part > was {
				w.shown = min(was+max((w.part-was)*0.18, 0.0004), w.part)
			} else if w.part < was-0.02 { // another source took over
				w.shown = w.part
			}
			draw(c.page.img)
			c.pbBlit(r)
			return true
		}
	}
	p.y = r.Max.Y + 6
}

func (p *pxPage) sourcesCard(d *pbDetail) {
	c := p.c
	r := image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+96)
	cy := p.y + 48
	ui.RoundRect(p.img, r, 32, pxCard)
	lucideIcon(p.img, "list", r.Min.X+52, cy, 38, pxWhite)
	p.text(p.f.subSemi, r.Min.X+88, cy+11, pxWhite, "Sources & Downloads")
	iconChevronRight(p.img, r.Max.X-44, cy, pxDim)
	n := strconv.Itoa(len(d.matching()))
	apTextRight(p.img, p.f.sub, r.Max.X-64, cy+11, pxGrey, n)
	if d.loading > 0 {
		p.spinner(r.Max.X-96-ui.TextWidth(p.f.sub, n), cy, 14, pxWhite)
	}
	p.actID("pb:sources", r, func() { c.pbPush(&pbNav{kind: "sources", d: d}) })
	p.y = r.Max.Y
}

func (p *pxPage) scores(d *pbDetail, it metaItem) {
	const h = 176
	p.need(h + 60)
	r := image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+h)
	ui.RoundRect(p.img, r, 32, pxCard)
	pct := func(n int) string {
		if n < 0 {
			return ""
		}
		return strconv.Itoa(n) + "%"
	}
	type cell struct {
		name, value string
		col         [3]uint8
		notes       []string
	}
	cells := []cell{{name: "IMDb", value: it.IMDbRating, col: [3]uint8{0xff, 0xd6, 0x0a}}, {name: "RT Critics", col: [3]uint8{0xff, 0x45, 0x3a}},
		{name: "RT Audience", col: [3]uint8{0xff, 0x9f, 0x0a}}, {name: "Letterboxd", col: [3]uint8{0x30, 0xd1, 0x58}}}
	if s := d.scores; s != nil {
		cells[1].value, cells[2].value = pct(s.Critics), pct(s.Audience)
		if s.Letterboxd > 0 {
			cells[3].value = fmt.Sprintf("%.1f", s.Letterboxd)
		}
		if s.Ratings > 0 {
			cells[3].notes = append(cells[3].notes, shortCount(s.Ratings)+" ratings")
		}
		if s.Reviewed > 0 {
			cells[3].notes = append(cells[3].notes, shortCount(s.Reviewed)+" reviews")
		}
	}
	w := r.Dx() / 4
	for i, cl := range cells {
		cx := r.Min.X + i*w + w/2
		v, col := cl.value, pxWhite
		if v == "" {
			v, col = "–", pxDim
		}
		apTextCenter(p.img, p.f.head, cx, r.Min.Y+44, col, v)
		tw := ui.TextWidth(p.f.cap2, cl.name)
		ui.Circle(p.img, cx-tw/2-4, r.Min.Y+84, 6, rgb(uint32(cl.col[0])<<16|uint32(cl.col[1])<<8|uint32(cl.col[2])))
		apTextCenter(p.img, p.f.cap2, cx+10, r.Min.Y+84, pxGrey, cl.name)
		for k, n := range cl.notes {
			apTextCenter(p.img, p.f.cap2, cx, r.Min.Y+116+k*30, pxGrey, n)
		}
	}
	if d.scores == nil && !d.noScores {
		p.spinner(r.Max.X-24, r.Min.Y+24, 10, pxGrey)
	}
	p.y = r.Max.Y + 44
}

// pxFace draws a person's picture in a circle, or their initials.
func pxFace(img *image.RGBA, cx, cy, rad int, who person, photo string) {
	if photo == "" {
		photo = who.Photo
	}
	r := image.Rect(cx-rad, cy-rad, cx+rad, cy+rad)
	if photo != "" {
		w := 2 * rad
		h := w * 5 / 4 // a portrait's face is in its upper part
		if cv := covers.get(commonsThumb(photo), w, h); cv != nil {
			pxPut(img, r, rad, cv.SubImage(image.Rect(0, 0, w, w)).(*image.RGBA), pxBlack)
			return
		}
	}
	ui.RoundRect(img, r, rad, rgb(0x292929))
	apTextCenter(img, pxDigits(rad*2*32/100), cx, cy, pxGrey, who.initials())
}

func (p *pxPage) cast(d *pbDetail) {
	if len(d.people) == 0 {
		return
	}
	c := p.c
	p.rowTitle("Cast & Crew", false, nil)
	cells := make([]pxCell, len(d.people))
	names, roles := 1, 0
	for _, who := range d.people {
		names = max(names, min(len(wrapText(p.f.capSemi, who.Name, 188)), 2))
		if who.Role != "" {
			roles = max(roles, min(len(wrapText(p.f.cap2, who.Role, 188)), 2))
		}
	}
	h := 170 + names*pxLH(p.f.capSemi) + roles*pxLH(p.f.cap2)
	for i, who := range d.people {
		url := ""
		if who.Photo != "" {
			url = commonsThumb(who.Photo)
		}
		cells[i] = pxCell{w: 192, urls: []string{url}, tap: func() { c.pbPerson(who) }, draw: func(img *image.RGBA, x, y int) {
			f := pxf()
			pxFace(img, x+96, y+76, 76, who, "")
			yy := pxLinesCenter(img, f.capSemi, who.Name, x+96, y+166, 188, 2, pxWhite)
			if who.Role != "" {
				pxLinesCenter(img, f.cap2, who.Role, x+96, yy, 188, 2, pxGrey)
			}
		}}
	}
	p.row("cast:"+d.item.ID, h, 12, cells, 204)
	p.y += 34
}

func seasonName(n int) string {
	if n == 0 {
		return "Specials"
	}
	return "Season " + strconv.Itoa(n)
}

func (p *pxPage) episodes(d *pbDetail, it metaItem) {
	c := p.c
	switch {
	case d.asking:
		p.loading(220)
		return
	case len(it.Videos) == 0:
		text := d.metaErr
		if text == "" {
			text = "None of the installed add-ons listed this show's episodes."
		}
		p.empty("video", "No Episodes Found", text, "Try Again", func() { d.asking = true; go c.pbDetails(d) })
		return
	}
	p.need(900)
	name := seasonName(d.season)
	p.text(p.f.row, pageGutter, p.y+40, pxWhite, name)
	x := pageGutter + ui.TextWidth(p.f.row, name)
	seasons := seasonsOf(it.Videos)
	if len(seasons) > 1 {
		lucideIcon(p.img, "chevron-down", x+30, p.y+30, 30, pxGrey)
		r := image.Rect(pageGutter, p.y-8, x+56, p.y+60)
		p.actID("pb:season", r, func() {
			var items []pbMenuItem
			for _, s := range seasons {
				items = append(items, pbMenuItem{label: seasonName(s), on: s == d.season, fn: func() { c.pbSeason(d, s) }})
			}
			c.pbMenuOpen(r, 1+len(items)/12, items)
		})
	}
	p.y += 72
	eps := episodesOf(it.Videos, d.season)
	ids := make([]string, len(eps))
	for i, v := range eps {
		ids[i] = v.ID
	}
	states := pbLib.epStates(ids)
	art := wideArt(it)
	const w, ph, gap = 480, 270, 24
	cells := make([]pxCell, len(eps))
	for i, v := range eps {
		urls := append([]string{v.Thumbnail}, art[:min(len(art), 2)]...)
		st, on := states[v.ID], v.ID == d.episode
		cells[i] = pxCell{w: w, id: "pb:ep:" + v.ID, urls: urls, tap: func() {
			c.transition("push", image.Rectangle{}, func() { c.pbEpisode(d, v, false); c.showPage() })
		}, hold: func() { c.pbWatchedMenu(d, v, st.watched) }, draw: func(img *image.RGBA, x, y int) {
			f := pxf()
			r := image.Rect(x, y, x+w, y+ph)
			pxArt(img, r, 28, pxBlack, urls...)
			pxRound(img, image.Rect(x+18, y+ph-82, x+82, y+ph-18), 32, pxBlack, 0.5)
			pxPlay(img, x+52, y+ph-50, 13, pxWhite)
			if st.watched {
				ui.Circle(img, x+w-38, y+38, 22, pxWhite)
				lucideIcon(img, "check", x+w-38, y+38, 28, pxBlack)
			}
			if st.progress > 0 {
				blendRect(img, image.Rect(x, y+ph-8, x+w, y+ph), pxWhite, 0.3)
				ui.Fill(img, image.Rect(x, y+ph-8, x+int(w*min(st.progress, 1)), y+ph).Intersect(img.Rect), pxPink)
				pxCut(img, r, 28, pxBlack)
			}
			if on {
				pxRim(img, r, 28, 4, pxWhite, 1)
			}
			yy := y + ph + 34
			apText(img, f.cap2Semi, x, yy, pxGrey, clip(f.cap2Semi, dotted("EPISODE "+strconv.Itoa(v.episodeNo()), v.runtime()), w))
			title := v.name()
			if title == "" {
				title = "Episode"
			}
			apText(img, f.subSemi, x, yy+40, pxWhite, clip(f.subSemi, title, w))
			if v.Overview != "" {
				pxLines(img, f.cap, v.Overview, x, yy+54, w, 3, pxGrey)
			} else if len(v.Released) >= 10 {
				apText(img, f.cap, x, yy+80, pxGrey, v.Released[:10])
			}
		}}
	}
	id := "eps:" + it.ID
	if !d.stripInit || d.stripsAt != d.season { // begins at the one to go on with
		d.stripInit, d.stripsAt = true, d.season
		want := d.episode
		if v, ok := d.upNext(); ok && want == "" {
			want = v.ID
		}
		off := 0
		for i, v := range eps {
			if v.ID == want {
				off = i * (w + gap)
			}
		}
		c.sc.x[id] = min(off, max(2*pageGutter+len(eps)*(w+gap)-gap-p.w, 0))
	}
	p.row(id, ph+90+3*pxLH(p.f.cap), gap, cells, w+gap)
	p.y += 34
}

// pbWatchedMenu: an episode held.
func (c *console) pbWatchedMenu(d *pbDetail, v metaVideo, watched bool) {
	show := d.info().ID
	first := pbMenuItem{label: "Mark as Watched", icon: "circle-check", fn: func() { pbLib.setWatched(true, []string{v.ID}, show) }}
	if watched {
		first = pbMenuItem{label: "Mark as Not Watched", icon: "x", fn: func() { pbLib.setWatched(false, []string{v.ID}, show) }}
	}
	c.pbMenuOpen(c.pb.holdAt, 1, []pbMenuItem{first, {label: "Watched Up to Here", icon: "list-checks", fn: func() {
		var ids []string
		for _, e := range d.ordered() {
			ids = append(ids, e.ID)
			if e.ID == v.ID {
				break
			}
		}
		if !containsStr(ids, v.ID) {
			ids = []string{v.ID}
		}
		pbLib.setWatched(true, ids, show)
	}}})
}

// review draws one comment and gives the y under it.
func (p *pxPage) review(d *pbDetail, rv filmReview, x, y, w, lines int) int {
	f := p.f
	name := clip(f.subSemi, rv.Author, w/2)
	p.text(f.subSemi, x, y+34, pxWhite, name)
	p.text(f.cap, x+ui.TextWidth(f.subSemi, name)+14, y+33, pxGreen, rv.Stars)
	n := shortCount(rv.Likes)
	apTextRight(p.img, f.cap, x+w, y+33, pxGrey, n)
	pxHeart(p.img, x+w-ui.TextWidth(f.cap, n)-20, y+25, 11, pxGrey)
	y += 50
	if rv.Spoiler && !d.spoilers[rv.ID] {
		p.text(f.foot, x, y+32, pxPink, "May contain spoilers · Show")
		p.act(image.Rect(x, y, x+w, y+50), func() {
			if d.spoilers == nil {
				d.spoilers = map[string]bool{}
			}
			d.spoilers[rv.ID] = true
		})
		return y + 50
	}
	return pxLines(p.img, f.sub, rv.Text, x, y, w, lines, rgb(0xe6e6e6))
}

func (p *pxPage) comments(d *pbDetail) {
	c := p.c
	p.rowTitle("Letterboxd Comments", true, func() { c.pbPush(&pbNav{kind: "reviews", d: d}) })
	switch {
	case d.scores != nil && len(d.scores.Reviews) > 0:
		for _, rv := range d.scores.Reviews[:min(len(d.scores.Reviews), 3)] {
			p.need(900)
			// Drawn twice: its height is known once it's written.
			y0, nb := p.y, len(p.buttons)
			x, w := pageGutter+28, p.w-2*pageGutter-56
			end := p.review(d, rv, x, y0+18, w, 5)
			r := image.Rect(pageGutter, y0, p.w-pageGutter, end+22)
			p.buttons = p.buttons[:nb]
			ui.Fill(p.img, r, pxBlack)
			ui.RoundRect(p.img, r, 32, pxCard)
			p.review(d, rv, x, y0+18, w, 5)
			p.y = r.Max.Y + 24
		}
	case d.scores == nil && !d.noScores:
		p.loading(140)
	default:
		p.note("No Letterboxd comments found.")
	}
	p.y += 20
}

func (c *console) pbReviewsPage(d *pbDetail) *page {
	p := c.px("", 4000)
	p.nav("Letterboxd Comments")
	it := d.info()
	switch {
	case d.scores != nil && len(d.scores.Reviews) > 0:
		for i, rv := range d.scores.Reviews {
			p.need(2600)
			if i > 0 {
				ui.Fill(p.img, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+1), pxLine)
				p.y += 16
			}
			p.y = p.review(d, rv, pageGutter, p.y, p.w-2*pageGutter, 0) + 22
			if p.y > pbPageTall {
				break
			}
		}
	case d.scores == nil && !d.noScores:
		p.loading(400)
	case it.Type == "series":
		p.empty("message", "No Comments", "Letterboxd is for films: it has no comments on series.", "", nil)
	default:
		p.empty("message", "No Comments", "No Letterboxd comments found for this film.", "", nil)
	}
	return p.done()
}

// --- the sources ----------------------------------------------------------------------------------

func (c *console) pbSourcesPage(d *pbDetail) *page {
	p := c.px("", 6000)
	cfg := pbSettingsNow()
	title := "Sources"
	if v, ok := d.episodeNow(); ok {
		title = v.label()
	}
	p.nav(title)
	id := d.episode
	if id == "" {
		id = d.item.ID
	}
	if dl, ok := pbCopy(id); ok {
		p.groupHeader("On This Device")
		p.group([]pxLineItem{{id: "pb:copy", label: "Play the Downloaded Copy", icon: "play", fn: func() { c.pbPlayCopy(d, dl) }}})
		p.y += 24
	}
	on := tagSet(cfg.SourceTags)
	var chips []pxPillItem
	for _, ch := range sourceChoices {
		chips = append(chips, pxPillItem{id: "pb:tag:" + ch.tag, label: ch.title, on: on[ch.tag], fn: func(image.Rectangle) {
			cfg.SourceTags = toggledTag(ch.tag, cfg.SourceTags)
			cfg.save()
			c.pbChose(d)
		}})
	}
	p.pills("srctags", chips)
	p.y += 20
	how := cfg.SourceSort
	if how == "" {
		how = streamSorts[0]
	}
	line := image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+100)
	p.group([]pxLineItem{{id: "pb:srcsort", label: "Sort by", value: how + "  ⌄", fn: func() {
		var items []pbMenuItem
		for _, s := range streamSorts {
			items = append(items, pbMenuItem{label: s, on: s == how, fn: func() { cfg.SourceSort = s; cfg.save(); c.pbChose(d) }})
		}
		c.pbMenuOpen(image.Rect(line.Max.X-340, line.Min.Y, line.Max.X, line.Max.Y), 1, items)
	}}})
	p.groupFooter("Your choices are kept for every title, and Play follows them.")
	shown, all := d.matching(), d.playable()
	index := make(map[*addonStream]int, len(d.streams))
	var odd []*addonStream
	for i, s := range d.streams {
		index[s] = i
		if s.playableURL() == "" && !s.isTorrent() {
			odd = append(odd, s)
		}
	}
	head := fmt.Sprintf("Sources (%d)", len(all))
	if len(shown) != len(all) {
		head = fmt.Sprintf("Sources (%d of %d)", len(shown), len(all))
	}
	p.groupHeader(head)
	if d.loading > 0 {
		p.spinner(p.w-pageGutter-30, p.y-26, 14, pxGrey)
	}
	switch {
	case len(all) == 0 && d.loading > 0:
		p.loading(200)
		apTextCenter(p.img, p.f.sub, p.w/2, p.y-20, pxGrey, "Finding sources…")
		p.y += 30
	case len(all) == 0:
		p.empty("play", "No Sources", c.sourcesProblem(d, len(odd)), "Try Again", func() { c.pbLoadSources(d, id) })
	case len(shown) == 0:
		text := fmt.Sprintf("None of the %d sources fits your filters.", len(all))
		if d.loading > 0 {
			text = "Nothing fits your filters yet."
		}
		p.y = pxLinesCenter(p.img, p.f.sub, text, p.w/2, p.y+20, p.w-200, 2, pxGrey) + 24
		p.button("Clear Filters", p.w/2, pxPill, pxPink, func() { cfg.SourceTags = ""; cfg.save(); c.pbChose(d) })
	}
	limit := max(d.limit, 25)
	for i, s := range shown {
		if i >= limit {
			break
		}
		p.sourceRow(d, s, index[s])
	}
	if left := len(shown) - limit; left > 0 {
		p.y += 10
		p.button(fmt.Sprintf("Show More (%d left)", left), p.w/2, pxPill, pxWhite, func() { d.limit = limit + 25 })
	}
	if len(all) > 0 && len(d.trouble) > 0 && d.loading == 0 { // an add-on that gave nothing says why
		p.y += 10
		p.note(strings.Join(d.trouble, "\n"))
	}
	if len(odd) > 0 {
		p.y += 20
		p.group([]pxLineItem{{id: "pb:unsupp", label: fmt.Sprintf("Unavailable sources (%d)", len(odd)), opens: !d.unsupp, fn: func() { d.unsupp = !d.unsupp }}})
		if d.unsupp {
			for _, s := range odd[:min(len(odd), 40)] {
				p.need(140)
				p.y += 14
				p.y = pxLines(p.img, p.f.cap, strings.Join(strings.Fields(s.Name+" "+s.title()), " "), pageGutter+30, p.y, p.w-2*pageGutter-60, 2, pxWhite)
				p.text(p.f.cap2, pageGutter+30, p.y+20, pxGrey, s.status())
				p.y += 34
			}
		}
	}
	return p.done()
}

// pbChose: other choices, so another source is the best one now. Caller holds drawMu.
func (c *console) pbChose(d *pbDetail) {
	d.limit = 25
	c.pbDropWarm(d)
	c.pbWarmUp(d)
}

// sourceWords is a source's text on one line, without the little pictures (the fonts here have
// none) and what they stand before: its seeders and size are written under it.
func sourceWords(s string) string {
	if i := strings.IndexAny(s, "👤💾🌱"); i > 0 && strings.TrimSpace(s[:i]) != "" {
		s = s[:i]
	}
	s = strings.Map(func(r rune) rune {
		if r >= 0x1f000 || r >= 0x2600 && r < 0x2c00 || r == 0xfe0f || r == 0x200d {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func (p *pxPage) sourceRow(d *pbDetail, s *addonStream, n int) {
	c := p.c
	p.need(330)
	f, y0 := p.f, p.y
	x0, x1 := pageGutter, p.w-pageGutter
	idx := strconv.Itoa(n)
	ui.Fill(p.img, image.Rect(x0+120, y0, x1, y0+1), pxLine)
	q := s.quality()
	if q == "Auto" || q == "" {
		q = "?"
	}
	qr := image.Rect(x0, y0+22, x0+100, y0+74)
	ui.RoundRect(p.img, qr, 14, rgb(0x242424))
	apTextCenter(p.img, f.capSemi, x0+50, y0+48, pxWhite, q)
	text := s.title()
	if text == "" {
		text = s.Name
	}
	if text == "" {
		text = "Source"
	}
	x := x0 + 124
	y := pxLines(p.img, f.sub, sourceWords(text), x, y0+16, x1-110-x, 3, pxWhite)
	kind := "Torrent"
	if s.playableURL() != "" {
		kind = "Web"
	}
	facts := dotted(kind, s.codec(), s.dynamicRange(), s.fileSize())
	if s.heavy() {
		facts += " · heavy for this tablet"
	}
	p.text(f.cap, x, y+30, pxGrey, facts)
	if n := s.seeders(); n >= 0 {
		col := pxOrange
		if n >= 20 {
			col = pxGreen
		}
		fx := x + ui.TextWidth(f.cap, facts) + 26
		ui.Circle(p.img, fx+6, y+17, 5, col)
		pxRound(p.img, image.Rect(fx-3, y+23, fx+15, y+33), 5, col, 1)
		p.text(f.cap, fx+24, y+30, col, strconv.Itoa(n))
	}
	y += 42
	icon, col, act := "download", pxPink, "pb:dl:"+idx
	line, bad := "", ""
	if s.playableURL() != "" {
		if dl := c.pb.httpDL[s.key()]; dl != nil {
			line, _ = dl.line()
			if dl.running() {
				icon, col, act = "x", pxGrey, "pb:stop:"+idx
			}
		}
	} else if j := engine.jobFor(s.key()); j != nil {
		if st := engine.shownStatus(j); j.download {
			line = torrentLine(st, true)
			switch st.State {
			case "saved":
				icon, act = "circle-check", ""
			case "failed":
				bad, line = st.Err, ""
			case "stopped":
				line = ""
			default:
				icon, col, act = "x", pxGrey, "pb:stop:"+idx
			}
		}
	}
	if e := d.errs[s.key()]; e != "" {
		bad = e
	}
	if line != "" {
		p.text(f.cap, x, y+28, pxPink, clip(f.cap, line, x1-110-x))
		y += 38
	}
	if bad != "" {
		y = pxLines(p.img, f.cap, bad, x, y, x1-110-x, 2, pxOrange)
	}
	p.y = max(y+18, y0+100)
	cy := (y0 + p.y) / 2
	ui.Circle(p.img, x1-40, cy, 38, pxPill)
	lucideIcon(p.img, icon, x1-40, cy, 36, col)
	if act != "" {
		p.buttons = append(p.buttons, button{act, image.Rect(x1-100, y0, p.w, p.y)})
	}
	p.buttons = append(p.buttons, button{"pb:play:" + idx, image.Rect(0, y0, x1-100, p.y)})
}

// --- a person ---------------------------------------------------------------------------------------

func (c *console) pbPerson(who person) {
	n := &pbNav{kind: "person", who: who}
	c.pbPush(n)
	c.pbPersonLoad(n)
}

func (c *console) pbPersonLoad(n *pbNav) {
	n.err = ""
	go func() {
		ctx, cancel := contextFor(60 * time.Second)
		defer cancel()
		w, err := people.work(ctx, n.who)
		drawMu.Lock()
		defer drawMu.Unlock()
		if err != nil {
			n.err = "Couldn't load: " + shortErr(err)
			c.pbRedraw()
			return
		}
		want := "Acting" // what they are here for first
		for _, r := range [][2]string{{"Director", "Directing"}, {"Creator", "Created"}, {"Writer", "Writing"}} {
			if strings.HasPrefix(n.who.Role, r[0]) {
				want = r[1]
			}
		}
		for _, name := range append([]string{want}, partNames...) {
			for _, pt := range w.parts {
				if n.part == "" && pt.name == name && len(pt.items) > 0 {
					n.part = name
				}
			}
		}
		n.work = w
		c.pbRedraw()
	}()
}

func (c *console) pbPersonPage(n *pbNav) *page {
	p := c.px("", 4000)
	p.nav(n.who.Name)
	photo, life, about := "", "", ""
	if w := n.work; w != nil {
		photo, life, about = w.photo, w.life, w.about
	}
	face := photo
	if n.who.Photo != "" {
		face = n.who.Photo
	}
	fr := image.Rect(pageGutter, p.y, pageGutter+208, p.y+208)
	url := ""
	if face != "" {
		url = commonsThumb(face)
	}
	p.art(fr, []string{url}, func(img *image.RGBA) { pxFace(img, fr.Min.X+104, fr.Min.Y+104, 104, n.who, face) })
	x := fr.Max.X + 34
	p.text(p.f.title, x, p.y+104, pxWhite, clip(p.f.title, n.who.Name, p.w-x-pageGutter))
	if life != "" {
		p.text(p.f.sub, x, p.y+150, pxGrey, clip(p.f.sub, life, p.w-x-pageGutter))
	}
	p.y = fr.Max.Y + 34
	if about != "" {
		p.need(2400)
		y0, lines := p.y, 4
		if n.all {
			lines = 0
		}
		p.y = pxLines(p.img, p.f.sub, about, pageGutter, p.y, p.w-2*pageGutter, lines, rgb(0xcccccc))
		p.act(image.Rect(0, y0, p.w, p.y), func() { n.all = !n.all })
		p.y += 34
	}
	switch {
	case n.err != "":
		p.y = pxLinesCenter(p.img, p.f.sub, n.err, p.w/2, p.y+40, p.w-200, 4, pxGrey) + 24
		p.button("Try Again", p.w/2, pxPill, pxPink, func() { c.pbPersonLoad(n) })
	case n.work == nil:
		p.loading(260)
	case n.part == "":
		p.y = pxLinesCenter(p.img, p.f.sub, "No films or series found.", p.w/2, p.y+80, p.w-200, 2, pxGrey)
	default:
		var pills []pxPillItem
		var items []metaItem
		for _, pt := range n.work.parts {
			if len(pt.items) == 0 {
				continue
			}
			if pt.name == n.part {
				items = pt.items
			}
			pills = append(pills, pxPillItem{label: pt.name + " " + strconv.Itoa(len(pt.items)), on: pt.name == n.part, fn: func(image.Rectangle) { n.part = pt.name }})
		}
		order := "Best Known"
		if n.newest {
			order = "Newest"
			items = newestFirst(items)
		}
		pills = append(pills, pxPillItem{label: order, icon: "arrow-up-down", fn: func(image.Rectangle) { n.newest = !n.newest }})
		p.pills("parts", pills)
		p.y += 30
		const most = 48 // three to a row, about ten screens' worth of memory
		p.grid(items[:min(len(items), most)], 4, func(m metaItem) string { return m.ReleaseInfo }, c.pbShow)
	}
	return p.done()
}
