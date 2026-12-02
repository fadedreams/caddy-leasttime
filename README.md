# caddy-leasttime

Least-time load balancing policy for Caddy's `reverse_proxy`.

    score = latency * (in-flight requests + 1) / weight

`latency` is an EWMA of how long each upstream took to answer. The upstream
with the lowest score gets the request. In-flight comes from Caddy's own
per-upstream request counter.

## Build

    xcaddy build --with github.com/fadedreams/caddy-leasttime

## Caddyfile

```caddyfile
:80 {
    least_time                      # observer: records latency, put it before reverse_proxy
    reverse_proxy 10.0.0.1:8080 10.0.0.2:8080 {
        lb_policy least_time {
            alpha 0.3               # EWMA smoothing, 0 < alpha <= 1
            mode header             # header | last_byte
            half_life 10s           # old samples lose half their weight per half_life
            fail_penalty 5s         # latency recorded for a failed attempt
            weight 10.0.0.2:8080 2  # optional, default 1
        }
        lb_try_duration 2s          # enables retries on another peer
        lb_try_interval 10ms
    }
}
```

JSON: selection policy `"policy": "least_time"` under
`http.reverse_proxy.selection_policies`, handler `"handler": "least_time"`
(`http.handlers.least_time`) before `reverse_proxy`.

## Behavior

- **Cold start:** a peer with no samples scores 0, so every peer is probed
  before latency decides (ties are broken by in-flight, then randomly).
- **Decay:** latency fades with `half_life`, so a once-slow peer gets traffic
  and a fresh measurement again.
- **Failures:** connect errors, timeouts and 5xx record `fail_penalty` as the
  latency. A retry within the same request goes to a peer not yet tried.
- **Client aborts** (499 or cancelled request) are ignored.
- State is global per dial address and survives config reloads.

## Stats

    curl localhost:2019/least_time/stats

## Notes / differences from the Lua version

- `tries` is not an option here: use `lb_try_duration` / `lb_retries`.
- Only the final attempt of a request contributes a latency sample (via
  `{http.reverse_proxy.upstream.latency}` / `.duration`); earlier failed
  attempts contribute `fail_penalty`.
- The `least_time` handler is required; without it only retry failures are recorded.

## Tests

    go test ./...
    test/run.sh      # needs xcaddy (or CADDY_BIN), curl, jq

## License

BSD 2-Clause (add a LICENSE file before publishing).
