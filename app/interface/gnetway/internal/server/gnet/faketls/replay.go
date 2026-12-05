package faketls

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ReplayGuard remembers the randoms of hellos it let in. A censor that records
// a client's hello and sends it back to see who answers is refused, and lands
// on the fallback site like any other stranger.
//
// Nothing is forgotten for its age: the time a hello carries is outside the
// HMAC, so no clock window keeps a replay out, however late. Only the count
// is bounded; past it the oldest go first.
//
// A random is remembered by its first 28 bytes, the part the HMAC covers: the
// last four are the client's time XORed with the HMAC, and anybody who
// recorded a hello can move that time without the key - the same hello with
// another time is still the same hello.
//
// The randoms are kept in arrival order too, so evicting the oldest costs
// only what it evicts. Refusing new hellos when full instead would let
// anybody who holds the secret - and every client does - switch fake TLS off
// for everyone by sending enough of them.
type ReplayGuard struct {
	mu    sync.Mutex
	seen  map[[signedLength]byte]time.Time
	order []seenRandom
}

type seenRandom struct {
	random [signedLength]byte
	at     time.Time
}

const (
	maxRemembered = 1 << 16
	signedLength  = 28
)

func NewReplayGuard() *ReplayGuard {
	return &ReplayGuard{seen: make(map[[signedLength]byte]time.Time)}
}

// Fresh records a random and says whether it was new.
func (g *ReplayGuard) Fresh(whole [randomLength]byte, now time.Time) bool {
	var random [signedLength]byte
	copy(random[:], whole[:signedLength])
	g.mu.Lock()
	defer g.mu.Unlock()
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

// SeenRecordLength is how long one remembered random is on disk.
const SeenRecordLength = savedLength

// SeenRecord is one random as SaveTo writes it, for appending to the file
// the moment it is let in.
func SeenRecord(random [randomLength]byte, at time.Time) []byte {
	record := append([]byte(nil), random[:signedLength]...)
	return binary.LittleEndian.AppendUint64(record, uint64(at.Unix()))
}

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

// LoadFrom takes back what SaveTo wrote, and what was appended after it, and
// says how many randoms it holds; of more than it may hold, the newest. A
// missing file is an empty one, and a record torn at the end - a kill in the
// middle of an append - is dropped without losing the whole ones before it.
func (g *ReplayGuard) LoadFrom(path string) (int, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	data = data[:len(data)-len(data)%savedLength]
	if extra := len(data)/savedLength - maxRemembered; extra > 0 {
		data = data[extra*savedLength:]
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for ; len(data) > 0; data = data[savedLength:] {
		var random [signedLength]byte
		copy(random[:], data[:signedLength])
		at := time.Unix(int64(binary.LittleEndian.Uint64(data[signedLength:savedLength])), 0)
		for len(g.order) >= maxRemembered {
			g.drop()
		}
		if _, ok := g.seen[random]; !ok {
			g.seen[random] = at
			g.order = append(g.order, seenRandom{random, at})
		}
	}
	return len(g.seen), nil
}
