package web_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vgropp/kea-roost/internal/kea"
	"github.com/vgropp/kea-roost/internal/keatest"
	"github.com/vgropp/kea-roost/internal/manager"
	"github.com/vgropp/kea-roost/internal/web"
)

// setupDB is the interface of a Kea whose reservations live in its host database,
// with one reservation in each source.
func setupDB(t *testing.T) (*keatest.Server, *httptest.Server) {
	t.Helper()
	a := testAuth(t, login)
	fake := keatest.New()
	fake.HostsDatabase = true
	fake.Hosts = []map[string]any{
		{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:09", "ip-address": "192.0.2.50", "hostname": "cam"},
	}
	fake.DBHosts = []map[string]any{
		{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:02", "ip-address": "192.0.2.150", "hostname": "printer"},
	}
	keaSrv := httptest.NewServer(fake)
	t.Cleanup(keaSrv.Close)
	client, err := kea.NewClient(kea.Options{URL: keaSrv.URL, ReservationTarget: kea.TargetDatabase})
	if err != nil {
		t.Fatal(err)
	}
	store, err := manager.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(web.New(manager.New(client, store, "primary"), a, ""))
	t.Cleanup(srv.Close)
	return fake, srv
}

// The source of the reservations is a connection setting like the address of Kea,
// so the interface can show it and tell which entries may be changed.
func TestDatabaseTargetIsShown(t *testing.T) {
	_, srv := setupDB(t)
	res, body := do(t, srv, "GET", "/api/meta", "", true)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(body), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["reservationTarget"] != "database" {
		t.Errorf("meta: %s", body)
	}
	res, body = do(t, srv, "GET", "/api/reservations", "", true)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	var list struct {
		Reservations []struct {
			Identifier string `json:"identifier"`
			Source     string `json:"source"`
		} `json:"reservations"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range list.Reservations {
		got[r.Identifier] = r.Source
	}
	if got["aa:bb:cc:00:00:09"] != "config" || got["aa:bb:cc:00:00:02"] != "database" {
		t.Errorf("sources: %+v", got)
	}
}

// The rows of the configuration have no controls, and a request that comes around
// the interface is refused with an explanation.
func TestForgedWriteToConfigReservationIsRefused(t *testing.T) {
	fake, srv := setupDB(t)
	body := `{"subnetId":1,"identifierType":"hw-address","identifier":"aa:bb:cc:00:00:09","ipAddress":"192.0.2.50","hostname":"stolen"}`
	for _, call := range []struct{ method, path, body string }{
		{"PUT", "/api/reservations/1/hw-address/aa:bb:cc:00:00:09", body},
		{"DELETE", "/api/reservations/1/hw-address/aa:bb:cc:00:00:09", ""},
	} {
		res, text := do(t, srv, call.method, call.path, call.body, true)
		if res.StatusCode != http.StatusConflict {
			t.Errorf("%s %s: %d %s", call.method, call.path, res.StatusCode, text)
		}
		if !strings.Contains(text, "configuration") {
			t.Errorf("%s %s says nothing about the configuration: %s", call.method, call.path, text)
		}
	}
	if len(fake.DBHosts) != 1 || fake.Hosts[0]["hostname"] != "cam" {
		t.Errorf("something changed: %+v / %+v", fake.Hosts, fake.DBHosts)
	}
	if fake.HasCall("config-write") || fake.HasCall("reservation-update") {
		t.Errorf("Kea was asked after all: %v", fake.Calls)
	}
	// the entry of the database keeps its controls
	if res, text := do(t, srv, "DELETE", "/api/reservations/1/hw-address/aa:bb:cc:00:00:02", "", true); res.StatusCode != http.StatusOK {
		t.Errorf("database entry: %d %s", res.StatusCode, text)
	}
}

// Writing a reservation of a lease follows the configured source on its own.
func TestReservationFromLeaseGoesToTheDatabase(t *testing.T) {
	fake, srv := setupDB(t)
	fake.Leases = []map[string]any{{
		"ip-address": "192.0.2.101", "hw-address": "de:ad:be:ef:00:01", "hostname": "laptop",
		"subnet-id": 1, "state": 0, "cltt": 1, "valid-lft": 4000,
	}}
	body := `{"subnetId":1,"identifierType":"hw-address","identifier":"de:ad:be:ef:00:01","ipAddress":"192.0.2.101","hostname":"laptop"}`
	res, text := do(t, srv, "POST", "/api/reservations", body, true)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", res.StatusCode, text)
	}
	if len(fake.DBHosts) != 2 || len(fake.Hosts) != 1 || fake.HasCall("config-write") {
		t.Errorf("the lease went to the wrong place: %+v / %+v", fake.Hosts, fake.DBHosts)
	}
}

// Without the setting, the interface says what it always said: memory.
func TestDefaultTargetIsMemory(t *testing.T) {
	_, srv := setup(t, login)
	if _, body := do(t, srv, "GET", "/api/meta", "", true); !strings.Contains(body, `"reservationTarget":"memory"`) {
		t.Errorf("meta: %s", body)
	}
}
