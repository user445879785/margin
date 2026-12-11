package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// `margin-init ytopen <id> [seconds]`: opens a YouTube video in Margin's player as a tap would,
// waits for its first picture, prints the open's timeline (videoOpenedLog), closes it after
// [seconds] (default 5). For timing opens from the Claude bridge, where nobody taps.
// Margin looks for ytopen.req in its folder twice a second (ytOpenWatch).

func ytOpenDir() string {
	if _, err := os.Stat(marginHome); err != nil {
		if _, err := os.Stat("/proc/1/root" + marginHome); err == nil {
			return "/proc/1/root" + marginHome // run from Alpine
		}
	}
	return marginHome
}

func runYtOpen(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: margin-init ytopen <video id> [seconds to play]")
		return 2
	}
	secs := 5
	if len(args) > 1 {
		secs, _ = strconv.Atoi(args[1])
	}
	dir := ytOpenDir()
	out := filepath.Join(dir, "ytopen.out")
	os.Remove(out)
	if err := os.WriteFile(filepath.Join(dir, "ytopen.req"), []byte(args[0]), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	t0 := time.Now()
	for time.Since(t0) < 120*time.Second {
		if b, err := os.ReadFile(out); err == nil {
			fmt.Println(strings.TrimSpace(string(b)))
			time.Sleep(time.Duration(secs) * time.Second)
			os.WriteFile(filepath.Join(dir, "ytopen.close"), nil, 0o644)
			return 0
		}
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Println("no first picture in 120 s (is Margin running? see init.log)")
	os.WriteFile(filepath.Join(dir, "ytopen.close"), nil, 0o644)
	return 1
}

var ytOpenWant string // the video ytopen asked for (its line goes to ytopen.out)

// ytOpenDone writes the open's timeline for `margin-init ytopen`, when it asked for this video.
func ytOpenDone(itemID, line string) {
	if ytOpenWant == "" || "yt:"+ytOpenWant != itemID {
		return
	}
	ytOpenWant = ""
	os.WriteFile(filepath.Join(marginHome, "ytopen.out"), []byte(line+"\n"), 0o644)
}

// ytOpenWatch takes ytopen's requests. Runs for Margin's life.
func (c *console) ytOpenWatch() {
	req, cls := filepath.Join(marginHome, "ytopen.req"), filepath.Join(marginHome, "ytopen.close")
	for range time.Tick(500 * time.Millisecond) {
		if b, err := os.ReadFile(req); err == nil {
			os.Remove(req)
			id := strings.TrimSpace(string(b))
			log.Printf("youtube: ytopen asks for %s", id)
			drawMu.Lock()
			ytOpenWant = id
			v := ytVideo{ID: id}
			ytInfoMu.Lock()
			if in := ytInfoCache[id]; in != nil {
				v = in.ytVideo
			}
			ytInfoMu.Unlock()
			c.ytPlay(v, 0)
			drawMu.Unlock()
		}
		if _, err := os.Stat(cls); err == nil {
			os.Remove(cls)
			drawMu.Lock()
			if c.vid != nil {
				c.closeVideo()
			}
			drawMu.Unlock()
		}
	}
}
