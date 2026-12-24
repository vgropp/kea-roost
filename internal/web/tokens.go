package web

import (
	"errors"
	"net/http"
	"strings"
	"time"

	auth_ "github.com/vgropp/kea-roost/internal/auth"
	"github.com/vgropp/kea-roost/internal/manager"
)

// tokenRoutes are the only routes an API token opens, by the pattern they are
// registered with, and the scopes that open them. Everything else refuses tokens.
var tokenRoutes = map[string][]auth_.Scope{
	"GET /api/meta":                   {auth_.ScopeRead, auth_.ScopeDisconnect},
	"GET /api/dashboard":              {auth_.ScopeRead, auth_.ScopeDisconnect},
	"GET /api/devices":                {auth_.ScopeRead, auth_.ScopeDisconnect},
	"GET /api/leases":                 {auth_.ScopeRead, auth_.ScopeDisconnect},
	"GET /api/dhcp6/leases":           {auth_.ScopeRead, auth_.ScopeDisconnect},
	"POST /api/wifi/{mac}/disconnect": {auth_.ScopeDisconnect},
}

// bearer returns the API token of a request. Any other Authorization is left alone: a
// proxy in front may use Basic Auth or Bearer tokens of its own.
func bearer(r *http.Request) (string, bool) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	return token, strings.EqualFold(scheme, "Bearer") && strings.HasPrefix(token, auth_.TokenPrefix)
}

// tokenDashboard is what a token sees of the dashboard, under the same names: how the
// servers and pools are, but no configuration such as options, boot files or URLs.
type tokenDashboard struct {
	Server       tokenServer            `json:"server"`
	HA           []tokenHA              `json:"ha"`
	Servers      []tokenServer          `json:"servers"`
	Servers6     []tokenServer          `json:"servers6"`
	DHCP6        *tokenServer           `json:"dhcp6,omitempty"`
	ActiveLeases *int                   `json:"activeLeases"`
	Subnets      []tokenSubnet          `json:"subnets"`
	Subnets6     []manager.Subnet6Usage `json:"subnets6"`
	Warnings     []manager.Warning      `json:"warnings"`
}

type tokenServer struct {
	Name         string           `json:"name,omitempty"`
	Role         string           `json:"role,omitempty"`
	Reachable    bool             `json:"reachable"`
	Version      string           `json:"version,omitempty"`
	Uptime       int64            `json:"uptime,omitempty"`
	HAState      string           `json:"haState,omitempty"`
	Severity     manager.Severity `json:"severity,omitempty"`
	ActiveLeases *int             `json:"activeLeases,omitempty"`
	Differences  *int             `json:"differences,omitempty"`
	IPv6         bool             `json:"ipv6,omitempty"`
}

type tokenHA struct {
	Severity manager.Severity `json:"severity"`
	Servers  struct {
		Local struct {
			State string `json:"state"`
		} `json:"local"`
	} `json:"ha-servers"`
}

type tokenSubnet struct {
	ID       int64    `json:"id"`
	Subnet   string   `json:"subnet"`
	Assigned *int64   `json:"assigned"`
	Total    *int64   `json:"total"`
	Percent  *float64 `json:"percent"`
}

func dashboardForToken(d *manager.Dashboard) tokenDashboard {
	out := tokenDashboard{
		Server:       tokenServer{Name: d.Server.Name, Reachable: d.Server.Reachable, Version: d.Server.Version, Uptime: d.Server.Uptime},
		HA:           make([]tokenHA, len(d.HA)),
		Servers:      serversForToken(d.Servers),
		Servers6:     serversForToken(d.Servers6),
		ActiveLeases: d.ActiveLeases,
		Subnets:      make([]tokenSubnet, len(d.Subnets)),
		Subnets6:     d.Subnets6,
		Warnings:     d.Warnings,
	}
	for i, ha := range d.HA {
		out.HA[i].Severity = ha.Severity
		out.HA[i].Servers.Local.State = ha.Servers.Local.State
	}
	if s := d.DHCP6; s != nil {
		out.DHCP6 = &tokenServer{Reachable: s.Reachable, Version: s.Version, Uptime: s.Uptime, HAState: s.HAState, ActiveLeases: s.ActiveLeases}
	}
	for i, s := range d.Subnets {
		out.Subnets[i] = tokenSubnet{ID: s.ID, Subnet: s.Subnet, Assigned: s.Assigned, Total: s.Total, Percent: s.Percent}
	}
	return out
}

func serversForToken(rows []manager.ServerRow) []tokenServer {
	out := make([]tokenServer, len(rows))
	for i, r := range rows {
		out[i] = tokenServer{
			Name: r.Name, Role: r.Role, Reachable: r.Reachable, Version: r.Version, Uptime: r.Uptime,
			HAState: r.HAState, Severity: r.Severity, ActiveLeases: r.ActiveLeases, Differences: r.Differences, IPv6: r.IPv6,
		}
	}
	return out
}

func (s *server) listTokens(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.auth.Tokens.List())
}

func (s *server) createToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string      `json:"name"`
		Scope auth_.Scope `json:"scope"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	secret, err := s.auth.Tokens.Add(in.Name, in.Scope, user(r), time.Now())
	if errors.Is(err, auth_.ErrTokenExists) {
		writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
		return
	}
	if errors.Is(err, auth_.ErrInvalidToken) {
		writeJSON(w, http.StatusUnprocessableEntity, errorBody{Error: "invalid input", Problems: []string{err.Error()}})
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	s.record(user(r), "token-create", in.Name+" ("+string(in.Scope)+")")
	writeJSON(w, http.StatusOK, map[string]string{"token": secret})
}

func (s *server) deleteToken(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.auth.Tokens.Delete(name); errors.Is(err, auth_.ErrUnknownToken) {
		writeJSON(w, http.StatusNotFound, errorBody{Error: err.Error()})
		return
	} else if err != nil {
		writeError(w, err)
		return
	}
	s.record(user(r), "token-delete", name)
	w.WriteHeader(http.StatusNoContent)
}

// mayDisconnect tells whether a request may disconnect WiFi clients: admins and
// tokens with the scope for it.
func mayDisconnect(r *http.Request) bool {
	a, _ := r.Context().Value(contextKey{}).(account)
	return a.role == auth_.RoleAdmin || a.scope == auth_.ScopeDisconnect
}

func (s *server) disconnectWifi(w http.ResponseWriter, r *http.Request) {
	if !mayDisconnect(r) {
		writeJSON(w, http.StatusForbidden, errorBody{Error: "this needs the admin role or an API token with the scope disconnect"})
		return
	}
	if err := s.mgr.DisconnectWifi(r.Context(), user(r), r.PathValue("mac")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
