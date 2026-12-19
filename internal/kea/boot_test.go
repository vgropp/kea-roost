package kea

import (
	"encoding/json"
	"slices"
	"testing"
)

// Unlike an option, a boot field of a class wins over the subnet.
func TestBootLayers(t *testing.T) {
	config := json.RawMessage(`{"Dhcp4": {"next-server": "192.0.2.1",
		"client-classes": [{"name": "a", "boot-file-name": "a.efi"}, {"name": "b", "boot-file-name": "b.efi", "next-server": "0.0.0.0"}],
		"shared-networks": [{"name": "lan", "boot-file-name": "lan.efi",
			"subnet4": [{"id": 1, "subnet": "192.0.2.0/24", "next-server": "192.0.2.5"}]}]}}`)
	layers, err := BootLayers(config, 1, []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range layers {
		for _, o := range l.Options {
			got = append(got, l.Source+": "+o.Data)
		}
	}
	want := []string{"global: 192.0.2.1", "shared network lan: lan.efi", "subnet 192.0.2.0/24: 192.0.2.5", "class b: b.efi", "class a: a.efi"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
