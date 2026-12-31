package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A film or series, open: what it is, its sources, and the start of the one Play would open
// loading while the page is read (DetailView and WarmStart on the iPhone).

// pbShow opens a title from any page, with the slide. Caller holds drawMu.
func (c *console) pbShow(it metaItem) { c.pbShowTo(it, false) }

// pbShowTo opens a title; goesOn plays it at once, from where it was left.
func (c *console) pbShowTo(it metaItem, goesOn bool) {
	switch {
	case strings.HasPrefix(it.ID, "yt:"): // from the library: its YouTube page
		c.pbRoot("youtube")
		c.yt.channel = ""
		v := ytVideo{ID: strings.TrimPrefix(it.ID, "yt:"), Title: it.Name, Channel: it.ReleaseInfo}
		if goesOn {
			c.ytPlay(v, -1)
			return
		}
		c.ytOpen(v)
	case strings.HasPrefix(it.ID, "file:"):
		c.openVideo(videoReq{title: it.Name, item: it, local: strings.TrimPrefix(it.ID, "file:"), start: pbLib.resume(it.ID, "")})
	case strings.HasPrefix(it.ID, "lb:"): // a listed film known by Letterboxd's name alone
		c.toastMsg("Finding " + it.Name)
		c.showPage()
		top := c.pbNavTop()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			id := letterboxdFilmID(ctx, strings.TrimPrefix(it.ID, "lb:"))
			drawMu.Lock()
			defer drawMu.Unlock()
			if c.mode != modePlaybox || c.pbNavTop() != top {
				return
			}
			if id == "" {
				c.toastMsg("No IMDb link for this film: add-ons can't find it")
				c.showPage()
				return
			}
			it.ID, it.Poster = id, metahub("poster", id)
			c.pbShowTo(it, goesOn)
		}()
	default:
		c.transition("push", c.fullSheet(), func() {
			c.pbOpen(it)
			if d := c.pb.sel; goesOn {
				d.resumes = true
				if dl, ok := pbCopy(it.ID); ok && !d.info().hasEpisodes() {
					d.resumes = false
					c.showPage()
					c.pbPlayCopy(d, dl)
					return
				}
				if !it.hasEpisodes() && (it.Type == "movie" || it.Type == "") {
					c.pbGoOn(d)
				}
			}
			c.showPage()
		})
	}
}

// pbGoOn: a film opened to go on playing: its sources' page, and the best one starts.
func (c *console) pbGoOn(d *pbDetail) {
	d.resumes, d.playsWhenFound = false, true
	c.pbPut(&pbNav{kind: "sources", d: d})
}

// pbOpen puts a title's page on top and asks for all it shows. Caller holds drawMu.
func (c *console) pbOpen(it metaItem) {
	d := &pbDetail{item: it, asking: true, limit: 25, errs: map[string]string{}, tried: map[string]bool{}, spoilers: map[string]bool{}, stripsAt: -1}
	c.pbPut(&pbNav{kind: "title", d: d})
	d.people = quickPeople(it)
	if id := imdbOf(it.ID); id != "" {
		d.scores = scoreBook.kept(id)
	}
	go c.pbDetails(d)
	if it.Type == "movie" || it.Type == "" { // the others wait: episodes, or sources of their own
		c.pbLoadSources(d, it.ID)
	}
}

// pbFetchMeta asks for a title's details: Cinemeta for IMDb ids (else the add-on it came
// from), then every add-on that knows its kind of id. The first with episodes wins.
func pbFetchMeta(it metaItem) (*metaItem, string) {
	var bases []string
	add := func(b string) {
		if b != "" && !containsStr(bases, b) {
			bases = append(bases, b)
		}
	}
	tt := strings.HasPrefix(it.ID, "tt")
	if tt {
		add(cinemetaBase)
	} else {
		add(it.Origin)
	}
	for _, a := range addons.all() {
		if a.Manifest.has("meta", it.Type, it.ID) {
			add(a.Base)
		}
	}
	add(cinemetaBase)
	typ := it.Type
	if typ == "" {
		typ = "movie"
	}
	var first *metaItem
	var last error
	for _, b := range bases {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		m, err := fetchMeta(ctx, b, typ, it.ID)
		cancel()
		if err != nil || m.ID == "" {
			if err != nil {
				last = err
			}
			continue
		}
		m.Origin = it.Origin
		if !m.hasEpisodes() || len(m.Videos) > 0 {
			return &m, ""
		}
		if first == nil {
			first = &m
		}
	}
	if first == nil && last != nil {
		return nil, "Couldn't load the episode list: " + shortErr(last)
	}
	return first, ""
}

// pbDetails asks for everything a title's page shows but its sources.
func (c *console) pbDetails(d *pbDetail) {
	m, problem := pbFetchMeta(d.item)
	drawMu.Lock()
	if !c.pbHas(d) {
		drawMu.Unlock()
		return
	}
	d.meta, d.metaErr, d.asking, d.done = m, problem, false, true
	it := d.info()
	if len(d.people) == 0 {
		d.people = quickPeople(it)
	}
	switch {
	case it.hasEpisodes():
		if v, ok := d.upNext(); ok {
			d.season = v.Season
			if d.resumes {
				d.resumes = false
				c.pbEpisode(d, v, true)
			} else { // the one Play would open: its sources are looked for right away
				d.episode = v.ID
				c.pbLoadSources(d, v.ID)
			}
		}
	case d.srcFor == "": // a channel, TV...: no episodes, so its own sources
		c.pbLoadSources(d, d.item.ID)
		if d.resumes {
			c.pbGoOn(d)
		}
	}
	c.pbRedraw()
	drawMu.Unlock()
	go c.pbSimilar(d, it)
	c.pbScores(d, it)
}

// pbScores brings the scores, the comments and the people.
func (c *console) pbScores(d *pbDetail, it metaItem) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	put := func(change func()) bool {
		drawMu.Lock()
		defer drawMu.Unlock()
		if !c.pbHas(d) {
			return false
		}
		change()
		c.pbLater()
		return true
	}
	if imdbOf(it.ID) == "" {
		put(func() { d.noScores = true })
		return
	}
	s := scoreBook.get(ctx, it)
	var listed []person
	if s != nil {
		listed = s.People
	}
	if !put(func() {
		d.scores, d.noScores = s, s == nil || s.none()
		faces := false
		for _, p := range d.people {
			faces = faces || p.Photo != ""
		}
		if len(listed) > 0 && !faces { // the whole cast by name while the faces are looked up
			d.people = mergePeople(append([]person(nil), listed[:min(len(listed), 32)]...))
		}
	}) {
		return
	}
	full := people.of(ctx, it, listed)
	if len(full) == 0 || !put(func() { d.people = full }) {
		return
	}
	for _, p := range full {
		if p.Photo == "" {
			faces := people.addFaces(ctx, full, it)
			put(func() { d.people = faces })
			return
		}
	}
}

// pbSimilar brings More Like This: the best known of its first genre.
func (c *console) pbSimilar(d *pbDetail, it metaItem) {
	if len(it.Genres) == 0 || it.Type != "movie" && it.Type != "series" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got, err := fetchCatalogExtra(ctx, cinemetaBase, it.Type, "top", "genre="+strings.ReplaceAll(it.Genres[0], " ", "%20"))
	if err != nil {
		return
	}
	var out []metaItem
	for _, m := range got {
		if m.ID != it.ID && len(out) < 20 && !m.adult() {
			out = append(out, m)
		}
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	if c.pbHas(d) {
		d.similar = out
		c.pbLater()
	}
}

// --- episodes ------------------------------------------------------------------------------------

// ordered are the episodes in order, without the specials.
func (d *pbDetail) ordered() []metaVideo {
	var out []metaVideo
	for _, v := range d.info().Videos {
		if v.Season > 0 {
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Season != out[j].Season {
			return out[i].Season < out[j].Season
		}
		return out[i].episodeNo() < out[j].episodeNo()
	})
	return out
}

// upNext is where to go on: the episode being watched, the one after a finished one, or the
// first.
func (d *pbDetail) upNext() (metaVideo, bool) {
	eps := d.ordered()
	if len(eps) == 0 {
		if vs := d.info().Videos; len(vs) > 0 {
			return vs[0], true
		}
		return metaVideo{}, false
	}
	ids := make([]string, len(eps))
	for i, v := range eps {
		ids[i] = v.ID
	}
	id, finished := pbLib.lastEpisode(d.info().ID, ids)
	for i, v := range eps {
		if v.ID == id {
			if finished && i+1 < len(eps) {
				return eps[i+1], true
			}
			return v, true
		}
	}
	return eps[0], true
}

func (d *pbDetail) episodeNow() (metaVideo, bool) {
	for _, v := range d.info().Videos {
		if v.ID == d.episode && d.episode != "" {
			return v, true
		}
	}
	return metaVideo{}, false
}

func (d *pbDetail) nextEpisode() (metaVideo, bool) {
	eps := d.ordered()
	for i, v := range eps {
		if v.ID == d.episode && i+1 < len(eps) {
			return eps[i+1], true
		}
	}
	return metaVideo{}, false
}

// pbEpisode shows an episode's sources at once, and starts the best one when asked to.
// Caller holds drawMu.
func (c *console) pbEpisode(d *pbDetail, v metaVideo, playing bool) {
	show := func() {
		if n := c.pbNavTop(); n == nil || n.kind != "sources" || n.d != d {
			c.pbPut(&pbNav{kind: "sources", d: d})
		}
	}
	dl, saved := pbCopy(v.ID)
	if v.ID == d.episode && len(d.streams) > 0 && !saved { // its sources are here, one perhaps loading
		if !playing {
			show()
			return
		}
		if s := c.pbPick(d); s != nil {
			d.tried = map[string]bool{}
			d.choseItself = true
			c.pbPlay(d, s)
			return
		}
	}
	if v.ID != d.episode || d.srcFor != v.ID {
		c.pbDropWarm(d)
		d.episode, d.season = v.ID, v.Season
		c.pbLoadSources(d, v.ID)
	}
	if playing && saved {
		d.playsWhenFound = false
		c.pbPlayCopy(d, dl)
		return
	}
	d.playsWhenFound = playing
	show()
	if playing {
		c.pbStartFound(d, d.srcGen, d.loading == 0)
	}
}

func (c *console) pbSeason(d *pbDetail, season int) {
	if season == d.season {
		return
	}
	c.pbDropWarm(d)
	d.season, d.episode, d.srcFor = season, "", ""
	d.streams, d.subs, d.loading, d.loaded = nil, nil, 0, false
	d.srcGen++
}

// --- sources ------------------------------------------------------------------------------------

// matching are the sources that fit the choices, in their order: Play plays the first.
func (d *pbDetail) matching() []*addonStream {
	s := pbSettingsNow()
	return d.match.get(d.streams, s.SourceTags, s.SourceSort, d.info().Name)
}

func (d *pbDetail) playable() []*addonStream {
	return d.every.get(d.streams, "", pbSettingsNow().SourceSort, d.info().Name)
}

// best is what Play takes: the release the last episode came from, else the first the tablet
// plays well.
func (d *pbDetail) best() *addonStream {
	found := d.matching()
	if d.release != "" {
		for _, s := range found {
			if s.Hints.BingeGroup == d.release {
				return s
			}
		}
	}
	for _, s := range found {
		if !s.heavy() {
			return s
		}
	}
	if len(found) > 0 {
		return found[0]
	}
	return nil
}

// pbPick is the source Play opens now: the one that's loading, else the best.
func (c *console) pbPick(d *pbDetail) *addonStream {
	if d.run != nil && d.run.s != nil {
		return d.run.s
	}
	return d.best()
}

// pbLoadSources asks every add-on that serves sources or subtitles for this id, and shows
// them as they come. Caller holds drawMu.
func (c *console) pbLoadSources(d *pbDetail, id string) {
	d.srcGen++
	gen := d.srcGen
	d.srcFor, d.streams, d.subs, d.loaded, d.trouble, d.asked = id, nil, nil, false, nil, 0
	d.sub, d.limit, d.unsupp, d.tried = "", 25, false, map[string]bool{}
	typ := d.info().Type
	if typ == "" {
		typ = "movie"
	}
	for _, v := range d.info().Videos { // some add-ons send a video's sources with its details
		if v.ID == id {
			for _, s := range v.Streams {
				d.streams = mergeStream(d.streams, s)
			}
		}
	}
	type ask struct {
		base, name string
		streams    bool
	}
	var asks []ask
	for _, a := range addons.all() {
		if a.Manifest.has("stream", typ, id) {
			asks = append(asks, ask{a.Base, a.Manifest.Name, true})
			d.asked++
		}
		if a.Manifest.has("subtitles", typ, id) {
			asks = append(asks, ask{a.Base, a.Manifest.Name, false})
		}
	}
	d.loading = len(asks)
	if d.loading == 0 {
		d.loaded = true
		return
	}
	for _, a := range asks {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			var streams []*addonStream
			var subs []addonSubtitle
			var err error
			if a.streams {
				asking.Add(1)
				streams, err = fetchStreams(ctx, a.base, typ, id)
				if err != nil && !answered(err) && ctx.Err() == nil { // the network, not the add-on: once more
					time.Sleep(time.Second)
					streams, err = fetchStreams(ctx, a.base, typ, id)
				}
				asking.Add(-1)
				for _, s := range streams {
					s.Addon = a.name
				}
			} else {
				subs, err = fetchSubtitles(ctx, a.base, typ, id)
			}
			if err != nil {
				log.Printf("playbox: %s %s: %v", a.name, id, err)
			}
			drawMu.Lock()
			defer drawMu.Unlock()
			if d.srcGen != gen || !c.pbHas(d) {
				return
			}
			if a.streams && err != nil {
				d.trouble = append(d.trouble, a.name+": "+shortErr(err))
			}
			said := ""
			for _, s := range streams { // one list from every add-on, the same torrent once
				if messageSource(s) { // "you must sign in": told, not offered as a source
					said = strings.Join(strings.Fields(strings.TrimPrefix(s.Name, a.name)+" "+s.title()), " ")
					said = a.name + ": " + said
					continue
				}
				d.streams = mergeStream(d.streams, s)
			}
			if said != "" {
				d.trouble = append(d.trouble, said)
			}
			known := map[string]bool{}
			for _, s := range d.subs {
				known[s.key()] = true
			}
			for _, s := range subs {
				if !known[s.key()] && s.URL != "" {
					known[s.key()] = true
					d.subs = append(d.subs, s)
				}
			}
			d.loading--
			last := d.loading == 0
			if last {
				d.loaded = true
				if want := pbSettingsNow().SubLang; want != "" && d.sub == "" && containsStr(subLangs(d.subs), want) {
					d.sub = want
				}
			}
			if a.streams && len(streams) > 0 || last {
				c.pbStartFound(d, gen, last)
			}
			c.pbLater()
		}()
	}
}

// pbStartFound: sources that fit are here. A moment later (another add-on may have a better
// one; at once when every one has answered) the best plays, or begins to load. Caller holds
// drawMu.
func (c *console) pbStartFound(d *pbDetail, gen int, now bool) {
	if len(d.matching()) == 0 {
		if now {
			d.playsWhenFound = false
		}
		return
	}
	start := func() {
		if d.srcGen != gen || !c.pbHas(d) || c.mode != modePlaybox {
			return
		}
		if !d.playsWhenFound {
			c.pbWarmUp(d)
			return
		}
		n := c.pbNavTop()
		s := d.best()
		if n == nil || n.d != d || n.kind != "sources" || s == nil {
			return
		}
		d.playsWhenFound, d.choseItself = false, true
		c.pbPlay(d, s)
	}
	if now {
		start()
		return
	}
	time.AfterFunc(2*time.Second, func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		start()
	})
}

// --- the warm start -------------------------------------------------------------------------------

// pbWarm is the start of a film loading while its page is read.
type pbWarm struct {
	s     *addonStream
	job   *tjob
	ready bool // its start is here: Play opens at once
	over  bool // dropped, or the player has it
	part  float64
	speed float64
	peers int
	shown float64 // the part the bar shows, on its way to part
}

const warmLook = 14 * time.Second // what each source gets to show it's fast enough

// pbWarmUp begins to load what Play would open. Caller holds drawMu.
func (c *console) pbWarmUp(d *pbDetail) {
	n := c.pbNavTop()
	if d.run != nil || d.playsWhenFound || c.vid != nil || pbSettingsNow().NoWarm || n == nil && c.pb.sel != d || n != nil && n.d != d ||
		d.info().hasEpisodes() && d.episode == "" || !backgroundRedraws {
		return
	}
	id := d.episode
	if id == "" {
		id = d.item.ID
	}
	if _, saved := pbCopy(id); saved || len(engine.downloadsRunning()) > 0 {
		return
	}
	best := d.best()
	if best == nil || best.playableURL() != "" {
		return
	}
	plan := []*addonStream{best}
	for _, s := range d.matching() {
		if s != best && s.playableURL() == "" && s.isTorrent() && !s.heavy() && len(plan) < 3 {
			plan = append(plan, s)
		}
	}
	w := &pbWarm{s: best}
	d.run = w
	it := d.info()
	length := filmMinutes(it.Runtime) * 60
	// In the background: the torrent client can take a while to start, and the screen must not
	// wait for it.
	go c.pbWarmRun(d, w, plan, it, length)
}

func (c *console) pbWarmRun(d *pbDetail, w *pbWarm, plan []*addonStream, it metaItem, length float64) {
	fastest, top := plan[0], -1.0
	for i := 0; i <= len(plan); i++ {
		s, last := fastest, i == len(plan) || len(plan) == 1
		if i < len(plan) {
			s = plan[i]
		}
		j, err := engine.start(s, false, "", it)
		drawMu.Lock()
		if w.over || err != nil && last {
			if !w.over {
				w.over, d.run = true, nil
				c.pbRedraw()
			}
			mine := err == nil && !c.playing(j)
			drawMu.Unlock()
			if mine {
				engine.stopPlay(j)
			}
			return
		}
		if err != nil {
			drawMu.Unlock()
			continue
		}
		w.s, w.job, w.part, w.speed, w.peers = s, j, 0, 0, 0
		drawMu.Unlock()
		began, half, noted := time.Now(), int64(0), false
		for {
			time.Sleep(250 * time.Millisecond)
			st := engine.shownStatus(j)
			drawMu.Lock()
			if w.over {
				drawMu.Unlock()
				return
			}
			w.part, w.speed, w.peers = st.Start, st.Speed, st.Peers
			if st.Start >= 1 {
				w.ready = true
				c.pbRedraw()
				drawMu.Unlock()
				engine.readAhead(j, 60<<20)
				return
			}
			drawMu.Unlock()
			if st.State == "failed" || st.State == "stopped" {
				break
			}
			if since := time.Since(began); !last {
				if !noted && since >= warmLook/2 {
					half, noted = st.Got, true
				}
				if since >= warmLook {
					speed := float64(st.Got-half) / (warmLook / 2).Seconds()
					if speed > top {
						fastest, top = s, speed
					}
					need := 250000.0
					if length > 0 && st.Size > 0 {
						need = float64(st.Size) / length
					}
					if st.Start < 0.7 && speed < need*1.2 {
						break
					}
					last = true
				}
			}
		}
		engine.stopPlay(j)
		if i == len(plan) {
			break
		}
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	if !w.over {
		w.over, d.run = true, nil
		c.pbRedraw()
	}
}

// playing: the player has this torrent. Caller holds drawMu.
func (c *console) playing(j *tjob) bool {
	v := c.vid
	return v != nil && j != nil && (v.req.job == j || v.req.src != nil && v.req.src.key() == j.key)
}

// pbDropWarm stops a page's background torrent when the page is left without playing.
func (c *console) pbDropWarm(d *pbDetail) {
	if w := d.run; w != nil {
		w.over, d.run = true, nil
		if j := w.job; j != nil && !c.playing(j) {
			go engine.stopPlay(j)
		}
	}
}

// opensAtOnce: nothing left to load.
func (c *console) opensAtOnce(d *pbDetail) bool {
	if d.run != nil {
		return d.run.ready
	}
	b := d.best()
	return b != nil && b.playableURL() != ""
}

// --- playing ---------------------------------------------------------------------------------------

// pbCopy is a title or episode saved on the tablet, if it is.
func pbCopy(id string) (pbDownload, bool) {
	if id != "" {
		for _, dl := range pbLib.downloads() {
			if dl.Episode == id || dl.Episode == "" && dl.ID == id {
				return dl, true
			}
		}
	}
	return pbDownload{}, false
}

// pbPlayCopy plays what's saved on the tablet. Caller holds drawMu.
func (c *console) pbPlayCopy(d *pbDetail, dl pbDownload) {
	c.pbDropWarm(d)
	req := c.pbReq(d)
	req.local = dl.Path
	c.openVideo(req)
}

// pbReq is what the player is told of the title or episode open.
func (c *console) pbReq(d *pbDetail) videoReq {
	it := d.info()
	ep, epLabel := d.episodeInfo()
	title := it.Name
	if epLabel != "" {
		title += " · " + epLabel
		if v, ok := d.episodeNow(); ok && v.name() != "" {
			title += " · " + v.name()
		}
	}
	req := videoReq{title: title, item: it, episode: ep, epLabel: epLabel, start: pbLib.resume(it.ID, ep), subs: d.subs, subLang: d.sub}
	if v, ok := d.nextEpisode(); ok {
		req.hasNext = true
		if !pbSettingsNow().NoAutoNext {
			req.onEnd = func() { c.pbGoTo(d, v) }
		}
	}
	return req
}

// pbGoTo leaves the player for another episode and plays it. Caller holds drawMu.
func (c *console) pbGoTo(d *pbDetail, v metaVideo) {
	c.closeVideo()
	if !c.pbHas(d) {
		c.pbPut(&pbNav{kind: "title", d: d})
	}
	c.pbEpisode(d, v, true)
	if c.mode == modePlaybox {
		c.showPage()
	}
}

// pbPlay opens the player on a source: at once, even while a torrent is still finding its
// peers. Caller holds drawMu.
func (c *console) pbPlay(d *pbDetail, s *addonStream) {
	d.playing, d.release = s.key(), s.Hints.BingeGroup
	if d.tried != nil {
		d.tried[s.key()] = true
	}
	req := c.pbReq(d)
	if w := d.run; w != nil && w.s == s { // the player goes on with it
		w.over, d.run = true, nil
		if w.job != nil {
			req.job = w.job
		}
	} else {
		c.pbDropWarm(d)
	}
	req.alts = alternatives(d.streams, s)
	req.streams, req.cur = d.streams, s
	if found := d.matching(); len(found) > 0 {
		req.streams = found
		if !containsStream(found, s) {
			req.streams = append([]*addonStream{s}, found...)
		}
	}
	if u := s.playableURL(); u != "" {
		req.direct = u
	} else {
		req.src = s // the player starts it, off the screen's lock (and again if it dies)
		if req.job == nil {
			req.job = engine.jobFor(s.key()) // already downloading: no wait at all
		}
	}
	c.openVideo(req)
}

func containsStream(list []*addonStream, s *addonStream) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (v metaVideo) name() string {
	if v.Title != "" {
		return v.Title
	}
	return v.Name
}

func (v metaVideo) runtime() string {
	if v.Runtime != "" {
		return strings.ToUpper(v.Runtime)
	}
	return ""
}

// episodeInfo is the open episode's id and label ("S1 E3"), or "".
func (d *pbDetail) episodeInfo() (string, string) {
	if d.episode == "" {
		return "", ""
	}
	if v, ok := d.episodeNow(); ok {
		return v.ID, fmt.Sprintf("S%d E%d", v.Season, v.episodeNo())
	}
	return d.episode, ""
}

// playLabel is what the play button says, and whether it does something now.
func (c *console) playLabel(d *pbDetail) (label string, can, ready, busy bool) {
	it := d.info()
	if it.hasEpisodes() {
		v, ok := d.upNext()
		if !ok {
			return "No Episodes", false, false, d.asking
		}
		st := pbLib.epStates([]string{v.ID})[v.ID]
		label = "Play"
		if pbLib.resume(it.ID, v.ID) > 1 {
			label = "Resume"
		} else if st.watched {
			label = "Play Again"
		}
		_, saved := pbCopy(v.ID)
		return label + " S" + strconv.Itoa(v.Season) + ", E" + strconv.Itoa(v.episodeNo()), true, saved || v.ID == d.episode && c.opensAtOnce(d), false
	}
	_, saved := pbCopy(it.ID)
	if saved || d.best() != nil {
		label = "Play"
		if pbLib.resume(it.ID, "") > 1 {
			label = "Resume"
		}
		return label, true, saved || c.opensAtOnce(d), false
	}
	if d.loading > 0 || d.asking && !d.loaded {
		return "Finding Sources", false, false, true
	}
	if len(d.playable()) == 0 {
		return "No Source", true, false, false
	}
	return "No Match · See Sources", true, false, false
}

// pbPlayTap is the play button. Caller holds drawMu.
func (c *console) pbPlayTap(d *pbDetail) {
	it := d.info()
	if it.hasEpisodes() {
		if v, ok := d.upNext(); ok {
			c.pbEpisode(d, v, true)
		}
		return
	}
	if dl, ok := pbCopy(it.ID); ok {
		c.pbPlayCopy(d, dl)
		return
	}
	if s := c.pbPick(d); s != nil {
		d.choseItself = true
		c.pbPlay(d, s)
		return
	}
	c.pbPush(&pbNav{kind: "sources", d: d})
}

func (c *console) sourcesProblem(d *pbDetail, odd int) string {
	switch {
	case d.asked == 0:
		return "None of your add-ons provides sources for this title. Install one marked “Sources” in the Add-ons tab."
	case len(d.trouble) > 0:
		return strings.Join(d.trouble, "\n")
	case odd > 0:
		return fmt.Sprintf("%d source(s) were found, but they are not directly playable.", odd)
	}
	return "No installed add-on returned a source for this title."
}
