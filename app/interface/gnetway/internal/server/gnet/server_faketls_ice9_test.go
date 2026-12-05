package gnet

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/teamgram/teamgram-server/app/interface/gnetway/internal/server/gnet/faketls"

	"github.com/panjf2000/gnet/v2"
)

// tlsConn is the part of a gnet connection the fake-TLS front touches: what
// arrived, what was written on the loop, and what arrived from the fallback.
type tlsConn struct {
	gnet.Conn
	mu     sync.Mutex
	in     []byte
	out    bytes.Buffer
	async  bytes.Buffer
	closed bool
}

func (c *tlsConn) Peek(n int) ([]byte, error) {
	if n <= 0 || n > len(c.in) {
		return c.in, nil
	}
	return c.in[:n], nil
}

// Discard is gnet's: n <= 0 throws away everything buffered
// (connection_unix.go resetBuffer), which a caller with nothing to discard
// must not ask for.
func (c *tlsConn) Discard(n int) (int, error) {
	if n <= 0 || n > len(c.in) {
		dropped := len(c.in)
		c.in = nil
		return dropped, nil
	}
	c.in = c.in[n:]
	return n, nil
}
func (c *tlsConn) Next(n int) ([]byte, error) {
	if n <= 0 || n > len(c.in) {
		n = len(c.in)
	}
	out := c.in[:n]
	c.in = c.in[n:]
	return out, nil
}
func (c *tlsConn) Write(b []byte) (int, error) { return c.out.Write(b) }
func (c *tlsConn) InboundBuffered() int        { return len(c.in) }
func (c *tlsConn) String() string              { return "tls-test" }
func (c *tlsConn) AsyncWrite(b []byte, _ gnet.AsyncCallback) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.async.Write(b)
	return err
}
func (c *tlsConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return nil
}
func (c *tlsConn) OutboundBuffered() int     { return 0 }
func (c *tlsConn) EventLoop() gnet.EventLoop { return runAtOnce{} }

// runAtOnce is an event loop that runs what it is given there and then.
type runAtOnce struct{ gnet.EventLoop }

func (runAtOnce) Execute(ctx context.Context, task gnet.Runnable) error { return task.Run(ctx) }

func (c *tlsConn) asyncBytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.async.Bytes()...)
}

var testFakeTLSSecret = "ee000102030405060708090a0b0c0d0e0f696365392e7275"

func testFront(t *testing.T, fallback string) *fakeTLSFront {
	t.Helper()
	secret, err := faketls.ParseSecret(testFakeTLSSecret)
	if err != nil {
		t.Fatal(err)
	}
	return newFakeTLSFront(secret, fallback)
}

// testHello is a client's hello for this front's secret: a ClientHello record
// with ice9.ru as its server name, authenticated as the clients do.
func testHello(t *testing.T, key []byte) []byte {
	t.Helper()
	name := []byte("ice9.ru")
	sni := binary.BigEndian.AppendUint16(nil, uint16(len(name)+3))
	sni = append(append(sni, 0x00), byte(len(name)>>8), byte(len(name)))
	sni = append(sni, name...)
	extensions := append([]byte{0x00, 0x00}, binary.BigEndian.AppendUint16(nil, uint16(len(sni)))...)
	extensions = append(extensions, sni...)
	body := append([]byte{0x03, 0x03}, make([]byte, 32)...)
	sessionID := make([]byte, 32)
	_, _ = rand.Read(sessionID)
	body = append(append(body, 32), sessionID...)
	body = append(body, 0x00, 0x02, 0x13, 0x01, 0x01, 0x00)
	body = append(binary.BigEndian.AppendUint16(body, uint16(len(extensions))), extensions...)
	handshake := append([]byte{0x01, 0x00, byte(len(body) >> 8), byte(len(body))}, body...)
	record := append(binary.BigEndian.AppendUint16([]byte{0x16, 0x03, 0x01}, uint16(len(handshake))), handshake...)
	mac := hmac.New(sha256.New, key)
	mac.Write(record)
	digest := mac.Sum(nil)
	binary.LittleEndian.PutUint32(digest[28:], binary.LittleEndian.Uint32(digest[28:])^uint32(time.Now().Unix()))
	copy(record[11:43], digest)
	return record
}

func TestAHelloUnderOurSecretIsAnsweredOnTheMTProtoPort(t *testing.T) {
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, "")}
	key := s.fakeTLS.secret.ObfuscationKey()
	hello := testHello(t, key)
	ctx := newConnContext()
	c := &tlsConn{in: append([]byte(nil), hello...)}

	handled, action := s.fakeTLSIn(ctx, c)
	if !handled || action != gnet.None {
		t.Fatalf("handled %v, action %v", handled, action)
	}
	if ctx.fakeTLS == nil || ctx.fakeTLS.stream == nil {
		t.Fatal("the connection was not marked as fake TLS")
	}
	if len(c.in) != 0 {
		t.Fatalf("%d bytes of the hello are still waiting", len(c.in))
	}
	answer := c.out.Bytes()
	zeroed := append([]byte(nil), answer...)
	clear(zeroed[11:43])
	mac := hmac.New(sha256.New, key)
	mac.Write(hello[11:43])
	mac.Write(zeroed)
	if !hmac.Equal(mac.Sum(nil), answer[11:43]) {
		t.Fatal("the answer would fail the clients' hash check")
	}

	if got := ctx.tlsWrap([]byte{1, 2, 3}); !bytes.Equal(got, []byte{0x17, 0x03, 0x03, 0x00, 0x03, 1, 2, 3}) {
		t.Fatalf("an answer on a fake-TLS connection went out as % x", got)
	}
	if got := newConnContext().tlsWrap([]byte{1, 2, 3}); !bytes.Equal(got, []byte{1, 2, 3}) {
		t.Fatalf("an answer on a plain connection went out as % x", got)
	}

	again := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := s.fakeTLSIn(newConnContext(), again); !handled || action != gnet.Close {
		t.Fatalf("a replayed hello with no fallback: handled %v, action %v", handled, action)
	}
}

func TestAHelloNotOursGoesToTheRealSite(t *testing.T) {
	site, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	received := make(chan []byte, 1)
	go func() {
		peer, err := site.Accept()
		if err != nil {
			return
		}
		defer peer.Close()
		buf := make([]byte, 4096)
		n, _ := io.ReadAtLeast(peer, buf, 1)
		received <- buf[:n]
		_, _ = peer.Write([]byte("HTTP/1.1 200 OK\r\n\r\nice9"))
	}()

	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, site.Addr().String())}
	stranger := testHello(t, bytes.Repeat([]byte{0x42}, 16))
	ctx := newConnContext()
	c := &tlsConn{in: append([]byte(nil), stranger...)}
	handled, action := s.fakeTLSIn(ctx, c)
	if !handled || action != gnet.None {
		t.Fatalf("handled %v, action %v", handled, action)
	}
	if c.out.Len() != 0 {
		t.Fatal("a stranger was answered by the server itself")
	}
	select {
	case got := <-received:
		if !bytes.Equal(got, stranger) {
			t.Fatalf("the site got %d bytes, not the %d-byte hello", len(got), len(stranger))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the hello never reached the site")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !bytes.Contains(c.asyncBytes(), []byte("ice9")) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !bytes.Contains(c.asyncBytes(), []byte("HTTP/1.1 200 OK")) {
		t.Fatalf("the site's answer did not come back: %q", c.asyncBytes())
	}
	ctx.closeFakeTLS()
}

func TestOtherOpeningsAreLeftToTheOrdinaryTransports(t *testing.T) {
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, "")}
	// A plain obfuscated header that happens to begin like a TLS record but
	// whose handshake length does not agree with it.
	lookalike := append([]byte{0x16, 0x03, 0x01, 0x30, 0x00, 0x01, 0x00, 0x00, 0x07}, make([]byte, 55)...)
	for _, opening := range [][]byte{{0xef, 1, 2, 3}, []byte("GET /key HTTP/1.1\r\n"), make([]byte, 64), lookalike} {
		if handled, _ := s.fakeTLSIn(newConnContext(), &tlsConn{in: opening}); handled {
			t.Errorf("% x was taken for a TLS opening", opening[:4])
		}
	}
	off := &Server{}
	if handled, _ := off.fakeTLSIn(newConnContext(), &tlsConn{in: testHello(t, make([]byte, 16))}); handled {
		t.Error("a hello was taken with fake TLS switched off")
	}
}

// site is a local stand-in for the real site behind the fallback: it reads
// what arrives and answers with the given bytes, then closes or stays open.
func site(t *testing.T, answer []byte, closeAfter bool) (string, <-chan []byte) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	received := make(chan []byte, 1)
	go func() {
		peer, err := listener.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 4096)
		n, _ := io.ReadAtLeast(peer, buf, 1)
		received <- buf[:n]
		_, _ = peer.Write(answer)
		if closeAfter {
			peer.Close()
		} else {
			time.Sleep(3 * time.Second)
			peer.Close()
		}
	}()
	return listener.Addr().String(), received
}

func waitFor(condition func() bool) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if condition() {
			return true
		}
	}
	return condition()
}

func (c *tlsConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// A stranger who asks the site for something large and stops reading does
// not get the gateway to hold all of it: past maxSplicedBytes it is closed.
func TestAStrangerIsRelayedAMegabyteAtMost(t *testing.T) {
	address, _ := site(t, bytes.Repeat([]byte{'x'}, 3*maxSplicedBytes), false)
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, address)}
	c := &tlsConn{in: testHello(t, bytes.Repeat([]byte{0x42}, 16))}
	if handled, action := s.fakeTLSIn(newConnContext(), c); !handled || action != gnet.None {
		t.Fatalf("handled %v, action %v", handled, action)
	}
	if !waitFor(c.isClosed) {
		t.Fatalf("still open after %d bytes", len(c.asyncBytes()))
	}
	if got := len(c.asyncBytes()); got > maxSplicedBytes {
		t.Fatalf("relayed %d bytes, more than %d", got, maxSplicedBytes)
	}
}

// When the site has said all it will say and closes, so does the connection,
// as a real site's would - after its answer has gone out, not under it.
func TestTheSiteClosingClosesTheConnectionAfterItsAnswer(t *testing.T) {
	address, _ := site(t, []byte("HTTP/1.1 200 OK\r\nConnection: close\r\n\r\nbye"), true)
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, address)}
	c := &tlsConn{in: testHello(t, bytes.Repeat([]byte{0x42}, 16))}
	s.fakeTLSIn(newConnContext(), c)
	if !waitFor(c.isClosed) {
		t.Fatal("the site closed and the connection stayed open")
	}
	if !bytes.Contains(c.asyncBytes(), []byte("bye")) {
		t.Fatalf("closed before the site's answer was out: %q", c.asyncBytes())
	}
}

// The guard outlives a restart: what the gateway let in before is still
// known after, through the file it keeps. Its time is no help here - it is
// outside the HMAC and anybody can move it.
func TestAHelloLetInBeforeARestartIsAReplayAfterIt(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	before := testFront(t, "")
	before.useSeenFile(seen)
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: before}
	hello := testHello(t, before.secret.ObfuscationKey())
	if handled, action := s.fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	if err := before.saveSeen(); err != nil {
		t.Fatal(err)
	}

	after := testFront(t, "")
	after.useSeenFile(seen)
	c := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: after}).fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("after the restart: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

// A replay long after the clock window - a month - its time moved to then, is
// still known: the guard forgets nothing for its age.
func TestARecordedHelloIsAReplayLongAfterItsWindow(t *testing.T) {
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, "")}
	hello := testHello(t, s.fakeTLS.secret.ObfuscationKey())
	if handled, action := s.fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	later := time.Now().Add(30 * 24 * time.Hour)
	s.fakeTLS.now = func() time.Time { return later }
	parsed, err := s.fakeTLS.secret.Verify(hello, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	was := uint32(parsed.Time.Unix())
	replayed := append([]byte(nil), hello...)
	binary.LittleEndian.PutUint32(replayed[39:], binary.LittleEndian.Uint32(replayed[39:])^was^uint32(later.Unix()))
	c := &tlsConn{in: replayed}
	if handled, action := s.fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("a month on: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

// The 65th stranger at the site at once is closed instead of spliced, and a
// splice that ends gives its place back.
func TestNoMoreThanMaxSplicesStrangersAreAtTheSite(t *testing.T) {
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, "127.0.0.1:1")}
	s.fakeTLS.splices.Store(maxSplices)
	stranger := testHello(t, bytes.Repeat([]byte{0x42}, 16))
	if handled, action := s.fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), stranger...)}); !handled || action != gnet.Close {
		t.Fatalf("the %dth stranger: handled %v, action %v", maxSplices+1, handled, action)
	}
	if got := s.fakeTLS.splices.Load(); got != maxSplices {
		t.Fatalf("a refused stranger left the count at %d", got)
	}
	s.fakeTLS.splices.Store(0)
	ctx := newConnContext()
	c := &tlsConn{in: append([]byte(nil), stranger...)}
	if handled, action := s.fakeTLSIn(ctx, c); !handled || action != gnet.None {
		t.Fatalf("a stranger with room: handled %v, action %v", handled, action)
	}
	// The site cannot be reached and the connection is closed; until gnet
	// says it is gone, what it may still hold in its buffer counts.
	if !waitFor(c.isClosed) {
		t.Fatal("a splice whose site cannot be reached was not closed")
	}
	time.Sleep(100 * time.Millisecond)
	if got := s.fakeTLS.splices.Load(); got != 1 {
		t.Fatalf("the place was given back before the connection closed: %d", got)
	}
	ctx.closeFakeTLS()
	if got := s.fakeTLS.splices.Load(); got != 0 {
		t.Fatalf("a closed splice kept its place: %d", got)
	}
}

// A hello whose record says 03 03, as a browser's may, is a TLS opening too:
// not ours, so it goes to the site rather than to the MTProto codecs.
func TestAHelloOfAnotherRecordVersionGoesToTheSite(t *testing.T) {
	address, received := site(t, []byte("HTTP/1.1 200 OK\r\n\r\n"), true)
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, address)}
	hello := testHello(t, make([]byte, 16))
	hello[2] = 0x03
	c := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := s.fakeTLSIn(newConnContext(), c); !handled || action != gnet.None {
		t.Fatalf("handled %v, action %v", handled, action)
	}
	select {
	case got := <-received:
		if !bytes.Equal(got, hello) {
			t.Fatalf("the site got %d bytes, not the hello", len(got))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the hello never reached the site")
	}
}

// A record that arrives over two reads is kept whole: the first read may hold
// only part of a record header, and gnet's Discard(0) would throw it away.
// Large messages - file uploads - arrive this way.
func TestARecordSplitAcrossReadsIsKeptWhole(t *testing.T) {
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, "")}
	ctx := newConnContext()
	c := &tlsConn{in: testHello(t, s.fakeTLS.secret.ObfuscationKey())}
	if handled, action := s.fakeTLSIn(ctx, c); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	header := make([]byte, 64)
	_, _ = rand.Read(header)
	binary.BigEndian.PutUint32(header[56:], 0xdddddddd)
	binary.LittleEndian.PutUint16(header[60:], 1) // before encryption, as the clients do
	key := sha256.Sum256(append(append([]byte(nil), header[8:40]...), s.fakeTLS.secret.ObfuscationKey()...))
	block, _ := aes.NewCipher(key[:])
	sealed := make([]byte, 64)
	cipher.NewCTR(block, header[40:56]).XORKeyStream(sealed, header)
	opening := append(append([]byte(nil), header[:56]...), sealed[56:]...)
	wire := append([]byte{0x14, 0x03, 0x03, 0x00, 0x01, 0x01}, faketls.Wrap(opening)...)

	for _, cut := range []int{3, 6 + 3, 6 + 5 + 10} {
		ctx := newConnContext()
		ctx.fakeTLS = &fakeTLSConn{stream: faketls.NewStream(s.fakeTLS.secret)}
		part := &tlsConn{in: append([]byte(nil), wire[:cut]...)}
		if handled, action := s.fakeTLSIn(ctx, part); !handled || action != gnet.None {
			t.Fatalf("cut at %d, first read: handled %v, action %v", cut, handled, action)
		}
		part.in = append(part.in, wire[cut:]...)
		if handled, action := s.fakeTLSIn(ctx, part); !handled || action != gnet.None {
			t.Fatalf("cut at %d, second read: handled %v, action %v", cut, handled, action)
		}
		if ctx.codec == nil {
			t.Fatalf("cut at %d: the obfuscated header inside was never read", cut)
		}
	}
}

// The last four bytes of a hello's random are its time XORed with the HMAC,
// outside what the HMAC covers: a recorded hello with a bit of its time
// flipped still verifies. It is the same hello, and is refused as a replay.
func TestARecordedHelloWithItsTimeChangedIsStillAReplay(t *testing.T) {
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, "")}
	hello := testHello(t, s.fakeTLS.secret.ObfuscationKey())
	if handled, action := s.fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	// Moved a minute later without the key: the time is known, so is the
	// mask it was XORed with.
	replayed := append([]byte(nil), hello...)
	parsed, err := s.fakeTLS.secret.Verify(hello, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	was := uint32(parsed.Time.Unix())
	binary.LittleEndian.PutUint32(replayed[39:], binary.LittleEndian.Uint32(replayed[39:])^was^(was+60))
	if moved, err := s.fakeTLS.secret.Verify(replayed, time.Now()); err != nil || moved.Time.Unix() != int64(was+60) {
		t.Fatalf("the time could not be moved without the key: %v", err)
	}
	c := &tlsConn{in: replayed}
	if handled, action := s.fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("the replay with its time changed: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

// The gateway is killed, not stopped, on a deploy: the container's entrypoint
// does not pass SIGTERM on. A hello let in just before is still a replay
// after it - appended at once, with no save of the guard to wait for.
func TestAHelloLetInBeforeAKillIsAReplayAfterIt(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	before := testFront(t, "")
	before.useSeenFile(seen)
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: before}
	hello := testHello(t, before.secret.ObfuscationKey())
	if handled, action := s.fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}

	after := testFront(t, "")
	after.useSeenFile(seen)
	c := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: after}).fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("after the kill: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

// A kill in the middle of an append leaves a torn record at the end of the
// file. The whole records before it still count; the torn one is dropped.
func TestATornTailDoesNotForgetTheRest(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	before := testFront(t, "")
	before.useSeenFile(seen)
	hello := testHello(t, before.secret.ObfuscationKey())
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: before}).fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	torn, err := os.OpenFile(seen, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = torn.Write([]byte{1, 2, 3, 4, 5, 6, 7})
	torn.Close()

	after := testFront(t, "")
	after.useSeenFile(seen)
	c := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: after}).fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("after a torn tail: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

// When the file cannot be rewritten - no room for the temporary file beside
// it - what is let in is still appended to it.
func TestAFailedRewriteStillAppends(t *testing.T) {
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen")
	if err := os.WriteFile(seen, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	before := testFront(t, "")
	before.useSeenFile(seen)
	hello := testHello(t, before.secret.ObfuscationKey())
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: before}).fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}

	after := testFront(t, "")
	after.useSeenFile(seen)
	c := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: after}).fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("with the rewrite failing: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

// A torn record at the end, and a rewrite that cannot be made: what is
// appended after is cut to line up with the whole records, not shifted.
func TestAppendsAfterATornTailLineUp(t *testing.T) {
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen")
	if err := os.WriteFile(seen, []byte{1, 2, 3, 4, 5, 6, 7}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	before := testFront(t, "")
	before.useSeenFile(seen)
	hello := testHello(t, before.secret.ObfuscationKey())
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: before}).fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	after := testFront(t, "")
	after.useSeenFile(seen)
	c := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: after}).fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("after a torn tail and a failed rewrite: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

// A file that cannot be read at start is not replaced by an empty one: once
// it can be read again, what it held still counts.
func TestAnUnreadableFileIsNotWrittenOver(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	before := testFront(t, "")
	before.useSeenFile(seen)
	hello := testHello(t, before.secret.ObfuscationKey())
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: before}).fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	if err := os.Chmod(seen, 0o200); err != nil {
		t.Fatal(err)
	}
	blind := testFront(t, "")
	blind.useSeenFile(seen)
	// And the minute's rewrite does not write over it either.
	if err := blind.saveSeen(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(seen, 0o600); err != nil {
		t.Fatal(err)
	}
	after := testFront(t, "")
	after.useSeenFile(seen)
	c := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: after}).fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("after a start that could not read the file: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

// An append that fails half way (a full disk) is cut back, so the records
// appended after it line up.
func TestAShortAppendIsCutBack(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	before := testFront(t, "")
	before.useSeenFile(seen)
	// The torn half of a record, as a write cut short leaves it; then an
	// append that fails, which has to clean it up before the next.
	before.seenMu.Lock()
	_, _ = before.seenAppend.Write([]byte{1, 2, 3, 4, 5})
	handle := before.seenAppend
	readOnly, err := os.Open(seen)
	if err != nil {
		t.Fatal(err)
	}
	before.seenAppend = readOnly
	before.seenMu.Unlock()
	before.noteSeen([32]byte{9}, time.Now())
	before.seenMu.Lock()
	before.seenAppend = handle
	before.seenMu.Unlock()
	readOnly.Close()

	hello := testHello(t, before.secret.ObfuscationKey())
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: before}).fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	after := testFront(t, "")
	after.useSeenFile(seen)
	c := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: after}).fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("after a short append: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

// The seen file is rewritten only once it has grown: a quiet minute, or a
// few hellos, cost no rewrite of the whole guard.
func TestTheSeenFileIsRewrittenOnlyOnceItHasGrown(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	front := testFront(t, "")
	front.useSeenFile(seen)
	inode := func() uint64 {
		info, err := os.Stat(seen)
		if err != nil {
			t.Fatal(err)
		}
		return info.Sys().(*syscall.Stat_t).Ino
	}
	first := inode()
	front.noteSeen([32]byte{1}, time.Now())
	if err := front.compactSeen(); err != nil || inode() != first {
		t.Fatalf("a file one record longer was rewritten (%v)", err)
	}
	for i := 0; i < compactAfter; i++ {
		var random [32]byte
		binary.LittleEndian.PutUint32(random[:], uint32(i+2))
		front.noteSeen(random, time.Now())
	}
	if err := front.compactSeen(); err != nil || inode() == first {
		t.Fatalf("a file %d records longer was not rewritten (%v)", compactAfter, err)
	}
}

// A seen file that could not be opened at start - its directory not there
// yet - is opened by the next minute's look, not left alone for good.
func TestASeenFileThatCouldNotBeOpenedIsTriedAgain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "later")
	seen := filepath.Join(dir, "seen")
	front := testFront(t, "")
	front.useSeenFile(seen)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := front.compactSeen(); err != nil {
		t.Fatal(err)
	}
	hello := testHello(t, front.secret.ObfuscationKey())
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: front}).fakeTLSIn(newConnContext(), &tlsConn{in: append([]byte(nil), hello...)}); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	after := testFront(t, "")
	after.useSeenFile(seen)
	c := &tlsConn{in: append([]byte(nil), hello...)}
	if handled, action := (&Server{timeoutWheel: newTimeoutWheel(), fakeTLS: after}).fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close || c.out.Len() != 0 {
		t.Fatalf("after the file could be opened: handled %v, action %v, %d bytes answered", handled, action, c.out.Len())
	}
}

func (c *tlsConn) ConnId() int64 { return 1 }

// The clients send their hello the moment they connect, before a byte of
// MTProto: a hello alone is not the connection speaking. A pooled connection
// the client opens and abandons is reaped after the silent timeout, not kept
// for the idle one and then logged as "closed under a live client".
func TestAHelloAloneIsNotTraffic(t *testing.T) {
	s := &Server{timeoutWheel: newTimeoutWheel(), fakeTLS: testFront(t, "")}
	ctx := newConnContext()
	c := &tlsConn{in: testHello(t, s.fakeTLS.secret.ObfuscationKey())}
	// What trafficIn does before onTcpData sees the hello: marked as spoken,
	// and moved in the wheel to the idle deadline.
	ctx.spoke = true
	ctx.closeDate = s.CachedNow() + kIdleTimeout
	s.timeoutWheel.Add(c.ConnId(), ctx.closeDate)
	if handled, action := s.fakeTLSIn(ctx, c); !handled || action != gnet.None {
		t.Fatalf("the hello: handled %v, action %v", handled, action)
	}
	if ctx.spoke {
		t.Fatal("a hello alone marked the connection as having spoken")
	}
	if left := ctx.closeDate - s.CachedNow(); left > kSilentConnTimeout {
		t.Fatalf("a hello alone keeps the connection %d s, more than the silent %d", left, kSilentConnTimeout)
	}
	// And the wheel, which is what closes it, has it in the silent slot.
	expired := s.timeoutWheel.ExpireSlot(ctx.closeDate)
	found := false
	for _, id := range expired {
		found = found || id == c.ConnId()
	}
	if !found {
		t.Fatalf("the wheel does not expire the connection at its silent deadline: %v", expired)
	}
}
