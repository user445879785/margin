package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The library's status report, read for a real seeder: before the stream is read it has a
// connected peer; after, that peer has let us in and sent data.
func TestPeerDiagFromRealReport(t *testing.T) {
	testEngine(t)
	src, seeder, data := seedFilm(t)
	j, err := engine.start(src, false, "", metaItem{ID: "tt1254207", Type: "movie", Name: "Big Buck Bunny"})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.stopPlay(j)
	// Read the report over and over while the seeder connects and sends (once all is here the
	// connection ends): the peer has to show as connected, letting us in, and sending.
	var best peerDiag
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			d := torrentPeerDiag(j.hash)
			best.ok = best.ok || d.ok
			best.peers, best.letIn, best.sent = max(best.peers, d.peers), max(best.letIn, d.letIn), max(best.sent, d.sent)
			if best.letIn > 0 && best.sent > 0 {
				return
			}
			time.Sleep(200 * time.Microsecond)
		}
	}()
	time.Sleep(20 * time.Millisecond)
	j.t.AddClientPeer(seeder)
	waitState(t, j, "ready", 20*time.Second)
	u, err := engine.streamURL(j, "", "")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if len(got) != len(data) {
		t.Fatalf("streamed %d of %d bytes", len(got), len(data))
	}
	<-done
	if !best.ok || best.peers < 1 || best.letIn < 1 || best.sent < 1 {
		t.Fatalf("best diag %+v", best)
	}
}

func TestPeerLines(t *testing.T) {
	st := tstatus{Peers: 5, Seeds: 5, All: 40, Diag: peerDiag{ok: true, peers: 5}}
	if w := waitingLine(st); !strings.Contains(w, "no peer has let us download") {
		t.Fatalf("waiting line %q", w)
	}
	if l := peersLine(st); !strings.Contains(l, "0 sending") {
		t.Fatalf("peers line %q", l)
	}
	st.Diag.letIn = 2
	if w := waitingLine(st); !strings.Contains(w, "2 peers let us download") {
		t.Fatalf("waiting line %q", w)
	}
	st.Got = 1
	if waitingLine(st) != "" {
		t.Fatal("a waiting line once data came")
	}
	if s := torrentSection("x\nInfohash: aa\nA\nInfohash: bb\nB", "aa"); s != "Infohash: aa\nA" {
		t.Fatalf("section %q", s)
	}
}
