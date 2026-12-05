package gnet

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"net"
	"sync"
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
func (c *tlsConn) Discard(n int) (int, error) { c.in = c.in[n:]; return n, nil }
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
	s := &Server{fakeTLS: testFront(t, "")}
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

	s := &Server{fakeTLS: testFront(t, site.Addr().String())}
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
	s := &Server{fakeTLS: testFront(t, "")}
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
	s := &Server{fakeTLS: testFront(t, address)}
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
	s := &Server{fakeTLS: testFront(t, address)}
	c := &tlsConn{in: testHello(t, bytes.Repeat([]byte{0x42}, 16))}
	s.fakeTLSIn(newConnContext(), c)
	if !waitFor(c.isClosed) {
		t.Fatal("the site closed and the connection stayed open")
	}
	if !bytes.Contains(c.asyncBytes(), []byte("bye")) {
		t.Fatalf("closed before the site's answer was out: %q", c.asyncBytes())
	}
}

// The replay guard starts empty with each start of the process; a hello sent
// before the process began is refused, so one recorded earlier cannot come
// back after a restart.
func TestAHelloFromBeforeTheStartIsRefused(t *testing.T) {
	s := &Server{fakeTLS: testFront(t, "")}
	s.fakeTLS.started = time.Now().Add(time.Minute)
	c := &tlsConn{in: testHello(t, s.fakeTLS.secret.ObfuscationKey())}
	if handled, action := s.fakeTLSIn(newConnContext(), c); !handled || action != gnet.Close {
		t.Fatalf("handled %v, action %v", handled, action)
	}
	if c.out.Len() != 0 {
		t.Fatal("a hello from before the start was answered as ours")
	}
}

// A hello whose record says 03 03, as a browser's may, is a TLS opening too:
// not ours, so it goes to the site rather than to the MTProto codecs.
func TestAHelloOfAnotherRecordVersionGoesToTheSite(t *testing.T) {
	address, received := site(t, []byte("HTTP/1.1 200 OK\r\n\r\n"), true)
	s := &Server{fakeTLS: testFront(t, address)}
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
