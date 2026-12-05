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
// Forgetting walks the whole map, so it runs at most once a minute; and the
// map is bounded: past maxRemembered randoms a new hello is refused like a
// replay. Its client still has the plain transport, and nobody's flood can
// make every connection pay for a walk under the one lock.
type ReplayGuard struct {
	mu       sync.Mutex
	seen     map[[randomLength]byte]time.Time
	window   time.Duration
	forgotAt time.Time
}

const (
	maxRemembered = 1 << 16
	forgetEvery   = time.Minute
)

func NewReplayGuard(window time.Duration) *ReplayGuard {
	return &ReplayGuard{seen: make(map[[randomLength]byte]time.Time), window: window}
}

// Fresh records a random and says whether it was new.
func (g *ReplayGuard) Fresh(random [randomLength]byte, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if at, ok := g.seen[random]; ok && now.Sub(at) <= g.window {
		return false
	}
	if now.Sub(g.forgotAt) >= forgetEvery {
		g.forget(now)
		g.forgotAt = now
	}
	if len(g.seen) >= maxRemembered {
		return false
	}
	g.seen[random] = now
	return true
}

// forget drops what the window no longer covers.
func (g *ReplayGuard) forget(now time.Time) {
	for random, at := range g.seen {
		if now.Sub(at) > g.window {
			delete(g.seen, random)
		}
	}
}

// Size is how many randoms are held, for the tests.
func (g *ReplayGuard) Size() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.seen)
}
