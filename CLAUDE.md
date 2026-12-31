# Margin: project memory

## Read the Margin skill first (always, every session, every model)
**Before any work, read `.claude/skills/margin/SKILL.md`** (also loadable as the `margin`
skill). It holds how the user wants the work done: safety, the Clipboard/margin-results flow,
building for the 32-bit tablet, merging to main yourself, and the **speed and feel rules**
(never redraw what didn't change, frame loops that follow the finger, fixed rail/header,
lift on long press...). Come back to it whenever you're about to change how something draws
or reacts to touch. When the user teaches a new rule, add it there too.

Turning an old **Condor TRA-901G** tablet into its own little Linux machine: it boots straight
into our userspace (Alpine Linux + our Go `margin-init`) on top of Condor's signed kernel, with
Wi-Fi, SSH and a console on its screen. Plan and what's next: `PLAN.md`. Everything learned,
with sources: `docs/KNOWLEDGE.md` (read it before suggesting anything about OS options,
firmware or flashing). **Start with "How the system works" below.**

## Anything on the tablet goes through the Claude bridge first (always, every model)
The user (2026-12-03): "make each request from me use the bridge". When a task needs something
run, read or tested **on the tablet**, send the order yourself to the tablet's own Claude Code
through the bridge (`bridge/inbox/NNNN-slug.md` in the private repo
`user445879785/margin-results`, pushed on your session's branch; the answer comes back in
`bridge/outbox/` on that branch) and read the answer, instead of asking the user to run
commands or send photos. The steps, how to write orders and the fallback are in
`.claude/skills/margin/SKILL.md` section 3. The Clipboard (below) is the fallback when the bridge
doesn't answer, and for what only the user can do (look, listen, touch).

## Commands for the user go in CLIPBOARD.md (the fallback, every model)
The user can't type long commands on the tablet and can't paste into it. So **whenever you ask
the user to run something on the tablet** (Shell tab, Claude tab), also add it to `CLIPBOARD.md`
at the repo root and push it to `main` before you answer. The tablet's Terminal has a
**Clipboard** button over the keyboard that fetches that file from GitHub; the user taps a
command and it's typed for them (they press return). Format: newest first, a `## short plain
title` line, then the command in a fenced block (multi-line is fine). Remove commands that are
no longer useful so the list stays short. In your answer, tell the user to open
Terminal > Clipboard and tap the command by its title, instead of asking them to type it.
(clipboard.go; the file is cached on the tablet in /data/condor/clipboard.md for offline use.)

**Seeing the output without the user copying it:** open the fence with ` ```send ` for any
command whose output you need. The tablet runs it through `cbrun`, which shows the output and
uploads it to the **private** repo `user445879785/margin-results` as
`results/<YYYY-MM-DD>/<HHMMSS>-<title-slug>.md` (command, exit code, output). When the user says
they ran it, attach that repo (read access) and read the newest files there instead of asking
for photos. The tablet's token is pasted once from the phone (Send to Books page > Link GitHub,
github_link.go; saved 0600 in /data/condor/github.json); the results repo must be private (the
link refuses a public one), never the public margin repo.

## Names (2026-10-27: the OS is Margin)
The OS was called condor until 2026-10-27; it is **Margin** now (repo user445879785/margin;
the PC tool `margin.exe`, the tablet program `margin-init`, the GPU helpers `os/margin-gl`
and `marginsf`). "Condor" (capital C) is the tablet's maker and model: Condor TRA-901G,
Condor's kernel and boot logo. Keep those.

A few old names stay **on purpose**, because the tablet's /system startup hook depends on them
and rewriting the hook needs the PC over USB (`margin takeover install-hook`, safety rule 3):
- `/data/condor/` is still Margin's folder on the tablet (`marginHome`); the hook checks
  `/data/condor/autostart|takeover|bootfail` and execs **`/data/condor/condor-init`**, so
  margin-init is installed under that file name and runs as process `condor-init`
  (`initProc` in cli/takeover.go; `pidof condor-init` in update.sh / wifi-update.ps1).
- `takeoverHook` in cli/takeover.go is byte-identical to the hook on the tablet (md5
  9ed5cd11...): `margin takeover status` compares it, so never edit its text casually.
- Kept for a smooth move: the PC tool reads `~/.condor` when `~/.margin` doesn't have something
  yet (`homePath`), the scripts read the old `~/.condor\tablet-ip`, the wifi script copies
  `/etc/condor/wpa.conf` to `/etc/margin/` once, and margin-init deletes the old
  `/etc/profile.d/condor.sh`. Real folders keep their names too: the PC backup
  `C:\Users\pro\condor-backup` and the microSD's `condor/`.

## How the system works (2026-10-03)
```
power on → signed kernel + ramdisk (stock, can't change) → Android init
  → init runs /system/etc/install-recovery.sh as root (service flash_recovery, class main)
      = our hook (cli/takeover.go: takeoverHook). If /data/condor/autostart (every boot) or
        /data/condor/takeover (one-shot) exists: stop bootanim + zygote, exec margin-init.
        Crash-loop guard: /data/condor/bootfail counter; at 5 the hook boots Android and
        deletes autostart. margin-init clears it after 25 s (bootguard.go).
  → /data/condor/condor-init (os/margin-init, Go, linux/386, runs as root, logs to init.log)
      - fixes the clock (no RTC battery: floor = its own install mtime), hostname "margin"
      - screen: Linux console on fb0 (console.go + vt/), Go Mono, 73x57 cells, portrait
      - shell: Alpine login shell in a chroot of /data/alpine on a pty (pty_linux.go),
        with /proc /sys /dev /tmp(tmpfs) /system(bind) mounted (alpine_linux.go)
      - alpineBoot: writes Alpine config (prompt, proxy env, /usr/local/bin/wifi), runs
        `wifi boot` (rejoin saved network), starts sshd if openssh is installed
      - ports (all 127.0.0.1 except sshd):
          2323 console: `margin term` joins the screen's session (PC + tablet share it)
          2324 plain root shell (no pty), back door for tools
          2325 tunnel: `margin net` control/data connections (internet over USB)
          3128 HTTP proxy: via the PC when margin net runs, else direct over Wi-Fi
          22   sshd inside Alpine (keys only), reachable over Wi-Fi
  adbd keeps running the whole time, so the PC can always fix things over USB.
```
- On the tablet: `/data/condor/` (margin-init, autostart, bootfail, hook.log, init.log, shrc),
  `/data/alpine/` (Alpine 3.24 x86 root; `/etc/margin/wpa.conf` = saved Wi-Fi network, carried
  over from `/etc/condor/` by the wifi script).
- Without Alpine installed, the console falls back to Android's `/system/bin/sh`; if the
  fonts fail, to the `ui` launcher; if the console fails entirely, the touch test screen.

## Daily workflow (PowerShell on the PC)
```
.\dev.cmd           build margin-init for linux/386, push + restart (or arm + reboot)
wifi-update.cmd <ip>  same over Wi-Fi, no USB (IP remembered after the first time)
vault.cmd             the iCloud Obsidian vaults for Browser > Obsidian (asks the tablet's code once; keep it open)
update  (in the tablet's Terminal tab)  the tablet fetches, builds and installs it by itself
update --local                   same, from /root/margin-src as it is (fixes made on the tablet)
Terminal > Claude tab            Claude fixes Margin on the tablet (API key asked once)
margin term                      the tablet's console from the PC (Ctrl+] leaves)
ssh root@<tablet ip> / margin ssh  same over Wi-Fi (keys set up by margin ssh setup)
margin alpine run <cmd>          run one command inside Alpine (exit code checked)
margin net                       internet over USB for the tablet (leave running)
margin takeover status           hook, autostart, margin-init md5, last log lines
margin takeover auto on|off      boot into Margin every time / back to Android
margin takeover install-hook     update the /system hook (one file, md5-checked, ro after)
margin reboot
```
Rebuild the CLI after pulling CLI changes: `cd cli; go build -o margin.exe .; .\margin.exe setup`
(close `margin term` windows first, the exe is locked while they run).
GitHub is often unreachable from this PC: pull with a retry loop, or use a git bundle.

## The machine you're running on
- Windows PC, PowerShell. The tablet is attached over **micro-USB**. A WSL Linux environment
  is available but USB devices aren't visible in WSL without `usbipd`, so use Windows tools.
- `margin` CLI (Go, `cli/main.go`) is on PATH after `margin setup`; it wraps adb/fastboot
  from `%USERPROFILE%\.margin\platform-tools` (auto-downloaded). Use `margin` commands
  first; call `adb`/`fastboot` directly from that folder when you need something it lacks,
  then consider adding it as a `margin` subcommand.
- Rebuild the CLI: `cd cli; go build -o margin.exe .; .\margin.exe setup`.

## Device facts (verified)
- Condor TRA-901G, made in Algeria, ~2014. Intel Atom **Z2580** (Clover Trail+, 32-bit x86
  Android build), PowerVR SGX544MP2, 2 GB RAM, 16 GB eMMC + microSD, 8.9" 1920×1200 IPS,
  micro-USB, DC 5V 2A. Ships Android **4.2.2**. Likely an OEM twin of the **Ramos i9**.
- Root: setuid `/system/bin/su` (mgyun, "16 com.mgyun.shua.su") + manager app
  `/data/app/Superuser.apk` (com.mgyun.superuser). Defender blocks the APK on the PC.
- Battery is old; it showed the "battery too low" screen and needed a long charge.
  It boots (Condor logo → Android). Screen is protected by a **pattern lock**.

## Recon findings (2026-10-03)
- Serial CLV13E2A6BD, build `Condor_TRA-901G_20151127`, platform `clovertrail`, ABI x86, API 17.
- Kernel **3.4.34** SMP PREEMPT (built 2015-11-27, gcc 4.6) → Go (needs ≥3.2) and Alpine OK.
- Root: `su` works over adb. `/proc/cmdline` and dmesg need su.
- Display: framebuffer `psbfb` (fb0, Intel MID PowerVR/psb driver), GPU module `sgx`.
  **Native scanout is 1920x1200 landscape** (mode `U:1920x1200p-0`, 32 bpp XRGB: r16 g8 b0,
  stride 7680, one page, fb rotate 0, panel mm unknown), but the tablet is used **portrait**:
  framebuffer x=0 is the top edge, its bottom rows are the left edge. margin-init draws in
  logical portrait 1200x1920 via one setting, `rotation` = Rot90 (`os/margin-init/screen.go`,
  override in /data/condor/rotation). Goodix touch reports native X 0–1920, Y 0–1200 (protocol
  B, slots 0–254), so touch maps through the same setting.
  Backlight: /sys/class/backlight/psb-bl, max 100.
- Touch: **Goodix Capacitive TouchScreen** (event2). Keys: `gpio-keys` (event1, volume),
  `mid_powerbtn` (event3). Accelerometer `bma250` (event0). Audio jack event4.
- Wi-Fi/BT: Broadcom **bcmdhd** (SDIO, mmc2, wlan0 + p2p0), `cfg80211`, `bcm_bt_lpm`.
  Modules live in `/lib/modules` (ramdisk); firmware in `/system/etc/firmware`, `/system/etc/wifi`.
- Cameras: ov5645 (rear), ov2675 (front) via atomisp.
- Storage: ~11 GB /data (internal storage shares /data). No `/dev/block/by-name`.
- Windows adb returns `\r\r\n` from this tablet; the CLI strips every `\r`.
- **Wi-Fi works in takeover mode (2026-10-03)**: `iw` scans fine, but Alpine's
  wpa_supplicant 2.11 fails on this kernel's nl80211 ("Could not allocate genl cache") and
  wext scans fail. Condor's `/system/bin/wpa_supplicant -Dnl80211` works from inside Alpine
  (/system is bind-mounted); it runs as uid 1010 (wifi), so its config + socket dir must be
  owned by 1010 and `wpa_cli` needs `umask 0`. busybox `udhcpc` gets the lease. All of this is
  the `wifi` command (`os/margin-init/wifi.go`); the saved network reconnects at boot.

## Boot chain findings (2026-10-03, verified)
- GPT on mmcblk0: reserved(p1, sector 40) panic factory misc config cache logs system data.
  Identical sector layout to the Ramos i9 `partition.tbl` (p4 is "spare" there).
- **No boot/recovery/fastboot partitions.** Sector 0 holds Intel's OSIP header; its 4 entries
  point into `reserved`: fastboot 4050 (20164 blocks, attr 0x0E), recovery 26050 (18530, 0x0C),
  splash 48050 (1642, 0x04), boot 70050 (15014, 0x00). Load 0x01100000, entry +0x1000.
- Image layout: 480-byte signature block (Intel manifest + RSA, records payload size) +
  4 KB header (cmdline, kernel size, ramdisk size) + 4 KB bootstub + bzImage + gzip ramdisk.
  Flash-tool files add a 512-byte single-entry OSIP sector in front. `margin bootimg` handles
  both; all tablet and Ramos images repack byte-identical.
- droidboot 0.5 (`product: clovertrail`): **`fastboot boot` is disabled** ("boot command
  stubbed on this platform"), `getvar all` returns nothing. Windows needs the Google driver's
  "Android Bootloader Interface" bound manually to USB\VID_8087&PID_09EF.
- Read raw eMMC without writing anything: `su -c 'hd -b <byte offset> -c <bytes> /dev/block/mmcblk0'`
  through `cmd /c ... > file` (PowerShell adds a BOM), decoded and checksum-verified on the PC.
- Dumps of boot/recovery/fastboot from this tablet: `C:\Users\pro\condor-backup\dumps\`.
- `/sdcard/update.zip` = full Ramos i9 Intel flash-tool package (PROD IFWI, DnX, flash.xml);
  its flash.xml **erases factory**. `/sdcard/safeupdate.zip` = DigiflipPro XT911 ROM that also
  writes IFWI: don't use.

## Decisions already made (don't re-litigate)
- Windows 8/10, Kindle OS, Android 5+: **impossible** on this chip (see KNOWLEDGE.md §2).
- Plan: keep Condor's kernel + drivers, replace everything above it. Current direction is
  **"terminal first, then write our own code from scratch"**: our own `/init`, our own
  framebuffer UI and EPUB reader in **Go** (`GOOS=linux GOARCH=386`), developed first on the
  PC with a fake-screen window, then on `/dev/fb0` + `/dev/input/event*` on the tablet.
- ~~Our Linux image goes in the recovery slot~~: impossible, the firmware rejects any
  modified boot/recovery image. Route in use: keep the signed kernel + ramdisk, hook early
  boot from **/system**, stop Android's zygote, run margin-init + Alpine (chroot).
- The user first wanted a **Linux-style system** (console, terminal-first); now (2026-10-03)
  the tablet is a Kindle-like **Books app that is the whole system**, dark by default, with
  Terminal and Settings as its tabs. Exception they asked for later (2026-10-03):
  the **Books app looks like Apple Books on iPad (iPadOS 18), light mode** — the user sent
  screenshots and said "exactly like this"; no orange (they disliked it): system blue
  #007aff, white pages, serif titles (Liberation Serif Bold for New York), Liberation Sans
  for SF. apple.go holds the palette, icons, tab bar, ring, sheets.
- Fallback ladder in PLAN.md if a phase is blocked.

## Current status
- [x] Phase 0: `margin` CLI built (doctor, info, books, install, apps, shell, screenshot, recon, reboot, setup, term)
- [x] Tablet charges and boots to Android
- [x] USB data works (needed reseating/another cable; first tries gave "Device Descriptor Request Failed")
- [x] adb already enabled + PC authorized, works through the pattern lock; **su root available**
- [x] First `margin recon` (2026-10-03): kernel, modules, firmware pulled. Partition dumps
      were skipped because /dev/block/by-name doesn't exist. Fixed in CLI; re-run recon.
- [x] `margin backup`: internal storage (1.55 GB) in `C:\Users\pro\condor-backup\sdcard`
      (Defender quarantined `rootauthor_8.1.1.3.apk`). microSD backup skipped by the user.
- [x] Boot/recovery/fastboot dumped (read-only) and partition table + OSIP mapped (see above).
      `margin recon` fixed to dump OSIP images, reserved, factory, eMMC boot areas, and to read
      root-only init*.rc/fstab via su; not re-run yet.
- [x] `margin bootimg info|unpack|pack`: byte-identical repacks verified
- [x] `fastboot boot`: not available on this droidboot
- [x] Signature test (2026-10-03): **signatures are enforced.** Recovery slot (sector 26050)
      overwritten via `dd` with a 1-byte-changed cmdline (same size): `reboot recovery` fell
      back to droidboot ("RESULT: OKAY", no error text). Control with the original image:
      stock recovery booted ("Aucune commande"). Original restored and verified; sector 0,
      boot and fastboot verified unchanged before and after. → No custom kernel/ramdisk.
- [x] No factory reset (root is too valuable). Pattern lock removed instead: gesture.key deleted,
      locksettings password_type/autolock set to 0; originals on microSD `condor/` + PC `condor-backup\lock`.
      Safety copy of Superuser.apk on microSD `condor/`.
- [x] /system backed up: `condor-backup\dumps\system.img` + microSD `condor/system.img`
      (md5 dd3e7835e36b8120435a62b099ed404a, equals the partition)
- [x] Takeover hook installed: `/system/etc/install-recovery.sh` (stock flash_recovery service
      runs it as root at class main). Verified harmless when not armed.
- [x] **Milestone 1** (2026-10-03): `margin takeover arm` + reboot → zygote/system_server
      stopped, `/data/condor/condor-init` (Go, linux/386) as root draws a test pattern on
      psbfb (colours correct, but drawn in native coordinates it appeared rotated 90°) and
      serves a root shell on 127.0.0.1:2323 (`adb forward`).
      adbd keeps running. Backlight: /sys/class/backlight/psb-bl (was 23).
- [x] Display fix: the panel scans out the read()/write() view of fb0; the mmap view is shifted
      299 rows and ends early. margin-init draws into a RAM back buffer and flushes dirty rows
      with write(); verified by read-back. Backlight set to 80/100 at start.
- [x] `margin takeover push <bin>` / `restart` (restart = touch trigger + `start flash_recovery`,
      so init launches it detached; `su ... &` doesn't survive).
- [x] **Milestone 2** (2026-10-03): touch works. Goodix event2, protocol B, raw X 0..1920 /
      Y 0..1200 in native fb orientation, mapped through the same Rot90 → strokes follow the
      finger. Follow-up: some touch-downs arrive with raw Y=0 in their first frame (logged as
      logical x=1199) → stray dot at the right edge; wait for both axes before drawing.
- [x] `margin term` (2026-10-03): bridges to margin-init's root shell (127.0.0.1:2323) via
      `adb forward`; requires takeover mode (margin-init running). Windows sends CRLF; term.go
      strips `\r` from stdin or every command arrives as "id\r" (": not found"). `cli/term.go`.
- [x] Clock: tablet boots at **2013** (no RTC battery), which breaks TLS. margin-init sets the
      clock forward to its own install time at start (timefix_linux.go); `margin takeover push`
      refreshes that. Manual alternative: `date -s` takes **local** time (fixed CET = UTC+1);
      `date -u +%s` is a toolbox bug (1 h off), verify with `date +%s`.
- [x] Text + launcher (`os/margin-init/ui`, Go fonts): status bar, app list. Kept as a fallback;
      the user preferred a Linux console. `go run ./cmd/ui-preview` renders it to PNG.
- [x] **Linux console on the screen** (console.go, vt/): pty shell, VT100/xterm subset, colours,
      Go Mono; `margin term` shares the session (raw mode on Windows, VT output, Ctrl+] leaves).
      Known: htop etc. render for 73x57, so a smaller PowerShell window scrolls; margin-init
      redraws glyphs from the font each time (CPU-heavy under htop; a glyph cache would fix it).
- [x] **Alpine 3.24 (x86)** in /data/alpine: `margin alpine install` downloads the minirootfs
      (sha256-checked), `margin-init untar` unpacks it (Android has no tar). Console = Alpine
      login shell. apk uses http mirrors through margin-init's proxy.
- [x] **Internet over USB**: `margin net` (no adb reverse on 4.2: reverse tunnel, see tunnel.go).
- [x] **Autostart**: `margin takeover auto on` → every boot goes into Margin, with the
      crash-loop fallback. Needed `install-hook` (the old one-shot hook ignored autostart).
- [x] **Wi-Fi**: `wifi scan|connect|on|off|status|forget|debug` (see Recon findings for why it uses
      Condor's wpa_supplicant). Rejoins at boot; give it ~30-40 s after boot. Proxy retries once.
- [x] **SSH over Wi-Fi**: `margin ssh setup` (openssh, PC's ed25519 key, sshd), sshd at boot.
      Don't run `setup-alpine` (it's for real installs).
- [x] **On-screen keyboard** (keyboard.go): bottom 616 px, console above it (73x38), terminal
      layout (esc tab ctrl alt arrows / numbers / letters / sym layer), one-shot shift/ctrl/alt,
      commits on finger lift, bksp/arrows repeat; `hide` gives the console the full screen
      (73x56), any tap brings it back; the pty is resized (SIGWINCH) both ways.
- [x] Daily-use basics (2026-10-03): glyph cache (glyphs.go), status bar with time, Wi-Fi
      address and battery (bar.go; battery = cw2015_battery, charger = smb347-mains/usb),
      power button toggles the screen (backlight 0 + FBIOBLANK powerdown; touches ignored
      while off), volume keys = brightness (power.go), NTP at boot after Wi-Fi (busybox ntpd),
      shell TZ=WAT-1.
- [x] **Launcher + settings** (pages.go, screens.go): boots to the launcher (terminal,
      settings, books "coming soon"); "≡ Margin" corner of the status bar = home from anywhere;
      the terminal keeps running in the background. Settings: brightness, auto screen-off
      (never/1/5/10 min, idleLoop), Wi-Fi status + reconnect, battery, system, power (restart,
      power off, android = autostart off + reboot; two taps; via `setprop sys.powerctl`).
      Saved in /data/condor/settings.json. Ready-made launchers don't fit: they need X/Wayland
      or a GPU, and fbdev mmap is shifted 299 rows on this panel.
- [x] **Books** (reader.go, epub/): EPUB parsing ported from Soma's reader
      (user445879785/kite-bay-otter-topaz src/lib/epub.ts: container.xml → OPF, percent-decoded
      paths, linear="no" skipped, dc: metadata, 3 cover conventions; Soma's resolvePath tests
      ported). Shelf scans /data/media/0/Books, microSD Books, /data/alpine/root/books,
      /data/condor/books. Paged reader: Soma's themes (night default, paper, sepia), A-/A+,
      line height 1.7, tap left third = back, else forward, volume keys turn pages; progress
      per book as (chapter, first word) in /data/condor/books.json. Soma itself can't run here
      (React web app; no browser engine on the framebuffer).
- [x] **Speed** (2026-10-03): pages took 45-55 ms on a PC (~0.5-1 s on the Atom); now ~9-10 ms.
      Rot90 blit in 8x8 tiles, word-sized, across 4 threads; ui.Fill copies rows; RoundRect
      anti-aliases corners only; ui.CachedFace glyph cache; one reused page canvas; shelf
      metadata cached. `go test -bench Page` (bench_test.go) to measure.
- [x] **Store** (store.go UI, storesrc.go sources, covers.go, opds.go): Kindle-style cover
      grid (3x2 per screen) and a book page (big cover, where to get it, summary). Browsing =
      Project Gutenberg's popular books by topic; a search asks 4 libraries at once and merges
      the same book (normKey: title up to ;:(, + surname; one library's separate editions stay
      apart; the preferred library's title/cover win): Project Gutenberg (gutendex.com, falling
      back after 25 s to gutenberg.org's OPDS feed, which then stays first), Google Books
      (public-domain EPUB downloads; for-sale books = price + description), Internet Archive
      (advancedsearch, EPUB found through /metadata/<id>), Open Library ("public" = IA item;
      lending-only = info; description fetched on demand). Full books first. Covers cached in
      /data/condor/covers, 3 loads at a time, 40 scaled in memory. Downloads try the no-images
      Gutenberg EPUB first; "read preview" = /data/condor/previews (newest 5), "download" =
      /data/media/0/Books. HTTPS via margin-init's proxy with Alpine's CA bundle. Gutenberg OPFs
      have `<meta property>text</meta>`: no xml.HTMLAutoClose in the epub package. Paid-book
      page previews (Google's viewer) need a browser: we show description + price instead.
- [x] **Reader = Soma's reader** (reader.go core/layout/cache, readerui.go gestures+overlays,
      marks.go, lookup.go, wordbook.go, rtext.go, shelf.go): themes night/paper/sepia with Soma's
      colours and mark inks; 5 fonts (Liberation Serif, Latin Modern, DejaVu Serif/Sans, Go,
      all with DejaVu Sans fallback for Arabic), size, line spacing 1.2-2.2, margins, justified
      text. Line by line (Soma's lineFocus): page dimmed at 0.8 except the lit line in the
      theme's mark colour; tap = next line, left sixth = previous, past the ends turns the
      page; long press = jump to that line + select the word; volume keys step lines; a step
      only redraws two strips (refreshLines, pixel-identical to a full redraw, test). Long
      press selects (hold 350 ms), drag extends; menu: highlight (5 Soma inks, overlapping marks
      merge, remove), look up (Wiktionary keyed by the book's dc:language, Datamuse fallback
      for English), translate (MyMemory, AR FR EN ES DE IT PT TR RU; Arabic shaped with
      presentation forms + right to left, no tashkeel), keep (word book with sentence; meaning
      filled in by a background lookup). Contents (chapter titles read in the background),
      highlights list (jump/delete), reading clock (gaps < 2 min count) + daily goal on the shelf,
      books finished per year. Words app: list, word page (type a meaning), review at 2/7/30
      days (Soma's review-queue). Arabic books lay out right to left. No copy (no clipboard here).
      Tests hold drawMu like the touch loop (key() takes it itself: pressKey helper).
- [x] **Apple Books look, from the user's screenshots** (apple.go, bookshome.go, shelf.go,
      store.go, reader.go, readerui.go, pageturn.go, wordbook.go): floating tab bar Home ·
      Library · Book Store · Words · search, reading-goal ring top right (launcher "books" opens
      Home). Home: Continue cards tinted with the cover's average colour, Top Picks
      (illustrated cards into store topics), Want to Read band, Popular Free Books (Gutenberg).
      Reader: Apple's 6 themes Original/Quiet/Paper/Bold(bold body face)/Calm/Focus + Night via
      the half-moon (prefs migrated: theme_set 2), book title on top, centred serif chapter
      titles with an ornament, "n of m" + "k pages left in chapter", rounded highlights, blue
      selection with handles, iPadOS vertical edit menu (Highlight · Look Up · Translate ·
      Keep Word · Remove Highlight; Highlight → 5 inks), controls bar like Books on Mac (Library;
      contents/highlights group; title; line-by-line/Aa/bookmark group) + slider, Themes &
      Settings popover (A/A, half moon, 6 tiles, Customize: font list, page turn Slide/Curl/
      None, spacing, margins, brightness, line by line, translate to, goal), bookmarks (red
      ribbon, Contents | Bookmarks | Highlights). Page turns time-boxed (curl 360 ms, slide 280
      ms; curl shows the page's back with mirrored print). Tests set PageTurn "none".
- [x] **Whole OS in iPadOS's look** (system.go, bar.go, keyboard.go, anim.go, fonts/): Inter
      (OFL, fonts/LICENSE-Inter.txt) is the system font — SF itself may not be used off Apple
      platforms; terminal in DejaVu Sans Mono (Menlo's family). Status bar: time + date left,
      Wi-Fi, battery % and battery icon right, coloured by the screen under it. Home screen:
      wallpaper, Calendar + Books/reading-goal widgets, icons (Books, Book Store, Words,
      Terminal, Settings), frosted dock. Settings: sidebar (device card, Wi-Fi, Battery,
      Display & Brightness, General/About, Restart & Shut Down) + inset grouped panes.
      Keyboard: iPad light (store, words) / dark (terminal) with ⇧ ⌫ return.
- [x] **Animations** (anim.go): composed in the framebuffer's native layout (sideways on the
      portrait screen = whole native rows, a memmove), never redrawn per frame; paced by
      FBIO_WAITFORVSYNC when the driver has it; time-boxed (spring ease-out). push/pop
      (apps, books, store pages, words), rise/fall (Look Up sheet, Contents), page slide/curl,
      the lit line gliding. Frame cost on the PC: push/slide ~1 ms, rise ~2 ms, curl ~3 ms.
      The panel's refresh is logged at start ("panel refresh: N Hz"); 120 Hz is impossible
      (panel ~60 Hz). Tests: animScale (0 = no frames); anim_test.go checks every transition
      ends on the exact new screen.
- [x] **Update over Wi-Fi** (wifi-update.cmd/.ps1): git pull, build, scp to Alpine /tmp, md5
      check, then a detached (setsid) busybox script on the tablet installs into
      /proc/1/root/data/condor (init's root: the real /data/condor seen from the chroot), keeps
      margin-init.bak, restarts via /system/bin/start flash_recovery (bind-mounted Android
      toolbox) and rolls back if no margin-init runs 15 s later. PC polls /tmp/margin-update.log.
      Tested in simulation (good, broken, damaged); not yet on the tablet.
- [x] Animations off by default (cfg.Animations, Settings > Display & Brightness > Motion):
      without a GPU every frame is CPU-pushed; instant changes feel fastest (e-reader style).
- [x] **GPU works without Android's UI** (2026-10-03, os/margin-gl/gltest): PowerVR SGX 544MP,
      OpenGL ES 2.0, swap 62 fps, full-screen texture upload 9.6 ms, full-screen slide 61.6 fps.
      Needs: Android's root + environment (ANDROID_PROPERTY_WORKSPACE from init; run via the
      2324 shell or from margin-init), SurfaceFlinger stopped, and `-mstackrealign` (bionic 4.2
      enters main with a 4-byte aligned stack; clang's movaps faulted). Crash reports:
      /data/tombstones + logcat (gl-run.sh prints both). A crashed GL program can leave the
      display grey/green: reboot (don't FBIOPAN by hand; that made it green).
- [x] **GPU animations: dead end on this panel** (2026-10-03). glanim (gpu.go, gpu_linux.go,
      os/margin-gl/glanim.c → glanim.bin) works and gpu_test.go matches its quads to the CPU
      frames, but on the tablet the screen goes black. gl-show proved it: the GPU renders
      correctly (glReadPixels matches Margin's screen) yet nothing it posts through
      FramebufferNativeWindow is shown (fb0 virtual 1920x1200, pan 0,0; power off/on doesn't
      restore Margin either; reboot does). Android displays via Intel's hardware composer,
      which only SurfaceFlinger drives. Readback + write() would cost what the CPU path costs.
      (Superseded 2026-10-06: the SurfaceFlinger route below works; glanim is no longer used.)
- [x] **Books is the whole system, dark by default** (2026-10-03, user: "boot to kindle directly
      with dark mode, no launcher; terminal and settings as tabs"). No home screen (launcher,
      wallpaper and app icons deleted). Margin starts on Books Home; tab bar: Home · Library ·
      Store · Words · Terminal · Settings · search. Settings' "‹ Books" and the left of the
      status bar ("‹ Books" in Terminal) go back. Dark Mode (Settings > Display & Brightness,
      or the reader's half moon; cfg "light", default dark) switches every screen
      (setPalette: iOS dark colours, apBand/apCard/apGrouped) and books (Night theme;
      ThemeSet 3 migration puts books in Night once).
- [x] **Update from the tablet itself** (2026-10-04): `update` in the Terminal tab (Alpine,
      /usr/local/bin/update = os/margin-init/update.sh, embedded and written at boot). It
      installs go + curl with apk (once), downloads the public margin repo's main branch as
      a codeload tarball into /root/margin-src (not git: Alpine's git needs getrandom(),
      ENOSYS on kernel 3.4), builds margin-init on the tablet (GOTMPDIR on flash,
      GOTOOLCHAIN=auto), then the same detached installer as wifi-update (backup, restart,
      rollback); log in /tmp/margin-update.log. **Verified on the tablet 2026-10-04 (DONE).** First time (before margin-init carries it):
      curl the raw update.sh (busybox wget https went through the proxy's own fetch, which had no CA certs before c930cc5). Dry-run tested on the PC (fetch, build, installer syntax).
- [x] **Easier terminal** (2026-10-04, termui.go, vt scrollback): 3000 lines of scrollback
      (vt keeps lines that scroll off a full-screen region; `clear`'s ESC[3J forgets them),
      swipe down/up to read back (pill "N lines back · tap to return"; output waits while
      scrolled back), hold 350 ms to select + drag, shortcuts bar over the keyboard (Copy ·
      Paste · update · clear · ls · cd .. · wifi), tap the typed line to put the cursor there,
      space bar = trackpad (slide), held keys repeat after 280 ms and speed up 45→15 ms.
      256-colour/truecolour map to the nearest of 16 (bat: BAT_THEME=ansi). Apple dark system colours for ANSI,
      coloured prompt and `ls --color`. Test: termui_test.go.
- [x] **Send to Books** (2026-10-04, sendbooks.go): http on the Wi-Fi address (:80, else :8080),
      local-network clients only; multipart upload of EPUBs into /data/media/0/Books under safe
      names (letters/marks/digits, " (2)" for duplicates), kept only if epub.Open works, max
      300 MB; Library + Settings > Wi-Fi show the address; toast "N books received".
- [x] **Lock screen + power save** (2026-10-04, lock.go): waking shows time, date and the book
      being read (cover, title, progress) on the cover's colour; tap opens Margin where it was
      (Settings > Display > Lock Screen switch, cfg no_lock_screen). Screen off: cpufreq
      governors → powersave and `iw dev wlan0 set power_save on`, restored on wake (only when
      /system/bin/linker exists, i.e. on the tablet). Not verified on the tablet yet.
- [x] **Offline dictionary** (2026-10-04, dict.go): every Look Up result is saved in
      /data/condor/dict/<lang>.jsonl (append-only; "none" entries for words with no page), and
      Look Up asks the saved words first (lookupSaved). Opening a book fetches its distinct words
      (lowercase, elisions stripped, from the current chapter on) in the background, one every
      300 ms; no internet = retry each minute. Customize: Offline Dictionary switch
      (prefs no_offline_dict) + status line. Tests: dict_test.go (testConsole isolates dictDir,
      no background fetch).
- [x] **Scrolling, Kindle-style Home, more Store categories** (2026-10-04, scroll.go,
      bookshome.go, shelf.go, store.go; user sent Kindle/Fable/Bookmory screenshots). Pages can
      be taller than the screen (page.header = fixed tab band tabsH; c.sc.y per mode): vertical
      drags only re-blit a window of the tall canvas (33 ms throttle, thin scroll bar); rows
      (page.addRow with a paint closure, buttons in page.rowBtns) move sideways by repainting
      just that row (70 ms throttle). Taps map through the scroll (pageY). Home: Continue, Top
      Picks, Want to Read (whole library, sideways), Popular (sideways), then 13 store rows by
      topic/language (homeShelves; Gutenberg, 2 loads at a time, debounced homeRedrawSoon).
      Paged by default (Kindle): a swipe jumps a screen / a row by its visible covers in one
      redraw (following the finger costs a 9 MB framebuffer write per step: laggy on the Atom);
      Settings > Display > "Follow Finger When Scrolling" (cfg smooth_scroll) for drag mode.
      Library: 48 books per tall page; Store: 24 per tall page, 26 topics in a sideways capsule
      row. Tests: scroll_test.go; tests switch off Home's background loads/redraws
      (homeLoads/backgroundRedraws) and get longer waits under -race (raceOn).
- [x] **GPU through SurfaceFlinger works** (2026-10-06, os/margin-gl/glsf.cpp): on this panel only
      SurfaceFlinger reaches the screen. glsf asks it for a full-screen layer (libgui's C++ API
      called by mangled name through dlsym: sp<T> returns use a callee-popped hidden pointer on
      i386; EGL needs the ANativeWindow found by its '_wnd' magic 8 bytes into the Surface).
      SurfaceFlinger is commented out of init.rc (Android runs it in system_server), so
      /system/bin/surfaceflinger is run directly. Verified on the tablet: 58-59 fps, Margin's
      screen, red, gradient all shown (gl-sf.cmd).
- [x] **Margin draws through the GPU** (2026-10-06, gpu.go, gpu_linux.go, gpuscroll.go,
      os/margin-gl/marginsf.cpp → marginsf.bin): Settings > Display & Brightness > "Draw With the
      GPU" (flag /data/condor/gpu, off by default). margin-init starts SurfaceFlinger + the
      marginsf helper, which keeps a layer; the screen buffer (s.buf) moves into shared memory
      (/dev/margin-gl.shm) and Screen.dev becomes gpuWriter: Flush = upload the changed rows +
      show. Tall pages (≤ 10000 rows) go to the GPU in 1024-row slices, only those on screen, at
      most 4 at a time (the whole Home page at once, ~37 MB, made touch unresponsive), and scroll as an
      overlay quad at 60 fps, always following the finger, with a fling (tau 0.45 s); sideways
      rows repaint + upload their strip; lifting settles (blitPage + overlayOff). Animations
      use the same helper (quads, as glanim). Safety: /data/condor/gpu.trying until 10 s after
      the layer is up (found at boot = GPU turned off). **Once SurfaceFlinger has had the panel,
      the framebuffer never shows again until a reboot** (verified 2026-10-06: killing it +
      FBIOBLANK powerdown/unblank left the screen black). So: a SurfaceFlinger already running
      (left by the Margin before an update) means the screen goes through the GPU for that
      session, whatever the setting; a helper failure or failed start while SurfaceFlinger runs
      → flag removed + reboot (gpuReboot). Turning it off restarts the tablet. Tests:
      gpuscroll_test.go (software model of the helper; overlay pixels == blitPage). **Not yet
      run on the tablet.**
- [x] **Responsiveness** (2026-10-06): (1) touch: the Goodix sometimes reports a touch's first
      frame with raw Y=0 (logical x 1199) — taps became swipes from the right edge and did
      nothing; touch.go now holds such a finger until it's placed (dropped if lifted first).
      (2) covers: memory held only 40, Home needs 100+, so covers were evicted and reloaded
      forever, each load redrawing all 7808 rows of Home (touches waited, GPU slices went
      stale). Now covers.go keeps scaled covers on disk too (covers/s/<hash>-<w>x<h>, raw
      RGBA, read synchronously: shown at once after the first time, even after a restart) and
      48 MB in memory, least recently drawn dropped. (3) a cover arriving repaints only the
      rows holding it (hrow.covers, paintArrived), uploading their strips to the GPU. (4) the
      visible page slices are sent to the GPU 300 ms after a page is drawn (prefetchPage), so
      the first swipe moves at once. "slow page" in init.log = a page draw over 150 ms.
      (5) sideways rows slide on the GPU too: on the first move a row is painted whole (every
      cover, offset 0) into a strip (≤ 12288 x 512, sent in 1024-wide columns: ES 2 can't
      upload part of a wider picture), then each move is only a quad (gpuStrip, kind 5); fling
      sideways; at settle the row is painted into the page at its offset. Row paint closures
      fill and draw the whole picture they're given (img.Rect), with a 40 px margin for
      shadows. (6) covers.loaded is set by showPage/drawLock for whatever is on screen
      (coverLoaded): Library, Words and the lock screen now redraw when covers arrive (before,
      only Home and Store did). (7) EPUB covers: also an image named *cover*, else the first
      non-SVG picture; WebP decodes (x/image/webp).
- [x] **Soma tab (beta)** (2026-10-06, somasync.go, somadata.go, soma.go): Soma (the user's PC/iOS
      app, user445879785/kite-bay-otter-topaz) on the tablet, synced through Soma's own E2E relay
      (src/lib/sync: crypto.ts, records.ts, engine.ts). Go port: recovery code (Crockford
      base32 + checksum) → secret; HKDF-SHA256 salt "soma-sync-v1": AES-GCM key "records",
      HMAC key "ids", vault "vault"(16), token "auth"(32); record id = b64url(HMAC(name)[:16]);
      blob = b64url(iv12 + AES-GCM(JSON {key,value,t,device})). Verified against vectors from
      Soma's own crypto.ts (somasync_test.go) both ways. Records kept in /data/condor/soma
      (state.json; link.json 0600); pull /v1/pull?after=seq, push dirty records /v1/push;
      newest t wins (tie: higher device); a local unsent edit isn't overwritten. Synced every
      2 min, on opening the tab, and after each edit. Edits written like Soma's store: habit
      tick (history[date], steps → stepLog; ramp habits: phone only), to-do toggle/add (newId,
      todos@order), reading +min. Views: Today (habits, reading, today/week to-dos), Calendar
      (month; day's plan blocks with times, to-dos, training, food), Reports (training 2
      weeks, nutrition 7 days, habits this week, reading). Link: type address + code in the
      tab, or soma-link.cmd on the PC (asks both, writes link.txt over ssh; picked up live),
      or (no PC: the user's usual case) from the phone: the Send to Books page has a "Link
      Soma" card (POST /soma-link, same-origin only, code never echoed) to paste both from
      Soma > Settings > Sync on the iPhone. Updating without a PC: `update` in the Terminal tab.
      Only habits/todos/dayPlans/reading/history/nutrition records are kept (somaFields;
      changing the list bumps somaFieldsVersion → re-pull from seq 0); state.json is written
      700 ms after a change, off the touch path (a full vault rewritten per tap could freeze).
      Calendar day = "Plan the day" timeline like Soma's (timeline.ts): plan blocks faint
      behind, the workout from history.timestamp − duration, slotted to-dos (overlaps in
      columns); tapping an empty half hour types a to-do there (somaAddTodoAt = addTodoAt +
      setTodoSlot: date = slot.date, scope day, cleanSlot to 15 min).
- [x] **Feel: scrolling, touch, motion** (2026-10-28, fastscroll.go, press.go, edgeback.go,
      wifiui.go): tall pages are turned once (lazily, by rows; blitPage's window is kept) into
      the framebuffer's native layout, so a scroll frame is one copy per native row (PC: 0.42 ms
      vs blitPage 2.8 ms; BenchmarkScrollFrame); sideways rows slide from a turned strip of the
      whole row. One frame loop draws the finger's latest position per vsync (moves skipped,
      never queued); fling (flingTau), rubber band past the ends + bounce, rows settle on a
      cover (hrow.snap), paged swipes glide. Frames flush with Screen.frame (no shadow compare).
      "scrolling: N a frame" in init.log every 120 frames. Motion (Animations + SmoothScroll)
      on by default, migrated once (cfg.Motion). Buttons show pressed 70 ms after touch-down
      (or at lift), dim if shaped, highlight if a row. Swipe in from the left edge = back
      (backID: s:back, w:back, wk:back, so:notes, Settings' home). Books open out of their
      cover (transition "open", CPU frame == GPU quads). Settings > Wi-Fi: scan list (wifi
      scan -m), tap to join, password on the keyboard (masked). Fields get a 5-row text
      keyboard (newTextKeyboard, follows dark/light); the Terminal keeps its own. Tests write
      settings to a temp file (settingsPath var). **Not yet verified on the tablet.**
- [x] **Playbox tab** (2026-10-28, playbox*.go, video*.go, subtitles.go): the user's iPhone app
      user445879785/playbox in Go. Stremio add-ons (Cinemeta, Torrentio, OpenSubtitles installed on
      first run; /data/condor/playbox/), Discover/search/film+series pages, sources sorted by
      seeders (Quick Play avoids 4K/HEVC), Library, downloads to /data/media/0/Movies. Torrents:
      anacrolix/torrent (pure Go, builds 386 without cgo; first `update` compiles ~70 extra
      modules, silent for a long while), streamed over a 127.0.0.1 media server (/t /r /f).
      Player: ffmpeg + ffprobe from Alpine (apk add on first play), picture and sound from two
      ffmpeg processes (one would deadlock), sound to aplay sets the clock, frames written in the
      panel's native landscape (Screen.frame flush).
- [x] **Browser tab** (2026-10-29, browser.go, browser_layout.go): Go HTML layout in Margin's
      look (no JS/CSS), DuckDuckGo html search, links, images, forms (GET/POST), history,
      favourites (/data/condor/browser.json), text size, long pages in 6500-row parts; videos and
      magnets open in Playbox's player, EPUBs saved to Books. **Not yet verified on the tablet.**
- [x] **Workstation fully usable** (2026-10-29, work_ui.go, work_edit.go, work_projects.go,
      work_planner.go, work_habits.go, work_training.go, work_tabs.go, work_reports.go): every button
      is "wk:<action>:<arg>" in wkActions; sheets (menus, steppers, segments, colours, a month to pick
      a date) over the page (wkSheets, a stack: one opened from another goes back to it); typed
      fields with a prompt (wkTypers, back to their sheet after); swipe zones (page.swipes); undo
      for deletes. Projects: list/board/timeline/archive, sort, client filter, search, every field
      editable, steps, time entries, notes, findings. Planner: week/day/month swipe, tap a time to
      add, task sheet, board, day routines (dayRoutines synced now), Plan my day. Habits page
      (habit-score.ts: weighted, 70% keeps the streak; only today changes, as on the phone).
      Training: Soma's imported lift sheet (training-seed.json, fetched from the Soma repo into
      /data/condor/soma, not kept in this repo) + logOverrides + history merged as training-log.ts
      does; movements with progression; sessions and sets editable (recomputeSession). Overview/
      Time/Money/Reports/Work log/Findings/Nutrition/Mind tabs all real; Settings > accent colour
      (settings.accent, shared with the phone). TestNoDeadButtons fails on any button with no
      handler. somaFieldsVersion 8 (dayRoutines, logOverrides, restDays).
- [x] **Claude tab in the Terminal** (2026-10-29, claude.go, claude_api.go, claude_tools.go,
      claude_github.go, termtabs.go): the Terminal has two tabs as pills under the tab bar, Shell and
      Claude, each a program on its own pty with its own vt screen (termSession; c.t/c.master/c.tu =
      the one on show; `margin term` stays on Shell). Claude = margin-init itself run as
      `margin-init claude` (/proc/self/exe, chrooted into Alpine like the shell; also
      /usr/local/bin/claude in Alpine for ssh), started the first time its tab opens. It looks like
      Claude Code (welcome box, ● tool calls with └ results, spinner, input between two rules) and
      streams the Messages API (key asked once, kept 0600 with the conversation in
      /root/.margin-claude; /model opus|sonnet|haiku, default claude-sonnet-5-5). Tools: bash, read_file,
      write_file, edit_file, publish_to_github. Fix flow: edit /root/margin-src, then `update --local`
      (update.sh: build what's there, no download) restarts Margin; update.sh leaves
      /data/condor/claude-reopen (MARGIN_FROM_CLAUDE set), Margin reopens the Claude tab, and the
      saved conversation resumes with the pending tool call answered "Margin restarted". Publishing:
      GitHub's git data API (blobs, tree, commit, ref), one commit of the files changed since
      download, found against /root/margin-src/.margin-manifest (md5 list written by update.sh, or at
      boot if missing); plain `update` refuses while there are unpublished changes (`--force`
      overrides). Tests: claude_test.go, termtabs_linux_test.go. **Not yet run on the tablet.**
- [x] **Workstation feel + Soma's training** (2026-10-29, work.go, work_drag.go, work_compose.go,
      work_library.go, scroll.go, fastscroll.go, ui/draw.go, ringset.go, exercises/): pages drawn are
      kept (wkPageCache, 5, keyed by workKey: somaUI + somaGen (counts every change to Soma's
      records) + a 5-minute clock + scroll), so going back to a page is a copy (PC: 4 ms vs 15-50 ms);
      the header haze is drawn once, card sheens are fills, corner coverage is a table per radius,
      rings skip pixels off every ring (calendar 53 → 32 ms on the PC). The tab bar and the rail
      answer on touch-down (instantTap, only in the fixed header and page.left). The rail is a fixed
      column (page.left: blitPage blits it unscrolled, scrollFrame leaves its columns alone, pageYAt
      and onScreen don't scroll it). The running timer (and the rest timer on Training) is a fixed
      band at the bottom (page.footer = wkTimerH) redrawn alone each second (startTimerTicks).
      Planner: hold a to-do (block or list row) to drag it, snapped to the quarter hour over a
      day's hours (page.drops: dropHours/dropDay), onto a day's heading = that day's list, let go
      unmoved = its sheet; week/day/month swipes follow the finger and slide in. New to-dos type
      into a composer card (day chips, time and length steppers, priority; chips don't end the
      typing; composerTap on touch-down). Habits show Soma's name→lucide icons (habitIcons, plus
      more). Training: Workout (Soma's splits to load, exercises from the library, each set's kg and
      reps ± in place, tick → rest timer with Soma's restForSet times, Finish), Library (Soma's
      BASE_EXERCISE_DB with its 56 photos embedded from public/exercises, muscle chips, search, S/A
      tiers), an exercise's page. Health: Log today (sleep ± and quality, naps, creatine, weight,
      measurements) as the phone's Body tab. Icons added to icons/lucide.png with the same Chromium
      method (lucide-static SVGs, 96 px). **Not yet verified on the tablet.**
- [x] **Playbox sound and speed fixes** (2026-10-29, video.go, video_fast.go, playbox.go, sound_test.go).
      User report: films slow even at 480p, sound mostly silent; testing outputs one by one in
      Playbox > Settings got stuck at 4,1 ("Voice"), and a film with 4,4 (VOIP) chosen played a
      moment of sound then froze. Causes: (1) the sound is the film's clock (bytes handed to aplay),
      so an output that stops taking sound froze the picture forever; the call outputs (cloverview
      Voice/VOIP/BTSCO/IFX/virtual-stream/CTP Probe, IntelALSASSP, IntelALSAIFX, Loopback) are
      clocked by the modem or a headset that isn't there and block, possibly in the driver
      (unkillable), leaving the chip stuck until a restart. (2) ffmpeg scaled 480p up to 1920x1080:
      8 MB a frame through the pipe. Fixes: soundWatch drops the sound when a write to aplay has
      blocked for 4 s (film carries on, silent, wall clock, message in Settings); call outputs hidden
      behind "Show N outputs for calls" (soundOut.call, callSoundRE) and a saved call output falls
      back to Automatic; the chime test gives up after 6 s without waiting on a stuck aplay; films
      up to half the panel (480p/576p) decode at half size, doubled on screen. Still open: whether
      plughw:4,0 (the chip's first device) makes sound at all needs the mixer controls from
      init.log ("sound card 4 controls: ...") to set the codec's speaker route.
      Found 2026-10-29 (margin-results): `aplay -D plughw:4,0` prints "Playing WAVE" then hangs (no
      period ever completes: likely the codec's clocks are off because no speaker route is powered);
      Alpine's `amixer -c 4 scontrols` fails with "Mixer sysdefault:4 load error: Not a tty" (alsa-lib
      vs kernel 3.4), so setupSound never set anything (its log lines list no controls). Next: the
      Clipboard's "Sound 1-4" checks (kernel messages, `amixer controls`, Android's own sound tools and
      parameter-framework route files, whether the PCM's hw_ptr moves).
      Results (margin-results 13:09): hw_ptr stops at 6000 (one period) and never moves: the DSP takes
      one period then stalls (no route). Card 4 controls are the cs42l73 codec + Intel LPE/SST:
      'LPE IHF mixer' (76), 'LPE headset mixer' (77), 'SPK-ASP Mux' (85), 'SPK Amp Switch' (81),
      'IHFAMP_SD_N Switch' (98), 'Speakerphone Digital Playback Switch/Volume' (15/9), 'HP Amp Switch'
      (83), 'Headphone Analog Playback Switch/Volume' (11/1), 'HL-ASP Volume' (63), 'SSP * Master Mode'.
      Alpine's alsa-lib can list but not read/write them (ELEM_READ → ENOTTY: its time64 struct vs
      kernel 3.4); Android's /system/bin/alsa_amixer, alsa_aplay, alsa_ctl exist and match the kernel.
      Android's routes: /system/etc/parameter-framework (Settings/Audio/AudioConfigurableDomains.xml,
      Structure/Audio/CirrusLogicSubsystem.xml, LPEMixerSubsystem.xml). Next: copy Android's "media to
      IHF/headset" settings and set them with alsa_amixer in setupSound.
      **Cause found (2026-10-29, Sound 5):** Android's /system/etc/asound.conf opens the chip through
      hooks that set the route first: pcm.speaker = SPK Amp on, SPKLO Amp on, HP Amp off, EAR Amp off,
      'LPE IHF mixer' 3 (Mixed), 'ESL-ASP Mux' 1, 'SPK-ASP Mux' 0, 'IHFAMP_SD_N Switch' on;
      pcm.headphone = HP Amp on, SPK/SPKLO/EAR Amp off, 'LPE headset mixer' 3 (+ IHFAMP off in
      pcm.headset). On the tablet the LPE mixers were 0 (None) and IHFAMP off → the stall. Fix:
      setupSound calls routeCloverview (video.go) before every sound, with Android's alsa_amixer run
      on Android's side; Playbox > Settings > Sound output: "Speaker" (default) and "Headphones (the
      jack)" (soundHeadphones). Jack detection not done yet.
- [x] **Playbox search fixed** (2026-11-07, playbox.go; user: no suggestions while typing, search
      slow, results not shown). Causes: pbRedraw skipped while typing (so results that came in
      under the keyboard were never drawn); pbSearch waited for every source (30 s timeout) before
      showing anything; each typing pause started another search without stopping the last. Now:
      pbRedraw redraws while typing in the search field (then the type bar + Flush); results merge
      and show as each source answers (pbRankSearch); a new search cancels the old (pb.searchStop);
      15 s timeout; finished searches kept in pb.searchMemo (40, only ones that reached the
      catalogs); Discover titles that match show at once as suggestions; search starts 400 ms after
      the last key; return doesn't restart a search already running. Written without Go at first;
      compiled (linux/386 too), vetted and the whole test suite passed on 2026-11-08.
- [x] **Playbox sound, still silent (2026-11-07 findings, margin-results 20:15-20:19):**
      the route fix works (all 8 controls read back as set) and the codec path is fully powered
      while a tone plays (DAPM: ASP Playback/ASPIN/SPK Mixer/SPK DAC/SPK Amp/SPKLO Amp/IHFAMP_SD_N
      On; headphone and mic parts Off), yet hw_ptr stops at 6000 (one period of 24000 buffer, state
      RUNNING, appl_ptr 30000) every time. **Alpine's aplay and Android's own /system/bin/alsa_aplay
      stall identically**, so it is not the player or alsa-lib. Even the 0.25 s silence probe
      (probeAplay) hangs and is killed after 8 s ("can't open ... either way"). soundWatch then
      drops the sound after 4 s ("no sound: the output stopped taking sound (stuck)") and the film
      carries on silent. Nothing is left stuck afterwards (no D-state aplay, chip "closed").
      Kernel log shows only SST driver 3.0.8 loading + "setting pp param" when a stream opens.
      The chip's side is ready, so the missing piece is the DSP/SSP clock or data side or something
      Android's parameter-framework sets (domains in AudioConfigurableDomains.xml: Multimedia.IHF
      line 51, Multimedia.Headset 141, AudioConfiguration 1165, Routing.Configure.LPE_Mixer.IHF
      2009 / .HS 2044, Ext_amp.enable 2084). debugfs mounts at /sys/kernel/debug (asoc/
      cloverview_audio, codecs, dais, platforms). Next: Clipboard "Sound 12" (those domains' text,
      DSP/DAI widgets while stalled, kernel messages). Margin can't be fixed by changing the
      player: don't try another aplay. Probe results are cached per device (aplayTested), so a
      boot that probed while stalled keeps the long-buffer args until restart.
- [x] **Playbox sound, Sound 12 result (2026-11-07 20:24, margin-results):** Android's media domains
      do NOT explain the stall. Multimedia.IHF / .Headset.Selected only set DSP post-processing (SDRC
      compressor, stereo EQ, mic EQ and gain). AudioConfiguration sets the default rate 48000 and makes
      only SSP_VOIP and SSP_BT master (not the media SSP). Routing.Configure.LPE_Mixer.IHF / .HS set
      INPUT_STREAM = MIX while HwCodecMedia is open (= our 'LPE IHF mixer' 3, already set).
      Routing.Configure.Ext_amp.enable's settings were cut off at line 2110 (not read yet; probably the
      IHFAMP_SD_N we already set). Two gaps: the widget grep over asoc platforms/ and dais/ printed
      nothing (no ": On/Off" lines there), and the dmesg tail was full of penwell_otg USB-power chatter
      and "SCU TRACE INFO" every 10 s, so SST messages from the stall weren't seen (filter dmesg for
      sst|lpe|cs42|asoc|snd). New leads: /sys/kernel/debug also has `sst`, `regmap`, `regulator`,
      `mid_pmu_states`, `pmu_sss_states`, `hsi0`, `remoteproc`. Hypotheses left: the audio engine (LPE)
      is power-gated or loses its SSP clock after the first period, or its interrupts stop. Next:
      Clipboard "Sound 13" (Ext_amp lines, asoc/sst names, power islands, regulator summary, sound
      interrupt counts at 2 s and 4 s of the stall, sound-only kernel messages). Caution: only list
      the `sst` debugfs files by name until we know what they are; reading a DSP dump while stalled
      might hang (unconfirmed).
- [x] **Playbox sound, Sound 13 result (2026-11-07 20:27, margin-results; tablet had been restarted,
      kernel up ~3 min):** the audio engine (DSP) is alive but no audio data ever moves.
      Interrupts during the stalled tone: `intel_sst_driver` (irq 30) +8 in total at stream open, then
      **none between 2 s and 4 s**; `INTEL_MID_DMAC1` (64) +1; `INTEL_MID_DMAC2` (49) and both
      `i2s ssp` (65, 66) stay 0. So the DSP answers commands but the audio DMA barely ran (the i2s ssp irqs are the host-side
      BT/modem SSPs, so their 0 means nothing; see the Sound 14 correction). hw_ptr again 6000, appl_ptr 30000, RUNNING.
      Android's Ext_amp.enable domain only sets /Audio/CIRRUS/SOUND_CARD/OUTPUT/EXT_AMP = 1 (the
      amp-enable we already do): nothing left to copy from the parameter-framework domains read so far.
      Power table (read BEFORE the tone, so idle): Audio ENGINE (Lss08) and Audio DMA (Lss09) D0i3, the
      SSP PCI device (lss:52) D0i3; their state DURING the stall is not known yet.
      `/sys/kernel/debug/regulator/regulator_summary` doesn't exist on 3.4. dmesg: SSP PCI 8086:08f1
      (ssp_fs_mode=1), machine driver `snd_soc_ctp_machine` (ctp_rhb_cs42l73), DAI maps incl.
      `cs42l73-asp <-> Headset-cpu-dai` (the media path), "configuring OSC_CLK_AUDIO now" printed at
      boot (twice) and at the first stream (16 s) but not on the 186 s run; a stream open prints only
      "snd_intel_sst: setting pp param". `/sys/kernel/debug/sst` holds: README, dram_dump, iram_dump,
      fw_clear_cache, fw_clear_context, fw_dma_reg, fw_ssp_reg, fw_dwnld_mode, fw_reset_state,
      lpe_log_enable, osc_clk0 (rw), runtime_pm (rw), shim_dump, sram_ia_lpe_mailbox,
      sram_lpe_ia_mailbox, sram_lpe_checkpoint, sram_lpe_debug, sram_lpe_scu_mailbox,
      sram_scu_lpe_mailbox (all root-only, size 0 = generated on read).
      Hypotheses left: the SSP/DMA never start (SSP clock or frame-sync config), the engine is
      power-gated mid-stream (runtime PM), or the audio clock (osc_clk0) is off. Next: Clipboard
      "Sound 14" (codec registers, README, small sst files, SRAM mailboxes and firmware notes; the SSP,
      DMA and SHIM register dumps only if Lss08 shows D0i0 during the stall; output also saved in
      /root/sound14.log in case the tablet freezes). Don't write to runtime_pm or osc_clk0 before
      reading README.
- [x] **Playbox sound, Sound 14 result (2026-11-07 20:29, margin-results): the stall is at the
      media I2S port: its transmit FIFO fills and nothing drains it.** Read while the tone was stalled.
      Audio ENGINE (Lss08) is D0i0 (awake) and sst runtime_pm is "enabled", so it is not power gating.
      Stream setup reached the DSP intact: the IA→LPE mailbox holds 0xbb80 (48000 Hz), 0x5dc0 (24000
      frames) and 0x17700 (96000 bytes); sram_lpe_checkpoint and sram_lpe_debug are all zero (no firmware
      log; lpe_log_enable gives an I/O error).
      My decodes (DesignWare DMA and PXA-style SSP layouts; likely but not verified): fw_dma_reg
      DmaCfg 0x398 = 1, ChEnReg 0x3a0 = 2 (only channel 1 enabled), RawBlock 0x6 (channels 1 and 2 each
      finished a block); channel 2 = 0xff1afd30 → 0xfffc0600 (host buffer → DSP memory); channel 1 =
      0xfffc0240 → 0xffa23010 (DSP memory → what looks like an SSP data register: SSDR is offset 0x10),
      its CFG low word 0xc0 (FIFO_EMPTY clear = data waiting, not suspended). fw_ssp_reg: SSCR0
      0x817007b8 (SSE bit set = enabled, network mode), SSCR1 0xc0301ec3 (SCLKDIR/SFRMDIR clear = SSP
      drives the clocks), SSSR 0xfedc (TX FIFO level 14 of 16, busy, RX overrun), SSPSP 0x180000,
      TSA/RSA 3 (2 slots). Reading: SSP enabled, TX FIFO nearly full, the DMA waiting to refill it,
      nothing draining it ⇒ **no bit clock / frame sync on the media I2S port**. Suspects: the audio
      oscillator (OSC_CLK0 / OSC_CLK_AUDIO) feeding the SSP and the codec's MCLK is off or gated, or the
      SHIM clock control (shim 0x00 = 04830001, 0x70 = 000700c2, 0x78 = 001f07ff, undecoded).
      osc_clk0 reads 0x20 during the stall (README: "who is using it"); dmesg at the stream's end:
      "set_clk0 request OFF for Mode 0x1000" twice, then "debugfs: SRAM emptry". codec_reg read empty.
      **Correction to Sound 13:** irq 65/66 `i2s ssp` belong to the host-side BT/modem SSP driver
      (mid_ssp), so their 0 says nothing about the DSP-owned media SSP; only the DMA/SSP registers do.
      /sys/kernel/debug/sst README: `echo enable|disable > osc_clk0` (holds the input OSC clock on),
      `echo enable|disable > runtime_pm`, `echo <addr> <value> > shim_dump` (SHIM write, 0x00-0x80 step
      8), `echo <dbg_type> <module_id> <log_level> > lpe_log_enable`, fw_clear_context/fw_clear_cache/
      fw_reset_state/fw_dwnld_mode flags, iram/dram dumps only after a recovery. Next: Clipboard
      "Sound 15": the tone three times (baseline; osc_clk0 forced on; runtime_pm off) with hw_ptr, SSSR
      and DMA state each time, both knobs put back afterwards (they also reset on restart), then all
      card-4 controls. If a run plays, setupSound should do that step before every sound.
- [x] **Playbox sound, 2026-11-08: read the real driver source; Sound 15 dropped, Sound 16 next.**
      Source: the Clovertrail 3.4 kernel in trevd/android_kernel_samsung_santos10 (raw files on
      raw.githubusercontent.com): sound/soc/mid-x86/ctp_rhb_cs42l73.c is this tablet's machine driver
      (same DAI names, "Ext Spk", IHFAMP_SD_N), sst_platform.c, sst_platform_controls_ctp.c,
      sst/intel_sst_*.c, drivers/platform/x86/intel_scu_ipcutil.c. What it settles:
      (1) **the audio clock is on**: osc_clk0 reads the clk0 user mask; 0x20 = CLK0_MSIC (the machine
      driver holds OSC_CLK_AUDIO 19.2 MHz while the card isn't in bias OFF). "set_clk0 request OFF for
      Mode 0x1000" is only CLK0_QUERY (the debugfs read itself), not a clock change. So forcing
      osc_clk0 (old Sound 15) can't help: removed from the Clipboard.
      (2) The codec is the clock follower (SND_SOC_DAIFMT_CBS_CFS in the ASP hw_params): the DSP's SSP
      makes BCLK/FS, matching the SSCR1 decode.
      (3) **Correction to the Sound 14 reading:** SSSR 0xfedc also has RNE, RFL 15 and ROR (receive
      FIFO full and overrun). A receive overrun needs frames clocked in, so the port most likely does
      clock; the TX FIFO staying near full points at the firmware not consuming/feeding past its
      first block rather than a dead clock (still a register decode, not proven).
      (4) **'LPE IHF mixer' and 'LPE headset mixer' share ONE value** (sst_drv_ctx->device_input_mixer:
      device | input). Setting either control sends it to the DSP, and on every stream allocation the
      driver re-sends only the last one set ("setting pp param" = sst_send_lpe_mixer_algo_params). So
      the route must set the wanted mixer LAST (cloverviewSpeaker sets only IHF: fine). Values:
      0 None, 1 PCM, 2 Compressed, 3 Mixed.
      (5) **New lead:** boot dmesg shows "setting pp param" twice at 16 s, before Margin plays anything
      = two DSP streams allocated by someone else, almost certainly Android's media server (the hook
      stops only zygote + bootanim; class main services like `media` keep running). With the mixer
      on Mixed, a stream that is allocated but never fed can hold the mix after the first block.
      Done: see the FIXED bullet below. Was: Clipboard "Sound 16" (who has /dev/snd open, then the tone with mixer=PCM, with media
      stopped + Mixed, with media stopped + PCM). Android props from the Alpine shell: env
      ANDROID_PROPERTY_WORKSPACE from /proc/<condor-init>/environ + `chroot /proc/1/root
      /system/bin/setprop|getprop`. If stopping media fixes it, setupSound runs
      `/system/bin/setprop ctl.stop media` once (margin-init already runs setprop directly).
- [x] **Playbox: smooth spinner, instant pause, faster picture (2026-11-08; user's photo: spinner
      jumped ~5 spokes at a time and looked still; pause/play took ~1 s; an SD film at ~5 fps;
      sound works with "Speaker (built in)" picked in Playbox > Settings).**
      Spinner: every step redrew and sent all 1200 rows. Now videoRecompose(y0, y1, parts) rebuilds
      and flushes only some rows (frame + black + the parts crossing them; blendPartRows), and
      videoLoadingFrame redraws the spinner part alone each step (ovPart.spin) and the live parts
      (ovPart.live: text) every 250 ms. 8 spokes (today's iOS), 125 ms a step, and spinNext moves
      one spoke per redraw at most (slow redraw = slower, never a jump). 32-bit trap found by the
      386 tests: UnixMilli()/125 % 8 must be done in int64 (int is 32 bits on the tablet).
      Pause: the chip queues ~0.5 s (hw buffer 24000 frames whatever -B asks) + the 16 KB pipe, and
      the clock assumed 0.3 s. Now the sound pump keeps the last 2 s in a ring (by stream offset:
      read/written), watchChip reads hw_ptr from /proc/asound/cardC/pcmDp/sub0/status every 20 ms,
      and the clock = aplayBase + hw_ptr*4 (+ wall time up to one period, chipPeriod 0.15 s, never
      past written); without the status file, written - audioLatency as before. Pausing kills the
      aplay (queue dropped at once), rewinds written to what was heard and freezes the clock
      (pauseClock); playing starts a new aplay (openAplayLocked, aplayGen: the old one's end and
      failed writes aren't taken for a failure) and resends the unheard bytes from the ring. Test:
      sound_pause_test.go (fake aplay + status file).
      Picture: each frame redrew the whole overlay (bars and round buttons: ovRound/ovCircle
      compute a square root per pixel, ~0.5 M pixels with the controls up). Now kept by
      videoOverlayKey (state, controls, the second shown, hud, cue, note, ...): 30 → 5.5 ms a frame
      on the PC with the controls up (TestVideoOverlayKept, also checks the picture is identical).
      init.log every 10 s while playing: "playbox: picture WxH [doubled] at N of R frames a second
      (D dropped), redraw X ms, overlay drawn K times" — read it to see what still limits the
      tablet (likely the 9 MB write of every frame to the panel).
      Also fixed a test race: TestHomeOldRowsRefreshedInBackground closed its fake server while
      holding drawMu (Close waits for a request that takes drawMu): it hung the suite now and then.
- [x] **Playbox: spinner every 2 s, "Input/output error" on a replay (2026-11-08, user's photos).**
      Spinner: drawing the loading text and the timeline called engine.status under drawMu, and
      status takes the torrent client's lock (t.Stats, BytesCompleted), held for seconds while peers
      connect or a torrent is dropped (Drop keeps the client lock for the whole close). Now every
      job has a poller (pollStatus, 4 a second, outside any lock) and all drawing reads its kept
      copy (engine.shownStatus): the player, the source rows and the downloads list. Found by the
      race detector on the way: status wrote one shared j.stats from two goroutines; each call has
      its own heap copy now (alignment for 386 atomics kept).
      Error: ffprobe read http://127.0.0.1:<port>/t/<hash>/0 and got "Input/output error" = the
      stream was cut mid-body. **Cause found (margin-results 20:38):** the torrent library's file
      storage memory-maps each whole file by default; init.log: "error reading ... piece=0 ...
      mapping file: cannot allocate memory" for Buddy (880 MB) and Obsession (998 MB). On the 32-bit
      tablet a long-running margin-init has no 880 MB stretch of address space left, so it worked
      only soon after a start. Fix: storage_io_linux.go: the library picks plain reads/writes when
      TORRENT_STORAGE_DEFAULT_FILE_IO=classic is set before its init, so margin-init's daemon path
      sets it and execs itself once (same pid; init.log "margin-init starting, pid N (torrent file
      reads: classic)"). Tests: TestReexecForTorrentIO, TestTorrentIOClassicInChild (child
      processes). The cache had 20 film folders (4 GB limit).
      Made robust: pbPlay always keeps req.src; videoPrepare starts the source again if its job is
      dead (engine.jobDead: stopped, failed or t.Closed()), and a failed read is tried again 3 times,
      2 s apart, restarting a dead torrent ("Trying again (n of 3)…" on the loading screen).
      Test: TestTorrentShownStatusAndReplay (kept status, close then play the same torrent at once).
      Seen while testing (not fixed, not Playbox): TestPlannerUsable fails in the evening (from
      ~21:30 local, before its 22:00 guard): "plan my day didn't give it a time" also on main alone.
- [x] **Freeze on removing an add-on FIXED (2026-11-08):** the pb:uninstall tap runs under drawMu;
      addons.remove → notify → the changed callback (playboxPage) took drawMu again = deadlock,
      Margin frozen for good (the remove itself was saved first). notify now runs the callback in
      a goroutine (addons_remove_test.go, checked to fail with the old code). Rule: never call a
      callback that takes drawMu from code that may run under drawMu.
- [x] **Soma sync from the tablet (2026-11-08, user: a habit ticked on the tablet didn't show on
      the phone).** Findings (margin-results 18:13): the tablet clock matched internet time; the
      ticks were sent (dirty 0, last sync OK 18:13 UTC), so the relay had them and the phone shows
      them once it pulls. But syncs often failed: "proxyconnect 127.0.0.1:3128 connection refused"
      at every boot (somaLoop started before runTunnel's proxy), plus timeouts/TLS/EOF on bad
      Wi-Fi, and a failure waited 2 minutes. Now somaLoop waits for the proxy (waitProxy, up to
      30 s) and retries 20 s after a failure. If the phone still lacks a tick the tablet sent,
      look at the phone app's pull (repo kite-bay-otter-topaz), not the tablet.
- [x] **Phone food / habits not matching the tablet (2026-11-08, user: food logged on the phone isn't
      on the tablet, the training session is; habits ticked on one don't show on the other).**
      Read from margin-results 18:13 (habit sync): the tablet is linked to the same vault as the phone
      (device zr8a32yw = the phone, ibslav35 = the tablet) and the tablet's own ticks are on the
      relay (unsent 0, last sync 18:13). The tablet's log shows NO pulled records from the phone
      between 2026-11-05 15:00 and 2026-11-08 17:27 (pull position stuck at 1107, then 1113), and the
      phone's Train tick + session written at 15:02 were pulled only at 17:27. So the phone sent
      little or late: its sync runs only while the app is open (src/components/SyncRunner.tsx: on
      start, every 20 s, 2 s after a change, on coming to the front), and an iPhone app freezes in
      the background. Not proven yet. Tablet side checked and found consistent: habit ticks are
      written as Soma's toggleHabit does (history[date], stepLog), the day's food as `nutrition/<date>`
      with items/planned (today's food waits in `planned` until eaten, the Waiting card shows it).
      Added `margin-init soma-check food` (somacheck_food.go; Clipboard "Soma: food and habits,
      tablet vs phone"): today's and yesterday's food and today's ticked habits on the tablet and on
      the relay, the relay's 14 newest records with the device that wrote each, and when each device
      last wrote. Read its result in margin-results before changing sync code. Whole-record
      newest-wins (a day's food is ONE record) means two devices editing the same day between syncs
      lose one side's change: if the result shows that, merge items/planned and habit history on pull.
      Not built or run on the 386 here (no Go modules reachable): the new file was type-checked
      against stubs and gofmt'd only; the tablet's `update` builds it.
- [x] **Playbox: no sources (2026-11-08):** Torrentio times out from the tablet ("context deadline
      exceeded"; curl: no answer in 20 s), Comet | ElfHosted answers 403 to every stream request,
      MediaFusion logged nothing. The user then removed Torrentio. Clipboard "Playbox: why the
      add-ons don't answer" checks DNS, proxy vs direct, Comet with Margin's User-Agent
      (webGetCtx sends "margin-books/1.0 ...") vs a browser's, MediaFusion and other public
      add-ons. Not fixed yet.
      Result (margin-results 18:21): DNS fine (Cloudflare 172.67.164.220); Torrentio's manifest
      answers 200 in 0.36 s through the proxy and directly (so not blocked); only its stream
      requests hung (>20 s). Comet | ElfHosted: 403 even with a browser User-Agent; MediaFusion |
      ElfHosted: 200 with {"streams":[]}: both need a configured (personal) URL, so as installed
      they never give sources. thepiratebay-plus.strem.fun and torrentsdb.com: no answer;
      knightcrawler/stremio-jackett on ElfHosted: redirects.
      Timing (margin-results 18:26): every Torrentio /stream request (3 films/series, browser UA,
      a second try) ends HTTP 000 at exactly 33.0 s with curl -m 60: the connection is closed
      with no answer while the manifest answers at once. margin-init's proxy has no timeout on
      CONNECT tunnels, so it isn't Margin; it's on the way (Torrentio's origin or the network)
      and can't be fixed on the tablet. Answer: add-ons set up on their own website (MediaFusion
      P2P, no debrid: mediafusion.elfhosted.com/configure) give a long personal link; the phone
      page (sendbooks.go) now has a "Playbox add-on" card: POST /playbox-addon {url} (same-origin
      only) → addons.install (stremio:// ok; same manifest id replaces the installed one), toast
      on the tablet, installed names listed on the card. Test: playbox_addon_phone_test.go.
- [x] **Playbox faster + new loading screen (2026-11-08; user: "everything super fast, opening,
      ending, closing, double tapping, swiping; loading ring like the iPhone one, info updating
      every ms, no background behind the loading text, white on black, 20% smaller, more info").**
      video_loading.go: iOS activity indicator (12 tapered spokes, lit one steps every 83 ms = once
      a second, ovSpinner/ovCapsule), plain white text on the black screen (no card), fonts at 80%
      of apple()'s (loadingFonts), more info per state: status, big % with 2 decimals, "X of Y ·
      speed · whole file in m:ss", connected/seeders/known peers, resolution/codec/fps/length and
      "From" time once probed, a running "Elapsed 0:07.42", the file name; Close (and Try Again on
      failure) as small dark capsules. The seeking spinner is the same indicator with a dark halo.
      videoTicker now redraws every 33 ms while loading/seeking (never faster than twice the last
      redraw's time, so touches get the screen), 250 ms otherwise; torrent speed sampled every
      250 ms (was 1 s). One redraw of the loading screen: 4-8 ms on the PC.
      Opening: pbPlay no longer starts the torrent under drawMu (client start + AddMagnet could
      freeze the screen for seconds on the first film): req.src, started by videoPrepare; a job
      already running for the source (warm/download) is used at once; the warm-up goroutine leaves
      a job the player took alone. Closing: engine.stop drops the torrent in the background
      (e.dropping[hash]; start() of the same hash waits for it, up to 10 s). Playbox/player page
      push/pop slide 200 ms (durPushQuick) instead of 330. Tests: video_loading_test.go
      (MARGIN_SHOTS=<dir> saves PNGs of every loading state). Not changed: row/page scrolling
      (shared fastscroll machinery, already 33 ms frames) and double tap (immediate; the seek
      restarts ffmpeg, which is the wait).
- [x] **Playbox sound FIXED (2026-11-08, Sound 16, margin-results 17:50): Android's media server
      was the stall.** `/system/bin/mediaserver` (init service `media`, still running under Margin)
      holds `/dev/snd/pcmC4D6p` open, state PREPARED, never started. With 'LPE IHF mixer' on Mixed
      (3) the DSP mixer waits on it after the first block (the hw_ptr 6000 stall). Results: mixer on
      PCM (1) with media running: tone played to the end (hw_ptr 48000 at 3 s, aplay exit 0); media
      stopped + Mixed: played; media stopped + PCM: played. dmesg: stopping media closed its stream,
      so OSC_CLK_AUDIO went off and came back on at the next stream (clk0 mode 0x20). After the test
      (media left stopped) the Playbox Settings output chime was audible; the user heard nothing
      during the three tones themselves (not explained; maybe the speaker gain, check if it recurs).
      Fix: sound_media.go stopAndroidMedia(), once per boot from setupSound before the route on the
      tablet's own chip: `/system/bin/setprop ctl.stop media`, waits up to 3 s, kills it if still
      there. Test: TestStopAndroidMedia. The mixer stays on Mixed (Android's own value). If sound
      stalls again, first check `ls -l /proc/*/fd | grep snd` for another holder.
- [x] **Clipboard in the Terminal** (2026-10-29, clipboard.go, CLIPBOARD.md): first button of the
      shortcuts bar (both tabs, yellow); a panel over the keyboard lists CLIPBOARD.md's commands,
      fetched from raw.githubusercontent.com (cache-busting query) each time it opens, cached for
      offline. Tap = typed into the tab on show, lines joined by returns, no final return. Pages of
      5. Rows under the panel aren't drawn while it's open (render skips them). Tests:
      clipboard_test.go (also checks CLIPBOARD.md parses). ```send commands run through cbrun
      (alpine.go: writes /tmp/margin-cb/N.{sh,title}, output to N.out, exit code to N.code) and
      `margin-init cbsend` uploads them to the private results repo (github_link.go, contents API).
- [x] **Habits heat map** (2026-10-29, work_habits.go): Habits Today shows a 5-week heat map
      (Mon-Sun squares lit by each day's score, today ringed, kept/average/streak, a Less-More key)
      above the lists; a checklist's steps are whole chips on their own lines under the name, then
      Done (wk:htick ticks them all).
- [x] **Every tab instant after its first visit, also after a restart** (2026-10-29, views.go,
      keyboard.go; replaces work_snaps.go): showPage asks viewKey() for a key per view (Home,
      Library, Store query/topic, Words, Soma page + sub-page + project + choices + hidden cards,
      Playbox view, Browser url, Settings pane; "" while typing, a sheet/undo open or dragging;
      reader, terminal, video have none). The keyboard keeps its drawn picture per look.
      **Reworked 2026-10-29 (user: tabs froze after a while, then Margin froze for good):** the
      first version kept a copy of every page + the native screen (320 MB) on top of the
      workstation's own 5+2 kept pictures; on the PC 15 Soma tabs took the heap to 500-800 MB
      (sys ~900 MB) — on the 2 GB, 32-bit tablet that ends in a crawl, then a crash with the last
      frame frozen (the hook doesn't restart margin-init). Now: memory keeps pages only (no screen
      copy; showing = blitPage, ~4 ms PC), 112 MB budget, pictures shared not copied (workstation
      pages are drawn into fresh pictures, page.owned; pageCanvas/tabCanvas are taken over, not
      copied; wkPageCache = 3, no recycled spares). Disk: /data/condor/views/<sha1>.mv = magic +
      gob meta + the WHOLE page packed (runs of a pixel stored once, ~11x: 11 MB → 1 MB; unpack
      ~3 ms PC), with all buttons and the scroll, 60 kept; packed under drawMu only after 1.5 s
      untouched (~4 ms PC), written in the background, skipped if the same (crc); old .view files
      deleted. Staleness by content: while a page is drawn, somasync notes which kinds of record it
      reads (soma.track/tracked, fieldGen per kind; pseudo-kinds "standby", "trainingSeed"), so a
      Soma view is redrawn only if one of those changed or the 5-minute clock moved; other tabs
      after a minute; disk views once after a restart. A sync that brings nothing the screen read
      no longer redraws it (soma.changed → viewNeedsDraw); push no longer bumps somaGen (and keeps
      Dirty if the record changed while sending). Soma views are also made ready in the background
      (merged from a parallel session; viewPrepLoop every 2 s, viewPrepTick): a kept Soma view
      whose READ records changed (viewPrepStale; not the 5-minute clock, which is drawn on opening)
      is drawn again off screen once the tablet is left alone 1.5 s, one at a time, the 10 most
      recently shown (state from the entry's somaUI copy; only when linked, as the unlinked page
      draws into the shared canvas). **Follow-up (user: fast for a few minutes, then slow again):**
      every Soma page reads todos, projects, timeEntries, findings and settings (rail badges, timer,
      accent), so one sync touching any of them made all ~15 views stale, and each background/
      refresh redraw (~0.5 s on the Atom) held drawMu while the user tapped. Now those drawings
      give way to a finger: the touch loop marks itself waiting (touchWaits) and wk.text/icon/
      cardIn call drawCheck, which stops a yielding() drawing (panic drawStopped, recovered; only
      deferred locks under those helpers); it's tried again when idle. A sync's redraw of the view
      on screen goes through viewRefreshLater (idle, yielding) too. Settings are tracked one by
      one (trackName: "settings.x"; "settings." = all). init.log: "soma: pulled N records: kinds",
      "memory: heap … views …" every 5 min (memLog), "views: made … ready in …", "views: refresh
      gave way to a touch". main sets debug.SetMemoryLimit(400 MB); a panic
      in a touch is logged (init.log "touch: panic") instead of killing Margin. Live heap after
      going through every Soma page: 139 MB (was ~540). Tests: views_test.go, views_mem_test.go,
      tabs_speed_test.go (MARGIN_SPEED=1). Redrawn the same = nothing sent to the panel (Flush
      compares rows). testConsole turns views off (views.off) and the background drawing
      (views.noPrep) unless a test turns them on. **Not yet verified on the tablet** ("Slow or frozen: what Margin wrote" on the
      Clipboard shows panics, memory and slow pages from init.log).
- [x] **Yesterday's PC hours missing on the tablet** (2026-10-29, somadata.go, work_pages.go,
      work.go, somacheck.go): cause not confirmed yet (no tablet data). Soma's PC format matches
      (timeEntries#te-…, start/end ms). Made robust: a list Soma sends as ONE record (records.ts
      splits by id only when every item has a distinct id) is read too (somaList); the Timesheet
      counts hours on projects the tablet doesn't have ("Deleted project", as the PC does); moving
      between workstation pages syncs (at most every 20 s, wkGo). `margin-init soma-check`
      (Clipboard "Time: yesterday's hours, tablet vs Soma's sync") prints the tablet's clock, sync
      position, and every entry/shift of the last 3 days on the tablet vs the relay (pulled from
      seq 0, read only): MISSING ON THE TABLET / DIFFERS / same, with the device each came from.
- [x] **Time > Entries like the PC, with standby** (2026-10-29, work_timelog.go): each day as a table
      like TimePage.tsx (start – end, hours, type tag, what was done with project · step, billable
      money). Work log shifts (worklog.ts) are listed with the time entries (type "Work log"), so
      work logged on either PC page shows. The empty time between pieces of work in a day is
      **standby**, billed at 50% of the rate of the work before it; one gap starting 11:30-14:30 and
      at most 90 min is lunch (none if a work log break exists that day); tapping a gap flips it
      (/data/condor/standby.json). Week cards: worked, billable, standby, standby value; sync status
      shown. Note: Soma's own standby.ts counts shift breaks as standby; this view doesn't (user:
      lunch isn't standby). Sync fix (somasync.go pull): a newer record from the relay is no longer
      skipped because the tablet has an unsent change to it (the pull position moved past it, so
      the tablet stayed stale for good). **Not yet verified on the tablet.**
      2026-10-29 follow-up (user: standby showed 0, cards only this week, standby missing from
      reports): a work log shift with time entries inside is now "On duty" (its empty parts are
      standby, not work); breaks logged in the work log are lunch rows. Period chips Week · Month ·
      All · Custom (two dates, saved as _from/_to in standby.json). Standby (wkStandby, cached by
      somaGen + minute) is added to wkValue (every billable value: Overview, Timesheet, Reports,
      clients), to the invoices (per client-month, "standby" in the line) and to Reports (Hours
      label + the saved timesheet text).
      2026-10-29, second follow-up (user's photo: rows showed standby, the cards 0 = it was last week):
      Time's title, + Entry and tabs are a fixed header (page.header = k.Y(300); fixed band answers
      on touch-down). Tapping a gap opens a sheet (wkSheets "gap"): Standby / Lunch / Free time (not
      billed) / "It was work: make it an entry" (wkAddEntry on the project before it, then the entry
      sheet opens). Entry sheet: tap Started/Ended to type an exact time (wkTypers "etime").
      wkLogAll caches the rows by somaGen + minute (page, totals and sheets share it); 7 days a page.
- [x] **Soma tab instant: sheets, edits, deletes, every page** (2026-10-29; user: Time > Entries slow,
      an entry took ~5 s to open, edits/deletes ~5 s more, same in every tab). Measured on the PC with
      a year of records (bigVault: ~1,600 entries; MARGIN_SPEED=1 TestTimeEntriesSpeed), before → after:
      Entries drawn 93 → ~22 ms (~45 with the fresh picture per drawing of the memory fix), entry
      opened 130 → ~5 ms, a change in its sheet 170-230 → ~8 ms, closing after it ~6 ms, Projects
      143 → ~26 ms (the Atom is 10-15x slower). Causes and fixes: (1) every draw decoded every
      record again: somaList is kept per somaGen and each record stays decoded by its value pointer
      (somaDecode), so after an edit only that record is decoded; the items are shared: never change
      one, change a copy (somaObj, somaPatch); somaRead = the same for one record, read only.
      (2) textFace made a new face (empty glyph cache) on every call, so every wkFont label was drawn
      from the outlines: faces are kept per font + size (≤ 512); CachedFace locks every call (shared
      across goroutines) and keeps advances and kerning. (3) a sheet redrew the whole page under it:
      workBase keeps the page per view (key = view + content: somaGen, the 5-minute clock, the sync
      status on Time/Settings; no scroll, no sheet, no undo), and a sheet is laid over a flat, dimmed
      copy of the screen (wkFlat, the dimmed copy kept in wkDimmed); sheets are modal (nothing under
      one scrolls or swipes, pageTouch/sheetOpen). After a change made in a sheet the page under it
      is the one from before, drawn fresh once the tablet is left alone 300 ms (wkRefreshLater,
      c.wkFresh), so closing is a copy. The undo pill is laid on a copy of the page (wkOverlay).
      (4) the sync held soma.mu while it encrypted, decrypted and turned the vault
      into JSON (state.json), freezing every page that read a record: all of that is outside the lock
      now. An edit made while a sync is running makes it go round once more (s.again,
      TestSomaEditDuringPushGoesOut). The caches note what they read (soma.note in somaList and
      values) so the views kept still know which kinds of record their pages read. Also: pageY no
      longer adds the scroll on a page that doesn't scroll; donuts and rings skip pixels off the ring before any square root or angle; card rims are
      painted as edges, not a second fill (ui.RoundRectRim). Tests: work_sheet_test.go
      (TestSheetsOverKeptPage). **Not yet verified on the tablet.**
- [x] **Plans: projects for deadline-driven personal work** (2026-10-29, work_plans.go, workdata.go;
      user: a Campus France application next to client projects). Tablet only (the user: "change
      only the Soma in the tablet"); Soma's TS is untouched. All new fields optional, on Soma's own
      records: Project.kind "plan" (absent = client, unchanged), ProjectStep.due ("YYYY-MM-DD"),
      .milestone (a fixed-date event, not work), .phase (grouped in order of first appearance),
      .waitingOn (shown "Waiting", never my overdue). The Go side edits records in place, so every
      field (and any unknown one) survives (TestPlanFieldsSurviveEdits); Soma's sync applies records
      raw and its step edits spread `...s`, so the phone/PC keep them too — only a Soma backup
      restore (cleanProject) drops them. Logic: wkStep.overdue = undone, not milestone, not waiting,
      past due; p.effDue = earliest of p.Due and undone non-waiting step dates (daysLeft, sorting,
      Due shown); p.overdue = own date past or an overdue step (statusOf, Overdue counts, reports,
      timeline); wkPace mirrors projects.ts pace() with "behind" while any step is overdue. UI: card
      = next dated item + next milestone countdown ("TCF exam in 11 days"), overdue/waiting counts
      instead of hours; plan page = planHero (status, Plan, pace, Next/Overdue/Waiting/Deadline,
      Paste plan) + planSteps by phase (or week): overdue red, waiting amber hourglass, milestone
      flag; step sheet: Date, Milestone, Phase, Waiting on; project sheet: Kind Client work/Plan (a
      plan hides client and rate); Projects: New plan. Planner day lists and month cells, and the
      Calendar's day, show undone dated steps in the project's colour (derived, not copied into
      to-dos; the box ticks the step); Overview: "Due this week" from plans. Paste plan: one step a
      line, `date | phase | step | flags` (milestone, waiting:<who>), " // " splits lines in the
      one-line field. `margin-init soma-plan "Name" YYYY-MM-DD < plan` (Clipboard "Soma: add the
      Campus France plan") queues it in /data/condor/soma/plan-inbox; Margin takes it in at its
      next sync (wkImportPlans). Tests: work_plans_test.go. **Not yet verified on the tablet.**
- [x] **Daily practice for projects + Work/Plans switch** (2026-10-29, work_practice.go; user: "French
      test 30 min a day until the exam"). project.practices (tablet only; Soma ignores and keeps
      it): label, start (min), mins, until (a milestone step id, or "due"), from, done{date},
      entries{date: time entry}. Runs from its first day to the day before the milestone (moves
      with it). Shown as timed blocks on the planner (pseudo to-dos "practice:<p>:<pr>:<date>";
      todoTapID/todoTickID map their buttons; never on the board, never dragged), on the
      Calendar's day ("Plans and practice"), under Habits as "Temporary habits" (then "Finished"),
      and as a card on the project (client projects only when they have one). Ticking a day logs
      its minutes as internal (not billed) time; unticking removes it. Sheet: done today, name,
      time and minutes steppers, until (milestones / deadline), stop. Projects: a Work / Plans
      switch (two icons + a switch, workSel "projectswk:pk"). Test: work_practice_test.go.
      What the user picked next, in order: docs/SOMA-BACKLOG.md. **Not yet verified on the tablet.**
- [x] **Steps: comes after, checklist; milestone countdowns** (2026-10-29, work_plans.go; from
      docs/SOMA-BACKLOG.md): step.after (a step id; blocked = greyed "After: <step>", never
      overdue, until that one is done), step.items [{id,text,done}] (sheet rows; all ticked ticks
      the step, one unticked unticks it; "n/m" on the rows). From 7 days before an undone milestone
      its countdown shows on the planner's month cells and the Calendar's future cells
      (wkMilestoneSoon). Test: work_steps_test.go.
- [x] **Weekly hours goal + overnight timer** (2026-10-29, work_weekgoal.go): project.weekGoalH
      (tablet only; project sheet stepper "Hours a week"): a "This week n of g h" card on the
      project and "Weekly goals" on the Overview. A timer still running from an earlier day is
      stopped at 23:59 of its day (wkOvernightCheck, each second) and the "ran past midnight" sheet
      asks the real end (etime typer). Test: work_weekgoal_test.go.
- [x] **Evening check-in** (2026-10-29, work_evening.go; rail Personal > Evening): for the 20 min
      before bed, like Soma iOS's checkin.ts. Body (sleep ±0.5, weight ±0.1, creatine +5 g /
      clear, reusing bsleep/fweight/bcrea), Supplements (the list in /data/condor/supplements.json,
      add/edit; taken today = nutrition/<date>.supplementsTaken, a list the phone keeps), Food today
      (cal/protein/carbs/fat vs goals, planned-not-eaten count), Still open (habits not ticked, today's
      practice), Journal (What went well / What to drop / Tomorrow's one thing → note
      "Journal/<date>.md", so on the phone; the one thing also becomes a high-priority to-do
      tomorrow). Test: work_evening_test.go.
- [x] **Home's covers at power-on** (2026-11-01, homekeep.go, covers.go): Home's store rows
      (Popular + the 13 topic rows) are kept in /data/condor/home-lists.json (by topic|lang, with
      offers and summaries) and put back at start (homeRestore, before the first drawing), so
      with no Wi-Fi yet they show last time's books and covers instead of "Loading…"; a row is
      fetched again when older than a day (homeListsFresh), keeping its books on show until the
      new list comes (and if it doesn't). At start the covers Home shows first (8 per row,
      Continue's 3, Want to Read's 8) are read from the tablet into memory in the background
      (covers.warm → keepCold: never pushes out a drawn cover). Covers that failed for want of
      internet retry by themselves (1 min, doubling to 15 min, 10 tries) and appear when they
      come; a 4xx (not 408/429) or a non-picture is "gone": noted as covers/<hash>.none for 30
      days. init.log: "home: N of M covers on screen read ahead". Also fixed: CLIPBOARD.md's header
      had a command inserted into its sentence ("`## Soma: add the Campus France plan"), which
      hid that command from the tablet; TestClipboard now checks every fence has a title the
      tablet sees. TestDragTodo failed on Sundays (its to-do is "tomorrow" = next week).
      **Not yet verified on the tablet.**
- [x] **Outside & aches, how each exercise went, weekly coverage; faster Training** (2026-11-08,
      work_body.go, work_evening.go, work_training.go; mirrors Soma's training-feedback.ts and
      smart-training.ts). Evening: "Outside & aches" (Today/Yesterday) logs activities on the
      day's nutrition record as `activities: [{id, hours, effort}]` (the phone's ids: climbing,
      hiking, running, football, swimming, cycling, combat; tap adds 2 h normal, ± 0.5 h,
      Easy/Normal/Hard, x) and `aches: [{where, level}]` (8 joints; each tap niggle → sore →
      hurts → none); "Training today" lists today's exercises with how each went. "How it went"
      sheet (hwrap: from Evening, a session's card, and the exercise's ⋯ sheet) writes the
      exercise's `wrap: {feel 1-3, held[], painAt[], note, at}` and `straps`, shown as the phone's
      one line ("Off · Joint pain (Shoulder) · straps") plus the note on the session card.
      Training > Overview: "This week's coverage" (Monday on): hard sets (done, not warm-up or
      feeder) per group vs its floor (chest 8, shoulders 8, triceps 6, biceps 6, back 10, quads
      8, hamstrings 6, calves 4, abs 4), core variants missed (e.g. triceps long head after
      pushdowns only), groups at nothing, last week's misses. No somaFields change (history and
      nutrition already synced). Speed (work_somaspeed_test.go, MARGIN_SPEED=1, a year of data):
      trainingLog cached by somaGen + seed, exerciseKey memoised, bodyweight lookup sorted once
      (was time.Parse over every weigh-in per set): Training tabs 25-44 ms → 9-24 ms on the PC,
      library 89 → ~65 ms (the rest is the 42 MB canvas and the rotation blit). Tests:
      work_body_test.go. **Not yet verified on the tablet.**
- [x] **Typing, dragging, scrolling feel** (2026-11-08, termscroll.go, typebar.go, work_drag.go,
      lift.go, gpuscroll.go; user: Soma planner typing/deleting slow and glitchy, a dragged task
      doesn't follow the finger, the sidebar moves when scrolling, the terminal's scrollback
      glitchy and slow, long press should animate). (1) Terminal scrollback follows the finger
      pixel by pixel from kept turned lines (vt.Lines numbers each line; screen lines redrawn
      after any output), one frame per vsync, fling + rest on a line; PC: 0.31 ms a frame vs
      3.9 ms drawing glyphs (BenchmarkTermScroll*), and moves are no longer queued.
      (2) A key in any page field draws only the text's strip of the bar/composer from a kept
      picture (typeBarCache); the page behind is drawn after a pause only in a way a key stops
      (yielding; key repeats call touchWaits), never for the new to-do composer.
      (3) Dragged to-dos: moves only record the finger, a loop draws the latest per vsync, old
      and new spot sent in one piece. (4) Long press lifts the item (grows 6% + shadow, 150 ms)
      before its menu/sheet/drag (liftAt). (5) GPU scrolling's page quad started at x 0, so the
      rail moved with the page (the user has the GPU on): it starts at page.left now.
      Skill with all the working rules: .claude/skills/margin/SKILL.md. **Not yet verified on the
      tablet.**
- [x] **Planner week: endless days, hours round the clock** (2026-11-08, work_calweek.go; user's
      photo: only 08:00-20:00 and week-by-week swipes; "swipe to infinity, a little = 1 day, more =
      2 days; scroll past midnight to 1 a.m., a roulette; 160 fps"). The week view is a calView
      (page.cal: Grid/Head/Lbl page rects, From = leftmost day, Top = pixel row of the day at the
      grid's top; kept with views on disk). Each day is drawn once as its whole 24 h column (72 px
      an hour, 1728 rows) and heading, turned to native layout and kept (35 days, ~0.9 MB each;
      ±14 days prefetched when idle); a frame = one or two copies per native row (0.25 ms on the
      PC), one loop per vsync. Sideways: follows the finger, eases to a whole day (a swipe of more
      than 24 px = at least one day; a flick carries further); up/down: flings, wraps at midnight
      (stronger line at 00:00; the month's name under the 1st). At rest calSettle repaints the
      page picture from the same strips (identical to the frame, test), rebuilds the buttons and
      drop zones round the clock (calButtons; drag-and-drop works anywhere in 24 h), saves
      somaUI.weekFrom/weekTop, and redraws the page later in a way a touch stops (title dates).
      Prev/next/Today reset weekFrom to that week's Monday. Day and Month views keep their swipes.
      160 fps isn't possible: the panel refreshes ~60 times a second. **Not yet verified on the
      tablet.**
- [x] **Planner: duplicate, copy/paste, pick several** (2026-11-08, work_dup.go; user: "copy paste or
      duplicate, multiple selection; it asks what day and how many days: 6 = the next 6 days").
      A to-do's sheet: Duplicate… (sheet "dup:": Starting day (date sheet), How many days 1-60,
      Every day / Weekdays, the span shown; copies keep the time; default = the next day after the
      to-do's), Copy, Select more. Header list-checks button = pick mode (week and day tabs): taps
      on to-dos toggle them (ringed in the accent on the calendar, tinted in lists), header becomes
      Duplicate · Copy · Delete · Done. Copied to-dos (su.planClip) paste on a tap of a time: the
      first there, the others keep their times relative to it; they stay ready for more pastes
      until Cancel. Every duplicate/paste/delete offers Undo. planTapHook in workTap takes those
      taps first. Test: work_dup_test.go. **Not yet verified on the tablet.**
- [x] **Playbox and feel fixes (2026-12-03, user's photo + 10 answers).** Photo: "Input/output error"
      on every film = the old memory-map bug (04538f0): the tablet hadn't run `update` since Nov 8;
      after `update` films played, but at ~3 fps, and the sound often said "stopped taking sound
      (stuck)" until another output was picked ("cloverview" plays clear). The user tapped a call
      output by mistake and the tablet froze (restart: hold power 10-15 s).
      (1) Call outputs are no longer listed at all, nor accepted (isCallOutput).
      (2) A stuck sound sets itself up again (sound_recover.go): stuck aplay killed, whatever else
      holds the chip (a returned mediaserver, an old aplay) stopped, the route set again, a new aplay
      gets the sound from where it was heard; 2 tries per film, then silent as before. **Bug found by
      the test:** setPipeSize used f.Fd(), which turns the pipe to blocking mode, so closing it never
      ended a write blocked on a stuck aplay (the sound pump stayed stuck for good): now
      SyscallConn().Control. (3) Spinner turns smoothly (60 kept positions a turn, one turn every
      0.8 s, spinSprite), one frame per vsync; the "Elapsed" clock is its own part redrawn every
      frame (videoClockPart); a frame ~0.4 ms on the PC. Download numbers still refresh 4x/s (the
      torrent poller). (4) Sideways rows on screen are painted whole while idle (rowprefetch.go,
      rowWhole, 40 MB), so the first slide only turns/uploads (it used to paint every cover first:
      the stall then jump the user saw); a repainted row's strips are dropped (rowRepainted).
      (5) Episode thumbnails are copied into their slot when they arrive (page.slots, paintArrived)
      instead of redrawing the whole series page; covers load 5 at a time (was 3).
      (6) Logs for what's still unknown: "playbox: picture ... (decoded N, ...) ... ffmpeg busy N%,
      download ..." every 10 s (CPU-bound vs download-bound), "touch: pressed look shown N after
      the touch", "touch: tap on X took N". Clipboard "Playbox: slow picture, sound, slow taps".
      Not fixed yet: slow button presses (wait for that log).
      **Same day, second round (user: "I just want the spokes to light up, not spin"; film still ~5
      fps, "a player issue"):** the spinner's spokes stand still again and the light runs round them
      smoothly (each spoke's brightness from the light's continuous position; 60 kept positions).
      Player: films play at half size, doubled on the screen, by default (videoPlayer.light =
      !Sharp; Playbox > Settings > "Sharp picture (slower)", pbSettings.Sharp; the old lightPicture
      field is no longer read); still behind at half size → half the frame rate (v.halfRate, toast
      "Fewer frames, to keep up"); ffmpeg's picture pipe is 1 MB (was 64 KB: 128 reads a frame);
      videoRecomposeRows writes film rows straight into the screen and copies a doubled row from
      the one above (TestVideoFrameStraightIntoRows checks it against the flipped path). The GPU
      could stretch the picture instead (no 9 MB write a frame): not done, needs the tablet.
      TestWeekCalendarEndless fails on main too (date-dependent, wk:plannav:0 missing).
      **Not yet verified on the tablet.**
- [x] **Playbox: spinner off the lock, peers that send nothing** (2026-12-03, user: "the spinner
      is lagging"; "5 seeders showing but nothing downloads after 30 s"). Spinner: a step cost 0.2 ms
      on the PC but the loading words were redrawn 4x a second under drawMu (3.4 ms PC, ~50 ms on the
      Atom), freezing the light. Now the card is drawn off the lock only when its words change
      (loadCard/renderLoadingCard, videoLoadingText) and swapped in redrawing only the rows that
      differ (swapLoadingCard); the clock reuses its picture and the spinner's ink spans are kept
      (no per-frame garbage); seeking over a picture refreshes its controls once a second.
      init.log every 5 s while loading: "playbox: spinner N frames a second, slowest frame, longest
      gap, card redrawn K times". Torrents: connected seeders must "unchoke" us before we may ask for
      anything; a busy seeder can keep a new peer waiting (and the tablet can't be reached from
      outside). peerTrack (playbox_peers.go) follows choke/unchoke and useful data through the
      client's callbacks (Client.WriteStatus races inside the library: only used for the one-off
      dump); the loading screen says "N sending" and "Connected, but no peer has let us download
      yet"; after 30 s with nothing, the library's report goes to playbox/torrent-status.txt and a
      line to init.log; after stallAfter (40 s) with nothing the next source is tried by itself
      (probeOrNextSource/probeWatched; toast "Nothing came from that source: trying …"). Clipboard
      "Playbox: spinner pace and peers that send nothing". **Not yet verified on the tablet.**
- [x] **YouTube + Podcasts in Playbox, Dynamic Island** (2026-12-03, youtube_data.go, youtube.go,
      podcast_data.go, podcasts.go, listen.go; docs/MARGIN-BACKLOG.md batch 4). Playbox pills: Films ·
      YouTube · Podcasts · Library · Add-ons · Settings; the search pill searches the tab on show.
      YouTube through yt-dlp in Alpine (`python3 /usr/local/bin/yt-dlp`, fetched from GitHub
      releases, again when 7 days old or on a "retired" error; `--js-runtimes quickjs`, proxy
      127.0.0.1:3128; first use installs python3 + quickjs with apk). No sign-in: channels followed
      locally (/data/condor/playbox/youtube.json: channels, topics, per-channel speed, history,
      files); Home rows From my channels, Continue watching, Trending, one per typed topic; Shorts
      (<=60 s) hidden. Format: H.264 <=480p + m4a, 360p fallback when frames drop; googlevideo
      fetched by the relay in 10 MB ranges (/r ua= chunk=1). SponsorBlock by hash prefix
      (sponsor, selfpromo, interaction, intro; skipped once in a segment's first 2 s). Captions:
      own + automatic (rolling VTT cues de-duplicated). Downloads to Movies/YouTube (via Alpine's
      /var/tmp/margin-yt). Podcasts: Apple's search (iTunes API), RSS + chapters (podcast:chapters,
      Podlove), follow, new episodes listed (refresh 30 min), per-show speed and skip intro,
      downloads to Podcasts/ deleted once played, video podcasts play as video
      (/data/condor/playbox/podcasts.json). Listening (audio only, keeps going screen off, volume
      keys = volume then): speed 0.5-3x (atempo chain), skip silences (time kept right: srcClock),
      -15/+30 s, sleep timer, chapters, Up Next (queue.json). Dynamic Island: while something plays
      the Playbox tab button becomes cover + title + play/pause (isl:play toggles, elsewhere opens
      Now Playing); only the tab band is redrawn. Background saves go through laterWrite (one
      writer per file, newest wins). Tests: youtube_test.go (yt-dlp faked by runYtdlpHook).
      **Not yet run on the tablet** (no YouTube/iTunes/SponsorBlock access from the build session).
      Known: TestWeekCalendarEndless fails on main too on some dates (not this batch).
- [ ] **Films the Android way: first test (2026-12-03; user: "under Android I watched 1080p 60 fps;
      use the same way Android does").** Android decoded on the Z2580's video hardware (OMX in
      mediaserver) and posted frames to a SurfaceFlinger layer the display hardware scales; Margin
      decodes on the processor (ffmpeg) and copies ~9 MB a frame. Alpine has no driver for this
      PowerVR video block (VA-API intel drivers, mesa, mpv, VLC don't apply). New helper
      os/margin-gl/marginplay.cpp (built by build.sh like marginsf, freestanding, mangled names via
      dlsym; embedded as marginplay.bin): its own layer at z 0x40000002 over Margin's, sized to the
      film's shape; android::MediaPlayer from libmedia (constructor, incStrong on its RefBase
      found by scanning for the weakref_impl whose mBase points back, since RefBase is a virtual
      base), setDataSource(fd) (an http address would hang: mediaserver checks INTERNET permission
      through system_server's "permission" service, which isn't running: checkPermission waits
      forever), setVideoSurfaceTexture, prepare (needs the binder thread pool), start; prints
      position every 0.5 s. `margin-init hwplay <file> [secs]` (hwplay_linux.go): needs
      SurfaceFlinger already running (GPU drawing on), starts mediaserver (setprop ctl.start
      media) and stops it after, Android env borrowed from condor-init's /proc environ, chroot
      /proc/1/root, helper killed secs+40 s later whatever happens. Clipboard "Video chip: play a
      1080p test film the Android way" (+ logcat).
      **First run (2026-12-03, bridge order 0002):** from Alpine it failed with "open
      //data/condor/marginplay": /system is bind-mounted into Alpine, so the "/system/bin/linker
      exists = Android's side" test was wrong (fixed: hwplayRoot also needs no /etc/alpine-release
      and /data/condor). Run on Android's side (2324 shell): SurfaceFlinger up, helper written,
      "layer up", then SIGSEGV at 0x3f800008 in refBaseOf, every time: the scan for MediaPlayer's
      RefBase took the float 1.0f (0x3f800000, a default volume) for a weakref_impl pointer.
      Fixed: candidates are copied through a pipe first (EFAULT = not mapped). Rerun (order 0004,
      after update; hwplay ran straight from Alpine): no crash, but "couldn't find the player's
      reference count" (scan of 1024 bytes, counts required). Now the whole 4 KB is scanned,
      matched on the back pointer alone (counts printed), and a miss prints every word pointing
      at readable memory. **Order 0005 (2026-12-03, after update): it PLAYED: the user watched
      the 1080p test film on the tablet and called it "soooo smooth"** (details in margin-results
      bridge/outbox/0005-update-then-video-test.md, branch claude/great-goodall-hxxwyk): RefBase at
      +116 with strong 0x10000000 but weak 1 (the old check wanted weak 0: that was the miss),
      prepared in 139 ms, 1920x1080 H.264 High@L4.2 decoded by OMX.Intel.VideoDecoder.AVC (tiled,
      1920x1088 cropped), layer 1920x1080 at 0,60 in the panel's native landscape, 10 s played to
      the end, no tombstone. Sound went through mediaserver/AudioFlinger, not Margin's aplay. The user
      wants Playbox to play films this way; another session works on Playbox. If it plays,
      next: the torrent stream (fd of the cache file, or a fake "permission" service so http
      works), controls over the layer, and Playbox using it.
- [ ] **Playbox plays films on the video chip** (2026-12-04, hwvideo.go, marginplay.cpp, user: "build
      it into Playbox"). marginplay is now long-lived: `marginplay <file | HTTP://addr>`, stdin
      commands start/pause/seek ms/vol 0-1000/show/hide/rect x y w h flip/ui x y w h + RGBA bytes/
      uicrop x y w h/quit, stdout ready/prepared w h dur ms/pos ms playing/error/"# " notes. Two
      layers over Margin's (0x40000001): the film 0x40000002 (rect = the film's shape fitted to the
      panel, setMatrix(-1,0,0,-1) for Playbox's Flip) and Margin's controls 0x40000003 (RGBA
      premultiplied, CPU-drawn with ANativeWindow perform LOCK 11 / UNLOCK_AND_POST 12, a full mirror
      in the helper; Margin sends only rows that changed, cropped to the ink, hidden when nothing
      shows). Margin's own screen is black under the film; the overlay parts (controls, timeline,
      subtitles, spinner) are laid into the layer by hwRows instead of the screen. It also sets
      the music stream's volume (AudioSystem initStreamVolume + setStreamVolumeIndex 15: without
      Android's AudioService the index stays 0 = silent). **Root does NOT pass Android 4.2's permission
      checks**: AudioPolicyService asks system_server's "permission" service for MODIFY_AUDIO_SETTINGS
      even for uid 0, and without system_server ServiceManager logs "Waiting to check permission" and
      waits forever (order 0002: prepare hung 30 s, music stream -Inf). So marginplay registers its own
      "permission" service with servicemanager (a BBinder whose vtable copy has onTransact patched,
      found by its dlsym address; CHECK_PERMISSION = 1 answers exception 0 + 1; ADD_SERVICE = 3 to
      handle 0, uid 0 may replace a name) and sets the volume on a thread of its own.
      Torrents/streams: Margin's media server address with the scheme in capitals ("HTTP://"):
      mediaserver's INTERNET permission check (which would wait forever for system_server's
      "permission" service) only matches lowercase, stagefright reads it in any case. Local and
      saved files go by fd. Used when: Playbox > Settings > Play films on the video chip (on;
      pbSettings.NoHardware), Draw With the GPU on, video in media_codecs.xml with a non-OMX.google
      decoder (h264 on this tablet), yuv420p, <= 1920x1088, container mp4/mov (aac mp3 amr),
      matroska (aac vorbis), webm (vorbis), mpegts (aac mp3), one stream for picture + sound (not
      YouTube's split ones), speed 1. Else, or on any failure (prepare error, 30 s file / 90 s stream
      timeout, the helper ending, the chip stopping mid-film), ffmpeg from where it was (hwFallback);
      3 failures = off until a restart. Waiting for data while playing (position still 2.5 s) shows
      the spinner. mediaserver is started per film (hwMediaAcquire) and stopped when the last one
      closes (hwMediaDone + hwMediaIdle; setupSound also stops an idle one). Tests: hwvideo_test.go
      (a fake helper: the controls layer equals the overlay over black). `margin-init hwplay
      <file> [secs]` now tests the long-lived helper: A by fd (test band, pause, seek, volume, sound
      chip hw_ptr), B the same file over "HTTP://127.0.0.1". **Not yet verified on the tablet**
      (bridge orders on branch claude/sharp-ride-03eaov). Order 0001 (2026-12-04): Android 4.2's
      libgui has SurfaceControl::setPosition(int, int) only (Eii, not Eff). Its decoders
      (media_codecs.xml): hardware for video/avc, mp4v-es, 3gpp, vp8, x-ms-wmv; non-google audio for
      mp4a-latm, mpeg, vorbis, 3gpp, amr-wb, alac, wma. Order 0002: the permission hang above.
      Bridge tips: margin-init isn't on Alpine's PATH (use /proc/1/root/data/condor/condor-init);
      Android's shell (nc 127.0.0.1 2324) has no `head` (write to /data/condor, read from Alpine).
      **Orders 0003-0004 (2026-12-04, verified on the tablet):** with the permission service the
      helper prepares in 0.2-0.3 s by fd and 1.4-1.6 s over "HTTP://127.0.0.1" (the capital scheme
      works: one GET, no Range); mp4 and mkv, 1080p and 720p, all on OMX.Intel.VideoDecoder.AVC;
      pause holds; seekTo lands on the keyframe before the target (2 s → 1.05-1.23 s, so Playbox
      accepts up to 12 s early); end of film reported; mediaserver stopped after, no snd fds left,
      no tombstone. **Sound heard by the user** (440 Hz AAC test film /root/bbb-sound.mp4; bbb1080.mp4
      itself has NO sound track): music stream index 0 → 15, AudioFlinger stream 3 at 0 dB, card4
      pcm0p RUNNING with hw_ptr moving in real time; Android's own RouteManager (in mediaserver)
      sets the speaker route when the stream starts ('LPE IHF mixer' Mixed, SPK/SPKLO Amp on,
      IHFAMP_SD_N on), so Margin needn't. The first play after an update lagged once halfway
      (the order was running dumpsys/alsa_amixer then). **Controls layer:** API_CONNECT(CPU),
      SET_USAGE, SET_BUFFERS_FORMAT, SET_BUFFERS_DIMENSIONS all answer 0 but perform(LOCK)
      answers -22 with nothing in the 800-line logcat (the hwcomposer's "isSpriteLayer" lines
      flood it); the user saw no test band. So marginplay now falls back to the GPU for that
      layer (disconnect CPU, EGL window + one 1920x1200 RGBA texture, rows uploaded as they
      change, a full quad swapped: glUI/glUIDraw); "# controls drawn on the GPU" when it works.
- [x] **Playbox: Optimal, sound converted for the chip, Downloads tab, YouTube quality (2026-12-05).**
      Optimal sort (default, Quick Play): not heavy (4K/HEVC/AV1/10-bit) first, then seeders tier
      (15+), then 1080p if the chip is ready else 720p. hwremux.go: H.264 with sound Android can't
      take (DDP/AC3/DTS, YouTube's separate sound) plays on the chip with ffmpeg copying the
      picture and making AAC, MPEG-TS over a local HTTP:// address; a seek starts a new helper.
      Order 0006 findings: Family Guy was AVI (processor); the controls layer in marginplay fails
      both ways (gralloc "invalid gralloc handle", lock -22; EGL crashed in eglInitialize →
      WSEGL_InitialiseDisplay, tombstone_07). So marginplay no longer tries; marginsf (whose EGL
      works) has a second layer for them, RGBA at 0x40000003 with its own context (commands
      11 rect+pixels / 12 show cropped / 13 off; hwControls in hwvideo.go, queued in order by the
      player's writeLoop). Downloads tab (downloads_tab.go): every torrent/film/YouTube/podcast
      download with %, bytes, speed, time left, stop; Internet speed from /proc/net/dev; rows
      redrawn in place every 20 ms (only changed rows). YouTube: yt-dlp's cache is on now
      (--cache-dir /var/cache/margin-yt-dlp; --no-cache-dir made it fetch and solve YouTube's
      player each time: ~36 s "Asking YouTube" on the user's photo), one fetch per video shared by
      the page and Play (ytInfoBusy); the player's quality pill lists the video's heights
      (ytHeights) and replays from where it is (ytSwitchQuality, no new yt-dlp run).
      **None of it verified on the tablet yet.**
- [x] **Claude tab signed in with the user's Claude account (2026-12-03)**: Terminal > Claude,
      `/login` runs the real Claude Code 2.1.112 (claude_code.go; the last plain-JS version, the
      newer ones are 64-bit only) on Alpine's Node.js: it installed and ran on the tablet. The
      sign-in link on the phone page was right (checked against the same version's output at 73
      columns), yet the site said "invalid id" for the user; the link copied from a photo worked.
      **Reading links/codes off a photo: in DejaVu Sans Mono a zero has a dot inside, a capital O
      doesn't** (misreading O as 0 in code_challenge gave error 400 when the code was sent).
      A code can be handed over through CLIPBOARD.md (remove it once used). **Opus 5.5 is
      refused for this version**: the API answers 400 "claude_code_version_too_old: Claude Code
      2.1.112 does not support this model; version 2.1.280 or newer is required", and versions
      past 2.1.112 are 64-bit native programs only. So with the account the tab is limited to the
      models 2.1.112 knows (Sonnet 4.6 default, Opus 4.7 via /model opus, not checked). Don't fake the version
      (that would get around Anthropic's check). Opus 5.5 on the tablet = API key mode
      (Margin's own client, claude.go).
- [x] **Claude bridge** (2026-12-03, bridge_linux.go; user: "you give orders to Opus 4.7 on the
      tablet, it executes"). `margin-bridge` (Shell tab, Clipboard "Claude bridge: ...") polls the
      private results repo every 8 s: each new `bridge/inbox/<name>.md` (sorted by name; taken as
      done BEFORE it runs, so never twice) goes to `claude -p --output-format stream-json` (the
      account sign-in, --model opus by default, acceptEdits + allowed tools, cwd /root/margin-src,
      one conversation kept across orders: --session-id then --resume; first lines `/new`,
      `/model <name>`, or `/stop` alone ends the bridge), shown live on the tablet, and the answer
      (status, turns, final text, every tool call with its result) is written to
      `bridge/outbox/<same name>.md` on the branch the order came from (kept in
      /root/.margin-bridge until sent). Orders are read from the default branch and every
      `claude/` branch (only branches that moved are listed again). **How to direct it from a
      cloud session** (which can't write through GitHub's API, only `git push` its own branch):
      clone margin-results, commit `bridge/inbox/NNNN-slug.md` on the session's branch, push,
      then `git fetch` that branch until `bridge/outbox/NNNN-slug.md` appears.
      Orders are run with bash as root on the tablet: the repo must stay private.
      Test: bridge_linux_test.go (fake GitHub + fake Claude Code). **Verified on the tablet
      2026-12-03**: order 0001 answered in 25 s (5 turns) by Opus 4.7 (--model opus works with the
      account); order 0002 (video chip test) in 2m22s, 14 turns, with a correct crash diagnosis.
      **Runs by itself** (2026-12-03, bridgekeep_linux.go): `margin-bridge on|off|status|log`.
      `on` leaves /data/condor/bridge-on; margin-init's bridgeKeeper (every 5 s, tablet only)
      starts `condor-init bridge --background` in Alpine (chroot, proxy env, own process group,
      output to /root/.margin-bridge/bridge.log, rotated at 2 MB) while the flag is there and no
      bridge holds the lock (/root/.margin-bridge/lock, flock: one bridge at a time; a second
      `margin-bridge` follows the log instead), SIGTERMs it when the flag goes (SIGKILL 15 s
      later), and waits 10 s doubling to 5 min before restarting one that ended quickly.
      update.sh's `pidof condor-init` kill stops the bridge too (its process is condor-init);
      the new Margin starts it again. An order cut off that way (or by off/Ctrl-C) gets no answer
      yet: state.json `running` keeps it, what it did is kept in /root/.margin-bridge/partial/,
      and the next bridge carries on with it in the same conversation (bridgeCarryOn prompt), the
      answer holding both parts; after 3 cuts it's answered "GAVE UP". `/stop` also turns it off.
      **Verified 2026-12-03** (orders 0003-0004): the tablet's Claude ran `update` detached, Margin
      restarted, the new bridge started by itself (bridge.log, `margin-bridge status` "on, running")
      and took the next order.
- [x] **RAM + CPU readout in the status bar** (2026-12-04, barstats.go; user: "write how much RAM is
      used in GB and CPU usage percentage only", updates every second). Text only, centred in the
      bar between the date and the Wi-Fi: "RAM 0.8 GB   CPU 10%" (RAM = total minus free+cache, as
      taskman.go's readMem; CPU = busy share of /proc/stat since the last second). statsLoop (1 s)
      draws only its 460 px strip, only when the text changed, and not while a finger is on a page,
      a scroll/strip slide or a press is running, the screen is off (baseline dropped) or a film
      fills the screen; drawBar paints the kept text with the bar. No Settings switch (not asked).
      Tests: barstats_test.go. **Not yet verified on the tablet.**
- [x] **Word: promise tracker** (2026-12-05, apps/word/word.py, test_word.py; user: "track whether I
      keep my promises to myself", tablet only). word.py is the USER'S OWN attached file (myword.zip),
      kept byte-for-byte: don't rewrite it, change it only when asked. Installed by the Clipboard's
      "Word: install or update..." (apk add python3 curl, fetch from main, install -m 755 to
      /usr/local/bin/word in Alpine, which `update` and restarts leave alone). Commands: add TEXT,
      kept N [note], broke N [note], urge (20 min countdown, logged), status (score, streak, open
      promises), quit; `word` alone = prompt. A closed promise answers "Already closed". Data
      ~/Documents/myword.json = /root/Documents/myword.json (MYWORD_DB overrides). No trading,
      charts or market data. Known small quirks of the file: an unreadable json gives a Python error
      (nothing is overwritten); `word quit` on the command line prints the help.
- [ ] **Bluetooth through Android's own stack (2026-12-05, os/margin-gl/marginbt.c, bt_linux.go; user:
      "I just need to connect my Soundcore K20i earbuds")**. Findings (margin-results, Clipboard checks):
      chip = Broadcom BCM4330 on /dev/ttyMFD0 (firmware /system/etc/firmware/bcm4330.hcd, rfkill0
      "bcm43xx Bluetooth", bcm_bt_lpm loaded); **the kernel has NO Bluetooth stack** (no hci/l2cap/rfcomm
      protocols or symbols; tty_hci.ko is only a raw pipe), so BlueZ can't work. But Android's userspace
      stack is on the tablet: /system/lib/hw/bluetooth.default.so (bluedroid), audio.a2dp.default.so,
      libbluetooth-audio.so, libbt-hci.so. marginbt (C, built by build.sh, embedded as marginbt.bin) runs
      on Android's side like marginplay and drives libhardware's bluetooth.h by hand-written struct layouts
      (enable, discovery, bond, A2DP connect; accepts pin 0000 / SSP) and tells AudioPolicy the A2DP device
      is there (AudioSystem::setDeviceConnectionState) so mediaserver's sound (films on the video chip) goes
      to the earbuds. `margin-init bt scan [s]` / `bt connect <name part|address>` (also plays /root/bbb-sound.mp4
      through hwplay). **First test not run yet**: the struct layouts, the chip firmware load and the audio
      routing are all unverified; read the "# ..." lines. Margin's own sound (aplay, ffmpeg path) does not
      go through it. **Settings > Bluetooth pane added (bt_ui.go, same day; the user expected it in Settings and
      the first build had only the Clipboard test):** switch, nearby list (classic inquiry), tap = pair (pin 0000 /
      SSP accepted) + A2DP connect + route; holds Android's media server while connected (hwMediaAcquire; it
      calls btMediaStarted so the route is sent again after a restart of mediaserver). Not verified on the
      tablet; helper lines go to init.log as "bt: ...". Known: while connected Android's idle media server
      stalls Margin's own aplay sound (see Sound 16); Margin's ffmpeg films stay on the speaker.
- [x] **Bluetooth: why YouTube played on the speaker, fixed (2026-12-05, bridge order 0001 on
      margin-results branch claude/bold-planck-3drmio, run by Haiku).** The earbuds connected (a2dp 2),
      but the route call (AudioSystem::setDeviceConnectionState A2DP) waited for ever: mediaserver
      asks system_server's "permission" service for MODIFY_AUDIO_SETTINGS even for root (logcat
      14:43:35 "Waiting to check permission ... from uid=0 pid=<marginbt>"). It only got through
      when a film's marginplay registered its own permission service, and the earlier "routed 0" went
      to a mediaserver that was then stopped/restarted (dumpsys: "A2DP device address:" empty,
      "Output devices: 00000002" = speaker only). Fixes: marginbt links btperm.cpp (the same
      yes-saying BBinder as marginplay's) and registers "permission" at start, before each route and
      every 5 s; routing runs on its own thread (AudioSystem waits as long as the policy is missing);
      a route answered INVALID_OPERATION is toggled off/on; music volume index 15 for 0x80 (also in
      marginplay); a keeper thread chmods /data/misc/bluedroid 0771 and its .a2dp_ctrl/.a2dp_data
      sockets 0666 (mediaserver, user media, isn't in net_bt_stack 3008, the folder's group).
      Margin side: stopAndroidMedia and resetSoundChip leave mediaserver running while earbuds or the
      chip use it (hwMediaUsers); btWatchMedia (every 3 s while connected) starts mediaserver again if
      it's gone and re-routes when its pid changes. Still true: only films on the video chip (needs
      Draw With the GPU on) reach the earbuds; Margin's own aplay sound (processor films, podcasts,
      Listen) stays on the speaker. **Verified 2026-12-05 15:01 (order 0002/0003 logs): "routed 0
      (permission service 0, 3 checks answered)" then "audio ... 2" (A2DP streaming); the user
      confirmed it works.** Follow-up: registering "permission" again every 5 s over a live one made
      servicemanager log "ALREADY REGISTERED, OVERRIDE" + "service 'permission' died" each time
      (it releases the old handle); now marginbt asks CHECK_SERVICE first and registers only when
      none is there (btPermEnsure); checked on the tablet 15:21 (order 0004): no more OVERRIDE lines.
      Same log: two marginbt were running after Bluetooth was turned off and on; btStart now kills
      any leftover marginbt first (btKillLeftovers). Order 0005 (15:29) confirmed it: 2-3 marginbt at once
      after Margin restarted ("failed to setup /data/misc/bluedroid/.a2dp_ctrl"), earbuds never
      reached a2dp 2. Settings > Bluetooth: "Forget" on each My Devices row (btForget: unbond, out of
      known).
- [x] **Player gestures + settings panel, Bluetooth reconnect (2026-12-05, video_gestures.go, bt_ui.go;
      user: seek bar not following the finger, brightness/volume too fast and want a vertical bar, a
      preview while sliding with the film playing on until the lift, quality/CC/codec/audio settings in
      the player, earbuds ↔ speaker, reconnect after restart).** Timeline: the whole bottom band grabs,
      no slop, moves only record the finger and videoGestureFrame redraws the band's rows once a frame
      (frameJob v.gest); the film plays on, videoSeek only at the lift (videoSeekHook in tests).
      Preview: previewGrab = ffmpeg -skip_frame nokey -ss t, one 320 px picture per ~1% of the film
      (previewStep), one fetch at a time, the finger's latest stretch wins. Brightness/volume: a whole
      screen height = 100 points, counted from where the slop ended; iOS-style vertical capsule
      (v.bar, hidden 0.9 s after). ⚙ pill → panel (videoMenuRows): Quality (opens the list), Subtitles
      (cycles), Speed, Sound (Earbuds/Speaker when earbuds are connected and the film is on the chip:
      btSetSpeaker = marginbt unroute/route), Decoding (chip ↔ processor, reopens from where it is:
      req.noHW), Picture, and info rows Video/Audio/Container. Bluetooth: known devices are called
      directly (btTryKnown) when the chip comes on and every 20 s (earbuds out of pairing mode never
      show in a scan, so scan-then-connect never reconnected them), whether or not Bluetooth was on at
      start; a disconnect or turning off unroutes (sound back on the speaker). init.log at start:
      "bt: at start: switch X, N known devices". Tests: video_gestures_test.go,
      TestBluetoothCallsKnownAtOnce. **Not verified on the tablet.**
- [x] **YouTube stuck on "Asking YouTube", slow download; thin sliders, CC/HD icons (2026-12-05,
      bridge orders 0007-0009 on margin-results branch claude/bold-planck-3drmio).** Findings: yt-dlp's
      web way solves a JavaScript puzzle; with QuickJS that took ~84 s on the Atom (13 s with no JS
      runtime, but then only 144/240p), so with the rest it hit ytPrepare's 90 s limit (init.log full
      of "0 KB in 90.0 s (signal: killed)"). android_vr (player_client) needs no puzzle: 12-30 s but
      only format 18 (360p muxed) now. Node.js (Alpine's, installed for Claude Code) solves it in
      42-52 s with every height (720p-2160p). Speeds (10 MB): Wi-Fi direct 3.3-3.9 MB/s, through
      margin-init's proxy 0.10 MB/s (YouTube) / 1.27 MB/s (plain file): the relay went through the
      proxy. Fixes: ytVideoInfo = android_vr first (starts at 360p), web way only if that gives
      nothing; ytFullInfo (web way, `--js-runtimes node` then quickjs) runs while it plays and
      videoReq.upgrade switches to the auto height (youtube_speed.go: first MB of a small stream
      timed, kept 10 min; tallest height whose rate is at most 70% of the speed, within ytSmoothMax)
      and fills the quality list; picking a height waits for the full info. ytPrepare/page limits
      150 s. relayClient goes straight over Wi-Fi unless `margin net` gives the internet
      (pcTunnelUp). Why the proxy itself is slow is not known yet. Player: brightness/volume = 200
      points a screen height (half a screen = 0..100), value applied once a frame (videoBarFrame;
      setBacklightQuiet: no log line, max read once: the log line per move made it lag), thin line
      bar with its % (barW 150 part, only its rows redrawn); CC icon (badge, filled when on) and an
      HD/SD/4K badge + height at the top right, each opens a short list (ccOpen: v:c:<i>; quality
      list as before); the ⚙ panel's Subtitles row opens the CC list. Tests: TestVideoCCAndQualityIcons,
      TestYtAutoHeight, TestYtVideoInfoFastClientFirst. **Not verified on the tablet.**
- [x] **Playbox: taps on rows, search while typing, For You, podcast episodes (2026-12-05).**
      (1) Taps on every sideways row hit the wrong item: rowWhole (rowprefetch.go) painted rows at
      offset 0 off screen and its paint replaced the row's buttons; it keeps page.rowBtns now
      (TestRowAheadKeepsButtons). (2) YouTube and podcast search results and YouTube suggestions
      (Google's suggestqueries, 250 ms after a key, pb:yt:sug:<i>) show while typing (pbRedraw
      allows ytsearch/pcsearch). (3) YouTube's trending page no longer exists: the Home row is
      "Recommended for You" (ytForYou: searches seeded by the 3 newest channels watched + the
      newest title, watched left out; no history = old trending call). (4) **Podcast episodes
      never showed** (bridge 0011: the 6.8 MB simplecast feed had 917 items, 0 stored): parseFeed
      used xml.HTMLAutoClose, which closes RSS `<link>` at once and loses the items; removed
      (TestParseFeedWithLinks). The working rules learned so far went into the margin skill.
      Still open: opening a YouTube video is slow (bridge 0013 asks for the log).
- [x] **YouTube "5XX", battery 0%, update progress (2026-12-05, bridge 0016-0020).** (1) yt-dlp's
      android_vr addresses (format 18) serve the first ~1 MB without a GVS PO token, then 403
      (yt-dlp itself: "HTTP Error 403"); the relay's 10 MB pieces failed = ffmpeg's "5XX". The
      fast android_vr path is off (ytFastClient ""): videos come the web way (Node), ~40-50 s to
      open. curl tests: googlevideo answers 302 then 206; through the proxy 1.3 MB/s, direct 0.27
      MB/s this time (order 0009 found the reverse: measure again before trusting either). (2) The
      cw2015 gauge says capacity 0 while charging at 3.84 V (status Charging, health Good): the
      status bar estimates from voltage_now when capacity is 0 (ui.VoltagePercent, 3.45-4.15 V).
      (3) update.sh prints each package built and every 5 s the elapsed time, compile/link, CPU and
      free memory. (4) Playbox's pbRedraw waits while a finger/scroll/slide is moving (the
      YouTube/Podcasts scroll glitch). (5) The player's failure screen cuts addresses (videoErr).
- [x] **YouTube player overlay redone + More videos (2026-12-05, video.go, video_more.go; user's photo of
      the YouTube app: "work towards this").** Top: soft fade, plain X, bold title (clean "…") with
      the channel under it, plain icons right (1×, flip, SD/HD + height, CC, ⚙; no capsules). Middle:
      −10 / play / +10 truly centred (W/2 ±230). Bottom: fade, "pos / dur" capsule, chapter capsule
      "name ›" (v:nextch), thin track with a red played part and red knob (placed by whole seconds,
      as the overlay is kept per second), "More videos" capsule right (YouTube only). More videos:
      a sheet over the lower picture (YouTube search for the title's first 6 words, the playing one
      left out), cards slide sideways with the finger (touch kind "more"), tap plays; play buttons and
      timeline hidden while it's open. Tests: video_controls_shot_test.go (MARGIN_SHOTS saves PNGs;
      rotate +90 to see landscape). **Not verified on the tablet.**
- [x] **YouTube stopping after minutes, captions, subtitle look (2026-12-05, bridge 0022-0023).**
      Stopping: init.log showed "relay piece ... lookup rrN---sn-....googlevideo.com: i/o timeout",
      then the sound conversion ended early and the player reloaded. Memory was not it (condor-init
      RSS 465 MB, no OOM). Causes: the resolver's Dial always tried the router's DNS first (UDP
      dials never fail, so Go's retries never reached 1.1.1.1/8.8.8.8), no DNS cache (a lookup per
      10 MB piece), and the relay gave up on the first failed piece. Fixes (proxy.go,
      playbox_torrent.go): the resolver turns to the next server on every dial; dialContext caches
      answers 10 min and keeps an old one when a lookup fails; a failed piece is tried again
      (1, 2, 4, 8, 16 s) before giving up. Captions: timedtext answered 429 to Margin's fetch and to
      yt-dlp through the proxy; yt-dlp straight over Wi-Fi got them in seconds. Now yt-dlp goes
      through the proxy only when the PC gives the internet, captions are fetched straight with a
      browser's name, and on refusal yt-dlp downloads that caption (youtube_subs.go, ~45 s).
      Subtitles: Inter SemiBold 46 px, white with a soft shadow (no heavy black outline), 3 lines
      at most, just above the time pill when controls show. Tests: relay_retry_test.go,
      TestVideoSubtitleShot. **Not verified on the tablet.**
- [x] **YouTube cards, typing, refresh, shadows, status bar in the player (2026-12-05, bridge 0024-0025).**
      Search: yt-dlp's flat search took 12 s and has no dates; YouTube's own web search
      (POST /youtubei/v1/search, client WEB, straight over Wi-Fi) answers in ~5 s with length, views
      and "7 days ago" (videoRenderer; Shorts come as shortsLockupViewModel or <= 60 s and are left
      out). youtube_inner.go: ytSearch asks it first, yt-dlp after (ytSearchYtdlp); "N units ago"
      becomes an approximate YYYYMMDD. Cards show channel · views · when. Typing: Playbox search
      fields (Films, YouTube, Podcasts) are typed into in place (typebar_inline.go: inlineRect,
      only the field's strip drawn per key from a kept empty field), no bar above the keyboard
      (it flickered: pbRedraw flushed the page, then the bar again). YouTube: a ↻ button by the
      title asks every row again (yt.refresh; the old videos stay until the new come). Loading:
      grey card/row placeholders instead of "Loading…"/"Searching…" (skeleton.go) on YouTube rows
      and search, Podcasts search, Films catalogs and search; the tabs' pages were already kept as
      pictures (views.go). Player: when the controls show, a status bar across the top (time,
      date, Bluetooth, Wi-Fi, battery %, battery; video_status.go, read every 5 s). Microphone
      (bridge 0024): card 4 has capture devices (pcm0c, DMIC A/B on the cs42l73) but Alpine's
      arecord recorded only zeros even after the tablet's Claude turned on 'MIC Preamp Switch',
      'Input Left/Right Capture' = DMIC A/B (those controls stay changed until a restart); Android's
      alsa_arecord died with "Illegal instruction" when chrooted. Voice search is NOT built: it
      needs capture through Android's AudioRecord (a helper like marginplay) plus a speech
      recognizer (none on the tablet). **Not verified on the tablet.**
- [x] **YouTube opens faster: warm yt-dlp + kept player (2026-12-05, ytzyg.py, ytzyg_linux.go; user:
      "opening a YouTube video takes 40-50 s, fix").** Bridge 0026 (idle tablet): a full `-J` run took
      18-23 s: ~5 s Python importing yt-dlp out of its zip (a zip keeps no .pyc: compiled every run),
      ~2 s webpage, ~1 s API + player, **~9 s Node solving the puzzle** (it parses the whole ~2.5 MB
      player each video), ~1 s m3u8. Fixes: (1) ytzyg.py, a warm yt-dlp: unpacked once into Alpine
      /usr/local/lib/margin-ytdlp/<size-mtime> (keeps its .pyc), imports yt-dlp once and forks a ready
      child per run; Margin sends the arguments + its stdout/stderr pipes over /run/margin-ytd.sock
      (SCM_RIGHTS), the exit code comes back; hanging up kills the run (its own session). runYtdlp
      tries it first, else runs yt-dlp as before; started when the YouTube tab shows (ytzygWarm),
      restarted when yt-dlp is updated. (2) In it, yt-dlp's preprocessed-player cache is switched on
      (EJSBaseJCP._ENABLE_PREPROCESSED_PLAYER_CACHE, off upstream because the files are big and never
      rotated): Node gets the player already taken apart; ytzygPrune keeps the newest 3 (≤ 14 days) in
      /var/cache/margin-yt-dlp/challenge-solver. init.log: "warm yt-dlp ready in N s", "player cache
      on". Test: ytzyg_linux_test.go (fake yt-dlp zip; runs, failures, 4 at once, cancel). Checked
      against the real yt-dlp 2026.11.23 here (--version through the socket; the cache switch exists).
      **Timed on the tablet (bridge 0027, after update):** first video 17.6 s (fills the player cache),
      then 11.8, 11.6, 10.2 s (was 18-23 s idle, 40-50 s in use). Bridge 0028 breakdown of a ~10 s
      open: ~1.5-2 s yt-dlp setting up in the child, webpage 1.3 s, tv_samsung + visionos API 1 s,
      Node 2.4-2.8 s (the cached player is 3.97 MB), **m3u8 list ~2 s**, sorting 0.4 s.
      `player_skip=webpage` saved only 0.8 s and warned about a missing PO token (not used);
      `player_client=tv` alone answered UNPLAYABLE (not used). Follow-up the same day: info asks with
      `--extractor-args youtube:skip=hls` (Margin plays plain https formats only; a page with no
      playable plain format, e.g. a live stream, is asked again in full), and the warm process builds
      a YoutubeDL and the YouTube extractor once before forking. Test: TestYtInfoSkipsHLSButNotForLive.
      Bridge 0029 (warm, by hand, skip=hls): 9.3-13.1 s, about the same as 0027. Bridge 0030: Margin's
      own opens were 48-60 s ("ready ahead" lines), but all on builds from BEFORE the warm code (the
      bridge orders' update wait matched an old "installed" line in /tmp/margin-update.log; the real
      installs were 23:35 and 23:44 UTC, after which YouTube wasn't opened in Margin). Added:
      `margin-init ytinfo <id>...` (ytinfo_linux.go: the player's own path, its own warm yt-dlp on
      /run/margin-ytd-test.sock, prints seconds per video), log lines when the warm yt-dlp is skipped
      or starts, Lstat for python3, and a stale internet-speed value is used at once and measured
      again behind (a tap never waits up to 6 s for it).
      **Verified 2026-12-06 (bridge 0031, `margin-init ytinfo`, Margin's own path):** warm yt-dlp
      ready in 8.2 s; 5 videos opened in 8.6, 8.1, 6.6, 7.9, 6.8 s (avg 7.6 s, all 1080p offered),
      down from 18-23 s idle / 40-60 s in use. Videos on screen are still fetched ahead (instant).
- [x] **YouTube: comments beside the film, likes/dislikes, auto captions, mini player (2026-12-11,
      youtube_comments.go, youtube_votes.go, video_side.go, video_mini.go, video_more.go, youtube.go;
      user: smoother search scrolling, a refresh button that doesn't look weird, automatic CC, a
      seamless More videos sheet, a comments tab from the side that shrinks the player, like and
      dislike counts on the player/search/Home, how recent each video is, tap a channel to go to it
      with the video in a small pop-up).** Comments: YouTube's own /youtubei/v1/next (watch page →
      the comments section's continuation → pages of ~20; both the commentViewModel + mutations form
      and the old commentRenderer are read), straight over Wi-Fi like the search; more pages load as
      the list nears its end. Player: "Comments" capsule beside More videos opens a 760 px panel on
      the right (header: count, likes · dislikes; the list drawn once into a tall picture, a scroll
      frame copies rows, follows the finger once a frame, flings); the film moves to the left part's
      top (processor: shown at half size, a doubled picture undoubled or every other pixel; chip:
      hwPlace fits the layer there) with title, channel ›, views · when under it. videoAreaW() is
      the width every control uses. Likes/dislikes: Return YouTube Dislike's public API
      (returnyoutubedislikeapi.com/votes?videoId=), asked only for videos drawn, 3 at a time, kept
      6 h; a card drawn before its counts is repainted in place ("votes:<id>" like a cover arrival).
      Search/channel rows: thumbnails and likes are page.slots with a draw func (coverSlot.draw), so
      a thumbnail arriving no longer redraws the whole page (that made scrolling results jump); the
      results page is only as tall as its results. Channel lists get dates and views from the
      channel's feed (/feeds/videos.xml, 15 newest). Auto CC: ytAutoSub = own captions, else the
      automatic ones in the spoken language; CC > Off is kept (pbSettings.NoAutoCC). Refresh: a
      capsule with lucide rotate-ccw mirrored + "Refresh"/"Refreshing…". More videos: cards drawn
      once into a strip (a slide is a copy), fling, the sheet rises in 220 ms, a tap plays the next
      video without flashing Playbox's page in between. Mini player (chip only): tapping the channel
      (top bar or under the film) opens its page and v.mini puts the film's layer in a 560x315 card
      at the bottom right, turned upright for portrait with marginplay's new `mat <w> <h> <dsdx>
      <dtdx> <dsdy> <dtdy> <x> <y>` (miniMat from the screen's rotation); the card's title, ❚❚/▶,
      ✕ go to the controls layer; tap the picture = full screen again; setMode keeps a mini film
      while in Playbox. On the processor the film can't float: it plays on as sound (Listen, the
      island). `margin-init ytsocial <id> [channel]` and `margin-init hwplay <file> 10 mini`
      (screencaps /data/condor/mini-{a,b,c}.png) test these from the bridge. **Not verified on the
      tablet yet; the mini layer's turn (SurfaceFlinger's matrix order) is the main unknown.**
- [x] **Player: seek bar at the finger, previews ahead, related videos, subtitle style (2026-12-11,
      video.go, video_gestures.go, video_more.go, video_substyle.go, youtube_related.go, hwvideo.go;
      user: progress bar and preview slow, More videos unrelated and laggy, auto captions, subtitle
      settings, play triangle off-centre, play button stuck after a seek).** Seek bar: the line is
      its own thin part (videoTrackPart, fills not round shapes), the capsules keep the playing time
      while the finger slides, the preview's box is drawn once, and a frame recomposes only the
      preview's and the line's rows: 7.4 → 1.5 ms a frame on the PC (TestScrubFrameSpeed,
      MARGIN_SPEED=1); blendPartRows clips spans once and blends two channels at a time. Previews:
      10 s into a film every picture is fetched in the background, nearest first, ffmpeg at nice 19
      (videoPreviewsAhead, one worker; the finger's stretch first). Seeking: no play/pause button
      while it loads (spinner only); on the video chip a film playing again 1.5 s after a seek counts
      as there whatever position it reports (it stayed "seeking" with its buttons stuck); controls go
      1.5 s after (videoSeekDone). Play triangle centred (iconPlayTriangle, all callers). More videos:
      YouTube's own up-next list from /youtubei/v1/next (compactVideoRenderer and lockupViewModel,
      shared with comments, kept 10 min), a search only if that fails; loaded 3 s into a video; the
      sheet's picture is kept and a slide/rise redraws only its rows (videoMoreFrame). Captions: the
      automatic track is matched on the language's root ("en-US" spoken = "en"/"en-orig"), else the
      original track, else English; one per language. ⚙ > Subtitle style (or CC > Style): size,
      colour, background (shadow, dark box, black box, outline), font (Inter, Inter Bold, Serif,
      Sans, Mono), timing ±0.25 s (pbSettings SubSize/SubColour/SubBG/SubFont/SubDelay).
      `margin-init ytsocial` also lists the related videos. **Not verified on the tablet.**
- [x] **YouTube slow after the DNS change: fixed (2026-12-11, proxy.go, bridge 0002-0003 on margin-results
      claude/kind-ptolemy-ln91nw).** Bridge 0002: related/comments failed (EOF, timeout), likes "dial tcp
      [IPv6]:443: network is unreachable", videos took minutes ("Reading the film's details" 2+ min).
      Cause: Margin's resolver took turns between servers, a lookup on a slow/silent one cost ~5 s, and
      the relay looks a name up per piece; addresses came back with IPv6 first (no IPv6 route on this
      Wi-Fi: only fe80::). Now lookupAll asks every server at once (first answer wins, as musl does),
      the winner is tried first by the shared resolver, and dialContext tries IPv4 before IPv6. Bridge
      0003 after install: related 20 in 1.4 s, comments 0.6 s, likes 0.4 s, channel feed 0.2 s, ytinfo
      10.9 s and 5.0 s. Router 192.168.100.1 answers DNS. Related videos had 0 views: lockupViewModel keeps
      them elsewhere (now read from any "N views" text in the item).
- [ ] **Our own kernel through kexec (2026-12-11, bridge 0005 on margin-results claude/kind-ptolemy-ln91nw;
      user: "change the Condor kernel").** Flashing a kernel stays impossible (signatures), but **kexec is
      compiled into Condor's kernel**: /proc/kallsyms has `T sys_kexec_load`, `kernel_kexec`,
      `machine_kexec`, `crash_kexec` (kernel/kexec.c and machine_kexec_32.c are only built with
      CONFIG_KEXEC=y, and crash_kexec is an empty inline without it), so no module is needed: the
      kexec_load syscall itself can start another kernel from RAM (nothing written to the flash; a
      failed start = the tablet hangs or restarts, then boots Condor's kernel as today). Also found:
      modules_disabled 0, every module's vermagic `3.4.34 SMP preempt mod_unload ATOM` (no modversions,
      no signing), kptr_restrict 2, no /proc/config.gz, cmdline `androidboot.hardware=redhookbay`
      (Intel's Clover Trail+ reference board), RAM 0x01000000-0x36feffff + 0x379fd400-0x7eeff3ff,
      kernel code at 0x01200000. A self-built 3.4.34 kernel with the same config could load Condor's
      own binary modules (sgx GPU, bcm4330 Wi-Fi). Open questions for the first test: Intel MID
      kernels need boot_params.hardware_subarch = 3 (MRST), which Intel's bootstub sets and kexec-tools
      may not (no /sys/kernel/boot_params on 3.4); the APs and devices after kexec. Bridge 0006 (read
      only, done 2026-12-11): boot slot copied to /root/kexec/boot.img (7687168 bytes, md5 b56446ed...)
      and split into stub.bin (4096, "Bootstub Version: 1.2", "Cloverview detected", "will use sfi mmap
      table for e820 table"), bzImage (6072176, version string = the running kernel), ramdisk.gz
      (1606262), cmdline. bzImage header: protocol 0x20a, relocatable 0, pref_address 0x1200000,
      **hardware_subarch 0** (offset 0x23C; the bootstub sets 3 = MRST at boot, so a kexec'd copy needs
      it patched to 3). kexec-tools 2.0.32 installed in Alpine; /sys/firmware/memmap (11 entries) and
      /sys/firmware/sfi exist, /sys/kernel/boot_params doesn't. SFI v0.81 (SYST at 0xE01F0, MMAP, CPUS,
      APIC, MTMR...), 4 logical CPUs (Z2580, pae nx vmx). Next test (needs the user's yes): patch
      0x23C=3 in the /root copy, `kexec -l` with /proc/cmdline + ramdisk, `kexec -e`. **The first `kexec -e` (restart into
      Condor's own kernel the kexec way) needs the user's go-ahead; it can hang the tablet until a
      long press of power.**
- [ ] **Wi-Fi still goes bad: cause NOT found (2027-01-01).** The Bluetooth fix below removed one cause
      only. On the build with it, the link still fell to 6-60 % answers at -61..-76 dBm, stuck at 5.5-6.5 Mbit/s,
      and the router dropped the tablet 7 times in 6 minutes. Pings from the PC: the tablet heard 18, 7 and 9
      of 25 and answered nearly all it heard, so it is the RECEIVING side. Ruled out by A/B, repeated: Bluetooth
      (rfkill off), Margin itself (SIGSTOP: 0/8/5 of 12, running 10/5/9), traffic, power_save (no clear
      difference), the internet. Not yet tested: away from the PC and its USB cable, another access point
      (phone hotspot), a charged battery (3.5 V, 0 % all evening), router's 2.4 GHz. One A/B run proves
      nothing here: good and bad spells alternate by themselves. New: wifikeep.go asks the router every 30 s,
      logs "wifi link: ..." (answers, signal, rate, battery) to init.log and starts the chip again after three
      dead checks; the bar's DL is what really comes in, no test downloads (speedLoop).
- [x] **Bluetooth no longer starves Wi-Fi; Restart works; Wi-Fi rejoins (2026-12-31, bt_ui.go,
      sync_linux.go, wifi.go; user: `update` stuck at 80 KB, Wi-Fi wouldn't come back after off, Restart
      did nothing).** Measured on the tablet: with Bluetooth on and the known earbuds away, Margin called
      them every 8 s and scanned in between, for ever; the BCM4330 shares one antenna, so Wi-Fi lost 25-80 %
      of its packets at -58 dBm and scans came back empty. Now one quiet call at the start, then after
      1, 2, 3, 3... minutes and when the screen comes on, never a scan the user didn't ask for: 0 % lost
      between calls. Condor's Android has no sys.powerctl: Restart and Shut Down use /system/bin/reboot
      (systemPower), reboot(2) after 10 s; the reboot command is verified over adb, the buttons and Shut
      Down are not. `wifi on`/`boot` start the chip again once if the network isn't found, then keep
      looking and ask for the address when it joins. The top bar's speed test takes 0.5 MB, not 2.
- [x] **Speed bits (2026-12-11; user: Wi-Fi off didn't work, "add a speed test", "make the CPU and
      Wi-Fi faster", "download speed in the top bar every 20 s").** Settings > Wi-Fi: the switch turns
      off even while joining (wifiUI.stopping, `wifi off` ends a hung join). Terminal: `speedtest`
      (/usr/local/bin/speedtest written at boot: 25 MB down / 5 MB up to speed.cloudflare.com, ping)
      and a "speed" shortcut after "wifi". Screen on: every core online, governor performance,
      min freq = max, Wi-Fi power_save off (lock.go powerSave(false), also 5/45/165 s after start);
      screen off restores powersave. Status bar: "DL x.x Mb/s" after the CPU (barstats.go speedLoop:
      2 MB from speed.cloudflare.com every 20 s while the screen is on, ~360 MB an hour; "DL –" on a
      failure; strip 640 px). First speedtest on the old build: 6.9 down / 7.5 up Mbit/s, ping 148 ms
      (BCM4330: 2.4 GHz, one antenna). **Not verified on the tablet.**
- [x] **Playbox: one swipe one film, wheels that turn, sources and pictures that arrive (2026-12-31;
      user: "if I do one swipe sometimes they jump ahead and sometimes at the beginning... low
      quality, they don't load... no sources were found... the wheel is not turning").**
      - `hrow.paged` (the slides): `rowRest` moves by one from where the row *rested* (or was gliding
        to: `sc.goal`), however hard the flick. The GPU path used to ignore `snap` altogether: rows
        now rest on a cover there too. Left alone the slides advance by one and stay at the last.
      - GPU scrolling has the processor path's motion: `gpuMotion` runs `flingMotion`, `springBack`,
        `springTo`; `sc.stretch` is how far past an end it's pulled. Slices are 256 rows (16 kept),
        the next ones sent ahead, one a frame.
      - A finger that stops something moving isn't a tap (`sc.caught`); `letGo` sends a row on.
      - Animations: `spring` starts softly, `animClock` never skips after a slow frame.
      - `p.spinner` registers a wheel (`page.spins`), `pbTicker` turns those in view. Never draw a
        bare `pxSpinner` on a page: it's a still picture.
      - `webClient` goes straight out over Wi-Fi (Margin's proxy only when a PC gives the internet):
        through the proxy big answers crawled at ~0.1 MB/s, so 1 MB pictures and 250 KB source lists
        could run out of time. Add-ons get 60 s and a second try; pictures wait for them.
      - `covers.missing` is only true for a picture that's really gone: a slow one is asked for again
        instead of a small poster being blown up in its place.
      - `update` downloads straight first, restarts a stalled download, and its percentage fits the size.
- [x] **Playbox rebuilt after the iPhone app (2026-12-31, pbx_*.go; user: "rebuild the Margin OS app Playbox
      exactly with the new iOS update ... I want exact replica").** Every page follows Playbox 1.0.106's
      Swift views; when the iPhone app changes, compare them file by file. Pills: Home, Search, Lists,
      Library, Add-ons, YouTube, Podcasts, gear. pbx_ui.go = the drawing kit (pxPage: act() gives a
      button what it does, so a kept page still works), pbx_nav.go = pages over a tab (pbPush/pbPop),
      small menus, rows. pbx_home.go: 10 slides, filters (type, category, made by, length, year;
      pbx_film_filter.go, pbx_makers.json = who made what), Top 10 rows, hiding lists, no adult list
      unless asked for. pbx_title.go + pbx_detail.go: a title's page (scores, Letterboxd comments, cast
      with faces, their films, trailer, episodes), Sources with remembered choices, and the start of
      a film loading while its page is open (pbWarm: up to 3 sources tried, stopped on leaving; Play
      turns pink when it opens at once; Settings > Load Films When Opened). pbx_lists.go: Letterboxd and
      MDBList. pbx_store.go: categories, stars, search. An add-on's message ("You must sign in") is not
      a source; it's written under the list. Differences from the iPhone: the trailer opens in the
      YouTube player, Downloads opens from Library, set-up pages open in the Browser tab, the tablet's
      sound output/video chip settings stay. Lessons: pxPage.done must trim a page to its own size (a
      tall canvas kept pushed other tabs out of views' memory: TestViewsKept), and work little shapes
      out once (pxShape: a star per poster took more than half of Home's drawing: 45 -> 17 ms on the
      PC). Tests: pbx_screens_test.go (all screens; `MARGIN_LIVE=1` + `MARGIN_SHOTS` asks the real
      services), pbx_warm_test.go. **Not verified on the tablet.**
- [x] **Player answers the finger at once (2026-12-23, video_press.go, hwvideo.go, video.go; user: "the
      player for playbox is so slow interactively").** Found on the PC (TestPlayerTouchSpeed,
      MARGIN_SPEED=1): over a chip film, showing the controls sent 7.4 MB to the graphics chip and
      *hiding* them 7 MB of nothing, and a slide's frames queued up to 24 MB behind the finger. Now
      hwCompose composes only the rows of parts that changed, hwSend sends only what differs inside
      the part that shows (hiding = one crop; what's left outside is kept in h.pend), and one picture
      is on its way at a time, the latest next (uiBusy/uiDone): show 7420 -> 61 KB, hide 7007 -> 0 KB,
      play/pause 3.6 -> 0.2 ms. On the processor a frame is put together by several threads (inBands;
      3.8 -> 2.5 ms with the controls up; it held the lock longer than the film's frame time). The
      clock's capsule is its own part, ovRound measures only corners, and the controls are drawn
      once unseen when the film begins (videoWarm). Feel: a control lights up on touch-down
      (videoPress), and taps on ±10 (or a side) add up and seek once, 350 ms after the last
      (videoNudge; each tap restarted the stream). Tests: video_press_test.go,
      player_speed_test.go. **Not verified on the tablet.**
- [x] **Films with many sources: the player and the film's page no longer freeze (2026-12-23, video_quality.go,
      playbox_addons.go; user: "the player in Playbox is ..., use the one from YouTube", "stuck at raising
      volume", "the slider lags and everything lags").** Films and YouTube share one player, but
      videoOverlayKey asks for the quality label at every frame, and for a film that put all its sources
      in order again, reading each one's text with regular expressions at every comparison: 174 ms a
      frame on the PC with 600 sources (YouTube has none, and the speed tests only played YouTube). The
      list is kept now (choicesKey) and a source's text is read once (readFacts): 1.2 ms. The same sort
      ran three times per drawing of a film's page (init.log: "slow page: mode 8 drawn in 3.1s"): 378 ->
      20 ms on the PC. Lesson: measure the player with a film that has hundreds of sources too. Tests:
      film_player_speed_test.go, film_page_speed_test.go. **Not verified on the tablet.**
- [x] **Settings > Wi-Fi: off stays off, on turns it on again (2026-12-23, wifi.go, wifiui.go, bar.go; user:
      "wifi on and off in settings don't work")**: a link that is down keeps its IPv4 address, so the
      switch jumped back to on and every later tap ran `wifi off` again. Now `wifi off` flushes the
      address and first stops a scan or join still running (it raised wlan0 again), wifiAddr wants
      the link up, and the switch has its own state (`wifiUI.off`; no scans or list while off). New
      `wifi on` = the saved network again, and the pane says why if it fails. Off isn't kept over a
      restart. TestWifiSwitchOffThenOn. Not yet tried on the tablet.
- [x] **YouTube no longer stops after 10 minutes, ⚙ rows open lists, place kept, rows slide (2026-12-23,
      playbox_torrent.go, hwremux.go, hwvideo.go, video_choices.go; user: "it keeps crashing after 10 min,
      said switching to processor, laggy; can't switch speaker/Bluetooth there; every setting should list
      its choices; sliding is buggy").** Likely cause, reproduced on the PC with a fake server, no tablet
      log seen: the relay read YouTube's sound at playing speed, so one 10 MB piece took ~10 min, and it
      gave up at the 6th cut in a piece even when each try got further. Now relayChunked reads ahead
      (copyAhead, 4 MB pieces) and counts only tries with no progress; hwRemux keeps one ffmpeg and
      answers `Range` from its buffer (remuxRun). A chip player that stops or is stuck 25 s
      is opened again on the chip at the same place (hwLost, 3 tries within 2 min of each other), then
      the processor, YouTube at 480p (hwToProcessor). A dying player's "position 0" is no longer saved as
      the place; 200 places are kept, not 20. ⚙: each row with choices opens a ticked list (v.menuPage,
      `v:m:pg:<page>`, `v:m:pick:<page>:<choice>`): Sound (speaker, each known Bluetooth device; from the
      processor it reopens on the chip), Decoding, Speed, Picture, Audio track, subtitle looks. YouTube
      rows stop at 14 videos (ytRowMax); the More videos sheet copies whole
      rows (2.8 -> 1.5 ms a frame on the PC); the scrub preview keeps its size. Recommended for You starts
      from YouTube's own related videos of the last 5 watched. Tests: relay_slow_test.go, hwlost_test.go,
      video_choices_test.go. **Not verified on the tablet.**
      The same evening, on the tablet: "everything lags", the volume bar stuck. The first version's
      25-video rows (~20 MB each) didn't fit rowWholeBudget (40 MB), and prefetchRows painted the row that
      didn't fit again every 60 ms, for ever, under drawMu, also behind a film (33 paints in 2.5 s on the
      PC). Now a row without room is skipped, nothing is painted ahead under a film, and YouTube rows
      are small enough to be kept. Test: row_loop_test.go. **Not verified on the tablet.**
- [x] **DNS over HTTPS fallback (2026-12-11, dns_doh.go, proxy.go, update.sh; user's photo: `update`
      failed, "Could not resolve host: codeload.github.com (Timeout while contacting DNS servers)" and
      the proxy's 502, Wi-Fi icon on).** No DNS server answered on port 53 (router, 1.1.1.1, 8.8.8.8).
      lookupAll now also asks DoH by address (https://1.1.1.1/dns-query, https://8.8.8.8/resolve, JSON
      API, no proxy) when port 53 gives nothing in 1.5 s or every server refuses; update.sh's fetch
      tries `curl --doh-url https://1.1.1.1/dns-query` last. Needs one working update to get in.
      Also `margin-init ytopen <id> [secs]` (ytopen.go) opens a video in the player and prints its
      open timeline ("playbox: opened ... in X s" in init.log). **Not verified on the tablet.**
- [x] **Add-on store with every compatible add-on, storyboard previews, More like this (2026-12-11,
      playbox_store.go, video_storyboard.go, video_more.go, hwvideo.go; user: "an add-ons store with all
      add-ons compatible with our app, one install button, plugins that change layout and add features;
      if YouTube's player has better technology, add it"; and "previews only show the first minutes").**
      Store (Playbox > Add-ons): under Featured, "All Add-ons" from the public lists
      (api.strem.io/addonscollection.json = array of {transportUrl, manifest}; stremio-addons.net's
      addon_catalog answer {addons:[...]}; and any installed add-on with the addon_catalog resource),
      merged by address, adult ones and ones bringing nothing Playbox uses dropped, sources first; chips
      All/Sources/Catalogs/Subtitles, the search filters it, 30 a page (Show More), logo or letter,
      one-tap Install; add-ons with behaviorHints.configurationRequired show "Set Up" (a note: open
      <base>/configure on the phone, send the link via the phone page or Install from URL). Kept in
      playbox/addon-catalogue.json, asked again after a day. Both lists answer on the tablet (bridge 0004,
      2026-12-11): api.strem.io 135 add-ons (205 KB, 3.7 s), stremio-addons.net 646 (1.3 MB, 12.9 s). Add-ons are web services: they add
      Discover rows, kinds of content, sources and subtitles; none can run code on the tablet, so none
      can change Margin's own look. Discover now lists catalogs of any type (a required genre takes its
      first choice: catalog/<type>/<id>/genre=X.json) and shows a chip per type when add-ons bring more
      than films and series (pb:dtype:); any type whose details have videos (channels, anime) gets an
      episode list (metaItem.hasEpisodes), others load sources after their details. Previews: YouTube's
      storyboards (yt-dlp formats with format_note storyboard, rows x columns, one fragment per sheet;
      the biggest cells <= 320 wide) give every preview of a video from a few JPEGs, fetched 1 s into it;
      a failed preview is tried again 20 s later (it used to stay missing for good); torrents don't fetch
      ahead (far pictures would pull pieces away from the film). Video chip path: hwRows blends a word
      per pixel and clips once per span (byte by byte made the More videos slide stutter). Films get
      "More like this" in the player: Cinemeta's top titles of the film's first genre in the same sheet
      as More videos; a tap closes the player and opens that title's page. Tests: playbox_store_test.go,
      video_storyboard_test.go, video_more_films_test.go. **Not verified on the tablet.**
- [x] **Pinterest card on the Browser start page** (2026-12-05, browser.go; user: "a Pinterest app under the Browser tab"). A red Pinterest card above Favourites (br:pinterest); since 2026-12-31 it opens the Pinterest tab below, not pinterest.com. Kept small on purpose: the Browser has no JavaScript, so Pinterest's own feed may show little; a real Pinterest grid needs its own client. Type-checked and gofmt'd only (modules unreachable in the build session). **Not verified on the tablet.**
- [x] **Pinterest beside the web** (2026-12-31, pins_*.go; user: "a Pinterest app client ... a separate tab in
  browser ... playlist list with names and all ... make a collage of a list for instance a vision board"). The
  Browser tab has two sub-tabs, Web | Pinterest (modePins), and reopens the one used last. Explore (topics, search
  while typing), Lists (named; new, rename, delete, move to the front, a whole board kept as a list, up to 200
  pins), My Boards (a member's public boards by name). No sign-in, nothing written to Pinterest.
  - pins_data.go: Pinterest's own web answers (`/resource/<name>/get/`). **It gives signed-out visitors no pins for
    a search**, only boards, so a search shows the boards found and the pins of the best 12 in turn. BoardFeedResource
    must not get a field_set_key (no pictures then); BoardsResource needs `profile_grid_item`. Lists are
    /data/condor/pins/lists.json; pictures in pins/pics, 300 MB beside the lists' own, which are never cleared.
    pinCovers is a cover cache of its own (44 MB), so pins never push book covers out.
  - pins_collage.go, pins_board.go: a list's collage, up to 30 pictures: Mosaic (the best of random slicings, least
    cropped), Grid, Scrapbook; three shapes, spacing, corners, seven colours, title. Tap two pictures to swap them;
    Bigger/Smaller, Take Off, Shuffle. Save Picture (Pictures/Margin Collages), On Lock Screen ("file:" wallpaper),
    Full Screen. Drawn in the background from 460 px copies, dropped when the page is left.
  - Loading wheels (2026-12-31, user: "still making wheel spins images and not spinning"): only Playbox's ticker
    turned them, so in Pinterest and Obsidian, and in Playbox while typing, they stood still. wheelTicker
    (pbx_ui.go) now turns `pxPage.spinner` in every tab, from the first one drawn; never draw one another way.
    TestPinsWheelTurns watches the screen itself. **Not verified on the tablet.**
  - Speed: a page of pins is up to 8,300 rows. It's made exactly as tall as it needs (roomFor): made taller and cut
    (done) cost twice the time. 25-33 ms on the PC in 32-bit.
  - Tests: pins_test.go against a Pinterest of our own; `MARGIN_PINS_LIVE=1` (TestPinsLive) asks the real one and
    takes the pictures. **Not verified on the tablet.**
- [x] **Obsidian beside the web** (2026-12-31, vault_*.go, cli/vault.go, vault.cmd; user: "In the browser tab make
  extra tab for a obsidian client that connects to icloud in my pc and uses that vault"). Browser > Obsidian
  (modeVault): every vault in the PC's iCloud Drive (the one open in Obsidian first), folders, recent, today's note
  from its template, search, links and backlinks, to-dos to tick, callouts to fold, tables, pictures; hold a line to
  change it, or edit the whole note. Sheets only say they show on the PC.
  - The PC dials the tablet (Send to Books port, /vault/connect), so Windows' firewall needs nothing; then the tablet
    asks and the PC answers, over TLS 1.3. Who's who: HMAC over the session's exported keying material, first with the
    8-letter code on the tablet, then with a secret both keep (/data/condor/vault/link.json, ~/.margin/vault-link.json).
    Two connections: notes, and pictures (scaled on the PC).
  - vault_store.go: the notes are kept on the tablet, to read without the PC. **A change is kept as a small change
    (vaultOp), never as a whole note**, and made on the PC's note as it is then, so the phone's changes stay; one whose
    place is gone goes into "<note> (from the tablet ...).md". The PC saves only over the version it was shown (409
    otherwise), and keeps the last 20 of each note in ~/.margin/vault-backup. Only .md, never a dot folder.
  - vault_md.go reads the Markdown (and simple HTML), vault_doc.go lays it out in parts of 7,000 rows; vault_edit.go
    draws only the rows a key changed.
  - Tests: vault_test.go (a PC of our own), cli/vault_test.go; TestVaultLive runs the PC's real program against a real
    iCloud folder, only reading: MARGIN_VAULT_PC, MARGIN_VAULT_ICLOUD, MARGIN_VAULT_NOTES="a|b", MARGIN_SHOTS.
- [x] **Obsidian: live blocks, Home, Tasks, Calendar** (2026-12-31, user: "Work more on the ui and design ad more
  functionality"). **Not yet tried on the tablet.**
  - Live blocks (dataviewjs): the PC runs them in a hidden Edge of its own (cli/live.go over CDP, live.js = the part of
    Obsidian and Dataview they use, live.css + the vault's enabled snippets; iCloud's "x 2.css" too) and sends a picture
    as wide as its place; the tablet keeps it (/data/condor/vault/<id>/live) and asks again every minute it's shown, or
    when the vault changed (vault_web.go). Third connection (slot 2), so a slow block never holds a note up.
  - A tap goes to the page there; a link, a menu or a field comes back for the tablet to show. **Blocks save only in the
    6 s after a tap** (.md/.json/.csv, never a sheet or dot folder, the old text in vault-backup); on drawing or a
    timer they save nothing. No internet (Fetch answers every request, names don't resolve), no node, no programs.
  - Not run: dataview queries (```dataview), sheets, other plugins' blocks. They still say they're on the PC.
  - Callouts take their colour and icon from the vault's CSS, asked once a run (styles.json).
  - vault_home.go: Home (today's card with its to-dos, pinned, opened, changed last: two of a top folder at most), Tasks
    (today, the last 7 days, then by note), Calendar (a day's note and to-dos). A to-do is for a day by its note's
    name, by 📅, or under a line ending in ^d20261231 (the user's Calendar notes).
  - Pin, Rename (links in other notes follow, as small changes), Move to Trash (the vault's .trash): POST /move on the
    PC, which writes over nothing. Both need the PC connected.
  - Tests: vault_web_test.go, cli/live_test.go (real Edge). TestVaultLiveTap and live blocks in TestVaultLive need
    Windows' program from WSL: MARGIN_VAULT_PC=...exe, MARGIN_WSL_IP, MARGIN_SHOTS on /mnt/c. **A test never looks for
    the real tablet: MARGIN_ICLOUD set stops the search.**
    **Not verified on the tablet.**
- [x] **Photo to 8K** (2026-12-05, upscale/, upscale_send.go; user: "an app that turns pics from 1080p
      to 8k"). Phone page (Send to Books) card "Photo to 8K": pick a photo (JPEG/PNG/WebP/GIF, <= 40 MB,
      <= 40 MP), POST /upscale, the tablet enlarges it to fit 7680x4320 (portrait 4320x7680; 1080p = 4x
      each way), saves Pictures/Margin 8K/<name>-8K.jpg (quality 92) and the phone shows + saves it
      (GET /upscaled/<name>). Also `margin-init upscale <in> [out.jpg]`. Method (not AI: no model runs on
      this chip): EXIF orientation applied, brightness sharpened at source size (unsharp 0.6), Lanczos-3
      both ways, anti-ringing clamp to the 2x2 original pixels (no halos), output 4:2:0 YCbCr (~50 MB for
      8K, not 133 MB RGBA), one at a time, FreeOSMemory after. PC 386 build: 0.43 s per 1080p->8K
      resample (~0.8 s with decode + JPEG). Tests: upscale/upscale_test.go, upscale_send_test.go.
      **Verified on the tablet 2026-12-05 (bridge 0001, branch claude/image-upscaling-1080p-8k-ahhy73):**
      1080p PNG -> 7680x4320 JPEG in 17.9 s, peak 159 MB resident (standalone command), phone page
      serves the card. Not yet tried from the phone itself.
- [-] microSD bind into Alpine: dropped (2026-11-01, the user doesn't use the microSD).

**What's next: `docs/MARGIN-BACKLOG.md`** (the user's 20 answers of 2026-11-01, in batches).

Update this checklist as things are done.

## Safety rules (always)
1. **Never write to the tablet without explicit approval for that exact command**:
   `fastboot flash|erase|format|oem|update`, `dd of=/dev/block/...`, wipe/reset actions.
   Reading (`getvar`, `dd if=`, `pull`, `getprop`) is fine.
2. Before the first flash: we must have the **stock TRA-901G 4.2.2 firmware** + Intel
   flash tool downloaded and a recon backup (`margin-recon-*.zip`) saved off the tablet.
3. `fastboot boot` is unavailable here. Don't use `fastboot flash` (it rewrites the OSIP in
   sector 0). Never touch sector 0 or the boot/fastboot/recovery OSIP slots: the firmware
   enforces signatures, so changing them gains nothing. The only /system change is the hook
   file, written with `margin takeover install-hook` (md5-checked, /system back to ro).
   /system backup: `C:\Users\pro\condor-backup\dumps\system.img` (+ microSD `condor/`).
4. Explain risk in plain words before anything that could fail to boot.
5. The user is a beginner-to-intermediate: short steps, exact commands, PowerShell syntax.

## Conventions
- **Keep this file current** (the user asked, 2026-11-07): whenever you learn something new about
  the tablet, the code or the user's preferences, add it here (a status bullet or a rule) in the
  same session, and update the old bullet when a finding is replaced. Test results from
  margin-results go in as findings with their date. Don't wait to be asked.
- **GitHub username changed (seen 2026-11-08):** the repos now live under `user445879785/` (margin,
  margin-results, ...). GitHub redirects the old aminoulogie/ links for git, but some API tools need
  the new owner name.
- **Building in a cloud session without Go** (2026-11-08): `pip download --no-deps go-bin` gives a
  Go toolchain wheel (unzip it, chmod +x go/bin/* and go/pkg/tool/*/*). proxy.golang.org and the
  vanity hosts (golang.org/x, go.etcd.io, go.opentelemetry.io, lukechampine.com...) are blocked
  there but GitHub git works: `tools/goproxy-from-github.py <dir> mod@ver...` builds a
  GOPROXY=file://<dir>/goproxy mirror from the GitHub copies (adds the repo LICENSE to subdirectory
  modules, as Go does, so go.sum still verifies). Then GOPROXY=file://<dir>/goproxy,direct
  GOSUMDB=off GOFLAGS=-mod=mod go build/vet/test as usual.
- Go code in `cli/` (Windows tool) and `os/` (tablet userspace). `gofmt`, `go vet` before commit.
- The tablet is **32-bit (386)**: before pushing margin-init, `GOOS=linux GOARCH=386 go build` and
  `GOARCH=386 go test ./...` (a 1<<62 constant once broke the tablet's own `update` build).
- Work in github.com/user445879785/margin, branch `main` (the project moved there from the
  condor-linux folder of user445879785/ipakill, which is private now). No model names in commits.
- **Always push to `main`, in every repo, without waiting for approval** (the user, 2026-12-13).
- **Merge your own work into `main` yourself** (the user asked, 2026-10-29): once the tests pass
  (`GOARCH=386 go test ./...`), merge the branch or pull request into `main` right away (e.g.
  `gh api -X PUT repos/user445879785/margin/pulls/<n>/merge -f merge_method=merge`), then tell the
  user it's merged and that `update` on the tablet installs it. Don't ask the user to merge.
  **Since 2026-11-01 the user wants bigger batches**: put several items of a batch in one merge
  (docs/MARGIN-BACKLOG.md) rather than one merge per item. Small doc/Clipboard changes can
  still go in at once (Clipboard commands must be on `main` before asking the user to run them).
