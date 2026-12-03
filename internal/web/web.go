// Package web provides the HTTP API and serves the embedded user interface.
package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	auth_ "github.com/vgropp/kea-roost/internal/auth"
	"github.com/vgropp/kea-roost/internal/kea"
	"github.com/vgropp/kea-roost/internal/manager"
)

//go:embed static
var static embed.FS

const (
	maxBodySize = 1 << 20
	auditLimit  = 5000
)

// Auth holds the accounts of the interface and the login of /metrics.
type Auth struct {
	Users *auth_.Users
	// Tokens are the logins of programs, which reach a few routes only.
	Tokens *auth_.Tokens
	// SetupCode lets the first visitor create the first admin, while no account exists.
	// It is only printed to the log, so that only somebody with access to the server
	// can claim the instance.
	SetupCode string
	// TrustedProxies may name the client in X-Forwarded-For. Without them every request
	// counts with the address it comes from, which behind a proxy is the proxy.
	TrustedProxies []netip.Prefix
	// MetricsUser is the login of /metrics, which it opens and nothing else. The login
	// of the interface does not work there. Without it, /metrics is open.
	MetricsUser     string
	MetricsPassword string
	// MetricsOff removes /metrics altogether.
	MetricsOff bool
	// OIDC turns on single sign-on.
	OIDC *OIDC
	// PasswordLoginOff leaves single sign-on as the only login.
	PasswordLoginOff bool
}

type server struct {
	mgr      *manager.Manager
	auth     Auth
	sessions *auth_.Sessions
	limiter  *auth_.Limiter
	totp     *totpState
	oidc     *oidcState
}

type contextKey struct{}

// account is the logged-in user of a request, or its API token. A token has a scope
// and no role, so whatever asks for a role refuses it.
type account struct {
	name  string
	role  auth_.Role
	scope auth_.Scope
}

// New builds the handler of the manager. basePath is the subpath a reverse proxy
// serves it under, if the proxy does not strip that path itself.
func New(mgr *manager.Manager, auth Auth, basePath string) http.Handler {
	s := &server{
		mgr: mgr, auth: auth,
		sessions: auth_.NewSessions(sessionIdle, sessionAbsolute, time.Now),
		limiter:  auth_.NewLimiter(mgr.LoginLimits, time.Now),
		totp:     newTOTPState(),
		oidc:     newOIDCState(auth.OIDC),
	}
	assets, _ := fs.Sub(static, "static")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/meta", s.meta)
	mux.HandleFunc("GET /api/session", s.session)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/login/totp", s.loginTOTP)
	mux.HandleFunc("GET /api/login/oidc", s.startOIDC)
	mux.HandleFunc("GET /api/login/oidc/callback", s.oidcCallback)
	mux.HandleFunc("GET /api/account", s.accountInfo)
	mux.HandleFunc("POST /api/account/totp", s.startTOTP)
	mux.HandleFunc("GET /api/account/totp/qr", s.totpQR)
	mux.HandleFunc("POST /api/account/totp/confirm", s.confirmTOTP)
	mux.HandleFunc("DELETE /api/account/totp", s.removeTOTP)
	mux.HandleFunc("POST /api/account/sso-link", s.startLink)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("POST /api/setup", s.setup)
	mux.HandleFunc("PUT /api/account/password", s.changePassword)
	mux.HandleFunc("GET /api/users", s.writer(s.listUsers))
	mux.HandleFunc("POST /api/users", s.writer(s.createUser))
	mux.HandleFunc("PUT /api/users/{name}", s.writer(s.updateUser))
	mux.HandleFunc("DELETE /api/users/{name}", s.writer(s.deleteUser))
	mux.HandleFunc("GET /api/tokens", s.writer(s.listTokens))
	mux.HandleFunc("POST /api/tokens", s.writer(s.createToken))
	mux.HandleFunc("DELETE /api/tokens/{name}", s.writer(s.deleteToken))
	mux.HandleFunc("GET /api/dashboard", s.dashboard)
	mux.HandleFunc("GET /api/leases", s.leases)
	mux.HandleFunc("GET /api/reservations", s.reservations)
	mux.HandleFunc("GET /api/subnets", s.subnets)
	mux.HandleFunc("GET /api/devices", s.devices)
	mux.HandleFunc("POST /api/wifi/{mac}/disconnect", s.disconnectWifi)
	mux.HandleFunc("GET /api/dhcp6/leases", s.dhcp6(func(ctx context.Context) (any, error) { return s.mgr.Leases6(ctx) }))
	mux.HandleFunc("GET /api/dhcp6/reservations", s.dhcp6(func(ctx context.Context) (any, error) { return s.mgr.Reservations6(ctx) }))
	mux.HandleFunc("POST /api/dhcp6/reservations", s.writer(s.createReservation6))
	mux.HandleFunc("POST /api/dhcp6/reservations/check", s.writer(readCached(s.checkReservation6)))
	mux.HandleFunc("PUT /api/dhcp6/reservations/{subnet}/{type}/{id}", s.writer(s.updateReservation6))
	mux.HandleFunc("DELETE /api/dhcp6/reservations/{subnet}/{type}/{id}", s.writer(s.deleteReservation6))
	mux.HandleFunc("GET /api/dhcp6/subnets", s.dhcp6(func(ctx context.Context) (any, error) { return s.mgr.Subnets6(ctx) }))
	mux.HandleFunc("DELETE /api/dhcp6/leases/{ip}", s.writer(s.deleteLease6))
	mux.HandleFunc("GET /api/dhcp6/clients/{ip}", s.client6)
	mux.HandleFunc("POST /api/dhcp6/subnets/{subnet}/check", s.writer(readCached(s.checkSubnet6)))
	mux.HandleFunc("PUT /api/dhcp6/subnets/{subnet}", s.writer(s.updateSubnet6))
	mux.HandleFunc("GET /api/dhcp6/servers", s.dhcp6(func(ctx context.Context) (any, error) { return s.mgr.Servers6(ctx) }))
	mux.HandleFunc("POST /api/dhcp6/servers/{name}/ha/{action}", s.writer(s.haAction6))
	mux.HandleFunc("POST /api/dhcp6/servers/{name}/sync", s.writer(s.syncServer6))
	mux.HandleFunc("GET /api/dhcp6/servers/{name}/logging", s.writer(s.logging(true)))
	mux.HandleFunc("PUT /api/dhcp6/servers/{name}/logging", s.writer(s.updateLogging(true)))
	mux.HandleFunc("DELETE /api/leases/{ip}", s.writer(s.deleteLease))
	mux.HandleFunc("POST /api/reservations", s.writer(s.createReservation))
	mux.HandleFunc("POST /api/reservations/check", s.writer(readCached(s.checkReservation)))
	mux.HandleFunc("POST /api/reservations/{subnet}/{type}/{id}/check", s.writer(readCached(s.checkReservationUpdate)))
	mux.HandleFunc("PUT /api/reservations/{subnet}/{type}/{id}", s.writer(s.updateReservation))
	mux.HandleFunc("DELETE /api/reservations/{subnet}/{type}/{id}", s.writer(s.deleteReservation))
	mux.HandleFunc("POST /api/subnets/{subnet}/check", s.writer(readCached(s.checkSubnet)))
	mux.HandleFunc("PUT /api/subnets/{subnet}", s.writer(s.updateSubnet))
	mux.HandleFunc("GET /api/classes", s.classes)
	mux.HandleFunc("POST /api/classes", s.writer(s.createClass))
	mux.HandleFunc("PUT /api/classes/{name}", s.writer(s.updateClass))
	mux.HandleFunc("DELETE /api/classes/{name}", s.writer(s.deleteClass))
	mux.HandleFunc("POST /api/config/write", s.writer(s.persist))
	mux.HandleFunc("GET /api/options/global", s.globalOptions(false))
	mux.HandleFunc("PUT /api/options/global", s.writer(s.updateGlobalOptions(false)))
	mux.HandleFunc("GET /api/dhcp6/options/global", s.globalOptions(true))
	mux.HandleFunc("PUT /api/dhcp6/options/global", s.writer(s.updateGlobalOptions(true)))
	mux.HandleFunc("GET /api/servers", s.servers)
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/subnets/{subnet}/map", s.subnetMap)
	mux.HandleFunc("GET /api/settings", s.settings)
	mux.HandleFunc("PUT /api/settings", s.writer(s.updateSettings))
	mux.HandleFunc("POST /api/findings/hide", s.writer(s.hideFinding))
	mux.HandleFunc("GET /api/clients/{id}", s.client)
	mux.HandleFunc("POST /api/servers/{name}/ha/{action}", s.writer(s.haAction))
	mux.HandleFunc("POST /api/servers/{name}/sync", s.writer(s.syncServer))
	mux.HandleFunc("GET /api/servers/{name}/logging", s.writer(s.logging(false)))
	mux.HandleFunc("PUT /api/servers/{name}/logging", s.writer(s.updateLogging(false)))
	mux.HandleFunc("GET /api/audit", s.writer(s.audit))
	mux.HandleFunc("GET /api/backups", s.writer(s.backups))
	mux.HandleFunc("GET /api/backups/{name}", s.writer(s.backup))
	mux.Handle("GET /", revalidate(http.FileServerFS(assets)))

	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusForbidden, errorBody{Error: "cross-origin request rejected; behind a reverse proxy, pass the original Host or X-Forwarded-Host header"})
	}))
	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	root.Handle("/", protection.Handler(s.authenticate(mux, noStore(cacheReads(mux)))))
	if !auth.MetricsOff {
		root.HandleFunc("GET /metrics", readCached(s.metricsLogin))
	}
	return forwardedHost(mount(basePath, secureHeaders(root)))
}

// cacheReads lets a GET ask Kea each read command once, however many parts of
// the page need its answer. Changes never get this: they must see what they wrote.
func cacheReads(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			readCached(next.ServeHTTP)(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// readCached gives a check, which reads only, the cache of a GET.
func readCached(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, r.WithContext(kea.WithReadCache(r.Context())))
	}
}

// noStore keeps API answers out of caches: they hold client data, and backups hold
// the credentials of the Kea configuration.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// revalidate keeps a browser from running an old frontend after an update.
func revalidate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

// forwardedHost restores the host the browser used. A reverse proxy that rewrites
// Host would otherwise make every write look cross-origin. A foreign page cannot
// use this to get around the check: setting the header cross-origin needs a CORS
// preflight, which the manager never allows.
func forwardedHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ","); host != "" {
			r.Host = strings.TrimSpace(host)
		}
		next.ServeHTTP(w, r)
	})
}

// mount serves next below basePath and keeps /healthz at the root for the
// container health check.
func mount(basePath string, next http.Handler) http.Handler {
	if basePath == "" {
		return next
	}
	mux := http.NewServeMux()
	mux.Handle("/healthz", next)
	mux.Handle(basePath+"/", http.StripPrefix(basePath, next))
	return mux
}

func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// hasLogin checks the Basic Auth of a request. It compares in constant time and always
// both values, so that the response time gives away no characters.
func hasLogin(r *http.Request, wantUser, wantPassword string) bool {
	user, password, ok := r.BasicAuth()
	userMatches := subtle.ConstantTimeCompare([]byte(user), []byte(wantUser))
	passwordMatches := subtle.ConstantTimeCompare([]byte(password), []byte(wantPassword))
	return ok && userMatches&passwordMatches == 1
}

func (s *server) metricsLogin(w http.ResponseWriter, r *http.Request) {
	if s.auth.MetricsUser != "" && !hasLogin(r, s.auth.MetricsUser, s.auth.MetricsPassword) {
		w.Header().Set("WWW-Authenticate", `Basic realm="Kea Roost metrics", charset="UTF-8"`)
		writeJSON(w, http.StatusUnauthorized, errorBody{Error: "login required"})
		return
	}
	s.metrics(w, r)
}

// Paths that work without a session: the interface itself and what it needs to log in.
var publicAPI = map[string]bool{"/api/session": true, "/api/login": true, "/api/login/totp": true, "/api/login/oidc": true, "/api/login/oidc/callback": true, "/api/logout": true, "/api/setup": true}

// authenticate finds out who sends a request. With an API token only the token counts,
// never a session next to it, and only for the routes of tokenRoutes in mux.
func (s *server) authenticate(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secret, ok := bearer(r); ok {
			token, ok := s.auth.Tokens.Verify(secret)
			if !ok {
				slog.Warn("invalid API token", "address", strings.TrimPrefix(s.clientKey(r), "address "))
				writeJSON(w, http.StatusUnauthorized, errorBody{Error: "invalid API token"})
				return
			}
			if _, pattern := mux.Handler(r); !slices.Contains(tokenRoutes[pattern], token.Scope) {
				writeJSON(w, http.StatusForbidden, errorBody{Error: "the API token does not allow this"})
				return
			}
			a := account{name: "token:" + token.Name, scope: token.Scope}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextKey{}, a)))
			return
		}
		if a, ok := s.account(r); ok {
			r = r.WithContext(context.WithValue(r.Context(), contextKey{}, a))
		} else if strings.HasPrefix(r.URL.Path, "/api/") && !publicAPI[r.URL.Path] {
			writeJSON(w, http.StatusUnauthorized, errorBody{Error: "login required"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// writer guards everything that changes Kea or exposes configuration contents.
func (s *server) writer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a, _ := r.Context().Value(contextKey{}).(account); a.role != auth_.RoleAdmin {
			writeJSON(w, http.StatusForbidden, errorBody{Error: "this needs the admin role"})
			return
		}
		next(w, r)
	}
}

func user(r *http.Request) string {
	a, _ := r.Context().Value(contextKey{}).(account)
	return a.name
}

type errorBody struct {
	Error    string   `json:"error"`
	Problems []string `json:"problems,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Debug("write response", "error", err)
	}
}

func writeError(w http.ResponseWriter, err error) {
	var validation *manager.ValidationError
	switch {
	case errors.As(err, &validation):
		writeJSON(w, http.StatusUnprocessableEntity, errorBody{Error: "invalid input", Problems: validation.Problems})
	case errors.Is(err, manager.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorBody{Error: "entry not found"})
	case errors.Is(err, manager.ErrARPMonitorDisabled), errors.Is(err, manager.ErrDisconnectDisabled), errors.Is(err, manager.ErrNotConnected):
		writeJSON(w, http.StatusNotFound, errorBody{Error: err.Error()})
	case errors.Is(err, manager.ErrConfigSourced):
		// the entry works in Kea, it is only not ours to change here
		writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
	default:
		if _, ok := errors.AsType[*kea.CommandError](err); !ok {
			slog.Warn("kea request", "error", err)
		}
		writeJSON(w, http.StatusBadGateway, errorBody{Error: err.Error()})
	}
}

func writeResult(w http.ResponseWriter, res *manager.Result) {
	status := http.StatusOK
	if res.Status != manager.StatusOK {
		status = http.StatusBadGateway
	}
	writeJSON(w, status, res)
}

func (s *server) meta(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"serverName":        s.mgr.ServerName(),
		"writable":          currentRole(r) == auth_.RoleAdmin,
		"role":              currentRole(r),
		"devices":           s.mgr.DevicesEnabled(),
		"disconnect":        s.mgr.DisconnectEnabled() && mayDisconnect(r),
		"dhcp6":             s.mgr.HasDHCP6(),
		"reservationTarget": s.mgr.ReservationTarget(),
		"version":           s.mgr.Version(),
		"user":              user(r),
	})
}

func (s *server) dashboard(w http.ResponseWriter, r *http.Request) {
	d := s.mgr.Dashboard(r.Context())
	if a, _ := r.Context().Value(contextKey{}).(account); a.scope != "" {
		writeJSON(w, http.StatusOK, dashboardForToken(d))
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *server) leases(w http.ResponseWriter, r *http.Request) {
	list, err := s.mgr.LeasesWithReservations(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) reservations(w http.ResponseWriter, r *http.Request) {
	list, err := s.mgr.Reservations(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) subnets(w http.ResponseWriter, r *http.Request) {
	list, err := s.mgr.Subnets(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// dhcp6 serves a read of kea-dhcp6, or 404 when none is configured.
func (s *server) dhcp6(read func(context.Context) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.mgr.HasDHCP6() {
			writeJSON(w, http.StatusNotFound, errorBody{Error: "no DHCPv6 server configured, see KEA6_URL"})
			return
		}
		list, err := read(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	}
}

func readInput6(w http.ResponseWriter, r *http.Request) (*manager.Reservation6Input, bool) {
	var in manager.Reservation6Input
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "cannot read request"})
		return nil, false
	}
	return &in, true
}

func (s *server) checkReservation6(w http.ResponseWriter, r *http.Request) {
	in, ok := readInput6(w, r)
	if !ok {
		return
	}
	check, err := s.mgr.CheckReservation6(r.Context(), *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, check)
}

func (s *server) createReservation6(w http.ResponseWriter, r *http.Request) {
	in, ok := readInput6(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.CreateReservation6(r.Context(), user(r), *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) updateReservation6(w http.ResponseWriter, r *http.Request) {
	in, ok := readInput6(w, r)
	if !ok {
		return
	}
	subnet, ok := subnetParam(w, r)
	if !ok {
		return
	}
	in.SubnetID, in.IdentifierType, in.Identifier = subnet, r.PathValue("type"), r.PathValue("id")
	res, err := s.mgr.UpdateReservation6(r.Context(), user(r), *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) deleteReservation6(w http.ResponseWriter, r *http.Request) {
	subnet, ok := subnetParam(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.DeleteReservation6(r.Context(), user(r), subnet, r.PathValue("type"), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) devices(w http.ResponseWriter, r *http.Request) {
	list, err := s.mgr.Devices(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) deleteLease(w http.ResponseWriter, r *http.Request) {
	if err := s.mgr.DeleteLease(r.Context(), user(r), r.PathValue("ip")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteLease6 takes ?type=prefix for a delegated prefix.
func (s *server) deleteLease6(w http.ResponseWriter, r *http.Request) {
	if err := s.mgr.DeleteLease6(r.Context(), user(r), r.PathValue("ip"), r.URL.Query().Get("type") == "prefix"); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func readInput(w http.ResponseWriter, r *http.Request) (*manager.ReservationInput, bool) {
	var in manager.ReservationInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "cannot read request"})
		return nil, false
	}
	return &in, true
}

func (s *server) writeCheck(w http.ResponseWriter, r *http.Request, in *manager.ReservationInput, update bool) {
	warnings, hints, err := s.mgr.CheckReservation(r.Context(), *in, update)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"warnings": warnings, "hints": hints})
}

func (s *server) checkReservation(w http.ResponseWriter, r *http.Request) {
	if in, ok := readInput(w, r); ok {
		s.writeCheck(w, r, in, false)
	}
}

func (s *server) checkReservationUpdate(w http.ResponseWriter, r *http.Request) {
	in, ok := readInput(w, r)
	if !ok {
		return
	}
	subnet, ok := subnetParam(w, r)
	if !ok {
		return
	}
	in.SubnetID, in.IdentifierType, in.Identifier = subnet, r.PathValue("type"), r.PathValue("id")
	s.writeCheck(w, r, in, true)
}

func (s *server) createReservation(w http.ResponseWriter, r *http.Request) {
	in, ok := readInput(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.CreateReservation(r.Context(), user(r), *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func subnetParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("subnet"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "invalid subnet ID"})
		return 0, false
	}
	return id, true
}

func (s *server) updateReservation(w http.ResponseWriter, r *http.Request) {
	in, ok := readInput(w, r)
	if !ok {
		return
	}
	subnet, ok := subnetParam(w, r)
	if !ok {
		return
	}
	in.SubnetID, in.IdentifierType, in.Identifier = subnet, r.PathValue("type"), r.PathValue("id")
	res, err := s.mgr.UpdateReservation(r.Context(), user(r), *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) deleteReservation(w http.ResponseWriter, r *http.Request) {
	subnet, ok := subnetParam(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.DeleteReservation(r.Context(), user(r), subnet, r.PathValue("type"), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func readSubnet(w http.ResponseWriter, r *http.Request) (int64, *manager.SubnetInput, bool) {
	id, ok := subnetParam(w, r)
	if !ok {
		return 0, nil, false
	}
	var in manager.SubnetInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "cannot read request"})
		return 0, nil, false
	}
	return id, &in, true
}

func readSubnet6(w http.ResponseWriter, r *http.Request) (int64, *manager.Subnet6Input, bool) {
	id, ok := subnetParam(w, r)
	if !ok {
		return 0, nil, false
	}
	var in manager.Subnet6Input
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "cannot read request"})
		return 0, nil, false
	}
	return id, &in, true
}

func (s *server) checkSubnet6(w http.ResponseWriter, r *http.Request) {
	id, in, ok := readSubnet6(w, r)
	if !ok {
		return
	}
	warnings, err := s.mgr.CheckSubnet6(r.Context(), id, *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"warnings": warnings})
}

func (s *server) updateSubnet6(w http.ResponseWriter, r *http.Request) {
	id, in, ok := readSubnet6(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.UpdateSubnet6(r.Context(), user(r), id, *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) subnetMap(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("subnet"), 10, 64)
	if err != nil {
		writeError(w, manager.ErrNotFound)
		return
	}
	list, err := s.mgr.SubnetMap(r.Context(), id, r.URL.Query().Get("block"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) checkSubnet(w http.ResponseWriter, r *http.Request) {
	id, in, ok := readSubnet(w, r)
	if !ok {
		return
	}
	warnings, err := s.mgr.CheckSubnet(r.Context(), id, *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"warnings": warnings})
}

func (s *server) updateSubnet(w http.ResponseWriter, r *http.Request) {
	id, in, ok := readSubnet(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.UpdateSubnet(r.Context(), user(r), id, *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) classes(w http.ResponseWriter, r *http.Request) {
	list, err := s.mgr.Classes(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func readClass(w http.ResponseWriter, r *http.Request) (*manager.ClassInput, bool) {
	var in manager.ClassInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "cannot read request"})
		return nil, false
	}
	return &in, true
}

func (s *server) createClass(w http.ResponseWriter, r *http.Request) {
	in, ok := readClass(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.CreateClass(r.Context(), user(r), *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) updateClass(w http.ResponseWriter, r *http.Request) {
	in, ok := readClass(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.UpdateClass(r.Context(), user(r), r.PathValue("name"), *in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) deleteClass(w http.ResponseWriter, r *http.Request) {
	res, err := s.mgr.DeleteClass(r.Context(), user(r), r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) persist(w http.ResponseWriter, r *http.Request) {
	writeResult(w, s.mgr.Persist(r.Context(), user(r)))
}

// globalOptions serves the global options of kea-dhcp4 or, with v6, kea-dhcp6.
func (s *server) globalOptions(v6 bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		options, err := s.mgr.GlobalOptions(r.Context(), v6)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, options)
	}
}

func (s *server) updateGlobalOptions(v6 bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Options []manager.ReservationOption `json:"options"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: "cannot read request"})
			return
		}
		res, err := s.mgr.UpdateGlobalOptions(r.Context(), user(r), v6, in.Options)
		if err != nil {
			writeError(w, err)
			return
		}
		writeResult(w, res)
	}
}

func (s *server) servers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.mgr.Servers(r.Context()))
}

func (s *server) haAction(w http.ResponseWriter, r *http.Request) {
	res, err := s.mgr.RunHA(r.Context(), user(r), r.PathValue("name"), r.PathValue("action"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) haAction6(w http.ResponseWriter, r *http.Request) {
	res, err := s.mgr.RunHA6(r.Context(), user(r), r.PathValue("name"), r.PathValue("action"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

// logging serves the loggers of one server. Only writers see it: it names the
// log files of the server.
func (s *server) logging(v6 bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		logging, err := s.mgr.Logging(r.Context(), r.PathValue("name"), v6)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, logging)
	}
}

func (s *server) updateLogging(v6 bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Loggers []manager.Logger `json:"loggers"`
			Save    bool             `json:"save"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: "cannot read request"})
			return
		}
		res, err := s.mgr.UpdateLogging(r.Context(), user(r), r.PathValue("name"), v6, in.Loggers, in.Save)
		if err != nil {
			writeError(w, err)
			return
		}
		writeResult(w, res)
	}
}

func (s *server) syncServer6(w http.ResponseWriter, r *http.Request) {
	res, err := s.mgr.SyncServer6(r.Context(), user(r), r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) settings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.mgr.SettingFields())
}

func (s *server) updateSettings(w http.ResponseWriter, r *http.Request) {
	var values map[string]int
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&values); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "invalid JSON"})
		return
	}
	if err := s.mgr.UpdateSettings(user(r), values); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.mgr.SettingFields())
}

func (s *server) metrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	if _, err := w.Write(s.mgr.Metrics(r.Context())); err != nil {
		slog.Debug("write metrics", "error", err)
	}
}

func (s *server) hideFinding(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Rule   string `json:"rule"`
		Target string `json:"target"`
		Hidden bool   `json:"hidden"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "invalid JSON"})
		return
	}
	if err := s.mgr.HideFinding(user(r), in.Rule, in.Target, in.Hidden); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"hidden": in.Hidden})
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.mgr.Health(r.Context()))
}

func (s *server) client6(w http.ResponseWriter, r *http.Request) {
	client, err := s.mgr.Client6(r.Context(), r.PathValue("ip"))
	if err != nil {
		writeError(w, err)
		return
	}
	// the history comes from the audit log, which only admins see
	if currentRole(r) != auth_.RoleAdmin {
		client.History = []manager.AuditEntry{}
	}
	writeJSON(w, http.StatusOK, client)
}

func (s *server) client(w http.ResponseWriter, r *http.Request) {
	client, err := s.mgr.Client(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	// the history comes from the audit log, which only admins see
	if currentRole(r) != auth_.RoleAdmin {
		client.History = []manager.AuditEntry{}
	}
	writeJSON(w, http.StatusOK, client)
}

func (s *server) syncServer(w http.ResponseWriter, r *http.Request) {
	res, err := s.mgr.SyncServer(r.Context(), user(r), r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeResult(w, res)
}

func (s *server) audit(w http.ResponseWriter, _ *http.Request) {
	entries, err := s.mgr.Store().AuditTail(auditLimit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errorBody{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *server) backups(w http.ResponseWriter, _ *http.Request) {
	list, err := s.mgr.Store().Backups()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errorBody{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) backup(w http.ResponseWriter, r *http.Request) {
	path, err := s.mgr.Store().BackupPath(r.PathValue("name"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filepath.Base(path)+`"`)
	http.ServeFile(w, r, path)
}
