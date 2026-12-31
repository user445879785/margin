package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// The notes of the PC's iCloud vaults, kept on the tablet (/data/condor/vault) so they open at
// once and without the PC. What's changed here is a list of small changes (vaultOp), not whole
// notes: each is made on the note as it is on the PC when it gets there, so a note changed on the
// phone meanwhile keeps both. One whose place is gone goes into a note of its own beside it.

var vaultDir = marginHome + "/vault"

type vaultFile struct {
	Path  string `json:"p"`
	Mtime int64  `json:"m"`
	Size  int64  `json:"s"`
}

func (f vaultFile) note() bool { return strings.EqualFold(filepath.Ext(f.Path), ".md") }

type vaultInfo struct {
	ID, Name, Where string
	Notes           int
	Open            bool
	Daily           struct{ Folder, Format, Template string }
}

// vaultNote is a note as the PC has it.
type vaultNote struct {
	Path  string `json:"p"`
	Mtime int64  `json:"m"`
	Size  int64  `json:"s"`
	Hash  string `json:"h"`
	Bad   bool   `json:"bad,omitempty"` // too big for the tablet, or not text
	CRLF  bool   `json:"crlf,omitempty"`
	text  string // with \n only
	later bool   // the PC can't read it just now
}

// vaultOp is a change made here that the PC hasn't yet.
type vaultOp struct {
	ID   int64  `json:"id"`
	Path string `json:"p"`
	Kind string `json:"k"`           // new, lines, end
	Line int    `json:"n,omitempty"` // lines: where Old begins
	Old  string `json:"o,omitempty"`
	New  string `json:"t"`
}

// apply makes the change on text; false when its place isn't there any more.
func (o vaultOp) apply(text string, exists bool) (string, bool) {
	switch o.Kind {
	case "new":
		if exists { // made on the phone or PC meanwhile: that one is it
			return text, true
		}
		return o.New, true
	case "end":
		if t := strings.TrimRight(text, "\n "); t != "" {
			return t + "\n" + o.New + "\n", true
		}
		return o.New + "\n", true
	}
	if !exists {
		return text, false
	}
	ls, old := strings.Split(text, "\n"), strings.Split(o.Old, "\n")
	best := -1
	for i := 0; i+len(old) <= len(ls); i++ {
		if slices.Equal(ls[i:i+len(old)], old) && (best < 0 || abs(i-o.Line) < abs(best-o.Line)) {
			best = i
		}
	}
	if best < 0 {
		return text, false
	}
	out := slices.Clone(ls[:best])
	if o.New != "\x00" { // the lines taken out
		out = append(out, strings.Split(o.New, "\n")...)
	}
	return strings.Join(append(out, ls[best+len(old):]...), "\n"), true
}

type vaultState struct {
	PC     string              `json:"pc"`
	Secret string              `json:"secret"`
	Vaults []vaultInfo         `json:"vaults"`
	Cur    string              `json:"cur"`
	Recent map[string][]string `json:"recent"`
	Pins   map[string][]string `json:"pins,omitempty"`
}

type vaultStore struct {
	mu     sync.Mutex
	loaded bool
	st     vaultState
	files  []vaultFile // the open vault's, notes and pictures
	dirs   []string
	notes  map[string]*vaultNote
	ops    []vaultOp
	opID   int64
	gen    int // what the pages are drawn from changed
	synced time.Time
	err    string
	busy   bool
	again  bool
	wire   vaultWire

	changed func()
	links   map[string][]string // who links to a note (linkGen's)
	linkGen int
	todoOf  map[string]vaultTodosOf
	todoAll []vaultTodo // todoGen's
	todoGen int
}

var vault = &vaultStore{}

func (v *vaultStore) statePath() string { return filepath.Join(vaultDir, "link.json") }
func (v *vaultStore) dir() string       { return filepath.Join(vaultDir, v.st.Cur) }
func vaultTextFile(dir, path string) string {
	s := sha256.Sum256([]byte(path))
	return filepath.Join(dir, "notes", hex.EncodeToString(s[:12]))
}

// load reads what's kept, once. Caller holds v.mu.
func (v *vaultStore) load() {
	if v.loaded {
		return
	}
	v.loaded = true
	if b, err := os.ReadFile(v.statePath()); err == nil {
		if err := json.Unmarshal(b, &v.st); err != nil {
			log.Printf("vault: %v", err)
		}
	}
	v.loadVault()
}

type vaultIndex struct {
	Files  []vaultFile  `json:"files"`
	Dirs   []string     `json:"dirs"`
	Notes  []*vaultNote `json:"notes"`
	Synced time.Time    `json:"synced"`
}

func (v *vaultStore) loadVault() {
	v.files, v.dirs, v.notes, v.ops, v.synced, v.err = nil, nil, map[string]*vaultNote{}, nil, time.Time{}, ""
	v.gen++
	if v.st.Cur == "" {
		return
	}
	var ix vaultIndex
	if b, err := os.ReadFile(filepath.Join(v.dir(), "index.json")); err == nil {
		json.Unmarshal(b, &ix)
	}
	v.files, v.dirs, v.synced = ix.Files, ix.Dirs, ix.Synced
	for _, n := range ix.Notes {
		if !n.Bad {
			b, err := os.ReadFile(vaultTextFile(v.dir(), n.Path))
			if err != nil {
				continue // asked for again
			}
			n.text = string(b)
		}
		v.notes[n.Path] = n
	}
	if b, err := os.ReadFile(filepath.Join(v.dir(), "changes.json")); err == nil {
		if err := json.Unmarshal(b, &v.ops); err != nil {
			log.Printf("vault: changes: %v", err)
		}
	}
	for _, o := range v.ops {
		v.opID = max(v.opID, o.ID)
	}
}

func vaultWrite(path string, x any) error {
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(path, b, 0o600)
}

func (v *vaultStore) saveState() error { return vaultWrite(v.statePath(), v.st) }
func (v *vaultStore) saveOps() error {
	return vaultWrite(filepath.Join(v.dir(), "changes.json"), v.ops)
}
func (v *vaultStore) saveIndex() {
	ix := vaultIndex{Files: v.files, Dirs: v.dirs, Synced: v.synced}
	for _, n := range v.notes {
		ix.Notes = append(ix.Notes, n)
	}
	if err := vaultWrite(filepath.Join(v.dir(), "index.json"), ix); err != nil {
		log.Printf("vault: %v", err)
	}
}

// --- the link ----------------------------------------------------------------------------------------

func (v *vaultStore) secret() []byte {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.load()
	b, err := hex.DecodeString(v.st.Secret)
	if err != nil || len(b) != 32 {
		return nil
	}
	return b
}

func (v *vaultStore) link(pc string, secret []byte) error {
	v.wire.hangUp()
	v.mu.Lock()
	defer v.mu.Unlock()
	v.load()
	v.st.PC, v.st.Secret = pc, hex.EncodeToString(secret)
	v.gen++
	return v.saveState()
}

func (v *vaultStore) unlink() {
	v.mu.Lock()
	v.load()
	v.st.Secret = ""
	v.gen++
	v.saveState()
	v.mu.Unlock()
	v.wire.hangUp()
}

// --- in step with the PC -------------------------------------------------------------------------------

// sync sends what changed here and fetches what changed there. all: the vaults too.
func (v *vaultStore) sync(all bool) {
	v.mu.Lock()
	v.load()
	if v.busy {
		v.again = true
		v.mu.Unlock()
		return
	}
	v.busy = true
	v.mu.Unlock()
	for {
		err := v.syncOnce(all)
		v.mu.Lock()
		was := v.err
		v.err = ""
		if err != nil && !errors.Is(err, errVaultAway) {
			v.err = err.Error()
		}
		if v.err != was {
			v.gen++
			if v.err != "" {
				log.Printf("vault: %v", err)
			}
		}
		more := v.again && err == nil
		v.again = false
		if !more {
			v.busy = false
		}
		v.mu.Unlock()
		if v.changed != nil {
			v.changed()
		}
		if !more {
			return
		}
	}
}

// askJSON asks the PC and reads its answer into out.
func (v *vaultStore) askJSON(method, path string, body []byte, out any) (int, error) {
	code, b, err := v.wire.ask(0, method, path, body, 40*time.Second)
	if err != nil {
		return 0, err
	}
	if code != http.StatusOK && code != http.StatusConflict {
		return code, fmt.Errorf("the PC says: %s", clipRunes(strings.TrimSpace(string(b)), 160))
	}
	return code, json.Unmarshal(b, out)
}

func (v *vaultStore) syncOnce(all bool) error {
	v.mu.Lock()
	all = all || len(v.st.Vaults) == 0 || v.st.Cur == ""
	v.mu.Unlock()
	if all {
		var vs []vaultInfo
		if _, err := v.askJSON("GET", "/vaults", nil, &vs); err != nil {
			return err
		}
		v.mu.Lock()
		v.st.Vaults = vs
		if v.st.Cur == "" && len(vs) > 0 {
			v.st.Cur = vs[0].ID
			v.loadVault()
		}
		v.gen++
		v.saveState()
		v.mu.Unlock()
	}
	v.mu.Lock()
	cur := v.st.Cur
	v.mu.Unlock()
	if cur == "" {
		return errors.New("no Obsidian vault in the PC's iCloud Drive")
	}
	if err := v.send(cur); err != nil {
		return err
	}
	var ls struct {
		Files []vaultFile
		Dirs  []string
	}
	if _, err := v.askJSON("GET", "/list?v="+cur, nil, &ls); err != nil {
		return err
	}
	var want []string
	v.mu.Lock()
	if v.st.Cur != cur { // another vault was opened meanwhile
		v.again = true
		v.mu.Unlock()
		return nil
	}
	diff := !slices.Equal(v.files, ls.Files) || !slices.Equal(v.dirs, ls.Dirs)
	if diff {
		there := map[string]bool{}
		for _, f := range ls.Files {
			there[f.Path] = true
		}
		for p := range v.notes {
			if !there[p] {
				delete(v.notes, p)
				os.Remove(vaultTextFile(v.dir(), p))
			}
		}
		v.files, v.dirs = ls.Files, ls.Dirs
		v.gen++
	}
	for _, f := range ls.Files {
		if n := v.notes[f.Path]; f.note() && (n == nil || n.Mtime != f.Mtime || n.Size != f.Size) {
			want = append(want, f.Path)
		}
	}
	v.synced = time.Now()
	v.mu.Unlock()
	// The most recent first: the ones likely to be opened.
	at := map[string]vaultFile{}
	for _, f := range ls.Files {
		at[f.Path] = f
	}
	sort.SliceStable(want, func(i, j int) bool { return at[want[i]].Mtime > at[want[j]].Mtime })
	for len(want) > 0 {
		got, err := v.fetch(cur, want)
		if err != nil {
			return err
		}
		if len(got) == 0 {
			return errors.New("the PC sent no notes")
		}
		v.mu.Lock()
		if v.st.Cur != cur {
			v.again = true
			v.mu.Unlock()
			return nil
		}
		for p, n := range got {
			if n.later || at[p].Path == "" { // with the next list
				continue
			}
			n.Mtime, n.Size = at[p].Mtime, at[p].Size
			if err := v.keep(n); err != nil {
				v.mu.Unlock()
				return err
			}
		}
		v.gen++
		v.mu.Unlock()
		want = slices.DeleteFunc(want, func(p string) bool { return got[p] != nil })
		if v.changed != nil && len(want) > 0 {
			v.changed()
		}
		diff = true
	}
	if diff {
		v.mu.Lock()
		if v.st.Cur == cur {
			v.saveIndex()
		}
		v.mu.Unlock()
	}
	return nil
}

// keep puts a note as the PC has it on the tablet. Caller holds v.mu.
func (v *vaultStore) keep(n *vaultNote) error {
	if !n.Bad {
		f := vaultTextFile(v.dir(), n.Path)
		os.MkdirAll(filepath.Dir(f), 0o700)
		if err := writeFileAtomic(f, []byte(n.text), 0o600); err != nil {
			return err
		}
	}
	v.notes[n.Path] = n
	return nil
}

func vaultNoteOf(path, raw, hash string, bad bool) *vaultNote {
	return &vaultNote{Path: path, Hash: hash, Bad: bad, CRLF: strings.Contains(raw, "\r\n"), text: strings.ReplaceAll(raw, "\r\n", "\n")}
}

// fetch asks for notes; the PC sends as many as fit in one answer.
func (v *vaultStore) fetch(id string, paths []string) (map[string]*vaultNote, error) {
	b, _ := json.Marshal(paths)
	var got map[string]struct {
		Text, Hash string
		Bad, Later bool
	}
	if _, err := v.askJSON("POST", "/read?v="+id, b, &got); err != nil {
		return nil, err
	}
	out := map[string]*vaultNote{}
	for p, n := range got {
		out[p] = vaultNoteOf(p, n.Text, n.Hash, n.Bad)
		out[p].later = n.Later
	}
	return out, nil
}

// send makes the changes waiting here on the PC's notes, note by note.
func (v *vaultStore) send(id string) error {
	for {
		v.mu.Lock()
		if v.st.Cur != id || len(v.ops) == 0 {
			v.mu.Unlock()
			return nil
		}
		path := v.ops[0].Path
		var ops []vaultOp
		for _, o := range v.ops {
			if o.Path == path {
				ops = append(ops, o)
			}
		}
		v.mu.Unlock()
		got, err := v.fetch(id, []string{path})
		if err != nil {
			return err
		}
		n := got[path]
		if n == nil || n.Bad || n.later {
			return fmt.Errorf("%s can't be changed on the PC now", vaultTitle(path))
		}
		var lost []vaultOp
		for range 4 {
			text, exists := n.text, n.Hash != ""
			lost = nil
			for _, o := range ops {
				t, ok := o.apply(text, exists)
				if !ok {
					lost = append(lost, o)
					continue
				}
				text, exists = t, true
			}
			if exists && (text != n.text || n.Hash == "") {
				raw := text
				if n.CRLF {
					raw = strings.ReplaceAll(text, "\n", "\r\n")
				}
				var a struct {
					Text, Hash string
					Bad        bool
				}
				code, err := v.askJSON("PUT", "/note?v="+id+"&p="+url.QueryEscape(path)+"&base="+n.Hash, []byte(raw), &a)
				if err != nil {
					return err
				}
				if code == http.StatusConflict { // changed since it was read: again, on that
					n = vaultNoteOf(path, a.Text, a.Hash, a.Bad)
					if n.Bad {
						return fmt.Errorf("%s can't be changed on the PC now", vaultTitle(path))
					}
					err = errVaultMoved
				}
				if err != nil {
					n.Mtime = 0
					continue
				}
				n = &vaultNote{Path: path, Hash: a.Hash, CRLF: n.CRLF, text: text}
			}
			err = nil
			n.Size = -1 // its time and size come with the next list
			break
		}
		if n.Size != -1 {
			return fmt.Errorf("%s keeps changing on the PC", vaultTitle(path))
		}
		v.mu.Lock()
		if v.st.Cur != id {
			v.mu.Unlock()
			return nil
		}
		if n.Hash != "" {
			if err := v.keep(n); err != nil {
				v.mu.Unlock()
				return err
			}
		}
		done := map[int64]bool{}
		for _, o := range ops {
			done[o.ID] = true
		}
		v.ops = slices.DeleteFunc(v.ops, func(o vaultOp) bool { return done[o.ID] })
		if t := vaultRescue(lost); t != "" { // nothing written here is ever dropped
			v.opID++
			v.ops = append(v.ops, vaultOp{ID: v.opID, Kind: "new", New: t,
				Path: strings.TrimSuffix(path, ".md") + " (from the tablet " + time.Now().In(displayZone).Format("2006-01-02 15.04.05") + ").md"})
		}
		err = v.saveOps()
		v.gen++
		v.mu.Unlock()
		if err != nil {
			return err
		}
	}
}

var errVaultMoved = errors.New("the note changed")

// vaultRescue is what the changes that found no place had written.
func vaultRescue(lost []vaultOp) string {
	var out []string
	for _, o := range lost {
		if o.New != "\x00" && strings.TrimSpace(o.New) != "" {
			out = append(out, o.New)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "The note changed on another device before this got there:\n\n" + strings.Join(out, "\n\n") + "\n"
}

// --- what the pages show ---------------------------------------------------------------------------------

func vaultTitle(path string) string {
	name := path[strings.LastIndex(path, "/")+1:]
	return strings.TrimSuffix(name, ".md")
}

func vaultFolder(path string) string {
	if i := strings.LastIndex(path, "/"); i > 0 {
		return path[:i]
	}
	return ""
}

// text is a note with the changes made here. exists: it's there, or will be; bad: only on the PC.
func (v *vaultStore) text(path string) (text string, exists, bad bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.load()
	return v.textLocked(path)
}

func (v *vaultStore) textLocked(path string) (text string, exists, bad bool) {
	if n := v.notes[path]; n != nil {
		if n.Bad {
			return "", true, true
		}
		text, exists = n.text, n.Hash != ""
	}
	for _, o := range v.ops {
		if o.Path == path {
			if t, ok := o.apply(text, exists); ok {
				text, exists = t, true
			}
		}
	}
	return text, exists, false
}

// all is the vault's notes, those only made here included, by path.
func (v *vaultStore) all() (notes []vaultFile, dirs []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.load()
	seen, folders := map[string]bool{}, map[string]bool{}
	for _, d := range v.dirs {
		folders[d] = true
	}
	for _, f := range v.files {
		if f.note() {
			seen[f.Path] = true
			notes = append(notes, f)
		}
	}
	for _, o := range v.ops {
		if !seen[o.Path] {
			seen[o.Path] = true
			notes = append(notes, vaultFile{Path: o.Path, Mtime: time.Now().UnixMilli()})
			for d := vaultFolder(o.Path); d != ""; d = vaultFolder(d) {
				folders[d] = true
			}
		}
	}
	for d := range folders {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return notes, dirs
}

// change adds a change and sends it on. It's on the tablet's disk before this returns.
func (v *vaultStore) change(o vaultOp) error {
	v.mu.Lock()
	v.load()
	if v.st.Cur == "" {
		v.mu.Unlock()
		return errors.New("no vault is open")
	}
	v.opID++
	o.ID = v.opID
	v.ops = append(v.ops, o)
	err := v.saveOps()
	if err != nil {
		v.ops = v.ops[:len(v.ops)-1]
	}
	v.gen++
	v.mu.Unlock()
	if err == nil && v.wire.online() {
		go v.sync(false)
	}
	return err
}

// open makes id the vault shown.
func (v *vaultStore) open(id string) {
	v.mu.Lock()
	v.load()
	if v.st.Cur != id {
		v.st.Cur = id
		v.saveState()
		v.loadVault()
	}
	v.mu.Unlock()
	go v.sync(false)
}

func (v *vaultStore) info() (cur vaultInfo, all []vaultInfo) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.load()
	for _, i := range v.st.Vaults {
		if i.ID == v.st.Cur {
			cur = i
		}
	}
	return cur, v.st.Vaults
}

// opened puts path first in the vault's recent notes.
func (v *vaultStore) opened(path string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.st.Recent == nil {
		v.st.Recent = map[string][]string{}
	}
	r := slices.DeleteFunc(slices.Clone(v.st.Recent[v.st.Cur]), func(p string) bool { return p == path })
	v.st.Recent[v.st.Cur] = append([]string{path}, r[:min(len(r), 29)]...)
	v.saveState()
}

func (v *vaultStore) recent() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.st.Recent[v.st.Cur])
}

// find is the file a link names, as Obsidian finds it: its path, or its name anywhere, the
// nearest to the top first.
func (v *vaultStore) find(link string) (string, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return vaultFinder(v.names())(link)
}

func (v *vaultStore) names() []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range v.files {
		out = append(out, f.Path)
		seen[f.Path] = true
	}
	for _, o := range v.ops {
		if !seen[o.Path] {
			seen[o.Path] = true
			out = append(out, o.Path)
		}
	}
	return out
}

func vaultFinder(paths []string) func(string) (string, bool) {
	byPath, byName := map[string]string{}, map[string]string{}
	for _, p := range paths {
		k := strings.ToLower(p)
		byPath[k] = p
		name := k[strings.LastIndex(k, "/")+1:]
		if old, ok := byName[name]; !ok || strings.Count(p, "/") < strings.Count(old, "/") {
			byName[name] = p
		}
	}
	return func(link string) (string, bool) {
		k := strings.ToLower(strings.Trim(strings.TrimSpace(link), "/"))
		for _, try := range []string{k + ".md", k} {
			if p, ok := byPath[try]; ok {
				return p, true
			}
			if p, ok := byName[try[strings.LastIndex(try, "/")+1:]]; ok {
				return p, true
			}
		}
		return "", false
	}
}

// linksTo is the notes that link to path; false while that's being worked out (then changed).
func (v *vaultStore) linksTo(path string) ([]string, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.links != nil && v.linkGen == v.gen {
		return v.links[path], true
	}
	if v.linkGen == -v.gen {
		return nil, false
	}
	v.linkGen = -v.gen // being worked out
	gen, find := v.gen, vaultFinder(v.names())
	texts := map[string]string{}
	for p := range v.notes {
		if t, ok, bad := v.textLocked(p); ok && !bad && !strings.Contains(p, "/.") {
			texts[p] = t
		}
	}
	go func() {
		links := map[string][]string{}
		for p, t := range texts {
			seen := map[string]bool{p: true}
			for {
				i := strings.Index(t, "[[")
				if i < 0 {
					break
				}
				t = t[i+2:]
				j := strings.IndexAny(t, "]\n")
				if j < 0 {
					break
				}
				l := t[:j]
				if k := strings.IndexAny(l, "|#\\"); k >= 0 {
					l = l[:k]
				}
				if to, ok := find(l); l != "" && ok && !seen[to] {
					seen[to] = true
					links[to] = append(links[to], p)
				}
			}
		}
		for _, l := range links {
			sort.Strings(l)
		}
		v.mu.Lock()
		same := v.gen == gen
		if same {
			v.links, v.linkGen = links, gen
		} else {
			v.linkGen = 0
		}
		v.mu.Unlock()
		if v.changed != nil {
			v.changed()
		}
	}()
	return nil, false
}

type vaultHit struct {
	path, line string
	at         int // the line's number + 1
}

// search looks for q in the names, then in the notes: every word of it.
func (v *vaultStore) search(q string, most int) []vaultHit {
	words := strings.Fields(strings.ToLower(q))
	if len(words) == 0 {
		return nil
	}
	has := func(s string) bool {
		for _, w := range words {
			if !strings.Contains(s, w) {
				return false
			}
		}
		return true
	}
	notes, _ := v.all()
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].Mtime > notes[j].Mtime })
	var named, inside []vaultHit
	for _, f := range notes {
		if has(strings.ToLower(vaultTitle(f.Path))) {
			named = append(named, vaultHit{path: f.Path})
			continue
		}
		if len(inside) >= most {
			continue
		}
		t, ok, bad := v.text(f.Path)
		if !ok || bad || !has(strings.ToLower(t)) {
			continue
		}
		line, at := "", 0
		for i, l := range strings.Split(t, "\n") {
			if strings.Contains(strings.ToLower(l), words[0]) {
				line, at = mdPlain(l), i+1
				break
			}
		}
		inside = append(inside, vaultHit{f.Path, line, at})
	}
	out := append(named, inside...)
	return out[:min(len(out), most)]
}

// momentDate writes t the way Obsidian's date formats (moment.js) say.
func momentDate(format string, t time.Time) string {
	if format == "" {
		format = "YYYY-MM-DD"
	}
	_, week := t.ISOWeek()
	codes := []struct{ code, out string }{
		{"YYYY", t.Format("2006")}, {"GGGG", fmt.Sprint(first(t.ISOWeek()))}, {"YY", t.Format("06")}, {"MMMM", t.Format("January")}, {"MMM", t.Format("Jan")},
		{"MM", t.Format("01")}, {"M", t.Format("1")}, {"DD", t.Format("02")}, {"Do", ordinal(t.Day())}, {"D", t.Format("2")},
		{"dddd", t.Format("Monday")}, {"ddd", t.Format("Mon")}, {"dd", t.Format("Mon")[:2]}, {"HH", t.Format("15")}, {"hh", t.Format("03")},
		{"mm", t.Format("04")}, {"ss", t.Format("05")}, {"A", t.Format("PM")}, {"WW", fmt.Sprintf("%02d", week)}, {"ww", fmt.Sprintf("%02d", week)},
	}
	var out strings.Builder
next:
	for format != "" {
		if format[0] == '[' {
			if i := strings.IndexByte(format, ']'); i > 0 {
				out.WriteString(format[1:i])
				format = format[i+1:]
				continue
			}
		}
		for _, c := range codes {
			if strings.HasPrefix(format, c.code) {
				out.WriteString(c.out)
				format = format[len(c.code):]
				continue next
			}
		}
		out.WriteByte(format[0])
		format = format[1:]
	}
	return out.String()
}

func first(a, _ int) int { return a }

func ordinal(n int) string {
	s := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			s = "st"
		case 2:
			s = "nd"
		case 3:
			s = "rd"
		}
	}
	return fmt.Sprint(n, s)
}

// today gives the daily note's path, made from its template when there's none yet.
func (v *vaultStore) today(now time.Time) (string, error) {
	cur, _ := v.info()
	path := v.dayPath(now)
	if _, ok, _ := v.text(path); ok {
		return path, nil
	}
	v.mu.Lock()
	for _, f := range v.files { // there, not fetched yet: not another one
		if f.Path == path {
			v.mu.Unlock()
			return path, nil
		}
	}
	v.mu.Unlock()
	text := ""
	if t := strings.Trim(cur.Daily.Template, "/"); t != "" {
		t = strings.TrimSuffix(t, ".md")
		for _, name := range []string{t, t + " 2", t + " 3"} { // iCloud renames one it has twice
			if p, ok := v.find(name); ok {
				text, _, _ = v.text(p)
				break
			}
		}
	}
	return path, v.change(vaultOp{Path: path, Kind: "new", New: vaultTemplate(text, vaultTitle(path), now)})
}

// vaultTemplate fills in {{date}}, {{time}} and {{title}}.
func vaultTemplate(s, title string, now time.Time) string {
	var out strings.Builder
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			break
		}
		j := strings.Index(s[i:], "}}")
		if j < 0 {
			break
		}
		name, format, _ := strings.Cut(s[i+2:i+j], ":")
		out.WriteString(s[:i])
		switch strings.TrimSpace(strings.ToLower(name)) {
		case "date":
			out.WriteString(momentDate(format, now))
		case "time":
			if format == "" {
				format = "HH:mm"
			}
			out.WriteString(momentDate(format, now))
		case "title":
			out.WriteString(title)
		default:
			out.WriteString(s[i : i+j+2])
		}
		s = s[i+j+2:]
	}
	return out.String() + s
}

// vaultName is s as a note can be called.
func vaultName(s string) string {
	return strings.Trim(strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`\/:*?"<>|#^[]`, r) {
			return ' '
		}
		return r
	}, s)), ". ")
}

// newNote makes an empty note called name in folder.
func (v *vaultStore) newNote(folder, name string) (string, error) {
	name = vaultName(name)
	if name == "" {
		return "", errors.New("the note needs a name")
	}
	if folder != "" {
		name = folder + "/" + name
	}
	path := name + ".md"
	notes, _ := v.all()
	taken := func(p string) bool {
		return slices.ContainsFunc(notes, func(f vaultFile) bool { return strings.EqualFold(f.Path, p) })
	}
	for i := 2; taken(path); i++ {
		path = fmt.Sprintf("%s %d.md", name, i)
	}
	return path, v.change(vaultOp{Path: path, Kind: "new"})
}

// waiting is how many notes have changes the PC hasn't yet.
func (v *vaultStore) waiting() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	m := map[string]bool{}
	for _, o := range v.ops {
		m[o.Path] = true
	}
	return len(m)
}
