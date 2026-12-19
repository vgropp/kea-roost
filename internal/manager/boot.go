package manager

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/vgropp/kea-roost/internal/kea"
)

// The DHCP message has room for 64 and 128 bytes, with a zero at the end.
const (
	maxServerHostname = 63
	maxBootFileName   = 127
)

// checkBoot validates boot fields and brings them into Kea's form; nil is fine.
func checkBoot(b *kea.Boot) []string {
	if b == nil {
		return nil
	}
	var problems []string
	b.NextServer = strings.TrimSpace(b.NextServer)
	if b.NextServer != "" {
		ip, err := netip.ParseAddr(b.NextServer)
		if err != nil || !ip.Is4() || ip.IsUnspecified() {
			problems = append(problems, fmt.Sprintf("the TFTP server %q is no IPv4 address", b.NextServer))
		}
	}
	for _, f := range []struct {
		label string
		value *string
		max   int
	}{{"server name", &b.ServerHostname, maxServerHostname}, {"boot file", &b.BootFileName, maxBootFileName}} {
		*f.value = strings.TrimSpace(*f.value)
		if len(*f.value) > f.max {
			problems = append(problems, fmt.Sprintf("the %s is longer than %d characters", f.label, f.max))
		}
		if strings.ContainsFunc(*f.value, func(r rune) bool { return r < ' ' || r > '~' }) {
			problems = append(problems, fmt.Sprintf("the %s may only contain printable ASCII characters", f.label))
		}
	}
	return problems
}

// verifyBoot compares the boot fields Kea holds with those asked for, if any.
func verifyBoot(entry map[string]any, want *kea.Boot) error {
	if want == nil {
		return nil
	}
	if got := kea.BootOf(entry); got != *want {
		return fmt.Errorf("the network boot settings are %+v instead of %+v", got, *want)
	}
	return nil
}
