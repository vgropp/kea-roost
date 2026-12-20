package manager

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/netip"
	"slices"
	"strings"

	"github.com/vgropp/kea-roost/internal/kea"
)

// Warnings list only a few addresses; the count tells the rest.
const maxListedAddresses = 8

// maxLifetime is the largest lifetime Kea stores, a 32 bit count of seconds.
const maxLifetime = math.MaxUint32

// SubnetInput is the editable part of a subnet.
type SubnetInput struct {
	Pools         []string `json:"pools"`
	Gateways      []string `json:"gateways"`
	DNSServers    []string `json:"dnsServers"`
	ValidLifetime int64    `json:"validLifetime"`
	// AdditionalClasses replaces evaluate-additional-classes; nil leaves it alone.
	AdditionalClasses *[]string `json:"additionalClasses,omitempty"`
	// PoolClasses does the same for single pools, by a pool of Pools. A pool that is
	// not named keeps its list.
	PoolClasses map[string][]string `json:"poolClasses,omitempty"`
	// Boot replaces the network boot fields the subnet itself sets; nil leaves them
	// alone, and an empty field inherits again.
	Boot *kea.Boot `json:"boot,omitempty"`
}

// maxAdditionalClasses bounds the list of additional classes of a subnet.
const maxAdditionalClasses = 32

// poolKey names a pool in Kea's "first-last" form, whatever its notation.
func poolKey(p kea.Pool) string { return p.First.String() + "-" + p.Last.String() }

// rawPools returns the pool entries of a subnet by their key.
func rawPools(raw map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	list, _ := raw["pools"].([]any)
	for _, item := range list {
		if o, ok := item.(map[string]any); ok {
			if p, err := kea.ParsePool(fmt.Sprint(o["pool"])); err == nil {
				out[poolKey(p)] = o
			}
		}
	}
	return out
}

// canonicalPools parses, sorts and rewrites the pools to Kea's "first-last" form.
func canonicalPools(texts []string, prefix netip.Prefix) ([]kea.Pool, []string) {
	var problems []string
	pools := make([]kea.Pool, 0, len(texts))
	bounds, err := kea.ParsePool(prefix.String())
	if err != nil {
		return nil, []string{err.Error()}
	}
	for _, text := range texts {
		p, err := kea.ParsePool(strings.TrimSpace(text))
		if err != nil || !p.First.Is4() || !p.Last.Is4() {
			problems = append(problems, fmt.Sprintf("invalid pool %q", text))
			continue
		}
		switch {
		case p.First.Compare(p.Last) > 0:
			problems = append(problems, fmt.Sprintf("pool %s ends before it starts", text))
		case !prefix.Contains(p.First) || !prefix.Contains(p.Last):
			problems = append(problems, fmt.Sprintf("pool %s is not inside %s", text, prefix))
		case prefix.Bits() < 31 && (p.First == bounds.First || p.Last == bounds.Last):
			problems = append(problems, fmt.Sprintf("pool %s contains the network or broadcast address", text))
		default:
			p.Text = poolKey(p)
			pools = append(pools, p)
		}
	}
	slices.SortFunc(pools, func(a, b kea.Pool) int { return a.First.Compare(b.First) })
	for i := 1; i < len(pools); i++ {
		if pools[i].First.Compare(pools[i-1].Last) <= 0 {
			problems = append(problems, fmt.Sprintf("pools %s and %s overlap", pools[i-1].Text, pools[i].Text))
		}
	}
	return pools, problems
}

func inPools(pools []kea.Pool, ip netip.Addr) bool {
	return slices.ContainsFunc(pools, func(p kea.Pool) bool { return p.Contains(ip) })
}

func listAddresses(ips []string) string {
	if len(ips) > maxListedAddresses {
		return fmt.Sprintf("%s and %d more", strings.Join(ips[:maxListedAddresses], ", "), len(ips)-maxListedAddresses)
	}
	return strings.Join(ips, ", ")
}

// checkSubnet validates a change against the current state of Kea and returns
// the subnet, the new pools and what the operator should know before applying.
func (m *Manager) checkSubnet(ctx context.Context, id int64, in *SubnetInput) (*kea.Subnet, []kea.Pool, []string, error) {
	config, err := m.source(ctx).client.ConfigGet(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	subnets, err := kea.ParseSubnets(config)
	if err != nil {
		return nil, nil, nil, err
	}
	classes, err := kea.ParseClasses(config)
	if err != nil {
		return nil, nil, nil, err
	}
	i := slices.IndexFunc(subnets, func(s kea.Subnet) bool { return s.ID == id })
	if i < 0 {
		return nil, nil, nil, ErrNotFound
	}
	subnet := &subnets[i]
	hosts, err := m.allHosts(ctx, subnets)
	if err != nil {
		return nil, nil, nil, err
	}

	pools, problems := canonicalPools(in.Pools, subnet.Prefix)
	if subnet.SharedNetwork != "" {
		problems = append(problems, fmt.Sprintf("subnet belongs to the shared network %s, which cannot be edited here", subnet.SharedNetwork))
	}
	for _, g := range in.Gateways {
		if ip, err := netip.ParseAddr(g); err != nil || !ip.Is4() || !subnet.Prefix.Contains(ip) {
			problems = append(problems, fmt.Sprintf("gateway %q is no address inside %s", g, subnet.Subnet))
		}
	}
	for _, d := range in.DNSServers {
		if ip, err := netip.ParseAddr(d); err != nil || !ip.Is4() {
			problems = append(problems, fmt.Sprintf("invalid DNS server %q", d))
		}
	}
	if in.ValidLifetime <= 0 || in.ValidLifetime > maxLifetime {
		problems = append(problems, fmt.Sprintf("lease lifetime must be between 1 and %d seconds", int64(maxLifetime)))
	}
	problems = append(problems, checkBoot(in.Boot)...)
	classWarnings, classProblems := checkAdditionalClasses(subnet, classes, in)
	problems = append(problems, classProblems...)
	poolWarnings, poolProblems := checkPoolClasses(subnet, pools, classes, in)
	problems = append(problems, poolProblems...)
	if len(problems) > 0 {
		return nil, nil, nil, &ValidationError{Problems: problems}
	}

	warnings := append(classWarnings, poolWarnings...)
	if len(pools) == 0 {
		warnings = append(warnings, "without a pool, only clients with a reservation get an address")
	}
	byIP, byMAC := indexHosts(hosts)
	leases, err := m.Leases(ctx)
	if err != nil {
		warnings = append(warnings, "Lease check not possible: "+err.Error())
	}
	var leaving []string
	for _, l := range leases {
		ip, err := netip.ParseAddr(l.IPAddress)
		_, reservedIP := byIP[l.IPAddress]
		_, reservedMAC := byMAC[strings.ToLower(l.HWAddress)]
		if err == nil && l.SubnetID == id && l.occupied() && !reservedIP && !reservedMAC && !inPools(pools, ip) {
			leaving = append(leaving, l.IPAddress)
		}
	}
	if len(leaving) > 0 {
		warnings = append(warnings, fmt.Sprintf("%d active leases without a reservation end up outside the pools and will get new addresses: %s", len(leaving), listAddresses(leaving)))
	}
	var inside []string
	for ip := range byIP {
		if addr, err := netip.ParseAddr(ip); err == nil && inPools(pools, addr) && subnet.PoolContaining(addr) == nil {
			inside = append(inside, ip)
		}
	}
	if len(inside) > 0 {
		slices.Sort(inside)
		warnings = append(warnings, fmt.Sprintf("%d reservations now lie inside a pool: %s", len(inside), listAddresses(inside)))
	}
	return subnet, pools, warnings, nil
}

// checkAdditionalClasses checks the additional classes of a subnet edit. It warns
// when an option the subnet sets itself hides the same option of such a class:
// the subnet wins over every class.
func checkAdditionalClasses(subnet *kea.Subnet, classes []kea.Class, in *SubnetInput) (warnings, problems []string) {
	if in.AdditionalClasses == nil {
		return nil, nil
	}
	return checkClassList(*in.AdditionalClasses, classes, ownAfterEdit(subnet, in))
}

// checkPoolClasses checks the additional classes of the pools and names the pools
// in PoolClasses the way Kea writes them. A list for a pool that does not exist is
// refused, so that it cannot get lost unnoticed.
func checkPoolClasses(subnet *kea.Subnet, pools []kea.Pool, classes []kea.Class, in *SubnetInput) (warnings, problems []string) {
	own := ownAfterEdit(subnet, in)
	byPool := make(map[string][]string, len(in.PoolClasses))
	for _, text := range slices.Sorted(maps.Keys(in.PoolClasses)) {
		key := ""
		if p, err := kea.ParsePool(strings.TrimSpace(text)); err == nil {
			key = poolKey(p)
		}
		if _, twice := byPool[key]; twice || !slices.ContainsFunc(pools, func(p kea.Pool) bool { return p.Text == key }) {
			problems = append(problems, fmt.Sprintf("classes are given for %q, which is no pool of this subnet or is named twice", text))
			continue
		}
		byPool[key] = in.PoolClasses[text]
		w, p := checkClassList(byPool[key], classes, own)
		for _, message := range w {
			warnings = append(warnings, "pool "+key+": "+message)
		}
		for _, message := range p {
			problems = append(problems, "pool "+key+": "+message)
		}
	}
	in.PoolClasses = byPool
	return warnings, problems
}

// checkClassList checks a list of additional classes; own holds the codes of the
// options the subnet sets itself.
func checkClassList(list []string, classes []kea.Class, own map[int64]bool) (warnings, problems []string) {
	if len(list) > maxAdditionalClasses {
		return nil, []string{fmt.Sprintf("at most %d additional classes", maxAdditionalClasses)}
	}
	seen := map[string]bool{}
	for _, name := range list {
		i := slices.IndexFunc(classes, func(c kea.Class) bool { return c.Name == name })
		switch {
		case seen[name]:
			problems = append(problems, fmt.Sprintf("class %s is listed twice", name))
			continue
		case i < 0:
			problems = append(problems, fmt.Sprintf("class %s does not exist", name))
			continue
		}
		seen[name] = true
		c := classes[i]
		if !c.Additional {
			warnings = append(warnings, fmt.Sprintf("class %s does not support subnets and pools (Kea: additional class), so Kea evaluates it for every client already and here once more", name))
		}
		for _, o := range c.Options {
			if own[o.Code] || own[kea.StandardCode(o.Name)] {
				warnings = append(warnings, fmt.Sprintf("the subnet sets %s itself, which wins over class %s: clear it in the subnet to let the class apply", o.Name, name))
			}
		}
	}
	return warnings, problems
}

// ownAfterEdit returns the codes of the options the subnet sets itself once the
// edit is applied.
func ownAfterEdit(subnet *kea.Subnet, in *SubnetInput) map[int64]bool {
	own := map[int64]bool{}
	for _, o := range subnet.Options {
		if o.Source == kea.SourceSubnet {
			own[o.Code] = true
			own[kea.StandardCode(o.Name)] = true
		}
	}
	if optionChanged(in.Gateways, subnet.OwnGateways(), subnet.Gateways()) {
		own[3] = len(in.Gateways) > 0
	}
	if optionChanged(in.DNSServers, subnet.OwnDNSServers(), subnet.DNSServers()) {
		own[6] = len(in.DNSServers) > 0
	}
	delete(own, 0)
	return own
}

// additionalChanged tells whether a subnet edit changes the additional classes.
func additionalChanged(subnet *kea.Subnet, in *SubnetInput) bool {
	return in.AdditionalClasses != nil && !slices.Equal(*in.AdditionalClasses, subnet.AdditionalClasses)
}

// bootChanged tells whether a subnet edit changes the network boot fields.
func bootChanged(subnet *kea.Subnet, in *SubnetInput) bool {
	return in.Boot != nil && *in.Boot != subnet.Boot
}

// listedClasses reads the additional classes of an entry under either name.
func listedClasses(raw map[string]any) []string {
	if raw["evaluate-additional-classes"] != nil {
		return stringList(raw["evaluate-additional-classes"])
	}
	return stringList(raw["require-client-classes"])
}

// verifyPoolClasses checks that Kea took the classes of the pools.
func verifyPoolClasses(raw map[string]any, want map[string][]string) error {
	pools := rawPools(raw)
	for key, classes := range want {
		if got := listedClasses(pools[key]); !slices.Equal(got, classes) {
			return fmt.Errorf("additional classes of pool %s are %v instead of %v", key, got, classes)
		}
	}
	return nil
}

// setAdditionalClasses writes the list under its Kea 3.0 name and drops the old one.
func setAdditionalClasses(raw map[string]any, list []string) {
	delete(raw, "require-client-classes")
	if len(list) == 0 {
		delete(raw, "evaluate-additional-classes")
		return
	}
	out := make([]any, 0, len(list))
	for _, name := range list {
		out = append(out, name)
	}
	raw["evaluate-additional-classes"] = out
}

// CheckSubnet returns the warnings a change would produce, without applying it.
func (m *Manager) CheckSubnet(ctx context.Context, id int64, in SubnetInput) ([]string, error) {
	_, _, warnings, err := m.checkSubnet(ctx, id, &in)
	if warnings == nil {
		warnings = []string{}
	}
	return warnings, err
}

func setSubnetOption(raw map[string]any, name string, values []string) {
	list, _ := raw["option-data"].([]any)
	data := strings.Join(values, ", ")
	out := make([]any, 0, len(list)+1)
	found := false
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok || o["name"] != name {
			out = append(out, item)
			continue
		}
		found = true
		if data != "" {
			o["data"] = data
			out = append(out, o)
		}
	}
	if !found && data != "" {
		out = append(out, map[string]any{"name": name, "data": data})
	}
	raw["option-data"] = out
}

// applySubnet writes the edited fields into a complete subnet entry. subnet4-update
// overwrites the entry, so everything else has to stay in it. Options and the
// lifetime are only touched when they change: the values shown can be inherited,
// and saving them unchanged would pin them to the subnet.
func applySubnet(raw map[string]any, subnet *kea.Subnet, pools []kea.Pool, in *SubnetInput) {
	previous := rawPools(raw)
	list := make([]any, 0, len(pools))
	for _, p := range pools {
		entry, ok := previous[p.Text]
		if !ok {
			entry = map[string]any{"pool": p.Text}
		}
		if classes, ok := in.PoolClasses[p.Text]; ok && !slices.Equal(classes, listedClasses(entry)) {
			setAdditionalClasses(entry, classes)
		}
		list = append(list, entry)
	}
	raw["pools"] = list

	if optionChanged(in.Gateways, subnet.OwnGateways(), subnet.Gateways()) {
		setSubnetOption(raw, "routers", in.Gateways)
	}
	if optionChanged(in.DNSServers, subnet.OwnDNSServers(), subnet.DNSServers()) {
		setSubnetOption(raw, "domain-name-servers", in.DNSServers)
	}
	if subnet.ValidLifetime == nil || *subnet.ValidLifetime != in.ValidLifetime {
		setLifetime(raw, "valid-lifetime", in.ValidLifetime)
	}
	if additionalChanged(subnet, in) {
		setAdditionalClasses(raw, *in.AdditionalClasses)
	}
	if bootChanged(subnet, in) {
		in.Boot.Put(raw)
	}

	prepareSubnetUpdate(raw)
}

// prepareSubnetUpdate removes what subnet4-update refuses but subnet4-get reports.
func prepareSubnetUpdate(raw map[string]any) {
	delete(raw, "reservations")
	for _, key := range []string{"4o6-interface", "4o6-interface-id", "4o6-subnet"} {
		if raw[key] == "" {
			delete(raw, key)
		}
	}
}

func poolTexts(raw map[string]any) []string {
	return slices.Sorted(maps.Keys(rawPools(raw)))
}

// UpdateSubnet changes the pools, gateway, DNS servers, lease lifetime, additional
// classes and network boot fields of a subnet.
func (m *Manager) UpdateSubnet(ctx context.Context, user string, id int64, in SubnetInput) (*Result, error) {
	ctx, cancel := detached(ctx)
	defer cancel()
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	subnet, pools, warnings, err := m.checkSubnet(ctx, id, &in)
	if err != nil {
		return nil, err
	}
	// the reservations of the subnet before the change, per server in turn
	var kept []kea.Host
	return m.run(ctx, change{
		user:         user,
		action:       "subnet4-update",
		target:       fmt.Sprintf("subnet %d, %s", id, subnet.Subnet),
		backupReason: "subnet-update",
		precheck:     m.sameSubnet(id, true),
		warnings:     warnings,
		mutate: func(ctx context.Context, k *kea.Client) error {
			raw, err := k.SubnetGet(ctx, id)
			if err != nil {
				return err
			}
			if raw == nil {
				return errors.New("subnet is missing in Kea")
			}
			if kept, err = k.Reservations(ctx, id); err != nil {
				return err
			}
			applySubnet(raw, subnet, pools, &in)
			return k.SubnetUpdate(ctx, raw)
		},
		verify: func(ctx context.Context, k *kea.Client) error {
			raw, err := k.SubnetGet(ctx, id)
			if err != nil {
				return err
			}
			if raw == nil {
				return errors.New("subnet is missing in Kea")
			}
			want := make([]string, 0, len(pools))
			for _, p := range pools {
				want = append(want, p.Text)
			}
			slices.Sort(want)
			if got := poolTexts(raw); !slices.Equal(got, want) {
				return fmt.Errorf("pools are %v instead of %v", got, want)
			}
			checks := []optionCheck{
				{"routers", in.Gateways, optionChanged(in.Gateways, subnet.OwnGateways(), subnet.Gateways())},
				{"domain-name-servers", in.DNSServers, optionChanged(in.DNSServers, subnet.OwnDNSServers(), subnet.DNSServers())},
			}
			lifetimes := []lifetimeCheck{{"valid-lifetime", in.ValidLifetime, subnet.ValidLifetime == nil || *subnet.ValidLifetime != in.ValidLifetime}}
			if additionalChanged(subnet, &in) {
				if got := listedClasses(raw); !slices.Equal(got, *in.AdditionalClasses) {
					return fmt.Errorf("additional classes are %v instead of %v", got, *in.AdditionalClasses)
				}
			}
			if bootChanged(subnet, &in) {
				if err := verifyBoot(raw, in.Boot); err != nil {
					return err
				}
			}
			if err := verifyPoolClasses(raw, in.PoolClasses); err != nil {
				return err
			}
			return verifySubnet(ctx, k, raw, id, kept, checks, lifetimes)
		},
	}), nil
}

// subnetsEditable reports whether Kea offers the subnet commands.
func (m *Manager) subnetsEditable(ctx context.Context) bool {
	commands, err := m.source(ctx).client.Commands(ctx)
	return err == nil && slices.Contains(commands, "subnet4-update")
}

// optionChanged tells whether a subnet option has to be written. The form shows
// what the subnet sets itself, and an empty field keeps inheriting. Values equal to
// the inherited ones count as unchanged as well, so that they are not pinned to
// the subnet just because they were sent back.
func optionChanged(in, own, effective []string) bool {
	if slices.Equal(in, own) {
		return false
	}
	return len(own) > 0 || !slices.Equal(in, effective)
}

// optionCheck is an option a subnet edit set; changed tells whether it had to.
type optionCheck struct {
	name    string
	want    []string
	changed bool
}

// lifetimeCheck is a lifetime a subnet edit set.
type lifetimeCheck struct {
	name    string
	want    int64
	changed bool
}

// optionValues reads an option of a subnet entry as a list.
func optionValues(raw map[string]any, name string) []string {
	list, _ := raw["option-data"].([]any)
	for _, item := range list {
		if o, ok := item.(map[string]any); ok && o["name"] == name {
			return splitOption(fmt.Sprint(o["data"]))
		}
	}
	return nil
}

func splitOption(data string) []string {
	var out []string
	for part := range strings.SplitSeq(data, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// verifySubnet checks after a subnet edit that Kea kept the reservations of the
// subnet and took the options and lifetimes that changed. Kea 3.0 keeps the
// reservations on subnet-update; another version that drops them is caught here.
func verifySubnet(ctx context.Context, k *kea.Client, raw map[string]any, id int64, kept []kea.Host, options []optionCheck, lifetimes []lifetimeCheck) error {
	after, err := k.Reservations(ctx, id)
	if err != nil {
		return err
	}
	if len(after) < len(kept) {
		return fmt.Errorf("the subnet held %d reservations before and %d after the change", len(kept), len(after))
	}
	for _, o := range options {
		if got := optionValues(raw, o.name); o.changed && !slices.Equal(got, o.want) {
			return fmt.Errorf("%s is %v instead of %v", o.name, got, o.want)
		}
	}
	for _, l := range lifetimes {
		if got, ok := number(raw[l.name]); l.changed && (!ok || got != l.want) {
			return fmt.Errorf("%s is %v instead of %d", l.name, raw[l.name], l.want)
		}
	}
	return nil
}

// stringList reads a JSON list of strings; anything else is left out.
func stringList(v any) []string {
	list, _ := v.([]any)
	out := []string{}
	for _, item := range list {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}
