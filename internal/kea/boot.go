package kea

import (
	"cmp"
	"encoding/json"
)

// Boot holds the fixed fields of a DHCPv4 answer that a client boots from the
// network with. They are no DHCP options, and a class wins over a subnet here.
type Boot struct {
	// NextServer is the address of the TFTP server.
	NextServer     string `json:"nextServer,omitempty"`
	ServerHostname string `json:"serverHostname,omitempty"`
	BootFileName   string `json:"bootFileName,omitempty"`
}

// rawBoot reads the fields of any level of the configuration.
type rawBoot struct {
	NextServer     string `json:"next-server"`
	ServerHostname string `json:"server-hostname"`
	BootFileName   string `json:"boot-file-name"`
}

// boot drops the address Kea reports for an unset next-server.
func (r rawBoot) boot() Boot {
	if r.NextServer == "0.0.0.0" {
		r.NextServer = ""
	}
	return Boot(r)
}

// or fills the fields b leaves empty from a weaker level.
func (b Boot) or(weaker Boot) Boot {
	return Boot{
		NextServer:     cmp.Or(b.NextServer, weaker.NextServer),
		ServerHostname: cmp.Or(b.ServerHostname, weaker.ServerHostname),
		BootFileName:   cmp.Or(b.BootFileName, weaker.BootFileName),
	}
}

// BootOf reads the boot fields of a reservation or class entry.
func BootOf(entry map[string]any) Boot {
	text := func(key string) string {
		s, _ := entry[key].(string)
		return s
	}
	return rawBoot{text("next-server"), text("server-hostname"), text("boot-file-name")}.boot()
}

// pairs lists the fields under Kea's names, set or not.
func (b Boot) pairs() []Option {
	return []Option{{Name: "next-server", Data: b.NextServer}, {Name: "server-hostname", Data: b.ServerHostname}, {Name: "boot-file-name", Data: b.BootFileName}}
}

// Put writes the fields into an entry and removes the empty ones.
func (b Boot) Put(entry map[string]any) {
	for _, o := range b.pairs() {
		if o.Data == "" {
			delete(entry, o.Name)
		} else {
			entry[o.Name] = o.Data
		}
	}
}

// Fields lists what is set. The names tell the fields from the options 66 and 67.
func (b Boot) Fields() []Option {
	out := []Option{}
	for _, o := range b.pairs() {
		if o.Data != "" {
			o.Name += " field"
			out = append(out, o)
		}
	}
	return out
}

// BootLayers returns the levels that set boot fields for a client, from the weakest
// to the strongest: global, shared network, subnet, classes. Of two classes the
// first one wins. A reservation is stronger than all of these.
func BootLayers(config json.RawMessage, subnetID int64, classes []string) ([]OptionLayer, error) {
	doc, err := parseScopes(config)
	if err != nil {
		return nil, err
	}
	layers := []OptionLayer{{"global", doc.boot().Fields()}}
	subnet, network := doc.find(subnetID)
	if network != nil {
		layers = append(layers, OptionLayer{"shared network " + network.Name, network.boot().Fields()})
	}
	if subnet != nil {
		layers = append(layers, OptionLayer{"subnet " + subnet.Subnet, subnet.boot().Fields()})
	}
	return append(layers, classLayers(doc.Classes, classes, func(c rawClass) []Option { return c.boot().Fields() })...), nil
}
