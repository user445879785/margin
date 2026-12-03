package main

import (
	"context"
	"fmt"
	"image"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"margin-init/ui"
)

// Playbox > YouTube (2026-12-03, batch 4): rows From my channels · Continue Watching ·
// Trending · one per topic the user typed; a search; a video's page (Play, Listen, Download,
// Up Next, chapters, the description); a channel's page (Follow). Lists are kept for the next
// start (youtube.json) and asked again in the background, one yt-dlp at a time (the Atom).

type ytUI struct {
	sel       *ytPageState // a video's page
	channel   string       // a channel's page (its id)
	chName    string
	query     string
	results   []ytVideo
	searching bool
	searchErr string
	items     []ytVideo // the videos on the page, by button number
	loading   map[string]bool
	errs      map[string]string
	gets      map[string]*ytGet // downloads, by video id
	editing   bool              // the topics can be removed
	from      string            // the view a video's page was opened from
	tab       string            // "" (For You), "following", "library"
	sugg      []string          // YouTube's suggestions for what's being typed
	suggFor   string            // the text they're for
}

type ytPageState struct {
	v       ytVideo
	info    *ytInfo
	err     string
	loading bool
	scrollY int // the page under it, kept
}

// ytMem: lists of channels not followed (not kept on the tablet).
var ytMem = map[string]ytList{}

// ytList freshness: how old a row may be before it's asked again.
func ytMaxAge(key string) time.Duration {
	switch {
	case strings.HasPrefix(key, "ch:"):
		return time.Hour
	case key == "trending":
		return 3 * time.Hour
	case strings.HasPrefix(key, "rel:"):
		return 12 * time.Hour
	case strings.HasPrefix(key, "long:"):
		return 24 * time.Hour
	}
	return 6 * time.Hour
}

// ytListNow is a row's videos (kept or remembered), and whether it should be asked again.
func ytListNow(key string) ([]ytVideo, bool) {
	l, ok := ytData.list(key)
	if !ok {
		l, ok = ytMem[key]
	}
	return l.Videos, !ok || time.Since(l.At) > ytMaxAge(key)
}

// ytLoads feeds the workers asking YouTube, in order: 3 at once (the web API is one request
// each; yt-dlp, the fallback, is slower but rarely needed).
var ytLoads = make(chan ytJob, 64)

type ytJob struct {
	c   *console
	key string
}

// ytPending counts rows asked for and not answered yet (tests wait for 0).
var ytPending atomic.Int32

func ytWorker() {
	for job := range ytLoads {
		c, key := job.c, job.key
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		var vs []ytVideo
		var err error
		switch {
		case key == "trending":
			vs, err = ytTrending(ctx)
		case strings.HasPrefix(key, "ch:"):
			vs, err = ytChannelVideos(ctx, strings.TrimPrefix(key, "ch:"), 20)
		case strings.HasPrefix(key, "topic:"):
			vs, err = ytSearch(ctx, strings.TrimPrefix(key, "topic:"), 20)
		case strings.HasPrefix(key, "long:"):
			vs, err = ytLongSearch(ctx, strings.TrimPrefix(key, "long:"))
		case strings.HasPrefix(key, "rel:"):
			id, title, _ := strings.Cut(strings.TrimPrefix(key, "rel:"), "|")
			vs, err = ytRelated(ctx, id, title)
		}
		cancel()
		drawMu.Lock()
		delete(c.yt.loading, key)
		if err != nil {
			c.yt.errs[key] = shortErr(err)
			log.Printf("youtube: %s: %v", key, err)
		} else {
			delete(c.yt.errs, key)
			if strings.HasPrefix(key, "ch:") && !ytData.following(strings.TrimPrefix(key, "ch:")) {
				ytMem[key] = ytList{vs, time.Now()}
			} else {
				ytData.setList(key, vs)
			}
		}
		if c.pb.view == "youtube" {
			c.pbRedrawSoon()
		}
		drawMu.Unlock()
		ytPending.Add(-1)
	}
}

var ytWorkerOnce = make(chan struct{}, 1)

// ytNeed asks for a row in the background if it's missing or old. Caller holds drawMu.
func (c *console) ytNeed(key string) {
	if c.yt.loading == nil {
		c.yt.loading, c.yt.errs = map[string]bool{}, map[string]string{}
	}
	if c.yt.loading[key] {
		return
	}
	if _, stale := ytListNow(key); !stale {
		return
	}
	if e := c.yt.errs[key]; e != "" && !ytRetryDue(key) {
		return
	}
	select {
	case ytWorkerOnce <- struct{}{}:
		for range 3 {
			go ytWorker()
		}
	default:
	}
	ytPending.Add(1)
	select {
	case ytLoads <- ytJob{c, key}:
		c.yt.loading[key] = true
		ytTried[key] = time.Now()
	default:
		ytPending.Add(-1)
	}
}

var ytTried = map[string]time.Time{}

func ytRetryDue(key string) bool { return time.Since(ytTried[key]) > 2*time.Minute }

// ytItemID registers a video's button.
func (c *console) ytItemID(v ytVideo) string {
	c.yt.items = append(c.yt.items, v)
	return "pb:yt:v:" + strconv.Itoa(len(c.yt.items)-1)
}

func ytDur(d float64) string {
	if d <= 0 {
		return ""
	}
	return clockText(d)
}

func ytViews(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1fB views", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1fM views", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%dK views", n/1000)
	case n > 0:
		return fmt.Sprintf("%d views", n)
	}
	return ""
}

func ytAgo(up string) string {
	t, err := time.Parse("20060102", up)
	if err != nil {
		return ""
	}
	d := time.Since(t)
	ago := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit + " ago"
		}
		return fmt.Sprintf("%d %ss ago", n, unit)
	}
	switch {
	case d < 24*time.Hour:
		return "today"
	case d < 48*time.Hour:
		return "yesterday"
	case d < 14*24*time.Hour:
		return ago(int(d.Hours()/24), "day")
	case d < 60*24*time.Hour:
		return ago(int(d.Hours()/24/7), "week")
	case d < 365*24*time.Hour:
		return ago(int(d.Hours()/24/30), "month")
	}
	return ago(int(d.Hours()/24/365), "year")
}

const ytCardW, ytCardH = 440, 248 // a video's card in a row (16:9)

// ytThumb draws a video's picture with its length in a corner and how much was watched.
func (c *console) ytThumb(img *image.RGBA, r image.Rectangle, v ytVideo) {
	shadowRect(img, r)
	c.pbCover(img, r, &storeItem{key: v.ID, title: v.Title, author: v.Channel, cover: v.thumb()})
	f := apple()
	if d := ytDur(v.Duration); d != "" {
		w := ui.TextWidth(f.captionBold, d) + 20
		br := image.Rect(r.Max.X-w-10, r.Max.Y-48, r.Max.X-10, r.Max.Y-10)
		ui.RoundRect(img, br, 8, rgb(0x000000))
		apTextCenter(img, f.captionBold, (br.Min.X+br.Max.X)/2, (br.Min.Y+br.Max.Y)/2, rgb(0xffffff), d)
	}
	if e, ok := pbLib.recentEntry("yt:" + v.ID); ok && e.Progress > 0 {
		ui.Fill(img, image.Rect(r.Min.X, r.Max.Y-6, r.Max.X, r.Max.Y), rgb(0x48484a))
		ui.Fill(img, image.Rect(r.Min.X, r.Max.Y-6, r.Min.X+int(float64(r.Dx())*e.Progress), r.Max.Y), apRed)
	}
}

// ytRow draws a titled row of video cards that slides sideways. Returns the y under it.
func (c *console) ytRow(p *page, id, title string, y int, vs []ytVideo, note string) int {
	f := apple()
	apText(p.img, f.title, pageGutter, y+56, apLabel, title)
	y += 84
	if len(vs) == 0 {
		apText(p.img, f.callout, pageGutter, y+40, apSecondary, note)
		return y + 90
	}
	gap := 26
	band := image.Rect(0, y-10, c.s.W, y+ytCardH+130)
	ids := make([]string, len(vs))
	for i, v := range vs {
		ids[i] = c.ytItemID(v)
	}
	contentW := 2*pageGutter + len(vs)*(ytCardW+gap) - gap
	paint := func(img *image.RGBA) {
		ui.Fill(img, image.Rect(img.Rect.Min.X, band.Min.Y, img.Rect.Max.X, band.Max.Y), apBG)
		off := c.rowOffset(id)
		var btns []button
		for k, v := range vs {
			x := pageGutter + k*(ytCardW+gap) - off
			if x+ytCardW+40 < img.Rect.Min.X || x-40 > img.Rect.Max.X {
				continue
			}
			r := image.Rect(x, y, x+ytCardW, y+ytCardH)
			c.ytThumb(img, r, v)
			lines := wrapText(f.captionBold, v.Title, ytCardW)
			for i, l := range lines {
				if i == 2 {
					break
				}
				apText(img, f.captionBold, x, r.Max.Y+38+i*34, apLabel, clip(f.captionBold, l, ytCardW))
			}
			sub := v.Channel
			if a := ytAgo(v.Uploaded); a != "" {
				sub += " · " + a
			}
			apText(img, f.caption, x, r.Max.Y+38+min(len(lines), 2)*34, apSecondary, clip(f.caption, sub, ytCardW))
			btns = append(btns, button{ids[k], image.Rect(x, y, x+ytCardW, r.Max.Y+120)})
		}
		p.setRowButtons(id, btns)
	}
	paint(p.img)
	p.addRow(id, band, contentW, paint)
	r := &p.rows[len(p.rows)-1]
	r.covers = map[string]bool{}
	for _, v := range vs {
		r.covers[v.thumb()] = true
	}
	return y + ytCardH + 136
}

// ytList is a video as a wide row (search results, a channel's videos).
func (c *console) ytListRow(p *page, v ytVideo, y int) int {
	f := apple()
	w, mx := c.s.W, pageGutter
	tr := image.Rect(mx, y, mx+400, y+225)
	c.ytThumb(p.img, tr, v)
	tx := tr.Max.X + 30
	for i, l := range wrapText(f.headline, v.Title, w-mx-tx) {
		if i == 3 {
			break
		}
		apText(p.img, f.headline, tx, y+40+i*42, apLabel, clip(f.headline, l, w-mx-tx))
	}
	sub := []string{}
	for _, s := range []string{v.Channel, ytViews(v.Views), ytAgo(v.Uploaded)} {
		if s != "" {
			sub = append(sub, s)
		}
	}
	apText(p.img, f.caption, tx, y+200, apSecondary, clip(f.caption, strings.Join(sub, " · "), w-mx-tx))
	p.buttons = append(p.buttons, button{c.ytItemID(v), image.Rect(mx, y, w-mx, y+225)})
	return y + 255
}

// fromMyChannels merges the followed channels' newest videos, newest first.
func (c *console) fromMyChannels() ([]ytVideo, bool) {
	var all []ytVideo
	var chs []ytChannel
	ytData.do(func() { chs = append(chs, ytData.Channels...) })
	busy := false
	for _, ch := range chs {
		vs, _ := ytListNow("ch:" + ch.ID)
		for i, v := range vs {
			if i >= 8 {
				break
			}
			all = append(all, v)
		}
		c.ytNeed("ch:" + ch.ID)
		busy = busy || c.yt.loading["ch:"+ch.ID]
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Uploaded > all[j].Uploaded })
	return all[:min(len(all), 30)], busy
}

// continueWatching: YouTube videos stopped in the middle (Playbox's library keeps them).
func continueWatching() []ytVideo {
	_, recent, _ := pbLib.lists()
	var out []ytVideo
	for _, e := range recent {
		if e.Type == "youtube" && strings.HasPrefix(e.ID, "yt:") {
			out = append(out, ytVideo{ID: strings.TrimPrefix(e.ID, "yt:"), Title: e.Name, Duration: e.Duration})
		}
	}
	return out
}

// ytPage is the YouTube tab: a video's page, a channel's, or the rows.
func (c *console) ytPage() *page {
	c.yt.items = nil
	if c.yt.loading == nil {
		c.yt.loading, c.yt.errs = map[string]bool{}, map[string]string{}
	}
	if c.yt.sel != nil {
		return c.ytVideoPage()
	}
	if c.yt.channel != "" {
		return c.ytChannelPage()
	}
	c.ytSetup()
	f := apple()
	w, mx := c.s.W, pageGutter
	var topics []string
	var chs []ytChannel
	ytData.do(func() {
		topics = append(topics, ytData.Topics...)
		chs = append(chs, ytData.Channels...)
	})
	h := marginTabsH + 900 + (12+len(topics)+len(chs))*(ytCardH+260) + len(c.yt.results)*255 + 600
	img := canvas(w, max(h, c.viewH()))
	ui.Fill(img, img.Rect, apBG)
	p := &page{img: img}
	c.booksTabs(p, "pbt:youtube")
	y := marginTabsH + 20
	apText(img, f.largeTitle, mx, y+80, apLabel, "YouTube")
	y += 110
	c.pbField(p, "ytsearch", "Search YouTube", c.yt.query, image.Rect(mx, y, w-mx, y+90), true)
	if c.yt.query != "" && !(c.pb.typing && c.pb.field == "ytsearch") {
		apTextRight(img, f.body, w-mx-30, y+60, apBlue, "Clear")
		p.buttons = append([]button{{"pb:yt:clear", image.Rect(w-mx-200, y, w-mx, y+90)}}, p.buttons...)
	}
	y += 130
	c.ytDownloadRows(p, &y)
	if c.yt.query != "" {
		switch {
		case c.yt.searching && len(c.yt.results) == 0:
			apText(img, f.body, mx, y+50, apSecondary, "Searching…")
		case c.yt.searchErr != "":
			apText(img, f.title, mx, y+60, apLabel, "Couldn't Search")
			drawParagraphs(img, f.callout, c.yt.searchErr, mx, y+100, w-2*mx, 44, y+300, apSecondary)
		case len(c.yt.results) == 0:
			apText(img, f.body, mx, y+50, apSecondary, "No videos found.")
		}
		for _, v := range c.yt.results {
			y = c.ytListRow(p, v, y)
		}
		return p
	}
	if !ytdlpReady() && c.yt.errs["setup"] != "" {
		apText(img, f.title, mx, y+60, apLabel, "Videos Can't Play Yet")
		y = drawParagraphs(img, f.callout, c.yt.errs["setup"], mx, y+100, w-2*mx, 44, y+400, apSecondary) + 30
	} else if n, _ := ytSetupNote.Load().(string); n != "" {
		apText(img, f.callout, mx, y+40, apSecondary, n+" Videos play once it's done.")
		y += 80
	}
	tab := c.yt.tab
	if tab == "" {
		tab = "foryou"
	}
	segmented(p, image.Rect(mx, y, w-mx, y+76), []string{"pb:yt:tab:foryou", "pb:yt:tab:following", "pb:yt:tab:library"},
		[]string{"For You", "Following", "Library"}, "pb:yt:tab:"+tab, apBG, apLabel)
	y += 110
	switch tab {
	case "following":
		mine, busy := c.fromMyChannels()
		note := "Follow channels from a video's page: their new videos show here."
		if len(chs) > 0 {
			note = "Loading your channels…"
			if !busy {
				note = "No videos yet."
			}
		}
		y = c.ytRow(p, "pb:ytrow:mine", "Newest", y, mine, note)
		y = c.ytChannelCapsules(p, chs, y)
		for _, ch := range chs {
			y = c.ytKeyRow(p, "ch:"+ch.ID, ch.Name, y)
		}
	case "library":
		if cw := continueWatching(); len(cw) > 0 {
			y = c.ytRow(p, "pb:ytrow:cw", "Continue Watching", y, cw, "")
		}
		var hist []ytVideo
		ytData.do(func() { hist = append(hist, ytData.History...) })
		y = c.ytRow(p, "pb:ytrow:hist", "History", y, hist[:min(len(hist), 30)], "Videos you watch show here.")
		y = c.ytChannelCapsules(p, chs, y)
	default: // For You: what YouTube recommends next to what was watched, then subjects
		if cw := continueWatching(); len(cw) > 0 {
			y = c.ytRow(p, "pb:ytrow:cw", "Continue Watching", y, cw, "")
		}
		for _, v := range ytBecause(3) {
			y = c.ytKeyRow(p, "rel:"+v.ID+"|"+v.Title, "Because You Watched "+v.Title, y)
		}
		if len(chs) > 0 {
			mine, _ := c.fromMyChannels()
			if len(mine) > 0 {
				y = c.ytRow(p, "pb:ytrow:mine", "New From Your Channels", y, mine[:min(len(mine), 15)], "")
			}
		}
		for _, t := range topics {
			top := y
			y = c.ytKeyRow(p, "topic:"+t, t, y)
			if c.yt.editing {
				xr := image.Rect(w-mx-170, top+10, w-mx, top+76)
				ui.RoundRect(img, xr, 33, apRed)
				apTextCenter(img, f.callout, (xr.Min.X+xr.Max.X)/2, (xr.Min.Y+xr.Max.Y)/2, rgb(0xffffff), "Remove")
				p.buttons = append([]button{{"pb:yt:rmtopic:" + t, xr}}, p.buttons...)
			}
		}
		// Add a topic: typed; it becomes a row of its own.
		if c.pb.typing && c.pb.field == "yttopic" {
			c.pbField(p, "yttopic", "A topic, e.g. French B2", "", image.Rect(mx, y+20, w-mx, y+110), false)
			y += 140
		} else {
			r := image.Rect(mx, y+20, mx+340, y+110)
			ui.RoundRect(img, r, 45, apCard2)
			apTextCenter(img, f.headline, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, apBlue, "+ Add a Topic")
			p.buttons = append(p.buttons, button{"pb:type:yttopic", r})
			if len(topics) > 0 {
				r2 := image.Rect(r.Max.X+20, y+20, r.Max.X+300, y+110)
				ui.RoundRect(img, r2, 45, apCard2)
				apTextCenter(img, f.headline, (r2.Min.X+r2.Max.X)/2, (r2.Min.Y+r2.Max.Y)/2, apBlue, map[bool]string{true: "Done", false: "Edit Topics"}[c.yt.editing])
				p.buttons = append(p.buttons, button{"pb:yt:edit", r2})
			}
			y += 140
		}
		for _, st := range ytStarters {
			y = c.ytKeyRow(p, st.key, st.title, y)
		}
	}
	return p
}

// ytStarters: subjects For You always offers after the user's own rows (learning first: the
// user watches YouTube mostly to learn, long videos).
var ytStarters = []struct{ key, title string }{
	{"trending", "Popular This Week"},
	{"long:documentary explained", "Learn Something"},
	{"long:science explained", "Science"},
	{"long:history documentary", "History"},
	{"long:technology explained", "Technology"},
	{"long:learn a language", "Languages"},
}

// ytBecause: the newest distinct videos watched (they seed "Because You Watched").
func ytBecause(n int) []ytVideo {
	var hist []ytVideo
	ytData.do(func() { hist = append(hist, ytData.History...) })
	var out []ytVideo
	seenCh := map[string]bool{}
	for _, v := range hist {
		if len(out) == n {
			break
		}
		if v.ID == "" || v.Title == "" || (v.ChannelID != "" && seenCh[v.ChannelID]) {
			continue
		}
		seenCh[v.ChannelID] = true
		out = append(out, v)
	}
	return out
}

// ytKeyRow is a row of a kind the worker loads (ytNeed), with its loading or error note.
func (c *console) ytKeyRow(p *page, key, title string, y int) int {
	c.ytNeed(key)
	vs, _ := ytListNow(key)
	n := "Loading…"
	if e := c.yt.errs[key]; e != "" && len(vs) == 0 {
		n = "Couldn't load: " + e
	} else if !c.yt.loading[key] && len(vs) == 0 {
		n = "Nothing here yet."
	}
	return c.ytRow(p, "pb:ytrow:"+key, title, y, vs, n)
}

// ytChannelCapsules lists the followed channels as capsules, each opening its page.
func (c *console) ytChannelCapsules(p *page, chs []ytChannel, y int) int {
	if len(chs) == 0 {
		return y
	}
	f := apple()
	w, mx := c.s.W, pageGutter
	x := mx
	for _, ch := range chs {
		bw := min(ui.TextWidth(f.callout, ch.Name)+50, w-2*mx)
		if x+bw > w-mx {
			x, y = mx, y+84
		}
		r := image.Rect(x, y, x+bw, y+68)
		ui.RoundRect(p.img, r, 34, apCard2)
		apTextCenter(p.img, f.callout, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, apLabel, clip(f.callout, ch.Name, bw-40))
		p.buttons = append(p.buttons, button{"pb:yt:ch:" + ch.ID, r})
		x += bw + 14
	}
	return y + 110
}

// ytDownloadRows shows the videos being saved, each with its progress.
func (c *console) ytDownloadRows(p *page, y *int) {
	var ids []string
	for id := range c.yt.gets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		g := c.yt.gets[id]
		frac, state, err := g.status()
		if state == "saved" || state == "cancelled" {
			continue
		}
		line := fmt.Sprintf("Downloading · %.0f%%", frac*100)
		if state == "failed" {
			line = "Failed: " + err
		}
		*y = c.pbProgressRow(p, g.v.Title, line, frac, "pb:yt:dlstop:"+id, *y)
	}
}

// --- a video's page ------------------------------------------------------------------------------

func (c *console) ytOpen(v ytVideo) {
	st := &ytPageState{v: v, loading: true, scrollY: c.scrollY()}
	c.yt.sel = st
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		in, err := ytVideoInfo(ctx, v.ID)
		drawMu.Lock()
		defer drawMu.Unlock()
		st.loading = false
		if err != nil {
			st.err = shortErr(err)
		} else {
			st.info = in
			if st.v.Title == "" {
				st.v = in.ytVideo
			}
			if st.v.ChannelID == "" {
				st.v.ChannelID, st.v.Channel = in.ChannelID, in.Channel
			}
			if st.v.Duration == 0 {
				st.v.Duration = in.Duration
			}
		}
		if c.yt.sel == st {
			c.pbRedrawSoon()
		}
	}()
}

func (c *console) ytVideoPage() *page {
	f := apple()
	st := c.yt.sel
	v := st.v
	w, mx := c.s.W, pageGutter
	desc := ""
	var chs []ytChapter
	if st.info != nil {
		desc, chs = st.info.Description, st.info.Chapters
	}
	descLines := wrapText(f.callout, strings.ReplaceAll(desc, "\n", " ¶ "), w-2*mx)
	h := marginTabsH + 1400 + len(chs)*96 + min(len(descLines), 30)*46 + 400
	img := canvas(w, max(h, c.viewH()))
	ui.Fill(img, img.Rect, apBG)
	p := &page{img: img}
	c.booksTabs(p, "pbt:youtube")
	y := marginTabsH + 20
	apText(img, f.body, mx, y+50, apBlue, "‹ Back")
	p.buttons = append(p.buttons, button{"pb:yt:back", image.Rect(0, y, 300, y+80)})
	y += 90
	tr := image.Rect(mx, y, w-mx, y+(w-2*mx)*9/16)
	shadow(img, tr, radiusCard, 0.15)
	c.pbCover(img, tr, &storeItem{key: v.ID, title: v.Title, author: v.Channel, cover: v.bigThumb()})
	p.buttons = append(p.buttons, button{"pb:yt:play", tr})
	y = tr.Max.Y + 60
	tl := wrapText(f.title, v.Title, w-2*mx)
	for i, l := range tl[:min(len(tl), 3)] {
		apText(img, f.title, mx, y+i*54, apLabel, l)
	}
	y += min(len(tl), 3)*54 + 10
	var meta []string
	for _, s := range []string{ytViews(v.Views), ytAgo(v.Uploaded), ytDur(v.Duration)} {
		if s != "" {
			meta = append(meta, s)
		}
	}
	if st.info != nil {
		meta = nil
		for _, s := range []string{ytViews(st.info.Views), ytAgo(st.info.Uploaded), ytDur(st.info.Duration)} {
			if s != "" {
				meta = append(meta, s)
			}
		}
	}
	apText(img, f.callout, mx, y+10, apSecondary, strings.Join(meta, " · "))
	y += 50
	// The channel, and Follow.
	if v.Channel != "" {
		apText(img, f.headline, mx, y+52, apLabel, clip(f.headline, v.Channel, w-2*mx-330))
		p.buttons = append(p.buttons, button{"pb:yt:opench", image.Rect(mx, y, w-mx-330, y+80)})
		if v.ChannelID != "" {
			on := ytData.following(v.ChannelID)
			r := image.Rect(w-mx-300, y, w-mx, y+80)
			bg, col, label := apLabel, apBG, "Follow"
			if on {
				bg, col, label = apCard2, apLabel, "Following"
			}
			ui.RoundRect(img, r, 40, bg)
			apTextCenter(img, f.headline, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, col, label)
			p.buttons = append(p.buttons, button{"pb:yt:follow", r})
		}
		y += 110
	}
	// Play · Listen · Download · Up Next.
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
	if e, ok := pbLib.recentEntry("yt:" + v.ID); ok && e.Position > 5 {
		play = "▶ " + clockText(e.Position)
	}
	btn(0, "pb:yt:play", play, true)
	btn(1, "pb:yt:listen", "Listen", false)
	dl := "Download"
	if g := c.yt.gets[v.ID]; g != nil {
		frac, state, _ := g.status()
		switch state {
		case "downloading":
			dl = fmt.Sprintf("%.0f%%", frac*100)
		case "failed":
			dl = "Try Again"
		}
	}
	if ytDownloaded(v.ID) {
		dl = "Downloaded"
	}
	btn(2, "pb:yt:download", dl, false)
	q := "Up Next"
	if upNext.has("youtube", v.ID) {
		q = "Queued ✓"
	}
	btn(3, "pb:yt:queue", q, false)
	y += 130
	switch {
	case st.loading:
		apText(img, f.callout, mx, y+30, apSecondary, "Asking YouTube…")
		y += 70
	case st.err != "":
		y = drawParagraphs(img, f.callout, "Couldn't read this video: "+st.err, mx, y+30, w-2*mx, 44, y+250, apRed) + 30
	}
	if len(chs) > 0 {
		apText(img, f.title, mx, y+50, apLabel, "Chapters")
		y += 80
		for i, ch := range chs {
			r := image.Rect(mx, y, w-mx, y+86)
			apText(img, f.callout, r.Min.X+10, r.Min.Y+56, apBlue, clockText(ch.Start))
			apText(img, f.body, r.Min.X+180, r.Min.Y+56, apLabel, clip(f.body, ch.Title, r.Dx()-200))
			p.buttons = append(p.buttons, button{"pb:yt:chapter:" + strconv.Itoa(i), r})
			y += 96
		}
		y += 20
	}
	if desc != "" {
		apText(img, f.title, mx, y+50, apLabel, "Description")
		y += 90
		for i, l := range descLines {
			if i == 30 {
				break
			}
			l = strings.TrimSpace(strings.ReplaceAll(l, "¶", ""))
			apText(img, f.callout, mx, y, apSecondary, l)
			y += 46
		}
	}
	return p
}

func ytDownloaded(id string) bool {
	var d ytDownload
	ok := false
	ytData.do(func() { d, ok = ytData.Files[id] })
	if !ok {
		return false
	}
	_, err := os.Stat(d.Path)
	return err == nil
}

// --- a channel's page ---------------------------------------------------------------------------

func (c *console) ytChannelPage() *page {
	f := apple()
	w, mx := c.s.W, pageGutter
	key := "ch:" + c.yt.channel
	c.ytNeed(key)
	vs, _ := ytListNow(key)
	h := marginTabsH + 500 + len(vs)*255 + 200
	img := canvas(w, max(h, c.viewH()))
	ui.Fill(img, img.Rect, apBG)
	p := &page{img: img}
	c.booksTabs(p, "pbt:youtube")
	y := marginTabsH + 20
	apText(img, f.body, mx, y+50, apBlue, "‹ Back")
	p.buttons = append(p.buttons, button{"pb:yt:back", image.Rect(0, y, 300, y+80)})
	y += 90
	name := c.yt.chName
	if name == "" && len(vs) > 0 {
		name = vs[0].Channel
	}
	apText(img, f.largeTitle, mx, y+70, apLabel, clip(f.largeTitle, name, w-2*mx-330))
	on := ytData.following(c.yt.channel)
	r := image.Rect(w-mx-300, y+10, w-mx, y+90)
	bg, col, label := apLabel, apBG, "Follow"
	if on {
		bg, col, label = apCard2, apLabel, "Following"
	}
	ui.RoundRect(img, r, 40, bg)
	apTextCenter(img, f.headline, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, col, label)
	p.buttons = append(p.buttons, button{"pb:yt:chfollow", r})
	y += 140
	switch {
	case len(vs) == 0 && c.yt.loading[key]:
		apText(img, f.body, mx, y+40, apSecondary, "Loading the channel's videos…")
	case len(vs) == 0 && c.yt.errs[key] != "":
		drawParagraphs(img, f.callout, "Couldn't load: "+c.yt.errs[key], mx, y+40, w-2*mx, 44, y+300, apSecondary)
	}
	for _, v := range vs {
		y = c.ytListRow(p, v, y)
	}
	return p
}

// --- playing ---------------------------------------------------------------------------------------

// ytPrepare asks YouTube for a video's addresses (in the player, off the screen's lock).
func ytPrepare(id string) func(*videoReq) error {
	return func(r *videoReq) error {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		in, err := ytVideoInfo(ctx, id)
		if err != nil {
			return fmt.Errorf("YouTube: %s", shortErr(err))
		}
		if in.Live {
			return fmt.Errorf("live streams can't be played here yet")
		}
		pick, ok := pickFormats(in.Formats, 480, false)
		if !ok {
			return fmt.Errorf("YouTube offered no picture this tablet can play")
		}
		r.direct, r.audioURL, r.ua = pick.video.URL, pick.audio.URL, pick.video.Headers["User-Agent"]
		if low, ok := pickFormats(in.Formats, 360, false); ok && low.height < pick.height {
			r.lower = &low
		}
		r.chapters, r.subs = in.Chapters, in.Subs
		for _, s := range in.Subs { // the video's own captions show; automatic ones on CC
			if strings.HasPrefix(s.ID, "yt:") {
				r.subLang = s.Lang
				break
			}
		}
		return nil
	}
}

// playVideoItem opens the player on a video item (YouTube, a video podcast). Caller holds
// drawMu.
func (c *console) playVideoItem(it listenItem) {
	switch it.Kind {
	case "youtube":
		v := ytVideo{ID: it.Key, Title: it.Title, Channel: it.Sub, ChannelID: it.Channel, Duration: it.Duration}
		c.ytPlay(v, -1)
	case "podcast":
		c.pcPlayVideo(it)
	}
}

// ytPlay opens the player on a video (from t seconds; -1: where it stopped). Caller holds
// drawMu.
func (c *console) ytPlay(v ytVideo, t float64) {
	if t < 0 {
		t = pbLib.resume("yt:"+v.ID, "")
	}
	ytData.watched(v)
	req := videoReq{title: v.Title, item: v.item(), start: t, speed: ytData.speed(v.ChannelID), chapters: nil, onEnd: c.queueNext()}
	ch := v.ChannelID
	req.onSpeed = func(s float64) { ytData.setSpeed(ch, s) }
	id := v.ID
	req.segsGet = func() []sbSegment {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		segs, err := sponsorSegments(ctx, id)
		if err != nil {
			log.Printf("youtube: SponsorBlock: %v", err)
		}
		return segs
	}
	var dl ytDownload
	ok := false
	ytData.do(func() { dl, ok = ytData.Files[v.ID] })
	if _, err := os.Stat(dl.Path); ok && err == nil {
		req.local = dl.Path
		ytInfoMu.Lock()
		if in := ytInfoCache[v.ID]; in != nil {
			req.chapters = in.Chapters
		}
		ytInfoMu.Unlock()
	} else {
		req.prepare = ytPrepare(v.ID)
	}
	if a := c.aud; a != nil && a.it.Kind == "youtube" && a.it.Key == v.ID {
		c.listenStop(false) // it was being listened to: the picture takes over
	}
	c.openVideo(req)
}

// --- taps --------------------------------------------------------------------------------------------

func (c *console) ytTap(id string) bool {
	if !strings.HasPrefix(id, "pb:yt:") {
		return false
	}
	yt := &c.yt
	cur := func() (ytVideo, bool) {
		if yt.sel == nil {
			return ytVideo{}, false
		}
		return yt.sel.v, true
	}
	switch {
	case strings.HasPrefix(id, "pb:yt:tab:"):
		yt.tab = strings.TrimPrefix(id, "pb:yt:tab:")
		if yt.tab == "foryou" {
			yt.tab = ""
		}
		c.setScroll(modePlaybox, 0)
		c.showPage()
	case strings.HasPrefix(id, "pb:yt:v:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:yt:v:"))
		if i >= 0 && i < len(yt.items) {
			v := yt.items[i]
			c.transition("push", image.Rectangle{}, func() {
				c.ytOpen(v)
				c.setScroll(modePlaybox, 0)
				c.showPage()
			})
		}
	case id == "pb:yt:back":
		back := 0
		if yt.sel != nil {
			back = yt.sel.scrollY
		}
		c.transition("pop", image.Rectangle{}, func() {
			if yt.sel != nil {
				yt.sel = nil
			} else {
				yt.channel = ""
			}
			c.setScroll(modePlaybox, back)
			c.showPage()
		})
	case id == "pb:yt:clear":
		yt.query, yt.results, yt.searchErr = "", nil, ""
		c.setScroll(modePlaybox, 0)
		c.showPage()
	case id == "pb:yt:edit":
		yt.editing = !yt.editing
		c.showPage()
	case strings.HasPrefix(id, "pb:yt:rmtopic:"):
		ytData.removeTopic(strings.TrimPrefix(id, "pb:yt:rmtopic:"))
		c.showPage()
	case strings.HasPrefix(id, "pb:yt:ch:"):
		yt.channel, yt.chName = strings.TrimPrefix(id, "pb:yt:ch:"), ""
		ytData.do(func() {
			for _, ch := range ytData.Channels {
				if ch.ID == yt.channel {
					yt.chName = ch.Name
				}
			}
		})
		c.transition("push", image.Rectangle{}, func() {
			c.setScroll(modePlaybox, 0)
			c.showPage()
		})
	case id == "pb:yt:opench":
		if v, ok := cur(); ok && v.ChannelID != "" {
			yt.sel, yt.channel, yt.chName = nil, v.ChannelID, v.Channel
			c.transition("push", image.Rectangle{}, func() {
				c.setScroll(modePlaybox, 0)
				c.showPage()
			})
		}
	case id == "pb:yt:follow":
		if v, ok := cur(); ok && v.ChannelID != "" {
			if ytData.toggleFollow(v.ChannelID, v.Channel) {
				c.toastMsg("Following " + v.Channel)
			}
			c.showPage()
		}
	case id == "pb:yt:chfollow":
		name := yt.chName
		if vs, _ := ytListNow("ch:" + yt.channel); name == "" && len(vs) > 0 {
			name = vs[0].Channel
		}
		if ytData.toggleFollow(yt.channel, name) {
			if l, ok := ytMem["ch:"+yt.channel]; ok {
				ytData.setList("ch:"+yt.channel, l.Videos)
			}
			c.toastMsg("Following " + name)
		}
		c.showPage()
	case id == "pb:yt:play":
		if v, ok := cur(); ok {
			c.ytPlay(v, -1)
		}
	case strings.HasPrefix(id, "pb:yt:chapter:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:yt:chapter:"))
		if v, ok := cur(); ok && yt.sel.info != nil && i >= 0 && i < len(yt.sel.info.Chapters) {
			c.ytPlay(v, yt.sel.info.Chapters[i].Start)
		}
	case id == "pb:yt:listen":
		if v, ok := cur(); ok {
			ytData.watched(v)
			c.listen(videoItem(v, false))
			c.toastMsg("Listening: it plays on in every tab")
			c.showPage()
		}
	case id == "pb:yt:download":
		v, ok := cur()
		if !ok || ytDownloaded(v.ID) {
			break
		}
		if g := yt.gets[v.ID]; g != nil {
			if _, state, _ := g.status(); state == "downloading" {
				break
			}
		}
		if yt.gets == nil {
			yt.gets = map[string]*ytGet{}
		}
		yt.gets[v.ID] = startYtDownload(v, func() {
			drawMu.Lock()
			defer drawMu.Unlock()
			if c.pb.view == "youtube" {
				c.pbRedrawSoon()
			}
		})
		c.toastMsg("Downloading to Movies/YouTube")
		c.showPage()
	case strings.HasPrefix(id, "pb:yt:dlstop:"):
		if g := yt.gets[strings.TrimPrefix(id, "pb:yt:dlstop:")]; g != nil {
			g.cancel()
		}
		c.showPage()
	case id == "pb:yt:queue":
		if v, ok := cur(); ok {
			if upNext.has("youtube", v.ID) {
				upNext.remove("youtube", v.ID)
			} else {
				upNext.add(videoItem(v, true), false)
				c.toastMsg("Added to Up Next")
			}
			c.showPage()
		}
	default:
		return false
	}
	return true
}

// ytSearchNow searches (in the background; the page shows the results when they come).
// Caller holds drawMu.
func (c *console) ytSearchNow(q string) {
	yt := &c.yt
	yt.query, yt.results, yt.searchErr, yt.searching = q, nil, "", q != ""
	if q == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		vs, err := ytSearch(ctx, q, 30)
		drawMu.Lock()
		defer drawMu.Unlock()
		if yt.query != q {
			return
		}
		yt.searching = false
		if err != nil {
			yt.searchErr = shortErr(err)
			if !ytdlpReady() {
				yt.searchErr = err.Error()
			}
		}
		yt.results = vs
		c.pbRedrawSoon()
	}()
}

// ytSetup gets yt-dlp ready when the tab first opens (Python, QuickJS: once).
func (c *console) ytSetup() {
	if ytdlpReady() || runYtdlpHook != nil {
		return
	}
	if c.yt.loading == nil {
		c.yt.loading, c.yt.errs = map[string]bool{}, map[string]string{}
	}
	if c.yt.loading["setup"] {
		return
	}
	c.yt.loading["setup"] = true
	go func() {
		err := ensureYtdlp(nil)
		drawMu.Lock()
		defer drawMu.Unlock()
		delete(c.yt.loading, "setup")
		if err != nil {
			c.yt.errs["setup"] = err.Error()
		} else {
			delete(c.yt.errs, "setup")
		}
		if c.pb.view == "youtube" {
			c.pbRedrawSoon()
		}
	}()
}
