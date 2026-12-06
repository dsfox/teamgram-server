package gnet

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/teamgram/teamgram-server/app/interface/gnetway/internal/server/gnet/codec"
	"github.com/teamgram/teamgram-server/app/interface/gnetway/internal/server/gnet/faketls"

	"github.com/panjf2000/gnet/v2"
	"github.com/zeromicro/go-zero/core/logx"
)

// Fake TLS on the MTProto ports (#96). A client whose datacenter address
// carries an "ee" secret opens with a browser-shaped TLS ClientHello; this
// answers it, then reads the obfuscated MTProto stream out of TLS records and
// writes its answers back into them. A hello the secret does not
// authenticate - a scanner, or a censor probing what the port is - is handed
// whole to the fallback, the real HTTPS site of the secret's domain, so it
// sees an ordinary website. Everything else on the port is untouched.
//
// Switched on by ICE9_FAKETLS_SECRET (hex of ee, the 16-byte key and the
// domain, as an MTProxy link writes it) and ICE9_FAKETLS_FALLBACK (host:port
// of the real site); help.getConfig hands the same secret to the clients.

const (
	fallbackDialTimeout = 5 * time.Second
	// What the fallback may cost. A probe looks at a page, not a download;
	// a stranger who asks the site for the APK and stops reading would
	// otherwise have the gateway hold the whole answer in memory, as many
	// times over as it opens connections.
	maxSplices      = 64
	maxSplicedBytes = 1 << 20
	// How long the end of the site's answer may take to leave.
	fallbackDrainTimeout = 30 * time.Second
	// How many appended records make the seen file worth rewriting.
	compactAfter = 4096
)

// fakeTLSFront is the server's half: the secret, the replay guard and where
// strangers go.
type fakeTLSFront struct {
	secret   *faketls.Secret
	guard    *faketls.ReplayGuard
	fallback string
	random   io.Reader
	now      func() time.Time
	splices  atomic.Int32
	// Where the replay guard is kept between starts of the process
	// (ICE9_FAKETLS_SEEN_FILE): every random let in is appended at once, and
	// the file is rewritten from the guard once 4096 records have been
	// appended since the last rewrite (looked at every minute). Appended, because
	// the gateway is not told when it stops: the container's entrypoint does
	// not pass SIGTERM on, so a deploy is a kill. Without the file a hello
	// recorded before a restart is new to the guard after it, and the time
	// inside a hello is no help - it is outside the HMAC and anybody can move
	// it. Empty: the guard lives in memory only.
	seenFile   string
	seenMu     sync.Mutex
	seenAppend *os.File
	// The file could not be read at start: rewriting it from this guard
	// would replace what it holds, so it is only appended to.
	seenUnread bool
	// Records appended since the last rewrite. Every random is on disk the
	// moment it is let in, so the rewrite only keeps the file from growing,
	// and waits until it has grown by compactAfter.
	appendedSince int
}

func fakeTLSFromEnvironment() *fakeTLSFront {
	text := os.Getenv("ICE9_FAKETLS_SECRET")
	if text == "" {
		return nil
	}
	secret, err := faketls.ParseSecret(text)
	if err != nil {
		logx.Errorf("fake TLS is off: ICE9_FAKETLS_SECRET: %v", err)
		return nil
	}
	front := newFakeTLSFront(secret, os.Getenv("ICE9_FAKETLS_FALLBACK"))
	if seen := os.Getenv("ICE9_FAKETLS_SEEN_FILE"); seen != "" {
		front.useSeenFile(seen)
		go front.keepSeen()
	}
	logx.Infof("fake TLS answers hellos for %s; strangers go to %q", secret.Domain(), front.fallback)
	return front
}

func newFakeTLSFront(secret *faketls.Secret, fallback string) *fakeTLSFront {
	return &fakeTLSFront{
		secret:   secret,
		guard:    faketls.NewReplayGuard(),
		fallback: fallback,
		random:   rand.Reader,
		now:      time.Now,
	}
}

// useSeenFile has the guard kept in a file: what it holds is taken back now,
// and what is let in from here on is appended to it.
func (f *fakeTLSFront) useSeenFile(path string) {
	f.seenFile = path
	held, err := f.guard.LoadFrom(path)
	if err != nil {
		// Not rewritten from an empty guard: a read that failed once must
		// not cost the file. Appended to until a rewrite can be trusted.
		logx.Errorf("fake TLS: the seen randoms in %s could not be read, starting from none and only appending: %v", path, err)
		f.seenMu.Lock()
		defer f.seenMu.Unlock()
		f.seenUnread = true
		if err := f.openAppend(); err != nil {
			logx.Errorf("fake TLS: %s could not be opened for appending: %v", path, err)
		}
		return
	}
	logx.Infof("fake TLS: %d seen random(s) taken back from %s", held, path)
	if err := f.saveSeen(); err != nil {
		logx.Errorf("fake TLS: %s could not be written: %v", path, err)
	}
}

// saveSeen rewrites the file from the guard - the newest it holds, no
// duplicates - and appends to the new file from then on.
func (f *fakeTLSFront) saveSeen() error {
	if f.seenFile == "" {
		return nil
	}
	f.seenMu.Lock()
	defer f.seenMu.Unlock()
	if f.seenUnread {
		if f.seenAppend == nil {
			return f.openAppend()
		}
		return nil
	}
	if f.seenAppend != nil {
		_ = f.seenAppend.Close()
		f.seenAppend = nil
	}
	saved := f.guard.SaveTo(f.seenFile)
	if saved == nil {
		f.appendedSince = 0
	}
	// Appended to whatever file is there, whether or not the rewrite went:
	// a rewrite that cannot be made must not stop the appending too.
	return errors.Join(saved, f.openAppend())
}

// openAppend opens the file for appending, first cutting a record torn at
// its end, so what is appended lines up with the records before it. The
// caller holds seenMu.
func (f *fakeTLSFront) openAppend() error {
	appendTo, err := os.OpenFile(f.seenFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if info, err := appendTo.Stat(); err == nil {
		if torn := info.Size() % faketls.SeenRecordLength; torn != 0 {
			if err := appendTo.Truncate(info.Size() - torn); err != nil {
				_ = appendTo.Close()
				return err
			}
		}
	}
	f.seenAppend = appendTo
	return nil
}

// noteSeen appends a random the guard just let in.
func (f *fakeTLSFront) noteSeen(random [32]byte, at time.Time) {
	f.seenMu.Lock()
	defer f.seenMu.Unlock()
	if f.seenAppend == nil {
		return
	}
	f.appendedSince++
	if _, err := f.seenAppend.Write(faketls.SeenRecord(random, at)); err != nil {
		logx.Errorf("fake TLS: a seen random could not be appended to %s: %v", f.seenFile, err)
		// Part of it may have been written (a full disk): cut back to whole
		// records, or every record after would lie shifted.
		if info, statErr := os.Stat(f.seenFile); statErr == nil {
			if torn := info.Size() % faketls.SeenRecordLength; torn != 0 {
				_ = os.Truncate(f.seenFile, info.Size()-torn)
			}
		}
	}
}

// compactSeen rewrites the file once enough has been appended to it, and
// tries again to open a file that could not be opened before.
func (f *fakeTLSFront) compactSeen() error {
	f.seenMu.Lock()
	due := f.appendedSince >= compactAfter || f.seenAppend == nil
	f.seenMu.Unlock()
	if !due {
		return nil
	}
	return f.saveSeen()
}

// keepSeen looks every minute whether the file wants rewriting.
func (f *fakeTLSFront) keepSeen() {
	for range time.Tick(time.Minute) {
		if err := f.compactSeen(); err != nil {
			logx.Errorf("fake TLS: the seen randoms could not be saved to %s: %v", f.seenFile, err)
		}
	}
}

// accept verifies a whole hello record and remembers its random.
func (f *fakeTLSFront) accept(record []byte) (*faketls.ClientHello, error) {
	now := f.now()
	hello, err := f.secret.Verify(record, now)
	if err != nil {
		return nil, err
	}
	if !f.guard.Fresh(hello.Random, now) {
		return nil, faketls.ErrReplay
	}
	f.noteSeen(hello.Random, now)
	return hello, nil
}

// fakeTLSConn is what one connection holds once it opened with a TLS hello:
// the unwrapped stream when the hello was ours, the splice when it was not.
type fakeTLSConn struct {
	stream *faketls.Stream
	splice *fallbackSplice
}

// tlsWrap puts what the codec wrote into TLS records on a fake-TLS
// connection, and leaves it alone on any other.
func (ctx *connContext) tlsWrap(data []byte) []byte {
	if ctx.fakeTLS == nil || ctx.fakeTLS.stream == nil {
		return data
	}
	return faketls.Wrap(data)
}

// closeFakeTLS ends a splice with the connection it belonged to.
func (ctx *connContext) closeFakeTLS() {
	if ctx.fakeTLS != nil && ctx.fakeTLS.splice != nil {
		ctx.fakeTLS.splice.close()
	}
}

// fakeTLSIn is the start of onTcpData. handled says the bytes were this
// connection's TLS opening or came after one, and action is then the answer.
func (s *Server) fakeTLSIn(ctx *connContext, c gnet.Conn) (handled bool, action gnet.Action) {
	if ctx.fakeTLS != nil {
		if ctx.fakeTLS.splice != nil {
			return true, ctx.fakeTLS.splice.forward(c)
		}
		return true, s.onFakeTLSData(ctx, c)
	}
	if s.fakeTLS == nil || ctx.codec != nil {
		return false, gnet.None
	}
	buf, _ := c.Peek(-1)
	length, ok := faketls.HelloLength(buf)
	if !ok {
		return false, gnet.None
	}
	if length > faketls.MaxHelloLength {
		return true, s.fakeTLS.toFallback(ctx, c, "a hello longer than any client's")
	}
	if len(buf) < length {
		return true, gnet.None
	}

	hello, err := s.fakeTLS.accept(buf[:length])
	if err != nil {
		return true, s.fakeTLS.toFallback(ctx, c, err.Error())
	}
	answer, err := s.fakeTLS.secret.Answer(hello, s.fakeTLS.random)
	if err != nil {
		logx.Errorf("conn(%s) fake-TLS answer could not be made: %v", c, err)
		return true, gnet.Close
	}
	_, _ = c.Discard(length)
	if _, err = c.Write(answer); err != nil {
		logx.Errorf("conn(%s) fake-TLS answer could not be sent: %v", c, err)
		return true, gnet.Close
	}
	ctx.fakeTLS = &fakeTLSConn{stream: faketls.NewStream(s.fakeTLS.secret)}
	logx.Infof("conn(%s) fake-TLS hello accepted: %d bytes, sent %s ago, answered with %d",
		c, length, s.fakeTLS.now().Sub(hello.Time).Round(time.Second), len(answer))
	if c.InboundBuffered() == 0 {
		s.stillSilent(c, ctx)
		return true, gnet.None
	}
	return true, s.onFakeTLSData(ctx, c)
}

// stillSilent undoes what trafficIn did for a hello that came alone. The
// clients send it the moment they connect, before any MTProto: a pooled
// connection opened and abandoned has said nothing yet, and is reaped after
// the silent timeout, not kept for the idle one and then logged as a
// connection closed under a live client. Its first MTProto bytes count as
// traffic as usual.
func (s *Server) stillSilent(c gnet.Conn, ctx *connContext) {
	ctx.spoke = false
	oldCloseDate := ctx.closeDate
	ctx.closeDate = s.CachedNow() + kSilentConnTimeout
	s.timeoutWheel.Move(c.ConnId(), oldCloseDate, ctx.closeDate)
}

// onFakeTLSData is onTcpData for a connection that opened with our hello:
// records are unwrapped into the stream and the codec reads from that.
func (s *Server) onFakeTLSData(ctx *connContext, c gnet.Conn) (action gnet.Action) {
	stream := ctx.fakeTLS.stream
	raw, _ := c.Peek(-1)
	used, err := stream.Feed(raw)
	if used > 0 {
		// Never Discard(0): gnet then throws away everything buffered, the
		// start of a record still waiting for its end among it.
		_, _ = c.Discard(used)
	}
	if err != nil {
		logx.Errorf("conn(%s) fake-TLS stream: %v", c, err)
		return gnet.Close
	}
	if stream.Buffered() == 0 {
		return gnet.None
	}

	if ctx.codec == nil {
		ctx.codec, err = codec.CreateCodec(stream)
		if err != nil {
			metricCodecDecodeError.Inc("faketls", classifyCodecError(err))
			if errors.Is(err, codec.ErrUnexpectedEOF) {
				return gnet.None
			}
			logx.Errorf("conn(%s) create codec error under fake TLS: %v", c, err)
			return gnet.Close
		}
	}

	for {
		needAck, frame, err := ctx.codec.Decode(stream)
		if err != nil {
			metricCodecDecodeError.Inc("faketls", classifyCodecError(err))
			if errors.Is(err, codec.ErrUnexpectedEOF) {
				return gnet.None
			}
			logx.Errorf("conn(%s) frame is error under fake TLS: %v", c, err)
			return gnet.Close
		} else if frame == nil {
			return gnet.None
		} else if len(frame) < 8 {
			logx.Errorf("conn(%s) a %d-byte frame under fake TLS", c, len(frame))
			return gnet.Close
		}
		action = s.onMTPRawMessage(ctx, c, int64(binary.LittleEndian.Uint64(frame)), needAck, frame)
		if action == gnet.Close {
			logx.Errorf("conn(%s) onMTPRawMessage under fake TLS - error: action == gnet.Close", c)
			return
		}
	}
}

// toFallback hands a connection whose hello was not ours to the real site,
// the hello included. With no fallback configured it is closed.
func (f *fakeTLSFront) toFallback(ctx *connContext, c gnet.Conn, why string) gnet.Action {
	if f.fallback == "" {
		logx.Infof("conn(%s) fake-TLS hello refused (%s), closed: no fallback", c, why)
		return gnet.Close
	}
	if f.splices.Add(1) > maxSplices {
		f.splices.Add(-1)
		logx.Infof("conn(%s) fake-TLS hello refused (%s), closed: %d strangers already at the site", c, why, maxSplices)
		return gnet.Close
	}
	logx.Infof("conn(%s) fake-TLS hello refused (%s), handed to %s", c, why, f.fallback)
	// The place is given back when the connection closes, not when the site
	// is done: the site's last answer may still wait in the outbound buffer.
	splice := newFallbackSplice(func() { f.splices.Add(-1) })
	ctx.fakeTLS = &fakeTLSConn{splice: splice}
	action := splice.forward(c)
	go splice.run(f.fallback, c)
	return action
}

// fallbackSplice copies a connection to the fallback site and back. Reads
// arrive on the event loop and are queued; a goroutine of its own dials,
// writes the queue out and copies the answers back with AsyncWrite.
type fallbackSplice struct {
	pending chan []byte
	once    sync.Once
	release func()
}

func newFallbackSplice(release func()) *fallbackSplice {
	return &fallbackSplice{pending: make(chan []byte, 64), release: release}
}

// forward queues what the connection sent. A peer that sends faster than the
// site takes is closed rather than buffered without end.
func (sp *fallbackSplice) forward(c gnet.Conn) gnet.Action {
	data, _ := c.Next(-1)
	if len(data) == 0 {
		return gnet.None
	}
	select {
	case sp.pending <- append([]byte(nil), data...):
		return gnet.None
	default:
		logx.Infof("conn(%s) fallback is not keeping up, closed", c)
		return gnet.Close
	}
}

func (sp *fallbackSplice) run(address string, c gnet.Conn) {
	upstream, err := net.DialTimeout("tcp", address, fallbackDialTimeout)
	if err != nil {
		logx.Errorf("fallback %s could not be reached: %v", address, err)
		_ = c.Close()
		return
	}
	go func() {
		for data := range sp.pending {
			if _, err := upstream.Write(data); err != nil {
				break
			}
		}
		_ = upstream.Close()
	}()
	buf := make([]byte, 32*1024)
	relayed := 0
	for relayed < maxSplicedBytes {
		n, err := upstream.Read(buf[:min(len(buf), maxSplicedBytes-relayed)])
		if n > 0 {
			relayed += n
			_ = c.AsyncWrite(append([]byte(nil), buf[:n]...), nil)
		}
		if err != nil {
			// The site said all it will say, and a real site closes now.
			// Closed here at once, gnet would drop what it has not yet
			// written of the answer; so it is closed once that is out.
			_ = upstream.Close()
			closeWhenWritten(c, time.Now().Add(fallbackDrainTimeout))
			return
		}
	}
	logx.Infof("conn(%s) fallback answered %d bytes, the most a stranger is relayed; closed", c, relayed)
	_ = upstream.Close()
	_ = c.Close()
}

// closeWhenWritten closes a connection on its event loop once nothing waits
// in its outbound buffer, or at the deadline.
func closeWhenWritten(c gnet.Conn, deadline time.Time) {
	_ = c.EventLoop().Execute(context.Background(), gnet.RunnableFunc(func(context.Context) error {
		if c.OutboundBuffered() == 0 || time.Now().After(deadline) {
			return c.Close()
		}
		go func() {
			time.Sleep(50 * time.Millisecond)
			closeWhenWritten(c, deadline)
		}()
		return nil
	}))
}

// close ends the queue and gives the splice's place back; called once the
// connection itself is gone.
func (sp *fallbackSplice) close() {
	sp.once.Do(func() {
		close(sp.pending)
		if sp.release != nil {
			sp.release()
		}
	})
}
