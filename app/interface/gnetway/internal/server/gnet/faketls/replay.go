package faketls

import (
	"sync"
	"time"
)

// ReplayGuard remembers the randoms of hellos it let in, for as long as the
// clock window would accept them again. A censor that records a client's
// hello and sends it back to see who answers is refused, and lands on the
// fallback site like any other stranger.
type ReplayGuard struct {
	mu     sync.Mutex
	seen   map[[randomLength]byte]time.Time
	window time.Duration
}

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
	if len(g.seen) >= 4096 {
		g.forget(now)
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
