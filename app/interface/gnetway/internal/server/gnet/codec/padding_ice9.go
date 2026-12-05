package codec

import "encoding/binary"

// withoutPadding is a padded-intermediate frame cut to the MTProto message it
// carries (#96). The transport lets the sender add 0..15 random bytes, and the
// clients do once they speak fake TLS; what follows the message is noise. An
// unencrypted message says its own length (auth key id 0, message id, length);
// an encrypted one is its auth key id and message key, then whole 16-byte
// blocks.
func withoutPadding(frame []byte) []byte {
	if len(frame) < 24 {
		return frame
	}
	if binary.LittleEndian.Uint64(frame) == 0 {
		if whole := 20 + int(binary.LittleEndian.Uint32(frame[16:20])); whole <= len(frame) {
			return frame[:whole]
		}
		return frame
	}
	return frame[:24+(len(frame)-24)/16*16]
}
