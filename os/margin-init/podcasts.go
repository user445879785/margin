package main

import (
	"context"
	"fmt"
	"image"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"margin-init/ui"
)

// Playbox > Podcasts (2026-12-03, batch 4): search Apple's directory, follow shows, New
// Episodes (listed, not downloaded by themselves), a show's page (speed and skip intro of its
// own), an episode's page (play, download, Up Next, chapters, played). Audio episodes play in
// the background (listen.go); video episodes in the player.

type pcUI struct {
	query     string
	results   []pcShow
	searching bool
	searchErr string
	show      string     // a show's page (its feed)
	showMeta  pcShow     // as it was tapped (before its feed is read)
	ep        *pcEpisode // an episode's page
	shows     []pcShow   // the shows on the page, by button number
	eps       []pcEpisode
	loading   map[string]bool
	errs      map[string]string
	gets      map[string]*httpDownload // downloads, by episode key
	refreshAt time.Time                // followed feeds last read
	limit     int                      // episodes shown on a show's page
	tab       string                   // "" (For You) or "mine"
	backY     int
}

func (c *console) pcShowID(s pcShow) string {
	c.pc.shows = append(c.pc.shows, s)
	return "pb:pc:s:" + strconv.Itoa(len(c.pc.shows)-1)
}

func (c *console) pcEpID(e pcEpisode) string {
	c.pc.eps = append(c.pc.eps, e)
	return strconv.Itoa(len(c.pc.eps) - 1)
}

// pcRefresh reads the followed shows' feeds again, one at a time, when older than 30 min.
// Caller holds drawMu.
func (c *console) pcRefresh() {
	if c.pc.loading == nil {
		c.pc.loading, c.pc.errs = map[string]bool{}, map[string]string{}
	}
	if c.pc.loading["refresh"] || time.Since(c.pc.refreshAt) < 30*time.Minute {
		return
	}
	var feeds []string
	pcData.do(func() {
		for _, s := range pcData.Shows {
			feeds = append(feeds, s.Feed)
		}
	})
	if len(feeds) == 0 {
		return
	}
	c.pc.loading["refresh"], c.pc.refreshAt = true, time.Now()
	go func() {
		got := 0
		for _, f := range feeds {
			if _, _, stale := pcFeed(f, 30*time.Minute); !stale {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			_, err := pcFetchFeed(ctx, f)
			cancel()
			if err != nil {
				log.Printf("podcasts: %s: %v", f, err)
			} else {
				got++
			}
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		delete(c.pc.loading, "refresh")
		if got > 0 && c.pb.view == "podcasts" {
			c.pbRedrawSoon()
		}
	}()
}

// pcPage is the Podcasts tab: an episode, a show, or the tab's own page.
func (c *console) pcPage() *page {
	c.pc.shows, c.pc.eps = nil, nil
	if c.pc.loading == nil {
		c.pc.loading, c.pc.errs = map[string]bool{}, map[string]string{}
	}
	if c.pc.ep != nil {
		return c.pcEpisodePage()
	}
	if c.pc.show != "" {
		return c.pcShowPage()
	}
	c.pcRefresh()
	f := apple()
	w, mx := c.s.W, pageGutter
	var shows []pcShow
	pcData.do(func() { shows = append(shows, pcData.Shows...) })
	news := pcData.newEpisodes(30)
	var files []pcFile
	pcData.do(func() {
		for _, fl := range pcData.Files {
			files = append(files, fl)
		}
	})
	h := marginTabsH + 1100 + len(c.pc.results)*200 + len(news)*170 + len(files)*170 + (len(pcGenres)+6)*480 + 600
	img := canvas(w, max(h, c.viewH()))
	ui.Fill(img, img.Rect, apBG)
	p := &page{img: img}
	c.booksTabs(p, "pbt:podcasts")
	y := marginTabsH + 20
	apText(img, f.largeTitle, mx, y+80, apLabel, "Podcasts")
	y += 110
	c.pbField(p, "pcsearch", "Search all podcasts", c.pc.query, image.Rect(mx, y, w-mx, y+90), true)
	if c.pc.query != "" && !(c.pb.typing && c.pb.field == "pcsearch") {
		apTextRight(img, f.body, w-mx-30, y+60, apBlue, "Clear")
		p.buttons = append([]button{{"pb:pc:clear", image.Rect(w-mx-200, y, w-mx, y+90)}}, p.buttons...)
	}
	y += 130
	c.pcDownloadRows(p, &y)
	if c.pc.query != "" {
		switch {
		case c.pc.searching && len(c.pc.results) == 0:
			apText(img, f.body, mx, y+50, apSecondary, "Searching…")
		case c.pc.searchErr != "":
			apText(img, f.title, mx, y+60, apLabel, "Couldn't Search")
			drawParagraphs(img, f.callout, c.pc.searchErr, mx, y+100, w-2*mx, 44, y+300, apSecondary)
		case len(c.pc.results) == 0:
			apText(img, f.body, mx, y+50, apSecondary, "No podcasts found.")
		}
		for _, s := range c.pc.results {
			y = c.pcShowRow(p, s, y)
		}
		return p
	}
	tab := c.pc.tab
	if tab == "" {
		tab = "foryou"
	}
	segmented(p, image.Rect(mx, y, w-mx, y+76), []string{"pb:pc:tab:foryou", "pb:pc:tab:mine"},
		[]string{"For You", "Your Podcasts"}, "pb:pc:tab:"+tab, apBG, apLabel)
	y += 110
	if tab == "foryou" {
		pcFillGenres(func() {
			drawMu.Lock()
			defer drawMu.Unlock()
			if c.pb.view == "podcasts" {
				c.pbRedrawSoon()
			}
		})
		for _, k := range pcForYouKeys() {
			c.pcNeed(k.key)
			list, _ := pcChartNow(k.key)
			note := "Loading…"
			if e := c.pc.errs["chart:"+k.key]; e != "" && len(list) == 0 {
				note = "Couldn't load: " + e
			}
			y = c.pcShowsRow(p, "pb:pcrow:"+k.key, k.title, y, list, note)
		}
		return p
	}
	y = c.pcShowsRow(p, "pb:pcrow:shows", "Your Shows", y, shows, "Follow a show (from For You or a search): its new episodes show here.")
	if len(shows) > 0 {
		apText(img, f.title, mx, y+56, apLabel, "New Episodes")
		y += 90
		if len(news) == 0 {
			msg := "No new episodes."
			if c.pc.loading["refresh"] {
				msg = "Reading your shows…"
			}
			apText(img, f.callout, mx, y+30, apSecondary, msg)
			y += 80
		}
		for _, e := range news {
			y = c.pcEpisodeRow(p, e, y, true)
		}
	}
	if len(files) > 0 {
		apText(img, f.title, mx, y+56, apLabel, "Downloaded")
		y += 90
		for _, fl := range files {
			y = c.pcEpisodeRow(p, fl.Episode, y, true)
		}
	}
	return p
}

// pcShowsRow is a titled row of show artwork that slides sideways. Returns the y under it.
func (c *console) pcShowsRow(p *page, id, title string, y int, shows []pcShow, note string) int {
	f := apple()
	w, mx := c.s.W, pageGutter
	apText(p.img, f.title, mx, y+56, apLabel, clip(f.title, title, w-2*mx))
	y += 84
	if len(shows) == 0 {
		return drawParagraphs(p.img, f.callout, note, mx, y+40, w-2*mx, 44, y+200, apSecondary) + 40
	}
	const art, gap = 240, 26
	band := image.Rect(0, y-10, w, y+art+130)
	ids := make([]string, len(shows))
	for i, s := range shows {
		ids[i] = c.pcShowID(s)
	}
	paint := func(im *image.RGBA) {
		ui.Fill(im, image.Rect(im.Rect.Min.X, band.Min.Y, im.Rect.Max.X, band.Max.Y), apBG)
		off := c.rowOffset(id)
		var btns []button
		for k, s := range shows {
			x := mx + k*(art+gap) - off
			if x+art+40 < im.Rect.Min.X || x-40 > im.Rect.Max.X {
				continue
			}
			r := image.Rect(x, y, x+art, y+art)
			shadowRect(im, r)
			c.pbCover(im, r, &storeItem{key: s.Feed, title: s.Title, author: s.Author, cover: s.Art})
			apText(im, f.captionBold, x, r.Max.Y+38, apLabel, clip(f.captionBold, s.Title, art))
			apText(im, f.caption, x, r.Max.Y+74, apSecondary, clip(f.caption, s.Author, art))
			btns = append(btns, button{ids[k], image.Rect(x, y, x+art, r.Max.Y+90)})
		}
		p.setRowButtons(id, btns)
	}
	paint(p.img)
	p.addRow(id, band, 2*mx+len(shows)*(art+gap)-gap, paint)
	rr := &p.rows[len(p.rows)-1]
	rr.covers = map[string]bool{}
	for _, s := range shows {
		rr.covers[s.Art] = true
	}
	return y + art + 140
}

// pcNeed loads a chart in the background if it's missing or a day old (3 at a time).
// Caller holds drawMu.
func (c *console) pcNeed(key string) {
	lk := "chart:" + key
	if c.pc.loading[lk] {
		return
	}
	if _, stale := pcChartNow(key); !stale {
		return
	}
	if c.pc.errs[lk] != "" && time.Since(pcTried[key]) < 2*time.Minute {
		return
	}
	c.pc.loading[lk] = true
	pcTried[key] = time.Now()
	pcPending.Add(1)
	go func() {
		defer pcPending.Add(-1)
		pcSlots <- struct{}{}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		shows, err := pcFetchChart(ctx, key)
		cancel()
		<-pcSlots
		if err == nil && len(shows) > 0 {
			pcSetChart(key, shows)
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		delete(c.pc.loading, lk)
		if err != nil {
			c.pc.errs[lk] = shortErr(err)
		} else {
			delete(c.pc.errs, lk)
		}
		if c.pb.view == "podcasts" {
			c.pbRedrawSoon()
		}
	}()
}

var (
	pcSlots   = make(chan struct{}, 3)
	pcTried   = map[string]time.Time{} // under drawMu
	pcPending atomic.Int32             // charts asked and not answered (tests wait for 0)
)

func (c *console) pcDownloadRows(p *page, y *int) {
	for key, d := range c.pc.gets {
		if !d.running() {
			continue
		}
		line, _ := d.line()
		*y = c.pbProgressRow(p, d.name, line, d.frac(), "pb:pc:dlstop:"+key, *y)
	}
}

// pcShowRow is a show in the search results.
func (c *console) pcShowRow(p *page, s pcShow, y int) int {
	f := apple()
	w, mx := c.s.W, pageGutter
	ar := image.Rect(mx, y, mx+170, y+170)
	shadowRect(p.img, ar)
	c.pbCover(p.img, ar, &storeItem{key: s.Feed, title: s.Title, author: s.Author, cover: s.Art})
	tx := ar.Max.X + 30
	for i, l := range wrapText(f.headline, s.Title, w-mx-tx) {
		if i == 2 {
			break
		}
		apText(p.img, f.headline, tx, y+44+i*42, apLabel, l)
	}
	apText(p.img, f.caption, tx, y+140, apSecondary, clip(f.caption, s.Author, w-mx-tx))
	p.buttons = append(p.buttons, button{c.pcShowID(s), image.Rect(mx, y, w-mx, y+170)})
	return y + 200
}

// pcEpisodeRow: the artwork (with the show), title, date · length · progress, and a play
// button. Tap the row for its page.
func (c *console) pcEpisodeRow(p *page, e pcEpisode, y int, withShow bool) int {
	f := apple()
	w, mx := c.s.W, pageGutter
	img := p.img
	n := c.pcEpID(e)
	x := mx
	if withShow {
		ar := image.Rect(mx, y+10, mx+120, y+130)
		c.pbCover(img, ar, &storeItem{key: e.Feed, title: e.Show, cover: e.Art})
		x = ar.Max.X + 26
	}
	right := w - mx - 130
	line := 0
	for i, l := range wrapText(f.headline, e.Title, right-x) {
		if i == 2 {
			break
		}
		apText(img, f.headline, x, y+44+i*40, apLabel, l)
		line++
	}
	var meta []string
	if withShow && e.Show != "" {
		meta = append(meta, e.Show)
	}
	if !e.Date.IsZero() {
		meta = append(meta, e.Date.In(displayZone).Format("2 Jan 2006"))
	}
	pl := pcData.place(e.key())
	switch {
	case pl.Played:
		meta = append(meta, "Played")
	case pl.Pos > 5 && e.Duration > 0:
		meta = append(meta, clockText(e.Duration-pl.Pos)+" left")
	case e.Duration > 0:
		meta = append(meta, clockText(e.Duration))
	}
	if e.video() {
		meta = append(meta, "Video")
	}
	if _, ok := pcData.file(e.key()); ok {
		meta = append(meta, "Downloaded")
	}
	apText(img, f.caption, x, y+44+line*40+4, apSecondary, clip(f.caption, strings.Join(meta, " · "), right-x))
	h := max(150, 44+line*40+40)
	if pl.Pos > 5 && e.Duration > 0 && !pl.Played {
		bar := image.Rect(x, y+h-18, right, y+h-12)
		ui.RoundRect(img, bar, 3, apCard2)
		ui.RoundRect(img, image.Rect(x, bar.Min.Y, x+max(int(float64(bar.Dx())*pl.Pos/e.Duration), 6), bar.Max.Y), 3, apBlue)
	}
	pr := image.Rect(w-mx-100, y+(h-100)/2, w-mx, y+(h+100)/2)
	what := "play"
	if a := c.aud; a != nil && a.it.Kind == "podcast" && a.it.Key == e.key() && a.state == "playing" {
		what = "pause"
	}
	iconCircleButton(img, pr, apCard2, what)
	p.buttons = append(p.buttons, button{"pb:pc:play:" + n, pr}, button{"pb:pc:e:" + n, image.Rect(mx, y, pr.Min.X-10, y+h)})
	ui.Fill(img, image.Rect(x, y+h+9, w-mx, y+h+10), apSeparator)
	return y + h + 20
}

// --- a show's page --------------------------------------------------------------------------------

func (c *console) pcOpenShow(s pcShow) {
	c.pc.show, c.pc.showMeta, c.pc.limit, c.pc.backY = s.Feed, s, 40, c.scrollY()
	if _, _, stale := pcFeed(s.Feed, 30*time.Minute); stale {
		c.pcLoadFeed(s.Feed)
	}
}

func (c *console) pcLoadFeed(feed string) {
	if c.pc.loading[feed] {
		return
	}
	c.pc.loading[feed] = true
	delete(c.pc.errs, feed)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, err := pcFetchFeed(ctx, feed)
		drawMu.Lock()
		defer drawMu.Unlock()
		delete(c.pc.loading, feed)
		if err != nil {
			c.pc.errs[feed] = shortErr(err)
		}
		if c.pc.show == feed {
			c.pbRedrawSoon()
		}
	}()
}

func (c *console) pcShowPage() *page {
	f := apple()
	w, mx := c.s.W, pageGutter
	feed := c.pc.show
	rec, ok, _ := pcFeed(feed, time.Hour)
	sh := c.pc.showMeta
	if ok && rec.Show.Title != "" {
		sh.Title, sh.Author = rec.Show.Title, rec.Show.Author
		if rec.Show.Art != "" {
			sh.Art = rec.Show.Art
		}
	}
	followed, on := pcData.show(feed)
	eps := rec.Episodes
	shown := eps[:min(len(eps), c.pc.limit)]
	h := marginTabsH + 900 + len(shown)*200 + 300
	img := canvas(w, max(h, c.viewH()))
	ui.Fill(img, img.Rect, apBG)
	p := &page{img: img}
	c.booksTabs(p, "pbt:podcasts")
	y := marginTabsH + 20
	apText(img, f.body, mx, y+50, apBlue, "‹ Back")
	p.buttons = append(p.buttons, button{"pb:pc:back", image.Rect(0, y, 300, y+80)})
	y += 100
	ar := image.Rect(mx, y, mx+360, y+360)
	shadow(img, ar, radiusCard, 0.15)
	c.pbCover(img, ar, &storeItem{key: feed, title: sh.Title, author: sh.Author, cover: sh.Art})
	tx := ar.Max.X + 40
	ty := y + 50
	for i, l := range wrapText(f.title, sh.Title, w-mx-tx) {
		if i == 3 {
			break
		}
		apText(img, f.title, tx, ty, apLabel, l)
		ty += 54
	}
	apText(img, f.callout, tx, ty+10, apSecondary, clip(f.callout, sh.Author, w-mx-tx))
	fr := image.Rect(tx, ar.Max.Y-90, tx+300, ar.Max.Y)
	bg, col, label := apBlue, apOnBlue, "Follow"
	if on {
		bg, col, label = apCard2, apLabel, "Following"
	}
	ui.RoundRect(img, fr, 45, bg)
	apTextCenter(img, f.headline, (fr.Min.X+fr.Max.X)/2, (fr.Min.Y+fr.Max.Y)/2, col, label)
	p.buttons = append(p.buttons, button{"pb:pc:follow", fr})
	y = ar.Max.Y + 40
	if on { // this show's own speed and intro
		x := mx
		cap := func(id, label string, lit bool) {
			bw := ui.TextWidth(f.callout, label) + 60
			r := image.Rect(x, y, x+bw, y+76)
			b, cl := apCard2, apLabel
			if lit {
				b, cl = apBlue, apOnBlue
			}
			ui.RoundRect(img, r, 38, b)
			apTextCenter(img, f.callout, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, cl, label)
			p.buttons = append(p.buttons, button{id, r})
			x += bw + 18
		}
		sp := followed.Speed
		if sp == 0 {
			sp = 1
		}
		cap("pb:pc:speed", "Speed "+strconv.FormatFloat(sp, 'g', -1, 64)+"×", sp != 1)
		in := "Skip Intro: Off"
		if followed.SkipIntro > 0 {
			in = fmt.Sprintf("Skip Intro: %d s", followed.SkipIntro)
		}
		cap("pb:pc:intro", in, followed.SkipIntro > 0)
		y += 110
	}
	apText(img, f.title, mx, y+50, apLabel, "Episodes")
	y += 80
	switch {
	case !ok && c.pc.loading[feed]:
		apText(img, f.body, mx, y+40, apSecondary, "Reading the show…")
	case c.pc.errs[feed] != "" && len(eps) == 0:
		drawParagraphs(img, f.callout, "Couldn't read this show: "+c.pc.errs[feed], mx, y+40, w-2*mx, 44, y+250, apSecondary)
	}
	for _, e := range shown {
		y = c.pcEpisodeRow(p, e, y, false)
	}
	if len(eps) > len(shown) {
		r := image.Rect(mx, y+10, w-mx, y+100)
		ui.RoundRect(img, r, 24, apCard2)
		apTextCenter(img, f.headline, w/2, (r.Min.Y+r.Max.Y)/2, apBlue, fmt.Sprintf("Show More (%d)", len(eps)-len(shown)))
		p.buttons = append(p.buttons, button{"pb:pc:more", r})
	}
	return p
}

// --- an episode's page -----------------------------------------------------------------------------

func (c *console) pcEpisodePage() *page {
	f := apple()
	w, mx := c.s.W, pageGutter
	e := *c.pc.ep
	sum := wrapText(f.callout, strings.ReplaceAll(e.Summary, "\n", " ¶ "), w-2*mx)
	h := marginTabsH + 1200 + min(len(sum), 60)*46 + len(e.Inline)*96 + 300
	img := canvas(w, max(h, c.viewH()))
	ui.Fill(img, img.Rect, apBG)
	p := &page{img: img}
	c.booksTabs(p, "pbt:podcasts")
	y := marginTabsH + 20
	apText(img, f.body, mx, y+50, apBlue, "‹ Back")
	p.buttons = append(p.buttons, button{"pb:pc:epback", image.Rect(0, y, 300, y+80)})
	y += 100
	ar := image.Rect(mx, y, mx+260, y+260)
	shadow(img, ar, radiusCard, 0.15)
	c.pbCover(img, ar, &storeItem{key: e.Feed, title: e.Show, cover: e.Art})
	tx := ar.Max.X + 36
	apText(img, f.callout, tx, y+40, apSecondary, clip(f.callout, e.Show, w-mx-tx))
	ty := y + 96
	for i, l := range wrapText(f.title, e.Title, w-mx-tx) {
		if i == 3 {
			break
		}
		apText(img, f.title, tx, ty, apLabel, l)
		ty += 52
	}
	y = ar.Max.Y + 30
	var meta []string
	if !e.Date.IsZero() {
		meta = append(meta, e.Date.In(displayZone).Format("Monday 2 January 2006"))
	}
	if e.Duration > 0 {
		meta = append(meta, clockText(e.Duration))
	}
	if e.video() {
		meta = append(meta, "Video")
	}
	apText(img, f.callout, mx, y+20, apSecondary, strings.Join(meta, " · "))
	y += 60
	key := e.key()
	pl := pcData.place(key)
	bw := (w - 2*mx - 3*20) / 4
	btn := func(i int, id, label string, primary bool) {
		r := image.Rect(mx+i*(bw+20), y, mx+i*(bw+20)+bw, y+96)
		bg, col := apCard2, apBlue
		if primary {
			bg, col = apBlue, apOnBlue
		}
		ui.RoundRect(img, r, 24, bg)
		apTextCenter(img, f.headline, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, col, clip(f.headline, label, bw-20))
		p.buttons = append(p.buttons, button{id, r})
	}
	play := "▶ Play"
	if pl.Pos > 5 && !pl.Played {
		play = "▶ " + clockText(pl.Pos)
	}
	if a := c.aud; a != nil && a.it.Kind == "podcast" && a.it.Key == key && a.state == "playing" {
		play = "Pause"
	}
	btn(0, "pb:pc:epplay", play, true)
	dl := "Download"
	if _, ok := pcData.file(key); ok {
		dl = "Remove File"
	} else if d := c.pc.gets[key]; d != nil && d.running() {
		dl = fmt.Sprintf("%.0f%%", d.frac()*100)
	}
	btn(1, "pb:pc:epdl", dl, false)
	q := "Up Next"
	if upNext.has("podcast", key) {
		q = "Queued ✓"
	}
	btn(2, "pb:pc:epqueue", q, false)
	pv := "Mark Played"
	if pl.Played {
		pv = "Unplayed"
	}
	btn(3, "pb:pc:epplayed", pv, false)
	y += 140
	if len(e.Inline) > 0 {
		apText(img, f.title, mx, y+50, apLabel, "Chapters")
		y += 80
		for i, ch := range e.Inline {
			r := image.Rect(mx, y, w-mx, y+86)
			apText(img, f.callout, r.Min.X+10, r.Min.Y+56, apBlue, clockText(ch.Start))
			apText(img, f.body, r.Min.X+180, r.Min.Y+56, apLabel, clip(f.body, ch.Title, r.Dx()-200))
			p.buttons = append(p.buttons, button{"pb:pc:epch:" + strconv.Itoa(i), r})
			y += 96
		}
	} else if e.Chapters != "" {
		apText(img, f.callout, mx, y+20, apSecondary, "Chapters show in Now Playing.")
		y += 70
	}
	for i, l := range sum {
		if i == 60 {
			break
		}
		l = strings.TrimSpace(strings.ReplaceAll(l, "¶", ""))
		apText(img, f.callout, mx, y+20, apLabel, l)
		y += 46
	}
	return p
}

// --- playing -------------------------------------------------------------------------------------------

// pcPlay plays an episode (or pauses it if it's the one playing). Caller holds drawMu.
func (c *console) pcPlay(e pcEpisode) {
	if a := c.aud; a != nil && a.it.Kind == "podcast" && a.it.Key == e.key() {
		c.listenPause(a, a.state == "playing")
		c.showPage()
		return
	}
	c.listen(episodeItem(e))
	if c.mode == modePlaybox {
		c.showPage()
	}
}

// pcPlayVideo opens the player on a video episode. Caller holds drawMu.
func (c *console) pcPlayVideo(it listenItem) {
	key, feed := it.Key, it.Feed
	pl := pcData.place(key)
	start := pl.Pos
	if pl.Played {
		start = 0
	}
	if sh, ok := pcData.show(feed); ok && start == 0 && sh.SkipIntro > 0 {
		start = float64(sh.SkipIntro)
	}
	// (no item id: an episode's place is the podcast's own, not a film's in the library)
	req := videoReq{title: it.Title, item: metaItem{Type: "podcast", Name: it.Title, Poster: it.Art}, start: start,
		chapters: it.Chapters}
	if p, ok := pcData.file(key); ok {
		req.local = p
	} else {
		req.direct = it.URL
	}
	if sh, ok := pcData.show(feed); ok && sh.Speed > 0 {
		req.speed = min(sh.Speed, 2)
	}
	req.onSpeed = func(s float64) { pcData.setShow(feed, func(sh *pcShow) { sh.Speed = s }) }
	req.onPos = func(pos, dur float64) {
		if pcData.setPlace(key, pos, dur) {
			pcData.dropFile(key)
		}
	}
	req.onEnd = c.queueNext()
	upNext.remove("podcast", key)
	c.openVideo(req)
}

// pcDownload saves an episode to Podcasts (deleted once played).
func (c *console) pcDownload(e pcEpisode) {
	if c.pc.gets == nil {
		c.pc.gets = map[string]*httpDownload{}
	}
	key := e.key()
	if d := c.pc.gets[key]; d != nil && d.running() {
		return
	}
	c.pc.gets[key] = startHTTPDownloadTo(key, e.URL, e.Show+" - "+e.Title, metaItem{}, func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.pb.view == "podcasts" {
			c.pbRedrawSoon()
		}
	}, pcDownloadsDir(), func(path string) {
		pcData.do(func() {
			pcData.Files[key] = pcFile{path, e}
			pcData.saveLocked()
		})
	})
	c.toastMsg("Downloading to Podcasts")
}

// --- taps ------------------------------------------------------------------------------------------------

func (c *console) pcTap(id string) bool {
	if !strings.HasPrefix(id, "pb:pc:") {
		return false
	}
	pc := &c.pc
	epAt := func(prefix string) (pcEpisode, bool) {
		i, err := strconv.Atoi(strings.TrimPrefix(id, prefix))
		if err != nil || i < 0 || i >= len(pc.eps) {
			return pcEpisode{}, false
		}
		return pc.eps[i], true
	}
	switch {
	case strings.HasPrefix(id, "pb:pc:tab:"):
		pc.tab = strings.TrimPrefix(id, "pb:pc:tab:")
		if pc.tab == "foryou" {
			pc.tab = ""
		}
		c.setScroll(modePlaybox, 0)
		c.showPage()
	case strings.HasPrefix(id, "pb:pc:s:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:pc:s:"))
		if i >= 0 && i < len(pc.shows) {
			s := pc.shows[i]
			c.transition("push", image.Rectangle{}, func() {
				c.pcOpenShow(s)
				c.setScroll(modePlaybox, 0)
				c.showPage()
			})
		}
	case strings.HasPrefix(id, "pb:pc:e:"):
		if e, ok := epAt("pb:pc:e:"); ok {
			back := c.scrollY()
			c.transition("push", image.Rectangle{}, func() {
				pc.ep, pc.backY = &e, back
				c.setScroll(modePlaybox, 0)
				c.showPage()
			})
		}
	case strings.HasPrefix(id, "pb:pc:play:"):
		if e, ok := epAt("pb:pc:play:"); ok {
			c.pcPlay(e)
		}
	case id == "pb:pc:back":
		back := pc.backY
		c.transition("pop", image.Rectangle{}, func() {
			pc.show = ""
			c.setScroll(modePlaybox, back)
			c.showPage()
		})
	case id == "pb:pc:epback":
		back := pc.backY
		c.transition("pop", image.Rectangle{}, func() {
			pc.ep = nil
			c.setScroll(modePlaybox, back)
			c.showPage()
		})
	case id == "pb:pc:clear":
		pc.query, pc.results, pc.searchErr = "", nil, ""
		c.setScroll(modePlaybox, 0)
		c.showPage()
	case id == "pb:pc:more":
		pc.limit += 60
		c.showPage()
	case id == "pb:pc:follow":
		rec, ok, _ := pcFeed(pc.show, time.Hour)
		sh := pc.showMeta
		if ok && rec.Show.Title != "" {
			sh.Title, sh.Author = rec.Show.Title, rec.Show.Author
			if rec.Show.Art != "" {
				sh.Art = rec.Show.Art
			}
		}
		sh.Feed = pc.show
		if pcData.toggleFollow(sh) {
			if ok {
				pcData.do(func() {
					keep := rec
					keep.Episodes = rec.Episodes[:min(len(rec.Episodes), 60)]
					pcData.Feeds[sh.Feed] = keep
					pcData.saveLocked()
				})
			}
			c.toastMsg("Following " + sh.Title)
		}
		c.showPage()
	case id == "pb:pc:speed":
		pcData.setShow(pc.show, func(sh *pcShow) {
			cur := sh.Speed
			if cur == 0 {
				cur = 1
			}
			next := 1.0
			for i, s := range listenSpeeds {
				if s == cur {
					next = listenSpeeds[(i+1)%len(listenSpeeds)]
				}
			}
			sh.Speed = next
		})
		c.showPage()
	case id == "pb:pc:intro":
		pcData.setShow(pc.show, func(sh *pcShow) {
			steps := []int{0, 15, 30, 60, 90}
			next := 0
			for i, s := range steps {
				if s == sh.SkipIntro {
					next = steps[(i+1)%len(steps)]
				}
			}
			sh.SkipIntro = next
		})
		c.showPage()
	case id == "pb:pc:epplay" && pc.ep != nil:
		c.pcPlay(*pc.ep)
	case id == "pb:pc:epdl" && pc.ep != nil:
		key := pc.ep.key()
		if _, ok := pcData.file(key); ok {
			pcData.dropFile(key)
		} else {
			c.pcDownload(*pc.ep)
		}
		c.showPage()
	case id == "pb:pc:epqueue" && pc.ep != nil:
		key := pc.ep.key()
		if upNext.has("podcast", key) {
			upNext.remove("podcast", key)
		} else {
			upNext.add(episodeItem(*pc.ep), false)
			c.toastMsg("Added to Up Next")
		}
		c.showPage()
	case id == "pb:pc:epplayed" && pc.ep != nil:
		key := pc.ep.key()
		played := !pcData.place(key).Played
		pcData.markPlayed(key, played)
		if played {
			pcData.dropFile(key)
		}
		c.showPage()
	case strings.HasPrefix(id, "pb:pc:epch:") && pc.ep != nil:
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:pc:epch:"))
		if i >= 0 && i < len(pc.ep.Inline) {
			e := *pc.ep
			pcData.setPlace(e.key(), pc.ep.Inline[i].Start, e.Duration)
			if c.aud != nil && c.aud.it.Key == e.key() {
				c.listenSeek(c.aud, pc.ep.Inline[i].Start)
			} else {
				c.listen(episodeItem(e))
			}
			c.showPage()
		}
	case strings.HasPrefix(id, "pb:pc:dlstop:"):
		if d := pc.gets[strings.TrimPrefix(id, "pb:pc:dlstop:")]; d != nil {
			d.cancel()
		}
		c.showPage()
	default:
		return false
	}
	return true
}

// pcSearchNow searches Apple's directory in the background. Caller holds drawMu.
func (c *console) pcSearchNow(q string) {
	pc := &c.pc
	pc.query, pc.results, pc.searchErr, pc.searching = q, nil, "", q != ""
	if q == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := pcSearch(ctx, q)
		drawMu.Lock()
		defer drawMu.Unlock()
		if pc.query != q {
			return
		}
		pc.searching = false
		if err != nil {
			pc.searchErr = shortErr(err)
		}
		pc.results = res
		c.pbRedrawSoon()
	}()
}
