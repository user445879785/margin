package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	pp "github.com/anacrolix/torrent/peer_protocol"
)

// Why connected peers send nothing (2026-12-03, user: "5 seeders is showing but it's not
// downloading anything after 30 s"). A seeder that is connected still decides whom it sends to:
// until it "unchokes" us, we can't ask it for a single piece, and a busy seeder can keep a new
// peer waiting a long time (the tablet can't be reached from outside either, so only the
// peers it dials itself count). The library keeps that state private, but its status report
// knows it per peer; peerTrack follows it through the client's callbacks, the loading screen says it, and a source
// that sends nothing for a while is swapped for the next one (videoPrepare, stallAfter).

// peerDiag is what the connected peers are doing for a torrent.
type peerDiag struct {
	ok    bool // the client's callbacks are counting (peerTrack)
	peers int  // connections that finished their handshake
	letIn int  // that unchoked us: we may ask them for pieces
	sent  int  // that sent us at least one useful piece of data
}

// peerTrack follows every peer connection through the client's callbacks (peerCallbacks):
// whether it lets us download and whether it has sent anything. The library keeps that state
// private (its status report has it, but reading that report races inside the library).
var peerTrack = struct {
	sync.Mutex
	m map[*torrent.Peer]*peerState
}{m: map[*torrent.Peer]*peerState{}}

type peerState struct {
	hash        string
	letIn, sent bool
}

// peerCallbacks adds peerTrack's counting to a client's configuration.
func peerCallbacks(cfg *torrent.ClientConfig) {
	cb := &cfg.Callbacks
	cb.PeerConnAdded = append(cb.PeerConnAdded, func(pc *torrent.PeerConn) {
		t := pc.Torrent()
		if t == nil {
			return
		}
		h := t.InfoHash().HexString()
		peerTrack.Lock()
		peerTrack.m[&pc.Peer] = &peerState{hash: h}
		peerTrack.Unlock()
	})
	prev := cb.ReadMessage
	cb.ReadMessage = func(pc *torrent.PeerConn, msg *pp.Message) {
		if prev != nil {
			prev(pc, msg)
		}
		if msg.Type != pp.Choke && msg.Type != pp.Unchoke {
			return
		}
		peerTrack.Lock()
		if ps := peerTrack.m[&pc.Peer]; ps != nil {
			ps.letIn = msg.Type == pp.Unchoke
		}
		peerTrack.Unlock()
	}
	cb.ReceivedUsefulData = append(cb.ReceivedUsefulData, func(ev torrent.ReceivedUsefulDataEvent) {
		peerTrack.Lock()
		if ps := peerTrack.m[ev.Peer]; ps != nil {
			ps.sent = true
		}
		peerTrack.Unlock()
	})
	cb.PeerClosed = append(cb.PeerClosed, func(p *torrent.Peer) {
		peerTrack.Lock()
		delete(peerTrack.m, p)
		peerTrack.Unlock()
	})
}

// torrentPeerDiag counts the torrent hash's connected peers by what they do.
func torrentPeerDiag(hash string) peerDiag {
	d := peerDiag{ok: true}
	peerTrack.Lock()
	defer peerTrack.Unlock()
	for _, ps := range peerTrack.m {
		if ps.hash != hash {
			continue
		}
		d.peers++
		if ps.letIn {
			d.letIn++
		}
		if ps.sent {
			d.sent++
		}
	}
	return d
}

// torrentSection is the part of the client's status report about the torrent hash (from its
// "Infohash:" line to the next torrent's), for torrent-status.txt.
func torrentSection(report, hash string) string {
	i := strings.Index(report, "Infohash: "+hash)
	if i < 0 {
		return ""
	}
	rest := report[i+len("Infohash: "+hash):]
	if k := strings.Index(rest, "\nInfohash: "); k >= 0 {
		rest = rest[:k]
	}
	return "Infohash: " + hash + rest
}

// stallAfter: a source whose connected peers have sent nothing this long after its details
// came is swapped for the next one (when there is one).
var stallAfter = 40 * time.Second

// diagnosePeers runs from pollStatus every 2 s while a job waits for its first data: it keeps
// the peers' states for the screen and, once 30 s have gone by with nothing, writes the
// library's report to playbox/torrent-status.txt (once per job) and a line to init.log.
func (e *torrentEngine) diagnosePeers(j *tjob, st *tstatus) {
	e.mu.Lock()
	cl, ready, dumped := e.cl, j.readyAt, j.dumped
	e.mu.Unlock()
	d := torrentPeerDiag(j.hash)
	st.Diag = d
	if ready.IsZero() || time.Since(ready) < 30*time.Second || st.Got > 0 || dumped || cl == nil {
		return
	}
	e.mu.Lock()
	j.dumped = true
	e.mu.Unlock()
	// The library's whole report, once (its tracker part reads a timer without a lock: only
	// for this rare file, never per frame).
	var b bytes.Buffer
	cl.WriteStatus(&b)
	sec := torrentSection(b.String(), j.hash)
	log.Printf("playbox: %s: nothing received %v after its details: %d peers (%d seeders, %d known), %d let us download, %d sent",
		j.hash, time.Since(ready).Round(time.Second), st.Peers, st.Seeds, st.All, d.letIn, d.sent)
	head := fmt.Sprintf("%s\n%s, %v after its details\n\n", time.Now().Format("2006-01-02 15:04:05"), st.Name, time.Since(ready).Round(time.Second))
	os.MkdirAll(playboxDir, 0o755)
	os.WriteFile(filepath.Join(playboxDir, "torrent-status.txt"), []byte(head+sec), 0o644)
}

// peersLine is the loading screen's line about the peers.
func peersLine(st tstatus) string {
	s := fmt.Sprintf("%d connected · %d seeders · %d known", st.Peers, st.Seeds, st.All)
	if st.Diag.ok && st.Peers > 0 {
		s += fmt.Sprintf(" · %d sending", st.Diag.sent)
	}
	return s
}

// waitingLine says why nothing comes yet, when peers are connected but none lets us download.
func waitingLine(st tstatus) string {
	if !st.Diag.ok || st.Peers == 0 || st.Got > 0 {
		return ""
	}
	if st.Diag.letIn == 0 {
		return "Connected, but no peer has let us download yet"
	}
	return fmt.Sprintf("%d peers let us download · waiting for the first piece", st.Diag.letIn)
}

// probeOrNextSource reads the film's details (probeVideo); for a torrent whose peers send
// nothing for stallAfter after its details came, it gives up on that source and tries the next
// one in the list (as for a source with no peers), until one sends or none is left. j and url
// follow the source in use.
func (c *console) probeOrNextSource(v *videoPlayer, j **tjob, url *string) (*videoProbe, error) {
	skip := false // the source in use never found its details: straight to the next
	for {
		if *j == nil {
			return probeVideo(v.ctx, *url)
		}
		job := *j
		if !skip {
			p, err := c.probeWatched(v, job, *url)
			if err != errStalled {
				return p, err
			}
		}
		skip = false
		if v.ctx.Err() != nil {
			return nil, v.ctx.Err()
		}
		// The next source.
		drawMu.Lock()
		if c.vid != v || len(v.req.alts) == 0 {
			drawMu.Unlock()
			return nil, errors.New("none of the sources sent anything: try again later or another film")
		}
		next := v.req.alts[0]
		v.req.alts = v.req.alts[1:]
		drawMu.Unlock()
		log.Printf("playbox: %s: %d peers connected but nothing sent: trying the next source", job.hash, engine.shownStatus(job).Peers)
		nj, err := engine.start(next, false, "", v.req.item)
		if err != nil {
			log.Printf("playbox: next source: %v", err)
			skip = true
			continue
		}
		drawMu.Lock()
		if c.vid != v {
			drawMu.Unlock()
			engine.stopPlay(nj)
			return nil, context.Canceled
		}
		engine.stopPlay(job)
		*j, v.req.job, v.req.cur = nj, nj, next
		seeds := "seeders unknown"
		if n := next.seeders(); n >= 0 {
			seeds = groupDigits(n) + " seeders"
		}
		c.toastVideo("Nothing came from that source: trying " + next.quality() + " · " + seeds)
		drawMu.Unlock()
		found := false
		for t0 := time.Now(); v.ctx.Err() == nil && time.Since(t0) < 30*time.Second; time.Sleep(300 * time.Millisecond) {
			if st := engine.status(nj); st.State != "resolving" {
				found = st.State != "failed"
				break
			}
		}
		if v.ctx.Err() != nil {
			return nil, v.ctx.Err()
		}
		if !found {
			skip = true
			continue
		}
		u, err := engine.streamURL(nj, "", "")
		if err != nil {
			return nil, err
		}
		*url = u
	}
}

// errStalled: probeWatched gave up on a source that sent nothing.
var errStalled = errors.New("the source sent nothing")

// probeWatched is probeVideo on a torrent's stream, given up (errStalled) when its peers have
// sent nothing for stallAfter after its details came and another source is there to try.
func (c *console) probeWatched(v *videoPlayer, job *tjob, url string) (*videoProbe, error) {
	pctx, cancel := context.WithCancel(v.ctx)
	defer cancel()
	stalled := make(chan struct{})
	go func() {
		for {
			select {
			case <-pctx.Done():
				return
			case <-time.After(time.Second):
			}
			if engine.shownStatus(job).Got > 0 {
				return // it sends: wait as long as it takes
			}
			engine.mu.Lock()
			ready := job.readyAt
			engine.mu.Unlock()
			drawMu.Lock()
			alts := c.vid == v && len(v.req.alts) > 0
			drawMu.Unlock()
			if alts && !ready.IsZero() && time.Since(ready) > stallAfter {
				close(stalled)
				cancel()
				return
			}
		}
	}()
	p, err := probeVideo(pctx, url)
	select {
	case <-stalled:
		return nil, errStalled
	default:
		return p, err
	}
}
