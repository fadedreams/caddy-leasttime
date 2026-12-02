package leasttime

import (
	"errors"
	"net/http"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// Observer is the companion handler. Place it before reverse_proxy: after the
// response it records latency (or a failure) for the upstream the policy
// chose. Client aborts (499 or a cancelled request) are ignored.
type Observer struct{}

func (Observer) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.handlers.least_time",
		New: func() caddy.Module { return new(Observer) },
	}
}

func (Observer) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next()
	if d.NextArg() {
		return d.ArgErr()
	}
	return nil
}

func parseObserver(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	var o Observer
	err := o.UnmarshalCaddyfile(h.Dispenser)
	return o, err
}

func (Observer) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	ctx := r.Context()
	// start clean so state from an earlier proxy in the same request can't leak in
	caddyhttp.SetVar(ctx, varLast, nil)
	caddyhttp.SetVar(ctx, varTried, nil)
	caddyhttp.SetVar(ctx, varPolicy, nil)

	start := time.Now()
	sw := &statusWriter{ResponseWriter: w}
	err := next.ServeHTTP(sw, r)
	end := time.Now()

	lt, _ := caddyhttp.GetVar(ctx, varPolicy).(*LeastTime)
	addr, _ := caddyhttp.GetVar(ctx, varLast).(string)
	if lt == nil || addr == "" {
		return err
	}

	status := sw.status
	if status == 0 {
		status = http.StatusOK
	}
	if err != nil {
		status = http.StatusBadGateway
		var he caddyhttp.HandlerError
		if errors.As(err, &he) && he.StatusCode != 0 {
			status = he.StatusCode
		}
	}
	if status == 499 || ctx.Err() != nil {
		return err // client abort, not the peer's fault
	}

	p := getPeer(addr)
	if status >= 500 {
		p.fail(end, lt.penalty())
		return err
	}
	if d := lt.measure(r, sw, start, end); d > 0 {
		p.observe(end, d.Seconds(), lt.Alpha, time.Duration(lt.HalfLife))
	}
	return err
}

// measure prefers the numbers reverse_proxy puts in the replacer (they cover
// only the last attempt) and falls back to our own stopwatch.
func (lt *LeastTime) measure(r *http.Request, sw *statusWriter, start, end time.Time) time.Duration {
	key := "http.reverse_proxy.upstream.latency"
	var fallback time.Duration
	if !sw.first.IsZero() {
		fallback = sw.first.Sub(start)
	}
	if lt.Mode == modeLastByte {
		key = "http.reverse_proxy.upstream.duration"
		fallback = end.Sub(start)
	}
	if repl, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
		if v, ok := repl.Get(key); ok {
			if d, ok := toDuration(v); ok && d > 0 {
				return d
			}
		}
	}
	return fallback
}

func toDuration(v any) (time.Duration, bool) {
	switch t := v.(type) {
	case time.Duration:
		return t, true
	case float64:
		return time.Duration(t * float64(time.Second)), true
	case string:
		d, err := time.ParseDuration(t)
		return d, err == nil
	}
	return 0, false
}

// statusWriter records the status code and when the headers went out.
type statusWriter struct {
	http.ResponseWriter
	status int
	first  time.Time
}

func (w *statusWriter) WriteHeader(code int) {
	if code >= 200 && w.status == 0 { // ignore 1xx informational
		w.status = code
		w.first = time.Now()
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
		w.first = time.Now()
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the real writer (hijack, flush, ...).
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var (
	_ caddyhttp.MiddlewareHandler = Observer{}
	_ caddyfile.Unmarshaler       = (*Observer)(nil)
)
