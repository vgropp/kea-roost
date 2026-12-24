package manager

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vgropp/kea-roost/internal/keatest"
)

func syslogLoggers() []any {
	out := func(dest string) []any { return []any{map[string]any{"output": dest, "flush": true}} }
	return []any{
		map[string]any{"name": "kea-dhcp4", "severity": "INFO", "output-options": out("syslog")},
		map[string]any{"name": "kea-dhcp4.leases", "severity": "DEBUG", "debuglevel": 45, "output-options": out("/var/log/kea-leases.log"), "pattern": "%m\n"},
	}
}

func loggerEntry(t *testing.T, config map[string]any, name string) map[string]any {
	t.Helper()
	list, _ := config["loggers"].([]any)
	for _, item := range list {
		if entry, ok := item.(map[string]any); ok && entry["name"] == name {
			return entry
		}
	}
	t.Fatalf("no logger %s in %v", name, config["loggers"])
	return nil
}

func TestLoggingIsReadPerServer(t *testing.T) {
	e := setup(t)
	e.fake.Config["loggers"] = syslogLoggers()
	got, err := e.mgr.Logging(context.Background(), "primary", false)
	if err != nil {
		t.Fatal(err)
	}
	want := []Logger{{Name: "kea-dhcp4", Severity: "INFO", Output: "syslog"}, {Name: "kea-dhcp4.leases", Severity: "DEBUG", DebugLevel: 45, Output: "/var/log/kea-leases.log"}}
	if !slices.Equal(got.Loggers, want) || len(got.Blockers) != 0 || len(got.Notes) != 1 || !slices.Contains(got.Suggestions, "kea-dhcp4.packets") {
		t.Errorf("%+v", got)
	}
	if _, err := e.mgr.Logging(context.Background(), "standby", false); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown server: %v", err)
	}
	if _, err := e.mgr.Logging(context.Background(), "primary", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("without kea-dhcp6: %v", err)
	}
}

func TestLoggingChangeIsTemporaryByDefault(t *testing.T) {
	e := setup(t)
	e.fake.Version = "3.0.4"
	e.fake.Config["loggers"] = syslogLoggers()
	in := []Logger{
		{Name: " kea-dhcp4 ", Severity: "debug", DebugLevel: 10},
		{Name: "kea-dhcp4.leases", Severity: "WARN", DebugLevel: 45},
		{Name: "kea-dhcp4.packets", Severity: "DEBUG", DebugLevel: 99},
	}
	res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, in, false)
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if e.fake.CallCount("config-write") != 0 || e.fake.Reconfigured != 1 || !e.fake.HasCall("config-test") {
		t.Errorf("config-write %d, config-set %d, config-test %v", e.fake.CallCount("config-write"), e.fake.Reconfigured, e.fake.HasCall("config-test"))
	}
	if !strings.Contains(res.Message, "not saved: it lasts until Kea restarts") {
		t.Errorf("%+v", res)
	}
	if slices.ContainsFunc(res.Steps, func(s Step) bool { return strings.Contains(s.Name, "config-write") }) {
		t.Errorf("steps: %+v", res.Steps)
	}
	root := loggerEntry(t, e.fake.Config, "kea-dhcp4")
	if root["severity"] != "DEBUG" || fmt.Sprint(root["debuglevel"]) != "10" || !strings.Contains(fmt.Sprint(root["output-options"]), "syslog") {
		t.Errorf("root: %v", root)
	}
	// the existing logger keeps its own output and pattern, and loses its debug level
	leases := loggerEntry(t, e.fake.Config, "kea-dhcp4.leases")
	if leases["severity"] != "WARN" || leases["debuglevel"] != nil || leases["pattern"] != "%m\n" || !strings.Contains(fmt.Sprint(leases["output-options"]), "kea-leases.log") {
		t.Errorf("leases: %v", leases)
	}
	// a new logger writes where the root logger writes
	packets := loggerEntry(t, e.fake.Config, "kea-dhcp4.packets")
	if fmt.Sprint(packets["debuglevel"]) != "99" || !strings.Contains(fmt.Sprint(packets["output-options"]), "syslog") {
		t.Errorf("packets: %v", packets)
	}
	if audit := e.audit(t); audit.Action != "logging-set" || !strings.Contains(audit.Target, "kea-dhcp4.packets DEBUG 99") || !strings.HasSuffix(audit.Target, "(not saved)") {
		t.Errorf("audit: %+v", audit)
	}
}

func TestLoggingChangeCanBeSaved(t *testing.T) {
	e := setup(t)
	// the older spelling is copied as it is
	e.fake.Config["loggers"] = []any{map[string]any{"name": "kea-dhcp4", "severity": "INFO", "output_options": []any{map[string]any{"output": "stdout"}}}}
	in := []Logger{{Name: "kea-dhcp4", Severity: "INFO"}, {Name: "kea-dhcp4.ddns", Severity: "ERROR"}}
	res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, in, true)
	if err != nil || res.Status != StatusOK || e.fake.CallCount("config-write") != 1 || !strings.Contains(res.Message, "saved and verified") {
		t.Fatalf("%+v %v", res, err)
	}
	// Kea 3.0.3 gets no config-test
	if e.fake.HasCall("config-test") {
		t.Error("config-test on Kea 3.0.3")
	}
	if ddns := loggerEntry(t, e.fake.Config, "kea-dhcp4.ddns"); !strings.Contains(fmt.Sprint(ddns["output_options"]), "stdout") {
		t.Errorf("ddns: %v", ddns)
	}
}

func TestLoggingUnchangedSkipsTheReload(t *testing.T) {
	e := setup(t)
	e.fake.Config["loggers"] = syslogLoggers()
	// the order does not count, nor a debug level without DEBUG
	in := []Logger{{Name: "kea-dhcp4.leases", Severity: "DEBUG", DebugLevel: 45}, {Name: "kea-dhcp4", Severity: "INFO", DebugLevel: 7}}
	res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, in, false)
	if err != nil || res.Status != StatusOK || e.fake.Reconfigured != 0 || !strings.Contains(res.Message, "Nothing changed") {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestLoggingWithoutLoggers(t *testing.T) {
	e := setup(t)
	e.fake.Config["loggers"] = syslogLoggers()
	res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, []Logger{}, false)
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if _, ok := e.fake.Config["loggers"]; ok || !strings.Contains(e.audit(t).Target, "no loggers") {
		t.Errorf("%v %+v", e.fake.Config["loggers"], e.audit(t))
	}
	// a server without loggers gets a new one without outputs: Kea's default
	res, err = e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, []Logger{{Name: "kea-dhcp4", Severity: "WARN"}}, false)
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if root := loggerEntry(t, e.fake.Config, "kea-dhcp4"); len(root) != 2 {
		t.Errorf("root: %v", root)
	}
}

func TestLoggingWarnsOfUnknownNames(t *testing.T) {
	e := setup(t)
	res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, []Logger{{Name: "kea-dhcp4.pakets", Severity: "DEBUG"}}, false)
	if err != nil || res.Status != StatusOK || !strings.Contains(strings.Join(res.Warnings, "\n"), "kea-dhcp4.pakets is no logger name") {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestLoggingProblems(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	many := make([]Logger, maxLoggers+1)
	for i := range many {
		many[i] = Logger{Name: fmt.Sprintf("kea-dhcp4.x%d", i), Severity: "INFO"}
	}
	for _, in := range [][]Logger{
		{{Name: "kea-dhcp6", Severity: "INFO"}},
		{{Name: "kea-dhcp4..packets", Severity: "INFO"}},
		{{Name: "kea-dhcp4.packets.", Severity: "INFO"}},
		{{Name: "kea-dhcp4x", Severity: "INFO"}},
		{{Name: "", Severity: "INFO"}},
		{{Name: "kea-dhcp4", Severity: "INFO"}, {Name: "kea-dhcp4", Severity: "WARN"}},
		{{Name: "kea-dhcp4", Severity: "VERBOSE"}},
		{{Name: "kea-dhcp4", Severity: "DEBUG", DebugLevel: 100}},
		{{Name: "kea-dhcp4", Severity: "DEBUG", DebugLevel: -1}},
		many,
	} {
		var v *ValidationError
		if _, err := e.mgr.UpdateLogging(ctx, "admin", "primary", false, in, false); !errors.As(err, &v) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	if _, err := e.mgr.UpdateLogging(ctx, "admin", "nobody", false, nil, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown server: %v", err)
	}
	if e.fake.Reconfigured != 0 {
		t.Errorf("reloaded %d times", e.fake.Reconfigured)
	}
}

func TestLoggingWaitsForHA(t *testing.T) {
	e := setup(t)
	e.fake.SetHAState("syncing")
	got, err := e.mgr.Logging(context.Background(), "primary", false)
	if err != nil || len(got.Blockers) != 1 || !strings.Contains(got.Blockers[0], "syncing") {
		t.Fatalf("%+v %v", got, err)
	}
	_, err = e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, []Logger{{Name: "kea-dhcp4", Severity: "WARN"}}, false)
	var v *ValidationError
	if !errors.As(err, &v) || e.fake.Reconfigured != 0 {
		t.Errorf("%v", err)
	}
}

// config-set of what config-get shows would erase such a value in the running
// Kea as well, so a temporary change is refused like a saved one
func TestLoggingRefusesLossyOptions(t *testing.T) {
	e := setup(t)
	e.fake.Config["option-data"] = []any{map[string]any{"name": "vendor-encapsulated-options", "code": 43, "csv-format": false, "data": ""}}
	for _, save := range []bool{true, false} {
		res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, []Logger{{Name: "kea-dhcp4", Severity: "WARN"}}, save)
		if err != nil || res.Status != StatusFailed || e.fake.Reconfigured != 0 {
			t.Fatalf("save %v: %+v %v", save, res, err)
		}
	}
}

func TestLoggingTemporaryChangeIsSavedLater(t *testing.T) {
	e := setup(t)
	in := []Logger{{Name: "kea-dhcp4", Severity: "DEBUG", DebugLevel: 20}}
	if res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, in, false); err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	// the same loggers again, now to be saved: config-write without a reload
	res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, in, true)
	if err != nil || res.Status != StatusOK || e.fake.Reconfigured != 1 || e.fake.CallCount("config-write") != 1 {
		t.Fatalf("%+v %v, config-set %d", res, err, e.fake.Reconfigured)
	}
	if audit := e.audit(t); !strings.HasSuffix(audit.Target, "(saved as running)") {
		t.Errorf("audit: %+v", audit)
	}
	// a server without loggers is saved the same way, and a broken answer when
	// verifying is reported
	e.fake.Config["loggers"] = []any{}
	if res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, []Logger{}, true); err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	e.fake.Fail = map[string]keatest.Failure{"config-get": {Garbage: true, Skip: 2}}
	if res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, []Logger{}, true); err != nil || res.Status != StatusPartial {
		t.Errorf("broken answer when verifying: %+v %v", res, err)
	}
}

func TestLoggingOfOneDHCP6Peer(t *testing.T) {
	e, fake6, peer := setupPair6(t)
	in := []Logger{{Name: "kea-dhcp6.packets", Severity: "DEBUG", DebugLevel: 40}}
	res, err := e.mgr.UpdateLogging(context.Background(), "admin", "standby", true, in, false)
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if peer.Reconfigured != 1 || fake6.Reconfigured != 0 || e.fake.Reconfigured != 0 {
		t.Errorf("config-set %d/%d/%d", peer.Reconfigured, fake6.Reconfigured, e.fake.Reconfigured)
	}
	if audit := e.audit(t); audit.Action != "logging6-set" || !strings.Contains(audit.Target, "standby (DHCPv6)") {
		t.Errorf("audit: %+v", audit)
	}
	var v *ValidationError
	if _, err := e.mgr.UpdateLogging(context.Background(), "admin", "standby", true, []Logger{{Name: "kea-dhcp4", Severity: "INFO"}}, false); !errors.As(err, &v) {
		t.Errorf("DHCPv4 name on kea-dhcp6: %v", err)
	}
}

func TestLoggingVerifyFails(t *testing.T) {
	e := setup(t)
	// Kea answers success but keeps its configuration
	e.fake.Fail = map[string]keatest.Failure{"config-set": {Result: 0}}
	res, err := e.mgr.UpdateLogging(context.Background(), "admin", "primary", false, []Logger{{Name: "kea-dhcp4", Severity: "WARN"}}, false)
	if err != nil || res.Status != StatusPartial || !strings.Contains(res.Message, "applied, but verification failed") {
		t.Fatalf("%+v %v", res, err)
	}
}
