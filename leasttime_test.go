package leasttime

import (
	"math"
	"testing"
	"time"
)

func newPolicy() *LeastTime {
	return &LeastTime{Alpha: 0.3, Mode: modeHeader, HalfLife: 10e9, FailPenalty: 5e9}
}

// addr returns a fresh peer address per test (peer state is global).
func addr(t *testing.T, n string) string {
	a := t.Name() + "/" + n
	peers.Delete(a)
	return a
}

func warm(a string, lat float64, now time.Time) {
	getPeer(a).observe(now, lat, 0.3, time.Hour)
}

func TestColdPeerIsProbedFirst(t *testing.T) {
	now := time.Now()
	a, b := addr(t, "a"), addr(t, "b")
	warm(a, 0.01, now)
	cs := []candidate{{a, 0, 1}, {b, 0, 1}}
	for i := 0; i < 50; i++ {
		if got := newPolicy().choose(cs, nil, now); got != 1 {
			t.Fatalf("cold peer not chosen, got %d", got)
		}
	}
}

func TestLowestScoreWins(t *testing.T) {
	now := time.Now()
	a, b := addr(t, "a"), addr(t, "b")
	warm(a, 0.01, now)
	warm(b, 0.20, now)
	if got := newPolicy().choose([]candidate{{a, 0, 1}, {b, 0, 1}}, nil, now); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
}

func TestInflightShiftsChoice(t *testing.T) {
	now := time.Now()
	a, b := addr(t, "a"), addr(t, "b")
	warm(a, 0.01, now) // 0.01*51 = 0.51
	warm(b, 0.20, now) // 0.20*1  = 0.20
	if got := newPolicy().choose([]candidate{{a, 50, 1}, {b, 0, 1}}, nil, now); got != 1 {
		t.Fatalf("got %d, want 1", got)
	}
}

func TestWeight(t *testing.T) {
	now := time.Now()
	a, b := addr(t, "a"), addr(t, "b")
	warm(a, 0.10, now)  // 0.10
	warm(b, 0.15, now)  // 0.075 with weight 2
	if got := newPolicy().choose([]candidate{{a, 0, 1}, {b, 0, 2}}, nil, now); got != 1 {
		t.Fatalf("got %d, want 1", got)
	}
}

func TestEWMA(t *testing.T) {
	now := time.Now()
	p := getPeer(addr(t, "p"))
	p.observe(now, 1.0, 0.3, time.Hour)
	p.observe(now, 2.0, 0.3, time.Hour)
	lat, _, _, _ := p.snapshot()
	if math.Abs(lat-1.3) > 1e-9 {
		t.Fatalf("ewma = %v, want 1.3", lat)
	}
}

func TestDecayHalvesPerHalfLife(t *testing.T) {
	now := time.Now()
	p := getPeer(addr(t, "p"))
	p.observe(now, 1.0, 0.3, 10*time.Second)
	got, ok := p.current(now.Add(10*time.Second), 10*time.Second)
	if !ok || math.Abs(got-0.5) > 1e-9 {
		t.Fatalf("decayed = %v ok=%v, want 0.5", got, ok)
	}
}

func TestStaleOldValueLosesWeight(t *testing.T) {
	now := time.Now()
	p := getPeer(addr(t, "p"))
	p.observe(now, 1.0, 0.3, time.Second)
	p.observe(now.Add(time.Hour), 0.1, 0.3, time.Second) // old value long forgotten
	lat, _, _, _ := p.snapshot()
	if math.Abs(lat-0.1) > 1e-6 {
		t.Fatalf("latency = %v, want ~0.1", lat)
	}
}

func TestFailRecordsPenalty(t *testing.T) {
	now := time.Now()
	p := getPeer(addr(t, "p"))
	p.observe(now, 0.01, 0.3, time.Hour)
	p.fail(now, 5)
	lat, _, _, f := p.snapshot()
	if lat != 5 || f != 1 {
		t.Fatalf("latency=%v failures=%d", lat, f)
	}
}

func TestTriedPeersAreSkipped(t *testing.T) {
	now := time.Now()
	a, b := addr(t, "a"), addr(t, "b")
	warm(a, 0.01, now)
	warm(b, 0.50, now)
	cs := []candidate{{a, 0, 1}, {b, 0, 1}}
	lt := newPolicy()
	if got := lt.choose(cs, map[string]struct{}{a: {}}, now); got != 1 {
		t.Fatalf("got %d, want untried peer 1", got)
	}
	// every peer tried: fall back to the best overall
	if got := lt.choose(cs, map[string]struct{}{a: {}, b: {}}, now); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
}

func TestEmpty(t *testing.T) {
	if got := newPolicy().choose(nil, nil, time.Now()); got != -1 {
		t.Fatalf("got %d, want -1", got)
	}
}

func TestValidate(t *testing.T) {
	lt := newPolicy()
	if err := lt.Validate(); err != nil {
		t.Fatal(err)
	}
	lt.Alpha = 1.5
	if lt.Validate() == nil {
		t.Fatal("alpha 1.5 should be invalid")
	}
	lt = newPolicy()
	lt.Mode = "nope"
	if lt.Validate() == nil {
		t.Fatal("bad mode should be invalid")
	}
}
