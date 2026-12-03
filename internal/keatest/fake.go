// Package keatest provides an in-memory stand-in for the kea-dhcp4 HTTP control
// socket. It reproduces the documented quirks of the real API: answers wrapped
// in a list, reservation-get reporting a missing host with result 0,
// reservation-del reporting it with result 1, and reservation writes defaulting
// to the (absent) hosts database unless operation-target is "memory".
//
// With HostsDatabase the fake also has a hosts-database: writes and reads that
// name operation-target "database" then work on DBHosts, those that name
// "memory" on the configuration, and a read without a target answers with both.
// Without it, every command that names "database" fails as that of a Kea
// without a host backend.
package keatest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Server is the fake. All fields are guarded by Lock; tests adjust them directly.
type Server struct {
	sync.Mutex

	Version string
	Config  map[string]any
	HA      []any
	// Sockets is the socket state of status-get.
	Sockets map[string]any
	// DropHostsOnSubnetUpdate acts like a Kea that loses the reservations of a
	// subnet on subnet-update, which Kea 3.0 does not do.
	DropHostsOnSubnetUpdate bool
	Stats                   map[string]any
	Leases                  []map[string]any
	Hosts                   []map[string]any
	Persisted               []map[string]any // state of Hosts at the last config-write
	// HostsDatabase turns the fake into a Kea with a hosts-database, which holds
	// DBHosts. Writes and reads for operation-target "database" work on it.
	HostsDatabase bool
	// DBHosts are the reservations of the hosts-database.
	DBHosts    []map[string]any
	Calls      []string
	Fail       map[string]Failure
	Unknown    map[string]bool // commands answered with result 2
	User, Pass string
	// DHCP6 makes the fake a kea-dhcp6: config-get answers with Dhcp6 and the
	// leases come from Leases6.
	DHCP6   bool
	Leases6 []map[string]any
	// Reconfigured counts the config-set commands that replaced Config.
	Reconfigured int
	// HAStateAfterReload, when set, is the HA state the server reports after a
	// config-set, as a real one passes through waiting and syncing.
	HAStateAfterReload string
	// Hold keeps a command waiting until its channel is closed, as a slow Kea
	// would, without blocking other commands meanwhile.
	Hold map[string]chan struct{}
}

// Failure makes one command misbehave. With result 0 it reports success and does nothing.
type Failure struct {
	Result int
	Text   string
	Drop   bool // abort the connection without an answer
	After  bool // Drop only after the command took effect
	Skip   int  // calls that still work before the failure starts
	// Garbage answers with success and arguments of a wrong type.
	Garbage bool
}

// New returns a fake with one subnet and a hot-standby HA state.
func New() *Server {
	return &Server{
		Version: "3.0.3",
		Config: map[string]any{
			"valid-lifetime": 4000,
			"control-sockets": []any{map[string]any{
				"socket-type": "http",
				"authentication": map[string]any{
					"type":    "basic",
					"clients": []any{map[string]any{"user": "admin", "password": "s3cret"}},
				},
			}},
			"option-data": []any{map[string]any{"name": "domain-name-servers", "code": 6, "space": "dhcp4", "data": "192.0.2.53"}},
			"subnet4": []any{map[string]any{
				"id":     1,
				"subnet": "192.0.2.0/24",
				"pools":  []any{map[string]any{"pool": "192.0.2.100 - 192.0.2.199"}},
				"option-data": []any{map[string]any{
					"name": "routers", "code": 3, "space": "dhcp4", "data": "192.0.2.1",
				}},
			}},
		},
		HA: []any{map[string]any{
			"ha-mode": "hot-standby",
			"ha-servers": map[string]any{
				"local": map[string]any{
					"role": "primary", "scopes": []any{"server1"}, "server-name": "server1",
					"state": "hot-standby", "system-time": "2026-10-30 12:00:00",
				},
				"remote": map[string]any{
					"age": 3, "clock-skew": 0, "communication-interrupted": false, "in-touch": true,
					"last-scopes": []any{}, "last-state": "hot-standby", "role": "standby",
					"server-name": "server2", "system-time": "2026-10-30 12:00:00",
				},
			},
		}},
		Stats: map[string]any{
			"pkt4-received":                        [][]any{{10, "2026-10-30 12:00:00.000000"}, {9, "2026-10-30 11:00:00.000000"}},
			"subnet[1].total-addresses":            [][]any{{100, "2026-10-30 12:00:00.000000"}},
			"subnet[1].assigned-addresses":         [][]any{{42, "2026-10-30 12:00:00.000000"}},
			"subnet[1].pool[0].total-addresses":    [][]any{{100, "2026-10-30 12:00:00.000000"}},
			"subnet[1].pool[0].assigned-addresses": [][]any{{42, "2026-10-30 12:00:00.000000"}},
		},
		Sockets: map[string]any{"status": "ready"},
		Fail:    map[string]Failure{},
		Unknown: map[string]bool{},
	}
}

// New6 returns a kea-dhcp6 fake with one ULA subnet, two leases and a reservation.
func New6() *Server {
	now := time.Now().Unix()
	return &Server{
		Version: "3.0.3",
		DHCP6:   true,
		Config: map[string]any{
			"valid-lifetime": 86400,
			"subnet6": []any{map[string]any{
				"id":        1,
				"subnet":    "fd00:db8:1::/64",
				"interface": "lan",
				"pools":     []any{map[string]any{"pool": "fd00:db8:1::1000 - fd00:db8:1::ffff"}},
				"pd-pools":  []any{map[string]any{"prefix": "fd00:db8:2::", "prefix-len": 48, "delegated-len": 56}},
				"option-data": []any{map[string]any{
					"name": "dns-servers", "code": 23, "space": "dhcp6", "data": "fd00:db8:1::1",
				}},
			}},
		},
		Leases6: []map[string]any{
			{"ip-address": "fd00:db8:1::1000", "type": "IA_NA", "duid": "00:03:00:01:00:00:0c:00:00:01", "iaid": 1,
				"hw-address": "00:00:0c:00:00:01", "hostname": "printer", "subnet-id": 1, "state": 0, "cltt": now - 60, "valid-lft": 86400, "preferred-lft": 43200},
			{"ip-address": "fd00:db8:1::1001", "type": "IA_NA", "duid": "00:04:aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99", "iaid": 7,
				"hostname": "laptop", "subnet-id": 1, "state": 0, "cltt": now - 300, "valid-lft": 86400, "preferred-lft": 43200},
		},
		Hosts: []map[string]any{
			{"subnet-id": 1, "duid": "00:03:00:01:00:00:0c:00:00:01", "ip-addresses": []any{"fd00:db8:1::10"}, "hostname": "printer"},
		},
		Sockets: map[string]any{"status": "ready"},
		Fail:    map[string]Failure{},
		Unknown: map[string]bool{},
	}
}

// HasCall reports whether a command was received.
func (s *Server) HasCall(command string) bool {
	s.Lock()
	defer s.Unlock()
	return slices.Contains(s.Calls, command)
}

// CallCount reports how often the fake received command.
func (s *Server) CallCount(command string) int {
	s.Lock()
	defer s.Unlock()
	n := 0
	for _, c := range s.Calls {
		if c == command {
			n++
		}
	}
	return n
}

// ServeHTTP implements the control socket.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.Lock()
	defer s.Unlock()

	if s.User != "" {
		if u, p, ok := r.BasicAuth(); !ok || u != s.User || p != s.Pass {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}
	var req struct {
		Command   string         `json:"command"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		reply(w, 1, "bad request", nil)
		return
	}
	s.Calls = append(s.Calls, req.Command)
	if gate := s.Hold[req.Command]; gate != nil {
		s.Unlock()
		<-gate
		s.Lock()
	}

	if s.Unknown[req.Command] {
		reply(w, 2, fmt.Sprintf("'%s' command not supported.", req.Command), nil)
		return
	}
	failure, failing := s.Fail[req.Command]
	if failing && failure.Skip > 0 {
		failure.Skip--
		s.Fail[req.Command] = failure
		failing = false
	}
	if failing && !failure.After {
		if failure.Drop {
			panic(http.ErrAbortHandler)
		}
		if failure.Garbage {
			reply(w, 0, "", "garbage")
			return
		}
		reply(w, failure.Result, failure.Text, nil)
		return
	}
	result, text, args := s.handle(req.Command, req.Arguments)
	if failing && failure.After {
		panic(http.ErrAbortHandler)
	}
	reply(w, result, text, args)
}

func reply(w http.ResponseWriter, result int, text string, args any) {
	body := map[string]any{"result": result, "text": text}
	if args != nil {
		body["arguments"] = args
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode([]any{body})
}

func (s *Server) handle(command string, args map[string]any) (int, string, any) {
	switch command {
	case "list-commands":
		commands := []any{"status-get", "config-get", "config-write", "lease4-get-all", "reservation-add", "class-get", "class-update"}
		if s.DHCP6 {
			commands = []any{"status-get", "config-get", "lease6-get-all", "reservation-get-all", "reservation-add"}
		}
		family := "subnet4"
		if s.DHCP6 {
			family = "subnet6"
		}
		if !s.Unknown[family+"-update"] {
			commands = append(commands, family+"-get", family+"-update")
		}
		return 0, "", commands
	case "subnet4-get", "subnet6-get":
		key := strings.TrimSuffix(command, "-get")
		subnets, _ := s.Config[key].([]any)
		for _, item := range subnets {
			if o := item.(map[string]any); sameID(o["id"], args["id"]) {
				return 0, "Info about subnet returned", map[string]any{key: []any{o}}
			}
		}
		return 3, "No subnet found", nil
	case "subnet4-update", "subnet6-update":
		key := strings.TrimSuffix(command, "-update")
		update := args[key].([]any)[0].(map[string]any)
		if _, ok := update["reservations"]; ok {
			return 1, "reservations are not allowed in " + command, nil
		}
		subnets, _ := s.Config[key].([]any)
		for i, item := range subnets {
			if sameID(item.(map[string]any)["id"], update["id"]) {
				subnets[i] = update
				if s.DropHostsOnSubnetUpdate {
					s.Hosts = slices.DeleteFunc(s.Hosts, func(h map[string]any) bool { return sameID(h["subnet-id"], update["id"]) })
				}
				return 0, "subnet updated", nil
			}
		}
		return 1, "No subnet found", nil
	case "class-get":
		classes, _ := s.Config["client-classes"].([]any)
		for _, item := range classes {
			if o := item.(map[string]any); o["name"] == args["name"] {
				return 0, "Class definition returned", map[string]any{"client-classes": []any{o}}
			}
		}
		return 3, "Class not found", nil
	case "class-add":
		classes, _ := s.Config["client-classes"].([]any)
		s.Config["client-classes"] = append(classes, args["client-classes"].([]any)[0])
		return 0, "Class added.", nil
	case "class-update":
		update := args["client-classes"].([]any)[0].(map[string]any)
		classes, _ := s.Config["client-classes"].([]any)
		for i, item := range classes {
			if item.(map[string]any)["name"] == update["name"] {
				classes[i] = update
				return 0, "Class updated.", nil
			}
		}
		return 3, "Class not found", nil
	case "class-del":
		classes, _ := s.Config["client-classes"].([]any)
		for i, item := range classes {
			if item.(map[string]any)["name"] == args["name"] {
				s.Config["client-classes"] = slices.Delete(classes, i, i+1)
				return 0, "Class deleted.", nil
			}
		}
		return 3, "Class not found", nil
	case "version-get":
		return 0, s.Version, nil
	case "ha-maintenance-start":
		s.setHAState("partner-in-maintenance")
		return 0, "Server is now in the partner-in-maintenance state.", nil
	case "ha-maintenance-cancel":
		s.setHAState("hot-standby")
		return 0, "Server maintenance successfully canceled.", nil
	case "ha-reset":
		s.setHAState("waiting")
		return 0, "HA state machine reset.", nil
	case "ha-sync":
		if args["server-name"] == nil {
			return 1, "'server-name' is mandatory", nil
		}
		return 0, "Lease database synchronization complete.", nil
	case "status-get":
		return 0, "", map[string]any{
			"pid": 4711, "uptime": 86400, "reload": 3600,
			"high-availability": s.HA,
			"sockets":           s.Sockets,
		}
	case "config-get":
		cfg := map[string]any{}
		maps.Copy(cfg, s.Config)
		if s.DHCP6 {
			return 0, "", map[string]any{"Dhcp6": cfg, "hash": "ABC"}
		}
		return 0, "", map[string]any{"Dhcp4": cfg, "hash": "ABC"}
	case "config-test", "config-set":
		key := "Dhcp4"
		if s.DHCP6 {
			key = "Dhcp6"
		}
		section, ok := args[key].(map[string]any)
		if !ok || args["hash"] != nil {
			return 1, "configuration has no " + key + " section, or carries the hash of config-get", nil
		}
		if command == "config-set" {
			s.Config = section
			s.Reconfigured++
			if s.HAStateAfterReload != "" {
				s.setHAState(s.HAStateAfterReload)
			}
		}
		return 0, "Configuration successful.", nil
	case "config-write":
		s.Persisted = cloneHosts(s.Hosts)
		return 0, "Configuration written.", map[string]any{"filename": "/etc/kea/kea-dhcp4.conf", "size": 1}
	case "statistic-get-all":
		return 0, "", s.Stats
	case "lease4-get-all":
		if len(s.Leases) == 0 {
			return 3, "0 IPv4 lease(s) found.", map[string]any{"leases": []any{}}
		}
		return 0, fmt.Sprintf("%d IPv4 lease(s) found.", len(s.Leases)), map[string]any{"leases": s.Leases}
	case "lease6-get-all":
		if len(s.Leases6) == 0 {
			return 3, "0 IPv6 lease(s) found.", map[string]any{"leases": []any{}}
		}
		return 0, fmt.Sprintf("%d IPv6 lease(s) found.", len(s.Leases6)), map[string]any{"leases": s.Leases6}
	case "lease6-del":
		for i, l := range s.Leases6 {
			if l["ip-address"] == args["ip-address"] && l["type"] == args["type"] {
				s.Leases6 = slices.Delete(s.Leases6, i, i+1)
				return 0, "IPv6 lease deleted.", nil
			}
		}
		return 3, "IPv6 lease not found.", nil
	case "lease4-del":
		for i, l := range s.Leases {
			if l["ip-address"] == args["ip-address"] {
				s.Leases = slices.Delete(s.Leases, i, i+1)
				return 0, "IPv4 lease deleted.", nil
			}
		}
		return 3, "IPv4 lease not found.", nil
	case "ha-heartbeat":
		return 0, "HA peer status returned.", map[string]any{
			"state": "hot-standby", "date-time": time.Now().UTC().Format(time.RFC1123),
			"scopes": []any{"server1"}, "unsent-update-count": 7,
		}
	case "reservation-get-all":
		target, _ := args["operation-target"].(string)
		store, problem := s.hostsFor(target)
		if problem != "" {
			return 1, problem, nil
		}
		hosts := []map[string]any{}
		for _, h := range store {
			if fmt.Sprint(h["subnet-id"]) == fmt.Sprint(args["subnet-id"]) {
				hosts = append(hosts, h)
			}
		}
		if len(hosts) == 0 {
			return 3, "0 IPv4 host(s) found.", map[string]any{"hosts": hosts}
		}
		return 0, fmt.Sprintf("%d IPv4 host(s) found.", len(hosts)), map[string]any{"hosts": hosts}
	case "reservation-get":
		target, _ := args["operation-target"].(string)
		store, problem := s.hostsFor(target)
		if problem != "" {
			return 1, problem, nil
		}
		if i := findHost(store, args["subnet-id"], args["identifier-type"], args["identifier"]); i >= 0 {
			return 0, "Host found.", store[i]
		}
		return 0, "Host not found.", nil
	case "reservation-add":
		target, _ := args["operation-target"].(string)
		store, problem := s.hostStore("add", target)
		if problem != "" {
			return 1, problem, nil
		}
		h := args["reservation"].(map[string]any)
		for _, other := range *store {
			if fmt.Sprint(other["subnet-id"]) == fmt.Sprint(h["subnet-id"]) && h["ip-address"] != nil && other["ip-address"] == h["ip-address"] {
				return 1, "Host already exists with this address.", nil
			}
		}
		*store = append(*store, h)
		return 0, "Host added.", nil
	case "reservation-update":
		target, _ := args["operation-target"].(string)
		store, problem := s.hostStore("update", target)
		if problem != "" {
			return 1, problem, nil
		}
		h := args["reservation"].(map[string]any)
		idType, id := identifier(h)
		i := findHost(*store, h["subnet-id"], idType, id)
		if i < 0 {
			return 1, "Host not updated (not found).", nil
		}
		(*store)[i] = h
		return 0, "Host updated.", nil
	case "reservation-del":
		target, _ := args["operation-target"].(string)
		store, problem := s.hostStore("delete", target)
		if problem != "" {
			return 1, problem, nil
		}
		i := findHost(*store, args["subnet-id"], args["identifier-type"], args["identifier"])
		if i < 0 {
			return 1, "Host not deleted (not found).", nil
		}
		*store = slices.Delete(*store, i, i+1)
		return 0, "Host deleted.", nil
	}
	return 2, fmt.Sprintf("'%s' command not supported.", command), nil
}

// SetHAState changes the state the server reports as its own.
func (s *Server) SetHAState(state string) {
	s.Lock()
	defer s.Unlock()
	s.setHAState(state)
}

func (s *Server) setHAState(state string) {
	servers := s.HA[0].(map[string]any)["ha-servers"].(map[string]any)
	servers["local"].(map[string]any)["state"] = state
}

// findHost is the index of the host with this identifier in one store, or -1.
// Kea enforces uniqueness only within a source, never across them.
func findHost(store []map[string]any, subnet, idType, id any) int {
	key, _ := idType.(string)
	return slices.IndexFunc(store, func(h map[string]any) bool {
		return fmt.Sprint(h["subnet-id"]) == fmt.Sprint(subnet) && strings.EqualFold(fmt.Sprint(h[key]), fmt.Sprint(id))
	})
}

// hostsFor returns the reservations a read with this operation-target sees. As
// Kea does, a read without one answers with both sources.
func (s *Server) hostsFor(target string) ([]map[string]any, string) {
	switch target {
	case "memory":
		return s.Hosts, ""
	case "database":
		if !s.HostsDatabase {
			return nil, noHostsBackend("get")
		}
		return s.DBHosts, ""
	}
	return append(append([]map[string]any{}, s.Hosts...), s.DBHosts...), ""
}

// hostStore is the list a write with this operation-target changes, or the
// answer of a Kea that cannot write there.
func (s *Server) hostStore(verb, target string) (*[]map[string]any, string) {
	switch target {
	case "memory":
		return &s.Hosts, ""
	case "database":
		if !s.HostsDatabase {
			return nil, noHostsBackend(verb)
		}
		return &s.DBHosts, ""
	}
	return nil, noHostsBackend(verb)
}

// noHostsBackend is what a Kea without hosts-database answers when it was asked
// for that backend.
func noHostsBackend(verb string) string {
	return "Unable to " + verb + " a host because there is no hosts-database configured."
}

func identifier(h map[string]any) (string, any) {
	for _, t := range []string{"hw-address", "client-id", "duid", "circuit-id", "flex-id"} {
		if v, ok := h[t]; ok {
			return t, v
		}
	}
	return "", nil
}

func cloneHosts(in []map[string]any) []map[string]any {
	out := make([]map[string]any, len(in))
	copy(out, in)
	return out
}

// sameID compares subnet ids, which arrive as float64 from JSON and are int in the
// configurations of the tests.
func sameID(a, b any) bool {
	f := func(v any) float64 {
		switch n := v.(type) {
		case float64:
			return n
		case int:
			return float64(n)
		case int64:
			return float64(n)
		}
		return -1
	}
	return f(a) == f(b)
}
