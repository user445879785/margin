# Clipboard

Commands to type on the tablet. Open **Terminal > Clipboard** (over the keyboard), tap one,
check it, then press return. Margin fetches this file from GitHub each time the Clipboard opens.

For whoever adds commands (people and AI models, see CLAUDE.md): newest first; each one is a
`## title` line followed by a fenced block. Keep titles short and plain. Open the fence with
` ```send ` instead of ` ``` ` when you need to see the output: the tablet then runs it through
`cbrun`, which sends the output to the private repo user445879785/margin-results.

## YouTube: why it doesn't load
```send
echo "--- tools"; which python3 qjs; python3 --version 2>&1; ls /usr/local/lib/margin-ytdlp 2>&1 | head -3
python3 /usr/local/lib/margin-ytdlp/__main__.py --version 2>&1 | tail -2
echo "--- web API search"
curl -s -m 20 -o /tmp/yt.json -w "HTTP %{http_code} %{time_total}s %{size_download} bytes\n" -x http://127.0.0.1:3128 -H "Content-Type: application/json" -d '{"context":{"client":{"clientName":"WEB","clientVersion":"2.20251120.01.00","hl":"en","gl":"US"}},"query":"go tutorial","params":"EgIQAQ=="}' "https://www.youtube.com/youtubei/v1/search?prettyPrint=false"
grep -o '"videoId":"[^"]*"' /tmp/yt.json | head -3
echo "--- suggestions"; curl -s -m 10 -x http://127.0.0.1:3128 "https://suggestqueries-clients6.youtube.com/complete/search?client=youtube&ds=yt&q=go" | head -c 300; echo
echo "--- init.log"; grep -i -E "youtube|yt-dlp|podcasts" /proc/1/root/data/condor/init.log | tail -25
```

## Soma: food and habits, tablet vs phone
```send
/proc/1/root/data/condor/condor-init soma-check food
```

## Video chip: play a 1080p test film the Android way
```send
cd /root
[ -s bbb1080.mp4 ] || curl -L -s -m 120 -o bbb1080.mp4 https://test-videos.co.uk/vids/bigbuckbunny/mp4/h264/1080/Big_Buck_Bunny_1080_10s_10MB.mp4
F=/root/bbb1080.mp4
[ -s $F ] || F=$(ls /proc/1/root/data/media/0/Movies/*.mp4 2>/dev/null | head -1)
ls -l $F
/proc/1/root/data/condor/condor-init hwplay $F 15
echo "--- Android's log"
chroot /proc/1/root /system/bin/logcat -d -v brief -t 120 2>&1 | grep -i -E "marginplay|MediaPlayer|AwesomePlayer|OMX|stagefright|Audio|SurfaceFlinger|va|error|fail|denied" | tail -60
ls -lt /proc/1/root/data/tombstones 2>&1 | head -3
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
