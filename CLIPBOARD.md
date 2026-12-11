# Clipboard

Commands to type on the tablet. Open **Terminal > Clipboard** (over the keyboard), tap one,
check it, then press return. Margin fetches this file from GitHub each time the Clipboard opens.

For whoever adds commands (people and AI models, see CLAUDE.md): newest first; each one is a
`## title` line followed by a fenced block. Keep titles short and plain. Open the fence with
` ```send ` instead of ` ``` ` when you need to see the output: the tablet then runs it through
`cbrun`, which sends the output to the private repo user445879785/margin-results.

## Wi-Fi: fix DNS and run update again
```
wifi boot; sleep 8; gw=$(ip route | awk '/^default/{print $3; exit}'); printf 'nameserver %s\nnameserver 1.1.1.1\nnameserver 8.8.8.8\n' "$gw" > /etc/resolv.conf; nslookup codeload.github.com && update
```

## Wi-Fi: why update can't reach GitHub
```send
gw=$(ip route | awk '/^default/{print $3; exit}'); echo "router: $gw"; wifi status; cat /etc/resolv.conf; ping -c2 -W3 "$gw"; ping -c2 -W3 1.1.1.1; nslookup codeload.github.com 1.1.1.1; nslookup codeload.github.com "$gw"
```

## Claude bridge: turn it on again
```
margin-bridge on
```

## YouTube: test comments, likes and channel dates
```send
/proc/1/root/data/condor/condor-init ytsocial dQw4w9WgXcQ UCuAXFkgsw1L7xaCfnd5JJOw 2>&1 | tail -20
```

## Install today's fixes now
```
update --force
```

## Bluetooth: what Android logged when the earbuds were routed
```send
chroot /proc/1/root /system/bin/logcat -d -v time AudioPolicyManagerBase:V AudioPolicyManagerALSA:V AudioPolicyService:V AudioFlinger:V AudioSystem:V *:S 2>&1 | grep -v "power manager" | grep -v "getOutput" | tail -40
```

## Bluetooth: where does the sound go (return, then play a video within 40 s)
```send
sleep 40; chroot /proc/1/root /system/bin/dumpsys media.audio_policy 2>&1 | grep -iE "a2dp|output|device|Strategy" | head -40; chroot /proc/1/root /system/bin/logcat -d -v time 2>&1 | grep -iE "a2dp|AudioPolicy|AudioFlinger|bluetooth" | tail -25
```

## Bluetooth: find Android's sound-route call
```send
grep "AudioSystem" /proc/1/root/data/condor/init.log | tail -3; strings /system/lib/libmedia.so | grep -i "setDeviceConnectionState"
```

## Bluetooth: why YouTube skips the earbuds (play a video first)
```send
grep -E "playbox: (on the|picture)|bt:|hw" /proc/1/root/data/condor/init.log | tail -40
```

## Bluetooth: pair and connect the Soundcore earbuds (run update first)
```send
/proc/1/root/data/condor/condor-init bt connect soundcore
```

## Bluetooth: scan for devices (run update first)
```send
/proc/1/root/data/condor/condor-init bt scan 20
```

## Word: install or update the promise tracker, then open it
```
apk add python3 curl && (curl -fsSL https://raw.githubusercontent.com/user445879785/margin/main/apps/word/word.py -o /tmp/word.new || curl -fsSL -H 'Accept: application/vnd.github.raw' https://api.github.com/repos/user445879785/margin/contents/apps/word/word.py -o /tmp/word.new) && install -m 755 /tmp/word.new /usr/local/bin/word && word
```

## Claude bridge: start by itself after every restart (run update first)
```
margin-bridge on
```

## Claude bridge: see what it's doing (Ctrl-C leaves, it keeps running)
```
margin-bridge log
```

## Soma: food and habits, tablet vs phone
```send
/proc/1/root/data/condor/condor-init soma-check food
```

## Playbox: spinner pace and peers that send nothing
```send
L=/proc/1/root/data/condor/init.log
grep -E "playbox: (spinner|.*nothing received|.*nothing sent|.*next source|.*file [0-9]+ of)|margin-init starting" $L | tail -40
echo "--- the last stuck torrent, as the library saw it"
head -c 6000 /proc/1/root/data/condor/playbox/torrent-status.txt 2>/dev/null || echo "none written yet"
```

## Video chip: what Android has for it
```send
S=/proc/1/root/system
grep -m1 "model name" /proc/cpuinfo
echo "--- video decoding libraries"
ls -l $S/lib/libva* $S/lib/dri $S/lib/libmix* $S/lib/libOMX* $S/lib/libwrs_omx* $S/lib/libpvr* $S/lib/libvxd* 2>&1 | head -40
ls $S/lib | grep -i -E "va|omx|mix|vxd|vsp|asf|mfx|stagefright" | head -40
echo "--- programs"
ls -l $S/bin/stagefright $S/bin/vainfo $S/bin/*omx* 2>&1
echo "--- OMX components"
cat $S/etc/media_codecs.xml 2>&1 | grep -i -E "decoder|name=" | head -30
cat $S/etc/wrs_omxil_components.list 2>&1 | head -20
echo "--- devices"
ls -l /dev/dri /dev/pvrsrvkm /dev/vxd* 2>&1; grep -i -E "drm|pvr|vxd|topaz|msvdx" /proc/devices /proc/modules
```

## Playbox: slow picture, sound, slow taps
```send
L=/proc/1/root/data/condor/init.log
grep -E "playbox: (picture|.*frames late|lighter|.*taking sound|.*chip|.*held by|sound|.*media server)|touch: (pressed|tap)|slow page|GPU: row|margin-init starting" $L | tail -60
echo "--- sound output chosen: $(cat /proc/1/root/data/condor/sounddev 2>/dev/null || echo automatic)"
cat /proc/asound/pcm
echo "--- who has the sound chip open"
for p in /proc/[0-9]*; do ls -l $p/fd 2>/dev/null | grep -q snd/pcm && echo "$p $(tr '\0' ' ' < $p/cmdline)"; done
echo "--- fast ffmpeg: $(ls /opt/ffmpeg/ok >/dev/null 2>&1 && echo yes || echo no) · GPU drawing: $(ls /proc/1/root/data/condor/gpu >/dev/null 2>&1 && echo on || echo off)"
uptime; free -m
```

## Playbox: why Torrentio and Knightcrawler won't install
```send
UA="margin-books/1.0 (Condor TRA-901G tablet reader)"
for u in https://torrentio.strem.fun/manifest.json https://knightcrawler.elfhosted.com/manifest.json; do
  echo "--- $u, as Margin asks"
  curl -s -m 30 -A "$UA" -o /tmp/man.json -w "HTTP %{http_code} · %{time_total}s · type %{content_type}\n" $u
  head -c 200 /tmp/man.json; echo
  echo "--- same, following redirects"
  curl -s -L -m 30 -A "$UA" -o /tmp/man.json -w "HTTP %{http_code} · ended at %{url_effective}\n" $u
  head -c 200 /tmp/man.json; echo
done
echo "--- Margin's log"
grep -E "playbox: (installing|add-on)|proxy:" /proc/1/root/data/condor/init.log | tail -12
```

## Playbox: why video stops after the sound error
```send
L=/proc/1/root/data/condor/init.log
grep -E "playbox:|sound card|flush:" $L | tail -40
echo "--- programs still holding the sound (stat D = stuck in the driver)"
ps -o pid,stat,args | grep -E "aplay|ffmpeg|alsa" | grep -v grep
echo "--- sound chip"
cat /proc/asound/card4/pcm0p/sub0/status 2>&1
cat /proc/asound/card4/pcm0p/sub0/hw_params 2>&1
```

## Covers: kept Home rows and covers read ahead
```send
L=/proc/1/root/data/condor/init.log
grep -E "home: |store: cover" $L | tail -20
ls -la /proc/1/root/data/condor/home-lists.json
echo "covers on the tablet: $(ls /proc/1/root/data/condor/covers/s | wc -l) scaled, $(ls /proc/1/root/data/condor/covers | grep -c none) without a cover"
```

## Soma: add the Campus France plan
```send
/proc/1/root/data/condor/condor-init soma-plan "Campus France" 2026-11-30 <<'EOF'
2026-10-31 | Documents | Create / open Études en France account |
2026-11-01 | Documents | Scan every document |
2026-11-02 | Documents | Translations at the sworn translator | waiting:translator
2026-11-02 | Documents | Work certificate from the design office | waiting:employer
2026-11-03 | Documents | Shortlist 12-15 programmes |
2026-11-04 | TCF | Upload TCF convocation |
2026-11-09 | TCF | TCF exam | milestone
2026-11-12 | Platform | Enter education + experience |
2026-11-14 | Platform | Final programme choices |
2026-11-15 | Platform | CV + study project |
2026-11-16 | Platform | Explanatory letter for the 2025 gap |
2026-11-20 | Letters | Upload translations |
2026-11-23 | Letters | All motivation letters |
2026-11-26 | Submit | Full proofread |
2026-11-27 | Submit | Submit, pay, book appointment | milestone
           | After | Add TCF results |
2027-03-15 | After | Campus France interview (deadline) | milestone
EOF
```

## Time: yesterday's hours, tablet vs Soma's sync
```send
/proc/1/root/data/condor/condor-init soma-check
```

## Slow or frozen: what Margin wrote
```send
L=/proc/1/root/data/condor/init.log
grep -n -E "margin-init starting|panic|fatal error|out of memory|slow page|soma:|memory:|views:" $L | tail -60
echo "--- last lines"
tail -25 $L
echo "--- memory"
grep -E "MemTotal|MemFree|MemAvailable|^Cached" /proc/meminfo
P=$(pidof condor-init); [ -n "$P" ] && grep -E "VmRSS|VmPeak" /proc/$P/status
```

## Update Margin from GitHub
```
update
```
