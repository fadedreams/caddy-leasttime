package leasttime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/caddyserver/caddy/v2"
)

// AdminAPI exposes GET /least_time/stats on Caddy's admin endpoint.
type AdminAPI struct{}

func (AdminAPI) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "admin.api.least_time",
		New: func() caddy.Module { return new(AdminAPI) },
	}
}

func (a AdminAPI) Routes() []caddy.AdminRoute {
	return []caddy.AdminRoute{{
		Pattern: "/least_time/stats",
		Handler: caddy.AdminHandlerFunc(a.stats),
	}}
}

type peerStat struct {
	Address        string    `json:"address"`
	LatencySeconds float64   `json:"latency_seconds"`
	Samples        uint64    `json:"samples"`
	Failures       uint64    `json:"failures"`
	Updated        time.Time `json:"updated"`
}

func (AdminAPI) stats(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet {
		return caddy.APIError{
			HTTPStatus: http.StatusMethodNotAllowed,
			Err:        fmt.Errorf("method %s not allowed", r.Method),
		}
	}
	out := []peerStat{}
	peers.Range(func(k, v any) bool {
		lat, upd, n, f := v.(*peer).snapshot()
		out = append(out, peerStat{k.(string), lat, n, f, upd})
		return true
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(out)
}

var _ caddy.AdminRouter = AdminAPI{}
