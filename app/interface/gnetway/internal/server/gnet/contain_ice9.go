package gnet

import (
	"runtime/debug"

	"github.com/panjf2000/gnet/v2"
	"github.com/zeromicro/go-zero/core/logx"
)

// A panic on gnet's event loop ends the gateway process, which serves every
// user: gnet has no recover (#315). contain is deferred at the top of every
// callback gnet runs there, and trigger puts it around every callback handed
// to the loop, so a panic closes the connection it came from and is logged
// with its stack. Pool tasks need nothing: ants recovers its own workers. A
// fatal error such as running out of memory is beyond any recover; the
// decoders' bounds keep those away.

// contain recovers a panic in a callback on the event loop. With action, the
// connection it came from is closed; without, the panic is only logged.
func (s *Server) contain(where string, c gnet.Conn, action *gnet.Action) {
	r := recover()
	if r == nil {
		return
	}
	conn := "-"
	if c != nil {
		conn = c.String()
	}
	logx.Errorf("conn(%s) %s: contained a panic, the connection is closed: %v\n%s", conn, where, r, debug.Stack())
	if action != nil {
		*action = gnet.Close
	}
}

// trigger runs cb on the connection's event loop, as eng.Trigger does, with
// a panic in it contained to that connection.
func (s *Server) trigger(connId int64, cb func(c gnet.Conn)) {
	s.eng.Trigger(connId, func(c gnet.Conn) {
		action := gnet.None
		defer func() {
			if action == gnet.Close {
				_ = c.Close()
			}
		}()
		defer s.contain("a callback on the event loop", c, &action)
		cb(c)
	})
}
