// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package liveloc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const vectorsPath = "../../relay/vectors.json"

type vector struct {
	Secret  string  `json:"secret"`
	ID      string  `json:"id"`
	Nonce   string  `json:"nonce"`
	Message Message `json:"message"`
	Blob    string  `json:"blob"`
}

// The link's secret gives the same id and sealed bytes here as on the page
// (relay/relay_test.mjs opens the same file with relay/client/seal.js).
// The write token is not in the file: it is not a function of the secret.
// LIVELOC_WRITE_VECTORS=1 writes the file anew.
func TestTheSealedBytesAreFixed(t *testing.T) {
	if os.Getenv("LIVELOC_WRITE_VECTORS") == "1" {
		var out []vector
		for i, m := range []Message{
			{State: "wait", Until: 1797663600000},
			Fix(1, 40.7812345, -73.9665432, 12.4, time.UnixMilli(1797660000000), time.UnixMilli(1797663600000), 15),
			Fix(2, -33.8568, 151.2153, 1500, time.UnixMilli(1797660060000), time.UnixMilli(1797663600000), 60),
		} {
			secret := bytes.Repeat([]byte{byte(0x11 * (i + 1))}, 32)
			nonce := bytes.Repeat([]byte{byte(0xa0 + i)}, 12)
			s, err := FromSecret(secret)
			if err != nil {
				t.Fatal(err)
			}
			blob, err := s.seal(m, bytes.NewReader(nonce))
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, vector{Secret: hex.EncodeToString(secret), ID: s.ID, Nonce: hex.EncodeToString(nonce), Message: m, Blob: b64.EncodeToString(blob)})
		}
		data, _ := json.MarshalIndent(out, "", "\t")
		if err := os.WriteFile(vectorsPath, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var vectors []vector
	if err := json.Unmarshal(data, &vectors); err != nil || len(vectors) == 0 {
		t.Fatalf("no vectors: %v", err)
	}
	for _, v := range vectors {
		secret, _ := hex.DecodeString(v.Secret)
		nonce, _ := hex.DecodeString(v.Nonce)
		s, err := FromSecret(secret)
		if err != nil {
			t.Fatal(err)
		}
		if s.ID != v.ID || s.Write != "" {
			t.Fatal("share derivation differs from the vector")
		}
		blob, err := s.seal(v.Message, bytes.NewReader(nonce))
		if err != nil {
			t.Fatal(err)
		}
		if got := b64.EncodeToString(blob); got != v.Blob {
			t.Fatalf("sealed %+v as %s, want %s", v.Message, got, v.Blob)
		}
		opened, err := s.Open(blob)
		if err != nil || opened != v.Message {
			t.Fatalf("opened %+v, %v", opened, err)
		}
	}
}

// What the host stores says nothing: every blob is the same size, holds no
// coordinate, differs each time, and opens only with its own link.
func TestABlobGivesNothingAway(t *testing.T) {
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	other, _ := New()
	if s.ID == other.ID || s.Write == other.Write || bytes.Equal(s.Secret, other.Secret) {
		t.Fatal("two shares are alike")
	}
	if len(s.Secret)*8 < 128 || len(s.ID) != 22 {
		t.Fatalf("secret of %d bits, id %q", len(s.Secret)*8, s.ID)
	}
	fix := Fix(0, 40.7812345, -73.9665432, 12, time.Now(), time.Now().Add(time.Hour), 15)
	if _, err := s.Seal(fix); err == nil {
		t.Fatal("sealed a live position without a sequence")
	}
	fix.Seq = 1
	live, err := s.Seal(fix)
	if err != nil {
		t.Fatal(err)
	}
	wait, _ := s.Seal(Message{State: "wait", Until: fix.Until})
	again, _ := s.Seal(fix)
	if len(live) != BlobSize || len(wait) != BlobSize {
		t.Fatalf("blobs of %d and %d bytes, want %d", len(live), len(wait), BlobSize)
	}
	if bytes.Equal(live, again) {
		t.Fatal("the same position sealed to the same bytes twice")
	}
	for _, clear := range []string{"40.78", "73.96", "lat", "live"} {
		if bytes.Contains(live, []byte(clear)) {
			t.Fatalf("the blob holds %q in the clear", clear)
		}
	}
	if _, err := other.Open(live); err == nil {
		t.Fatal("another share's link opened the blob")
	}
	live[len(live)-1] ^= 1
	if _, err := s.Open(live); err == nil {
		t.Fatal("an altered blob opened")
	}
	// The link carries the secret in the fragment only, and reads back.
	link := s.Link("https://example.test/")
	if !strings.HasPrefix(link, "https://example.test/s#") || strings.Contains(strings.SplitN(link, "#", 2)[0], b64.EncodeToString(s.Secret)) {
		t.Fatal("invalid link or secret outside fragment")
	}
	origin, back, err := FromLink(link)
	if err != nil || origin != "https://example.test" || back.ID != s.ID || back.Write != "" {
		t.Fatal("link did not round-trip")
	}
	for _, bad := range []string{"https://example.test/s", "https://example.test/x#" + b64.EncodeToString(s.Secret), "nonsense", "https://example.test/s#short"} {
		if _, _, err := FromLink(bad); err == nil {
			t.Fatal("accepted malformed link")
		}
	}
}

// A link holder can read a position. They cannot publish one or delete the
// share: the write token is 32 fresh bytes, not HKDF(secret, ".../write").
func TestALinkDoesNotYieldAWriteToken(t *testing.T) {
	secret := bytes.Repeat([]byte{0x11}, 32)
	derived, err := hkdf.Key(sha256.New, secret, nil, info+"write", 32)
	if err != nil {
		t.Fatal(err)
	}
	fromSecret, err := FromSecret(secret)
	if err != nil {
		t.Fatal(err)
	}
	if fromSecret.Write != "" {
		t.Fatal("the secret yielded a write token")
	}
	made, err := New()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := b64.DecodeString(made.Write)
	if err != nil || len(raw) != 32 || made.Write == b64.EncodeToString(derived) {
		t.Fatal("a new share's write token is not an independent 32 bytes")
	}
	_, back, err := FromLink(made.Link("https://example.test"))
	if err != nil || back.ID != made.ID || back.Write != "" {
		t.Fatal("a link yielded a write token")
	}
}

// A fix at 0,0 is a position. omitempty would drop it and the page would
// treat the blob as not a position.
func TestALivePositionAtTheOriginIsStillAPosition(t *testing.T) {
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	m := Fix(1, 0, 0, 5, time.UnixMilli(1), time.UnixMilli(2), 15)
	blob, err := s.Seal(m)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := s.aead()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := aead.Open(nil, blob[1:13], blob[13:], []byte(s.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(plain, []byte(`"lat":0`)) || !bytes.Contains(plain, []byte(`"lon":0`)) {
		t.Fatalf("a position at 0,0 was omitted: %s", plain)
	}
	opened, err := s.Open(blob)
	if err != nil || opened != m {
		t.Fatalf("opened %+v, %v", opened, err)
	}
}

func TestACredentialStaysOnItsOrigin(t *testing.T) {
	if CredentialBound(ProductionOrigin) != nil {
		t.Fatal("the production origin was refused")
	}
	if CredentialBound("http://127.0.0.1:8787") != nil || CredentialBound("http://localhost:8787") != nil {
		t.Fatal("a loopback lab was refused")
	}
	for _, origin := range []string{"http://192.0.2.1", "http://evil.example", "https://relay.test/b", "https://user:pass@relay.test", "https://relay.test?x=1"} {
		if CredentialBound(origin) == nil {
			t.Fatalf("accepted %s", origin)
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- Relay{Origin: "http://192.0.2.1"}.Start(context.Background(), Share{ID: "aaaaaaaaaaaaaaaaaaaaaa"}, "k", time.Now().Add(time.Hour), []byte("x"))
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a share was started off its origin")
		}
	case <-time.After(10 * time.Second): // under the relay's own 15 s: a dial that waited would not be back
		t.Fatal("a refused origin waited on the network")
	}
}

func TestTheRelayDoesNotFollowARedirect(t *testing.T) {
	followed := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/landed") {
			followed = true
			w.WriteHeader(http.StatusCreated)
			return
		}
		http.Redirect(w, r, srv.URL+"/b/landed", http.StatusFound)
	}))
	defer srv.Close()
	err := Relay{Origin: srv.URL}.Start(context.Background(), Share{ID: "aaaaaaaaaaaaaaaaaaaaaa", Write: "not-a-secret-in-the-log"}, "create-key", time.Now().Add(time.Hour), []byte("x"))
	if err == nil {
		t.Fatal("a redirect was treated as a started share")
	}
	if followed {
		t.Fatal("the relay followed a redirect with the create key")
	}
}

// startRelay runs the relay's own code (relay/serve.mjs) on a loopback
// port. Node is a build requirement of this repository (README).
func startRelay(t *testing.T, createKey string) Relay {
	t.Helper()
	cmd := exec.Command("node", "../../relay/serve.mjs")
	cmd.Stdin = strings.NewReader(createKey)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("the relay needs node: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	origin, ok := strings.CutPrefix(strings.TrimSpace(line), "listening ")
	if err != nil || !ok {
		t.Fatalf("the relay said %q: %v", line, err)
	}
	return Relay{Origin: origin}
}

func raw(t *testing.T, method, url string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	res.Header.Del("Date")
	return res.StatusCode, string(body), res.Header
}

// A recorded track goes through the relay as the phone will send it: the
// link opens each position in turn, the host never holds a coordinate, a
// stop takes the share off the host at once, and afterwards the host
// answers for it exactly as for a share that never was.
func TestARecordedTrackThroughTheRelay(t *testing.T) {
	createKey := hex.EncodeToString(mustNew(t).Secret)
	relay := startRelay(t, createKey)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := (Relay{Origin: relay.Origin}).Start(ctx, mustNew(t), "not-the-key", time.Now().Add(time.Minute), []byte{1}); err == nil {
		t.Fatal("a share started without the owner's key")
	}

	track := []Point{{40.7711, -73.9742, 8, 0, 0}, {40.7722, -73.9731, 9, 1, 0}, {40.7733, -73.9720, 25, 1, 130}}
	links := make(chan string, 1)
	replayCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- Replay(replayCtx, relay, createKey, track, time.Minute, 10, false, func(link string) { links <- link })
	}()
	var link string
	select {
	case link = <-links:
	case err := <-done:
		t.Fatalf("the replay ended before it started: %v", err)
	}
	origin, share, err := FromLink(link)
	if err != nil || origin != relay.Origin {
		t.Fatal("replay returned an invalid link")
	}
	seen := map[float64]bool{}
	deadline := time.Now().Add(2 * time.Minute)
	for len(seen) < len(track) && time.Now().Before(deadline) {
		blob, err := relay.Get(ctx, share.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, clear := range []string{"40.77", "73.97"} {
			if bytes.Contains(blob, []byte(clear)) {
				t.Fatalf("the host holds %q in the clear", clear)
			}
		}
		m, err := share.Open(blob)
		if err != nil {
			t.Fatal(err)
		}
		if m.State == "live" {
			seen[m.Lat] = true
			every := 15 // what a track that does not say means
			if m.Lat == track[2].Lat {
				every = track[2].Every
			}
			if m.Seq != uint64(len(seen)) || m.Every != every || m.Until <= m.At {
				t.Fatalf("message %+v", m)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(seen) != len(track) {
		t.Fatalf("the link showed %d of %d positions", len(seen), len(track))
	}
	// The write token alone is not enough to read, and a stranger's token
	// changes nothing.
	if err := relay.Put(ctx, mustNew(t), []byte{1}); !errors.Is(err, ErrGone) {
		t.Fatalf("a stranger's write: %v", err)
	}
	// The owner stops: the share is off the host before the replay returns.
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("replay ended with %v", err)
	}
	if _, err := relay.Get(ctx, share.ID); !errors.Is(err, ErrGone) {
		t.Fatalf("a stopped share is still served: %v", err)
	}
	if err := relay.Put(ctx, share, []byte{1}); !errors.Is(err, ErrGone) {
		t.Fatalf("a stopped share took a position: %v", err)
	}
	stoppedStatus, stoppedBody, stoppedHeader := raw(t, "GET", relay.Origin+"/b/"+share.ID)
	neverStatus, neverBody, neverHeader := raw(t, "GET", relay.Origin+"/b/"+mustNew(t).ID)
	if stoppedStatus != 404 || stoppedStatus != neverStatus || stoppedBody != neverBody || !sameHeader(stoppedHeader, neverHeader) {
		t.Fatalf("a stopped share answers %d %q %v, an unknown one %d %q %v", stoppedStatus, stoppedBody, stoppedHeader, neverStatus, neverBody, neverHeader)
	}
}

func TestReplayReportsUnconfirmedStop(t *testing.T) {
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer host.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := Replay(ctx, Relay{Origin: host.URL}, "unused", nil, time.Minute, 1, false, func(string) { cancel() })
	// The CLI treats cancellation as a successful exit.
	if err == nil || errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "stop unconfirmed") {
		t.Fatalf("failed stop was not reported: %v", err)
	}
}

func mustNew(t *testing.T) Share {
	t.Helper()
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sameHeader(a, b http.Header) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
