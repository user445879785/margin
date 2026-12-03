package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeResults is a fake results repo (contents API): branch → path → content.
type fakeResults struct {
	mu    sync.Mutex
	files map[string]map[string]string
}

func (f *fakeResults) get(branch, path string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[branch][path]
}

func newFakeResults(t *testing.T, files map[string]map[string]string) *fakeResults {
	f := &fakeResults{files: files}
	heads := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/repos/me/results" {
			io.WriteString(w, `{"default_branch":"main"}`)
			return
		}
		if r.URL.Path == "/repos/me/results/branches" {
			var list []map[string]any
			for b := range files {
				list = append(list, map[string]any{"name": b, "commit": map[string]string{"sha": fmt.Sprint(b, heads[b])}})
			}
			json.NewEncoder(w).Encode(list)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/repos/me/results/contents/")
		switch r.Method {
		case "GET":
			fs := files[r.URL.Query().Get("ref")]
			if p == "bridge/inbox" {
				var list []map[string]string
				for k := range fs {
					if strings.HasPrefix(k, "bridge/inbox/") {
						list = append(list, map[string]string{"name": filepath.Base(k), "type": "file"})
					}
				}
				json.NewEncoder(w).Encode(list)
				return
			}
			c, ok := fs[p]
			if !ok {
				w.WriteHeader(404)
				io.WriteString(w, `{"message":"Not Found"}`)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(c)), "encoding": "base64", "sha": "abc"})
		case "PUT":
			var body struct{ Content, Branch string }
			json.NewDecoder(r.Body).Decode(&body)
			b, _ := base64.StdEncoding.DecodeString(body.Content)
			files[body.Branch][p] = string(b)
			heads[body.Branch]++
			io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("MARGIN_GITHUB_API", srv.URL)
	t.Setenv("NO_PROXY", "*")
	oldClient := webClient
	webClient = func() *http.Client { return srv.Client() }
	t.Cleanup(func() { webClient = oldClient })
	return f
}

// fakeClaudeCode installs a pretend Claude Code whose node runs script; returns HOME.
func fakeClaudeCode(t *testing.T, script string) string {
	home := t.TempDir()
	prefix := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MARGIN_CLAUDE_CODE_PREFIX", prefix)
	cli := claudeCodeCLI()
	os.MkdirAll(filepath.Dir(cli), 0o755)
	os.WriteFile(cli, nil, 0o644)
	os.MkdirAll(prefix+"/bin", 0o755)
	os.WriteFile(prefix+"/bin/node", []byte(script), 0o755)
	t.Setenv("PATH", prefix+"/bin:"+os.Getenv("PATH"))
	return home
}

// A fake results repo holding an inbox, and a fake Claude Code that prints what
// `claude -p --output-format stream-json` prints: an order goes in, its answer comes back.
func TestBridgeRunsOrders(t *testing.T) {
	f := newFakeResults(t, map[string]map[string]string{
		"main":       {"bridge/inbox/0002-second.md": "/model sonnet\nSay hi again.", "bridge/inbox/notes.txt": "not an order"},
		"claude/abc": {"bridge/inbox/0001-first.md": "/new\nList the Go files."},
		"other":      {"bridge/inbox/0000-ignored.md": "never run: not main nor claude/"},
	})
	node := `#!/bin/sh
echo "$@" | tr "\n" " " >> "$HOME/args"; echo >> "$HOME/args"
cat > "$HOME/prompt"
echo '{"type":"system","subtype":"init","session_id":"s-1"}'
echo '{"type":"assistant","message":{"content":[{"type":"text","text":"Looking."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls *.go"}}]}}'
echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"main.go\nbridge.go"}]}}'
echo 'a stray line'
echo '{"type":"result","subtype":"success","is_error":false,"result":"Two Go files: main.go, bridge.go.","num_turns":2,"session_id":"s-1"}'
`
	home := fakeClaudeCode(t, node)

	l := githubLink{Token: "tok", Results: "me/results"}
	ctx := context.Background()
	b := &bridgeBox{l: l, heads: map[string]string{}}
	refs, err := b.list(ctx)
	if err != nil || len(refs) != 2 || refs[0] != (bridgeRef{"claude/abc", "0001-first.md"}) || refs[1] != (bridgeRef{"main", "0002-second.md"}) {
		t.Fatalf("inbox %v %v", refs, err)
	}
	b.seen()
	st := loadBridgeState()
	for _, r := range refs {
		text, err := b.read(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		st.Done[r.key()] = true
		bridgeRun(ctx, b, st, r, text)
	}
	ans := f.get("claude/abc", "bridge/outbox/0001-first.md")
	ans2 := f.get("main", "bridge/outbox/0002-second.md")
	for _, want := range []string{"# Answer to 0001-first.md", "done on the tablet", "2 turns", "model opus",
		"Two Go files: main.go, bridge.go.", "● Bash ls *.go", "main.go", "a stray line"} {
		if !strings.Contains(ans, want) {
			t.Errorf("answer lacks %q:\n%s", want, ans)
		}
	}
	if !strings.Contains(ans2, "model sonnet") {
		t.Errorf("second answer:\n%s", ans2)
	}
	// The answers moved both branches: they're listed again, but hold nothing new.
	if refs, err := b.list(ctx); err != nil || len(refs) != 2 {
		t.Errorf("relisted %v %v", refs, err)
	}
	b.seen()
	if refs, err := b.list(ctx); err != nil || len(refs) != 0 {
		t.Errorf("branches that didn't move were listed again: %v %v", refs, err)
	}
	args, _ := os.ReadFile(home + "/args")
	lines := strings.Split(strings.TrimSpace(string(args)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "--session-id") || !strings.Contains(lines[0], "--model opus") ||
		!strings.Contains(lines[1], "--resume s-1") || !strings.Contains(lines[1], "--model sonnet") ||
		!strings.Contains(lines[0], "--output-format stream-json") {
		t.Errorf("claude was run with:\n%s", args)
	}
	if p, _ := os.ReadFile(home + "/prompt"); string(p) != "Say hi again." {
		t.Errorf("last prompt %q", p)
	}
	st2 := loadBridgeState()
	if st2.Session != "s-1" || st2.Model != "sonnet" || len(st2.Unsent) != 0 || !st2.Done["main:0002-second.md"] {
		t.Errorf("state %+v", st2)
	}
}

func TestBridgeOrderCommands(t *testing.T) {
	st := &bridgeState{Session: "old", Model: "opus"}
	p, notes := bridgeOrder(st, "/new\r\n/model haiku\nDo it.\n/new stays")
	if p != "Do it.\n/new stays" || st.Session != "" || st.Model != "haiku" || len(notes) != 2 {
		t.Fatalf("%q %v %+v", p, notes, st)
	}
}

// An order cut off halfway (Margin restarting under it, for one) gets no answer yet; the next
// bridge carries on with it in the same conversation, and the answer holds both parts.
func TestBridgeCarriesOnAfterCut(t *testing.T) {
	f := newFakeResults(t, map[string]map[string]string{"main": {"bridge/inbox/0001-long.md": "Do a long job."}})
	node := `#!/bin/sh
echo "$@" | tr "\n" " " >> "$HOME/args"; echo >> "$HOME/args"
cat > "$HOME/prompt"
echo '{"type":"system","subtype":"init","session_id":"s-9"}'
if [ ! -e "$HOME/second" ]; then
  touch "$HOME/second"
  echo '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"update"}}]}}'
  exec sleep 30
fi
echo '{"type":"result","subtype":"success","is_error":false,"result":"Finished after the restart.","num_turns":3,"session_id":"s-9"}'
`
	home := fakeClaudeCode(t, node)
	b := &bridgeBox{l: githubLink{Token: "tok", Results: "me/results"}, heads: map[string]string{}}
	r := bridgeRef{"main", "0001-long.md"}

	st := loadBridgeState()
	st.Done[r.key()] = true
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 100 && !fileExists(home+"/second"); i++ {
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		cancel() // SIGTERM from update.sh
	}()
	bridgeRun(ctx, b, st, r, "Do a long job.")
	if a := f.get("main", "bridge/outbox/0001-long.md"); a != "" {
		t.Fatalf("answered although cut off:\n%s", a)
	}
	st = loadBridgeState()
	if st.Running == nil || st.Running.Ref != r || st.Running.Tries != 1 {
		t.Fatalf("cut order not kept: %+v", st.Running)
	}

	// The next bridge (a fresh state from disk) carries on.
	bridgeRun(context.Background(), b, st, st.Running.Ref, bridgeCarryOn)
	a := f.get("main", "bridge/outbox/0001-long.md")
	for _, want := range []string{"done on the tablet", "Finished after the restart.", "● Bash update", "[cut off here", "[carried on]"} {
		if !strings.Contains(a, want) {
			t.Errorf("answer lacks %q:\n%s", want, a)
		}
	}
	if st := loadBridgeState(); st.Running != nil {
		t.Errorf("still running after its answer: %+v", st.Running)
	}
	args, _ := os.ReadFile(home + "/args")
	lines := strings.Split(strings.TrimSpace(string(args)), "\n")
	id := ""
	if i := strings.Index(lines[0], "--session-id "); i >= 0 {
		id = strings.Fields(lines[0][i:])[1]
	}
	if len(lines) != 2 || id == "" || !strings.Contains(lines[1], "--resume "+id) {
		t.Errorf("not carried on in the same conversation:\n%s", args)
	}
	if p, _ := os.ReadFile(home + "/prompt"); !strings.Contains(string(p), "Margin restarted") {
		t.Errorf("carry-on prompt %q", p)
	}
	if _, err := os.Stat(bridgePartial(r)); err == nil {
		t.Error("partial record left behind")
	}
}

// Cut off again and again: after bridgeTries the order is answered as given up, not run again.
func TestBridgeGivesUpAfterCuts(t *testing.T) {
	f := newFakeResults(t, map[string]map[string]string{"main": {}})
	home := fakeClaudeCode(t, "#!/bin/sh\ntouch \"$HOME/ran\"\n")
	b := &bridgeBox{l: githubLink{Token: "tok", Results: "me/results"}, heads: map[string]string{}}
	r := bridgeRef{"main", "0003-x.md"}
	st := loadBridgeState()
	st.Running = &bridgeCut{Ref: r, Tries: bridgeTries}
	os.MkdirAll(filepath.Dir(bridgePartial(r)), 0o700)
	os.WriteFile(bridgePartial(r), []byte("● Bash update\n"), 0o600)
	bridgeRun(context.Background(), b, st, r, bridgeCarryOn)
	if fileExists(home + "/ran") {
		t.Error("ran a fourth time")
	}
	if a := f.get("main", "bridge/outbox/0003-x.md"); !strings.Contains(a, "GAVE UP") || !strings.Contains(a, "● Bash update") {
		t.Errorf("answer:\n%s", a)
	}
	if st := loadBridgeState(); st.Running != nil {
		t.Errorf("still kept: %+v", st.Running)
	}
}

// margin-init starts the bridge while the flag is there and none runs, and stops it when the
// flag goes; a bridge holding the lock (started by hand) isn't doubled.
func TestBridgeKeeper(t *testing.T) {
	dir := t.TempDir()
	old := bridgeFlag
	bridgeFlag = filepath.Join(t.TempDir(), "bridge-on")
	t.Cleanup(func() { bridgeFlag = old })
	starts := 0
	k := &bridgeKeep{dir: dir, ready: func() bool { return true }, start: func() (*exec.Cmd, error) {
		starts++
		cmd := exec.Command("sleep", "30")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return cmd, cmd.Start()
	}}
	k.tick()
	if starts != 0 {
		t.Fatal("started while off")
	}
	os.WriteFile(bridgeFlag, nil, 0o644)
	lock := bridgeLock(dir) // one started by hand
	k.tick()
	if starts != 0 {
		t.Fatal("started a second bridge")
	}
	lock.Close()
	k.tick()
	k.tick()
	if starts != 1 || !k.running() {
		t.Fatalf("starts %d, running %v", starts, k.running())
	}
	os.Remove(bridgeFlag)
	k.tick() // asks it to stop
	for i := 0; i < 100 && k.running(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if k.running() {
		t.Fatal("not stopped when turned off")
	}
	// Turned on again: a quick end waits a little before the next start.
	os.WriteFile(bridgeFlag, nil, 0o644)
	k.tick()
	if starts != 1 {
		t.Error("started again at once after a quick end")
	}
	k.next = time.Time{}
	k.tick()
	if starts != 2 {
		t.Errorf("not started again (%d)", starts)
	}
	syscall.Kill(-k.cmd.Process.Pid, syscall.SIGKILL)
}

func TestBridgeLock(t *testing.T) {
	dir := t.TempDir()
	if bridgeRunning(dir) {
		t.Fatal("running with no lock")
	}
	l := bridgeLock(dir)
	if l == nil || !bridgeRunning(dir) || bridgeLock(dir) != nil {
		t.Fatal("lock not held")
	}
	l.Close()
	if bridgeRunning(dir) {
		t.Fatal("still locked after close")
	}
}
