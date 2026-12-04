package core

import (
	"bytes"
	"encoding/hex"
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
		if got.GetIpAddress() != "5.23.53.210" || got.GetPort() != 10443 || got.GetId() != 1 {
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
