package main

import (
	"encoding/json"
	"image"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// vaultConsole is a console with an empty vault store in a temp folder.
func vaultConsole(t *testing.T) *console {
	c := testConsole(t)
	c.locked, c.screenOn = false, true
	oldDir, old, oldPics := vaultDir, vault, vaultPics
	vaultDir, vault, vaultPics = t.TempDir(), &vaultStore{}, newVaultPics()
	vault.changed = c.vaultChanged
	t.Cleanup(func() {
		vault.wire.hangUp()
		time.Sleep(50 * time.Millisecond)
		drawMu.Lock()
		vaultDir, vault, vaultPics = oldDir, old, oldPics
		vaultWeb = newVaultLives()
		drawMu.Unlock()
	})
	return c
}

// vaultPC runs the PC's program (cli, built for this system: MARGIN_VAULT_PC) against c.
func vaultPC(t *testing.T, c *console, icloud string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/vault/hello", vaultHello)
	mux.HandleFunc("/vault/connect", c.vaultConnect)
	at := "127.0.0.1:0"
	if ip := os.Getenv("MARGIN_WSL_IP"); ip != "" { // where Windows finds it
		at = ip + ":0"
	}
	l, err := net.Listen("tcp", at)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	home := t.TempDir()
	env := append(os.Environ(), "HOME="+home, "MARGIN_ICLOUD="+icloud)
	if strings.HasSuffix(os.Getenv("MARGIN_VAULT_PC"), ".exe") { // Windows' own, from WSL: the live blocks need its Edge
		win := func(p string) string { return strings.ToUpper(p[5:6]) + ":" + strings.ReplaceAll(p[6:], "/", `\`) }
		home, _ = os.MkdirTemp(os.Getenv("MARGIN_SHOTS"), "home")
		env = append(os.Environ(), "MARGIN_TEST_HOME="+win(filepath.Join(home, ".margin")), "MARGIN_ICLOUD="+win(icloud), "WSLENV=MARGIN_TEST_HOME:MARGIN_ICLOUD")
	}
	os.MkdirAll(filepath.Join(home, ".margin"), 0o755)
	b, _ := json.Marshal(map[string]string{"tablet": l.Addr().String(), "id": "test"})
	os.WriteFile(filepath.Join(home, ".margin", "vault-link.json"), b, 0o600)
	cmd := exec.Command(os.Getenv("MARGIN_VAULT_PC"), "vault")
	cmd.Env = env
	in, _ := cmd.StdinPipe()
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	in.Write([]byte("AAAA-AAAA\n")) // not the code
	in.Write([]byte(strings.ToLower(vault.wire.pairCode()) + "\n"))
	t.Cleanup(func() {
		in.Close()
		cmd.Process.Kill()
		cmd.Wait()
		srv.Close()
		t.Log(out.String())
	})
}

// TestVaultLive looks at the real vaults, only reading: MARGIN_VAULT_PC=<cli> MARGIN_VAULT_ICLOUD=<folder>.
func TestVaultLive(t *testing.T) {
	if os.Getenv("MARGIN_VAULT_PC") == "" || os.Getenv("MARGIN_VAULT_ICLOUD") == "" {
		t.Skip("needs the PC's program and iCloud folder")
	}
	c := vaultConsole(t)
	drawMu.Lock()
	c.booksTap("tab:browser")
	c.booksTap("brt:vault")
	shot(t, c, "vault-link")
	drawMu.Unlock()
	began := time.Now()
	vaultPC(t, c, os.Getenv("MARGIN_VAULT_ICLOUD"))
	slow := func(what string, cond func() bool) { // another system's disk
		t.Helper()
		for range 1200 {
			if cond() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("timed out: ", what)
	}
	slow("the vaults", func() bool { _, all := vault.info(); return len(all) > 0 })
	_, all := vault.info()
	best := all[0]
	for _, v := range all {
		t.Logf("%+v", v)
		if v.Notes > best.Notes {
			best = v
		}
	}
	vault.open(best.ID)
	synced := func() bool {
		notes, _ := vault.all()
		vault.mu.Lock()
		defer vault.mu.Unlock()
		return len(notes) > 0 && !vault.busy && len(vault.notes) >= len(notes)
	}
	slow("the notes", synced)
	t.Logf("synced in %v", time.Since(began))
	settled := func() { // the live blocks came
		for range 300 {
			time.Sleep(100 * time.Millisecond)
			vaultWeb.mu.Lock()
			on := vaultWeb.on
			vaultWeb.mu.Unlock()
			if !on {
				return
			}
		}
	}
	show := func(name string) {
		drawMu.Lock()
		at := time.Now()
		c.showPage()
		t.Logf("%s: %v", name, time.Since(at).Round(time.Millisecond))
		drawMu.Unlock()
		time.Sleep(700 * time.Millisecond)
		settled()
		drawMu.Lock()
		c.showPage()
		shot(t, c, name)
		drawMu.Unlock()
	}
	show("vault-home")
	drawMu.Lock()
	c.vlt.view = "tasks"
	drawMu.Unlock()
	show("vault-tasks")
	drawMu.Lock()
	c.vlt.view = "calendar"
	drawMu.Unlock()
	show("vault-calendar")
	drawMu.Lock()
	c.vlt.view = "files"
	drawMu.Unlock()
	show("vault-list")
	for _, name := range strings.Split(os.Getenv("MARGIN_VAULT_NOTES"), "|") {
		p, ok := vault.find(name)
		if !ok {
			t.Logf("no note %q", name)
			continue
		}
		drawMu.Lock()
		c.vltOpen(p, "")
		drawMu.Unlock()
		tidy := "vault-note-" + strings.Map(func(r rune) rune {
			if r == ' ' || r == '/' {
				return '_'
			}
			return r
		}, vaultTitle(p))
		show(tidy)
		drawMu.Lock()
		if d := c.vltTop().doc; d != nil && d.h > 1500 {
			c.setScroll(modeVault, 1500)
		}
		drawMu.Unlock()
		show(tidy + "-2")
	}
	drawMu.Lock()
	c.pb.holdAt = image.Rect(300, 600, 340, 640)
	c.vltEditStart(newVltEdit(c.vltTop().path, "A line\n- [ ] something to do\n- [ ] ", 0))
	shot(t, c, "vault-edit")
	c.vltEditDone(false)
	c.vltHome()
	c.vlt.query = ""
	drawMu.Unlock()
	// Every note lays out, and none takes long.
	settled()
	vault.wire.hangUp()
	notes, _ := vault.all()
	var worst time.Duration
	for _, f := range notes {
		drawMu.Lock()
		at := time.Now()
		c.vltDoc(&vltNav{kind: "note", path: f.Path})
		if d := time.Since(at); d > worst {
			worst = d
			t.Logf("%v %s (%d)", d.Round(time.Millisecond), f.Path, f.Size)
		}
		drawMu.Unlock()
	}
	if n := vault.waiting(); n != 0 {
		t.Fatal("changes made to the real vault: ", n)
	}
}

// TestVaultSavesWithThePC writes through the PC's real program, in a vault made for it: MARGIN_VAULT_PC.
func TestVaultSavesWithThePC(t *testing.T) {
	if os.Getenv("MARGIN_VAULT_PC") == "" {
		t.Skip("needs the PC's program")
	}
	c := vaultConsole(t)
	icloud := t.TempDir()
	root := filepath.Join(icloud, "iCloud~md~obsidian", "Été 27")
	os.MkdirAll(filepath.Join(root, ".obsidian"), 0o755)
	note := filepath.Join(root, "À faire.md")
	os.WriteFile(note, []byte("one\r\n- [ ] two\r\n"), 0o644)
	vaultPC(t, c, icloud)
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	waitFor(t, "the note", func() bool { s, _, _ := vault.text("À faire.md"); return s != "" })
	if err := vault.change(vaultOp{Path: "À faire.md", Kind: "lines", Line: 1, Old: "- [ ] two", New: "- [x] two"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the tick on the PC", func() bool { return read(note) == "one\r\n- [x] two\r\n" })
	os.WriteFile(note, []byte("from the phone\r\none\r\n- [x] two\r\n"), 0o644)
	if err := vault.change(vaultOp{Path: "À faire.md", Kind: "end", New: "from the tablet"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both", func() bool { return read(note) == "from the phone\r\none\r\n- [x] two\r\nfrom the tablet\r\n" })
	p, err := vault.newNote("sub folder", "New & más")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the new note", func() bool { _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); return err == nil })
	waitFor(t, "nothing waiting", func() bool { return vault.waiting() == 0 })
}
