package main

import (
	"fmt"
	"image"
	"sort"
	"strconv"
	"strings"
	"time"

	"margin-init/ui"
)

// The Add-ons tab (AddonsView).

// storeCats are the store's chips; "" is every add-on.
var storeCats = []string{"", "Torrents", "Web", "Debrid & Usenet", "Subtitles", "Interface & Catalogs", "Anime", "Live TV", "Music & Radio", "Tracking", adultGroup}

func (a storeAddon) adult() bool { return a.NSFW || a.Manifest.adult() }

// isIn: the add-on belongs to the chip.
func (a storeAddon) isIn(cat string) bool {
	m := a.Manifest
	named := func(names ...string) bool {
		for _, c := range a.Categories {
			for _, n := range names {
				if strings.EqualFold(c, n) {
					return true
				}
			}
		}
		return false
	}
	stream := m.has("stream", "", "")
	torrents := named("torrents") || stream && (m.BehaviorHints.P2P || strings.Contains(strings.ToLower(m.Name+" "+m.Description), "torrent"))
	switch cat {
	case "":
		return true
	case "Torrents":
		return torrents
	case "Web":
		return named("http streams") || stream && !torrents && !named("debrid support", "usenet", "live tv", "radios", "music")
	case "Debrid & Usenet":
		return named("debrid support", "usenet")
	case "Subtitles":
		return named("subtitles") || m.has("subtitles", "", "")
	case "Interface & Catalogs":
		return named("metadata") || !stream && len(m.Catalogs) > 0
	case "Anime":
		return named("anime") || m.anime()
	case "Live TV":
		return named("live tv") || containsStr(m.Types, "tv") || containsStr(m.Types, "channel")
	case "Music & Radio":
		return named("music", "radios", "radio")
	case "Tracking":
		return named("tracking", "trackers")
	case adultGroup:
		return a.adult()
	}
	return false
}

func kindLine(m addonManifest) string {
	parts := addonKinds(m)
	var types []string
	for _, t := range m.Types[:min(len(m.Types), 4)] {
		types = append(types, pxKind(metaItem{Type: t}))
	}
	return dotted(append(parts, strings.Join(types, ", "))...)
}

// addonLogo draws an add-on's logo, or its first letter.
func (p *pxPage) addonLogo(r image.Rectangle, m addonManifest, urlOK bool) {
	rad := r.Dx() * 22 / 100
	u := ""
	if urlOK && strings.HasPrefix(m.Logo, "http") {
		u = m.Logo
	}
	p.art(r, []string{u}, func(img *image.RGBA) {
		if u != "" {
			if cv := covers.get(u, r.Dx(), r.Dy()); cv != nil {
				pxPut(img, r, rad, cv, pxBlack)
				return
			}
		}
		ui.RoundRect(img, r, rad, rgb(0x33121c))
		letter := "?"
		for _, ch := range m.Name {
			letter = strings.ToUpper(string(ch))
			break
		}
		apTextCenter(img, pxDigits(r.Dx()*45/100), (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2, pxPink, letter)
	})
}

// storeButton is an add-on's Install, Set Up or Installed.
func (p *pxPage) storeButton(cy int, url, id, setID string, busy string) {
	c := p.c
	installed := addons.isInstalled(url)
	label, bg, fg := "Install", pxPink, pxWhite
	switch {
	case installed:
		label, bg, fg, id = "Installed", rgb(0x12301b), pxGreen, ""
	case busy == addonBase(url):
		label, bg, id = "", pxCard, ""
	case setID != "":
		label, bg, fg, id = "Set Up", pxPill, pxPink, setID
	case busy != "":
		id = ""
	}
	r := image.Rect(p.w-pageGutter-196, cy-32, p.w-pageGutter, cy+32)
	ui.RoundRect(p.img, r, 32, bg)
	cx := (r.Min.X + r.Max.X) / 2
	if label == "" {
		pxSpinner(p.img, cx, cy, 16, pxWhite)
		return
	}
	apTextCenter(p.img, p.f.capSemi, cx, cy, fg, label)
	switch {
	case installed:
		p.act(r, func() {
			c.pbMenuOpen(r, 1, []pbMenuItem{{label: "Remove", icon: "trash-2", red: true, fn: func() {
				addons.remove(addonBase(url))
				c.pb.discAt = time.Time{}
			}}})
		})
	case id != "":
		p.buttons = append(p.buttons, button{id, r})
	}
}

func (c *console) pbAddonsPage() *page {
	pb := &c.pb
	cfg := pbSettingsNow()
	list, loading, errText := addonCat.snapshot(func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.mode == modePlaybox && c.pb.view == "addons" && c.pbTop() {
			c.pbRedraw()
		}
	})
	addons.mu.Lock()
	busy, msg := addons.busy, addons.msg
	addons.mu.Unlock()
	mine := addons.all()
	p := c.px("pbt:addons", 9000)
	p.big("Add-ons")
	p.field("addonfind", "Search add-ons", pb.addonFind, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+80), true)
	p.y += 112
	q := strings.ToLower(strings.TrimSpace(pb.addonFind))
	if q == "" {
		r := image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+112)
		cy := p.y + 56
		ui.RoundRect(p.img, r, 32, pxCard)
		x := r.Min.X + 30
		for _, a := range mine[:min(len(mine), 4)] {
			p.addonLogo(image.Rect(x, cy-30, x+60, cy+30), a.Manifest, true)
			x += 72
		}
		p.text(p.f.head, x+14, cy+13, pxWhite, "Installed")
		iconChevronRight(p.img, r.Max.X-44, cy, pxDim)
		apTextRight(p.img, p.f.sub, r.Max.X-64, cy+11, pxGrey, strconv.Itoa(len(mine)))
		p.actID("pb:installed", r, func() { c.pbPush(&pbNav{kind: "installed"}) })
		p.y = r.Max.Y + 34
	}
	var chips []pxPillItem
	for _, cat := range storeCats {
		label := cat
		if cat == "" {
			label = "All"
		}
		if cat == adultGroup && !cfg.AdultStore {
			continue
		}
		chips = append(chips, pxPillItem{id: "pb:store:cat:" + cat, label: label, on: cat == pb.store.cat})
	}
	p.pills("storecats", chips)
	p.y += 24
	how := "Most stars"
	if pb.store.sort == "name" {
		how = "Name"
	}
	sy := p.y
	p.group([]pxLineItem{{id: "pb:store:sort", label: "Sort by", value: how + "  ⌄", fn: func() {
		set := func(s string) func() { return func() { pb.store.sort, pb.store.limit = s, 0 } }
		c.pbMenuOpen(image.Rect(p.w-400, sy, p.w-pageGutter, sy+100), 1, []pbMenuItem{{label: "Most stars", on: how != "Name", fn: set("")}, {label: "Name", on: how == "Name", fn: set("name")}})
	}}})
	p.y += 20
	fits := func(texts ...string) bool {
		return q == "" || strings.Contains(strings.ToLower(strings.Join(texts, " ")), q)
	}
	if pb.store.cat == "" {
		first := true
		for _, fa := range featuredAddons {
			if !fits(fa.name, fa.summary, fa.category) {
				continue
			}
			if first {
				p.groupHeader("Featured")
				first = false
			}
			p.need(300)
			x := pageGutter + 116
			ir := image.Rect(pageGutter, p.y+12, pageGutter+88, p.y+100)
			ui.RoundRect(p.img, ir, 20, rgb(0x33121c))
			icon := map[string]string{"Catalogs": "video", "Subtitles": "languages", "Discovery": "search"}[fa.category]
			if icon == "" {
				icon = "layout-grid"
			}
			lucideIcon(p.img, icon, ir.Min.X+44, ir.Min.Y+44, 44, pxPink)
			p.text(p.f.head, x, p.y+44, pxWhite, fa.name)
			p.storeButton(p.y+56, fa.manifest, "pb:install:"+fa.id, "", busy)
			p.y = max(pxLines(p.img, p.f.cap, fa.summary, x, p.y+56, p.w-pageGutter-230-x, 0, pxGrey), p.y+100) + 26
		}
	}
	var match []storeAddon
	for _, a := range list {
		if a.adult() != (pb.store.cat == adultGroup) || !a.isIn(pb.store.cat) || !fits(a.Manifest.Name, a.Manifest.Description, strings.Join(a.Manifest.Types, " ")) {
			continue
		}
		match = append(match, a)
	}
	if pb.store.sort == "name" {
		sort.SliceStable(match, func(i, j int) bool {
			return strings.ToLower(match[i].Manifest.Name) < strings.ToLower(match[j].Manifest.Name)
		})
	}
	head := "All Add-ons"
	if len(list) > 0 {
		head += fmt.Sprintf(" (%d)", len(match))
	}
	p.groupHeader(head)
	pb.store.shown = pb.store.shown[:0]
	switch {
	case len(list) == 0 && (loading || errText == ""):
		p.loading(160)
		apTextCenter(p.img, p.f.sub, p.w/2, p.y-14, pxGrey, "Loading the add-on lists…")
		p.y += 40
	case len(list) == 0:
		p.note(errText)
		r := image.Rect(p.w/2-130, p.y, p.w/2+130, p.y+80)
		ui.RoundRect(p.img, r, 40, pxPill)
		apTextCenter(p.img, p.f.subSemi, p.w/2, p.y+40, pxPink, "Try Again")
		p.buttons = append(p.buttons, button{"pb:store:retry", r})
		p.y += 110
	case len(match) == 0 && q == "":
		p.note("No add-ons in this category.")
	case len(match) == 0:
		p.note("No add-ons match “" + pb.addonFind + "”.")
	}
	if pb.store.limit <= 0 {
		pb.store.limit = 40
	}
	for i, a := range match {
		if i >= pb.store.limit || p.y > 11000 {
			break
		}
		p.need(320)
		m := a.Manifest
		k := strconv.Itoa(len(pb.store.shown))
		pb.store.shown = append(pb.store.shown, a)
		y0, x := p.y, pageGutter+116
		if i > 0 {
			ui.Fill(p.img, image.Rect(x, y0, p.w-pageGutter, y0+1), pxLine)
		}
		p.addonLogo(image.Rect(pageGutter, y0+22, pageGutter+88, y0+110), m, true)
		tw := p.w - pageGutter - 230 - x
		p.text(p.f.head, x, y0+52, pxWhite, clip(p.f.head, m.Name, tw))
		lx := x
		if a.Stars > 0 {
			n := groupDigits(a.Stars)
			pxStar(p.img, x+11, y0+76, 11, pxOrange)
			p.text(p.f.cap, x+28, y0+85, pxOrange, n)
			lx = x + 44 + ui.TextWidth(p.f.cap, n)
		}
		p.text(p.f.cap, lx, y0+85, pxGrey, clip(p.f.cap, kindLine(m), x+tw-lx))
		set := ""
		if m.BehaviorHints.ConfigurationRequired {
			set = "pb:store:set:" + k
		}
		p.storeButton(y0+66, a.URL, "pb:store:i:"+k, set, busy)
		y := y0 + 100
		if d := strings.Join(strings.Fields(m.Description), " "); d != "" {
			y = pxLines(p.img, p.f.cap, d, x, y0+94, tw, 3, pxGrey)
		}
		p.y = max(y, y0+116) + 20
	}
	if left := len(match) - len(pb.store.shown); left > 0 {
		p.need(140)
		label := fmt.Sprintf("Show More (%d left)", left)
		w := ui.TextWidth(p.f.subSemi, label) + 72
		r := image.Rect(p.w/2-w/2, p.y, p.w/2+w/2, p.y+80)
		ui.RoundRect(p.img, r, 40, pxPill)
		apTextCenter(p.img, p.f.subSemi, p.w/2, p.y+40, pxWhite, label)
		p.buttons = append(p.buttons, button{"pb:store:more", r})
		p.y += 110
	}
	if len(list) > 0 {
		p.note(strings.TrimSpace(errText + " ★ is how many members of stremio-addons.net starred it: nobody publishes how many people use an add-on. Lists from Stremio and stremio-addons.net."))
	}
	p.groupHeader("Install from Link")
	p.need(500)
	p.field("addonurl", "https://example.com/manifest.json", pb.addonURL, image.Rect(pageGutter, p.y, p.w-pageGutter-220, p.y+84), false)
	r := image.Rect(p.w-pageGutter-196, p.y, p.w-pageGutter, p.y+84)
	ui.RoundRect(p.img, r, 42, pxPink)
	apTextCenter(p.img, p.f.subSemi, (r.Min.X+r.Max.X)/2, p.y+42, pxWhite, "Install")
	p.buttons = append(p.buttons, button{"pb:installurl", r})
	p.y += 96
	if msg != "" {
		p.y = pxLines(p.img, p.f.cap, msg, pageGutter+30, p.y, p.w-2*pageGutter-60, 4, pxRed) + 8
	}
	p.groupFooter("Type an add-on's manifest link, or a stremio:// link from an add-on's website. From your phone: the “Playbox add-on” card of the Send to Books page.")
	return p.done()
}

// pbInstalledPage: the add-ons on the tablet.
func (c *console) pbInstalledPage() *page {
	mine := addons.all()
	p := c.px("", 4000)
	p.nav("Installed")
	if len(mine) == 0 {
		p.empty("archive", "No Add-ons Yet", "Install one from the list.", "", nil)
		return p.done()
	}
	for i, a := range mine {
		p.need(200)
		y0, x := p.y, pageGutter+116
		if i > 0 {
			ui.Fill(p.img, image.Rect(x, y0, p.w-pageGutter, y0+1), pxLine)
		}
		p.addonLogo(image.Rect(pageGutter, y0+26, pageGutter+88, y0+114), a.Manifest, true)
		tw := p.w - pageGutter - 230 - x
		p.text(p.f.head, x, y0+52, pxWhite, clip(p.f.head, a.Manifest.Name, tw))
		p.text(p.f.cap, x, y0+86, pxGrey, clip(p.f.cap, kindLine(a.Manifest), tw))
		p.text(p.f.cap2, x, y0+118, pxDim, clip(p.f.cap2, hostOf(a.Base), tw))
		r := image.Rect(p.w-pageGutter-196, y0+38, p.w-pageGutter, y0+102)
		ui.RoundRect(p.img, r, 32, pxPill)
		apTextCenter(p.img, p.f.capSemi, (r.Min.X+r.Max.X)/2, y0+70, pxRed, "Remove")
		p.act(r, func() {
			c.pbMenuOpen(r, 1, []pbMenuItem{{label: "Remove " + a.Manifest.Name, icon: "trash-2", red: true, fn: func() { addons.remove(a.Base); c.pb.discAt = time.Time{} }}, {label: "Cancel"}})
		})
		p.y += 140
	}
	return p.done()
}
