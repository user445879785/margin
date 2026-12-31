package main

import (
	"context"
	"crypto/md5"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Who made a title and who plays in it, and what each of them did: People.swift. Wikidata
// gives the people, their pictures and their films; Letterboxd the cast's order; TVmaze the
// faces Wikidata lacks; Wikipedia a few words about each.

type person struct {
	Wiki  string `json:"wiki,omitempty"` // their number on Wikidata; "" when only the name is known
	Name  string `json:"name"`
	Role  string `json:"role,omitempty"` // Director, or who they play
	Photo string `json:"photo,omitempty"`
}

func (p person) initials() string {
	out := ""
	for i, w := range strings.Fields(p.Name) {
		if i < 2 {
			out += string([]rune(w)[:1])
		}
	}
	return out
}

func nameKey(s string) string { return strings.ReplaceAll(plainWords(s), " ", "") }

// commonsThumb is a Wikimedia picture's own small copy. The address Wikidata gives leads
// there over two more, and that way is soon refused when a whole cast loads.
func commonsThumb(address string) string {
	_, file, ok := strings.Cut(address, "/Special:FilePath/")
	if !ok {
		return address
	}
	file, _, _ = strings.Cut(file, "?")
	name, err := url.PathUnescape(file)
	if err != nil {
		return address
	}
	name = strings.ReplaceAll(name, " ", "_")
	sum := fmt.Sprintf("%x", md5.Sum([]byte(name)))
	safe := url.PathEscape(name)
	return "https://thumb.wikimedia.org/wikipedia/commons/thumb/" + sum[:1] + "/" + sum[:2] + "/" + safe + "/250px-" + safe
}

func wikiNumber(address string) string {
	n := address[strings.LastIndex(address, "/")+1:]
	if !re(`^Q\d+$`).MatchString(n) {
		return ""
	}
	return n
}

type workPart struct {
	name  string
	items []metaItem
}

// personWork is what someone did, best known first, and who they are.
type personWork struct {
	parts              []workPart
	about, life, photo string
}

type crewRow struct {
	p                  person
	part, order, known int
}

type peopleBook struct {
	mu      sync.Mutex
	crews   map[string][]crewRow
	found   map[string]person
	asked   map[string]bool
	faces   map[string]string
	faceAsk map[string]bool
	works   map[string]*personWork
}

func newPeopleBook() *peopleBook {
	return &peopleBook{crews: map[string][]crewRow{}, found: map[string]person{}, asked: map[string]bool{},
		faces: map[string]string{}, faceAsk: map[string]bool{}, works: map[string]*personWork{}}
}

var people = newPeopleBook()

// quickPeople is what the title's own page says, before anything else answered.
func quickPeople(m metaItem) []person {
	var out []person
	for _, d := range m.Directors {
		out = append(out, person{Name: d, Role: "Director"})
	}
	for _, a := range m.Cast {
		out = append(out, person{Name: a})
	}
	return mergePeople(out)
}

// mergePeople: everyone once; who directs and plays too has both under the name.
func mergePeople(list []person) []person {
	at := map[string]int{}
	var out []person
	for _, p := range list {
		k := nameKey(p.Name)
		i, ok := at[k]
		if !ok {
			at[k] = len(out)
			out = append(out, p)
			continue
		}
		o := &out[i]
		var roles []string
		if o.Role != "" {
			roles = strings.Split(o.Role, " · ")
		}
		if p.Role != "" && !containsStr(roles, p.Role) && len(roles) < 2 {
			o.Role = strings.Join(append(roles, p.Role), " · ")
		}
		if o.Wiki == "" {
			o.Wiki = p.Wiki
		}
		if o.Photo == "" {
			o.Photo = p.Photo
		}
	}
	return out
}

// of lists directors and creators, then the cast in its own order, then the writers. listed:
// Letterboxd's cast, which knows new films earlier; Wikidata adds the pictures.
func (b *peopleBook) of(ctx context.Context, m metaItem, listed []person) []person {
	id := imdbOf(m.ID)
	b.mu.Lock()
	rows, have := b.crews[id]
	b.mu.Unlock()
	for try := 0; try < 2 && !have && id != "" && ctx.Err() == nil; try++ {
		if r, err := fetchCrew(ctx, id); err == nil {
			rows, have = r, true
			b.mu.Lock()
			if len(b.crews) > 60 {
				clear(b.crews)
			}
			b.crews[id] = r
			b.mu.Unlock()
		}
	}
	known := map[string]person{}
	of := func(part int) []person {
		var out []person
		for _, r := range rows {
			if r.part == part {
				out = append(out, r.p)
			}
		}
		return out
	}
	for _, r := range rows {
		if _, ok := known[nameKey(r.p.Name)]; !ok {
			known[nameKey(r.p.Name)] = r.p
		}
	}
	var top, actors []person
	for _, p := range listed {
		if p.Role == "Director" {
			top = append(top, p)
		} else {
			actors = append(actors, p)
		}
	}
	if len(top) == 0 {
		top = of(0)
	}
	if len(top) == 0 {
		for _, d := range m.Directors {
			top = append(top, person{Name: d, Role: "Director"})
		}
	}
	// A series has a director for nearly every episode: they come after the cast.
	var many []person
	if len(top) > 3 {
		many, top = top[:min(len(top), 10)], nil
	}
	all := append(append([]person(nil), top...), of(2)...)
	if len(actors) == 0 {
		first := map[string]int{}
		for i, n := range m.Cast {
			first[nameKey(n)] = i + 1
		}
		var play []crewRow
		for _, r := range rows {
			if r.part == 1 {
				play = append(play, r)
			}
		}
		place := func(r crewRow) int {
			if i := first[nameKey(r.p.Name)]; i > 0 {
				return i
			}
			return 100
		}
		sort.SliceStable(play, func(i, j int) bool {
			x, y := play[i], play[j]
			if a, b := place(x), place(y); a != b {
				return a < b
			}
			if x.order != y.order {
				return x.order < y.order
			}
			return x.known > y.known
		})
		for _, r := range play {
			actors = append(actors, r.p)
		}
	}
	if len(actors) == 0 {
		for _, n := range m.Cast {
			actors = append(actors, person{Name: n})
		}
	}
	all = append(all, actors[:min(len(actors), 30)]...)
	all = append(all, many...)
	writers := of(3)
	all = append(all, writers[:min(len(writers), 4)]...)

	var strangers []string
	b.mu.Lock()
	for _, p := range all {
		k := nameKey(p.Name)
		if _, ok := known[k]; !ok && !b.asked[k] && !containsStr(strangers, p.Name) {
			strangers = append(strangers, p.Name)
		}
	}
	b.mu.Unlock()
	if len(strangers) > 0 {
		if found, err := peopleNamed(ctx, strangers); err == nil {
			b.mu.Lock()
			if len(b.asked) > 2000 {
				clear(b.asked)
				clear(b.found)
			}
			for _, n := range strangers {
				b.asked[nameKey(n)] = true
			}
			for _, p := range found {
				b.found[nameKey(p.Name)] = p
			}
			b.mu.Unlock()
		}
	}
	b.mu.Lock()
	for i := range all {
		p := &all[i]
		if p.Wiki != "" {
			continue
		}
		k := nameKey(p.Name)
		o, ok := known[k]
		if !ok {
			o, ok = b.found[k]
		}
		if ok {
			p.Wiki, p.Photo = o.Wiki, o.Photo
			if p.Role == "" {
				p.Role = o.Role
			}
		}
	}
	b.mu.Unlock()
	return mergePeople(all)
}

func offScreen(p person) bool {
	return strings.HasPrefix(p.Role, "Director") || strings.HasPrefix(p.Role, "Creator") || strings.HasPrefix(p.Role, "Writer")
}

type mazeFace struct {
	Name  string `json:"name"`
	Image struct {
		Medium string `json:"medium"`
	} `json:"image"`
}

// addFaces fills in pictures from TVmaze for the actors Wikidata has none of, only when it
// knows a single person of that very name.
func (b *peopleBook) addFaces(ctx context.Context, list []person, m metaItem) []person {
	id := imdbOf(m.ID)
	b.mu.Lock()
	askShow := m.Type == "series" && id != "" && !b.faceAsk[id]
	b.mu.Unlock()
	if askShow {
		var show struct {
			ID int `json:"id"`
		}
		var cast []struct {
			Person mazeFace `json:"person"`
		}
		if getJSON(ctx, "https://api.tvmaze.com/lookup/shows?imdb="+id, &show) == nil &&
			getJSON(ctx, "https://api.tvmaze.com/shows/"+strconv.Itoa(show.ID)+"/cast", &cast) == nil {
			b.mu.Lock()
			b.faceAsk[id] = true
			for _, c := range cast {
				if c.Person.Image.Medium != "" {
					b.faces[nameKey(c.Person.Name)] = c.Person.Image.Medium
				}
			}
			b.mu.Unlock()
		}
	}
	var missing []string
	b.mu.Lock()
	for _, p := range list {
		if k := nameKey(p.Name); p.Photo == "" && b.faces[k] == "" && !b.faceAsk[k] && !offScreen(p) && len(missing) < 12 {
			missing = append(missing, p.Name)
		}
	}
	b.mu.Unlock()
	for i := 0; i < len(missing) && ctx.Err() == nil; i += 4 { // it answers twenty questions in ten seconds
		var wg sync.WaitGroup
		for _, n := range missing[i:min(i+4, len(missing))] {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var hits []struct {
					Person mazeFace `json:"person"`
				}
				if getJSON(ctx, "https://api.tvmaze.com/search/people?q="+url.QueryEscape(n), &hits) != nil {
					return
				}
				same, photo := 0, ""
				for _, h := range hits {
					if nameKey(h.Person.Name) == nameKey(n) {
						same++
						photo = h.Person.Image.Medium
					}
				}
				b.mu.Lock()
				b.faceAsk[nameKey(n)] = true
				if same == 1 && photo != "" {
					b.faces[nameKey(n)] = photo
				}
				b.mu.Unlock()
			}()
		}
		wg.Wait()
	}
	out := append([]person(nil), list...)
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range out {
		if out[i].Photo == "" && !offScreen(out[i]) {
			out[i].Photo = b.faces[nameKey(out[i].Name)]
		}
	}
	return out
}

func wikiPicture(a string) string {
	if a == "" {
		return ""
	}
	return commonsThumb(a)
}

func fetchCrew(ctx context.Context, id string) ([]crewRow, error) {
	rows, err := wikidata(ctx, `SELECT ?p ?r (SAMPLE(?l) AS ?n) (SAMPLE(?i) AS ?nm) (SAMPLE(?pi) AS ?pic) (SAMPLE(?cl) AS ?as) ?s (MIN(?o) AS ?ord) WHERE {
  hint:Query hint:optimizer "None" . ?f wdt:P345 "`+id+`" .
  { ?f p:P161 ?st . ?st ps:P161 ?p . BIND(1 AS ?r) OPTIONAL { ?st pq:P1545 ?o } OPTIONAL { ?st pq:P453 ?ch . ?ch rdfs:label ?cl FILTER(LANG(?cl) = "en") } }
  UNION { ?f p:P725 ?st . ?st ps:P725 ?p . BIND(1 AS ?r) OPTIONAL { ?st pq:P453 ?ch . ?ch rdfs:label ?cl FILTER(LANG(?cl) = "en") } }
  UNION { ?f wdt:P57 ?p . BIND(0 AS ?r) } UNION { ?f wdt:P170 ?p . BIND(2 AS ?r) } UNION { ?f wdt:P58 ?p . BIND(3 AS ?r) }
  ?p wikibase:sitelinks ?s . OPTIONAL { ?p rdfs:label ?l FILTER(LANG(?l) IN ("en", "mul")) }
  OPTIONAL { ?p wdt:P345 ?i } OPTIONAL { ?p wdt:P18 ?pi }
} GROUP BY ?p ?r ?s ORDER BY ?r DESC(?s)`)
	if err != nil {
		return nil, err
	}
	var out []crewRow
	for _, r := range rows {
		part, err := strconv.Atoi(r["r"])
		if err != nil || r["n"] == "" || !strings.HasPrefix(r["nm"], "nm") {
			continue // a pair ("Russo brothers") has no page of its own; both are in the list too
		}
		role := r["as"]
		switch part {
		case 0:
			role = "Director"
		case 2:
			role = "Creator"
		case 3:
			role = "Writer"
		}
		c := crewRow{p: person{Wiki: wikiNumber(r["p"]), Name: r["n"], Role: role, Photo: wikiPicture(r["pic"])}, part: part, order: 999}
		if o, err := strconv.Atoi(r["ord"]); err == nil {
			c.order = o
		}
		c.known, _ = strconv.Atoi(r["s"])
		out = append(out, c)
	}
	return out, nil
}

// peopleNamed finds people by name alone. Left out when two well-known ones share it: better
// no face than a wrong one.
func peopleNamed(ctx context.Context, names []string) ([]person, error) {
	var vals []string
	for _, n := range names[:min(len(names), 40)] {
		n = strings.NewReplacer(`"`, "", `\`, "", "\n", " ", "\r", " ").Replace(n)
		vals = append(vals, `"`+n+`"@en`, `"`+n+`"@mul`)
	}
	rows, err := wikidata(ctx, `SELECT ?p (SAMPLE(?l) AS ?n) (SAMPLE(?pi) AS ?pic) ?s WHERE {
  hint:Query hint:optimizer "None" . VALUES ?l { `+strings.Join(vals, " ")+` }
  ?p rdfs:label ?l ; wdt:P345 ?i . FILTER(STRSTARTS(?i, "nm")) ?p wikibase:sitelinks ?s . OPTIONAL { ?p wdt:P18 ?pi }
} GROUP BY ?p ?s ORDER BY DESC(?s)`)
	if err != nil {
		return nil, err
	}
	same := map[string][]map[string]string{}
	for _, r := range rows {
		same[nameKey(r["n"])] = append(same[nameKey(r["n"])], r)
	}
	var out []person
	for _, l := range same {
		a, _ := strconv.Atoi(l[0]["s"])
		if len(l) > 1 {
			if b, _ := strconv.Atoi(l[1]["s"]); a < max(b, 1)*4 {
				continue
			}
		}
		out = append(out, person{Wiki: wikiNumber(l[0]["p"]), Name: l[0]["n"], Photo: wikiPicture(l[0]["pic"])})
	}
	return out, nil
}

var partNames = []string{"Directing", "Acting", "Created", "Writing"}

func filmsOf(ctx context.Context, wiki string) ([]workPart, error) {
	rows, err := wikidata(ctx, `SELECT ?id ?r (SAMPLE(?l) AS ?n) ?s (MIN(YEAR(?d)) AS ?y) (GROUP_CONCAT(DISTINCT ?cl; separator="/") AS ?c) WHERE {
  hint:Query hint:optimizer "None" .
  { ?f wdt:P161|wdt:P725 wd:`+wiki+` . BIND(1 AS ?r) } UNION { ?f wdt:P57 wd:`+wiki+` . BIND(0 AS ?r) }
  UNION { ?f wdt:P170 wd:`+wiki+` . BIND(2 AS ?r) } UNION { ?f wdt:P58 wd:`+wiki+` . BIND(3 AS ?r) }
  ?f wdt:P345 ?id . FILTER(STRSTARTS(?id, "tt")) ?f wikibase:sitelinks ?s .
  OPTIONAL { ?f rdfs:label ?l FILTER(LANG(?l) IN ("en", "mul")) } OPTIONAL { ?f wdt:P577|wdt:P580 ?d }
  OPTIONAL { ?f wdt:P31 ?ce . ?ce rdfs:label ?cl FILTER(LANG(?cl) = "en") }
} GROUP BY ?f ?id ?r ?s ORDER BY DESC(?s)`)
	if err != nil {
		return nil, err
	}
	has := func(s string, words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	by := make([][]metaItem, 4)
	seen := map[string]bool{}
	for _, r := range rows {
		kinds := strings.ToLower(r["c"])
		part, err := strconv.Atoi(r["r"])
		if err != nil || part < 0 || part > 3 || r["n"] == "" || !imdbRe.MatchString(r["id"]) || seen[r["id"]+r["r"]] ||
			has(kinds, "episode", "season", "video game", "film series", "ceremony", "porn", "erotic") {
			continue
		}
		seen[r["id"]+r["r"]] = true
		m := metaItem{ID: r["id"], Type: "movie", Name: r["n"], Poster: metahub("poster", r["id"]), ReleaseInfo: r["y"]}
		if !strings.Contains(kinds, "film") && has(kinds, "series", "television program", "sitcom", "serial", "talk show") {
			m.Type = "series"
		}
		by[part] = append(by[part], m)
	}
	var out []workPart
	for _, i := range []int{1, 0, 2, 3} {
		if len(by[i]) > 0 {
			out = append(out, workPart{partNames[i], by[i]})
		}
	}
	return out, nil
}

func lifeOf(ctx context.Context, wiki string, w *personWork) {
	rows, err := wikidata(ctx, `SELECT ?pic ?de ?w WHERE { BIND(wd:`+wiki+` AS ?p) OPTIONAL { ?p wdt:P18 ?pic } OPTIONAL { ?p schema:description ?de FILTER(LANG(?de) = "en") }
  OPTIONAL { ?w schema:about ?p ; schema:isPartOf <https://en.wikipedia.org/> } } LIMIT 1`)
	if err != nil || len(rows) == 0 {
		return
	}
	if d := rows[0]["de"]; d != "" {
		w.life = strings.ToUpper(d[:1]) + d[1:]
	}
	w.photo = wikiPicture(rows[0]["pic"])
	if _, page, ok := strings.Cut(rows[0]["w"], "/wiki/"); ok {
		var s struct {
			Extract string `json:"extract"`
		}
		if getJSON(ctx, "https://en.wikipedia.org/api/rest_v1/page/summary/"+page, &s) == nil {
			w.about = s.Extract
		}
	}
}

// work is what p did. Runs in the background.
func (b *peopleBook) work(ctx context.Context, p person) (*personWork, error) {
	k := p.Wiki
	if k == "" {
		k = p.Name
	}
	b.mu.Lock()
	w := b.works[k]
	b.mu.Unlock()
	if w != nil {
		return w, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	w = &personWork{}
	if p.Wiki != "" {
		var wg sync.WaitGroup
		wg.Add(1)
		life := &personWork{}
		go func() { defer wg.Done(); lifeOf(ctx, p.Wiki, life) }()
		parts, err := filmsOf(ctx, p.Wiki)
		wg.Wait()
		if err != nil {
			return nil, err
		}
		w = life
		w.parts = parts
	}
	if len(w.parts) == 0 {
		// Not known there, or several people have this name: Cinemeta looks through its casts.
		var items []metaItem
		for _, typ := range []string{"movie", "series"} {
			found, err := fetchSearch(ctx, cinemetaBase, typ, "top", p.Name)
			if err != nil {
				return nil, err
			}
			for _, m := range found {
				if !m.adult() {
					items = append(items, m)
				}
			}
		}
		if len(items) > 0 {
			w.parts = []workPart{{"Films & Series", items}} // what they did there isn't said
		}
	}
	b.mu.Lock()
	if len(b.works) > 20 {
		clear(b.works)
	}
	b.works[k] = w
	b.mu.Unlock()
	return w, nil
}

// letterboxdPeople: directors, then the cast in billing order, from a film's page.
func letterboxdPeople(page string) []person {
	var out []person
	links := func(kind string, most int, make func(name, title string) person) {
		seen := map[string]bool{}
		for _, m := range re(`<a([^>]*)href="/`+kind+`/[^"]*"([^>]*)>([^<]*)</a>`).FindAllStringSubmatch(page, -1) {
			name := plainHTML(m[3])
			if name == "" || seen[name] || len(seen) >= most {
				continue
			}
			seen[name] = true
			out = append(out, make(name, plainHTML(firstMatch(`title="([^"]*)"`, m[1]+" "+m[2]))))
		}
	}
	links("director", 40, func(n, _ string) person { return person{Name: n, Role: "Director"} })
	links("actor", 40, func(n, t string) person { return person{Name: n, Role: t} })
	return out
}
