package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"sync"
	"time"
)

// The Obsidian tab's way to the PC (cli/vault.go, "margin vault"): the PC dials the tablet's
// Send to Books port, so nothing on the PC has to be opened to the network, and then answers
// what the tablet asks on that connection. TLS 1.3 with a certificate made up here; who's who is
// proved by both sides with a secret bound to that very session: first the code shown on the
// screen, then a secret made here and kept by both.

const (
	vaultPairIter = 50000 // as the PC's: a stolen proof isn't worth trying codes on
	vaultCodeFor  = 10 * time.Minute
	vaultCodeSet  = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // none that look alike
)

var errVaultAway = errors.New("the PC isn't connected")

// vaultLine is a connection the PC keeps open: one question at a time.
type vaultLine struct {
	mu sync.Mutex
	c  net.Conn
	r  *bufio.Reader
}

func newVaultLine(c net.Conn) *vaultLine { return &vaultLine{c: c, r: bufio.NewReader(c)} }

type vaultWire struct {
	mu      sync.Mutex
	lines   [3]*vaultLine // notes, pictures, live blocks (vault_web.go)
	code    string        // shown while linking
	codeAt  time.Time
	codeKey []byte
	wrong   int
	cert    *tls.Certificate
}

// pairCode is the code to show, made anew when it's old.
func (w *vaultWire) pairCode() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.code == "" || time.Since(w.codeAt) > vaultCodeFor {
		w.newCode()
	}
	return w.code
}

func (w *vaultWire) newCode() {
	b := make([]byte, 8)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(vaultCodeSet))))
		b[i] = vaultCodeSet[n.Int64()]
	}
	w.code, w.codeAt, w.codeKey, w.wrong = string(b), time.Now(), nil, 0
}

func (w *vaultWire) dropCode() {
	w.mu.Lock()
	w.code = ""
	w.mu.Unlock()
}

// pairKey is the key the code stands for; nil when no code is on the screen.
func (w *vaultWire) pairKey() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.code == "" || time.Since(w.codeAt) > vaultCodeFor {
		return nil
	}
	if w.codeKey == nil {
		w.codeKey, _ = pbkdf2.Key(sha256.New, w.code, []byte("margin-vault pair"), vaultPairIter, 32)
	}
	return w.codeKey
}

func (w *vaultWire) wrongCode() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.wrong++; w.wrong >= 5 {
		w.newCode()
	}
}

func (w *vaultWire) online() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lines[0] != nil
}

func (w *vaultWire) set(slot int, l *vaultLine) {
	w.mu.Lock()
	old := w.lines[slot]
	w.lines[slot] = l
	w.mu.Unlock()
	if old != nil {
		old.c.Close()
	}
}

// lost forgets line l once it's broken.
func (w *vaultWire) lost(slot int, l *vaultLine) {
	w.mu.Lock()
	if w.lines[slot] == l {
		w.lines[slot] = nil
	}
	w.mu.Unlock()
	l.c.Close()
}

func (w *vaultWire) hangUp() {
	for i := range w.lines {
		w.set(i, nil)
	}
}

// ask sends the PC a request and gives its whole answer.
func (w *vaultWire) ask(slot int, method, path string, body []byte, within time.Duration) (int, []byte, error) {
	w.mu.Lock()
	l := w.lines[slot]
	w.mu.Unlock()
	if l == nil {
		return 0, nil, errVaultAway
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	fail := func(err error) (int, []byte, error) {
		w.lost(slot, l)
		return 0, nil, fmt.Errorf("%w: %v", errVaultAway, err)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, "http://pc"+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	l.c.SetDeadline(time.Now().Add(within))
	if err := req.Write(l.c); err != nil {
		return fail(err)
	}
	resp, err := http.ReadResponse(l.r, req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, coverMaxBytes+1))
	if err != nil {
		return fail(err)
	}
	if len(b) > coverMaxBytes {
		return fail(errors.New("too much sent"))
	}
	return resp.StatusCode, b, nil
}

func (w *vaultWire) certificate() (*tls.Certificate, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cert != nil {
		return w.cert, nil
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1<<31-1, 0)}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &k.PublicKey, k)
	if err != nil {
		return nil, err
	}
	w.cert = &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}
	return w.cert, nil
}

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

func vaultHello(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "margin-vault 1") }

type hijacked struct {
	net.Conn
	r io.Reader
}

func (h hijacked) Read(b []byte) (int, error) { return h.r.Read(b) }

// vaultConnect takes the PC's connection.
func (c *console) vaultConnect(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") != "margin-vault" {
		http.Error(w, "for margin vault, on the PC", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "can't", http.StatusInternalServerError)
		return
	}
	raw, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	if err := c.vaultGreet(raw, rw.Reader); err != nil {
		log.Printf("vault: %s: %v", r.RemoteAddr, err)
		raw.Close()
	}
}

func (c *console) vaultGreet(raw net.Conn, br *bufio.Reader) error {
	v := vault
	raw.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.WriteString(raw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: margin-vault\r\n\r\n"); err != nil {
		return err
	}
	cert, err := v.wire.certificate()
	if err != nil {
		return err
	}
	tc := tls.Server(hijacked{raw, br}, &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: tls.VersionTLS13})
	if err := tc.Handshake(); err != nil {
		return err
	}
	tr := bufio.NewReaderSize(tc, 4096)
	line, err := tr.ReadSlice('\n')
	if err != nil {
		return err
	}
	var q struct {
		ID, Name, Proof string
		Slot            int
		Pair            bool
	}
	if err := json.Unmarshal(line, &q); err != nil {
		return err
	}
	no := func(why string) error {
		json.NewEncoder(tc).Encode(map[string]string{"error": why})
		tc.Close()
		return errors.New(why)
	}
	key := v.secret()
	if q.Pair {
		if key = v.wire.pairKey(); key == nil {
			return no("no code is being shown on the tablet")
		}
	} else if key == nil {
		return no("the tablet isn't linked to this PC any more")
	}
	want, err := vaultProof(key, "pc", tc.ConnectionState())
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(want), []byte(q.Proof)) {
		if q.Pair {
			v.wire.wrongCode()
			go c.vaultChanged()
			return no("that isn't the code on the tablet's screen")
		}
		return no("the tablet is linked to another PC")
	}
	if q.Slot < 0 || q.Slot > 2 {
		return no("bad request")
	}
	mine, err := vaultProof(key, "tablet", tc.ConnectionState())
	if err != nil {
		return err
	}
	answer := map[string]string{"proof": mine}
	if q.Pair {
		s := make([]byte, 32)
		rand.Read(s)
		if err := v.link(clipRunes(q.Name, 40), s); err != nil {
			return no("the tablet couldn't save the link")
		}
		answer["secret"] = hex.EncodeToString(s)
	}
	if err := json.NewEncoder(tc).Encode(answer); err != nil {
		return err
	}
	if q.Pair { // it comes back with the secret
		v.wire.dropCode()
		log.Printf("vault: linked with %s", q.Name)
		tc.Close()
		go c.vaultChanged()
		return nil
	}
	raw.SetDeadline(time.Time{})
	v.wire.set(q.Slot, &vaultLine{c: tc, r: tr})
	if q.Slot == 0 {
		go v.sync(true)
	}
	return nil
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
