package gnet

import (
	"encoding/binary"
	"fmt"

	"github.com/teamgram/proto/mtproto"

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

// The messages a connection may send before it has a key: the handshake and
// acks of its answers (#315). Anything else registered used to be decoded
// from anybody, and a decoder that believes the sender - a container of 2^31-1
// messages, gzip_packed, containers nested a million deep - ended the
// gateway with an error no recover catches.
var beforeAKey = map[mtproto.TLConstructor]bool{
	mtproto.CRC32_req_pq:               true,
	mtproto.CRC32_req_pq_multi:         true,
	mtproto.CRC32_req_DH_params:        true,
	mtproto.CRC32_set_client_DH_params: true,
	mtproto.CRC32_msgs_ack:             true,
}

// refuseBeforeAKey refuses a plain message - msg id, length, body - that is
// not the handshake's, before anything decodes it.
func refuseBeforeAKey(b []byte) error {
	if len(b) < 16 {
		return fmt.Errorf("a %d-byte message before a key", len(b))
	}
	if constructor := mtproto.TLConstructor(int32(binary.LittleEndian.Uint32(b[12:16]))); !beforeAKey[constructor] {
		return fmt.Errorf("%08x before a key: only the handshake is decoded before a key", uint32(constructor))
	}
	return nil
}
