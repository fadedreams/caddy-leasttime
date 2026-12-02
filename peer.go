package leasttime

import (
	"math"
	"sync"
	"time"
)

// peer holds the latency state of one upstream. State is global (keyed by
// dial address) so it survives config reloads, like the shared dict in the
// Lua version.
type peer struct {
	mu       sync.Mutex
	latency  float64 // seconds, raw (not decayed)
	updated  time.Time
	samples  uint64
	failures uint64
}

var peers sync.Map // string -> *peer

func getPeer(addr string) *peer {
	if v, ok := peers.Load(addr); ok {
		return v.(*peer)
	}
	v, _ := peers.LoadOrStore(addr, new(peer))
	return v.(*peer)
}

// decayFactor is 0.5^(age/halfLife): an old sample loses half its weight
// every halfLife.
func decayFactor(age, halfLife time.Duration) float64 {
	if halfLife <= 0 || age <= 0 {
		return 1
	}
	return math.Exp2(-float64(age) / float64(halfLife))
}

// current returns the decayed latency in seconds. ok is false for a peer
// that has never been measured (cold start, scores 0).
func (p *peer) current(now time.Time, halfLife time.Duration) (float64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.currentLocked(now, halfLife)
}

func (p *peer) currentLocked(now time.Time, halfLife time.Duration) (float64, bool) {
	if p.samples == 0 {
		return 0, false
	}
	return p.latency * decayFactor(now.Sub(p.updated), halfLife), true
}

// observe folds a latency sample (seconds) into the EWMA. The old value's
// weight fades with its age, so after a long idle the new sample dominates.
func (p *peer) observe(now time.Time, sample, alpha float64, halfLife time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.samples == 0 {
		p.latency = sample
	} else {
		wOld := (1 - alpha) * decayFactor(now.Sub(p.updated), halfLife)
		p.latency = (alpha*sample + wOld*p.latency) / (alpha + wOld)
	}
	p.samples++
	p.updated = now
}

// fail records the failure penalty as the peer's latency.
func (p *peer) fail(now time.Time, penalty float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.latency = penalty
	p.samples++
	p.failures++
	p.updated = now
}

func (p *peer) snapshot() (lat float64, updated time.Time, samples, failures uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.latency, p.updated, p.samples, p.failures
}
