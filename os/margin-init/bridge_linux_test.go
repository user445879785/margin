package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A fake results repo (contents API) holding an inbox, and a fake Claude Code that prints what
// `claude -p --output-format stream-json` prints: an order goes in, its answer comes back.
func TestBridgeRunsOrders(t *testing.T) {
	var mu sync.Mutex
	files := map[string]string{
		"bridge/inbox/0002-second.md": "/model sonnet\nSay hi again.",
		"bridge/inbox/0001-first.md":  "/new\nList the Go files.",
		"bridge/inbox/notes.txt":      "not an order",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := strings.TrimPrefix(r.URL.Path, "/repos/me/results/contents/")
		switch r.Method {
		case "GET":
			if p == "bridge/inbox" {
				var list []map[string]string
				for k := range files {
					if strings.HasPrefix(k, "bridge/inbox/") {
						list = append(list, map[string]string{"name": filepath.Base(k), "type": "file"})
					}
				}
				json.NewEncoder(w).Encode(list)
				return
			}
			c, ok := files[p]
			if !ok {
				w.WriteHeader(404)
				io.WriteString(w, `{"message":"Not Found"}`)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(c)), "encoding": "base64", "sha": "abc"})
		case "PUT":
			var body struct{ Content string }
			json.NewDecoder(r.Body).Decode(&body)
			b, _ := base64.StdEncoding.DecodeString(body.Content)
			files[p] = string(b)
			io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	t.Setenv("MARGIN_GITHUB_API", srv.URL)
	t.Setenv("NO_PROXY", "*")
	oldClient := webClient
	webClient = func() *http.Client { return srv.Client() }
	t.Cleanup(func() { webClient = oldClient })

	home := t.TempDir()
	prefix := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MARGIN_CLAUDE_CODE_PREFIX", prefix)
	cli := claudeCodeCLI()
	os.MkdirAll(filepath.Dir(cli), 0o755)
	os.WriteFile(cli, nil, 0o644)
	os.MkdirAll(prefix+"/bin", 0o755)
	node := `#!/bin/sh
echo "$@" | tr "\n" " " >> "$HOME/args"; echo >> "$HOME/args"
cat > "$HOME/prompt"
echo '{"type":"system","subtype":"init","session_id":"s-1"}'
echo '{"type":"assistant","message":{"content":[{"type":"text","text":"Looking."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls *.go"}}]}}'
echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"main.go\nbridge.go"}]}}'
echo 'a stray line'
echo '{"type":"result","subtype":"success","is_error":false,"result":"Two Go files: main.go, bridge.go.","num_turns":2,"session_id":"s-1"}'
`
	os.WriteFile(prefix+"/bin/node", []byte(node), 0o755)
	t.Setenv("PATH", prefix+"/bin:"+os.Getenv("PATH"))

	l := githubLink{Token: "tok", Results: "me/results"}
	ctx := context.Background()
	names, err := bridgeList(ctx, l)
	if err != nil || strings.Join(names, ",") != "0001-first.md,0002-second.md" {
		t.Fatalf("inbox %v %v", names, err)
	}
	st := loadBridgeState()
	for _, n := range names {
		text, err := bridgeRead(ctx, l, n)
		if err != nil {
			t.Fatal(err)
		}
		st.Done[n] = true
		bridgeRun(ctx, l, st, n, text)
	}
	mu.Lock()
	ans := files["bridge/outbox/0001-first.md"]
	ans2 := files["bridge/outbox/0002-second.md"]
	mu.Unlock()
	for _, want := range []string{"# Answer to 0001-first.md", "done on the tablet", "2 turns", "model opus",
		"Two Go files: main.go, bridge.go.", "● Bash ls *.go", "main.go", "a stray line"} {
		if !strings.Contains(ans, want) {
			t.Errorf("answer lacks %q:\n%s", want, ans)
		}
	}
	if !strings.Contains(ans2, "model sonnet") {
		t.Errorf("second answer:\n%s", ans2)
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
	if st2.Session != "s-1" || st2.Model != "sonnet" || len(st2.Unsent) != 0 || !st2.Done["0002-second.md"] {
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
