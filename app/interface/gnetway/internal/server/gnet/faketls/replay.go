package faketls

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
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

// One remembered random on disk: its 28 signed bytes, then when it was seen
// (unix seconds, little-endian).
const savedLength = signedLength + 8

// SaveTo writes what the guard holds to a file, whole or not at all.
func (g *ReplayGuard) SaveTo(path string) error {
	g.mu.Lock()
	data := make([]byte, 0, len(g.order)*savedLength)
	for _, entry := range g.order {
		if at, ok := g.seen[entry.random]; ok && at.Equal(entry.at) {
			data = append(data, entry.random[:]...)
			data = binary.LittleEndian.AppendUint64(data, uint64(entry.at.Unix()))
		}
	}
	g.mu.Unlock()
	temporary, err := os.CreateTemp(filepath.Dir(path), ".faketls-seen-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err = temporary.Write(data); err == nil {
		err = temporary.Sync()
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

// LoadFrom takes back what SaveTo wrote, less what the window no longer
// covers, and says how many randoms it holds. A missing file is an empty one.
func (g *ReplayGuard) LoadFrom(path string, now time.Time) (int, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(data)%savedLength != 0 {
		return 0, fmt.Errorf("faketls: %s is not a list of seen randoms (%d bytes)", path, len(data))
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for ; len(data) > 0; data = data[savedLength:] {
		var random [signedLength]byte
		copy(random[:], data[:signedLength])
		at := time.Unix(int64(binary.LittleEndian.Uint64(data[signedLength:savedLength])), 0)
		if now.Sub(at) > g.window || len(g.order) >= maxRemembered {
			continue
		}
		if _, ok := g.seen[random]; !ok {
			g.seen[random] = at
			g.order = append(g.order, seenRandom{random, at})
		}
	}
	return len(g.seen), nil
}
