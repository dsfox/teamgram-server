// Package faketls answers the opening ice9's clients send when their
// datacenter address carries an "ee" secret: a TLS ClientHello shaped like a
// browser's, authenticated by an HMAC under the secret, after which the usual
// obfuscated MTProto stream travels inside TLS application-data records (#96).
//
// To anyone watching, the connection is an HTTPS session to the secret's
// domain. Both clients already speak it to MTProxy servers; this is the half
// that lets our own server be the one they speak it to.
package faketls

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const keyLength = 16

// ErrBadSecret is a secret that is not "ee", a 16-byte key and a domain.
var ErrBadSecret = errors.New("faketls: the secret is not ee, a 16-byte key and a domain")

// Secret is what a client and this server share: the key the hello and the
// answer are authenticated by, and the domain the hello names.
type Secret struct {
	key    [keyLength]byte
	domain string
}

// ParseSecret reads a secret in the form MTProxy links use: hex of 0xee, the
// 16-byte key, then the domain's bytes.
func ParseSecret(text string) (*Secret, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSecret, err)
	}
	if len(raw) <= 1+keyLength || raw[0] != 0xee {
		return nil, ErrBadSecret
	}
	secret := &Secret{domain: string(raw[1+keyLength:])}
	copy(secret.key[:], raw[1:1+keyLength])
	return secret, nil
}

// Domain is the name the client's hello carries as its server name.
func (s *Secret) Domain() string {
	return s.domain
}

// ObfuscationKey is the part mixed into the obfuscated stream's AES keys.
func (s *Secret) ObfuscationKey() []byte {
	return append([]byte(nil), s.key[:]...)
}

// Wire is the secret as a dc_option carries it to the clients.
func (s *Secret) Wire() []byte {
	wire := make([]byte, 0, 1+keyLength+len(s.domain))
	wire = append(wire, 0xee)
	wire = append(wire, s.key[:]...)
	return append(wire, s.domain...)
}
