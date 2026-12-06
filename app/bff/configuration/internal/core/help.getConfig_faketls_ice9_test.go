package core

import (
	"bytes"
	"encoding/hex"
	"strconv"
	"testing"

	"github.com/teamgram/proto/mtproto"
)

const fakeTLSSecretHex = "ee000102030405060708090a0b0c0d0e0f696365392e7275"

func plainOption() *mtproto.DcOption {
	return mtproto.MakeTLDcOption(&mtproto.DcOption{
		Id: 1, IpAddress: "5.23.53.210", Port: 10443, Static: true,
	}).To_DcOption()
}

// With the secret set, each plain address of this datacenter gets a fake-TLS
// twin, first (Android dials from the start) and last (iOS picks the last of
// equally untried ones), and the plain one stays in between to fall back on.
// The twin keeps the port and the plain address moves to 5222: Android keeps
// one address per ip:port.
func TestTheFakeTLSSecretGoesOutBesideThePlainAddress(t *testing.T) {
	config = mtproto.TLConfig{Data2: &mtproto.Config{ThisDc: 1, DcOptions: []*mtproto.DcOption{plainOption()}}}
	t.Setenv("ICE9_FAKETLS_SECRET", fakeTLSSecretHex)

	adoptFakeTLSFromEnvironment()

	want, _ := hex.DecodeString(fakeTLSSecretHex)
	options := config.GetDcOptions()
	if len(options) != 3 {
		t.Fatalf("%d addresses, want the twin, the plain one and the twin again", len(options))
	}
	for i, wantSecret := range [][]byte{want, nil, want} {
		got := options[i]
		if !bytes.Equal(got.GetSecret(), wantSecret) {
			t.Errorf("address %d carries secret %x, want %x", i, got.GetSecret(), wantSecret)
		}
		wantPort := int32(5222)
		if wantSecret != nil {
			wantPort = 10443
		}
		if got.GetIpAddress() != "5.23.53.210" || got.GetPort() != wantPort || got.GetId() != 1 {
			t.Errorf("address %d is dc%d %s:%d", i, got.GetId(), got.GetIpAddress(), got.GetPort())
		}
	}

	// The wire form carries flags.10 and the bytes as given.
	x := mtproto.NewEncodeBuf(512)
	if err := options[0].Encode(x, 233); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(x.GetBuf(), want) {
		t.Fatal("the encoded dc_option does not carry the secret")
	}
}

// Without it, or with something that is not an ee secret, the list is the
// file's, untouched: nothing reaches a client that no gateway would answer.
func TestNoFakeTLSWithoutAUsableSecret(t *testing.T) {
	for _, text := range []string{"", "  ", "dd000102030405060708090a0b0c0d0e0f", "ee0102", "zz"} {
		config = mtproto.TLConfig{Data2: &mtproto.Config{ThisDc: 1, DcOptions: []*mtproto.DcOption{plainOption()}}}
		t.Setenv("ICE9_FAKETLS_SECRET", text)

		adoptFakeTLSFromEnvironment()

		options := config.GetDcOptions()
		if len(options) != 1 || len(options[0].GetSecret()) != 0 {
			t.Errorf("ICE9_FAKETLS_SECRET=%q changed dc_options to %d entries", text, len(options))
		}
	}
}

// Android keeps the first address of each ip:port and drops the rest: the
// plain address must not share its port with the twin, or Android has no way
// back. Told to move the plain address onto its own port, the server hands
// out no twin.
func TestTheTwinNeverSharesThePlainAddressesPort(t *testing.T) {
	config = mtproto.TLConfig{Data2: &mtproto.Config{ThisDc: 1, DcOptions: []*mtproto.DcOption{plainOption()}}}
	t.Setenv("ICE9_FAKETLS_SECRET", fakeTLSSecretHex)
	t.Setenv("ICE9_FAKETLS_PLAIN_PORT", "10443")

	adoptFakeTLSFromEnvironment()

	seen := map[string]bool{}
	for _, option := range config.GetDcOptions() {
		key := option.GetIpAddress() + ":" + strconv.Itoa(int(option.GetPort()))
		if seen[key] && len(option.GetSecret()) == 0 {
			t.Fatalf("the plain address %s comes after another of the same ip:port", key)
		}
		seen[key] = true
	}
	if len(config.GetDcOptions()) != 1 {
		t.Fatalf("%d addresses, want the plain one alone", len(config.GetDcOptions()))
	}
}

// A phone behind a SOCKS5 proxy without a secret mixes the address's secret
// into its keys but sends no TLS hello, which the gateway closes; and Android
// behind any proxy dials the first static address only (Datacenter.cpp
// getCurrentAddress). The twin is therefore not static: behind a proxy
// Android reaches the plain address, which stays static.
func TestBehindAProxyThePlainAddressIsTheStaticOne(t *testing.T) {
	config = mtproto.TLConfig{Data2: &mtproto.Config{ThisDc: 1, DcOptions: []*mtproto.DcOption{plainOption()}}}
	t.Setenv("ICE9_FAKETLS_SECRET", fakeTLSSecretHex)

	adoptFakeTLSFromEnvironment()

	var firstStatic *mtproto.DcOption
	for _, option := range config.GetDcOptions() {
		if option.GetStatic() && firstStatic == nil {
			firstStatic = option
		}
		if len(option.GetSecret()) > 0 && option.GetStatic() {
			t.Errorf("the twin on port %d is static", option.GetPort())
		}
	}
	if firstStatic == nil || len(firstStatic.GetSecret()) > 0 || firstStatic.GetPort() != 5222 {
		t.Fatalf("the first static address is %v, want the plain one on 5222", firstStatic)
	}
}
