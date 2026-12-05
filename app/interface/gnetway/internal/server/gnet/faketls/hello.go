package faketls

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	recordHandshake    = 0x16
	recordChangeCipher = 0x14
	recordAppData      = 0x17
	handshakeClient    = 0x01
	// The client random sits after the record header (5), the handshake
	// header (4) and the version (2), in the hello and in the answer alike.
	randomAt     = 11
	randomLength = 32
	headerLength = 5
	// The clients refuse more than this; so does the server.
	MaxHelloLength = 16 * 1024
	// How far a client's clock may be from ours. Wide on purpose: a phone
	// whose clock is off still has the plain transport to fall back on, and
	// the replay guard covers the whole window.
	MaxClockSkew = 10 * time.Minute
)

// Why a hello is not ours. Every one of them sends the connection to the
// fallback site, so a probe learns nothing from which it was.
var (
	ErrNotHello  = errors.New("faketls: not a TLS ClientHello")
	ErrMalformed = errors.New("faketls: ClientHello does not parse")
	ErrBadMAC    = errors.New("faketls: ClientHello is not authenticated by the secret")
	ErrClock     = errors.New("faketls: ClientHello's time is outside the window")
	ErrDomain    = errors.New("faketls: ClientHello names another server")
	ErrReplay    = errors.New("faketls: ClientHello was seen before")
)

// HelloLength says whether buf opens with a TLS handshake record, and how
// many bytes the whole record takes. Any record version counts (a browser
// may send 03 03): what is not our clients' hello fails Verify and goes to
// the fallback site, as a real server would answer it, rather than to the
// MTProto codecs that would drop it after 64 bytes. ok is false for anything
// else, which goes on to the ordinary transports.
func HelloLength(buf []byte) (length int, ok bool) {
	if len(buf) < 3 || buf[0] != recordHandshake || buf[1] != 0x03 || buf[2] > 0x04 {
		return 0, false
	}
	if len(buf) < headerLength+4 {
		return headerLength + 4, true
	}
	// A ClientHello whose handshake length is its record's less the four
	// bytes of handshake header: a plain obfuscated stream whose random
	// header happens to begin 16 03 0x does not pass this, and goes on to
	// the ordinary transports instead of waiting for a hello that never ends.
	length = int(binary.BigEndian.Uint16(buf[3:5]))
	inner := int(buf[6])<<16 | int(buf[7])<<8 | int(buf[8])
	if buf[headerLength] != handshakeClient || inner != length-4 {
		return 0, false
	}
	return headerLength + length, true
}

// ClientHello is what the answer needs from an authenticated hello.
type ClientHello struct {
	Random     [randomLength]byte
	SessionID  []byte
	ServerName string
	Time       time.Time
}

// Verify checks a whole hello record: its shape, the HMAC under the secret's
// key, the time hidden in its last four random bytes and the server name.
func (s *Secret) Verify(record []byte, now time.Time) (*ClientHello, error) {
	length, ok := HelloLength(record)
	if !ok {
		return nil, ErrNotHello
	}
	if length != len(record) || length > MaxHelloLength || length < randomAt+randomLength+1 {
		return nil, ErrMalformed
	}
	if record[2] != 0x01 || record[headerLength] != handshakeClient {
		return nil, ErrNotHello
	}

	zeroed := append([]byte(nil), record...)
	clear(zeroed[randomAt : randomAt+randomLength])
	mac := hmac.New(sha256.New, s.key[:])
	mac.Write(zeroed)
	expected := mac.Sum(nil)
	random := record[randomAt : randomAt+randomLength]
	if !hmac.Equal(random[:28], expected[:28]) {
		return nil, ErrBadMAC
	}
	stamp := binary.LittleEndian.Uint32(random[28:]) ^ binary.LittleEndian.Uint32(expected[28:])
	sent := time.Unix(int64(int32(stamp)), 0)
	if skew := now.Sub(sent); skew > MaxClockSkew || skew < -MaxClockSkew {
		return nil, fmt.Errorf("%w: %s off", ErrClock, skew.Round(time.Second))
	}

	hello := &ClientHello{Time: sent}
	copy(hello.Random[:], random)
	if err := hello.readBody(record[headerLength+4:]); err != nil {
		return nil, err
	}
	if !strings.EqualFold(hello.ServerName, s.domain) {
		return nil, fmt.Errorf("%w: %q", ErrDomain, hello.ServerName)
	}
	return hello, nil
}

// readBody takes the session id and the server name out of the hello's body:
// version, random, session id, cipher suites, compression, extensions.
func (h *ClientHello) readBody(body []byte) error {
	in := reader{data: body}
	in.skip(2 + randomLength)
	h.SessionID = append([]byte(nil), in.block8()...)
	in.block16()
	in.block8()
	extensions := reader{data: in.block16()}
	for extensions.left() > 0 && !extensions.failed {
		kind := extensions.uint16()
		data := extensions.block16()
		if kind == 0x0000 {
			h.ServerName = serverName(data)
		}
	}
	if in.failed || extensions.failed {
		return ErrMalformed
	}
	return nil
}

// serverName reads the first host name of a server_name extension.
func serverName(data []byte) string {
	list := reader{data: data}
	names := reader{data: list.block16()}
	for names.left() > 0 && !names.failed {
		kind := names.byte()
		name := names.block16()
		if kind == 0 && !names.failed {
			return string(name)
		}
	}
	return ""
}

// Answer builds the server's side of the opening: a ServerHello shaped like a
// TLS 1.3 one, a ChangeCipherSpec and one application-data record of random
// length. Its random is the HMAC the clients check: over the hello's random
// followed by the whole answer with the random zeroed.
func (s *Secret) Answer(hello *ClientHello, random io.Reader) ([]byte, error) {
	var noise [2]byte
	if _, err := io.ReadFull(random, noise[:]); err != nil {
		return nil, err
	}
	keyShare := make([]byte, 32)
	padding := make([]byte, 1024+int(binary.BigEndian.Uint16(noise[:]))%3072)
	if _, err := io.ReadFull(random, keyShare); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(random, padding); err != nil {
		return nil, err
	}

	var body []byte
	body = append(body, 0x03, 0x03)
	body = append(body, make([]byte, randomLength)...)
	body = append(body, byte(len(hello.SessionID)))
	body = append(body, hello.SessionID...)
	body = append(body, 0x13, 0x01, 0x00) // TLS_AES_128_GCM_SHA256, no compression
	extensions := []byte{0x00, 0x33, 0x00, 0x24, 0x00, 0x1d, 0x00, 0x20}
	extensions = append(extensions, keyShare...)
	extensions = append(extensions, 0x00, 0x2b, 0x00, 0x02, 0x03, 0x04)
	body = binary.BigEndian.AppendUint16(body, uint16(len(extensions)))
	body = append(body, extensions...)

	handshake := []byte{0x02, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	handshake = append(handshake, body...)

	answer := []byte{recordHandshake, 0x03, 0x03}
	answer = binary.BigEndian.AppendUint16(answer, uint16(len(handshake)))
	answer = append(answer, handshake...)
	answer = append(answer, recordChangeCipher, 0x03, 0x03, 0x00, 0x01, 0x01)
	answer = append(answer, recordAppData, 0x03, 0x03)
	answer = binary.BigEndian.AppendUint16(answer, uint16(len(padding)))
	answer = append(answer, padding...)

	mac := hmac.New(sha256.New, s.key[:])
	mac.Write(hello.Random[:])
	mac.Write(answer)
	copy(answer[randomAt:randomAt+randomLength], mac.Sum(nil))
	return answer, nil
}

// reader walks length-prefixed TLS structures and remembers whether it ran off
// the end, so a malformed hello is one error at the end, not a panic.
type reader struct {
	data   []byte
	failed bool
}

func (r *reader) left() int { return len(r.data) }

func (r *reader) take(n int) []byte {
	if r.failed || n > len(r.data) {
		r.failed = true
		return nil
	}
	out := r.data[:n]
	r.data = r.data[n:]
	return out
}

func (r *reader) skip(n int) { r.take(n) }

func (r *reader) byte() byte {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *reader) uint16() int {
	if b := r.take(2); b != nil {
		return int(binary.BigEndian.Uint16(b))
	}
	return 0
}

func (r *reader) block8() []byte  { return r.take(int(r.byte())) }
func (r *reader) block16() []byte { return r.take(r.uint16()) }
