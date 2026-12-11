package main

import (
	"context"
	"encoding/json"
	"image"
	"image/draw"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"margin-init/ui"
)

// The add-on store: every Stremio add-on Playbox can use, from the public add-on lists
// (Stremio's own collection, the community's list, and any installed add-on that lists
// add-ons: the protocol's addon_catalog), with one tap to install. Add-ons are web services
// that answer the protocol (catalogs, details, sources, subtitles): they add rows to
// Discover, new kinds of content (anime, channels, TV...) with their own chips, sources and
// subtitles. They never run code on the tablet, so no add-on can change Margin itself.

// addonCatalogueURLs are the public lists asked, in order (the first to list an add-on wins).
var addonCatalogueURLs = []string{
	"https://api.strem.io/addonscollection.json",
	"https://stremio-addons.net/api/addon_catalog/all/stremio-addons.net.json",
}

// storeAddon is one entry of a list: where its manifest is, and the manifest as listed.
type storeAddon struct {
	URL      string        `json:"transportUrl"`
	Manifest addonManifest `json:"manifest"`
	From     string        `json:"from,omitempty"` // the list it came from (host)
}

type addonCatalogue struct {
	mu      sync.Mutex
	list    []storeAddon
	at      time.Time
	loading bool
	err     string
	read    bool // the copy on the tablet has been read
	writer  laterWrite
}

var addonCat = &addonCatalogue{}

// pbStoreUI is the store page's state.
type pbStoreUI struct {
	cat   string       // "" all, "sources", "catalogs", "subtitles"
	limit int          // entries shown (Show more adds)
	shown []storeAddon // by button number
	note  string       // a message under the list (how to set one up)
}

func (ac *addonCatalogue) path() string { return filepath.Join(playboxDir, "addon-catalogue.json") }

// snapshot gives the list, reading the tablet's copy the first time, and starts a refresh
// in the background when it's older than a day. done is called (not under any lock) when a
// refresh ends.
func (ac *addonCatalogue) snapshot(done func()) (list []storeAddon, loading bool, errText string) {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	if !ac.read {
		ac.read = true
		var saved struct {
			At   time.Time    `json:"at"`
			List []storeAddon `json:"list"`
		}
		if b, err := os.ReadFile(ac.path()); err == nil && json.Unmarshal(b, &saved) == nil {
			ac.list, ac.at = saved.List, saved.At
		}
	}
	if !ac.loading && (len(ac.list) == 0 && time.Since(ac.at) > 30*time.Second || time.Since(ac.at) > 24*time.Hour) {
		ac.loading = true
		go ac.refresh(done)
	}
	return ac.list, ac.loading, ac.err
}

// refresh asks every list at once (and the installed add-ons that list add-ons), merges them
// and keeps the result on the tablet.
func (ac *addonCatalogue) refresh(done func()) {
	type src struct{ u, from string }
	var srcs []src
	for _, u := range addonCatalogueURLs {
		srcs = append(srcs, src{u, hostOf(u)})
	}
	for _, a := range addons.all() {
		if !a.Manifest.has("addon_catalog", "", "") {
			continue
		}
		for _, c := range a.Manifest.AddonCatalogs {
			srcs = append(srcs, src{a.Base + "/addon_catalog/" + url.PathEscape(c.Type) + "/" + url.PathEscape(c.ID) + ".json", a.Manifest.Name})
		}
	}
	out := make([][]storeAddon, len(srcs))
	errs := make([]error, len(srcs))
	var wg sync.WaitGroup
	for i, s := range srcs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			out[i], errs[i] = fetchAddonList(ctx, s.u)
			for k := range out[i] {
				out[i][k].From = s.from
			}
			log.Printf("playbox: add-on list %s: %d add-ons (err %v)", s.u, len(out[i]), errs[i])
		}()
	}
	wg.Wait()
	merged := mergeAddonLists(out...)
	ac.mu.Lock()
	ac.loading = false
	ac.at = time.Now()
	if len(merged) > 0 {
		ac.list, ac.err = merged, ""
		b, _ := json.Marshal(struct {
			At   time.Time    `json:"at"`
			List []storeAddon `json:"list"`
		}{ac.at, merged})
		ac.writer.write(ac.path(), b)
	} else if len(ac.list) == 0 {
		ac.err = "Couldn't reach the add-on lists."
		for _, e := range errs {
			if e != nil {
				ac.err += " (" + shortErr(e) + ")"
				break
			}
		}
	}
	ac.mu.Unlock()
	if done != nil {
		done()
	}
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil {
		return p.Host
	}
	return u
}

// fetchAddonList reads one list: a JSON array of entries (Stremio's collection) or an
// object {"addons": [...]} (the protocol's addon_catalog answer).
func fetchAddonList(ctx context.Context, u string) ([]storeAddon, error) {
	var raw json.RawMessage
	if err := getJSON(ctx, u, &raw); err != nil {
		return nil, err
	}
	return parseAddonList(raw)
}

func parseAddonList(raw []byte) ([]storeAddon, error) {
	var list []storeAddon
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, nil
	}
	var obj struct {
		Addons []storeAddon `json:"addons"`
	}
	err := json.Unmarshal(raw, &obj)
	return obj.Addons, err
}

// mergeAddonLists keeps each add-on once (by address), drops adult ones, the ones Playbox
// can't use and the ones with no address, and sorts the rest: the ones that bring sources
// first (what makes films play), then by name.
func mergeAddonLists(lists ...[]storeAddon) []storeAddon {
	seen := map[string]bool{}
	var out []storeAddon
	for _, l := range lists {
		for _, a := range l {
			base := addonBase(a.URL)
			if base == "" || seen[base] || a.Manifest.BehaviorHints.Adult || a.Manifest.Name == "" || len(addonKinds(a.Manifest)) == 0 {
				continue
			}
			if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				continue
			}
			seen[base] = true
			a.URL = base + "/manifest.json"
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := out[i].Manifest.has("stream", "", ""), out[j].Manifest.has("stream", "", "")
		if si != sj {
			return si
		}
		return strings.ToLower(out[i].Manifest.Name) < strings.ToLower(out[j].Manifest.Name)
	})
	return out
}

// addonKinds says what an add-on brings to Playbox, in words; empty = nothing Playbox uses.
func addonKinds(m addonManifest) []string {
	var k []string
	if m.has("stream", "", "") {
		k = append(k, "Sources")
	}
	if len(m.Catalogs) > 0 {
		k = append(k, "Catalogs")
	} else if m.has("meta", "", "") && len(m.Resources) > 0 {
		k = append(k, "Details")
	}
	if m.has("subtitles", "", "") {
		k = append(k, "Subtitles")
	}
	if m.has("addon_catalog", "", "") || len(m.AddonCatalogs) > 0 {
		k = append(k, "Add-on lists")
	}
	return k
}

// addonInCat: the add-on belongs to the store's chip.
func addonInCat(m addonManifest, cat string) bool {
	if cat == "" {
		return true
	}
	for _, k := range addonKinds(m) {
		switch {
		case cat == "sources" && k == "Sources",
			cat == "catalogs" && (k == "Catalogs" || k == "Details"),
			cat == "subtitles" && k == "Subtitles":
			return true
		}
	}
	return false
}

// discoverTypes are the content types Discover's rows hold, when there are more than films and
// series (then each gets a chip); nil otherwise.
func discoverTypes(secs []pbSection) []string {
	var types []string
	seen := map[string]bool{}
	extra := false
	for _, s := range secs {
		if s.typ == "" || seen[s.typ] {
			continue
		}
		seen[s.typ] = true
		types = append(types, s.typ)
		if s.typ != "movie" && s.typ != "series" {
			extra = true
		}
	}
	if !extra {
		return nil
	}
	return types
}

// pbStoreSection draws the catalogue part of the store page from y and gives the y after it.
func (c *console) pbStoreSection(p *page, y int, q, busy string) int {
	f := apple()
	pb := &c.pb
	img := p.img
	w, mx := c.s.W, pageGutter
	list, loading, errText := addonCat.snapshot(func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.mode == modePlaybox && c.pb.view == "addons" && c.pb.sel == nil {
			c.pbRedraw()
		}
	})
	var match []storeAddon
	for _, a := range list {
		m := a.Manifest
		if !addonInCat(m, pb.store.cat) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(m.Name+" "+m.Description+" "+strings.Join(addonKinds(m), " ")+" "+strings.Join(m.Types, " ")), q) {
			continue
		}
		match = append(match, a)
	}
	title := "All Add-ons"
	if len(match) > 0 {
		title += " (" + strconv.Itoa(len(match)) + ")"
	}
	apText(img, f.title, mx, y+50, apLabel, title)
	y += 80
	segmented(p, image.Rect(mx, y, w-mx, y+80),
		[]string{"pb:store:cat:", "pb:store:cat:sources", "pb:store:cat:catalogs", "pb:store:cat:subtitles"},
		[]string{"All", "Sources", "Catalogs", "Subtitles"}, "pb:store:cat:"+pb.store.cat, apBG, apLabel)
	y += 110
	switch {
	case len(list) == 0 && loading:
		for k := 0; k < 3; k++ {
			ui.RoundRect(img, image.Rect(mx, y, w-mx, y+150), radiusCard, apCard2)
			y += 166
		}
	case len(list) == 0:
		apText(img, f.callout, mx, y+40, apSecondary, errText)
		r := image.Rect(mx, y+80, mx+300, y+170)
		ui.RoundRect(img, r, 45, apBlue)
		apTextCenter(img, f.headline, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, apOnBlue, "Try Again")
		p.buttons = append(p.buttons, button{"pb:store:retry", r})
		y += 200
	case len(match) == 0:
		apText(img, f.callout, mx, y+40, apSecondary, "No add-on matches.")
		y += 90
	}
	if pb.store.limit <= 0 {
		pb.store.limit = 30
	}
	pb.store.shown = pb.store.shown[:0]
	for i, a := range match {
		if i >= pb.store.limit {
			break
		}
		m := a.Manifest
		k := len(pb.store.shown)
		pb.store.shown = append(pb.store.shown, a)
		r := image.Rect(mx, y, w-mx, y+170)
		ui.RoundRect(img, r, radiusCard, apCard)
		ir := image.Rect(r.Min.X+24, r.Min.Y+37, r.Min.X+120, r.Min.Y+133)
		drawAddonLogo(img, ir, m)
		x := ir.Max.X + 26
		tw := r.Max.X - 260 - x
		apText(img, f.headline, x, r.Min.Y+50, apLabel, clip(f.headline, m.Name, tw))
		line := strings.Join(addonKinds(m), " · ")
		var tl []string
		for _, t := range m.Types {
			if len(tl) == 3 {
				break
			}
			tl = append(tl, typeLabel(t))
		}
		if len(tl) > 0 {
			line += "  —  " + strings.Join(tl, ", ")
		}
		apText(img, f.caption, x, r.Min.Y+90, apBlue, clip(f.caption, line, tw))
		apText(img, f.caption, x, r.Min.Y+130, apSecondary, clip(f.caption, strings.Join(strings.Fields(m.Description), " "), tw))
		br := image.Rect(r.Max.X-230, r.Min.Y+50, r.Max.X-24, r.Min.Y+120)
		installed := addons.isInstalled(a.URL)
		label, bg, fg, id := "Install", apBlue, apOnBlue, "pb:store:i:"+strconv.Itoa(k)
		switch {
		case installed:
			label, bg, fg, id = "Installed", apCard2, apSecondary, ""
		case busy == addonBase(a.URL):
			label, bg, fg, id = "Installing…", apCard2, apSecondary, ""
		case m.BehaviorHints.ConfigurationRequired:
			label, bg, fg, id = "Set Up", apCard2, apBlue, "pb:store:set:"+strconv.Itoa(k)
		case busy != "":
			id = ""
		}
		ui.RoundRect(img, br, 35, bg)
		apTextCenter(img, f.headline, (br.Min.X+br.Max.X)/2, (br.Min.Y+br.Max.Y)/2, fg, label)
		if id != "" {
			p.buttons = append(p.buttons, button{id, br})
		}
		y += 186
	}
	if len(match) > pb.store.limit {
		r := image.Rect(mx, y, w-mx, y+96)
		ui.RoundRect(img, r, radiusCard, apCard)
		apTextCenter(img, f.headline, w/2, (r.Min.Y+r.Max.Y)/2, apBlue, "Show "+strconv.Itoa(min(30, len(match)-pb.store.limit))+" More")
		p.buttons = append(p.buttons, button{"pb:store:more", r})
		y += 120
	}
	if pb.store.note != "" {
		y = drawParagraphs(img, f.callout, pb.store.note, mx, y+10, w-2*mx, 44, y+400, apSecondary) + 20
	}
	return y
}

// pbStoreHeight is how tall the catalogue part can get (for the page's canvas).
func (c *console) pbStoreHeight() int {
	n := c.pb.store.limit
	if n <= 0 {
		n = 30
	}
	return 600 + n*186 + 300
}

// drawAddonLogo draws the add-on's logo in r, or its first letter on a colour.
func drawAddonLogo(img *image.RGBA, r image.Rectangle, m addonManifest) {
	if m.Logo != "" && strings.HasPrefix(m.Logo, "http") {
		if cv := covers.get(m.Logo, r.Dx(), r.Dy()); cv != nil {
			ui.RoundRect(img, r, 20, apCard2)
			draw.Draw(img, r, cv, cv.Rect.Min, draw.Over)
			return
		}
	}
	palette := []uint32{0x5e5ce6, 0x0a84ff, 0x30d158, 0xff9f0a, 0xbf5af2, 0xff375f, 0x64d2ff}
	h := 0
	for _, ch := range m.Name {
		h = h*31 + int(ch)
	}
	ui.RoundRect(img, r, 20, rgb(palette[(h&0x7fffffff)%len(palette)]))
	letter := "?"
	for _, ch := range m.Name {
		letter = strings.ToUpper(string(ch))
		break
	}
	apTextCenter(img, apple().title, (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, rgb(0xffffff), letter)
}

// pbStoreTap handles the store's buttons. Caller holds drawMu.
func (c *console) pbStoreTap(id string) bool {
	pb := &c.pb
	rest, ok := strings.CutPrefix(id, "pb:store:")
	if !ok {
		return false
	}
	at := func(s string) (storeAddon, bool) {
		k, err := strconv.Atoi(s)
		if err != nil || k < 0 || k >= len(pb.store.shown) {
			return storeAddon{}, false
		}
		return pb.store.shown[k], true
	}
	switch {
	case strings.HasPrefix(rest, "cat:"):
		pb.store.cat, pb.store.limit, pb.store.note = strings.TrimPrefix(rest, "cat:"), 30, ""
	case rest == "more":
		pb.store.limit += 30
	case rest == "retry":
		addonCat.mu.Lock()
		addonCat.at, addonCat.err = time.Time{}, ""
		addonCat.mu.Unlock()
	case strings.HasPrefix(rest, "i:"):
		if a, ok := at(strings.TrimPrefix(rest, "i:")); ok {
			pb.store.note = ""
			c.toastMsg("Installing " + a.Manifest.Name)
			go func() {
				if addons.install(a.URL) == nil {
					drawMu.Lock()
					c.pb.discAt = time.Time{} // its catalogs join Discover
					c.toastMsg(a.Manifest.Name + " installed")
					drawMu.Unlock()
				}
			}()
		}
	case strings.HasPrefix(rest, "set:"):
		if a, ok := at(strings.TrimPrefix(rest, "set:")); ok {
			pb.store.note = a.Manifest.Name + " must be set up on its own website first (it asks for your choices or an account). " +
				"On your phone open " + addonBase(a.URL) + "/configure , pick your settings, copy the install link it gives, " +
				"then paste it in the Send to Books page's \"Playbox add-on\" card, or below in Install from URL."
		}
	}
	return true
}
