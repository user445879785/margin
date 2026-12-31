package main

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// margin vault: the Obsidian vaults in this PC's iCloud Drive, for the tablet's Obsidian tab
// (Browser > Obsidian, os/margin-init/vault_*.go). This program dials the tablet over Wi-Fi, so
// nothing listens on the PC and Windows' firewall has nothing to allow. On that connection the
// tablet asks (HTTP, the other way round) and the PC answers: which vaults there are, their
// notes and pictures, and saving a note. iCloud carries what's saved to the phone, as it does
// for Obsidian itself.
//
// Both sides prove they know the same secret, bound to the TLS session (its exported keying
// material), so neither a listener nor someone in between gets anything: the first time the
// secret is the code the tablet shows, then one the tablet makes up and both keep.
//
// Only notes (.md) can be written, never deleted or renamed, and the note as it was goes to
// ~/.margin/vault-backup first. Hidden folders (.obsidian, .trash, .claude) are never shown.

const (
	vaultMaxNote  = 256 << 10 // bigger ones are data (sheets), listed but not sent
	vaultBatch    = 1 << 20   // notes sent in one answer
	vaultKeepOld  = 20        // earlier versions kept of each note
	vaultPairIter = 50000
)

type vaultLink struct {
	Tablet string `json:"tablet"` // its address, when it was last there
	ID     string `json:"id"`     // this PC, for the tablet
	Secret string `json:"secret"`
}

func vaultLinkPath() string { return filepath.Join(home, "vault-link.json") }

func loadVaultLink() vaultLink {
	var l vaultLink
	if b, err := os.ReadFile(vaultLinkPath()); err == nil {
		json.Unmarshal(b, &l)
	}
	if l.ID == "" {
		l.ID = randomHex(8)
	}
	return l
}

func (l vaultLink) save() error {
	b, _ := json.MarshalIndent(l, "", " ")
	os.MkdirAll(home, 0o755)
	return os.WriteFile(vaultLinkPath(), b, 0o600)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func vaultCmd(args []string) error {
	link := loadVaultLink()
	for _, a := range args {
		switch {
		case a == "startup" || a == "on" || a == "off":
		case a == "forget":
			os.Remove(vaultLinkPath())
			fmt.Println("Forgotten: the next 'margin vault' asks for the tablet's code again.")
			return nil
		case net.ParseIP(a) != nil:
			link.Tablet = a
		default:
			return errors.New("usage: margin vault [tablet ip] | startup on | startup off | forget")
		}
	}
	if len(args) > 0 && args[0] == "startup" {
		if len(args) != 2 || args[1] == "startup" {
			return errors.New("usage: margin vault startup on | off")
		}
		return vaultStartup(args[1] == "on")
	}
	vs := findVaults()
	if len(vs) == 0 {
		return errors.New("no Obsidian vault found in iCloud Drive (" + icloudDir() + "). Is iCloud for Windows signed in?")
	}
	fmt.Println("Obsidian vaults in iCloud Drive:")
	for _, v := range vs {
		mark := " "
		if v.Open {
			mark = "*"
		}
		fmt.Printf("  %s %-20s %4d notes   %s\n", mark, v.Name, v.Notes, v.root)
	}
	if link.Secret == "" {
		if err := vaultPair(&link); err != nil {
			return err
		}
	}
	fmt.Println("\nLeave this window open (it can be minimised): the tablet's Obsidian tab uses it.")
	return vaultRun(&link)
}

// vaultPair links this PC and the tablet with the code the tablet shows.
func vaultPair(link *vaultLink) error {
	fmt.Println("\nOn the tablet, open Browser > Obsidian. It shows a code.")
	in := bufio.NewReader(os.Stdin)
	for range 5 {
		fmt.Print("Code: ")
		s, err := in.ReadString('\n')
		if err != nil && s == "" {
			return errors.New("no code given")
		}
		code := vaultCode(s)
		if len(code) != 8 {
			fmt.Println("The code has 8 letters and digits.")
			continue
		}
		key, err := pbkdf2.Key(sha256.New, code, []byte("margin-vault pair"), vaultPairIter, 32)
		if err != nil {
			return err
		}
		if link.Tablet == "" || !vaultHello(link.Tablet) {
			if os.Getenv("MARGIN_ICLOUD") != "" { // a test: never the real tablet
				return errors.New("the test's tablet isn't there")
			}
			fmt.Println("Looking for the tablet on this network...")
			if link.Tablet = findTablet(); link.Tablet == "" {
				return errors.New("no tablet found. Is it on the same Wi-Fi? Its address is on the same page as the code: margin vault <address>")
			}
		}
		c, secret, err := vaultDial(link, key, 0, true)
		if err != nil {
			fmt.Println("That didn't work:", err)
			continue
		}
		c.Close()
		link.Secret = secret
		if err := link.save(); err != nil {
			return err
		}
		fmt.Println("Linked with the tablet at", link.Tablet)
		return nil
	}
	return errors.New("not linked")
}

// vaultCode is a code as typed, without spaces, dashes and case.
func vaultCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToUpper(s))
}

// vaultRun keeps three connections open: notes, pictures and live blocks, so that a big picture
// or a slow block never holds a note up.
func vaultRun(link *vaultLink) error {
	key, err := hex.DecodeString(link.Secret)
	if err != nil || len(key) != 32 {
		return errors.New("the saved link is damaged. Run: margin vault forget")
	}
	h := vaultHandler()
	var mu sync.Mutex
	up, said, addr := 0, "", link.Tablet
	say := func(s string) { // each state once
		if s != said {
			said = s
			fmt.Println(time.Now().Format("15:04"), s)
		}
	}
	refused := make(chan error, 2)
	for slot := range 3 {
		go func() {
			for wait := 2 * time.Second; ; time.Sleep(wait) {
				mu.Lock()
				l := *link
				l.Tablet = addr
				mu.Unlock()
				c, _, err := vaultDial(&l, key, slot, false)
				var no *vaultRefused
				if errors.As(err, &no) && slot == 2 { // an older Margin has no live blocks
					wait = time.Minute
					continue
				}
				if errors.As(err, &no) {
					refused <- err
					return
				}
				if err != nil {
					mu.Lock()
					say("The tablet isn't there (off, asleep, or on another Wi-Fi). Trying again by itself.")
					mu.Unlock()
					wait = min(wait*2, 20*time.Second)
					if slot == 0 && wait >= 8*time.Second { // it may have another address now
						if a := findTablet(); a != "" {
							mu.Lock()
							addr = a
							mu.Unlock()
						}
					}
					continue
				}
				wait = 2 * time.Second
				mu.Lock()
				up++
				say("Connected to the tablet at " + addr)
				if link.Tablet != addr {
					link.Tablet = addr
					link.save()
				}
				mu.Unlock()
				serveOne(c, h)
				mu.Lock()
				if up--; up == 0 {
					say("The tablet went away. Trying again by itself.")
				}
				mu.Unlock()
			}
		}()
	}
	return fmt.Errorf("%w. Run: margin vault forget, then link again", <-refused)
}

// --- the connection ------------------------------------------------------------------------------

// vaultRefused: the tablet answered, and doesn't accept this PC.
type vaultRefused struct{ why string }

func (e *vaultRefused) Error() string { return "the tablet said no: " + e.why }

type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(b []byte) (int, error) { return c.r.Read(b) }

// vaultProof shows that who says role knows key, on this very connection.
func vaultProof(key []byte, role string, cs tls.ConnectionState) (string, error) {
	ekm, err := cs.ExportKeyingMaterial("EXPORTER-margin-vault", nil, 32)
	if err != nil {
		return "", err
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("margin-vault " + role))
	m.Write(ekm)
	return hex.EncodeToString(m.Sum(nil)), nil
}

func vaultAddr(ip string) []string {
	if _, _, err := net.SplitHostPort(ip); err == nil { // tests
		return []string{ip}
	}
	return []string{net.JoinHostPort(ip, "80"), net.JoinHostPort(ip, "8080")}
}

// vaultDial connects to the tablet and proves to it, and has it prove, that both know key.
func vaultDial(link *vaultLink, key []byte, slot int, pair bool) (net.Conn, string, error) {
	if link.Tablet == "" {
		return nil, "", errors.New("its address isn't known")
	}
	var raw net.Conn
	var err error
	for _, a := range vaultAddr(link.Tablet) {
		if raw, err = net.DialTimeout("tcp", a, 4*time.Second); err == nil {
			break
		}
	}
	if err != nil {
		return nil, "", err
	}
	ok := false
	defer func() {
		if !ok {
			raw.Close()
		}
	}()
	raw.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(raw, "GET /vault/connect HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: margin-vault\r\n\r\n", link.Tablet)
	br := bufio.NewReader(raw)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return nil, "", errors.New("Margin on the tablet doesn't have the Obsidian tab yet: run update in its Terminal")
	}
	// Its certificate says nothing: who it is comes from the proofs below.
	tc := tls.Client(&bufConn{raw, br}, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13})
	if err := tc.Handshake(); err != nil {
		return nil, "", err
	}
	mine, err := vaultProof(key, "pc", tc.ConnectionState())
	if err != nil {
		return nil, "", err
	}
	want, _ := vaultProof(key, "tablet", tc.ConnectionState())
	host, _ := os.Hostname()
	if err := json.NewEncoder(tc).Encode(map[string]any{"id": link.ID, "name": host, "slot": slot, "pair": pair, "proof": mine}); err != nil {
		return nil, "", err
	}
	tr := bufio.NewReader(tc)
	line, err := tr.ReadBytes('\n')
	if err != nil {
		return nil, "", err
	}
	var a struct{ Proof, Secret, Error string }
	if err := json.Unmarshal(line, &a); err != nil {
		return nil, "", err
	}
	if a.Error != "" {
		return nil, "", &vaultRefused{a.Error}
	}
	if !hmac.Equal([]byte(a.Proof), []byte(want)) {
		return nil, "", errors.New("what answered isn't your tablet")
	}
	if b, err := hex.DecodeString(a.Secret); pair && (err != nil || len(b) != 32) {
		return nil, "", errors.New("the tablet sent no secret")
	}
	raw.SetDeadline(time.Time{})
	ok = true
	return &bufConn{tc, tr}, a.Secret, nil
}

// serveOne answers the tablet on c until it closes.
func serveOne(c net.Conn, h http.Handler) {
	done := make(chan struct{})
	l := &oneListener{c: make(chan net.Conn, 1), done: done, addr: c.LocalAddr()}
	l.c <- c
	var once sync.Once
	srv := &http.Server{Handler: h, ConnState: func(_ net.Conn, s http.ConnState) {
		if s == http.StateClosed || s == http.StateHijacked {
			once.Do(func() { close(done) })
		}
	}}
	srv.Serve(l)
	c.Close()
}

type oneListener struct {
	c    chan net.Conn
	done chan struct{}
	addr net.Addr
}

func (l *oneListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.c:
		return c, nil
	case <-l.done:
		return nil, io.EOF
	}
}
func (l *oneListener) Close() error   { return nil }
func (l *oneListener) Addr() net.Addr { return l.addr }

// vaultHello: a tablet running Margin with the Obsidian tab is at ip.
func vaultHello(ip string) bool {
	hc := &http.Client{Timeout: 1500 * time.Millisecond}
	for _, a := range vaultAddr(ip) {
		resp, err := hc.Get("http://" + a + "/vault/hello")
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 100))
		resp.Body.Close()
		if strings.HasPrefix(string(b), "margin-vault") {
			return true
		}
	}
	return false
}

// findTablet asks every address of the home networks this PC is on.
func findTablet() string {
	found := make(chan string, 1)
	sem := make(chan struct{}, 64)
	var wg sync.WaitGroup
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.To4() == nil || !n.IP.IsPrivate() {
			continue
		}
		if ones, _ := n.Mask.Size(); ones < 22 { // a company's, or a virtual one: too many to ask
			continue
		}
		ip := n.IP.To4()
		for i := 1; i < 255; i++ {
			t := net.IPv4(ip[0], ip[1], ip[2], byte(i))
			if t.Equal(n.IP) {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if len(found) == 0 && vaultHello(t.String()) {
					select {
					case found <- t.String():
					default:
					}
				}
			}()
		}
	}
	wg.Wait()
	select {
	case s := <-found:
		return s
	default:
		return ""
	}
}

// vaultStartup has Windows start this program, minimised, when the user signs in.
func vaultStartup(on bool) error {
	if runtime.GOOS != "windows" {
		return errors.New("only on Windows")
	}
	f := filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "margin-vault.cmd")
	if !on {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
		fmt.Println("It won't start with Windows any more.")
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.WriteFile(f, []byte("@start \"Obsidian for the tablet\" /min \""+self+"\" vault\r\n"), 0o644); err != nil {
		return err
	}
	fmt.Println("It starts with Windows from now on. To stop that: margin vault startup off")
	return nil
}

// --- the vaults ------------------------------------------------------------------------------------

type vaultInfo struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Where string `json:"where"`
	Notes int    `json:"notes"`
	Open  bool   `json:"open"` // the one open in Obsidian on this PC
	Daily struct {
		Folder   string `json:"folder"`
		Format   string `json:"format"`
		Template string `json:"template"`
	} `json:"daily"`
	root string
	ts   int64
}

func icloudDir() string {
	if d := os.Getenv("MARGIN_ICLOUD"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "iCloudDrive")
}

func findVaults() []*vaultInfo {
	type seen struct {
		Path string `json:"path"`
		TS   int64  `json:"ts"`
		Open bool   `json:"open"`
	}
	var known struct {
		Vaults map[string]seen `json:"vaults"`
	}
	if b, err := os.ReadFile(filepath.Join(os.Getenv("APPDATA"), "obsidian", "obsidian.json")); err == nil {
		json.Unmarshal(b, &known)
	}
	var out []*vaultInfo
	for _, base := range []struct{ dir, where string }{{icloudDir(), "iCloud Drive"}, {filepath.Join(icloudDir(), "iCloud~md~obsidian"), "iCloud Drive, Obsidian"}} {
		es, _ := os.ReadDir(base.dir)
		for _, e := range es {
			root := filepath.Join(base.dir, e.Name())
			if fi, err := os.Stat(filepath.Join(root, ".obsidian")); err != nil || !fi.IsDir() {
				continue
			}
			sum := sha256.Sum256([]byte(strings.ToLower(root)))
			v := &vaultInfo{ID: hex.EncodeToString(sum[:6]), Name: e.Name(), Where: base.where, root: root}
			for _, k := range known.Vaults {
				if strings.EqualFold(filepath.Clean(k.Path), root) {
					v.Open, v.ts = k.Open, k.TS
				}
			}
			if b, err := os.ReadFile(filepath.Join(root, ".obsidian", "daily-notes.json")); err == nil {
				json.Unmarshal(b, &v.Daily)
			}
			files, _ := v.list()
			for _, f := range files {
				if strings.HasSuffix(strings.ToLower(f.Path), ".md") {
					v.Notes++
				}
			}
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { // the open one, then the last used, empty ones last
		a, b := out[i], out[j]
		if a.Open != b.Open {
			return a.Open
		}
		if (a.Notes > 0) != (b.Notes > 0) {
			return a.Notes > 0
		}
		return a.ts > b.ts
	})
	return out
}

type vaultFile struct {
	Path  string `json:"p"`
	Mtime int64  `json:"m"`
	Size  int64  `json:"s"`
}

var vaultPics = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}

// list is the vault's notes and pictures, and its folders.
func (v *vaultInfo) list() ([]vaultFile, []string) {
	return v.walk(func(ext string) bool { return ext == ".md" || vaultPics[ext] })
}

// all is every file of the vault that isn't hidden.
func (v *vaultInfo) all() ([]vaultFile, []string) { return v.walk(func(string) bool { return true }) }

func (v *vaultInfo) walk(want func(ext string) bool) (files []vaultFile, dirs []string) {
	files, dirs = []vaultFile{}, []string{}
	filepath.WalkDir(v.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == v.root {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(v.root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		if !want(strings.ToLower(filepath.Ext(p))) {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			files = append(files, vaultFile{rel, fi.ModTime().UnixMilli(), fi.Size()})
		}
		return nil
	})
	return files, dirs
}

// file is where the vault's rel is on this PC: never outside the vault, never in a hidden folder.
func (v *vaultInfo) file(rel string) (string, error) {
	bad := errors.New("not a file of this vault")
	if rel == "" || strings.ContainsAny(rel, "\\:\x00") || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", bad
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return "", bad
		}
	}
	p := filepath.Join(v.root, filepath.FromSlash(rel))
	root, err := filepath.EvalSymlinks(v.root)
	if err != nil {
		return "", err
	}
	for at := p; ; at = filepath.Dir(at) { // the part that's there already: a link may lead elsewhere
		real, err := filepath.EvalSymlinks(at)
		if err != nil {
			if os.IsNotExist(err) && len(at) > len(v.root) {
				continue
			}
			return "", bad
		}
		if r, err := filepath.Rel(root, real); err != nil || r != "." && !filepath.IsLocal(r) {
			return "", bad
		}
		return p, nil
	}
}

func textHash(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

type vaultNote struct {
	Text string `json:"text"`
	Hash string `json:"hash"`
	Bad  bool   `json:"bad,omitempty"` // too big, or not text

	Later bool `json:"later,omitempty"` // it can't be read just now
}

func readNote(p string) (vaultNote, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return vaultNote{}, err
	}
	if fi.Size() > vaultMaxNote {
		return vaultNote{Bad: true}, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return vaultNote{}, err
	}
	if !utf8.Valid(b) {
		return vaultNote{Bad: true}, nil
	}
	return vaultNote{Text: string(b), Hash: textHash(b)}, nil
}

var vaultWriting sync.Mutex

func vaultHandler() http.Handler {
	var mu sync.Mutex
	var vs []*vaultInfo
	fresh := func() []*vaultInfo {
		n := findVaults()
		mu.Lock()
		vs = n
		mu.Unlock()
		return n
	}
	fresh()
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	of := func(w http.ResponseWriter, r *http.Request) *vaultInfo {
		mu.Lock()
		defer mu.Unlock()
		for _, v := range vs {
			if v.ID == r.URL.Query().Get("v") {
				return v
			}
		}
		http.Error(w, "no such vault", http.StatusNotFound)
		return nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /vaults", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, fresh()) })
	mux.HandleFunc("GET /list", func(w http.ResponseWriter, r *http.Request) {
		if v := of(w, r); v != nil {
			if _, err := os.ReadDir(v.root); err != nil { // iCloud gone: not an empty vault
				http.Error(w, "the vault can't be read", http.StatusServiceUnavailable)
				return
			}
			files, dirs := v.list()
			reply(w, 200, map[string]any{"files": files, "dirs": dirs})
		}
	})
	mux.HandleFunc("POST /read", func(w http.ResponseWriter, r *http.Request) { // as many as fit, at least one
		v := of(w, r)
		if v == nil {
			return
		}
		var paths []string
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&paths); err != nil {
			http.Error(w, "bad list", http.StatusBadRequest)
			return
		}
		out, n := map[string]vaultNote{}, 0
		for _, rel := range paths {
			if n > vaultBatch {
				break
			}
			p, err := v.file(rel)
			if err != nil || !strings.EqualFold(filepath.Ext(p), ".md") {
				out[rel] = vaultNote{Bad: true}
				continue
			}
			nt, err := readNote(p)
			if os.IsNotExist(err) {
				out[rel] = vaultNote{}
				continue
			}
			if err != nil { // iCloud hasn't it yet, or it's locked: asked for again later
				nt = vaultNote{Later: true}
			}
			out[rel] = nt
			n += len(nt.Text)
		}
		reply(w, 200, out)
	})
	mux.HandleFunc("PUT /note", func(w http.ResponseWriter, r *http.Request) {
		v := of(w, r)
		if v == nil {
			return
		}
		rel, base := r.URL.Query().Get("p"), r.URL.Query().Get("base")
		p, err := v.file(rel)
		if err != nil || !strings.EqualFold(filepath.Ext(p), ".md") {
			http.Error(w, "only notes of this vault can be saved", http.StatusForbidden)
			return
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, vaultMaxNote*2+1))
		if err != nil || len(b) > vaultMaxNote*2 || !utf8.Valid(b) {
			http.Error(w, "not a note", http.StatusBadRequest)
			return
		}
		vaultWriting.Lock()
		defer vaultWriting.Unlock()
		now, err := readNote(p)
		switch {
		case err != nil && !os.IsNotExist(err):
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		case now.Bad:
			http.Error(w, "that note can't be changed from the tablet", http.StatusForbidden)
			return
		case now.Hash != base: // changed meanwhile, on the phone or here
			reply(w, http.StatusConflict, now)
			return
		}
		if err := v.write(rel, p, []byte(now.Text), b, now.Hash != ""); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		fmt.Println(time.Now().Format("15:04"), "saved", rel)
		reply(w, 200, vaultNote{Hash: textHash(b)})
	})
	web := &liveWeb{}
	mux.HandleFunc("POST /live", func(w http.ResponseWriter, r *http.Request) { // live.go
		v := of(w, r)
		if v == nil {
			return
		}
		var q liveAsk
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q); err != nil || q.W < 200 && q.Do == "" || q.W > 2400 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		a, err := web.answer(v, q)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		reply(w, 200, a)
	})
	mux.HandleFunc("POST /move", func(w http.ResponseWriter, r *http.Request) { // to="" is the vault's trash
		v := of(w, r)
		if v == nil {
			return
		}
		to, err := v.move(r.URL.Query().Get("p"), r.URL.Query().Get("to"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		fmt.Println(time.Now().Format("15:04"), "moved", r.URL.Query().Get("p"), "to", to)
		reply(w, 200, map[string]string{"to": to})
	})
	mux.HandleFunc("GET /pic", func(w http.ResponseWriter, r *http.Request) {
		v := of(w, r)
		if v == nil {
			return
		}
		p, err := v.file(r.URL.Query().Get("p"))
		if err != nil || !vaultPics[strings.ToLower(filepath.Ext(p))] {
			http.Error(w, "no such picture", http.StatusNotFound)
			return
		}
		b, err := os.ReadFile(p)
		if err != nil {
			http.Error(w, "no such picture", http.StatusNotFound)
			return
		}
		width, _ := strconv.Atoi(r.URL.Query().Get("w"))
		if s := smallerPic(b, min(max(width, 100), 1920)); s != nil {
			b = s
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Write(b)
	})
	return mux
}

// move gives a note another place in the vault, or puts it in the vault's .trash, as Obsidian
// does. Nothing is ever written over.
func (v *vaultInfo) move(rel, to string) (string, error) {
	p, err := v.file(rel)
	if err != nil || !strings.EqualFold(filepath.Ext(p), ".md") {
		return "", errors.New("only notes of this vault can be moved")
	}
	vaultWriting.Lock()
	defer vaultWriting.Unlock()
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("the note isn't there any more")
	}
	there := func(p string) bool { _, err := os.Lstat(p); return !os.IsNotExist(err) }
	var dst string
	if to == "" {
		name := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		for i := 1; ; i++ {
			to = ".trash/" + name + ".md"
			if i > 1 {
				to = fmt.Sprintf(".trash/%s %d.md", name, i)
			}
			if dst = filepath.Join(v.root, filepath.FromSlash(to)); !there(dst) {
				break
			}
		}
	} else {
		if dst, err = v.file(to); err != nil || !strings.EqualFold(filepath.Ext(dst), ".md") {
			return "", errors.New("a note can't go there")
		}
		if there(dst) && !strings.EqualFold(p, dst) {
			return "", errors.New("there's a note with that name already")
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	return to, os.Rename(p, dst)
}

// write saves a note where it is (iCloud and Obsidian follow the file), keeping what it was.
func (v *vaultInfo) write(rel, p string, old, b []byte, had bool) error {
	if had {
		dir := filepath.Join(home, "vault-backup", v.ID, filepath.FromSlash(rel))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("couldn't keep the note as it was: %w", err)
		}
		if err := os.WriteFile(filepath.Join(dir, time.Now().Format("2006-01-02 15.04.05.000")+".md"), old, 0o600); err != nil {
			return fmt.Errorf("couldn't keep the note as it was: %w", err)
		}
		if es, _ := os.ReadDir(dir); len(es) > vaultKeepOld { // named by time: the oldest first
			for _, e := range es[:len(es)-vaultKeepOld] {
				os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		if had {
			os.WriteFile(p, old, 0o644)
		}
		return err
	}
	return nil
}

// smallerPic is a picture turned upright and no wider than w, as a JPEG on black: a photo takes
// the tablet seconds to decode whole. nil: it's sent as it is.
func smallerPic(b []byte, w int) []byte {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width*cfg.Height > 100e6 || cfg.Width < 1 || cfg.Height < 1 {
		return nil
	}
	turn := exifTurn(b)
	if cfg.Width <= w && turn <= 1 && len(b) < 600<<10 {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	uw, uh := sw, sh // upright
	if turn >= 5 {
		uw, uh = sh, sw
	}
	dw := min(w, uw)
	dh := max(uh*dw/uw, 1)
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		y0, y1 := y*uh/dh, max((y+1)*uh/dh, y*uh/dh+1)
		for x := range dw {
			x0, x1 := x*uw/dw, max((x+1)*uw/dw, x*uw/dw+1)
			var r, g, bl, n uint64
			for uy := y0; uy < y1; uy++ {
				for ux := x0; ux < x1; ux++ {
					sx, sy := ux, uy
					switch turn {
					case 2:
						sx = sw - 1 - ux
					case 3:
						sx, sy = sw-1-ux, sh-1-uy
					case 4:
						sy = sh - 1 - uy
					case 5:
						sx, sy = uy, ux
					case 6:
						sx, sy = uy, sh-1-ux
					case 7:
						sx, sy = sw-1-uy, sh-1-ux
					case 8:
						sx, sy = sw-1-uy, ux
					}
					cr, cg, cb, _ := src.At(sb.Min.X+sx, sb.Min.Y+sy).RGBA()
					r, g, bl, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), n+1
				}
			}
			out.SetRGBA(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 255})
		}
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, out, &jpeg.Options{Quality: 88}) != nil {
		return nil
	}
	return buf.Bytes()
}

// exifTurn is a JPEG's orientation (1 to 8), 0 when it doesn't say.
func exifTurn(b []byte) int {
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 {
		return 0
	}
	for i := 2; i+4 <= len(b) && b[i] == 0xff; {
		n := int(b[i+2])<<8 | int(b[i+3])
		if b[i+1] == 0xda || n < 2 || i+2+n > len(b) {
			return 0
		}
		if seg := b[i+4 : i+2+n]; b[i+1] == 0xe1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			t := seg[6:]
			u16 := func(o int) int {
				if o < 0 || o+2 > len(t) {
					return 0
				}
				if t[0] == 'I' {
					return int(t[o]) | int(t[o+1])<<8
				}
				return int(t[o])<<8 | int(t[o+1])
			}
			at := u16(4)<<16 | u16(6)
			if t[0] == 'I' {
				at = u16(6)<<16 | u16(4)
			}
			if at < 8 || at > len(t) {
				return 0
			}
			for k := range u16(at) {
				if e := at + 2 + 12*k; u16(e) == 0x112 {
					return u16(e + 8)
				}
			}
			return 0
		}
		i += 2 + n
	}
	return 0
}
