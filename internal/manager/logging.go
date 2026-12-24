package manager

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/vgropp/kea-roost/internal/kea"
)

// Kea has no command to change its logging at run time: the loggers are part of
// the configuration, so a change reloads the server with config-set, as the
// global options do. Each server keeps its own loggers, and their outputs are
// only shown, never changed.

const maxLoggers = 32

// Logger is one entry of the loggers of a Kea server.
type Logger struct {
	Name     string `json:"name"`
	Severity string `json:"severity"`
	// DebugLevel only counts with the severity DEBUG.
	DebugLevel int `json:"debugLevel"`
	// Output names where the logger writes, such as syslog or a file. Read only.
	Output string `json:"output,omitempty"`
}

// Logging is what the logging dialog of a server shows.
type Logging struct {
	Loggers []Logger `json:"loggers"`
	// Blockers say why the loggers cannot be changed; empty means they can.
	Blockers []string `json:"blockers"`
	// Notes are shown before saving, such as a skipped config-test.
	Notes []string `json:"notes"`
	// Suggestions are logger names Kea uses.
	Suggestions []string `json:"suggestions"`
}

var (
	logSeverities = []string{"FATAL", "ERROR", "WARN", "INFO", "DEBUG"}
	// the root logger of each family, or one below it such as kea-dhcp4.packets
	loggerName4 = regexp.MustCompile(`^kea-dhcp4(\.[a-z0-9]+([_-][a-z0-9]+)*)*$`)
	loggerName6 = regexp.MustCompile(`^kea-dhcp6(\.[a-z0-9]+([_-][a-z0-9]+)*)*$`)
	// loggers below the root that Kea uses, without the root name
	loggerSuffixes = []string{"alloc-engine", "bad-packets", "callouts", "commands", "ddns", "dhcpsrv", "eval", "ha-hooks", "hooks", "hosts", "leases", "options", "packets"}
)

func rootLogger(v6 bool) string {
	if v6 {
		return "kea-dhcp6"
	}
	return "kea-dhcp4"
}

func loggerSuggestions(v6 bool) []string {
	root := rootLogger(v6)
	out := []string{root, root + "." + strings.TrimPrefix(root, "kea-")}
	for _, s := range loggerSuffixes {
		out = append(out, root+"."+s)
	}
	return out
}

// loggerOutputs returns the output options of a logger entry under the key it
// uses: Kea accepts output-options and the older output_options.
func loggerOutputs(entry map[string]any) (string, []any) {
	for _, key := range []string{"output-options", "output_options"} {
		if list, ok := entry[key].([]any); ok {
			return key, list
		}
	}
	return "", nil
}

func loggerEntries(section map[string]any) []map[string]any {
	list, _ := section["loggers"].([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if entry, ok := item.(map[string]any); ok {
			out = append(out, entry)
		}
	}
	return out
}

// loggersOf reads the loggers of a configuration section. A missing severity is
// Kea's default INFO, and the debug level only counts with DEBUG.
func loggersOf(section map[string]any) []Logger {
	out := []Logger{}
	for _, entry := range loggerEntries(section) {
		l := Logger{Severity: "INFO"}
		l.Name, _ = entry["name"].(string)
		if s, ok := entry["severity"].(string); ok {
			l.Severity = strings.ToUpper(s)
		}
		if l.Severity == "DEBUG" {
			level, _ := number(entry["debuglevel"])
			l.DebugLevel = int(level)
		}
		_, outputs := loggerOutputs(entry)
		var names []string
		for _, o := range outputs {
			if o, ok := o.(map[string]any); ok {
				if name, ok := o["output"].(string); ok {
					names = append(names, name)
				}
			}
		}
		l.Output = strings.Join(names, ", ")
		out = append(out, l)
	}
	return out
}

// sameLoggers compares names, severities and debug levels, in any order.
func sameLoggers(a, b []Logger) bool {
	key := func(l Logger) string { return fmt.Sprintf("%s %s %d", l.Name, l.Severity, l.DebugLevel) }
	keys := func(list []Logger) []string {
		out := make([]string, len(list))
		for i, l := range list {
			out[i] = key(l)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(keys(a), keys(b))
}

// normalizeLoggers trims the input and says what is wrong with it. Any problem
// stops the change, so a logger with one is never written.
func normalizeLoggers(in []Logger, v6 bool) []string {
	var problems []string
	if len(in) > maxLoggers {
		problems = append(problems, fmt.Sprintf("at most %d loggers", maxLoggers))
	}
	root, pattern := rootLogger(v6), loggerName4
	if v6 {
		pattern = loggerName6
	}
	seen := map[string]bool{}
	for i := range in {
		l := &in[i]
		l.Name = strings.TrimSpace(l.Name)
		l.Severity = strings.ToUpper(strings.TrimSpace(l.Severity))
		switch {
		case len(l.Name) > 100 || !pattern.MatchString(l.Name):
			problems = append(problems, fmt.Sprintf("logger %.40q is not a name below %s, such as %s.packets", l.Name, root, root))
			continue
		case seen[l.Name]:
			problems = append(problems, fmt.Sprintf("logger %s is listed twice", l.Name))
		case !slices.Contains(logSeverities, l.Severity):
			problems = append(problems, fmt.Sprintf("logger %s: the severity is one of %s", l.Name, strings.Join(logSeverities, ", ")))
		case l.DebugLevel < 0 || l.DebugLevel > 99:
			problems = append(problems, fmt.Sprintf("logger %s: the debug level is 0 to 99", l.Name))
		}
		seen[l.Name] = true
		if l.Severity != "DEBUG" {
			l.DebugLevel = 0
		}
	}
	return problems
}

// mergeLoggers builds the loggers list from the form. An existing logger keeps
// its outputs and every other setting; a new one writes where the root logger,
// or else the first logger, writes.
func mergeLoggers(previous []map[string]any, in []Logger, v6 bool) []any {
	byName := map[string]map[string]any{}
	var template map[string]any
	for _, entry := range previous {
		name, _ := entry["name"].(string)
		byName[name] = entry
		if template == nil || name == rootLogger(v6) {
			template = entry
		}
	}
	out := make([]any, 0, len(in))
	for _, l := range in {
		entry := map[string]any{}
		if old, ok := byName[l.Name]; ok {
			maps.Copy(entry, old)
		} else if key, outputs := loggerOutputs(template); key != "" {
			entry[key] = outputs
		}
		entry["name"], entry["severity"] = l.Name, l.Severity
		delete(entry, "debuglevel")
		if l.Severity == "DEBUG" {
			entry["debuglevel"] = l.DebugLevel
		}
		out = append(out, entry)
	}
	return out
}

// Logging returns the loggers of one server and what keeps them from being
// changed.
func (m *Manager) Logging(ctx context.Context, name string, v6 bool) (*Logging, error) {
	s, err := m.serverNamed(name, v6)
	if err != nil {
		return nil, err
	}
	section, blockers := reloadState(ctx, s, v6)
	_, notes := m.skippedConfigTest(ctx, []server{s}, v6)
	return &Logging{
		Loggers:     loggersOf(section),
		Blockers:    append([]string{}, blockers...),
		Notes:       append([]string{}, notes...),
		Suggestions: loggerSuggestions(v6),
	}, nil
}

// UpdateLogging replaces the loggers of one server. Unless save is set, the
// change is not written to the configuration file and lasts until Kea restarts.
func (m *Manager) UpdateLogging(ctx context.Context, user, name string, v6 bool, in []Logger, save bool) (*Result, error) {
	ctx, cancel := detachedFor(ctx, globalWriteTimeout)
	defer cancel()
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	s, err := m.serverNamed(name, v6)
	if err != nil {
		return nil, err
	}
	problems := normalizeLoggers(in, v6)
	section, blockers := reloadState(ctx, s, v6)
	if problems = append(problems, blockers...); len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}
	unchanged := sameLoggers(loggersOf(section), in)
	if unchanged && !save {
		// a reload costs the server a few seconds of DHCP, so it needs a reason
		return &Result{Status: StatusOK, Message: "Nothing changed: the server already logs like this.", Steps: []Step{}, Warnings: []string{}}, nil
	}

	var warnings []string
	known := loggerSuggestions(v6)
	summary := make([]string, 0, len(in))
	for _, l := range in {
		if !slices.Contains(known, l.Name) {
			warnings = append(warnings, fmt.Sprintf("%s is no logger name Kea Roost knows. Kea accepts any name, but logs nothing under one it does not use: check the spelling.", l.Name))
		}
		entry := l.Name + " " + l.Severity
		if l.Severity == "DEBUG" {
			entry += fmt.Sprintf(" %d", l.DebugLevel)
		}
		summary = append(summary, entry)
	}
	target := "logging of " + label(s.name, v6) + ": " + strings.Join(summary, ", ")
	if len(in) == 0 {
		target += "no loggers"
	}
	if !save {
		target += " (not saved)"
	}
	action := "logging-set"
	if v6 {
		action = "logging6-set"
	}
	verifyLoggers := func(section map[string]any) error {
		if got := loggersOf(section); !sameLoggers(got, in) {
			return fmt.Errorf("the loggers in Kea are %v", got)
		}
		return nil
	}
	if unchanged {
		// Kea already logs like this since a change that was not saved: save it
		// without a reload
		return m.runOn(ctx, []server{s}, change{
			user: user, action: action, target: target + " (saved as running)", backupReason: "logging", warnings: warnings,
			mutate: func(context.Context, *kea.Client) error { return nil },
			verify: func(ctx context.Context, k *kea.Client) error {
				config, err := k.ConfigGet(ctx)
				if err != nil {
					return err
				}
				section, err := configSection(config, v6)
				if err != nil {
					return err
				}
				return verifyLoggers(section)
			},
		}), nil
	}
	skip, notes := m.skippedConfigTest(ctx, []server{s}, v6)
	warnings = append(append([]string{"Kea reloaded its whole configuration: the server answered no DHCP request for a moment, and an HA pair synchronized its leases again."}, notes...), warnings...)
	var kept int
	return m.runOn(ctx, []server{s}, change{
		user:         user,
		action:       action,
		target:       target,
		backupReason: "logging",
		warnings:     warnings,
		temporary:    !save,
		mutate: func(ctx context.Context, k *kea.Client) error {
			var err error
			kept, err = reloadWith(ctx, k, v6, skip[k], func(section map[string]any) {
				if len(in) == 0 {
					delete(section, "loggers")
					return
				}
				section["loggers"] = mergeLoggers(loggerEntries(section), in, v6)
			})
			return err
		},
		verify: func(ctx context.Context, k *kea.Client) error {
			return verifyReload(ctx, k, v6, kept, verifyLoggers)
		},
	}), nil
}
