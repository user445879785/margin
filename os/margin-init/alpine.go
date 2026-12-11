package main

import (
	"bytes"
	_ "embed"
	"log"
	"os"
	"strings"
	"time"
)

// alpineRoot is where `margin alpine install` unpacks Alpine Linux. When it's there, the
// console's shell runs inside it (chroot); otherwise it's Android's /system/bin/sh.
var alpineRoot = "/data/alpine"

func alpineInstalled() bool {
	_, err := os.Stat(alpineRoot + "/bin/busybox")
	return err == nil
}

// alpineVersion is the installed release, e.g. "3.22.1", or "" if Alpine isn't installed.
func alpineVersion() string {
	b, err := os.ReadFile(alpineRoot + "/etc/alpine-release")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// alpineConfig is (re)written into the Alpine root at every start: the prompt, and the
// proxy (margin-init's, on 127.0.0.1:3128): through the PC when margin net runs, otherwise
// straight out over Wi-Fi.
var alpineConfig = map[string]string{
	"/etc/profile.d/margin.sh": `PS1='\[\033[1;32m\]\u@\h\[\033[0m\] \[\033[1;34m\]\W\[\033[0m\] \$ '
alias ls='ls --color=auto'
alias ll='ls -l --color=auto'
alias la='ls -la --color=auto'
# Code in colour: "apk add bat" once, then "bat file.go" (the ansi theme uses the terminal's
# own 16 colours, the ones Margin draws best).
export BAT_THEME=ansi BAT_PAGER='less -R'
export TZ=WAT-1
export http_proxy=http://` + proxyAddr + ` https_proxy=http://` + proxyAddr + `
export HTTP_PROXY=$http_proxy HTTPS_PROXY=$https_proxy no_proxy=localhost,127.0.0.1
`,
	"/etc/resolv.conf": "nameserver 1.1.1.1\nnameserver 8.8.8.8\n",
}

// updateScript is update.sh: "update" in the Terminal tab gets, builds and installs the
// latest margin-init on the tablet itself.
//
//go:embed update.sh
var updateScript []byte

// cbrunScript is /usr/local/bin/cbrun: "cbrun N" runs Clipboard command N (Margin writes it
// to /tmp/margin-cb/N.sh when it's tapped), shows its output, and sends the output to GitHub
// (margin-init cbsend), so an AI can read it.
const cbrunScript = `#!/bin/sh
d=/tmp/margin-cb
b=$d/$1
[ -f "$b.sh" ] || { echo "cbrun: no Clipboard command $1"; exit 1; }
printf '\033[90m%s\033[0m\n' "$(sed 's/^/$ /' "$b.sh")"
# Ctrl-C stops the command but not cbrun: what it printed until then is still sent.
trap 'echo 130 >"$b.code"; echo "(stopped with Ctrl-C)" >>"$b.out"' INT
{ sh "$b.sh"; echo $? >"$b.code"; } 2>&1 | tee -i "$b.out"
trap - INT
exec /proc/1/root` + marginHome + `/condor-init cbsend "$b"
`

const claudeWrapper = "#!/bin/sh\nexec /proc/1/root" + marginHome + "/condor-init claude \"$@\"\n"

// publishWrapper is margin-publish: Claude Code (the Claude tab with an account) publishes
// fixes with it, as the API-key Claude does with its publish_to_github tool.
// bridgeWrapper is margin-bridge: Claude Code on the tablet takes orders from the results repo
// (bridge_linux.go).
const bridgeWrapper = "#!/bin/sh\nexec /proc/1/root" + marginHome + "/condor-init bridge \"$@\"\n"

const publishWrapper = "#!/bin/sh\nexec /proc/1/root" + marginHome + "/condor-init publish \"$@\"\n"

// configureAlpine writes alpineConfig and points apk at plain-http mirrors (packages are
// signed, so http is safe, and a plain proxy request is simpler than a CONNECT tunnel).
func configureAlpine() {
	for p, content := range alpineConfig {
		os.WriteFile(alpineRoot+p, []byte(content), 0o644)
	}
	os.Remove(alpineRoot + "/etc/profile.d/condor.sh") // the same settings, before Margin was renamed
	os.MkdirAll(alpineRoot+"/usr/local/bin", 0o755)
	os.WriteFile(alpineRoot+"/usr/local/bin/wifi", []byte(wifiScript), 0o755)
	os.Chmod(alpineRoot+"/usr/local/bin/wifi", 0o755)
	// Margin updates itself. Without carriage returns: a Margin built on Windows can carry the
	// script with CRLF line endings, and "#!/bin/sh\r" made the shell say "update: not found".
	os.WriteFile(alpineRoot+"/usr/local/bin/update", bytes.ReplaceAll(updateScript, []byte("\r"), nil), 0o755)
	os.Chmod(alpineRoot+"/usr/local/bin/update", 0o755)
	// "claude" in Alpine's shell (over ssh, say) is the Terminal's Claude tab: margin-init
	// itself, reached through init's root (the real /data/condor seen from the chroot).
	os.WriteFile(alpineRoot+"/usr/local/bin/claude", []byte(claudeWrapper), 0o755)
	os.Chmod(alpineRoot+"/usr/local/bin/claude", 0o755)
	os.WriteFile(alpineRoot+"/usr/local/bin/speedtest", []byte(speedtestScript), 0o755)
	os.Chmod(alpineRoot+"/usr/local/bin/speedtest", 0o755)
	os.WriteFile(alpineRoot+"/usr/local/bin/cbrun", []byte(cbrunScript), 0o755)
	os.Chmod(alpineRoot+"/usr/local/bin/cbrun", 0o755)
	os.WriteFile(alpineRoot+"/usr/local/bin/margin-bridge", []byte(bridgeWrapper), 0o755)
	os.Chmod(alpineRoot+"/usr/local/bin/margin-bridge", 0o755)
	os.WriteFile(alpineRoot+"/usr/local/bin/margin-publish", []byte(publishWrapper), 0o755)
	os.Chmod(alpineRoot+"/usr/local/bin/margin-publish", 0o755)
	repos := alpineRoot + "/etc/apk/repositories"
	if b, err := os.ReadFile(repos); err == nil {
		os.WriteFile(repos, []byte(strings.ReplaceAll(string(b), "https://", "http://")), 0o644)
	}
}

// alpineBoot prepares Alpine at startup (config, mounts) and reconnects to the saved Wi-Fi
// network, so the tablet is online without the PC.
func alpineBoot() {
	if !alpineInstalled() {
		return
	}
	configureAlpine()
	if err := alpineMounts(); err != nil {
		log.Printf("alpine mounts: %v", err)
		return
	}
	if err := runInAlpine("/usr/local/bin/wifi", "boot"); err != nil {
		log.Printf("wifi boot: %v", err)
	}
	log.Printf("wifi boot done")
	syncClock()
	startSSHD()
	// The code `update` downloaded, as a starting point for the Claude tab's fixes (claude_github.go),
	// when an older update.sh (which didn't record one) fetched it.
	if src := alpineRoot + marginSrc; fileExists(src+"/os/margin-init") && !fileExists(src+"/"+manifestName) {
		if err := writeManifest(src); err != nil {
			log.Printf("manifest of %s: %v", src, err)
		}
	}
}

// startSSHD starts Alpine's SSH server if it's installed (margin ssh setup installs it).
// Root logs in with a key only (Alpine's default PermitRootLogin prohibit-password).
func startSSHD() {
	if _, err := os.Stat(alpineRoot + "/usr/sbin/sshd"); err != nil {
		return
	}
	if err := runInAlpine("/bin/sh", "-c", sshdStart); err != nil {
		log.Printf("sshd: %v", err)
		return
	}
	log.Printf("sshd started")
}

// sshdStart makes host keys on first use and starts sshd unless it's already running.
const sshdStart = "ssh-keygen -A >/dev/null 2>&1; pgrep -x sshd >/dev/null || /usr/sbin/sshd"

// syncClock sets the real time from the internet (busybox ntpd, one shot). The tablet has no
// clock battery, so without this the time is only roughly right (see fixClock).
func syncClock() {
	for try := 1; try <= 3; try++ {
		if err := runInAlpine("/bin/sh", "-c", "ntpd -n -q -p pool.ntp.org"); err == nil {
			log.Printf("clock set from pool.ntp.org: %s", time.Now().UTC().Format(time.RFC3339))
			return
		}
		time.Sleep(time.Duration(try) * 10 * time.Second)
	}
	log.Printf("ntp: no answer; clock stays approximate")
}

// speedtestScript is /usr/local/bin/speedtest (the "speed" shortcut): download and upload
// speed straight over Wi-Fi, with Cloudflare's speed test files.
const speedtestScript = `#!/bin/sh
command -v curl >/dev/null || apk add curl >/dev/null
echo "testing download (25 MB)..."
d=$(curl -s --noproxy '*' -o /dev/null -w '%{speed_download}' -m 30 'https://speed.cloudflare.com/__down?bytes=25000000')
echo "testing upload (5 MB)..."
u=$(head -c 5000000 /dev/zero | curl -s --noproxy '*' -o /dev/null -w '%{speed_upload}' -m 30 --data-binary @- https://speed.cloudflare.com/__up)
p=$(curl -s --noproxy '*' -o /dev/null -w '%{time_connect}' -m 10 https://speed.cloudflare.com/)
awk -v d="${d:-0}" -v u="${u:-0}" -v p="${p:-0}" 'BEGIN{printf "download %.1f Mbit/s\nupload   %.1f Mbit/s\nping     %.0f ms\n", d*8/1e6, u*8/1e6, p*1000}'
`
