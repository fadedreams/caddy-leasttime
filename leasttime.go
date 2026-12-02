// Package leasttime is a least-time load balancing policy for Caddy's
// reverse_proxy.
//
//	score = latency * (in-flight requests + 1) / weight
package leasttime

import (
	"fmt"
	"math/rand"
	"net/http"
	"strconv"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp/reverseproxy"
)

const (
	modeHeader   = "header"
	modeLastByte = "last_byte"

	// request-scoped variables shared by the policy and the observer
	varLast   = "least_time.last"   // upstream chosen by the latest attempt
	varTried  = "least_time.tried"  // set of upstreams tried by this request
	varPolicy = "least_time.policy" // the policy that made the choice
)

func init() {
	caddy.RegisterModule(LeastTime{})
	caddy.RegisterModule(Observer{})
	caddy.RegisterModule(AdminAPI{})
	httpcaddyfile.RegisterHandlerDirective("least_time", parseObserver)
	httpcaddyfile.RegisterDirectiveOrder("least_time", httpcaddyfile.Before, "reverse_proxy")
}

// LeastTime picks the upstream with the lowest score.
type LeastTime struct {
	// EWMA smoothing factor, 0 < alpha <= 1. Default 0.3.
	Alpha float64 `json:"alpha,omitempty"`
	// "header": time to first response header (default).
	// "last_byte": time to the full response.
	Mode string `json:"mode,omitempty"`
	// Time for an old latency sample to lose half its weight. Default 10s.
	HalfLife caddy.Duration `json:"half_life,omitempty"`
	// Latency recorded for a failed attempt. Default 5s.
	FailPenalty caddy.Duration `json:"fail_penalty,omitempty"`
	// Optional per-upstream weights keyed by dial address. Default 1.
	Weights map[string]int `json:"weights,omitempty"`
}

func (LeastTime) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.reverse_proxy.selection_policies.least_time",
		New: func() caddy.Module { return new(LeastTime) },
	}
}

func (lt *LeastTime) Provision(ctx caddy.Context) error {
	if lt.Alpha == 0 {
		lt.Alpha = 0.3
	}
	if lt.Mode == "" {
		lt.Mode = modeHeader
	}
	if lt.HalfLife == 0 {
		lt.HalfLife = caddy.Duration(10 * time.Second)
	}
	if lt.FailPenalty == 0 {
		lt.FailPenalty = caddy.Duration(5 * time.Second)
	}
	return nil
}

func (lt *LeastTime) Validate() error {
	if lt.Alpha <= 0 || lt.Alpha > 1 {
		return fmt.Errorf("alpha must satisfy 0 < alpha <= 1, got %v", lt.Alpha)
	}
	if lt.Mode != modeHeader && lt.Mode != modeLastByte {
		return fmt.Errorf("mode must be %q or %q, got %q", modeHeader, modeLastByte, lt.Mode)
	}
	if lt.HalfLife < 0 || lt.FailPenalty < 0 {
		return fmt.Errorf("half_life and fail_penalty must not be negative")
	}
	for addr, w := range lt.Weights {
		if w <= 0 {
			return fmt.Errorf("weight for %s must be positive", addr)
		}
	}
	return nil
}

func (lt *LeastTime) penalty() float64 { return time.Duration(lt.FailPenalty).Seconds() }

// candidate is the data the scoring needs, decoupled from Caddy's Upstream
// type so it can be unit tested.
type candidate struct {
	addr     string
	inflight int
	weight   int
}

func (lt *LeastTime) score(c candidate, now time.Time) float64 {
	lat, _ := getPeer(c.addr).current(now, time.Duration(lt.HalfLife)) // cold: 0
	return lat * float64(c.inflight+1) / float64(c.weight)
}

// choose returns the index of the best candidate, preferring peers this
// request has not tried yet. It returns -1 if cs is empty.
func (lt *LeastTime) choose(cs []candidate, tried map[string]struct{}, now time.Time) int {
	if i := lt.best(cs, tried, now, true); i >= 0 {
		return i
	}
	return lt.best(cs, tried, now, false)
}

func (lt *LeastTime) best(cs []candidate, tried map[string]struct{}, now time.Time, skipTried bool) int {
	best, n := -1, 0
	var bestScore float64
	var bestInflight int
	for i, c := range cs {
		if skipTried {
			if _, ok := tried[c.addr]; ok {
				continue
			}
		}
		s := lt.score(c, now)
		switch {
		case best < 0 || s < bestScore || (s == bestScore && c.inflight < bestInflight):
			best, bestScore, bestInflight, n = i, s, c.inflight, 1
		case s == bestScore && c.inflight == bestInflight:
			// full tie (typical for cold peers): pick uniformly at random
			n++
			if rand.Intn(n) == 0 {
				best = i
			}
		}
	}
	return best
}

// Select implements reverseproxy.Selector.
func (lt *LeastTime) Select(pool reverseproxy.UpstreamPool, req *http.Request, _ http.ResponseWriter) *reverseproxy.Upstream {
	ctx := req.Context()
	now := time.Now()

	// reverse_proxy only calls Select again for the same request when the
	// previous attempt failed, so penalize the peer it chose last time.
	if prev, _ := caddyhttp.GetVar(ctx, varLast).(string); prev != "" {
		getPeer(prev).fail(now, lt.penalty())
	}
	tried, _ := caddyhttp.GetVar(ctx, varTried).(map[string]struct{})
	if tried == nil {
		tried = make(map[string]struct{})
		caddyhttp.SetVar(ctx, varTried, tried)
	}

	var ups []*reverseproxy.Upstream
	var cs []candidate
	for _, u := range pool {
		if !u.Available() {
			continue
		}
		w := lt.Weights[u.Dial]
		if w <= 0 {
			w = 1
		}
		ups = append(ups, u)
		cs = append(cs, candidate{addr: u.Dial, inflight: u.NumRequests(), weight: w})
	}

	i := lt.choose(cs, tried, now)
	if i < 0 {
		return nil
	}
	tried[cs[i].addr] = struct{}{}
	caddyhttp.SetVar(ctx, varLast, cs[i].addr)
	caddyhttp.SetVar(ctx, varPolicy, lt)
	return ups[i]
}

// UnmarshalCaddyfile parses:
//
//	lb_policy least_time {
//	    alpha 0.3
//	    mode header|last_byte
//	    half_life 10s
//	    fail_penalty 5s
//	    weight 10.0.0.2:8080 2
//	}
func (lt *LeastTime) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next() // consume policy name
	if d.NextArg() {
		return d.ArgErr()
	}
	one := func() (string, error) {
		if !d.NextArg() {
			return "", d.ArgErr()
		}
		v := d.Val()
		if d.NextArg() {
			return "", d.ArgErr()
		}
		return v, nil
	}
	for nesting := d.Nesting(); d.NextBlock(nesting); {
		switch d.Val() {
		case "alpha":
			v, err := one()
			if err != nil {
				return err
			}
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return d.Errf("invalid alpha %q: %v", v, err)
			}
			lt.Alpha = f
		case "mode":
			v, err := one()
			if err != nil {
				return err
			}
			lt.Mode = v
		case "half_life":
			v, err := one()
			if err != nil {
				return err
			}
			dur, err := caddy.ParseDuration(v)
			if err != nil {
				return d.Errf("invalid half_life %q: %v", v, err)
			}
			lt.HalfLife = caddy.Duration(dur)
		case "fail_penalty":
			v, err := one()
			if err != nil {
				return err
			}
			dur, err := caddy.ParseDuration(v)
			if err != nil {
				return d.Errf("invalid fail_penalty %q: %v", v, err)
			}
			lt.FailPenalty = caddy.Duration(dur)
		case "weight":
			args := d.RemainingArgs()
			if len(args) != 2 {
				return d.ArgErr()
			}
			w, err := strconv.Atoi(args[1])
			if err != nil {
				return d.Errf("invalid weight %q: %v", args[1], err)
			}
			if lt.Weights == nil {
				lt.Weights = make(map[string]int)
			}
			lt.Weights[args[0]] = w
		default:
			return d.Errf("unrecognized subdirective %q", d.Val())
		}
	}
	return nil
}

var (
	_ caddy.Module          = (*LeastTime)(nil)
	_ caddy.Provisioner     = (*LeastTime)(nil)
	_ caddy.Validator       = (*LeastTime)(nil)
	_ reverseproxy.Selector = (*LeastTime)(nil)
	_ caddyfile.Unmarshaler = (*LeastTime)(nil)
)
