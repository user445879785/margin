package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveBlocks runs live blocks in the real browser.
func TestLiveBlocks(t *testing.T) {
	if liveBrowser() == "" {
		t.Skip("no Edge or Chrome")
	}
	root, _, _ := tempVault(t)
	t.Cleanup(func() { time.Sleep(500 * time.Millisecond) }) // its files are let go of
	put := func(name, s string) {
		p := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s), 0o644)
	}
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		return string(b)
	}
	put("Day.md", "---\ncssclasses:\n  - home\n---\n> [!x] a\n> - **Fri** ^d1\n> \t- [ ] milk\n> \t- [x] bread\n\n- [ ] later\n")
	put("views/list.js", "const d = dv.page('Day').file.lists.array().find(l => l.blockId === 'd1'); dv.taskList(dv.array(d.children), false);")
	put("Sheet.md", "```sheet\n1\n```\n")
	put(".obsidian/appearance.json", `{"enabledCssSnippets":["mine"]}`)
	put(".obsidian/snippets/mine 2.css", `.home .callout[data-callout="goal"] { --callout-color: 1, 2, 3; --callout-icon: lucide-plane; }`)
	v := findVaults()[0]
	l := &liveWeb{}
	defer func() { l.mu.Lock(); l.stop(); l.mu.Unlock() }()
	ask := func(q liveAsk) liveAnswer {
		t.Helper()
		q.Note, q.W = "Day.md", 1000
		at := time.Now()
		a, err := l.answer(v, q)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %s: %v, %dx%d, %d bytes %q", q.Key, q.Do, time.Since(at).Round(time.Millisecond), a.W, a.H, len(a.PNG), a.Err+a.Say)
		return a
	}
	list := liveAsk{Key: "list", Code: "await dv.view('views/list')"}
	a := ask(list)
	if a.H < 60 || len(a.PNG) == 0 || a.Err != "" {
		t.Fatalf("%+v", a)
	}
	list.Have = a.Hash
	if a = ask(list); a.PNG != nil {
		t.Fatal("the same picture sent twice")
	}
	if a = ask(liveAsk{Key: "list", Do: "tap", X: 18, Y: 32}); !a.Wrote || !strings.Contains(read("Day.md"), "> \t- [x] milk\n") {
		t.Fatalf("%+v\n%s", a, read("Day.md"))
	}
	kept, _ := filepath.Glob(filepath.Join(home, "vault-backup", v.ID, "Day.md", "*.md"))
	if len(kept) != 1 {
		t.Fatal("what it replaced isn't kept")
	}
	// By itself, a block saves nothing, and no block reaches the internet, a hidden file or a program.
	for name, js := range map[string]string{
		"alone":  "await app.vault.create('new.md', 'x')",
		"net":    "await fetch('https://example.com/')",
		"hidden": "await app.vault.adapter.read('.obsidian/app.json')",
		"out":    "await app.vault.adapter.read('../../outside.md')",
		"spawn":  "require('child_process')",
	} {
		if a := ask(liveAsk{Key: name, Code: js}); a.Err == "" {
			t.Errorf("%s: allowed", name)
		}
	}
	// After a tap: a note yes, a sheet or a hidden file no.
	ask(liveAsk{Key: "save", Code: `const b = dv.el('button', 'x'); b.onclick = async () => { for (const p of ['made.md', 'Sheet.md', '.obsidian/app.json', '../../outside.md', 'x.exe']) { try { await app.vault.adapter.write(p, 'mine'); } catch (e) {} } }`})
	ask(liveAsk{Key: "save", Do: "tap", X: 20, Y: 20})
	if read("made.md") != "mine" || !strings.HasPrefix(read("Sheet.md"), "```sheet") || read(".obsidian/app.json") != "{}" || read("../../outside.md") != "secret" || read("x.exe") != "" {
		t.Error("saved what it shouldn't, or not what it should")
	}
	// Links, menus and fields are the tablet's to show.
	ask(liveAsk{Key: "ui", Code: `dv.paragraph('[[Day|to the day]]'); const s = dv.container.createEl('select'); for (const o of ['a', 'b']) s.createEl('option', {text: o}); s.style.cssText = 'display:block;height:40px'; const i = dv.container.createEl('input', {attr: {placeholder: 'Name', type: 'text'}}); i.style.cssText = 'display:block;height:40px'; const out = dv.el('div', 'none'); s.onchange = () => { new Notice('picked ' + s.value); }; i.onchange = () => { new Notice('typed ' + i.value); };`})
	if a := ask(liveAsk{Key: "ui", Do: "tap", X: 20, Y: 20}); a.Open != "Day" {
		t.Errorf("link: %+v", a)
	}
	if a := ask(liveAsk{Key: "ui", Do: "tap", X: 20, Y: 120}); len(a.Options) != 2 {
		t.Errorf("menu: %+v", a)
	}
	if a := ask(liveAsk{Key: "ui", Do: "put", Value: 1}); a.Say != "picked b" {
		t.Errorf("picked: %+v", a)
	}
	if a := ask(liveAsk{Key: "ui", Do: "tap", X: 20, Y: 200}); a.Ask != "Name" {
		t.Errorf("field: %+v", a)
	}
	if a := ask(liveAsk{Key: "ui", Do: "put", Value: "me"}); a.Say != "typed me" {
		t.Errorf("typed: %+v", a)
	}
	var st map[string]struct{ C, I string }
	json.Unmarshal(ask(liveAsk{Do: "styles", Kinds: []string{"goal"}}).Styles, &st)
	if st["goal"].C != "1, 2, 3" || st["goal"].I != "plane" {
		t.Errorf("styles: %+v", st)
	}
	if a := ask(liveAsk{Key: "none", Code: "let x = 1;"}); a.H != 0 {
		t.Errorf("nothing drawn: %+v", a)
	}
}

// TestLiveReal takes pictures of a real note's blocks, only reading: MARGIN_LIVE_NOTE, MARGIN_SHOTS.
func TestLiveReal(t *testing.T) {
	if os.Getenv("MARGIN_LIVE_NOTE") == "" {
		t.Skip("MARGIN_LIVE_NOTE names a note")
	}
	old := home
	home = t.TempDir()
	defer func() { home = old }()
	v := findVaults()[0]
	l := &liveWeb{}
	defer func() { l.mu.Lock(); l.stop(); l.mu.Unlock(); time.Sleep(time.Second) }()
	for _, note := range strings.Split(os.Getenv("MARGIN_LIVE_NOTE"), "|") {
		p, _ := v.file(note)
		b, _ := os.ReadFile(p)
		for i, part := range strings.Split(string(b), "```dataviewjs\n")[1:] {
			code, _, _ := strings.Cut(part, "```")
			code = strings.ReplaceAll(strings.ReplaceAll(code, "\n> > ", "\n"), "\n> ", "\n")
			code = strings.TrimLeft(code, "> ")
			at := time.Now()
			a, err := l.answer(v, liveAsk{Note: note, Key: code + string(rune('a'+i)), Code: code, W: 1048})
			t.Logf("%s %d: %v %dx%d %d bytes err=%v %s %s", note, i, time.Since(at).Round(time.Millisecond), a.W, a.H, len(a.PNG), err, a.Err, strings.TrimSpace(code)[:min(60, len(strings.TrimSpace(code)))])
			os.WriteFile(filepath.Join(os.Getenv("MARGIN_SHOTS"), strings.NewReplacer("/", "_", " ", "_").Replace(note)+string(rune('a'+i))+".png"), a.PNG, 0o644)
		}
	}
}

func TestVaultMoves(t *testing.T) {
	root, _, _ := tempVault(t)
	os.WriteFile(filepath.Join(root, "One.md"), []byte("1"), 0o644)
	os.WriteFile(filepath.Join(root, "Two.md"), []byte("2"), 0o644)
	v := findVaults()[0]
	for _, q := range [][2]string{{"One.md", "Two.md"}, {"One.md", "../../x.md"}, {"One.md", ".obsidian/x.md"}, {"../../outside.md", "x.md"}, {".obsidian/app.json", "x.md"}, {"One.md", "x.txt"}, {"No.md", "x.md"}} {
		if _, err := v.move(q[0], q[1]); err == nil {
			t.Errorf("moved %s to %s", q[0], q[1])
		}
	}
	if to, err := v.move("One.md", "sub/One more.md"); err != nil || to != "sub/One more.md" {
		t.Fatal(to, err)
	}
	if _, err := v.move("Two.md", "two.md"); err != nil {
		t.Error("only its case:", err)
	}
	for i, want := range []string{".trash/x.md", ".trash/x 2.md"} {
		os.WriteFile(filepath.Join(root, "x.md"), []byte{byte('a' + i)}, 0o644)
		if to, err := v.move("x.md", ""); err != nil || to != want {
			t.Error(to, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, ".trash", "x.md")); string(b) != "a" {
		t.Error("written over in the trash")
	}
}
