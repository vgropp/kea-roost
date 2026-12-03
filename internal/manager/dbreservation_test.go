package manager

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vgropp/kea-roost/internal/kea"
	"github.com/vgropp/kea-roost/internal/keatest"
)

// dbEnv is a manager whose reservations live in the host database of the fake.
func dbEnv(t *testing.T, backend bool) *env {
	t.Helper()
	fake := keatest.New()
	fake.HostsDatabase = backend
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	client, err := kea.NewClient(kea.Options{URL: srv.URL, ReservationTarget: kea.TargetDatabase})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &env{fake, New(client, store, "primary"), srv}
}

// dbSeed holds one reservation per source: the camera from the configuration file
// and the printer from the host database.
func dbSeed(e *env) {
	e.fake.Hosts = []map[string]any{
		{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:09", "ip-address": "192.0.2.50", "hostname": "cam"},
	}
	e.fake.DBHosts = []map[string]any{
		{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:02", "ip-address": "192.0.2.150", "hostname": "printer"},
	}
}

// A change in the host database is kept by Kea itself: no config-write, no backup
// and no "NOT saved" half result.
func TestDatabaseWriteNeverSavesTheConfiguration(t *testing.T) {
	e := dbEnv(t, true)
	res, err := e.mgr.CreateReservation(context.Background(), "alice", input())
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if e.fake.HasCall("config-write") || e.fake.Persisted != nil {
		t.Errorf("the configuration was written: persisted %+v", e.fake.Persisted)
	}
	if len(e.fake.Hosts) != 0 {
		t.Errorf("the configuration gained a host: %+v", e.fake.Hosts)
	}
	if len(e.fake.DBHosts) != 1 || e.fake.DBHosts[0]["hw-address"] != "aa:bb:cc:00:00:01" {
		t.Errorf("the database holds: %+v", e.fake.DBHosts)
	}
	if res.Backup != "" {
		t.Errorf("no backup of the configuration belongs here: %q", res.Backup)
	}
	var names []string
	for _, s := range res.Steps {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "Apply change in Kea,Verify result" {
		t.Errorf("steps: %v", names)
	}
	if a := e.audit(t); a.OperationTarget != "database" || a.Action != "reservation-add" || a.Status != StatusOK {
		t.Errorf("audit: %+v", a)
	}
}

// The verification reads the database back: the merged answer of Kea would show
// the entry of the configuration with the same identifier and hide what was
// written here.
func TestDatabaseVerificationReadsTheDatabase(t *testing.T) {
	e := dbEnv(t, true)
	e.fake.Hosts = []map[string]any{
		{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:01", "ip-address": "192.0.2.99", "hostname": "other"},
	}
	res, err := e.mgr.CreateReservation(context.Background(), "alice", input())
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "takes precedence") {
		t.Errorf("no warning about the entry of the configuration: %v", res.Warnings)
	}
	if e.fake.DBHosts[0]["hostname"] != "nas" {
		t.Errorf("database: %+v", e.fake.DBHosts)
	}
}

func TestDatabaseUpdateAndDelete(t *testing.T) {
	e := dbEnv(t, true)
	dbSeed(e)
	ctx := context.Background()
	res, err := e.mgr.UpdateReservation(ctx, "alice", ReservationInput{
		SubnetID: 1, IdentifierType: "hw-address", Identifier: "aa:bb:cc:00:00:02",
		IPAddress: "192.0.2.150", Hostname: "printer2",
	})
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if len(e.fake.DBHosts) != 1 || e.fake.DBHosts[0]["hostname"] != "printer2" {
		t.Errorf("database: %+v", e.fake.DBHosts)
	}
	if len(e.fake.Hosts) != 1 || e.fake.Hosts[0]["hostname"] != "cam" {
		t.Errorf("the configuration changed: %+v", e.fake.Hosts)
	}
	res, err = e.mgr.DeleteReservation(ctx, "alice", 1, "hw-address", "aa:bb:cc:00:00:02")
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if len(e.fake.DBHosts) != 0 {
		t.Errorf("the database still holds: %+v", e.fake.DBHosts)
	}
	if len(e.fake.Hosts) != 1 {
		t.Errorf("the configuration lost an entry: %+v", e.fake.Hosts)
	}
	if n := e.fake.CallCount("config-write"); n != 0 {
		t.Errorf("config-write %d times", n)
	}
}

// An entry of the configuration file keeps working in Kea but is not ours to
// change here, and saying so is better than a strange answer of Kea.
func TestDatabaseRefusesReservationsOfTheConfiguration(t *testing.T) {
	e := dbEnv(t, true)
	dbSeed(e)
	ctx := context.Background()
	_, err := e.mgr.UpdateReservation(ctx, "alice", ReservationInput{
		SubnetID: 1, IdentifierType: "hw-address", Identifier: "aa:bb:cc:00:00:09",
		IPAddress: "192.0.2.50", Hostname: "cam2",
	})
	if !errors.Is(err, ErrConfigSourced) {
		t.Errorf("update: %v", err)
	}
	if _, err := e.mgr.DeleteReservation(ctx, "alice", 1, "hw-address", "aa:bb:cc:00:00:09"); !errors.Is(err, ErrConfigSourced) {
		t.Errorf("delete: %v", err)
	}
	if _, _, err := e.mgr.CheckReservation(ctx, ReservationInput{
		SubnetID: 1, IdentifierType: "hw-address", Identifier: "aa:bb:cc:00:00:09", IPAddress: "192.0.2.50",
	}, true); !errors.Is(err, ErrConfigSourced) {
		t.Errorf("check: %v", err)
	}
	if len(e.fake.Hosts) != 1 || len(e.fake.DBHosts) != 1 {
		t.Errorf("something changed: %+v / %+v", e.fake.Hosts, e.fake.DBHosts)
	}
	if e.fake.HasCall("config-write") || e.fake.HasCall("reservation-update") || e.fake.HasCall("reservation-del") {
		t.Errorf("Kea was asked after all: %v", e.fake.Calls)
	}
	// what is in neither source stays the ordinary "not found"
	if _, err := e.mgr.DeleteReservation(ctx, "alice", 1, "hw-address", "aa:bb:cc:00:00:77"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown host: %v", err)
	}
}

// Both sources are listed, each tagged, and only those of the database are ours.
func TestDatabaseListsBothSources(t *testing.T) {
	e := dbEnv(t, true)
	dbSeed(e)
	list, err := e.mgr.Reservations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"aa:bb:cc:00:00:09": SourceConfig, "aa:bb:cc:00:00:02": SourceDatabase}
	if len(list.Reservations) != len(want) {
		t.Fatalf("got %+v", list.Reservations)
	}
	for _, r := range list.Reservations {
		if want[r.Identifier] != r.Source {
			t.Errorf("%s: got source %q, want %q", r.Identifier, r.Source, want[r.Identifier])
		}
	}
	// without the second source nothing is tagged and Kea answers as before
	plain := setup(t)
	plain.fake.Hosts = dbHostsOf(e)
	all, err := plain.mgr.Reservations(context.Background())
	if err != nil || len(all.Reservations) != 2 {
		t.Fatalf("%+v %v", all, err)
	}
	for _, r := range all.Reservations {
		if r.Source != "" {
			t.Errorf("%s carries a source without a second one: %q", r.Identifier, r.Source)
		}
	}
	if len(all.Warnings) != 0 {
		t.Errorf("warnings: %+v", all.Warnings)
	}
}

func dbHostsOf(e *env) []map[string]any {
	return append(append([]map[string]any{}, e.fake.Hosts...), e.fake.DBHosts...)
}

// A Kea without host backend still shows the reservations of the configuration and
// says what is missing instead of failing.
func TestDatabaseSourcesWithoutBackend(t *testing.T) {
	e := dbEnv(t, false)
	e.fake.Hosts = []map[string]any{
		{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:09", "ip-address": "192.0.2.50", "hostname": "cam"},
	}
	list, err := e.mgr.Reservations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Reservations) != 1 || list.Reservations[0].Source != SourceConfig {
		t.Fatalf("got %+v", list.Reservations)
	}
	if len(list.Warnings) != 1 || !strings.Contains(list.Warnings[0].Message, "Kea has no hosts database configured") {
		t.Errorf("warnings: %+v", list.Warnings)
	}
}

// Kea never compares the two sources and lets the configuration win, so both
// collisions have to be said here. Neither may stop the change: the entry of the
// configuration is often the one that is about to be removed.
func TestDatabaseWarnsAboutTheOtherSource(t *testing.T) {
	e := dbEnv(t, true)
	e.fake.Hosts = []map[string]any{
		{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:09", "ip-address": "192.0.2.50", "hostname": "cam"},
	}
	ctx := context.Background()
	other := func(id, ip string) ReservationInput {
		return ReservationInput{SubnetID: 1, IdentifierType: "hw-address", Identifier: id, IPAddress: ip}
	}

	// (a) the same identifier in the configuration
	warnings, _, err := e.mgr.CheckReservation(ctx, other("aa:bb:cc:00:00:09", "192.0.2.20"), false)
	if err != nil {
		t.Fatal(err)
	}
	if !hasWarning(warnings, "a config-file reservation takes precedence; this reservation has no effect while that entry exists") {
		t.Errorf("no precedence warning: %v", warnings)
	}
	// (b) the same address for another identifier
	warnings, _, err = e.mgr.CheckReservation(ctx, other("aa:bb:cc:00:00:11", "192.0.2.50"), false)
	if err != nil {
		t.Fatal(err)
	}
	if !hasWarning(warnings, "two different clients are reserved for this address across sources; Kea does not detect this") {
		t.Errorf("no address warning: %v", warnings)
	}
	// both stay warnings: the write goes on when the operator agrees
	for _, in := range []ReservationInput{other("aa:bb:cc:00:00:09", "192.0.2.20"), other("aa:bb:cc:00:00:11", "192.0.2.50")} {
		res, err := e.mgr.CreateReservation(ctx, "alice", in)
		if err != nil || res.Status != StatusOK {
			t.Errorf("%+v: %+v %v", in, res, err)
		}
	}
	if len(e.fake.DBHosts) != 2 {
		t.Errorf("database: %+v", e.fake.DBHosts)
	}
}

func hasWarning(warnings []string, text string) bool {
	return strings.Contains(strings.Join(warnings, "\n"), text)
}

// Without the backend every write says what to fix, and nothing is changed.
func TestDatabaseWriteWithoutBackendFailsFriendly(t *testing.T) {
	e := dbEnv(t, false)
	ctx := context.Background()
	res, err := e.mgr.CreateReservation(ctx, "alice", input())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusFailed || !strings.Contains(res.Message, "Kea has no hosts database configured") {
		t.Fatalf("got %+v", res)
	}
	if strings.Contains(res.Message, "NOT saved") {
		t.Errorf("a database change is never unsaved: %q", res.Message)
	}
	if len(e.fake.Hosts) != 0 || len(e.fake.DBHosts) != 0 || e.fake.HasCall("config-write") {
		t.Errorf("something changed: %+v / %+v", e.fake.Hosts, e.fake.DBHosts)
	}
	if _, err := e.mgr.DeleteReservation(ctx, "alice", 1, "hw-address", "aa:bb:cc:00:00:02"); err == nil ||
		!strings.Contains(err.Error(), "Kea has no hosts database configured") {
		t.Errorf("delete: %v", err)
	}
	if _, _, err := e.mgr.CheckReservation(ctx, input(), false); err != nil {
		t.Errorf("a read still works: %v", err)
	}
}

// The servers share the database, so the write happens once. The peers still get
// everything that goes through the configuration.
func TestDatabaseWriteGoesToThePrimaryOnly(t *testing.T) {
	primary, peer := keatest.New(), keatest.New()
	for _, f := range []*keatest.Server{primary, peer} {
		f.HostsDatabase = true
	}
	primaryClient, peerClient := clientOn(t, primary, kea.TargetDatabase), clientOn(t, peer, kea.TargetDatabase)
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr := New(primaryClient, store, "primary")
	mgr.AddPeer("standby", peerClient)
	res, err := mgr.CreateReservation(context.Background(), "alice", input())
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if len(primary.DBHosts) != 1 {
		t.Errorf("primary: %+v", primary.DBHosts)
	}
	if peer.HasCall("reservation-add") || peer.HasCall("config-write") || len(peer.DBHosts) != 0 {
		t.Errorf("the peer was written: %v %+v", peer.Calls, peer.DBHosts)
	}
	if primary.HasCall("config-write") {
		t.Error("config-write in database mode")
	}
}

// clientOn serves one fake on a port of its own and returns a client for it.
func clientOn(t *testing.T, fake *keatest.Server, target string) *kea.Client {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	c, err := kea.NewClient(kea.Options{URL: srv.URL, ReservationTarget: target})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Even in the ordinary setup the audit log says which source was used.
func TestMemoryAuditNamesTheTarget(t *testing.T) {
	e := setup(t)
	if _, err := e.mgr.CreateReservation(context.Background(), "alice", input()); err != nil {
		t.Fatal(err)
	}
	if a := e.audit(t); a.OperationTarget != "memory" || !e.fake.HasCall("config-write") {
		t.Errorf("audit %+v, calls %v", a, e.fake.Calls)
	}
}

// The health page names the backend a deployment with reservations in the database
// needs.
func TestDatabaseHealthCheck(t *testing.T) {
	for _, backend := range []bool{true, false} {
		e := dbEnv(t, backend)
		found := ""
		severity := Severity("")
		for _, c := range e.mgr.Health(context.Background()).Checks {
			if c.Name == "Host database" {
				found, severity = c.Detail, c.Severity
			}
		}
		if found == "" {
			t.Fatal("no check for the host database")
		}
		if backend && severity != SeverityOK {
			t.Errorf("with a backend: %s %s", severity, found)
		}
		if !backend && (severity != SeverityCrit || !strings.Contains(found, "hosts database")) {
			t.Errorf("without a backend: %s %s", severity, found)
		}
	}
}

// IPv6 shares the commands, so it must not write its configuration file either.
func TestDatabaseIPv6SkipsConfigWrite(t *testing.T) {
	e, fake6 := dbEnv6(t)
	in := Reservation6Input{SubnetID: 1, IdentifierType: "duid", Identifier: "00:04:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99",
		Addresses: []string{"fd00:db8:1::20"}, Hostname: "laptop"}
	res, err := e.mgr.CreateReservation6(context.Background(), "alice", in)
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if fake6.HasCall("config-write") || len(fake6.Hosts) != 1 {
		t.Errorf("kea-dhcp6 saved its configuration: %v %+v", fake6.Calls, fake6.Hosts)
	}
	if len(fake6.DBHosts) != 1 {
		t.Errorf("database: %+v", fake6.DBHosts)
	}
	if a := e.audit(t); a.OperationTarget != "database" || a.Action != "reservation6-add" {
		t.Errorf("audit: %+v", a)
	}
}

// The IPv6 view knows both sources as well, and only the database is ours.
func TestDatabaseListsIPv6Sources(t *testing.T) {
	e, fake6 := dbEnv6(t)
	fake6.DBHosts = []map[string]any{
		{"subnet-id": 1, "duid": "00:03:00:01:00:00:0c:00:00:09", "ip-addresses": []any{"fd00:db8:1::30"}, "hostname": "from-db"},
	}
	list, err := e.mgr.Reservations6(context.Background())
	if err != nil || len(list.Reservations) != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	want := map[string]string{
		"00:03:00:01:00:00:0c:00:00:01": SourceConfig,
		"00:03:00:01:00:00:0c:00:00:09": SourceDatabase,
	}
	for _, r := range list.Reservations {
		if want[r.Identifier] != r.Source {
			t.Errorf("%s: got source %q, want %q", r.Identifier, r.Source, want[r.Identifier])
		}
	}
	// the entry of the configuration is refused, the one of the database is not
	_, err = e.mgr.DeleteReservation6(context.Background(), "alice", 1, "duid", "00:03:00:01:00:00:0c:00:00:01")
	if !errors.Is(err, ErrConfigSourced) {
		t.Errorf("delete of a config entry: %v", err)
	}
	if res, err := e.mgr.DeleteReservation6(context.Background(), "alice", 1, "duid", "00:03:00:01:00:00:0c:00:00:09"); err != nil || res.Status != StatusOK {
		t.Errorf("delete of a database entry: %+v %v", res, err)
	}
}

// dbEnv6 adds a kea-dhcp6 with a host backend of its own to a database setup.
func dbEnv6(t *testing.T) (*env, *keatest.Server) {
	t.Helper()
	e := dbEnv(t, true)
	fake6 := keatest.New6()
	fake6.HostsDatabase = true
	srv := httptest.NewServer(fake6)
	t.Cleanup(srv.Close)
	client6, err := kea.NewClient(kea.Options{URL: srv.URL, ReservationTarget: kea.TargetDatabase})
	if err != nil {
		t.Fatal(err)
	}
	e.mgr.SetDHCP6(client6)
	return e, fake6
}
