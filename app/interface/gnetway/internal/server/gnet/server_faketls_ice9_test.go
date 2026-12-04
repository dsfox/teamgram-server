package gnet

import (
	"bytes"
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
	for _, opening := range [][]byte{{0xef, 1, 2, 3}, []byte("GET /key HTTP/1.1\r\n"), make([]byte, 64)} {
		if handled, _ := s.fakeTLSIn(newConnContext(), &tlsConn{in: opening}); handled {
			t.Errorf("% x was taken for a TLS opening", opening[:4])
		}
	}
	off := &Server{}
	if handled, _ := off.fakeTLSIn(newConnContext(), &tlsConn{in: testHello(t, make([]byte, 16))}); handled {
		t.Error("a hello was taken with fake TLS switched off")
	}
}
