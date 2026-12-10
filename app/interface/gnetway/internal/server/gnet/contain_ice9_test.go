package gnet

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/teamgram/teamgram-server/app/interface/gnetway/internal/server/gnet/codec"

	"github.com/panjf2000/gnet/v2"
)

// panickingCodec is a bug in a codec, or in anything that reads a frame.
type panickingCodec struct{ reached *bool }

func (panickingCodec) Encode(codec.CodecWriter, interface{}) ([]byte, error) { return nil, nil }
func (p panickingCodec) Decode(codec.CodecReader) (bool, []byte, error) {
	*p.reached = true
	panic("a bug in a codec")
}
func (panickingCodec) EncodeQuickAck(uint32) []byte { return nil }

// openConn is a connection gnet has opened: it holds its context.
type openConn struct {
	*tlsConn
	ctx interface{}
}

func (c *openConn) Context() interface{} { return c.ctx }
func (c *openConn) ConnId() int64        { return 1 }

// A panic while a connection's bytes are read closes that connection and
// leaves the gateway serving everybody else (#315).
func TestAPanicClosesItsConnectionNotTheGateway(t *testing.T) {
	s := &Server{timeoutWheel: newTimeoutWheel()}
	reached := false
	ctx := newConnContext()
	ctx.codec = panickingCodec{reached: &reached}
	c := &openConn{tlsConn: &tlsConn{in: []byte{1, 2, 3, 4}}, ctx: ctx}
	action := survive(t, "OnTraffic", func() gnet.Action { return s.OnTraffic(c) })
	if !reached {
		t.Fatal("the codec was never reached: the test proves nothing")
	}
	if action != gnet.Close {
		t.Errorf("action %v, want the connection closed", action)
	}
}

// Every callback gnet runs on its event loop contains a panic, and every
// callback handed to the event loop goes through trigger, which does too.
func TestEveryEventLoopCallbackContainsAPanic(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	callbacks := map[string]bool{"OnOpen": false, "OnClose": false, "OnTraffic": false, "OnTick": false}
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
			if _, ok := callbacks[function.Name.Name]; ok && function.Recv != nil {
				callbacks[function.Name.Name] = defersContain(function.Body)
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				selector, ok := node.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "Trigger" {
					return true
				}
				if inner, ok := selector.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "eng" && function.Name.Name != "trigger" {
					t.Errorf("%s: %s calls eng.Trigger past trigger", fset.Position(selector.Pos()), function.Name.Name)
				}
				return true
			})
		}
	}
	for name, contained := range callbacks {
		if !contained {
			t.Errorf("%s does not begin with defer s.contain", name)
		}
	}
}

func defersContain(body *ast.BlockStmt) bool {
	if len(body.List) == 0 {
		return false
	}
	deferred, ok := body.List[0].(*ast.DeferStmt)
	if !ok {
		return false
	}
	selector, ok := deferred.Call.Fun.(*ast.SelectorExpr)
	return ok && selector.Sel.Name == "contain"
}
