package web_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vgropp/kea-roost/internal/kea"
	"github.com/vgropp/kea-roost/internal/keatest"
	"github.com/vgropp/kea-roost/internal/manager"
	"github.com/vgropp/kea-roost/internal/web"
)

// apiCase is a request that works on the servers of newAPI.
type apiCase struct {
	route string // as registered in web.go
	path  string // with the values filled in, if the route has any
	body  string
	want  int // 200 if not set
}

const (
	subnetBody   = `{"pools":["192.0.2.100-192.0.2.180"],"gateways":["192.0.2.2"],"dnsServers":["192.0.2.54"],"validLifetime":3600,"additionalClasses":["extra"],"poolClasses":{"192.0.2.100-192.0.2.180":["extra"]},"boot":{"nextServer":"192.0.2.5","bootFileName":"netboot.efi"}}`
	subnet6Body  = `{"pools":["fd00:db8:1::1000-fd00:db8:1::2000"],"dnsServers":["fd00:db8:1::2"],"validLifetime":7200,"preferredLifetime":3600,"pdPools":[{"prefix":"fd00:db8:2::","prefixLen":48,"delegatedLen":60}]}`
	new6Body     = `{"subnetId":1,"identifierType":"duid","identifier":"00:03:00:01:02:00:00:00:00:31","addresses":["fd00:db8:1::30"],"hostname":"camera"}`
	printerDUID  = "00:03:00:01:00:00:0c:00:00:01"
	reservedMAC  = "02:00:00:00:00:10"
	classBody    = `{"name":"voip","test":"option[60].hex == 'phone'","options":[{"name":"domain-name-servers","data":"192.0.2.3"}]}`
	optionsBody  = `{"options":[{"name":"domain-name-servers","data":"192.0.2.55"}]}`
	options6Body = `{"options":[{"name":"dns-servers","data":"fd00:db8:1::3"}]}`
	loggingBody  = `{"loggers":[{"name":"kea-dhcp4","severity":"DEBUG","debugLevel":10}]}`
	logging6Body = `{"loggers":[{"name":"kea-dhcp6.packets","severity":"DEBUG","debugLevel":40}],"save":true}`
)

var apiReads = []apiCase{
	{route: "GET /api/meta"},
	{route: "GET /api/dashboard"},
	{route: "GET /api/leases"},
	{route: "GET /api/reservations"},
	{route: "GET /api/subnets"},
	{route: "GET /api/devices"},
	{route: "GET /api/dhcp6/leases"},
	{route: "GET /api/dhcp6/reservations"},
	{route: "GET /api/dhcp6/subnets"},
	{route: "GET /api/dhcp6/servers"},
	{route: "GET /api/dhcp6/servers/{name}/logging", path: "/api/dhcp6/servers/standby/logging"},
	{route: "GET /api/servers/{name}/logging", path: "/api/servers/primary/logging"},
	{route: "GET /api/dhcp6/clients/{ip}", path: "/api/dhcp6/clients/fd00:db8:1::1000"},
	{route: "POST /api/dhcp6/reservations/check", body: new6Body},
	{route: "POST /api/dhcp6/subnets/{subnet}/check", path: "/api/dhcp6/subnets/1/check", body: subnet6Body},
	{route: "POST /api/reservations/check", body: payload},
	{route: "POST /api/reservations/{subnet}/{type}/{id}/check", path: "/api/reservations/0/hw-address/" + reservedMAC + "/check", body: `{"ipAddress":"192.0.2.20","hostname":"nas"}`},
	{route: "POST /api/subnets/{subnet}/check", path: "/api/subnets/1/check", body: subnetBody},
	{route: "GET /api/classes"},
	{route: "GET /api/options/global"},
	{route: "GET /api/dhcp6/options/global"},
	{route: "GET /api/servers"},
	{route: "GET /api/health"},
	{route: "GET /api/subnets/{subnet}/map", path: "/api/subnets/1/map"},
	{route: "GET /api/settings"},
	{route: "GET /api/clients/{id}", path: "/api/clients/" + reservedMAC},
	{route: "GET /api/audit"},
	{route: "GET /api/backups"},
}

var apiWrites = []apiCase{
	{route: "POST /api/reservations", body: payload},
	{route: "PUT /api/reservations/{subnet}/{type}/{id}", path: "/api/reservations/0/hw-address/" + reservedMAC, body: `{"ipAddress":"192.0.2.20","hostname":"renamed","classes":["direct-dns"]}`},
	{route: "DELETE /api/reservations/{subnet}/{type}/{id}", path: "/api/reservations/0/hw-address/" + reservedMAC},
	{route: "DELETE /api/leases/{ip}", path: "/api/leases/192.0.2.101", want: http.StatusNoContent},
	{route: "PUT /api/subnets/{subnet}", path: "/api/subnets/1", body: subnetBody},
	{route: "POST /api/classes", body: classBody},
	{route: "PUT /api/classes/{name}", path: "/api/classes/direct-dns", body: classBody},
	{route: "DELETE /api/classes/{name}", path: "/api/classes/unused"},
	{route: "PUT /api/options/global", body: optionsBody},
	{route: "POST /api/config/write"},
	{route: "POST /api/servers/{name}/sync", path: "/api/servers/standby/sync"},
	{route: "POST /api/servers/{name}/ha/{action}", path: "/api/servers/primary/ha/maintenance"},
	{route: "PUT /api/servers/{name}/logging", path: "/api/servers/standby/logging", body: loggingBody},
	{route: "POST /api/dhcp6/reservations", body: new6Body},
	{route: "PUT /api/dhcp6/reservations/{subnet}/{type}/{id}", path: "/api/dhcp6/reservations/1/duid/" + printerDUID, body: `{"addresses":["fd00:db8:1::11"],"hostname":"printer"}`},
	{route: "DELETE /api/dhcp6/reservations/{subnet}/{type}/{id}", path: "/api/dhcp6/reservations/1/duid/" + printerDUID},
	{route: "DELETE /api/dhcp6/leases/{ip}", path: "/api/dhcp6/leases/fd00:db8:1::1001", want: http.StatusNoContent},
	{route: "PUT /api/dhcp6/subnets/{subnet}", path: "/api/dhcp6/subnets/1", body: subnet6Body},
	{route: "PUT /api/dhcp6/options/global", body: options6Body},
	{route: "POST /api/dhcp6/servers/{name}/sync", path: "/api/dhcp6/servers/standby/sync"},
	{route: "POST /api/dhcp6/servers/{name}/ha/{action}", path: "/api/dhcp6/servers/primary/ha/maintenance"},
	{route: "PUT /api/dhcp6/servers/{name}/logging", path: "/api/dhcp6/servers/primary/logging", body: logging6Body},
	{route: "PUT /api/settings", body: `{}`},
	{route: "POST /api/findings/hide", body: `{"rule":"setting-global","target":"192.0.2.20","hidden":true}`},
}

func (c apiCase) request() (method, path string) {
	method, path, _ = strings.Cut(c.route, " ")
	if c.path != "" {
		path = c.path
	}
	return method, path
}

func (c apiCase) status() int {
	if c.want != 0 {
		return c.want
	}
	return http.StatusOK
}

// api is Kea Roost in front of an HA pair for IPv4 and one for IPv6.
type api struct {
	t      *testing.T
	srv    *httptest.Server
	client *http.Client
	fakes  map[string]*keatest.Server
	clean  map[string]string
}

// content is what a fake holds and a request can change.
type content struct {
	Config           map[string]any
	HA               []any
	Leases, Leases6  []map[string]any
	Hosts, Persisted []map[string]any
}

func newAPI(t *testing.T) *api {
	t.Helper()
	a := &api{t: t, client: browserClient(t),
		fakes: map[string]*keatest.Server{"primary": keatest.New(), "standby": keatest.New(), "primary6": keatest.New6(), "standby6": keatest.New6()}}
	now := time.Now().Unix()
	clients := map[string]*kea.Client{}
	for name, f := range a.fakes {
		if !f.DHCP6 {
			f.Hosts = []map[string]any{{"subnet-id": 0, "hw-address": reservedMAC, "ip-address": "192.0.2.20", "hostname": "nas"}}
			f.Leases = []map[string]any{
				{"ip-address": "192.0.2.20", "hw-address": reservedMAC, "hostname": "nas", "subnet-id": 1, "state": 0, "cltt": now, "valid-lft": 4000},
				{"ip-address": "192.0.2.101", "hw-address": "02:00:00:00:00:11", "hostname": "tablet", "subnet-id": 1, "state": 0, "cltt": now, "valid-lft": 4000},
			}
			f.Config["reservations-global"] = true
			f.Config["client-classes"] = []any{
				map[string]any{"name": "direct-dns", "option-data": []any{map[string]any{"name": "domain-name-servers", "code": 6, "data": "192.0.2.1"}}},
				map[string]any{"name": "extra", "only-in-additional-list": true, "boot-file-name": "pxelinux.0"},
				map[string]any{"name": "unused", "boot-file-name": "unused.0"},
			}
		}
		role, other := "primary", "standby"
		if strings.HasPrefix(name, "standby") {
			role, other = other, role
		}
		f.HA = pairState(role, other)
		var err error
		if clients[name], err = kea.NewClient(kea.Options{URL: newServer(t, f).URL}); err != nil {
			t.Fatal(err)
		}
	}
	a.clean = a.state()
	store, err := manager.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr := manager.New(clients["primary"], store, "primary")
	mgr.AddPeer("standby", clients["standby"])
	mgr.SetDHCP6(clients["primary6"])
	mgr.AddPeer6("standby", clients["standby6"])
	monitor := newServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seen := time.Now().UTC().Format(time.RFC3339)
		fmt.Fprintf(w, `[{"mac":"02:00:00:00:00:12","ipv4":["192.0.2.30"],"ipv6":["fd00:db8:1::1000"],"hostname":"camera.lan.","first_seen":%q,"last_seen":%q}]`, seen, seen)
	}))
	mgr.SetARPMonitor(monitor.URL)
	a.srv = newServer(t, web.New(mgr, testAuth(t, login), ""))
	if res, text := call(t, a.client, a.srv, "POST", "/api/login", loginBody("admin", adminPassword)); res.StatusCode != http.StatusOK {
		t.Fatalf("login: %d %s", res.StatusCode, text)
	}
	return a
}

// pairState is the HA state of one half of a hot-standby pair.
func pairState(local, remote string) []any {
	return []any{map[string]any{
		"ha-mode": "hot-standby",
		"ha-servers": map[string]any{
			"local": map[string]any{"role": local, "scopes": []any{}, "server-name": local, "state": "hot-standby", "system-time": "2026-10-30 12:00:00"},
			"remote": map[string]any{"age": 3, "clock-skew": 0, "communication-interrupted": false, "in-touch": true,
				"last-scopes": []any{}, "last-state": "hot-standby", "role": remote, "server-name": remote},
		},
	}}
}

func contentOf(f *keatest.Server) content {
	return content{Config: f.Config, HA: f.HA, Leases: f.Leases, Leases6: f.Leases6, Hosts: f.Hosts, Persisted: f.Persisted}
}

// reset puts every fake back to its start.
func (a *api) reset() {
	a.t.Helper()
	for name, f := range a.fakes {
		var c content
		if err := json.Unmarshal([]byte(a.clean[name]), &c); err != nil {
			a.t.Fatal(err)
		}
		f.Lock()
		f.Config, f.HA, f.Leases, f.Leases6, f.Hosts, f.Persisted = c.Config, c.HA, c.Leases, c.Leases6, c.Hosts, c.Persisted
		f.Calls, f.Fail = nil, map[string]keatest.Failure{}
		f.Unlock()
	}
}

// state is what all servers hold, in a form to compare.
func (a *api) state() map[string]string {
	a.t.Helper()
	out := map[string]string{}
	for name, f := range a.fakes {
		f.Lock()
		data, err := json.Marshal(contentOf(f))
		f.Unlock()
		if err != nil {
			a.t.Fatal(err)
		}
		out[name] = string(data)
	}
	return out
}

func (a *api) do(c apiCase) (int, string) {
	a.t.Helper()
	method, path := c.request()
	res, text := call(a.t, a.client, a.srv, method, path, c.body)
	return res.StatusCode, text
}

func TestEveryRouteAnswers(t *testing.T) {
	a := newAPI(t)
	tested := map[string]bool{}
	for _, c := range slices.Concat(apiReads, apiWrites) {
		a.reset()
		tested[c.route] = true
		if status, text := a.do(c); status != c.status() || status == http.StatusOK && !json.Valid([]byte(text)) {
			t.Errorf("%s: %d %s", c.route, status, text)
		}
	}

	// the account and token routes, the backup download and the disconnect have tests of their own
	elsewhere := []string{"/api/session", "/api/login", "/api/account", "/api/logout", "/api/setup", "/api/users", "/api/tokens", "/api/wifi/", "/api/backups/{name}"}
	source, err := os.ReadFile("web.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range routePattern.FindAllStringSubmatch(string(source), -1) {
		if route := r[1] + " " + r[2]; !tested[route] && !slices.ContainsFunc(elsewhere, func(p string) bool { return strings.HasPrefix(r[2], p) }) {
			t.Errorf("%s is missing in apiReads and apiWrites", route)
		}
	}
}

func TestEveryRouteRefusesBadInput(t *testing.T) {
	a := newAPI(t)
	before := a.state()
	for _, c := range slices.Concat(apiReads, apiWrites) {
		if c.body != "" {
			bad := c
			bad.body = "{"
			if status, text := a.do(bad); status != http.StatusBadRequest {
				t.Errorf("%s with broken JSON: %d %s", c.route, status, text)
			}
		}
		if strings.Contains(c.route, "{subnet}") {
			for id, want := range map[string]int{"x": http.StatusBadRequest, "99": http.StatusNotFound} {
				bad := c
				bad.path = strings.NewReplacer("/subnets/1", "/subnets/"+id, "/reservations/0/", "/reservations/"+id+"/", "/reservations/1/", "/reservations/"+id+"/").Replace(c.path)
				if strings.HasSuffix(c.route, "/map") {
					want = http.StatusNotFound
				}
				// a reservation names its subnet among other input, so that counts as invalid
				if status, text := a.do(bad); status != want && (id == "x" || status != http.StatusUnprocessableEntity) {
					t.Errorf("%s with subnet %s: %d %s", c.route, id, status, text)
				}
			}
		}
	}
	if !maps.Equal(a.state(), before) {
		t.Error("a refused request changed something")
	}
}

// verified are the commands whose effect Kea Roost reads back. Whether config-write
// reached the disk is nothing Kea tells.
var verified = regexp.MustCompile(`^(reservation-(add|update|del)|subnet[46]-update|class-(add|update|del))$`)

// Whatever command of Kea fails, and at whichever call, a request has to end in an
// answer, and a change may only report success if everything is as it would be without
// the failure.
func TestNoFailureOfKeaIsHidden(t *testing.T) {
	a := newAPI(t)
	failures := map[string]keatest.Failure{
		"error":           {Result: 1, Text: "broken on purpose"},
		"lost connection": {Drop: true},
		"garbage":         {Garbage: true}, // an answer nobody can read
		"ignored":         {Text: "done"},  // Kea reports success and does nothing
		"lost answer":     {Drop: true, After: true},
	}
	for i, c := range slices.Concat(apiReads, apiWrites) {
		write := i >= len(apiReads)
		if write && (strings.HasSuffix(c.route, "/options/global") || strings.HasSuffix(c.route, "/logging")) {
			continue // waits long for HA after a failure; the tests of package manager shorten that
		}
		a.reset()
		a.do(c)
		good := a.state()
		calls := map[string][]string{}
		for name, f := range a.fakes {
			f.Lock()
			calls[name] = slices.Clone(f.Calls)
			f.Unlock()
		}
		for server, commands := range calls {
			f, seen := a.fakes[server], map[string]int{}
			for _, command := range commands {
				skip := seen[command]
				seen[command]++
				for kind, failure := range failures {
					if kind == "ignored" && !verified.MatchString(command) || kind == "garbage" && !strings.Contains(command, "-get") {
						continue
					}
					a.reset()
					failure.Skip = skip
					f.Lock()
					f.Fail[command] = failure
					f.Unlock()
					status, text := a.do(c)
					where := fmt.Sprintf("%s, %s of %s at call %d on %s", c.route, kind, command, skip+1, server)
					if status >= 500 && status != http.StatusBadGateway || text != "" && !json.Valid([]byte(text)) {
						t.Errorf("%s: %d %s", where, status, text)
					}
					if write && status == c.status() && !maps.Equal(a.state(), good) {
						t.Errorf("%s: reported as done, but it is not: %s", where, text)
					}
				}
			}
		}
	}
}

func TestAccountRoutesRefuseBrokenJSON(t *testing.T) {
	a := newAPI(t)
	for _, route := range []string{"POST /api/login", "POST /api/login/totp", "POST /api/setup", "PUT /api/account/password",
		"POST /api/account/totp/confirm", "DELETE /api/account/totp", "POST /api/users", "PUT /api/users/viewer"} {
		if status, text := a.do(apiCase{route: route, body: "{"}); status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", route, status, text)
		}
	}
	// without a provider, single sign-on does not exist
	for _, route := range []string{"GET /api/login/oidc", "GET /api/login/oidc/callback", "POST /api/account/sso-link"} {
		if status, text := a.do(apiCase{route: route, body: "{"}); status != http.StatusNotFound {
			t.Errorf("%s: %d %s", route, status, text)
		}
	}
}
