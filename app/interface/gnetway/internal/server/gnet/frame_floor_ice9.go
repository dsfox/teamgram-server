package gnet

import (
	"encoding/binary"
	"fmt"

	"github.com/panjf2000/gnet/v2"
	"github.com/zeromicro/go-zero/core/logx"
)

// The shortest frames MTProto has (#315). The codecs pass any whole frame on,
// and what reads it after them slices it at fixed offsets: a shorter frame
// panics the gateway, which has no recover and serves every user. A plain
// message is auth key id 0, msg id, length and a constructor; an encrypted one
// is auth key id, msg key and at least two AES blocks, since decryption reads
// a 32-byte header.
const (
	shortestPlainFrame     = 8 + 8 + 4 + 4
	shortestEncryptedFrame = 8 + 16 + 32
)

// frameAuthKeyId reads the auth key id a frame opens with, or refuses a frame
// shorter than any message that id allows.
func frameAuthKeyId(frame []byte) (int64, error) {
	if len(frame) < shortestPlainFrame {
		return 0, fmt.Errorf("a %d-byte frame, shorter than any message", len(frame))
	}
	authKeyId := int64(binary.LittleEndian.Uint64(frame))
	if authKeyId != 0 && len(frame) < shortestEncryptedFrame {
		return 0, fmt.Errorf("a %d-byte frame under auth key %d, shorter than any encrypted message", len(frame), authKeyId)
	}
	return authKeyId, nil
}

// onFrame is where every framed transport hands over a whole frame: a frame
// too short for MTProto closes its own connection there.
func (s *Server) onFrame(ctx *connContext, c gnet.Conn, needAck bool, frame []byte) gnet.Action {
	authKeyId, err := frameAuthKeyId(frame)
	if err != nil {
		logx.Errorf("conn(%s) refused: %v", c, err)
		return gnet.Close
	}
	return s.onMTPRawMessage(ctx, c, authKeyId, needAck, frame)
}
