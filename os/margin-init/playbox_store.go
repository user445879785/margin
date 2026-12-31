package main

import (
	"context"
	"encoding/json"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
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

	Stars      int      `json:"stars,omitempty"` // how many members of stremio-addons.net starred it
	Categories []string `json:"categories,omitempty"`
	NSFW       bool     `json:"nsfw,omitempty"`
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
	cat   string       // one of storeCats ("" = all)
	sort  string       // "" the most stars first, "name"
	limit int          // entries shown (Show more adds)
	shown []storeAddon // by button number
	note  string       // a message under the list (how to set one up)
}

func (ac *addonCatalogue) path() string { return filepath.Join(playboxDir, "addon-store.json") }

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
	out := make([][]storeAddon, len(srcs)+1)
	errs := make([]error, len(srcs))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); out[len(srcs)] = fetchStars() }()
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

// addonStarsURL is stremio-addons.net's list, with its members' stars and its categories.
var addonStarsURL = "https://stremio-addons.net/api/v0/addons?limit=100&page="

// fetchStars reads it page by page; what came before a problem is kept.
func fetchStars() []storeAddon {
	if addonStarsURL == "" {
		return nil
	}
	page := func(n int) (rows []storeAddon, pages int, err error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var ans struct {
			Addons     json.RawMessage `json:"addons"`
			Data       json.RawMessage `json:"data"`
			Pagination struct {
				TotalPages int `json:"totalPages"`
			} `json:"pagination"`
		}
		if err := getJSON(ctx, addonStarsURL+strconv.Itoa(n), &ans); err != nil {
			return nil, 0, err
		}
		raw := ans.Addons
		if len(raw) == 0 {
			raw = ans.Data
		}
		var list []json.RawMessage
		json.Unmarshal(raw, &list)
		for _, one := range list { // one odd row doesn't lose the others
			var r struct {
				URL        string        `json:"manifestUrl"`
				Manifest   addonManifest `json:"manifest"`
				Stars      int           `json:"stars"`
				NSFW       bool          `json:"nsfw"`
				Categories []struct {
					Name string `json:"name"`
				} `json:"categories"`
			}
			if json.Unmarshal(one, &r) != nil || r.URL == "" {
				continue
			}
			a := storeAddon{URL: r.URL, Manifest: r.Manifest, Stars: r.Stars, NSFW: r.NSFW, From: "stremio-addons.net"}
			for _, c := range r.Categories {
				a.Categories = append(a.Categories, c.Name)
			}
			rows = append(rows, a)
		}
		return rows, ans.Pagination.TotalPages, nil
	}
	out, pages, err := page(1)
	for n := 2; n <= min(pages, 30) && err == nil; n++ {
		var rows []storeAddon
		rows, _, err = page(n)
		out = append(out, rows...)
	}
	log.Printf("playbox: add-on stars: %d add-ons (err %v)", len(out), err)
	return out
}

// mergeAddonLists keeps each add-on once (by address), drops the ones Playbox can't use and
// the ones with no address, and sorts the rest: the most starred first, then the ones that
// bring sources (what makes films play), then by name. Adult ones stay, marked: the store
// shows them only when asked to.
func mergeAddonLists(lists ...[]storeAddon) []storeAddon {
	seen := map[string]int{}
	byID := map[string]storeAddon{}
	var out []storeAddon
	for _, l := range lists {
		for _, a := range l {
			base := addonBase(a.URL)
			if a.Manifest.ID != "" && a.Stars > byID[a.Manifest.ID].Stars {
				byID[a.Manifest.ID] = a
			}
			if base == "" || a.Manifest.Name == "" || len(addonKinds(a.Manifest)) == 0 {
				continue
			}
			if k, ok := seen[base]; ok {
				if a.Stars > out[k].Stars {
					out[k].Stars = a.Stars
				}
				if len(out[k].Categories) == 0 {
					out[k].Categories = a.Categories
				}
				out[k].NSFW = out[k].NSFW || a.NSFW
				continue
			}
			if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				continue
			}
			seen[base] = len(out)
			a.URL = base + "/manifest.json"
			out = append(out, a)
		}
	}
	for i := range out { // the same add-on at another address shares its stars
		if b, ok := byID[out[i].Manifest.ID]; ok && out[i].Stars == 0 {
			out[i].Stars = b.Stars
			if len(out[i].Categories) == 0 {
				out[i].Categories = b.Categories
			}
			out[i].NSFW = out[i].NSFW || b.NSFW
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Stars != out[j].Stars {
			return out[i].Stars > out[j].Stars
		}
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
		cat := strings.TrimPrefix(rest, "cat:")
		pb.store.limit, pb.store.note = 0, ""
		for _, k := range storeCats {
			if strings.EqualFold(k, cat) {
				pb.store.cat = k
			}
		}
	case rest == "more":
		pb.store.limit += 40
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
				"then paste it in the Send to Books page's \"Playbox add-on\" card, or in Install from Link."
			c.pbPush(&pbNav{kind: "setup", title: a.Manifest.Name, part: a.URL})
		}
	}
	return true
}

// pbSetupPage: an add-on that needs settings first.
func (c *console) pbSetupPage(n *pbNav) *page {
	p := c.px("", 1600)
	p.nav("Set up " + n.title)
	p.y += 40
	p.y = pxLines(p.img, p.f.sub, c.pb.store.note, pageGutter, p.y, p.w-2*pageGutter, 0, pxWhite) + 40
	p.button("Open Setup Page", p.w/2, pxWhite, pxBlack, func() {
		c.setMode(modeBrowser)
		c.brGo(addonBase(n.part) + "/configure")
	})
	p.button("Install Without Setup", p.w/2, pxPill, pxPink, func() {
		c.toastMsg("Installing " + n.title)
		go addons.install(n.part)
		c.pbPop()
	})
	return p.done()
}
