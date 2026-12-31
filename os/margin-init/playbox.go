package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"margin-init/ui"
)

// The Playbox tab: Playbox (the iPhone app) as a tab of Margin, with the iPhone's look. Its own
// row under the tab bar is the app's tab bar: Home and Search (pbx_home.go), Lists and Library
// (pbx_listsui.go), Add-ons (pbx_store.go), YouTube, Podcasts and Settings (pbx_settings.go).
// Pages opened from them lie on a stack (pbx_nav.go); a title's is pbx_detail.go, what loads
// and plays it pbx_title.go. Play opens the player at once (video.go); a torrent fills in
// while it plays.

type pbSection struct {
	id, title string
	items     []metaItem
	typ       string // the catalog's content type
	src       homeSource
}

type pbUI struct {
	redrawQueued bool   // a redraw waits for the finger or a scroll to end (pbRedraw)
	later        bool   // a redraw is on its way (pbLater)
	view         string // "discover" (Home), "search", "lists", "library", "addons", "settings"...
	nav          []*pbNav
	rootY        int // where the tab's own page was left
	menu         *pbMenu
	holdAt       image.Rectangle       // where a finger was held (a menu opens there)
	filter       filmFilter            // Home's drop-downs
	filtered     *pbPager              // ...and what fits them
	slideAt      time.Time             // when the slides last moved
	browsed      map[string][]metaItem // catalogs that can't search, read whole for one
	notes        []string              // the add-ons that gave a search no answer
	libKind      string                // the library: "", "movie" or "series"
	listFind     string
	listFound    []filmList
	listBusy     bool
	listErr      string
	lbProblem    string
	disc         []pbSection
	discLoading  bool
	discAt       time.Time
	discErr      string
	query        string // the search shown ("" = the catalogs)
	results      []pbSection
	searching    bool
	searchErr    string
	searchStop   context.CancelFunc     // cancels the search still asking when a newer one starts
	searchMemo   map[string][]pbSection // finished searches, so typing back or repeating is instant
	gen          int                    // bumped by each load: late answers to replaced loads are dropped
	typing       bool
	field        string // "search", "addonurl", "addonfind"
	editing      string
	addonURL     string
	addonFind    string
	store        pbStoreUI
	sel          *pbDetail // the title on top, or under the pages opened from it
	savedPager   pbPager   // the saved titles, a part at a time
	homeAsked    bool      // the Home kept on the tablet was read
	scoreAsked   map[string]bool
	ticking      bool   // pbTicker runs
	lbName       string // the Letterboxd name being typed
	lbAsking     bool   // it's being looked up
	lbAsked      bool
	famousAt     time.Time // when the famous lists were last asked for
	cacheBytes   int64     // what the streamed videos take
	cacheKnown   bool
	cacheAt      time.Time
	msg          string
	soundTest    string
	installing   bool // the video player (ffmpeg) is being installed
	httpDL       map[string]*httpDownload
}

// pbDetail is a film or series, open.
type pbDetail struct {
	item    metaItem // as it was tapped
	meta    *metaItem
	metaErr string
	asking  bool // its details are on their way
	done    bool // they came, or won't
	season  int
	episode string // the episode chosen ("" = none yet)
	streams []*addonStream
	subs    []addonSubtitle
	srcFor  string // whose sources these are
	srcGen  int    // each new question's number: late answers to the one before are dropped
	loading int    // add-ons still answering
	loaded  bool
	asked   int               // add-ons asked for sources
	trouble []string          // what went wrong with some
	sub     string            // the subtitle language chosen ("" = off)
	limit   int               // sources shown
	unsupp  bool              // the unavailable sources are shown
	errs    map[string]string // by source
	match   sourceList        // the sources that fit the choices
	every   sourceList        // ...and all that play

	resumes        bool // opened to go on playing
	playsWhenFound bool
	choseItself    bool
	tried          map[string]bool
	release        string // the release the last episode came from: the next is best taken from it
	playing        string // the source playing, or played last
	run            *pbWarm

	scores    *titleScores
	noScores  bool // they were asked and there are none
	people    []person
	similar   []metaItem
	allText   bool
	spoilers  map[string]bool // comments shown though they may tell the story
	stripsAt  int             // which season's episodes were last slid to their place
	stripInit bool
}

func (d *pbDetail) info() metaItem {
	if d.meta != nil {
		m := *d.meta
		if m.Poster == "" {
			m.Poster = d.item.Poster
		}
		if m.Name == "" {
			m.Name = d.item.Name
		}
		if m.Type == "" {
			m.Type = d.item.Type
		}
		return m
	}
	return d.item
}

// --- settings ------------------------------------------------------------------------------

type pbSettings struct {
	PosterCols  int    `json:"posterColumns"`
	NoGestures  bool   `json:"noVerticalGestures,omitempty"`
	Light       bool   `json:"lightPicture,omitempty"` // (before 2026-12-03: half the resolution, now the default)
	Sharp       bool   `json:"sharpPicture,omitempty"` // the whole resolution: sharper, slower on this processor
	SubLang     string `json:"subtitleLanguage,omitempty"`
	Flip        bool   `json:"flipPicture,omitempty"` // the picture turned the other way up
	Volume      int    `json:"volume"`                // percent, 0 to 150
	Sort        string `json:"sourceSort,omitempty"`
	SortChosen  bool   `json:"sourceSortChosen,omitempty"`  // picked by hand since "Starts Fastest" came
	SortChosen2 bool   `json:"sourceSortChosen2,omitempty"` // picked by hand since "Optimal" came (2026-12-04)
	SkipSilence bool   `json:"skipSilence,omitempty"`       // podcasts: quiet stretches shortened
	NoHardware  bool   `json:"noVideoHardware,omitempty"`   // films always on the processor (hwvideo.go)
	NoAutoCC    bool   `json:"noAutoCaptions,omitempty"`    // YouTube: captions start off (2026-12-11: on by default)
	// How subtitles look (video_substyle.go): size -1..2 (0 = medium), colour, background and
	// font as indexes into their lists, delay in seconds (+ = each line later).
	SubSize   int     `json:"subtitleSize,omitempty"`
	SubColour int     `json:"subtitleColour,omitempty"`
	SubBG     int     `json:"subtitleBackground,omitempty"`
	SubFont   int     `json:"subtitleFont,omitempty"`
	SubDelay  float64 `json:"subtitleDelay,omitempty"`

	HiddenLists   []string `json:"hiddenLists,omitempty"` // Home's lists taken away
	AdultHome     bool     `json:"adultOnHome,omitempty"`
	NoAdultSearch bool     `json:"noAdultInSearch,omitempty"`
	AdultStore    bool     `json:"adultInStore,omitempty"`
	SourceTags    string   `json:"sourceTags,omitempty"` // the sources' chips: torrent, web, 4K...
	SourceSort    string   `json:"sourcesBy,omitempty"`
	NoWarm        bool     `json:"noWarmStart,omitempty"`
	NoAutoNext    bool     `json:"noAutoplayNext,omitempty"`
	LBName        string   `json:"letterboxd,omitempty"`
	MDBKey        string   `json:"mdblistKey,omitempty"`
	Searches      []string `json:"searches,omitempty"`
}

var pbClientOnce sync.Once

var (
	pbCfgMu sync.Mutex
	pbCfg   *pbSettings
)

func pbSettingsNow() *pbSettings {
	pbCfgMu.Lock()
	defer pbCfgMu.Unlock()
	if pbCfg == nil {
		pbCfg = &pbSettings{PosterCols: 5, Volume: 100}
		if b, err := os.ReadFile(filepath.Join(playboxDir, "settings.json")); err == nil {
			json.Unmarshal(b, pbCfg)
		}
		pbCfg.PosterCols = min(max(pbCfg.PosterCols, 2), 8)
		pbCfg.Volume = min(max(pbCfg.Volume, 0), 150)
	}
	return pbCfg
}

func (s *pbSettings) save() {
	b, _ := json.MarshalIndent(s, "", "  ")
	os.MkdirAll(playboxDir, 0o755)
	os.WriteFile(filepath.Join(playboxDir, "settings.json"), b, 0o644)
}

// posterSize is a poster's size for the chosen number per row (Playbox's PosterLayout).
func (c *console) posterSize() (w, h, gap int) {
	n := pbSettingsNow().PosterCols
	gap = map[bool]int{true: 18, false: 28}[n >= 6]
	w = (c.s.W - 2*pageGutter - gap*(n-1)) / n
	return w, w * 3 / 2, gap
}

// --- loading -------------------------------------------------------------------------------

// pbRedraw shows the Playbox page again if it's on screen (an answer came in). Caller holds
// drawMu.
func (c *console) pbRedraw() {
	// Something arrived (a row, a feed, thumbnails) while the page is being scrolled or slid:
	// redrawing now yanks the picture from under the finger (2026-12-05: YouTube and Podcasts
	// scrolling glitched). Wait for the motion to end, as Books Home does.
	if c.sc.drag || c.sc.gpuOn || c.sc.cpuOn {
		if !c.pb.redrawQueued {
			c.pb.redrawQueued = true
			time.AfterFunc(300*time.Millisecond, func() {
				drawMu.Lock()
				defer drawMu.Unlock()
				c.pb.redrawQueued = false
				c.pbRedraw()
			})
		}
		return
	}
	// While typing a search the results (and YouTube's suggestions) come in under the keyboard:
	// draw them, then the typed text's bar again (2026-12-05: YouTube and Podcasts searches
	// showed nothing until the keyboard closed).
	if c.mode == modePlaybox && c.screenOn && !c.locked && (!c.pb.typing || c.pb.field == "search" || c.pb.field == "listfind" || c.pb.field == "addonfind" || c.pb.field == "ytsearch" || c.pb.field == "pcsearch") {
		c.showPage()
		if _, inline := c.inlineRect(); c.pb.typing && !inline { // keep the typed text bar above the keyboard
			c.drawTypeBar()
			c.s.Flush()
		}
	}
}

func seasonsOf(videos []metaVideo) []int {
	seen := map[int]bool{}
	var out []int
	for _, v := range videos {
		if !seen[v.Season] {
			seen[v.Season] = true
			out = append(out, v.Season)
		}
	}
	sort.Ints(out)
	return out
}

func episodesOf(videos []metaVideo, season int) []metaVideo {
	var out []metaVideo
	for _, v := range videos {
		if v.Season == season {
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].episodeNo() < out[j].episodeNo() })
	return out
}

// subLangs are the subtitle languages offered, the tablet's own first (Arabic, French,
// English), then the rest alphabetically.
func subLangs(subs []addonSubtitle) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range subs {
		l := strings.ToLower(s.Lang)
		if l == "" {
			l = "und"
		}
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	first := map[string]int{"ara": 1, "ar": 1, "fre": 2, "fra": 2, "fr": 2, "eng": 3, "en": 3}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := first[out[i]], first[out[j]]
		if (a > 0) != (b > 0) {
			return a > 0
		}
		if a != b {
			return a < b
		}
		return out[i] < out[j]
	})
	return out
}

// subsFor are the subtitle files in a language, the add-on's best first.
func subsFor(subs []addonSubtitle, lang string) []addonSubtitle {
	var out []addonSubtitle
	for _, s := range subs {
		l := strings.ToLower(s.Lang)
		if l == "" {
			l = "und"
		}
		if l == lang {
			out = append(out, s)
		}
	}
	return out
}

var langNames = map[string]string{"ara": "العربية", "ar": "العربية", "fre": "Français", "fra": "Français", "fr": "Français",
	"eng": "English", "en": "English", "spa": "Español", "es": "Español", "ger": "Deutsch", "deu": "Deutsch", "de": "Deutsch",
	"ita": "Italiano", "it": "Italiano", "por": "Português", "pob": "Português (BR)", "pt": "Português", "tur": "Türkçe", "tr": "Türkçe",
	"rus": "Русский", "ru": "Русский", "dut": "Nederlands", "nld": "Nederlands", "pol": "Polski", "rum": "Română", "gre": "Ελληνικά",
	"heb": "עברית", "per": "فارسی", "fas": "فارسی", "chi": "中文", "zho": "中文", "jpn": "日本語", "kor": "한국어", "hin": "हिन्दी",
	"swe": "Svenska", "nor": "Norsk", "dan": "Dansk", "fin": "Suomi", "hun": "Magyar", "cze": "Čeština", "ces": "Čeština",
	"und": "Other"}

func langName(l string) string {
	if n := langNames[strings.ToLower(l)]; n != "" {
		return n
	}
	return strings.ToUpper(l)
}

// --- pages ---------------------------------------------------------------------------------

func (c *console) playboxPage() *page {
	pb := &c.pb
	if pb.view == "" {
		pb.view = "discover"
	}
	addons.load()
	addons.mu.Lock()
	addons.changed = func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		if pb.view == "discover" && !pb.discLoading { // new catalogs
			pb.discAt = time.Time{}
		}
		c.pbRedraw()
	}
	addons.mu.Unlock()
	pbChanged = func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		c.pbRedraw()
	}
	pbClientOnce.Do(func() { go engine.client() }) // started early, never while the screen waits
	if backgroundRedraws && !pb.ticking {
		pb.ticking = true
		go c.pbTicker()
	}
	p := c.pbPage()
	if pb.menu != nil {
		p = c.pbMenuOver(p)
	}
	return p
}

// pbPage is the page on top: an opened one, or the tab's own.
func (c *console) pbPage() *page {
	pb := &c.pb
	if n := c.pbNavTop(); n != nil {
		switch n.kind {
		case "sources":
			return c.pbSourcesPage(n.d)
		case "reviews":
			return c.pbReviewsPage(n.d)
		case "person":
			return c.pbPersonPage(n)
		case "grid":
			return c.pbGridPage(n)
		case "list":
			return c.pbListPage(n)
		case "homelists":
			return c.pbHomeListsPage()
		case "letterboxd":
			return c.pbLetterboxdPage()
		case "installed":
			return c.pbInstalledPage()
		case "setup":
			return c.pbSetupPage(n)
		}
	}
	if pb.sel != nil {
		return c.pbDetailPage()
	}
	switch pb.view {
	case "youtube":
		return c.ytPage()
	case "podcasts":
		return c.pcPage()
	case "nowplaying":
		return c.nowPlayingPage()
	case "search":
		return c.pbSearchPage()
	case "lists":
		return c.pbListsPage()
	case "library":
		return c.pbLibraryPage()
	case "downloads":
		return c.dlPage()
	case "addons":
		return c.pbAddonsPage()
	case "settings":
		return c.pbSettingsPage()
	}
	return c.pbHomePage()
}

// pbField draws a text field (a search, an address) and registers it.
func (c *console) pbField(p *page, id, placeholder, value string, r image.Rectangle, search bool) {
	f := apple()
	ui.RoundRect(p.img, r, r.Dy()/2, apCard2)
	x := r.Min.X + 30
	if search {
		iconMagnifier(p.img, r.Min.X+40, (r.Min.Y+r.Max.Y)/2, apSecondary)
		x += 48
	}
	text, col := value, apLabel
	if c.pb.typing && c.pb.field == id && search {
		c.inField = inlineField{mode: c.mode, field: id, r: r, x: x, header: p.header}
	}
	if c.pb.typing && c.pb.field == id {
		text = withCursor(c.pb.editing, c.fieldBack)
	} else if text == "" {
		text, col = placeholder, apSecondary
	}
	for text != "" && ui.TextWidth(f.body, text) > r.Max.X-x-30 {
		text = string([]rune(text)[1:])
	}
	apText(p.img, f.body, x, (r.Min.Y+r.Max.Y)/2+12, col, text)
	p.buttons = append(p.buttons, button{"pb:type:" + id, r})
}

// --- a film's or series' page ----------------------------------------------------------------

func groupDigits(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// clockText is seconds as 1:02:03 or 4:05.
func clockText(sec float64) string {
	t := int(max(sec, 0))
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}

// iconPlayTriangle is a filled triangle pointing right.
func iconPlayTriangle(img *image.RGBA, cx, cy, r int, col color.RGBA) {
	// Centred on its box, then nudged right by an eighth of r so it looks centred (a
	// triangle's weight sits by its flat side). It was 0.27r off to the tip side before.
	left := cx - r*87/100 + r/8
	for dy := -r; dy <= r; dy++ {
		w := (r - abs(dy)) * 2 * 87 / 100
		ui.Fill(img, image.Rect(left, cy+dy, left+w, cy+dy+1), col)
	}
}

// iconCircleButton is a round button with a symbol: play, down, stop, check, pause, back10,
// fwd10.
func iconCircleButton(img *image.RGBA, r image.Rectangle, bg color.RGBA, what string) {
	cx, cy, rad := (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, min(r.Dx(), r.Dy())/2-4
	ui.Circle(img, cx, cy, rad, bg)
	fg := rgb(0xffffff)
	if bg == apCard2 {
		fg = apBlue
	}
	switch what {
	case "play":
		iconPlayTriangle(img, cx, cy, rad/2, fg)
	case "down":
		line(img, cx, cy-rad/2, cx, cy+rad/3, 6, fg)
		line(img, cx-rad/3, cy, cx, cy+rad/3+2, 6, fg)
		line(img, cx+rad/3, cy, cx, cy+rad/3+2, 6, fg)
		ui.Fill(img, image.Rect(cx-rad/2, cy+rad/2, cx+rad/2, cy+rad/2+5), fg)
	case "stop":
		ui.RoundRect(img, image.Rect(cx-rad/3, cy-rad/3, cx+rad/3, cy+rad/3), 4, fg)
	case "check":
		iconCheck(img, cx-14, cy, fg)
	case "pause":
		ui.RoundRect(img, image.Rect(cx-rad/3, cy-rad/2, cx-rad/3+rad/4, cy+rad/2), 3, fg)
		ui.RoundRect(img, image.Rect(cx+rad/3-rad/4, cy-rad/2, cx+rad/3, cy+rad/2), 3, fg)
	case "trash":
		iconTrash(img, cx, cy, fg)
	}
}

// --- the library -----------------------------------------------------------------------------

func (c *console) pbProgressRow(p *page, name, line string, frac float64, stopID string, y int) int {
	f := apple()
	img := p.img
	w, mx := c.s.W, pageGutter
	r := image.Rect(mx, y, w-mx, y+134)
	ui.RoundRect(img, r, radiusCard, apCard)
	apText(img, f.headline, r.Min.X+30, r.Min.Y+48, apLabel, clip(f.headline, name, r.Dx()-180))
	bar := image.Rect(r.Min.X+30, r.Min.Y+70, r.Max.X-150, r.Min.Y+80)
	ui.RoundRect(img, bar, 5, apCard2)
	ui.RoundRect(img, image.Rect(bar.Min.X, bar.Min.Y, bar.Min.X+max(int(float64(bar.Dx())*frac), 10), bar.Max.Y), 5, apBlue)
	apText(img, f.caption, r.Min.X+30, r.Min.Y+116, apSecondary, clip(f.caption, line, r.Dx()-180))
	br := image.Rect(r.Max.X-120, r.Min.Y+17, r.Max.X-20, r.Min.Y+117)
	iconCircleButton(img, br, apRed, "stop")
	p.buttons = append(p.buttons, button{stopID, br})
	return y + 150
}

// --- the add-on store -------------------------------------------------------------------------

// --- settings --------------------------------------------------------------------------------

func cacheSize() int64 {
	var n int64
	filepath.Walk(torrentCacheDir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			n += diskUsage(fi)
		}
		return nil
	})
	return n
}

// --- taps ----------------------------------------------------------------------------------

// playboxTap handles the Playbox tab's buttons. Caller holds drawMu.
func (c *console) playboxTap(id string) bool {
	if !strings.HasPrefix(id, "pb:") && !strings.HasPrefix(id, "pbt:") && !strings.HasPrefix(id, "px:") {
		return false
	}
	pb := &c.pb
	if i, ok := strings.CutPrefix(id, "pb:yt:sug:"); ok { // a YouTube suggestion: search it
		if k, err := strconv.Atoi(i); err == nil && k >= 0 && k < len(c.yt.sugs) {
			pb.typing, pb.field, pb.editing = true, "ytsearch", c.yt.sugs[k]
			c.pbDone(true)
			c.showPage()
		}
		return true
	}
	if pb.typing && id != "pb:type:"+pb.field {
		c.pbDone(false) // a tap elsewhere: what was typed stays
	}
	if strings.HasPrefix(id, "px:") || c.page != nil && c.page.acts[id] != nil { // the page knows what it does
		c.pbRun(id)
		return true
	}
	if c.npTap(id) || c.ytTap(id) || c.pcTap(id) {
		return true
	}
	d := pb.sel
	switch {
	case strings.HasPrefix(id, "pbt:"):
		v := strings.TrimPrefix(id, "pbt:")
		if v == pb.view { // the tab again: back to its top page
			c.yt.sel, c.yt.channel, c.pc.show, c.pc.ep = nil, "", "", nil
		}
		c.pbRoot(v)
	case id == "pb:search":
		switch pb.view { // the search of the tab on show
		case "youtube":
			c.yt.sel, c.yt.channel = nil, ""
			c.setScroll(modePlaybox, 0)
			pb.typing, pb.field, pb.editing, c.fieldBack = true, "ytsearch", c.yt.query, 0
		case "podcasts":
			c.pc.show, c.pc.ep = "", nil
			c.setScroll(modePlaybox, 0)
			pb.typing, pb.field, pb.editing, c.fieldBack = true, "pcsearch", c.pc.query, 0
		default:
			c.pbRoot("search")
			pb.typing, pb.field, pb.editing, c.fieldBack = true, "search", pb.query, 0
		}
		c.skb.visible = true
	case strings.HasPrefix(id, "pb:type:"):
		f := strings.TrimPrefix(id, "pb:type:")
		if !pb.typing || pb.field != f {
			cur := map[string]string{"search": pb.query, "addonurl": pb.addonURL, "addonfind": pb.addonFind, "listfind": pb.listFind, "lbname": pb.lbName, "mdbkey": pbSettingsNow().MDBKey, "ytsearch": c.yt.query, "pcsearch": c.pc.query}[f]
			pb.typing, pb.field, pb.editing, c.fieldBack = true, f, cur, 0
		}
		c.skb.visible = true
	case id == "pb:dlback":
		c.pbRoot("library")
	case id == "pb:back":
		c.pbPop()
		return true
	case strings.HasPrefix(id, "pb:play:") && d != nil:
		if s := c.pbStream(d, strings.TrimPrefix(id, "pb:play:")); s != nil {
			d.choseItself, d.playsWhenFound = false, false
			c.pbPlay(d, s)
			return true
		}
	case strings.HasPrefix(id, "pb:dl:") && d != nil:
		if s := c.pbStream(d, strings.TrimPrefix(id, "pb:dl:")); s != nil {
			c.pbDownload(d, s)
		}
	case strings.HasPrefix(id, "pb:stop:") && d != nil:
		if s := c.pbStream(d, strings.TrimPrefix(id, "pb:stop:")); s != nil {
			if j := engine.jobFor(s.key()); j != nil {
				engine.stop(j)
			}
			if dl := pb.httpDL[s.key()]; dl != nil {
				dl.cancel()
			}
		}
	case strings.HasPrefix(id, "pb:jstop:"):
		if j := engine.job(strings.TrimPrefix(id, "pb:jstop:")); j != nil {
			engine.stop(j)
		}
	case strings.HasPrefix(id, "pb:dlstop:"):
		if i, err := strconv.Atoi(strings.TrimPrefix(id, "pb:dlstop:")); err == nil && i >= 0 && i < len(c.dl.stops) && c.dl.stops[i] != nil {
			c.dl.stops[i]()
		}
	case strings.HasPrefix(id, "pb:hstop:"):
		if dl := pb.httpDL[strings.TrimPrefix(id, "pb:hstop:")]; dl != nil {
			dl.cancel()
		}
	case strings.HasPrefix(id, "pb:rm:"):
		what, eid, _ := strings.Cut(strings.TrimPrefix(id, "pb:rm:"), ":")
		if what == "saved" {
			pbLib.removeSaved(eid)
		} else {
			pbLib.removeRecent(eid)
		}
	case strings.HasPrefix(id, "pb:playdl:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:playdl:"))
		if dls := pbLib.downloads(); i >= 0 && i < len(dls) {
			c.pbPlayDownload(dls[i])
			return true
		}
	case strings.HasPrefix(id, "pb:rmdl:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:rmdl:"))
		if dls := pbLib.downloads(); i >= 0 && i < len(dls) {
			pbLib.removeDownload(dls[i].Path)
			c.toastMsg("Deleted from the tablet")
		}
	case c.pbStoreTap(id):
	case strings.HasPrefix(id, "pb:install:"):
		for _, fa := range featuredAddons {
			if fa.id == strings.TrimPrefix(id, "pb:install:") {
				go addons.install(fa.manifest)
			}
		}
	case id == "pb:installurl":
		if u := strings.TrimSpace(pb.addonURL); u != "" {
			go addons.install(u)
		} else {
			pb.typing, pb.field, pb.editing, c.fieldBack = true, "addonurl", "", 0
			c.skb.visible = true
		}
	case strings.HasPrefix(id, "pb:uninstall:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "pb:uninstall:"))
		if list := addons.all(); i >= 0 && i < len(list) {
			addons.remove(list[i].Base)
			pb.discAt = time.Time{}
		}
	case id == "pb:cols-", id == "pb:cols+":
		cfg := pbSettingsNow()
		cfg.PosterCols = min(max(cfg.PosterCols+map[bool]int{true: 1, false: -1}[id == "pb:cols+"], 2), 8)
		cfg.save()
	case id == "pb:vol-", id == "pb:vol+":
		cfg := pbSettingsNow()
		cfg.Volume = min(max(cfg.Volume+map[bool]int{true: 10, false: -10}[id == "pb:vol+"], 0), 150)
		cfg.save()
	case id == "pb:install-ffmpeg":
		c.installFFmpeg(nil)
	case strings.HasPrefix(id, "pb:snd:"):
		dev := strings.TrimPrefix(id, "pb:snd:")
		if isCallOutput(dev) {
			break // never chosen: it would freeze the sound chip
		}
		if dev == "" {
			os.Remove(marginHome + "/sounddev")
		} else {
			os.WriteFile(marginHome+"/sounddev", []byte(dev), 0o644)
		}
		pb.soundTest = "Playing a chime…"
		go func() {
			msg := testSound()
			drawMu.Lock()
			defer drawMu.Unlock()
			pb.soundTest = msg
			c.pbRedraw()
		}()
	case id == "pb:soundtest":
		pb.soundTest = "Playing…"
		go func() {
			msg := testSound()
			drawMu.Lock()
			defer drawMu.Unlock()
			pb.soundTest = msg
			c.pbRedraw()
		}()
	case id == "pb:emptycache":
		go func() {
			engine.mu.Lock()
			busy := map[string]bool{}
			for h := range engine.jobs {
				busy[h] = true
			}
			engine.mu.Unlock()
			entries, _ := os.ReadDir(torrentCacheDir)
			for _, e := range entries {
				if e.IsDir() && !busy[e.Name()] {
					os.RemoveAll(filepath.Join(torrentCacheDir, e.Name()))
				}
			}
			drawMu.Lock()
			defer drawMu.Unlock()
			c.pb.cacheAt = time.Time{}
			c.toastMsg("Streamed videos cleared")
			c.pbRedraw()
		}()
	}
	c.showPage()
	return true
}

func (c *console) pbStream(d *pbDetail, idx string) *addonStream {
	i, err := strconv.Atoi(idx)
	if err != nil || i < 0 || i >= len(d.streams) {
		return nil
	}
	return d.streams[i]
}

// pbKey takes the keyboard's output while typing in Playbox. Caller holds drawMu.
func (c *console) pbKey(b []byte) {
	pb := &c.pb
	if len(b) == 0 {
		return
	}
	var done bool
	if pb.editing, done = editLine(pb.editing, &c.fieldBack, b, 300); done {
		c.pbDone(true)
		c.showPage()
		return
	}
	c.fieldTyped()
	if pb.field == "pcsearch" { // podcasts: as you type, after a pause (Apple answers fast)
		q := pb.editing
		time.AfterFunc(600*time.Millisecond, func() {
			drawMu.Lock()
			defer drawMu.Unlock()
			if pb.typing && pb.field == "pcsearch" && pb.editing == q && len([]rune(strings.TrimSpace(q))) >= 2 && q != c.pc.query {
				c.pcSearchNow(q)
				c.pbRedraw()
			}
		})
	}
	if pb.field == "ytsearch" { // YouTube's own suggestions as you type (a search takes ~12 s)
		q := pb.editing
		time.AfterFunc(250*time.Millisecond, func() {
			drawMu.Lock()
			still := pb.typing && pb.field == "ytsearch" && pb.editing == q
			drawMu.Unlock()
			if !still || strings.TrimSpace(q) == "" {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sugs, err := ytSuggest(ctx, q)
			drawMu.Lock()
			defer drawMu.Unlock()
			if err != nil || !(pb.typing && pb.field == "ytsearch" && pb.editing == q) {
				return
			}
			c.yt.sugs, c.yt.sugFor = sugs, q
			c.pbRedraw()
		})
	}
	if pb.field == "listfind" || pb.field == "addonfind" {
		q, f := pb.editing, pb.field
		time.AfterFunc(400*time.Millisecond, func() {
			drawMu.Lock()
			defer drawMu.Unlock()
			if !pb.typing || pb.field != f || pb.editing != q {
				return
			}
			if t := strings.TrimSpace(q); f == "listfind" && t != pb.listFind {
				c.listFind(t)
				c.pbRedraw()
			} else if f == "addonfind" && t != pb.addonFind {
				pb.addonFind, pb.store.limit = t, 0
				c.pbRedraw()
			}
		})
	}
	if pb.field == "search" { // search as you type, after a pause (as on the iPhone)
		q := pb.editing
		time.AfterFunc(350*time.Millisecond, func() {
			drawMu.Lock()
			defer drawMu.Unlock()
			if pb.typing && pb.field == "search" && pb.editing == q && len([]rune(strings.TrimSpace(q))) >= 2 && q != pb.query {
				c.pbSearch(q)
				c.pbRedraw()
			}
		})
	}
}

// pbDone finishes typing: a search runs, an add-on installs. Caller holds drawMu.
func (c *console) pbDone(enter bool) {
	pb := &c.pb
	text := strings.TrimSpace(pb.editing)
	pb.typing, pb.editing = false, ""
	c.skb.visible = false
	switch pb.field {
	case "search":
		if text != pb.query || (enter && !pb.searching) {
			c.pbSearch(text)
		}
	case "addonurl":
		pb.addonURL = text
		if enter && text != "" {
			go addons.install(text)
		}
	case "addonfind":
		pb.addonFind = text
	case "listfind":
		if text != pb.listFind {
			c.listFind(text)
		}
	case "lbname":
		pb.lbName, pb.lbProblem = text, ""
		if enter && text != "" {
			c.pbConnectTyped()
		}
	case "mdbkey":
		if cfg := pbSettingsNow(); cfg.MDBKey != text {
			cfg.MDBKey = text
			cfg.save()
		}
	case "ytsearch":
		if text != c.yt.query || enter && !c.yt.searching {
			c.setScroll(modePlaybox, 0)
			c.ytSearchNow(text)
		}
	case "yttopic":
		if text != "" {
			ytData.addTopic(text)
		}
	case "pcsearch":
		if text != c.pc.query || enter && !c.pc.searching {
			c.setScroll(modePlaybox, 0)
			c.pcSearchNow(text)
		}
	}
}

// --- playing and downloading ----------------------------------------------------------------

// pbPlayDownload plays a film saved on the tablet. Caller holds drawMu.
func (c *console) pbPlayDownload(dl pbDownload) {
	it := metaItem{ID: dl.ID, Type: dl.Type, Name: dl.Name, Poster: dl.Poster}
	if it.ID == "" {
		it.ID = "file:" + dl.Path
	}
	c.openVideo(videoReq{title: dl.Name, item: it, local: dl.Path, start: pbLib.resume(it.ID, "")})
}

// pbDownload saves a source to the tablet: a torrent through the engine, a direct stream
// with a plain download. Caller holds drawMu.
func (c *console) pbDownload(d *pbDetail, s *addonStream) {
	it := d.info()
	epID, epLabel := d.episodeInfo()
	it.episode = epID
	name := it.Name
	if epLabel != "" {
		name += " " + strings.ReplaceAll(epLabel, " ", "")
	}
	name += " " + s.quality()
	if u := s.playableURL(); u != "" {
		if c.pb.httpDL == nil {
			c.pb.httpDL = map[string]*httpDownload{}
		}
		c.pb.httpDL[s.key()] = startHTTPDownload(s.key(), u, name, it, func() {
			drawMu.Lock()
			defer drawMu.Unlock()
			c.pbRedraw()
		})
		c.toastMsg("Downloading to Movies")
		return
	}
	if _, err := engine.start(s, true, name, it); err != nil {
		d.errs[s.key()] = err.Error()
		return
	}
	c.toastMsg("Downloading to Movies")
	go c.pbWatchProgress(s.key())
}

// pbWatchProgress redraws the page every couple of seconds while a source's job runs, so
// its line shows the progress.
func (c *console) pbWatchProgress(key string) {
	for {
		time.Sleep(2 * time.Second)
		j := engine.jobFor(key)
		drawMu.Lock()
		if c.mode == modePlaybox && !c.sc.drag && !c.pb.typing && c.screenOn && !c.locked {
			c.showPage()
		}
		drawMu.Unlock()
		if j == nil {
			return
		}
		if st := engine.status(j).State; st == "saved" || st == "failed" || st == "stopped" {
			return
		}
	}
}
