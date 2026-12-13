---
name: margin
description: How to work on Margin (the Condor TRA-901G tablet OS in this repo) the way the user wants it: safety rules, the tablet workflow (the Claude bridge first, then CLIPBOARD.md and margin-results), building for the 32-bit tablet, merging to main, and the speed and feel rules every screen must follow. Read it before any change to this repo, every session, every model.
---

# Margin: how to work here

This is the user's standing instructions, gathered in one place (2026-11-08, the user: "put all
what I taught you to do, the instructions, the speed, everything"). CLAUDE.md holds the facts
and the history (what's built, what was found on the tablet); this file holds **how** to work.
When the two disagree, the newer dated rule wins; update both.

## 1. Before anything
- Read `CLAUDE.md` (the "How the system works" diagram first), then the part of
  `docs/KNOWLEDGE.md` your task touches before suggesting anything about OS options, firmware
  or flashing. What's next: `docs/MARGIN-BACKLOG.md`, Soma's: `docs/SOMA-BACKLOG.md`.
- Don't re-litigate decisions listed in CLAUDE.md ("Decisions already made").
- The user is a beginner-to-intermediate: short steps, exact commands, plain words.
- **Show screenshots of what you're building, every time** (the user, 2026-12-05): render the
  screens you changed with the tests' `shot(t, c, name)` (`MARGIN_SHOTS=/home/user/margin/shots
  go test -run ...`; `shots/` is git-ignored), look at them yourself, and send them with
  SendUserFile (display render) in the same answer. Add a `shot` to any new screen's test.
- **Don't sit waiting.** The bridge can take minutes or be off (the tablet's battery runs flat):
  queue the order, wait for it in the background, and keep fixing, testing and shipping what
  doesn't need its answer (the user, 2026-12-05: "Ur stuck again").

## 2. Safety (always)
1. Never write to the tablet's flash without explicit approval for that exact command
   (`fastboot flash|erase|format|oem|update`, `dd of=/dev/block/...`, wipes, resets).
   Reading is fine.
2. Never touch sector 0 or the OSIP boot/recovery/fastboot slots: signatures are enforced.
   The only /system change is the hook, via `margin takeover install-hook`.
3. `takeoverHook` in cli/takeover.go is byte-identical to the tablet's hook: never edit casually.
   `/data/condor/` and the process name `condor-init` stay (the hook depends on them).
4. Explain the risk in plain words before anything that could stop the tablet booting.

## 3. The tablet: go through the bridge first (2026-12-03, always)
The user: "make each request from me use the bridge". Whenever a task needs something done
**on the tablet** (run a command, read init.log, test a fix after `update`, check a file, play a
test film), you send the order yourself to the tablet's own Claude Code through the bridge, read
its answer, and carry on. Don't ask the user to run commands or send photos for that. The
Clipboard (section 4) is the fallback, for when the bridge doesn't answer, and for what only the
user can do: look at the screen, listen, touch, judge how something feels.

How the bridge works: `margin-bridge` (os/margin-init/bridge_linux.go) runs in the background on
the tablet (`margin-bridge on`, started by Margin after every restart: bridgekeep_linux.go). Every
8 s it looks for new files `bridge/inbox/*.md` in the private repo `user445879785/margin-results`
(default branch and every `claude/` branch), gives each one to Claude Code (signed in with the
user's account, Opus 4.7, bash as root inside Alpine, cwd /root/margin-src, one conversation
kept from order to order) and writes the answer to `bridge/outbox/<same name>` **on the branch
the order came from**: its final report, then every tool call with its output.

Steps:
1. Attach the repo: `mcp__claude-code-remote__add_repo` owner `user445879785`, repo
   `margin-results`, access `push`. Clone it into your scratchpad; work on **your session's
   branch** (`git checkout -B <your branch>`, after `git fetch origin <your branch>` if it
   exists). A cloud session can't write through GitHub's API, only `git push` its own branch,
   and that's enough.
2. Write `bridge/inbox/NNNN-short-slug.md` (NNNN = next number on your branch). Optional first
   lines: `/new` (fresh conversation), `/model <name>` (`opus` = 4.7 is the default; Opus 5.5
   is refused for this Claude Code version). A line `/stop` alone stops the bridge and turns it
   off. Commit, push (retry on network errors).
3. Wait for `bridge/outbox/NNNN-short-slug.md` on your branch: a Monitor with an until-loop
   (`until git fetch -q origin <branch> && git cat-file -e FETCH_HEAD:bridge/outbox/<file>; do
   sleep 20; done`), not foreground sleeps. A short order answers in 30 s to 3 min; a tablet
   build takes several minutes.
4. Read the answer and check its claims against the tool outputs in "What it did". Note
   findings in CLAUDE.md as usual (with the date).
5. No answer after ~3 minutes for a short order: look in `bridge/outbox` on every branch for
   recent answers (is it alive at all?). Then ask the user to tap Clipboard "Claude bridge:
   start by itself..." (or `margin-bridge log` to see what it's doing), and fall back to the
   Clipboard for this one.

Writing orders (it's a capable model on a slow 32-bit tablet, with nobody to answer its
questions):
- One clear task per order: the goal, the background you already know (causes found, file and
  line), exact commands to run, what not to do, and exactly what to report (exact outputs).
- Code changes are made **here**, tested and merged to main, then the order says "run `update`,
  then test X". With `margin-bridge on`, `update` restarts Margin under the order and the bridge
  carries on with the same order and conversation afterwards (up to 3 cuts), so put the test
  steps after `update` in the same order. Don't have the tablet edit Margin's code unless it's a
  quick experiment (it can't commit; `margin-publish` only on the user's say-so).
- Android's side (outside the chroot: /data/condor, Android's programs with their environment):
  through Margin's plain root shell, `printf '%s\n' '<cmds>; exit' | timeout 120 nc 127.0.0.1 2324`.
  From Alpine, Android's files are under /proc/1/root.
- It runs one-shot (`claude -p`): ending its turn ends the order, and it can't schedule a wake-up
  (seen 2026-12-03, order 0003: it stopped "waiting for the next tick" mid-build). For long steps
  tell it to wait inside ONE looping Bash call with a long timeout (its system notes say so too).
- Use `/model haiku` as the order's first line unless the task really needs more (the user,
  2026-12-05: the account's usage runs out otherwise).
- Tell it: ONE Bash call per step (it loses track across many); busybox tools (`ls` has no
  `--time-style`, no `head` in Android's shell); never `source` a file that holds a User-Agent or
  other text with spaces; write outputs into the answer verbatim, trimmed to what matters.
- Waiting for `update` in an order: empty the log first (`: > /tmp/margin-update.log`) or match
  only lines written after the order started. /tmp/margin-update.log keeps the previous update's
  "installed" line, and a wait loop that greps it moves on at once, before the new build is in
  (bridge 0027/0029, 2026-12-05: the tests then ran on the old Margin).
- `update` refuses when /root/margin-src has local edits ("changes that aren't on GitHub"): order a
  backup (`cp -a /root/margin-src /root/margin-local-backup-<date>`) then `update --force`.
- One tablet build per order (minutes each). Never order anything the safety rules forbid
  (flash/`dd of=`/hook/sector 0/wipes); never order a reboot or killing condor-init unless the
  task is exactly that and the user agreed.

## 4. Commands for the user go in CLIPBOARD.md (the fallback)
The user can't type long commands or paste on the tablet.
- Whenever you ask the user to run something on the tablet, add it to `CLIPBOARD.md` (newest
  first, `## short plain title`, then a fenced block) and push it to `main` **before** answering.
  Remove commands that are no longer useful.
- Tell the user: Terminal > Clipboard, tap the command by its title, press return.
- Need the output? Open the fence with ```` ```send ````: the tablet uploads the result to the
  private repo `user445879785/margin-results` (`results/<date>/<time>-<title>.md`). When the
  user says they ran it, attach that repo (read) and read the newest files; don't ask for photos.
- Every fence needs a title line the tablet sees (TestClipboard checks it).

## 5. Building, testing, merging
- Go code: `cli/` (Windows tool), `os/margin-init` (the tablet). `gofmt`, `go vet` before commit.
- **The tablet is 32-bit**: `GOOS=linux GOARCH=386 go build ./...` and `GOARCH=386 go test ./...`
  in `os/margin-init` before pushing (a 1<<62 constant once broke the tablet's own `update`).
- No Go in a cloud session: see CLAUDE.md "Building in a cloud session without Go".
- **Push to `main` yourself in every repo (Margin, Playbox Music, all of them), never ask for
  approval** (the user, 2026-12-13: "Always push to main, don't wait for my approval").
- **Merge your own work into `main` yourself, ALWAYS, the moment the tests pass. Never ask "say go",
  never hold a finished fix waiting for the user** (the user, 2026-12-05, furious at being asked).
  Then queue the bridge order to install it. Bridge orders never wait for the user to act.
- Merge once the tests pass, then tell the user it's
  merged and that `update` in the Terminal tab installs it. Don't ask them to merge.
  Bigger batches: several items per merge. Small doc/Clipboard changes can go in at once.
- No model names in commits, comments or docs.
- The repos live under `user445879785/` now (margin, margin-results).
- **Keep CLAUDE.md current** in the same session: a status bullet per thing done, findings from
  margin-results with their date, replaced findings updated. Don't wait to be asked.

## 6. Speed and feel: the rules every screen follows
The tablet is an Intel Atom Z2580 (2 cores x 2 threads), 1200x1920 portrait on a **landscape**
1920x1200 framebuffer (Rot90): a logical column is a native row. Everything the user called
slow came from breaking one of these rules. Measure on the PC (`go test -bench`, the
`MARGIN_SPEED=1` tests); the Atom is roughly 10-15x slower.

1. **Never redraw what didn't change.** The terminal is the model the user holds up ("the
   terminal is instant"): it draws only the cells that changed (console.go render). A key typed
   in a field draws only the text's strip of the bar above the keyboard, from a kept picture of
   the bar without its text (typebar.go, `typeBarCache`); the composer the same
   (`composerTitle`). Never redraw a whole page for a key.
2. **Anything that follows the finger runs in a frame loop, never per touch event.** Moves only
   record where the finger is; one goroutine draws the latest position once per vertical blank
   (`waitVsync`), skipping the moves in between. Drawing each move in turn makes the picture
   fall further and further behind the finger. Examples: pages (fastscroll.go `frameLoop`),
   the terminal's scrollback (termscroll.go `termKick`), a dragged to-do (work_drag.go
   `dragDraw`). For anything else that follows a finger, use `c.onFrame(&job, draw)`
   (framejob.go): it keeps only the latest move; `job.flush()` on lift, `job.drop()` to cancel.
3. **Moving pictures are copies, not drawings.** Turn a picture into the framebuffer's layout
   once (turnScreen / turned lines) and make each frame one `copy` per native row. Text and
   glyphs are drawn once and kept (glyph cache, kept terminal lines, kept keyboard picture).
   Flush frames with `s.frame = true` (no shadow compare).
4. **Follow the finger pixel by pixel**, with iOS physics: fling (`flingMotion`), rubber band
   and bounce at the ends, rest on a line/cover (`easeTo`). No jump when the slop is passed
   (move from where the slop ended). A finger on moving content catches it; that lift isn't a
   tap.
5. **Background drawing gives way to the finger.** A redraw nobody is waiting for (a page after
   a pause in typing, a kept view brought up to date) runs inside `yielding(...)`; touches and
   held-key repeats mark themselves with `touchWaits()` so it stops at the next `drawCheck`.
   Restore `c.page`/`c.tabsOn` when it gave way, and try again when idle.
6. **Fixed parts stay fixed**: the tab band (`page.header`), the bottom band (`page.footer`) and
   the workstation's rail (`page.left`) never move when a page scrolls, on the CPU path *and*
   the GPU path (the GPU page quad starts at `page.left`). The user has "Draw With the GPU" on:
   test both paths.
7. **Feedback at once**: buttons show pressed 70 ms after touch-down (press.go); a long press
   **lifts** what's under the finger (grows ~6% with a shadow, lift.go `liftAt`) before its
   menu, sheet or drag; tabs and the rail answer on touch-down (`instantTap`).
8. **Memory**: 2 GB, 32-bit (~3 GB of address space for margin-init), `SetMemoryLimit(400 MB)`.
   Never memory-map a big file (a film, a big archive): after a while there's no free stretch
   that large ("cannot allocate memory"); read it in pieces (the torrent library runs with
   TORRENT_STORAGE_DEFAULT_FILE_IO=classic for this). Keep caches bounded (views 112 MB,
   kept terminal lines a few screens, covers 48 MB); reuse big buffers instead of allocating
   per frame.
9b. **Typing anywhere uses the type bar** (typebar.go: `fieldTyped`, `drawTypedText`), like the
   terminal: keys draw only the text strip, and the page under it (results, suggestions) is
   redrawn while typing for search fields, as Playbox's `pbRedraw` does for `search`,
   `ytsearch`, `pcsearch`. A new search field must be added there, show suggestions/results while
   typing (debounced ~250-400 ms, fetched outside drawMu, older search cancelled), and never wait
   for return (the user, 2026-12-05: YouTube and podcast search lacked it).
9c. **A row's buttons belong to where it is on screen.** Sideways rows set their buttons in their
   paint closure for the offset painted; anything painting a row elsewhere (off-screen prefetch at
   offset 0, `rowWhole`) must keep `page.rowBtns[id]` as it was, or every tap lands on the wrong
   cover (2026-12-05: "clicking on a video isn't clicking it, the range is offset").
9d. **No log line per touch move or per frame**: a log write per brightness step made the slider
   lag. Log summaries (every N frames, every 5-10 s).
9a. **Never call `f.Fd()` on a pipe or socket you may need to close from another goroutine**:
   Fd() turns it to blocking mode, and a write blocked on it then can't be ended by Close (the
   film's sound pump stayed stuck for good, 2026-12-03). Use `f.SyscallConn()` + `Control`.
9. **Never wait on anything slow while drawing (under drawMu)**: no network, no disk scans, and
   never the torrent client (its lock is held for seconds while peers connect or a torrent is
   dropped). Draw from kept copies refreshed in the background, e.g. `engine.shownStatus(j)`
   (a poller keeps it), not `engine.status(j)` (2026-11-08: the player's spinner moved once
   every 2 s because of it).
10. **Never take drawMu in a callback that may run under drawMu** (it froze Margin for good once:
   addons remove). Hand it to a goroutine.
11. **The panel shows ~60 frames a second at most** (vsync-paced): asked for "160 fps", say so
    plainly and make every frame cost a few ms so all 60 are hit. Content that scrolls without
    end (the Planner's week, work_calweek.go) is kept as turned strips per item (day, line) and
    composed per frame; cache them bounded and prefetch neighbours when idle.
12. Motion (animations + smooth scroll) is on by default; every animation is time-boxed
    (`c.frames`) and tests run with `animScale = 0`.

## 6b. Lessons from the tablet (keep adding)
- DNS on the tablet: Go's resolver retries by dialing again, and a UDP dial never fails, so a
  resolver Dial that always tries the same server first never fails over. Margin's turns to the
  next server on every dial, and dialContext (proxy.go) caches answers 10 min and keeps an old one
  when a lookup fails. Anything long-running that fetches over and over (relay pieces) must try
  again before giving up (bridge 0022: YouTube stopped after minutes on "lookup ... i/o timeout").
- Through Margin's own proxy (127.0.0.1:3128) YouTube answers captions with 429; straight over
  Wi-Fi they come. yt-dlp uses the proxy only when the PC gives the internet.
- **Android's services wait for system_server's "permission" service**, which never runs under
  Margin: anything going through mediaserver/AudioFlinger/AudioPolicy (volume, A2DP route,
  http playback) hangs for ever even as root. Our helpers register a yes-saying "permission"
  BBinder (btperm.cpp, marginplay); register only when none is there (CHECK_SERVICE first), or
  servicemanager kills the old one each time. mediaserver's INTERNET check only matches a
  lowercase `http://`: pass `HTTP://` and it plays.
- **One helper process at a time**: kill leftovers (old marginbt/marginplay) before starting a new
  one; two at once fight over sockets and devices.
- **Margin's proxy (127.0.0.1:3128) is slow for big downloads** (0.1 MB/s for YouTube vs 3-4 MB/s
  direct on Wi-Fi): media goes direct over Wi-Fi (`relayClient`) unless `margin net` is the
  internet (`pcTunnelUp`).
- **yt-dlp on the Atom**: the web client's JavaScript puzzle takes ~84 s with QuickJS, ~45 s with
  Node (gives every height); `android_vr` needs no puzzle (12-30 s) but gives only 360p (format
  18). Start on that, fetch the full list while it plays. Keep yt-dlp's cache on. YouTube's
  "trending" page is gone (2026-12): recommendations come from searches seeded by the history.
- **Go's xml decoder with `xml.HTMLAutoClose` breaks RSS** (`<link>` is an HTML empty tag): every
  item after the first `<link>` is lost (podcasts showed no episodes). Don't use HTML settings
  for XML feeds.
- `int` is 32 bits on the tablet: time maths in milliseconds and byte counts over 2 GB use int64.
- Tests: anything using httptest must also set `webClient` to `srv.Client()` (webGetCtx doesn't
  use the default client); yt-dlp is faked by `runYtdlpHook`; YouTube video ids must be 11
  characters or `parseFlat` drops them.

## 7. Look
- Apple's iPadOS look: Inter as the system font, the terminal in DejaVu Sans Mono, dark by
  default, system blue #007aff (light) / #0a84ff (dark), no orange. Books looks like Apple Books
  on iPad (light mode there when asked); the workstation (Soma tab) uses its own wk colours and
  the accent from Soma's settings.
- Kindle-style Home and paged reading; e-reader calm: instant changes beat slow animations.

## 8. Where to look
- Screen and drawing: screen.go (Screen, blitRGBA, Flush), anim.go, fastscroll.go, scroll.go,
  gpuscroll.go, press.go, lift.go.
- Typing: keyboard.go (keys, repeat), typebar.go (bar above the keyboard), lineedit.go,
  work_compose.go (new to-do composer).
- Terminal: console.go (render), termui.go (touch, selection, shortcuts), termscroll.go
  (smooth scrollback), vt/ (the terminal emulator), clipboard.go.
- Soma/workstation: work*.go, soma*.go; planner drag: work_drag.go.
- Tests: `testConsole(t)` (power_test.go), `workAt(t, page)`, `shot(t, c, name)` (PNG with
  MARGIN_SHOTS=<dir>).
