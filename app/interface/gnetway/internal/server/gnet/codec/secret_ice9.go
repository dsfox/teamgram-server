package codec

import "crypto/sha256"

// secretHolder is a reader that knows the secret its obfuscated stream is
// keyed with: the fake-TLS stream does, a bare socket does not (#96).
type secretHolder interface {
	ObfuscationSecret() []byte
}

// keyWithSecret is an obfuscated stream's AES key as MTProxy derives it when
// the connection carries a secret, SHA-256 over the header's key bytes and the
// secret; without one it is the header's bytes, as before.
func keyWithSecret(conn CodecReader, key []byte) []byte {
	holder, ok := conn.(secretHolder)
	if !ok {
		return key
	}
	secret := holder.ObfuscationSecret()
	if len(secret) == 0 {
		return key
	}
	sum := sha256.Sum256(append(append([]byte(nil), key...), secret...))
	return sum[:]
}
