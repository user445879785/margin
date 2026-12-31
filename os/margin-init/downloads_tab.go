package main

import (
	"bufio"
	"fmt"
	"image"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"margin-init/ui"
)

// Playbox > Downloads (2026-12-05, user: "a separate download tab next to library: a list of
// all downloading elements with the download speed and downloaded data with percentage,
// updating each 20 ms, and the Internet speed"). Every download in one list: torrents (saved
// or streamed while playing), direct films, YouTube videos, podcast episodes; finished and
// failed ones stay listed until a restart. The numbers are redrawn in place every 20 ms (only
// the rows whose text changed, only their strip of the screen); the panel shows ~60 frames a
// second, so that is as live as it can look. The Internet line is what the Wi-Fi receives
// (/proc/net/dev), all programs together.

const dlTick = 20 * time.Millisecond

type dlUI struct {
	stops []func() // the stop buttons, by number ("pb:dlstop:<n>")
	page  *page    // the Downloads page on show (nil: another)
	keys  string   // the rows it was drawn with: a change redraws the page
	rowY  []int
	texts []string
	netY  int
	net   string
	rates map[string]*dlRate // speeds measured here for downloads that don't give one
	once  sync.Once
}

type dlRate struct {
	got   int64
	at    time.Time
	speed float64
}

// dlRow is one download as the tab shows it.
type dlRow struct {
	key, kind, name string
	state           string // "downloading", "streaming", "saved", "failed", "stopped"
	err             string
	frac            float64 // -1: not known
	got, size       int64
	speed           float64
	stop            func()
}

// dlRows collects every download. Caller holds drawMu.
func (c *console) dlRows() []dlRow {
	var rows []dlRow
	for _, j := range engine.activeJobs() {
		st := engine.shownStatus(j)
		name := j.name
		if name == "" {
			name = st.Name
		}
		if name == "" {
			name = "Torrent " + j.hash[:min(8, len(j.hash))]
		}
		r := dlRow{key: "t:" + j.hash, kind: "Film", name: name, state: "downloading", frac: -1, got: st.Done, size: st.Size, speed: st.Speed}
		if !j.download {
			r.kind, r.state = "Film (playing)", "streaming"
		}
		if st.State == "resolving" {
			r.err = "Finding the film's peers…"
		}
		if st.Size > 0 {
			r.frac = float64(st.Done) / float64(st.Size)
		}
		if j.download {
			jj := j
			r.stop = func() { engine.stop(jj) }
		}
		rows = append(rows, r)
	}
	http := func(kind string, d *httpDownload) {
		d.mu.Lock()
		r := dlRow{key: "h:" + d.key, kind: kind, name: d.name, state: d.state, err: d.err, frac: -1, got: d.got, size: d.size}
		d.mu.Unlock()
		if r.state == "cancelled" {
			r.state = "stopped"
		}
		if r.size > 0 {
			r.frac = float64(r.got) / float64(r.size)
		}
		if r.state == "downloading" {
			r.speed = c.dlMeasure(r.key, r.got)
			r.stop = d.cancel
		}
		rows = append(rows, r)
	}
	for _, d := range c.pb.httpDL {
		http("Film", d)
	}
	for _, d := range c.pc.gets {
		http("Podcast", d)
	}
	for _, g := range c.yt.gets {
		g.mu.Lock()
		r := dlRow{key: "y:" + g.v.ID, kind: "YouTube", name: g.v.Title, state: g.state, err: g.err, frac: g.frac, got: g.got, size: g.size, speed: g.speed}
		if g.part == 2 {
			r.kind = "YouTube · sound"
		} else if g.part == 1 {
			r.kind = "YouTube · picture"
		}
		g.mu.Unlock()
		if r.state == "cancelled" {
			r.state = "stopped"
		}
		if r.state == "downloading" {
			r.stop = g.cancel
			if r.speed == 0 && r.got > 0 {
				r.speed = c.dlMeasure(r.key, r.got)
			}
		}
		rows = append(rows, r)
	}
	order := map[string]int{"downloading": 0, "streaming": 1, "failed": 2, "stopped": 3, "saved": 4}
	sort.SliceStable(rows, func(a, b int) bool {
		if order[rows[a].state] != order[rows[b].state] {
			return order[rows[a].state] < order[rows[b].state]
		}
		return rows[a].name < rows[b].name
	})
	return rows
}

// dlMeasure is a download's speed from how much it had the last times it was looked at.
func (c *console) dlMeasure(key string, got int64) float64 {
	if c.dl.rates == nil {
		c.dl.rates = map[string]*dlRate{}
	}
	now := time.Now()
	r := c.dl.rates[key]
	if r == nil {
		c.dl.rates[key] = &dlRate{got: got, at: now}
		return 0
	}
	if d := now.Sub(r.at); d >= 250*time.Millisecond {
		r.speed = 0.6*r.speed + 0.4*float64(got-r.got)/d.Seconds()
		r.got, r.at = got, now
	}
	return r.speed
}

// dlLine is a row's numbers: "45.12% · 512.3 MB of 1.2 GB · 2.3 MB/s · 4:10 left".
func dlLine(r dlRow) string {
	switch r.state {
	case "saved":
		return "Saved" + dlSize(r)
	case "failed":
		return "Failed: " + r.err
	case "stopped":
		return "Stopped"
	}
	if r.err != "" && r.got == 0 {
		return r.err
	}
	var parts []string
	if r.frac >= 0 {
		parts = append(parts, fmt.Sprintf("%.2f%%", r.frac*100))
	}
	if r.size > 0 {
		parts = append(parts, humanBytes(float64(r.got))+" of "+humanBytes(float64(r.size)))
	} else if r.got > 0 {
		parts = append(parts, humanBytes(float64(r.got)))
	}
	parts = append(parts, humanBytes(r.speed)+"/s")
	if r.speed > 1 && r.size > r.got {
		parts = append(parts, clockText(float64(r.size-r.got)/r.speed)+" left")
	}
	return strings.Join(parts, " · ")
}

func dlSize(r dlRow) string {
	if r.size > 0 {
		return " · " + humanBytes(float64(r.size))
	}
	return ""
}

// --- the Internet speed ----------------------------------------------------------------------

var netRate struct {
	mu    sync.Mutex
	rx    int64
	at    time.Time
	speed float64
}

// netSpeed is what the network interfaces receive a second (all but loopback), measured at
// most twice a second and smoothed.
func netSpeed() float64 {
	netRate.mu.Lock()
	defer netRate.mu.Unlock()
	now := time.Now()
	if !netRate.at.IsZero() && now.Sub(netRate.at) < 500*time.Millisecond {
		return netRate.speed
	}
	rx := netReceived()
	if !netRate.at.IsZero() && rx >= netRate.rx {
		s := float64(rx-netRate.rx) / now.Sub(netRate.at).Seconds()
		netRate.speed = 0.5*netRate.speed + 0.5*s
	}
	netRate.rx, netRate.at = rx, now
	return netRate.speed
}

var netDevPath = "/proc/net/dev"

func netReceived() int64 {
	f, err := os.Open(netDevPath)
	if err != nil {
		return 0
	}
	defer f.Close()
	var total int64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.TrimSpace(name) == "lo" {
			continue
		}
		if fs := strings.Fields(rest); len(fs) > 0 {
			n, _ := strconv.ParseInt(fs[0], 10, 64)
			total += n
		}
	}
	return total
}

func (c *console) dlNetText(rows []dlRow) string {
	var sum float64
	n := 0
	for _, r := range rows {
		if r.state == "downloading" || r.state == "streaming" {
			sum += r.speed
			n++
		}
	}
	s := "Internet " + humanBytes(netSpeed()) + "/s"
	if n > 0 {
		s += fmt.Sprintf("   ·   %d downloading at %s/s", n, humanBytes(sum))
	}
	return s
}

// --- the page --------------------------------------------------------------------------------

const dlRowH = 190

func dlKeys(rows []dlRow) string {
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprint(&b, r.key, "|", r.state, "|", r.kind, "|", r.stop != nil, ";")
	}
	return b.String()
}

func (c *console) dlPage() *page {
	f := apple()
	w, mx := c.s.W, pageGutter
	rows := c.dlRows()
	h := 520 + len(rows)*dlRowH + 200
	img := canvas(w, max(h, c.viewH()))
	ui.Fill(img, img.Rect, apBG)
	p := &page{img: img}
	c.booksTabs(p, "pbt:downloads")
	iconBack(img, mx, 216, apLabel) // it was opened from the Library
	apText(img, f.largeTitle, mx+50, 238, apLabel, "Downloads")
	p.buttons = append(p.buttons, button{"pb:dlback", image.Rect(0, 160, 480, 270)})
	d := &c.dl
	d.page, d.keys, d.stops = p, dlKeys(rows), nil
	d.rowY, d.texts = d.rowY[:0], d.texts[:0]
	d.netY = 290
	d.net = c.dlNetText(rows)
	c.dlNetCard(img, d.net)
	y := d.netY + 170
	if len(rows) == 0 {
		apText(img, f.body, mx, y+60, apSecondary, "Nothing is downloading. Films, YouTube videos and")
		apText(img, f.body, mx, y+110, apSecondary, "podcast episodes you download show here.")
	}
	for i, r := range rows {
		d.rowY = append(d.rowY, y)
		d.texts = append(d.texts, "")
		c.dlDrawRow(img, i, r, y)
		if r.stop != nil {
			p.buttons = append(p.buttons, button{"pb:dlstop:" + strconv.Itoa(len(d.stops)), c.dlStopRect(y)})
			d.stops = append(d.stops, r.stop)
		}
		y += dlRowH
	}
	d.once.Do(func() { go c.dlTicker() })
	return p
}

func (c *console) dlNetCard(img *image.RGBA, text string) {
	f := apple()
	r := image.Rect(pageGutter, c.dl.netY, c.s.W-pageGutter, c.dl.netY+140)
	ui.Fill(img, r.Inset(-4), apBG)
	ui.RoundRect(img, r, radiusCard, apCard)
	apText(img, f.caption, r.Min.X+30, r.Min.Y+46, apSecondary, "RIGHT NOW")
	apText(img, f.title, r.Min.X+30, r.Min.Y+108, apLabel, clip(f.title, text, r.Dx()-60))
}

func (c *console) dlStopRect(y int) image.Rectangle {
	x1 := c.s.W - pageGutter
	return image.Rect(x1-120, y+35, x1-20, y+135)
}

// dlDrawRow draws row i (its card, name, kind, bar and numbers) at y; it notes the text drawn.
func (c *console) dlDrawRow(img *image.RGBA, i int, r dlRow, y int) {
	f := apple()
	w, mx := c.s.W, pageGutter
	line := dlLine(r)
	c.dl.texts[i] = fmt.Sprintf("%s|%.4f", line, r.frac)
	card := image.Rect(mx, y, w-mx, y+dlRowH-20)
	ui.Fill(img, card.Inset(-4), apBG)
	ui.RoundRect(img, card, radiusCard, apCard)
	right := card.Max.X - 30
	if r.stop != nil {
		right = card.Max.X - 150
		iconCircleButton(img, c.dlStopRect(y), apRed, "stop")
	}
	apText(img, f.headline, card.Min.X+30, y+50, apLabel, clip(f.headline, r.name, right-card.Min.X-30))
	kind := r.kind
	ink := apSecondary
	switch r.state {
	case "saved":
		ink = rgb(0x34c759)
	case "failed":
		ink = apRed
	}
	apText(img, f.captionBold, card.Min.X+30, y+88, ink, kind)
	bar := image.Rect(card.Min.X+30, y+104, right, y+116)
	ui.RoundRect(img, bar, 6, apCard2)
	fr := r.frac
	if r.state == "saved" {
		fr = 1
	}
	if fr > 0 {
		fill := apBlue
		if r.state == "saved" {
			fill = rgb(0x34c759)
		}
		ui.RoundRect(img, image.Rect(bar.Min.X, bar.Min.Y, bar.Min.X+max(int(float64(bar.Dx())*min(fr, 1)), 12), bar.Max.Y), 6, fill)
	}
	apText(img, f.callout, card.Min.X+30, y+156, ink, clip(f.callout, line, right-card.Min.X-30))
}

// dlTicker redraws what changed on the Downloads page every dlTick, in place.
func (c *console) dlTicker() {
	for range time.Tick(dlTick) {
		drawMu.Lock()
		c.dlRefresh()
		drawMu.Unlock()
	}
}

// dlRefresh: caller holds drawMu.
func (c *console) dlRefresh() {
	d := &c.dl
	pb := &c.pb
	if c.mode != modePlaybox || pb.view != "downloads" || !c.pbTop() || pb.typing || !c.screenOn || c.locked ||
		c.page == nil || c.page != d.page || c.sc.drag {
		return
	}
	rows := c.dlRows()
	if dlKeys(rows) != d.keys || len(rows) != len(d.rowY) {
		c.pbRedraw()
		return
	}
	img := c.page.img
	var dirty []image.Rectangle
	if net := c.dlNetText(rows); net != d.net {
		d.net = net
		c.dlNetCard(img, net)
		dirty = append(dirty, image.Rect(0, d.netY-4, c.s.W, d.netY+144))
	}
	for i, r := range rows {
		if fmt.Sprintf("%s|%.4f", dlLine(r), r.frac) == d.texts[i] {
			continue
		}
		c.dlDrawRow(img, i, r, d.rowY[i])
		dirty = append(dirty, image.Rect(0, d.rowY[i]-4, c.s.W, d.rowY[i]+dlRowH-16))
	}
	if len(dirty) == 0 {
		return
	}
	vh := c.viewH()
	sy := 0
	if img.Rect.Dy() > vh {
		sy = min(max(c.scrollY(), 0), img.Rect.Dy()-vh)
	}
	for _, r := range dirty {
		top, bot := r.Min.Y-sy, r.Max.Y-sy
		top, bot = max(top, c.page.header), min(bot, vh-c.page.footer)
		if top >= bot {
			continue
		}
		c.s.blitRGBA(img.SubImage(image.Rect(0, top+sy, c.s.W, bot+sy)).(*image.RGBA), 0, c.barH+top)
	}
	c.s.Flush()
}

// ytProgress reads the size and speed from a yt-dlp progress line:
// "[download]  45.3% of ~  12.34MiB at    1.23MiB/s ETA 00:10".
func ytProgress(l string) (size int64, speed float64) {
	fs := strings.Fields(l)
	for i := 0; i+1 < len(fs); i++ {
		switch fs[i] {
		case "of":
			v := fs[i+1]
			if v == "~" && i+2 < len(fs) {
				v = fs[i+2]
			}
			size = int64(ytBytes(v))
		case "at":
			speed = ytBytes(strings.TrimSuffix(fs[i+1], "/s"))
		}
	}
	return size, speed
}

func ytBytes(s string) float64 {
	units := []struct {
		suf string
		k   float64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}, {"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}, {"B", 1}}
	s = strings.TrimPrefix(s, "~")
	for _, u := range units {
		if strings.HasSuffix(s, u.suf) {
			v, err := strconv.ParseFloat(strings.TrimSuffix(s, u.suf), 64)
			if err != nil {
				return 0
			}
			return v * u.k
		}
	}
	return 0
}
