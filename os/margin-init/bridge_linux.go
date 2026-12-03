package main

// bridge.go: "margin-bridge" (margin-init bridge, run in the Terminal's Shell tab) lets an AI
// in the cloud direct Claude Code on the tablet. The private results repo is the mailbox:
//
//	bridge/inbox/<name>.md   an order, written by the AI in the cloud (or the user)
//	bridge/outbox/<name>.md  the answer: what Claude Code did and said, written by the tablet
//
// on the repo's default branch or any claude/ branch (a cloud session may only push to its own
// branch); the answer goes to the branch its order came from.
//
// The bridge looks at the inbox every few seconds, gives each new order to Claude Code
// (`claude -p`, the account sign-in of the Claude tab, one conversation that goes on from order
// to order), shows everything on the screen as it happens, and sends the answer back. Ctrl-C
// stops it. An order whose first line is /new starts a new conversation; /model <name> on the
// first line picks the model for that order and the next ones.
//
// Anyone who can write to the results repo can make the tablet run commands while the bridge
// runs: the repo must stay private (Link GitHub refuses a public one).

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	bridgeInbox  = "bridge/inbox"
	bridgeOutbox = "bridge/outbox"
	bridgeEvery  = 8 * time.Second
	bridgeMaxRun = 45 * time.Minute
)

// bridgeTools are the tools Claude Code may use without asking (nobody is there to answer).
var bridgeTools = []string{"Bash", "Read", "Edit", "Write", "Glob", "Grep", "WebFetch", "WebSearch", "TodoWrite"}

type bridgeState struct {
	Done    map[string]bool `json:"done"`
	Session string          `json:"session,omitempty"`
	Model   string          `json:"model,omitempty"`
	Unsent  []bridgeRef     `json:"unsent,omitempty"` // answers written here but not yet on GitHub
	// Running is the order being worked on; still there at start = it was cut off (Margin
	// restarted, by `update` for one): the bridge carries on with it.
	Running *bridgeCut `json:"running,omitempty"`
}

type bridgeCut struct {
	Ref   bridgeRef `json:"ref"`
	Tries int       `json:"tries"`
}

// bridgeTries is how many times an order is started (the first run and carrying on after a cut).
const bridgeTries = 3

const bridgeCarryOn = `Margin restarted (or the bridge was stopped) while you were working on this order, so your last step may
have been cut off (if you ran update, it restarted Margin: that's expected). Check where you got to, finish the
order, and give the full report.`

func bridgeHome() string {
	h := os.Getenv("HOME")
	if h == "" {
		h = "/root"
	}
	return filepath.Join(h, ".margin-bridge")
}

func loadBridgeState() *bridgeState {
	st := &bridgeState{}
	b, _ := os.ReadFile(filepath.Join(bridgeHome(), "state.json"))
	json.Unmarshal(b, st)
	if st.Done == nil {
		st.Done = map[string]bool{}
	}
	if st.Model == "" {
		st.Model = "opus"
	}
	return st
}

func (st *bridgeState) save() {
	os.MkdirAll(bridgeHome(), 0o700)
	b, _ := json.MarshalIndent(st, "", " ")
	writeFileAtomic(filepath.Join(bridgeHome(), "state.json"), b, 0o600)
}

const (
	bGrey  = "\033[90m"
	bBlue  = "\033[94m"
	bGreen = "\033[32m"
	bRed   = "\033[31m"
	bBold  = "\033[1m"
	bOff   = "\033[0m"
)

func runBridge(args []string) int {
	if code, ok := bridgeCommand(args); ok {
		return code
	}
	background := len(args) > 0 && args[0] == "--background"
	lock := bridgeLock(bridgeHome())
	if lock == nil {
		if background {
			return 0 // one runs already
		}
		fmt.Println("The bridge is already running in the background. What it does (Ctrl-C leaves, it keeps running;")
		fmt.Print(bGrey + "margin-bridge off" + bOff + " stops it):\n\n")
		bridgeCommand([]string{"log"})
		return 0
	}
	defer lock.Close()
	l := loadGitHubLink()
	if l.Token == "" {
		fmt.Println(bRed + "The tablet isn't linked to GitHub yet: on your phone, open the Send to Books page and use Link GitHub." + bOff)
		return 1
	}
	if !claudeCodeInstalled() {
		fmt.Println(bRed + "Claude Code isn't installed: open Terminal > Claude and type /login first." + bOff)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	st := loadBridgeState()
	fmt.Printf("%sMargin bridge%s: orders from %s (%s, on the main branch or a claude/ branch), answers to %s.\n",
		bBold, bOff, l.Results, bridgeInbox, bridgeOutbox)
	if background {
		fmt.Printf("%sClaude Code runs them here (model %s). margin-bridge off stops the bridge.%s\n\n", bGrey, st.Model, bOff)
	} else {
		fmt.Printf("%sClaude Code runs them here (model %s). Ctrl-C stops the bridge; margin-bridge on runs it in the background instead.%s\n\n", bGrey, st.Model, bOff)
	}
	b := &bridgeBox{l: l, heads: map[string]string{}}
	if len(args) > 0 && args[0] == "--skip-old" {
		// Orders already in the inbox are taken as done: only new ones run.
		if refs, err := b.list(ctx); err == nil {
			for _, r := range refs {
				st.Done[r.key()] = true
			}
			b.seen()
			st.save()
		}
	}
	if cut := st.Running; cut != nil && ctx.Err() == nil {
		fmt.Printf("%sOrder %s was cut off: carrying on with it.%s\n", bGrey, cut.Ref.Name, bOff)
		bridgeRun(ctx, b, st, cut.Ref, bridgeCarryOn)
	}
	waiting := false
	for ctx.Err() == nil {
		if background && !fileExists(bridgeFlag) {
			break // turned off
		}
		b.sendUnsent(ctx, st)
		refs, err := b.list(ctx)
		if err != nil && ctx.Err() == nil {
			fmt.Printf("%s(GitHub: %v; trying again)%s\n", bGrey, err, bOff)
		}
		ran, failed := false, false
		for _, r := range refs {
			if st.Done[r.key()] || ctx.Err() != nil {
				continue
			}
			text, err := b.read(ctx, r)
			if err != nil {
				fmt.Printf("%s(couldn't read %s: %v)%s\n", bGrey, r.Name, err, bOff)
				failed = true
				continue
			}
			// Taken as done before it runs: an order is never run twice, even if the tablet
			// stops halfway through.
			st.Done[r.key()] = true
			st.save()
			if strings.TrimSpace(firstLine(text)) == "/stop" {
				os.Remove(bridgeFlag) // and isn't started again by itself
				b.answer(ctx, st, r, "# "+r.Name+"\n\nThe bridge stopped (asked by /stop); margin-bridge on starts it again.\n")
				fmt.Println(bGrey + "Stopped by the order /stop." + bOff)
				return 0
			}
			bridgeRun(ctx, b, st, r, text)
			ran, waiting = true, false
		}
		if err == nil && !failed && ctx.Err() == nil {
			b.seen() // branches that haven't moved since aren't listed again
		}
		if !ran && !waiting {
			fmt.Printf("%sWaiting for orders…%s\n", bGrey, bOff)
			waiting = true
		}
		select {
		case <-ctx.Done():
		case <-time.After(bridgeEvery):
		}
	}
	fmt.Println("\nBridge stopped.")
	return 0
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// bridgeRef is one order: its file name in the inbox of a branch.
type bridgeRef struct {
	Branch string `json:"branch"`
	Name   string `json:"name"`
}

func (r bridgeRef) key() string { return r.Branch + ":" + r.Name }

// bridgeBox is the mailbox: the results repo's default branch and its claude/ branches (an AI
// working in a cloud session may only push to its own branch, so its orders and their answers
// live there).
type bridgeBox struct {
	l       githubLink
	def     string            // the default branch
	heads   map[string]string // branch → commit already looked at
	pending map[string]string // branch → commit listed this round (heads once all is read)
}

func (b *bridgeBox) gh(ctx context.Context) *ghClient {
	return &ghClient{ctx: ctx, token: b.l.Token, base: githubAPI() + "/repos/" + b.l.Results}
}

// list is every order in the inboxes of branches that moved, sorted by name.
func (b *bridgeBox) list(ctx context.Context) ([]bridgeRef, error) {
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	gh := b.gh(c)
	if b.def == "" {
		var info struct {
			Default string `json:"default_branch"`
		}
		if err := gh.call("GET", "", nil, &info); err != nil {
			return nil, err
		}
		b.def = info.Default
	}
	var branches []struct {
		Name   string `json:"name"`
		Commit struct {
			Sha string `json:"sha"`
		} `json:"commit"`
	}
	if err := gh.call("GET", "/branches?per_page=100", nil, &branches); err != nil {
		return nil, err
	}
	b.pending = map[string]string{}
	var refs []bridgeRef
	for _, br := range branches {
		if br.Name != b.def && !strings.HasPrefix(br.Name, "claude/") {
			continue
		}
		if b.heads[br.Name] == br.Commit.Sha {
			continue
		}
		var entries []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		}
		err := gh.call("GET", "/contents/"+bridgeInbox+"?ref="+url.QueryEscape(br.Name), nil, &entries)
		if err != nil && !strings.Contains(err.Error(), "404") {
			return refs, err
		}
		b.pending[br.Name] = br.Commit.Sha
		for _, e := range entries {
			if e.Type == "file" && strings.HasSuffix(e.Name, ".md") {
				refs = append(refs, bridgeRef{br.Name, e.Name})
			}
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Name != refs[j].Name {
			return refs[i].Name < refs[j].Name
		}
		return refs[i].Branch < refs[j].Branch
	})
	return refs, nil
}

// seen notes the branches listed as looked at.
func (b *bridgeBox) seen() {
	for k, v := range b.pending {
		b.heads[k] = v
	}
	b.pending = nil
}

func (b *bridgeBox) read(ctx context.Context, r bridgeRef) (string, error) {
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var f struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := b.gh(c).call("GET", "/contents/"+bridgeInbox+"/"+r.Name+"?ref="+url.QueryEscape(r.Branch), nil, &f); err != nil {
		return "", err
	}
	if f.Encoding != "base64" {
		return f.Content, nil
	}
	d, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	return string(d), err
}

// bridgePartial keeps what an order cut off had done, for its answer once it's finished.
func bridgePartial(r bridgeRef) string {
	return filepath.Join(bridgeHome(), "partial", strings.NewReplacer("/", "_", ":", "_").Replace(r.key()))
}

func bridgeLocal(r bridgeRef) string {
	return filepath.Join(bridgeHome(), "outbox", strings.NewReplacer("/", "_", ":", "_").Replace(r.key()))
}

// answer keeps the answer on the tablet and sends it, to the branch the order came from; one
// that can't be sent now goes later (sendUnsent).
func (b *bridgeBox) answer(ctx context.Context, st *bridgeState, r bridgeRef, text string) {
	os.MkdirAll(filepath.Dir(bridgeLocal(r)), 0o700)
	os.WriteFile(bridgeLocal(r), []byte(text), 0o600)
	st.Unsent = append(st.Unsent, r)
	st.save()
	b.sendUnsent(ctx, st)
}

func (b *bridgeBox) sendUnsent(ctx context.Context, st *bridgeState) {
	var left []bridgeRef
	for _, r := range st.Unsent {
		d, err := os.ReadFile(bridgeLocal(r))
		if err != nil {
			continue
		}
		if err := b.put(ctx, r.Branch, bridgeOutbox+"/"+r.Name, d); err != nil {
			fmt.Printf("%s(the answer to %s will be sent later: %v)%s\n", bGrey, r.Name, err, bOff)
			left = append(left, r)
			continue
		}
		fmt.Printf("%s✓ Answer sent (%s, %s/%s).%s\n", bGreen, r.Branch, bridgeOutbox, r.Name, bOff)
	}
	if len(left) != len(st.Unsent) {
		st.Unsent = left
		st.save()
	}
}

// put creates or replaces a file on a branch of the results repo.
func (b *bridgeBox) put(ctx context.Context, branch, path string, d []byte) error {
	c, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	gh := b.gh(c)
	body := map[string]string{
		"message": "Bridge: " + filepath.Base(path),
		"content": base64.StdEncoding.EncodeToString(d),
		"branch":  branch,
	}
	var have struct {
		Sha string `json:"sha"`
	}
	if gh.call("GET", "/contents/"+path+"?ref="+url.QueryEscape(branch), nil, &have) == nil && have.Sha != "" {
		body["sha"] = have.Sha
	}
	return gh.call("PUT", "/contents/"+path, body, nil)
}

func newUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// bridgeOrder takes the /new and /model lines off the top of an order.
func bridgeOrder(st *bridgeState, text string) (prompt string, notes []string) {
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	for len(lines) > 0 {
		f := strings.Fields(lines[0])
		switch {
		case len(f) == 1 && f[0] == "/new":
			st.Session = ""
			notes = append(notes, "new conversation")
		case len(f) == 2 && f[0] == "/model":
			st.Model = f[1]
			notes = append(notes, "model "+f[1])
		default:
			return strings.TrimSpace(strings.Join(lines, "\n")), notes
		}
		lines = lines[1:]
	}
	return "", notes
}

func bridgeNotes() string {
	return claudeCodeNotes() + `

You are taking orders through "margin-bridge": a more capable AI in the cloud, working for the user, writes each order
and reads your final answer (nobody can answer a question halfway through: decide sensibly and carry on). End every
order with a short report: what you did, what you found (exact outputs, file paths, line numbers), what failed and why.
Only run update, update --local or margin-publish when the order asks for it. update restarts Margin, which
stops you mid-step: the bridge then starts again by itself and carries on with this conversation, so after an
update just go on with the rest of the order. Android's side (outside Alpine's chroot) is reachable through Margin's
plain root shell: printf '%s\n' '<commands>; exit' | timeout 120 nc 127.0.0.1 2324 (Android's files are also under
/proc/1/root from Alpine). Never reboot the tablet or kill condor-init unless the order says so.
You run one-shot (claude -p): when you end your turn the order is over, and wake-ups (ScheduleWakeup) or
background tasks you'd come back to don't work. To wait for something, use ONE Bash call that loops until it's done,
with a long Bash timeout, e.g. timeout 900 sh -c 'while [ -d /proc/PID ]; do sleep 15; done'; then report.`
}

// bridgeRun gives one order to Claude Code and sends back what happened.
func bridgeRun(ctx context.Context, b *bridgeBox, st *bridgeState, r bridgeRef, text string) {
	name := r.Name
	started := time.Now()
	carryOn := st.Running != nil && st.Running.Ref == r
	if !carryOn {
		st.Running = &bridgeCut{Ref: r}
	}
	st.Running.Tries++
	prev, _ := os.ReadFile(bridgePartial(r))
	if st.Running.Tries > bridgeTries {
		st.Running = nil
		st.save()
		os.Remove(bridgePartial(r))
		b.answer(context.Background(), st, r, fmt.Sprintf("# Answer to %s\n\nGAVE UP on the tablet at %s: the order was cut off %d times "+
			"(Margin restarted or the bridge was stopped each time).\n\n## What it did\n\n```\n%s\n```\n",
			name, time.Now().Format("2006-01-02 15:04:05"), bridgeTries, strings.TrimRight(capMiddle(string(prev), 600<<10), "\n")))
		fmt.Printf("%sOrder %s: cut off %d times, given up.%s\n", bRed, name, bridgeTries, bOff)
		return
	}
	prompt, notes := bridgeOrder(st, text)
	if carryOn {
		notes = append(notes, fmt.Sprintf("carrying on after a cut, try %d", st.Running.Tries))
	}
	st.save()
	fmt.Printf("\n%s━━ Order %s%s", bBold+bBlue, strings.TrimSuffix(name, ".md"), bOff)
	if len(notes) > 0 {
		fmt.Printf(" %s(%s)%s", bGrey, strings.Join(notes, ", "), bOff)
	}
	fmt.Printf("\n%s\n\n", prompt)
	var tr strings.Builder // what happened, for the answer
	result, isErr, turns := "", false, 0
	if prompt != "" {
		result, isErr, turns = bridgeClaude(ctx, st, prompt, &tr)
		if isErr && turns == 0 && st.Session != "" && strings.Contains(strings.ToLower(result+tr.String()), "session") {
			// The kept conversation is gone (Claude Code's files were cleared): a new one.
			fmt.Printf("%s(the conversation couldn't be resumed: starting a new one)%s\n", bGrey, bOff)
			st.Session = ""
			st.save()
			tr.Reset()
			result, isErr, turns = bridgeClaude(ctx, st, prompt, &tr)
		}
	} else {
		result = "Settings changed (" + strings.Join(notes, ", ") + ")."
	}
	took := time.Since(started).Round(time.Second)
	if ctx.Err() != nil {
		// Stopped on the tablet (Ctrl-C, margin-bridge off, Margin restarting): no answer yet,
		// the next bridge carries on with this order.
		os.MkdirAll(filepath.Dir(bridgePartial(r)), 0o700)
		os.WriteFile(bridgePartial(r), []byte(string(prev)+tr.String()+"\n[cut off here after "+took.String()+"]\n"), 0o600)
		fmt.Printf("\n%s━━ stopped after %s: the bridge carries on with this order when it runs again%s\n", bBold, took, bOff)
		return
	}
	st.Running = nil
	st.save()
	os.Remove(bridgePartial(r))
	if len(prev) > 0 {
		tr2 := string(prev) + "\n[carried on]\n" + tr.String()
		tr.Reset()
		tr.WriteString(tr2)
	}
	status := "done"
	if isErr {
		status = "FAILED"
	}
	var ans strings.Builder
	fmt.Fprintf(&ans, "# Answer to %s\n\n%s on the tablet at %s, took %s, %d turns, model %s, conversation %s.\n\n",
		name, status, time.Now().Format("2006-01-02 15:04:05"), took, turns, st.Model, st.Session)
	fmt.Fprintf(&ans, "## Answer\n\n%s\n\n## What it did\n\n```\n%s\n```\n", strings.TrimSpace(result), strings.TrimRight(capMiddle(tr.String(), 600<<10), "\n"))
	fmt.Printf("\n%s━━ %s in %s%s\n", bBold, status, took, bOff)
	b.answer(context.Background(), st, r, ans.String())
}

func capMiddle(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max/3] + "\n[… cut …]\n" + s[len(s)-max*2/3:]
}

// bridgeClaude runs `claude -p` on the prompt, showing its steps, and returns its final
// answer, whether it failed, and how many turns it took.
func bridgeClaude(ctx context.Context, st *bridgeState, prompt string, tr *strings.Builder) (string, bool, int) {
	home := os.Getenv("HOME")
	if home == "" {
		home = "/root"
	}
	seedClaudeCode(home)
	cwd := marginSrc
	if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() {
		cwd = home
	}
	args := []string{"--max-old-space-size=768", claudeCodeCLI(), "-p", "--verbose", "--output-format", "stream-json",
		"--model", st.Model, "--permission-mode", "acceptEdits", "--allowedTools", strings.Join(bridgeTools, ","),
		"--append-system-prompt", bridgeNotes()}
	if st.Session == "" {
		st.Session = newUUID()
		st.save()
		args = append(args, "--session-id", st.Session)
	} else {
		args = append(args, "--resume", st.Session)
	}
	rctx, cancel := context.WithTimeout(ctx, bridgeMaxRun)
	defer cancel()
	cmd := exec.CommandContext(rctx, "node", args...)
	cmd.Dir = cwd
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = append(os.Environ(),
		"DISABLE_AUTOUPDATER=1", "USE_BUILTIN_RIPGREP=0", "SHELL=/bin/bash", "MARGIN_FROM_CLAUDE=1",
		"CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1",
		"PATH="+claudeCodePrefix()+"/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl-C reaches us, we stop it
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err.Error(), true, 0
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return "Claude Code didn't start: " + err.Error(), true, 0
	}
	result, isErr, turns, gotResult := "", false, 0, false
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		var ev bridgeEvent
		if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &ev) != nil {
			fmt.Println(line)
			tr.WriteString(line + "\n")
			continue
		}
		switch ev.Type {
		case "assistant", "user":
			bridgeShow(ev, tr)
		case "result":
			result, isErr, turns, gotResult = ev.Result, ev.IsError, ev.NumTurns, true
			if ev.SessionID != "" {
				st.Session = ev.SessionID
				st.save()
			}
		}
	}
	werr := cmd.Wait()
	if !gotResult {
		isErr = true
		result = "Claude Code ended without an answer"
		if werr != nil {
			result += " (" + werr.Error() + ")"
		}
		if rctx.Err() == context.DeadlineExceeded {
			result += fmt.Sprintf(": stopped after %s", bridgeMaxRun)
		}
		result += ". The last lines of what it did are below."
	}
	return result, isErr, turns
}

type bridgeEvent struct {
	Type    string `json:"type"`
	Message struct {
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			Content   json.RawMessage `json:"content"`
			IsError   bool            `json:"is_error"`
			ToolUseID string          `json:"tool_use_id"`
		} `json:"content"`
	} `json:"message"`
	Result    string `json:"result"`
	IsError   bool   `json:"is_error"`
	NumTurns  int    `json:"num_turns"`
	SessionID string `json:"session_id"`
}

// bridgeShow prints one step (Claude's words, a tool call or its result) and adds it to tr.
func bridgeShow(ev bridgeEvent, tr *strings.Builder) {
	for _, c := range ev.Message.Content {
		switch c.Type {
		case "text":
			if t := strings.TrimSpace(c.Text); t != "" {
				fmt.Println(t)
				tr.WriteString(t + "\n")
			}
		case "tool_use":
			in := toolInputShort(c.Name, c.Input)
			fmt.Printf("%s● %s%s %s\n", bBlue, c.Name, bOff, in)
			fmt.Fprintf(tr, "● %s %s\n", c.Name, in)
		case "tool_result":
			res := toolResultText(c.Content)
			mark := "└"
			if c.IsError {
				mark = "└ (error)"
			}
			fmt.Printf("%s%s %s%s\n", bGrey, mark, headLines(res, 4, 300), bOff)
			fmt.Fprintf(tr, "%s %s\n", mark, headLines(res, 40, 4000))
		}
	}
}

// toolInputShort is a tool call's input as one short line: the command, the file, the pattern.
func toolInputShort(name string, raw json.RawMessage) string {
	var m map[string]any
	json.Unmarshal(raw, &m)
	for _, k := range []string{"command", "file_path", "pattern", "url", "query", "path"} {
		if v, ok := m[k].(string); ok {
			return oneLine(v, 400)
		}
	}
	return oneLine(string(raw), 200)
}

func toolResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &parts)
	var sb strings.Builder
	for _, p := range parts {
		sb.WriteString(p.Text)
	}
	return sb.String()
}

// headLines is the first n lines of s (at most max bytes), indented under a tool call.
func headLines(s string, n, max int) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	more := 0
	if len(lines) > n {
		more = len(lines) - n
		lines = lines[:n]
	}
	out := strings.Join(lines, "\n  ")
	if len(out) > max {
		out = out[:max] + "…"
	}
	if more > 0 {
		out += fmt.Sprintf("\n  … %d more lines", more)
	}
	return out
}
