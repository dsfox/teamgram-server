package faketls

import (
	"sync"
	"time"
)

// ReplayGuard remembers the randoms of hellos it let in, for as long as the
// clock window would accept them again. A censor that records a client's
// hello and sends it back to see who answers is refused, and lands on the
// fallback site like any other stranger.
//
// A random is remembered by its first 28 bytes, the part the HMAC covers: the
// last four are the client's time XORed with the HMAC, and anybody who
// recorded a hello can move that time without the key - the same hello with
// another time is still the same hello.
//
// The randoms are kept in arrival order too, so forgetting what the window no
// longer covers costs only what it forgets. The number held is bounded; past
// it the oldest go first. Refusing new hellos instead would let anybody who
// holds the secret - and every client does - switch fake TLS off for
// everyone by sending enough of them.
type ReplayGuard struct {
	mu     sync.Mutex
	seen   map[[signedLength]byte]time.Time
	order  []seenRandom
	window time.Duration
}

type seenRandom struct {
	random [signedLength]byte
	at     time.Time
}

const (
	maxRemembered = 1 << 16
	signedLength  = 28
)

func NewReplayGuard(window time.Duration) *ReplayGuard {
	return &ReplayGuard{seen: make(map[[signedLength]byte]time.Time), window: window}
}

// Fresh records a random and says whether it was new.
func (g *ReplayGuard) Fresh(whole [randomLength]byte, now time.Time) bool {
	var random [signedLength]byte
	copy(random[:], whole[:signedLength])
	g.mu.Lock()
	defer g.mu.Unlock()
	for len(g.order) > 0 && now.Sub(g.order[0].at) > g.window {
		g.drop()
	}
	if _, ok := g.seen[random]; ok {
		return false
	}
	for len(g.order) >= maxRemembered {
		g.drop()
	}
	g.seen[random] = now
	g.order = append(g.order, seenRandom{random, now})
	return true
}

// drop forgets the oldest random, unless a newer sighting replaced it.
func (g *ReplayGuard) drop() {
	oldest := g.order[0]
	g.order = g.order[1:]
	if at, ok := g.seen[oldest.random]; ok && at.Equal(oldest.at) {
		delete(g.seen, oldest.random)
	}
}

// Size is how many randoms are held, for the tests.
func (g *ReplayGuard) Size() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.seen)
}
