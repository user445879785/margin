package main

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A stuck sound sets itself up again (2026-12-03, user: "no sound: the output stopped taking
// sound (stuck)", and picking another output in Settings made it play). Picking an output
// routed the chip again and started a fresh aplay; now the player does that itself, without
// losing a moment of sound: the stuck aplay goes, whatever else holds the chip (Android's media
// server come back, an aplay left from an earlier film) is stopped, the speaker route is set
// again, and a new aplay gets the sound from where it was last heard. Only after
// soundRecoveries tries does the film carry on silent.

var soundRecoveries = 2 // tries per film (tests change it)

// recoverSound replaces a stuck aplay; false if it couldn't (the film then goes on silent).
func (r *videoRun) recoverSound() bool {
	r.mu.Lock()
	if r.killed || r.aplay == nil || r.recoverTries >= soundRecoveries {
		r.mu.Unlock()
		return false
	}
	r.recoverTries++
	try := r.recoverTries
	heard := r.heardLocked()
	r.pauseClock = float64(heard) / audioBytesSec
	r.written.Store(heard) // what wasn't heard is sent again to the next aplay, from the ring
	r.aplayGen++
	r.dropped, r.recovering = true, true
	ap, aw := r.aplay, r.aplayW
	r.aplay, r.aplayW = nil, nil
	r.mu.Unlock()
	if ap.Process != nil {
		ap.Process.Kill()
	}
	aw.Close() // the blocked write returns
	log.Printf("playbox: %s stopped taking sound: setting the chip up again (try %d of %d)", soundDev(), try, soundRecoveries)
	resetSoundChip()

	r.mu.Lock()
	defer r.mu.Unlock()
	r.recovering = false
	defer r.cond.Broadcast()
	if r.killed || r.paused {
		return true // paused: playing opens a new aplay (setPaused)
	}
	r.dropped = false
	if err := r.openAplayLocked(); err != nil {
		r.dropped = true
		log.Printf("playbox: sound didn't start again: %v", err)
		return false
	}
	r.writing.Store(0)
	return true
}

// resetSoundChip frees the sound chip from whatever else holds it and sets its route again.
func resetSoundChip() {
	card := soundCardNo()
	if d := currentSoundDev(); d != "" && d != soundHeadphones {
		card = strings.Split(d, ",")[0]
	}
	for pid, name := range soundHolders(card) {
		base := filepath.Base(name)
		log.Printf("playbox: the sound chip is held by %s (pid %d)", name, pid)
		switch {
		case base == "mediaserver" && hwMediaUsers.Load() > 0:
			log.Printf("playbox: left Android's media server running (earbuds or the video chip use it)")
		case base == "mediaserver":
			stopMediaServer()
		case strings.Contains(base, "aplay"):
			if p, err := os.FindProcess(pid); err == nil {
				p.Kill()
			}
		}
	}
	for i := 0; i < 15 && len(soundHolders(card)) > 0; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if card == soundCardNo() && cloverviewCard() {
		if err := routeCloverview(card, currentSoundDev() == soundHeadphones); err != nil {
			log.Printf("playbox: sound route on card %s: %v", card, err)
		}
	}
}

// soundHolders lists the processes with a playback device of card open (pid → program).
func soundHolders(card string) map[int]string {
	prefix := "/dev/snd/pcmC" + card + "D"
	out := map[int]string{}
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		fds, err := os.ReadDir("/proc/" + e.Name() + "/fd")
		if err != nil {
			continue
		}
		for _, fd := range fds {
			l, err := os.Readlink("/proc/" + e.Name() + "/fd/" + fd.Name())
			if err == nil && strings.HasPrefix(l, prefix) && strings.HasSuffix(l, "p") {
				b, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline")
				name, _, _ := strings.Cut(string(b), "\x00")
				if name == "" {
					name = "?"
				}
				out[pid] = name
				break
			}
		}
	}
	return out
}

func (r *videoRun) isPaused() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.paused
}
