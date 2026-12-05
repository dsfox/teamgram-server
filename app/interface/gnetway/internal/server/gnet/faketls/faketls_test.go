package faketls_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/teamgram/proto/mtproto"
	"github.com/teamgram/teamgram-server/app/interface/gnetway/internal/server/gnet/codec"
	"github.com/teamgram/teamgram-server/app/interface/gnetway/internal/server/gnet/faketls"
)

const testSecretHex = "ee000102030405060708090a0b0c0d0e0f" + "696365392e7275" // ee, key 00..0f, "ice9.ru"

func testSecret(t *testing.T) *faketls.Secret {
	t.Helper()
	secret, err := faketls.ParseSecret(testSecretHex)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

// clientHello builds a hello the way both clients do (TLSHello.cpp,
// MTTcpConnection.m, tls.rs): a ClientHello record with a server_name
// extension, its random zeroed, then the HMAC under the key with the time
// XORed into the last four bytes.
func clientHello(t *testing.T, key []byte, domain string, at time.Time) []byte {
	t.Helper()
	sessionID := make([]byte, 32)
	_, _ = rand.Read(sessionID)
	name := []byte(domain)
	sni := binary.BigEndian.AppendUint16(nil, uint16(len(name)+3))
	sni = append(sni, 0x00)
	sni = binary.BigEndian.AppendUint16(sni, uint16(len(name)))
	sni = append(sni, name...)
	var extensions []byte
	extensions = append(extensions, 0x0a, 0x0a, 0x00, 0x00) // GREASE
	extensions = append(extensions, 0x00, 0x00)
	extensions = binary.BigEndian.AppendUint16(extensions, uint16(len(sni)))
	extensions = append(extensions, sni...)
	extensions = append(extensions, 0x00, 0x15, 0x00, 0x40)
	extensions = append(extensions, make([]byte, 0x40)...) // padding

	var body []byte
	body = append(body, 0x03, 0x03)
	body = append(body, make([]byte, 32)...)
	body = append(body, byte(len(sessionID)))
	body = append(body, sessionID...)
	body = append(body, 0x00, 0x04, 0x13, 0x01, 0x13, 0x02)
	body = append(body, 0x01, 0x00)
	body = binary.BigEndian.AppendUint16(body, uint16(len(extensions)))
	body = append(body, extensions...)
	handshake := []byte{0x01, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	handshake = append(handshake, body...)
	record := []byte{0x16, 0x03, 0x01}
	record = binary.BigEndian.AppendUint16(record, uint16(len(handshake)))
	record = append(record, handshake...)

	mac := hmac.New(sha256.New, key)
	mac.Write(record)
	digest := mac.Sum(nil)
	stamp := binary.LittleEndian.Uint32(digest[28:]) ^ uint32(int32(at.Unix()))
	binary.LittleEndian.PutUint32(digest[28:], stamp)
	copy(record[11:43], digest)
	return record
}

// verifyAnswer is the clients' check of the server's answer, ported from
// ConnectionSocket.cpp (Android) and tls.rs: 16 03 03 record, then CCS and an
// application-data record, then HMAC over the hello's random and the whole
// answer with its random zeroed. Android HMACs every byte it has read, so the
// answer must be exactly these records.
func verifyAnswer(t *testing.T, key, hello, answer []byte) {
	t.Helper()
	if !bytes.HasPrefix(answer, []byte{0x16, 0x03, 0x03}) {
		t.Fatalf("answer does not open with a handshake record: % x", answer[:5])
	}
	len1 := int(binary.BigEndian.Uint16(answer[3:5]))
	second := answer[5+len1:]
	if !bytes.HasPrefix(second, []byte{0x14, 0x03, 0x03, 0x00, 0x01, 0x01, 0x17, 0x03, 0x03}) {
		t.Fatalf("hello2 mismatch: % x", second[:9])
	}
	len2 := int(binary.BigEndian.Uint16(second[9:11]))
	if len(answer) != 5+len1+11+len2 {
		t.Fatalf("answer is %d bytes, its records say %d", len(answer), 5+len1+11+len2)
	}
	zeroed := append([]byte(nil), answer...)
	clear(zeroed[11:43])
	mac := hmac.New(sha256.New, key)
	mac.Write(hello[11:43])
	mac.Write(zeroed)
	if !hmac.Equal(mac.Sum(nil), answer[11:43]) {
		t.Fatal("TLS hash mismatch: the client would close the connection")
	}
}

func TestAHelloUnderTheSecretIsAnsweredTheWayTheClientsCheck(t *testing.T) {
	secret := testSecret(t)
	key := secret.ObfuscationKey()
	now := time.Now()
	hello := clientHello(t, key, "ice9.ru", now.Add(-30*time.Second))

	length, ok := faketls.HelloLength(hello)
	if !ok || length != len(hello) {
		t.Fatalf("HelloLength = %d, %v for a %d-byte hello", length, ok, len(hello))
	}
	parsed, err := secret.Verify(hello, now)
	if err != nil {
		t.Fatalf("the hello was refused: %v", err)
	}
	if parsed.ServerName != "ice9.ru" || !bytes.Equal(parsed.SessionID, hello[44:76]) {
		t.Fatalf("read %q and session id % x", parsed.ServerName, parsed.SessionID)
	}
	answer, err := secret.Answer(parsed, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifyAnswer(t, key, hello, answer)
	if !bytes.Equal(answer[44:76], hello[44:76]) {
		t.Fatal("the answer does not echo the session id, as a TLS 1.3 server does")
	}
}

func TestStrangersAreRefused(t *testing.T) {
	secret := testSecret(t)
	key := secret.ObfuscationKey()
	now := time.Now()
	otherKey := bytes.Repeat([]byte{0x42}, 16)

	cases := []struct {
		name  string
		hello []byte
		want  error
	}{
		{"another key", clientHello(t, otherKey, "ice9.ru", now), faketls.ErrBadMAC},
		{"another server name", clientHello(t, key, "example.com", now), faketls.ErrDomain},
		{"a clock an hour behind", clientHello(t, key, "ice9.ru", now.Add(-time.Hour)), faketls.ErrClock},
		{"a clock an hour ahead", clientHello(t, key, "ice9.ru", now.Add(time.Hour)), faketls.ErrClock},
	}
	for _, c := range cases {
		if _, err := secret.Verify(c.hello, now); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}

	whole := clientHello(t, key, "ice9.ru", now)
	if _, err := secret.Verify(whole[:len(whole)-1], now); !errors.Is(err, faketls.ErrMalformed) {
		t.Errorf("a cut hello: got %v", err)
	}
	if _, ok := faketls.HelloLength([]byte{0xef, 0x01, 0x02}); ok {
		t.Error("an abridged opening was taken for a hello")
	}
	if _, ok := faketls.HelloLength([]byte("GET /key HTTP/1.1\r\n")); ok {
		t.Error("an HTTP request was taken for a hello")
	}
}

func TestAHelloIsLetInOnce(t *testing.T) {
	guard := faketls.NewReplayGuard(20 * time.Minute)
	var random [32]byte
	_, _ = rand.Read(random[:])
	now := time.Now()
	if !guard.Fresh(random, now) {
		t.Fatal("a new hello was taken for a replay")
	}
	if guard.Fresh(random, now.Add(time.Minute)) {
		t.Fatal("the same hello was let in twice")
	}
	if !guard.Fresh(random, now.Add(30*time.Minute)) {
		t.Fatal("a random past the window is still held")
	}
}

// The guard is bounded, and past its limit the oldest goes: a flood of fresh
// hellos from one holder of the secret does not lock everybody else out.
// What the window no longer covers is forgotten.
func TestTheReplayGuardHoldsABoundedNumber(t *testing.T) {
	guard := faketls.NewReplayGuard(20 * time.Minute)
	now := time.Now()
	random := func(i int) (r [32]byte) {
		binary.LittleEndian.PutUint32(r[:], uint32(i))
		return
	}
	for i := 0; i < 1<<16; i++ {
		if !guard.Fresh(random(i), now) {
			t.Fatalf("hello %d refused below the limit", i)
		}
	}
	if !guard.Fresh(random(1<<20), now) {
		t.Fatal("a new hello was refused once the guard was full")
	}
	if guard.Fresh(random(1<<16-1), now) {
		t.Fatal("a recent hello was let in twice")
	}
	if guard.Size() != 1<<16 {
		t.Fatalf("%d randoms held, want the limit", guard.Size())
	}
	if !guard.Fresh(random(1<<21), now.Add(25*time.Minute)) || guard.Size() != 1 {
		t.Fatalf("the window passed and %d randoms are still held", guard.Size())
	}
}

// A frame shorter than the shortest message (24 bytes) is refused by the
// codec instead of reaching code that slices 24 bytes out of it.
func TestAFrameShorterThanAnyMessageIsRefused(t *testing.T) {
	secret := testSecret(t)
	for _, size := range []int{1, 4, 7, 12, 23} {
		stream := faketls.NewStream(secret)
		if _, err := stream.Feed(faketls.Wrap(obfuscatedOpening(t, secret.ObfuscationKey(), make([]byte, size)))); err != nil {
			t.Fatal(err)
		}
		transport, err := codec.CreateCodec(stream)
		if err != nil {
			t.Fatal(err)
		}
		if _, frame, err := transport.Decode(stream); err == nil {
			t.Fatalf("a %d-byte frame was taken: %d bytes", size, len(frame))
		}
	}
}

func TestRecordsAreUnwrappedHoweverTheyArrive(t *testing.T) {
	secret := testSecret(t)
	payload := make([]byte, 40000)
	_, _ = rand.Read(payload)
	wire := append([]byte{0x14, 0x03, 0x03, 0x00, 0x01, 0x01}, faketls.Wrap(payload)...)

	stream := faketls.NewStream(secret)
	var pending []byte
	for start := 0; start < len(wire); start += 777 {
		end := min(start+777, len(wire))
		pending = append(pending, wire[start:end]...)
		used, err := stream.Feed(pending)
		if err != nil {
			t.Fatalf("at byte %d: %v", start, err)
		}
		pending = pending[used:]
	}
	got, _ := stream.Peek(-1)
	if !bytes.Equal(got, payload) || len(pending) != 0 {
		t.Fatalf("unwrapped %d bytes of %d, %d left over", len(got), len(payload), len(pending))
	}

	late := faketls.NewStream(secret)
	if _, err := late.Feed(append(faketls.Wrap([]byte{1}), 0x14, 0x03, 0x03, 0x00, 0x01, 0x01)); !errors.Is(err, faketls.ErrRecord) {
		t.Fatalf("a ChangeCipherSpec after data: %v", err)
	}
	if _, err := faketls.NewStream(secret).Feed([]byte{0x15, 0x03, 0x03, 0x00, 0x02, 0x02, 0x28}); !errors.Is(err, faketls.ErrRecord) {
		t.Fatalf("an alert record: %v", err)
	}
}

// obfuscatedOpening is the 64-byte header and first frame a client sends
// inside the records (Connection.cpp): random bytes, the padded-intermediate
// tag and the dc id, AES-CTR keyed by SHA-256 over the header's key bytes and
// the secret; bytes 56..63 go out encrypted, the frame follows in the stream.
func obfuscatedOpening(t *testing.T, secretKey, frame []byte) []byte {
	t.Helper()
	header := make([]byte, 64)
	_, _ = rand.Read(header)
	binary.BigEndian.PutUint32(header[56:], 0xdddddddd)
	binary.LittleEndian.PutUint16(header[60:], 1)
	key := sha256.Sum256(append(append([]byte(nil), header[8:40]...), secretKey...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	stream := cipher.NewCTR(block, header[40:56])
	encrypted := make([]byte, 64)
	stream.XORKeyStream(encrypted, header)
	opening := append(append([]byte(nil), header[:56]...), encrypted[56:]...)

	packet := binary.LittleEndian.AppendUint32(nil, uint32(len(frame)))
	packet = append(packet, frame...)
	sealed := make([]byte, len(packet))
	stream.XORKeyStream(sealed, packet)
	return append(opening, sealed...)
}

func TestTheObfuscatedStreamInsideIsKeyedWithTheSecret(t *testing.T) {
	secret := testSecret(t)
	frame := make([]byte, 24+16*3) // an encrypted message: auth key id, msg key, whole blocks
	_, _ = rand.Read(frame)
	stream := faketls.NewStream(secret)
	if _, err := stream.Feed(faketls.Wrap(obfuscatedOpening(t, secret.ObfuscationKey(), frame))); err != nil {
		t.Fatal(err)
	}
	transport, err := codec.CreateCodec(stream)
	if err != nil {
		t.Fatalf("the header was not understood: %v", err)
	}
	_, got, err := transport.Decode(stream)
	if err != nil || !bytes.Equal(got, frame) {
		t.Fatalf("decoded %s, %v; sent %s", hex.EncodeToString(got), err, hex.EncodeToString(frame))
	}
}

// The clients pad each frame of the padded-intermediate transport with 0..15
// random bytes (MTTcpConnection _useIntermediateFormat, Connection.cpp), so a
// frame's length is not a multiple of four and its tail is not the message.
// On 4 December the stand closed the first iOS connection in fake TLS with
// "bad frame length" for exactly that.
func TestAPaddedFrameIsReadUpToItsMessage(t *testing.T) {
	secret := testSecret(t)
	encrypted := make([]byte, 24+16*5) // auth key id, msg key, 80 bytes of ciphertext
	_, _ = rand.Read(encrypted)
	unencrypted := make([]byte, 20+20) // auth key id 0, msg id, length 20, req_pq_multi
	binary.LittleEndian.PutUint32(unencrypted[16:], 20)
	_, _ = rand.Read(unencrypted[20:])
	for _, message := range [][]byte{encrypted, unencrypted} {
		for padding := 0; padding < 16; padding++ {
			frame := append(append([]byte(nil), message...), bytes.Repeat([]byte{0xa5}, padding)...)
			stream := faketls.NewStream(secret)
			if _, err := stream.Feed(faketls.Wrap(obfuscatedOpening(t, secret.ObfuscationKey(), frame))); err != nil {
				t.Fatal(err)
			}
			transport, err := codec.CreateCodec(stream)
			if err != nil {
				t.Fatalf("the header was not understood: %v", err)
			}
			_, got, err := transport.Decode(stream)
			if err != nil || !bytes.Equal(got, message) {
				t.Fatalf("a %d-byte message with %d bytes of padding: read %d bytes, %v",
					len(message), padding, len(got), err)
			}
		}
	}
}

// What the server writes back is read by the client frame by frame: a 4-byte
// length, then that many bytes. The server pads its frames too, so the length
// has to count the padding, or the client takes the padding for the next
// length - "received invalid length" on the second frame, iOS on 4 December.
func TestEachFrameTheServerWritesEndsWhereItsLengthSays(t *testing.T) {
	secret := testSecret(t)
	header := make([]byte, 64)
	_, _ = rand.Read(header)
	binary.BigEndian.PutUint32(header[56:], 0xdddddddd)
	binary.LittleEndian.PutUint16(header[60:], 1)
	outKey := sha256.Sum256(append(append([]byte(nil), header[8:40]...), secret.ObfuscationKey()...))
	block, _ := aes.NewCipher(outKey[:])
	sealed := make([]byte, 64)
	cipher.NewCTR(block, header[40:56]).XORKeyStream(sealed, header)
	reversed := make([]byte, 48)
	for i := range reversed {
		reversed[i] = header[55-i]
	}
	inKey := sha256.Sum256(append(append([]byte(nil), reversed[:32]...), secret.ObfuscationKey()...))
	inBlock, _ := aes.NewCipher(inKey[:])
	incoming := cipher.NewCTR(inBlock, reversed[32:48])

	stream := faketls.NewStream(secret)
	if _, err := stream.Feed(faketls.Wrap(append(append([]byte(nil), header[:56]...), sealed[56:]...))); err != nil {
		t.Fatal(err)
	}
	transport, err := codec.CreateCodec(stream)
	if err != nil {
		t.Fatal(err)
	}
	var wire []byte
	payloads := make([][]byte, 20)
	for i := range payloads {
		payloads[i] = make([]byte, 24+16*(i+1))
		_, _ = rand.Read(payloads[i])
		message := mtproto.NewMTPRawMessage(1, 0, 0)
		message.Payload = payloads[i]
		frame, err := transport.Encode(nil, message)
		if err != nil {
			t.Fatal(err)
		}
		wire = append(wire, frame...)
	}
	plain := make([]byte, len(wire))
	incoming.XORKeyStream(plain, wire)
	for i, payload := range payloads {
		if len(plain) < 4 {
			t.Fatalf("frame %d: the stream ended early", i)
		}
		length := int(binary.LittleEndian.Uint32(plain))
		if length < len(payload) || length > len(payload)+15 || len(plain) < 4+length {
			t.Fatalf("frame %d says %d bytes for a %d-byte message", i, length, len(payload))
		}
		if !bytes.Equal(plain[4:4+len(payload)], payload) {
			t.Fatalf("frame %d does not carry its message", i)
		}
		plain = plain[4+length:]
	}
}

func TestTheSecretGoesToTheClientsAsAnMTProxyLinkWritesIt(t *testing.T) {
	secret := testSecret(t)
	if got := hex.EncodeToString(secret.Wire()); got != testSecretHex {
		t.Fatalf("wire form %s, want %s", got, testSecretHex)
	}
	for _, bad := range []string{"", "dd000102030405060708090a0b0c0d0e0f", "ee0001", "not hex"} {
		if _, err := faketls.ParseSecret(bad); !errors.Is(err, faketls.ErrBadSecret) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
