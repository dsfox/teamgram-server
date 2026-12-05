package faketls

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// The largest payload one record carries, inbound and out (TLS's own limit).
const maxRecordPayload = 16 * 1024

// ErrRecord is a byte stream that stopped looking like TLS records.
var ErrRecord = errors.New("faketls: not a TLS record")

// Stream is a connection's inbound side after the opening. Raw bytes off the
// socket go in through Feed; what the records carried comes out through Peek
// and Discard, which is what the MTProto codecs read from. It also tells the
// codec the secret to mix into the obfuscated stream's keys.
type Stream struct {
	secret  *Secret
	plain   []byte
	carried bool // an application-data record has arrived
}

func NewStream(secret *Secret) *Stream {
	return &Stream{secret: secret}
}

// Feed unwraps every whole record at the start of raw and says how many bytes
// it used; a record cut short is left for the next read. The clients open
// with one ChangeCipherSpec, as a browser does; anything but that and
// application data is not ours.
func (t *Stream) Feed(raw []byte) (used int, err error) {
	for len(raw)-used >= headerLength {
		header := raw[used : used+headerLength]
		length := int(binary.BigEndian.Uint16(header[3:5]))
		if header[1] != 0x03 || header[2] != 0x03 || length > maxRecordPayload+256 {
			return used, fmt.Errorf("%w: % x", ErrRecord, header)
		}
		if len(raw)-used < headerLength+length {
			return used, nil
		}
		payload := raw[used+headerLength : used+headerLength+length]
		switch {
		case header[0] == recordAppData:
			t.plain = append(t.plain, payload...)
			t.carried = true
		case header[0] == recordChangeCipher && !t.carried && length == 1:
		default:
			return used, fmt.Errorf("%w: % x", ErrRecord, header)
		}
		used += headerLength + length
	}
	return used, nil
}

// Peek returns the next n unwrapped bytes, or all of them for n <= 0. Like
// the socket's own Peek, the bytes stay valid until the next Feed.
func (t *Stream) Peek(n int) ([]byte, error) {
	if n <= 0 {
		return t.plain, nil
	}
	if n > len(t.plain) {
		return t.plain, io.ErrShortBuffer
	}
	return t.plain[:n], nil
}

// Discard drops the next n unwrapped bytes.
func (t *Stream) Discard(n int) (int, error) {
	if n <= 0 || n > len(t.plain) {
		n = len(t.plain)
	}
	t.plain = t.plain[n:]
	if len(t.plain) == 0 {
		t.plain = nil
	}
	return n, nil
}

// Buffered is how many unwrapped bytes wait to be read.
func (t *Stream) Buffered() int {
	return len(t.plain)
}

// ObfuscationSecret is the key the codec mixes into the obfuscated stream's
// AES keys, as MTProxy does.
func (t *Stream) ObfuscationSecret() []byte {
	return t.secret.ObfuscationKey()
}

// String names the stream in the codec's log lines.
func (t *Stream) String() string {
	return fmt.Sprintf("faketls(%s)", t.secret.domain)
}

// Wrap puts outbound bytes into application-data records.
func Wrap(payload []byte) []byte {
	out := make([]byte, 0, len(payload)+(len(payload)/maxRecordPayload+1)*headerLength)
	for len(payload) > 0 {
		chunk := payload
		if len(chunk) > maxRecordPayload {
			chunk = chunk[:maxRecordPayload]
		}
		out = append(out, recordAppData, 0x03, 0x03)
		out = binary.BigEndian.AppendUint16(out, uint16(len(chunk)))
		out = append(out, chunk...)
		payload = payload[len(chunk):]
	}
	return out
}
