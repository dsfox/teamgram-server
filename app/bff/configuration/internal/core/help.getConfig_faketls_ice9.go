package core

import (
	"encoding/hex"
	"os"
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

	var plain, twins []*mtproto.DcOption
	for _, option := range config.GetDcOptions() {
		if option.GetId() != config.GetThisDc() || len(option.GetSecret()) > 0 || option.GetCdn() || option.GetMediaOnly() {
			continue
		}
		twin := proto.Clone(option).(*mtproto.DcOption)
		twin.Secret = secret
		plain = append(plain, option)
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
	options := append(append(append(append([]*mtproto.DcOption{}, twins...), plain...), others...), twins...)
	config.SetDcOptions(options)
	logx.Infof("help.getConfig hands out %d address(es) in fake TLS as well, for %s", len(twins), secret[17:])
}

func containsOption(options []*mtproto.DcOption, wanted *mtproto.DcOption) bool {
	for _, option := range options {
		if option == wanted {
			return true
		}
	}
	return false
}
