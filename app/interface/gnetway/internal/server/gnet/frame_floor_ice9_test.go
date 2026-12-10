package gnet

import (
	"encoding/binary"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/teamgram/proto/mtproto"
	httpcodec "github.com/teamgram/teamgram-server/app/interface/gnetway/internal/server/gnet/http"

	"github.com/panjf2000/gnet/v2"
)

const knownAuthKeyId = 0x1122334455667788

// frameOf is a frame that opens with authKeyId and is length bytes long.
func frameOf(authKeyId int64, length int) []byte {
	frame := make([]byte, length)
	if length >= 8 {
		binary.LittleEndian.PutUint64(frame, uint64(authKeyId))
	}
	return frame
}

// knownKey is a connection that already holds the auth key knownAuthKeyId
// names, the way it does after its first encrypted packet.
func knownKey() *connContext {
	ctx := newConnContext()
	ctx.putAuthKey(newAuthKeyUtil(&mtproto.AuthKeyInfo{AuthKeyId: knownAuthKeyId, AuthKey: make([]byte, 256)}))
	return ctx
}

// survive runs one packet through the gateway and fails the test, instead of
// the whole process, if it panics: in production the panic ends the gateway
// for every user (#315).
func survive(t *testing.T, name string, packet func() gnet.Action) (action gnet.Action) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s: the gateway panicked: %v", name, r)
		}
	}()
	return packet()
}

// A frame too short to be an MTProto message closes its connection on every
// transport; before #315 a 4-byte frame, or a short one naming a known auth
// key, panicked the gateway.
func TestAShortFrameClosesItsConnectionInsteadOfTheGateway(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct {
		name  string
		ctx   *connContext
		frame []byte
	}{
		{"4 bytes", newConnContext(), []byte{1, 2, 3, 4}},
		{"16 bytes under a known key", knownKey(), frameOf(knownAuthKeyId, 16)},
		{"40 bytes under a known key", knownKey(), frameOf(knownAuthKeyId, 40)},
	} {
		intermediate := binary.LittleEndian.AppendUint32([]byte{0xee, 0xee, 0xee, 0xee}, uint32(len(tc.frame)))
		conn := &tlsConn{in: append(intermediate, tc.frame...)}
		if action := survive(t, "tcp: "+tc.name, func() gnet.Action { return s.onTcpData(tc.ctx, conn) }); action != gnet.Close {
			t.Errorf("tcp: %s: action %v, want the connection closed", tc.name, action)
		}

		ctx := knownKey()
		ctx.httpCodec = new(httpcodec.HttpCodec)
		request := fmt.Appendf(nil, "POST /api HTTP/1.1\r\nHost: x\r\nContent-Length: %d\r\n\r\n", len(tc.frame))
		conn = &tlsConn{in: append(request, tc.frame...)}
		if action := survive(t, "http: "+tc.name, func() gnet.Action { return s.onHttpData(ctx, conn) }); action != gnet.Close {
			t.Errorf("http: %s: action %v, want the connection closed", tc.name, action)
		}
	}
}

// Every transport - TCP, WebSocket, fake TLS, and any added later - reaches
// onMTPRawMessage through onFrame, so none hands it a frame below the floor.
func TestEveryFrameGoesThroughTheFloor(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			function, ok := decl.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				if selector, ok := call.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "onMTPRawMessage" && function.Name.Name != "onFrame" {
					t.Errorf("%s: %s hands a frame to onMTPRawMessage past onFrame's floor", fset.Position(call.Pos()), function.Name.Name)
				}
				return true
			})
		}
	}
}

// The floor is MTProto's shortest messages and not a byte more: a plain one
// is auth key id 0, msg id, length and a constructor (24 bytes); an encrypted
// one is auth key id, msg key and two AES blocks (56 bytes), the least that
// holds the 32-byte header its decryption reads.
func TestTheFloorIsTheShortestMessage(t *testing.T) {
	for _, tc := range []struct {
		authKeyId int64
		length    int
		refused   bool
	}{
		{0, 7, true},
		{0, 23, true},
		{0, 24, false},
		{knownAuthKeyId, 55, true},
		{knownAuthKeyId, 56, false},
	} {
		authKeyId, err := frameAuthKeyId(frameOf(tc.authKeyId, tc.length))
		if refused := err != nil; refused != tc.refused {
			t.Errorf("auth key id %x, %d bytes: refused %v (%v), want %v", tc.authKeyId, tc.length, refused, err, tc.refused)
		} else if !refused && authKeyId != tc.authKeyId {
			t.Errorf("auth key id %x, %d bytes: read %x", tc.authKeyId, tc.length, authKeyId)
		}
	}
}
