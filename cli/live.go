package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The live blocks of a note (dataviewjs) for the tablet: they're the vault's own scripts, so they
// run here, in a hidden Edge with what they use of Obsidian and Dataview (live.js) and the
// vault's CSS. The tablet gets a picture of each and sends taps back.
//
// That Edge has a profile of its own, no way to the internet (every request is answered here or
// refused, and names don't resolve), and sees only the vault's files that aren't hidden. It can
// save only in the seconds after a tap, never a sheet, and what it replaces is kept as for the
// tablet's own changes.

//go:embed live.js
var liveJS string

//go:embed live.css
var liveCSS string

const (
	liveScale = 2 // the tablet's pixels to the page's
	liveIdle  = 4 * time.Minute
	liveSave  = 6 * time.Second // how long after a tap a block may save
	liveTabs  = 3
)

type liveTab struct {
	id, session string
	v           *vaultInfo
	note        string
	stamp       string // the vault's files when it was made
	used        time.Time
	saveUntil   time.Time
	say         string
	made        map[string]bool // the blocks drawn once
}

type liveWeb struct {
	mu   sync.Mutex // one request at a time
	end  func()     // of the browser
	cdp  *cdpConn
	tabs []*liveTab
	last time.Time

	tm sync.Mutex // the tabs, for the browser's own requests
}

type liveAsk struct {
	Note   string   `json:"note"`
	Key    string   `json:"key"`
	Code   string   `json:"code"`
	W      int      `json:"w"` // the tablet's pixels
	Inside []string `json:"in"`
	Have   string   `json:"have"` // the picture the tablet has
	X      int      `json:"x"`
	Y      int      `json:"y"`
	Do     string   `json:"do"` // "", tap, put, styles
	Value  any      `json:"value"`
	Kinds  []string `json:"kinds"`
}

type liveAnswer struct {
	W       int             `json:"w"`
	H       int             `json:"h"`
	Hash    string          `json:"hash,omitempty"`
	PNG     []byte          `json:"png,omitempty"`
	Open    string          `json:"open,omitempty"`
	Web     string          `json:"web,omitempty"`
	Say     string          `json:"say,omitempty"`
	Err     string          `json:"err,omitempty"`
	Wrote   bool            `json:"wrote,omitempty"`
	Gone    bool            `json:"gone,omitempty"`
	Options []string        `json:"options,omitempty"`
	On      int             `json:"on,omitempty"`
	Ask     string          `json:"ask,omitempty"`
	Value   string          `json:"value,omitempty"`
	Styles  json.RawMessage `json:"styles,omitempty"`
}

func (l *liveWeb) stamp(v *vaultInfo) string {
	files, _ := v.all()
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintln(h, f.Path, f.Mtime, f.Size)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// answer does what the tablet asks of a note's blocks.
func (l *liveWeb) answer(v *vaultInfo, q liveAsk) (a liveAnswer, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last = time.Now()
	if err := l.start(); err != nil {
		return a, err
	}
	t, err := l.tab(v, q.Note)
	if err != nil {
		return a, err
	}
	t.used = time.Now()
	js := func(fn string, out any, args ...any) error {
		var s []string
		for _, x := range args {
			b, _ := json.Marshal(x)
			s = append(s, string(b))
		}
		return l.eval(t, fn+"("+strings.Join(s, ",")+")", out)
	}
	var shot struct {
		X, Y, W, H          float64
		Err, Open, Web, Say string
		Wrote               bool
	}
	switch q.Do {
	case "styles":
		return a, js("live.styles", &a.Styles, q.Kinds)
	case "tap":
		var at struct {
			X, Y      float64
			Gone      bool
			Open, Web string
			Options   []string
			On        int
			Ask       string
			Value     string
		}
		if err := js("live.at", &at, q.Key, float64(q.X)/liveScale, float64(q.Y)/liveScale); err != nil {
			return a, err
		}
		if at.Gone || at.Open != "" || at.Web != "" || at.Options != nil || at.Ask != "" {
			return liveAnswer{Gone: at.Gone, Open: at.Open, Web: at.Web, Options: at.Options, On: at.On, Ask: at.Ask, Value: at.Value}, nil
		}
		l.maySave(t)
		for _, k := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
			p := map[string]any{"type": k, "x": at.X, "y": at.Y}
			if k != "mouseMoved" {
				p["button"], p["clickCount"] = "left", 1
			}
			if err := l.cdp.call(t.session, "Input.dispatchMouseEvent", p, nil); err != nil {
				return a, err
			}
		}
		if err := js("live.after", &shot, q.Key); err != nil {
			return a, err
		}
	case "put":
		l.maySave(t)
		var ok bool
		if err := js("live.put", &ok, q.Key, q.Value); err != nil {
			return a, err
		}
		if !ok {
			return liveAnswer{Gone: true}, nil
		}
		if err := js("live.after", &shot, q.Key); err != nil {
			return a, err
		}
	case "":
		if !t.made[q.Key] { // a tap elsewhere doesn't let a block save while it's first drawn
			l.tm.Lock()
			t.saveUntil = time.Time{}
			l.tm.Unlock()
			t.made[q.Key] = true
		}
		if err := js("live.block", &shot, q.Key, q.Code, q.W/liveScale, q.Inside); err != nil {
			return a, err
		}
	default:
		return a, errors.New("what?")
	}
	if shot.Wrote { // its own change: the page knows it already
		t.stamp = l.stamp(v)
	}
	a = liveAnswer{W: int(shot.W * liveScale), H: int(shot.H * liveScale), Open: shot.Open, Web: shot.Web, Say: shot.Say, Err: shot.Err, Wrote: shot.Wrote}
	l.tm.Lock()
	if t.say != "" {
		a.Say, t.say = t.say, ""
	}
	l.tm.Unlock()
	if a.H < 2 || a.W < 2 {
		a.H = 0
		return a, nil
	}
	var pic struct{ Data []byte }
	if err := l.cdp.call(t.session, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true, "optimizeForSpeed": true,
		"clip": map[string]any{"x": shot.X, "y": shot.Y, "width": shot.W, "height": shot.H, "scale": 1}}, &pic); err != nil {
		return a, err
	}
	sum := sha256.Sum256(pic.Data)
	if a.Hash = hex.EncodeToString(sum[:8]); a.Hash != q.Have {
		a.PNG = pic.Data
	}
	return a, nil
}

func (l *liveWeb) maySave(t *liveTab) {
	l.tm.Lock()
	t.saveUntil = time.Now().Add(liveSave)
	l.tm.Unlock()
}

// start runs the browser when it isn't, and has it end when nobody looks any more.
func (l *liveWeb) start() error {
	if l.cdp != nil && l.cdp.alive() {
		return nil
	}
	l.stop()
	exe := liveBrowser()
	if exe == "" {
		return errors.New("live blocks need Edge or Chrome on the PC")
	}
	dir := filepath.Join(home, "vault-web")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	port := filepath.Join(dir, "DevToolsActivePort")
	os.Remove(port)
	cmd := exec.Command(exe, "--headless=new", "--user-data-dir="+dir, "--remote-debugging-port=0", "--remote-debugging-address=127.0.0.1", "--no-first-run", "--no-default-browser-check",
		"--disable-extensions", "--disable-sync", "--disable-background-networking", "--disable-component-update", "--disable-default-apps", "--mute-audio", "--hide-scrollbars",
		"--host-resolver-rules=MAP * ~NOTFOUND", "--force-color-profile=srgb", "--disable-features=Translate,msEdgeSidebarV2", "about:blank")
	if os.Geteuid() == 0 {
		cmd.Args = append(cmd.Args[:len(cmd.Args)-1], "--no-sandbox", "about:blank")
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	l.end = liveTie(cmd)
	go cmd.Wait()
	for range 600 { // the first start makes its profile
		time.Sleep(50 * time.Millisecond)
		b, err := os.ReadFile(port)
		if p, path, ok := strings.Cut(strings.TrimSpace(string(b)), "\n"); err == nil && ok {
			c, err := cdpDial("127.0.0.1:"+strings.TrimSpace(p), strings.TrimSpace(path))
			if err != nil {
				l.stop()
				return err
			}
			c.on = l.event
			go c.read()
			l.cdp = c
			go l.idle(c)
			return nil
		}
	}
	l.stop()
	return errors.New("the browser for the live blocks didn't start")
}

func (l *liveWeb) idle(c *cdpConn) {
	for {
		time.Sleep(20 * time.Second)
		l.mu.Lock()
		if l.cdp != c {
			l.mu.Unlock()
			return
		}
		if time.Since(l.last) > liveIdle || !c.alive() {
			l.stop()
			l.mu.Unlock()
			return
		}
		l.mu.Unlock()
	}
}

// stop ends the browser. Caller holds l.mu.
func (l *liveWeb) stop() {
	if l.cdp != nil {
		l.cdp.call("", "Browser.close", nil, nil)
		l.cdp.c.Close()
		l.cdp = nil
	}
	if l.end != nil {
		l.end()
		l.end = nil
	}
	l.tm.Lock()
	l.tabs = nil
	l.tm.Unlock()
}

// tab is the page with note's blocks, made again when the vault changed.
func (l *liveWeb) tab(v *vaultInfo, note string) (*liveTab, error) {
	if _, err := v.file(note); err != nil {
		return nil, err
	}
	stamp := l.stamp(v)
	drop := func(i int) {
		t := l.tabs[i]
		l.tm.Lock()
		l.tabs = append(l.tabs[:i:i], l.tabs[i+1:]...)
		l.tm.Unlock()
		l.cdp.call("", "Target.closeTarget", map[string]any{"targetId": t.id}, nil)
	}
	for i, t := range l.tabs {
		if t.v.ID == v.ID && t.note == note {
			if t.stamp == stamp {
				return t, nil
			}
			drop(i)
			break
		}
	}
	for len(l.tabs) >= liveTabs {
		old := 0
		for i, t := range l.tabs {
			if t.used.Before(l.tabs[old].used) {
				old = i
			}
		}
		drop(old)
	}
	var made struct{ TargetID string }
	if err := l.cdp.call("", "Target.createTarget", map[string]any{"url": "about:blank"}, &made); err != nil {
		return nil, err
	}
	var at struct{ SessionID string }
	if err := l.cdp.call("", "Target.attachToTarget", map[string]any{"targetId": made.TargetID, "flatten": true}, &at); err != nil {
		return nil, err
	}
	t := &liveTab{id: made.TargetID, session: at.SessionID, v: v, note: note, stamp: stamp, used: time.Now(), made: map[string]bool{}}
	l.tm.Lock()
	l.tabs = append(l.tabs, t)
	l.tm.Unlock()
	fail := func(err error) (*liveTab, error) {
		drop(len(l.tabs) - 1)
		return nil, err
	}
	for _, c := range []struct {
		m string
		p map[string]any
	}{
		{"Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*"}}}},
		{"Emulation.setDeviceMetricsOverride", map[string]any{"width": 620, "height": 1800, "deviceScaleFactor": liveScale, "mobile": false}},
		{"Emulation.setDefaultBackgroundColorOverride", map[string]any{"color": map[string]int{"r": 0, "g": 0, "b": 0, "a": 0}}},
		{"Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}},
		{"Page.enable", nil},
		{"Page.navigate", map[string]any{"url": "https://" + v.ID + ".margin/"}},
	} {
		if err := l.cdp.call(t.session, c.m, c.p, nil); err != nil {
			return fail(err)
		}
	}
	var ok bool
	for range 100 {
		if err := l.eval(t, "!!window.live", &ok); err == nil && ok {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	b, _ := json.Marshal(note)
	if err := l.eval(t, "live.boot("+string(b)+")", &ok); err != nil {
		return fail(err)
	}
	return t, nil
}

func (l *liveWeb) eval(t *liveTab, js string, out any) error {
	var r struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct {
			Text      string
			Exception struct{ Description string }
		}
	}
	if err := l.cdp.call(t.session, "Runtime.evaluate", map[string]any{"expression": js, "awaitPromise": true, "returnByValue": true}, &r); err != nil {
		return err
	}
	if e := r.ExceptionDetails; e != nil {
		return errors.New(strings.TrimSpace(e.Text + " " + e.Exception.Description))
	}
	if len(r.Result.Value) == 0 {
		return errors.New("no answer from the page")
	}
	return json.Unmarshal(r.Result.Value, out)
}

// event answers what the pages ask for: only their own vault, nothing else.
func (l *liveWeb) event(session, method string, params json.RawMessage) {
	if method != "Fetch.requestPaused" {
		return
	}
	var q struct {
		RequestID string
		Request   struct{ URL, Method, PostData string }
	}
	json.Unmarshal(params, &q)
	var t *liveTab
	l.tm.Lock()
	c := l.cdp
	for _, x := range l.tabs {
		if x.session == session {
			t = x
		}
	}
	l.tm.Unlock()
	u, err := url.Parse(q.Request.URL)
	if c == nil {
		return
	}
	if err != nil || t == nil || u.Scheme != "https" || u.Host != t.v.ID+".margin" {
		c.call(session, "Fetch.failRequest", map[string]any{"requestId": q.RequestID, "errorReason": "AccessDenied"}, nil)
		return
	}
	code, kind, body := l.serve(t, u, q.Request.Method, q.Request.PostData)
	c.call(session, "Fetch.fulfillRequest", map[string]any{"requestId": q.RequestID, "responseCode": code, "body": base64.StdEncoding.EncodeToString(body),
		"responseHeaders": []map[string]string{{"name": "Content-Type", "value": kind}, {"name": "Cache-Control", "value": "no-store"},
			{"name": "Content-Security-Policy", "value": "default-src 'self' data: blob: 'unsafe-inline' 'unsafe-eval'"}}}, nil)
}

func (l *liveWeb) serve(t *liveTab, u *url.URL, method, post string) (int, string, []byte) {
	const text = "text/plain; charset=utf-8"
	switch method + " " + u.Path {
	case "GET /":
		return 200, "text/html; charset=utf-8", []byte("<!DOCTYPE html><meta charset=utf-8><title>live</title><style>" + liveCSS + "</style><style>" + strings.ReplaceAll(t.v.css(), "</style", "") +
			"</style><body class=\"theme-dark\"><div id=note></div><script>" + liveJS + "</script>")
	case "GET /boot":
		files, dirs := t.v.all()
		texts := map[string]string{}
		for _, f := range files {
			if strings.HasSuffix(strings.ToLower(f.Path), ".md") && f.Size <= vaultMaxNote {
				if p, err := t.v.file(f.Path); err == nil {
					if n, err := readNote(p); err == nil && !n.Bad {
						texts[f.Path] = n.Text
					}
				}
			}
		}
		b, _ := json.Marshal(map[string]any{"name": t.v.Name, "files": files, "dirs": dirs, "daily": t.v.Daily, "text": texts})
		return 200, "application/json", b
	case "GET /read":
		p, err := t.v.file(u.Query().Get("p"))
		if err != nil {
			return 404, text, []byte("not found")
		}
		if fi, err := os.Stat(p); err != nil || fi.IsDir() || fi.Size() > 32<<20 {
			return 404, text, []byte("not found")
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return 404, text, []byte("not found")
		}
		return 200, http.DetectContentType(b), b
	case "POST /write":
		var w struct {
			P, Text string
			Fresh   bool
		}
		if json.Unmarshal([]byte(post), &w) != nil {
			return 400, text, []byte("bad request")
		}
		if err := l.save(t, w.P, w.Text, w.Fresh); err != nil {
			return 403, text, []byte(err.Error())
		}
		return 200, text, []byte("ok")
	}
	return 404, text, []byte("not found")
}

// save writes for a block: a note or a small data file, right after a tap.
func (l *liveWeb) save(t *liveTab, rel, s string, fresh bool) error {
	l.tm.Lock()
	may := time.Now().Before(t.saveUntil)
	l.tm.Unlock()
	if !may {
		return errors.New("only after a tap")
	}
	p, err := t.v.file(rel)
	if err != nil {
		return err
	}
	ext := strings.ToLower(filepath.Ext(p))
	if ext != ".md" && ext != ".json" && ext != ".csv" {
		return errors.New("only notes and data can be saved")
	}
	sheet := func(s string) bool {
		return strings.Contains(s, "```sheet") || strings.Contains(s, "```univer") || strings.Contains(strings.ToLower(rel), ".univer.")
	}
	if len(s) > vaultMaxNote || !utf8.ValidString(s) || sheet(s) {
		return errors.New("sheets are only written on the PC")
	}
	vaultWriting.Lock()
	defer vaultWriting.Unlock()
	old, err := os.ReadFile(p)
	had := err == nil
	switch {
	case err != nil && !os.IsNotExist(err):
		return err
	case had && fresh:
		return errors.New("it's there already")
	case had && (len(old) > vaultMaxNote || sheet(string(old))):
		return errors.New("sheets are only written on the PC")
	case had && string(old) == s:
		return nil
	}
	if err := t.v.write(rel, p, old, []byte(s), had); err != nil {
		return err
	}
	fmt.Println(time.Now().Format("15:04"), "saved", rel, "(a live block)")
	return nil
}

// css is the vault's snippets that are on. iCloud renames a file it has twice ("x 2.css").
func (v *vaultInfo) css() string {
	var a struct {
		On []string `json:"enabledCssSnippets"`
	}
	dir := filepath.Join(v.root, ".obsidian")
	if b, err := os.ReadFile(filepath.Join(dir, "appearance.json")); err == nil {
		json.Unmarshal(b, &a)
	}
	var out strings.Builder
	for _, n := range a.On {
		if strings.ContainsAny(n, `/\:`) {
			continue
		}
		for _, f := range []string{n + ".css", n + " 2.css", n + " 3.css"} {
			if b, err := os.ReadFile(filepath.Join(dir, "snippets", f)); err == nil && len(b) < 2<<20 {
				out.Write(b)
				out.WriteString("\n")
				break
			}
		}
	}
	return out.String()
}

// --- the browser's own protocol (CDP), over a WebSocket -----------------------------------------------

type cdpConn struct {
	c    net.Conn
	r    *bufio.Reader
	wm   sync.Mutex
	mu   sync.Mutex
	n    int
	wait map[int]chan cdpReply
	dead bool
	on   func(session, method string, params json.RawMessage)
}

type cdpReply struct {
	Result json.RawMessage
	Error  *struct{ Message string }
}

func cdpDial(addr, path string) (*cdpConn, error) {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	key := make([]byte, 16)
	rand.Read(key)
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, addr, base64.StdEncoding.EncodeToString(key))
	r := bufio.NewReaderSize(c, 64<<10)
	resp, err := http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != 101 {
		c.Close()
		return nil, fmt.Errorf("the browser didn't answer (%v)", err)
	}
	return &cdpConn{c: c, r: r, wait: map[int]chan cdpReply{}}, nil
}

func (c *cdpConn) alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.dead
}

func (c *cdpConn) call(session, method string, params any, out any) error {
	c.mu.Lock()
	if c.dead {
		c.mu.Unlock()
		return errors.New("the browser for the live blocks is gone")
	}
	c.n++
	id, ch := c.n, make(chan cdpReply, 1)
	c.wait[id] = ch
	c.mu.Unlock()
	m := map[string]any{"id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	if session != "" {
		m["sessionId"] = session
	}
	b, err := json.Marshal(m)
	if err == nil {
		err = c.send(1, b)
	}
	ctx, stop := context.WithTimeout(context.Background(), 25*time.Second)
	defer stop()
	defer func() {
		c.mu.Lock()
		delete(c.wait, id)
		c.mu.Unlock()
	}()
	if err != nil {
		return err
	}
	select {
	case r, ok := <-ch:
		if !ok {
			return errors.New("the browser for the live blocks is gone")
		}
		if r.Error != nil {
			return errors.New(r.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(r.Result, out)
		}
		return nil
	case <-ctx.Done():
		return errors.New("the block takes too long")
	}
}

// send writes one masked frame, as clients must.
func (c *cdpConn) send(op byte, b []byte) error {
	h := []byte{0x80 | op}
	switch n := len(b); {
	case n < 126:
		h = append(h, 0x80|byte(n))
	case n < 1<<16:
		h = binary.BigEndian.AppendUint16(append(h, 0x80|126), uint16(n))
	default:
		h = binary.BigEndian.AppendUint64(append(h, 0x80|127), uint64(n))
	}
	var mask [4]byte
	rand.Read(mask[:])
	h = append(h, mask[:]...)
	out := append(h, b...)
	for i := range b {
		out[len(h)+i] ^= mask[i&3]
	}
	c.wm.Lock()
	defer c.wm.Unlock()
	_, err := c.c.Write(out)
	return err
}

func (c *cdpConn) read() {
	defer func() {
		c.mu.Lock()
		c.dead = true
		for _, ch := range c.wait {
			close(ch)
		}
		c.wait = map[int]chan cdpReply{}
		c.mu.Unlock()
		c.c.Close()
	}()
	var msg []byte
	for {
		var h [2]byte
		if _, err := io.ReadFull(c.r, h[:]); err != nil {
			return
		}
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126:
			var x [2]byte
			if _, err := io.ReadFull(c.r, x[:]); err != nil {
				return
			}
			n = uint64(binary.BigEndian.Uint16(x[:]))
		case 127:
			var x [8]byte
			if _, err := io.ReadFull(c.r, x[:]); err != nil {
				return
			}
			n = binary.BigEndian.Uint64(x[:])
		}
		if n+uint64(len(msg)) > 256<<20 {
			return
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(c.r, b); err != nil {
			return
		}
		switch h[0] & 0xf {
		case 8:
			return
		case 9:
			c.send(10, b)
			continue
		case 10:
			continue
		}
		if msg = append(msg, b...); h[0]&0x80 == 0 {
			continue
		}
		var m struct {
			ID        int
			Method    string
			SessionID string
			Params    json.RawMessage
			cdpReply
		}
		err := json.Unmarshal(msg, &m)
		msg = nil
		if err != nil {
			continue
		}
		if m.ID > 0 {
			c.mu.Lock()
			ch := c.wait[m.ID]
			delete(c.wait, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m.cdpReply
			}
		} else if c.on != nil {
			go c.on(m.SessionID, m.Method, m.Params)
		}
	}
}
