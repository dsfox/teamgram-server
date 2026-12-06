package core

import (
	"encoding/hex"
	"os"
	"strconv"
	"strings"

	"github.com/teamgram/proto/mtproto"

	"github.com/zeromicro/go-zero/core/logx"
	"google.golang.org/protobuf/proto"
)

// adoptFakeTLSFromEnvironment hands the clients the fake-TLS secret the
// gateway answers to (ICE9_FAKETLS_SECRET, hex of ee, key and domain), as a
// twin of each address this datacenter announces (#96). The plain address
// stays: a client that cannot get through in TLS - a clock too far off, a
// path that breaks it - falls back to it, and taking the secret out of the
// environment takes every client back on the next config poll.
//
// The twin keeps the address's own port (10443, the owner's choice of 4 Dec)
// and the plain address moves to the gateway's other port
// (ICE9_FAKETLS_PLAIN_PORT, 5222 unless said): Android keeps one address per
// ip:port and drops the rest (ConnectionsManager addAddressAndPort), so the
// two must not share a port, or it would have nothing to fall back on.
//
// The order is for the two clients' different habits: Android dials its list
// from the start, iOS picks among equally untried addresses from the end
// (MTContext chooseTransportScheme... iterates in reverse and keeps the first
// it saw on a tie). So the twin goes both first and last.
func adoptFakeTLSFromEnvironment() {
	text := strings.TrimSpace(os.Getenv("ICE9_FAKETLS_SECRET"))
	if text == "" {
		return
	}
	secret, err := hex.DecodeString(text)
	if err != nil || len(secret) <= 17 || secret[0] != 0xee {
		logx.Errorf("ICE9_FAKETLS_SECRET is not ee, a 16-byte key and a domain: no fake TLS in dc_options")
		return
	}

	port, err := strconv.Atoi(strings.TrimSpace(os.Getenv("ICE9_FAKETLS_PLAIN_PORT")))
	if err != nil || port <= 0 || port > 65535 {
		port = 5222
	}

	var plain, moved, twins []*mtproto.DcOption
	for _, option := range config.GetDcOptions() {
		if option.GetId() != config.GetThisDc() || len(option.GetSecret()) > 0 || option.GetCdn() || option.GetMediaOnly() {
			continue
		}
		if option.GetPort() == int32(port) {
			logx.Errorf("ICE9_FAKETLS_PLAIN_PORT %d is the address's own port: Android would keep only one of them; no twin", port)
			continue
		}
		twin := proto.Clone(option).(*mtproto.DcOption)
		twin.Secret = secret
		// Not static: Android behind a proxy dials the first static address
		// only, and behind a SOCKS5 proxy without a secret neither client
		// sends the hello this address needs. It reaches the plain one.
		twin.Static = false
		elsewhere := proto.Clone(option).(*mtproto.DcOption)
		elsewhere.Port = int32(port)
		plain = append(plain, option)
		moved = append(moved, elsewhere)
		twins = append(twins, twin)
	}
	if len(twins) == 0 {
		logx.Errorf("ICE9_FAKETLS_SECRET is set and dc_options names no plain address of this datacenter")
		return
	}
	var others []*mtproto.DcOption
	for _, option := range config.GetDcOptions() {
		if !containsOption(plain, option) {
			others = append(others, option)
		}
	}
	options := append(append(append(append([]*mtproto.DcOption{}, twins...), moved...), others...), twins...)
	config.SetDcOptions(options)
	logx.Infof("help.getConfig hands out %d address(es) in fake TLS, the plain one moved to port %d, for %s", len(twins), port, secret[17:])
}

func containsOption(options []*mtproto.DcOption, wanted *mtproto.DcOption) bool {
	for _, option := range options {
		if option == wanted {
			return true
		}
	}
	return false
}
