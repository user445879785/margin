package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tempVault is an iCloud Drive with one vault in it, and a home for the backups.
func tempVault(t *testing.T) (root string, h http.Handler, id string) {
	dir := t.TempDir()
	t.Setenv("MARGIN_ICLOUD", dir)
	t.Setenv("APPDATA", filepath.Join(dir, "none"))
	old := home
	home = t.TempDir()
	t.Cleanup(func() { home = old })
	root = filepath.Join(dir, "iCloud~md~obsidian", "My Vault")
	for name, s := range map[string]string{".obsidian/app.json": "{}", ".trash/old.md": "x", "Note.md": "one\r\ntwo", "sub/Été.md": "é", "big.md": strings.Repeat("x", vaultMaxNote+1), "bad.md": "\xff\xfe", "data.csv": "1"} {
		p := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "outside.md"), []byte("secret"), 0o644)
	h = vaultHandler()
	vs := findVaults()
	if len(vs) != 1 || vs[0].Name != "My Vault" || vs[0].Notes != 4 {
		t.Fatalf("%+v", vs)
	}
	return root, h, vs[0].ID
}

func askVault(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestVaultReads(t *testing.T) {
	_, h, id := tempVault(t)
	if s := askVault(h, "GET", "/list?v="+id, "").Body.String(); strings.Contains(s, ".trash") || strings.Contains(s, "csv") || !strings.Contains(s, "sub/Été.md") {
		t.Fatal(s)
	}
	var got map[string]vaultNote
	b, _ := json.Marshal([]string{"Note.md", "sub/Été.md", "big.md", "bad.md", "none.md", "../../outside.md", ".trash/old.md", "data.csv"})
	json.Unmarshal(askVault(h, "POST", "/read?v="+id, string(b)).Body.Bytes(), &got)
	if got["Note.md"].Text != "one\r\ntwo" || got["sub/Été.md"].Text != "é" || got["none.md"].Hash != "" {
		t.Fatalf("%+v", got)
	}
	for _, p := range []string{"big.md", "bad.md", "../../outside.md", ".trash/old.md", "data.csv"} {
		if n := got[p]; !n.Bad || n.Text != "" {
			t.Errorf("%s: %+v", p, n)
		}
	}
	if c := askVault(h, "GET", "/list?v=other", "").Code; c != 404 {
		t.Error(c)
	}
}

func TestVaultSaves(t *testing.T) {
	root, h, id := tempVault(t)
	put := func(p, base, text string) *httptest.ResponseRecorder {
		return askVault(h, "PUT", "/note?v="+id+"&p="+url.QueryEscape(p)+"&base="+base, text)
	}
	if w := put("Note.md", textHash([]byte("one\r\ntwo")), "three"); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "Note.md")); string(b) != "three" {
		t.Fatalf("%q", b)
	}
	kept, _ := filepath.Glob(filepath.Join(home, "vault-backup", id, "Note.md", "*.md"))
	if len(kept) != 1 {
		t.Fatal(kept)
	}
	if b, _ := os.ReadFile(kept[0]); string(b) != "one\r\ntwo" {
		t.Fatalf("kept %q", b)
	}
	// Changed since: not written, and what's there comes back.
	w := put("Note.md", textHash([]byte("old")), "mine")
	var n vaultNote
	json.Unmarshal(w.Body.Bytes(), &n)
	if w.Code != 409 || n.Text != "three" {
		t.Fatal(w.Code, n)
	}
	if w := put("new/A.md", "", "fresh"); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := put("new/A.md", "", "again"); w.Code != 409 {
		t.Fatal("wrote over a note it hadn't seen")
	}
	for _, p := range []string{"../x.md", "../../outside.md", "C:/x.md", `..\x.md`, "/x.md", ".obsidian/x.md", "a/.b/x.md", "x.txt", "x.md:s", "", "big.md", "bad.md"} {
		if w := put(p, "", "no"); w.Code != 403 && w.Code != 409 {
			t.Errorf("%q: %d", p, w.Code)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "..", "..", "outside.md")); string(b) != "secret" {
		t.Fatal("written outside the vault")
	}
	for i := range vaultKeepOld + 5 {
		b, _ := os.ReadFile(filepath.Join(root, "Note.md"))
		put("Note.md", textHash(b), strings.Repeat("n", i))
	}
	if kept, _ := filepath.Glob(filepath.Join(home, "vault-backup", id, "Note.md", "*.md")); len(kept) > vaultKeepOld {
		t.Fatal(len(kept), "kept")
	}
}

func TestVaultPictureIsUpright(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 400, 200)) // red on the left, as the camera holds it
	for y := range 200 {
		for x := range 400 {
			c := color.RGBA{0, 0, 255, 255}
			if x < 200 {
				c = color.RGBA{255, 0, 0, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, nil)
	exif := []byte("\xff\xe1\x00\x22Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00")
	turned := append(append([]byte("\xff\xd8"), exif...), b.Bytes()[2:]...)
	if n := exifTurn(turned); n != 6 {
		t.Fatal(n)
	}
	out, _, err := image.Decode(bytes.NewReader(smallerPic(turned, 100)))
	if err != nil || out.Bounds().Dx() != 100 || out.Bounds().Dy() != 200 {
		t.Fatal(err, out)
	}
	if r, _, bl, _ := out.At(50, 20).RGBA(); r < bl { // turned right: the left is on top
		t.Fatal("not upright")
	}
}

func TestVaultCode(t *testing.T) {
	if s := vaultCode(" abcd-2345\r\n"); s != "ABCD2345" {
		t.Fatal(s)
	}
}
