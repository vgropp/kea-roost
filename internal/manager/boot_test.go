package manager

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vgropp/kea-roost/internal/kea"
)

var pxe = kea.Boot{NextServer: "192.0.2.5", BootFileName: "pxelinux.0"}

func TestReservationBoot(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	in := input()
	in.Boot = &kea.Boot{NextServer: " 192.0.2.5 ", BootFileName: "pxelinux.0"}
	ok := func(res *Result, err error) {
		t.Helper()
		if err != nil || res.Status != StatusOK {
			t.Fatalf("got %+v %v", res, err)
		}
	}
	boot := func() kea.Boot {
		t.Helper()
		list, err := e.mgr.Reservations(ctx)
		if err != nil || len(list.Reservations) != 1 {
			t.Fatalf("got %+v %v", list, err)
		}
		return list.Reservations[0].Boot
	}
	ok(e.mgr.CreateReservation(ctx, "u", in))
	if got := boot(); got != pxe {
		t.Errorf("created %+v", got)
	}

	// a request that does not know the fields keeps them, also on another MAC
	in.Boot = nil
	ok(e.mgr.UpdateReservation(ctx, "u", in))
	moved := in
	moved.NewIdentifierType, moved.NewIdentifier = "hw-address", "02:00:00:00:00:77"
	ok(e.mgr.UpdateReservation(ctx, "u", moved))
	if got := boot(); got != pxe {
		t.Errorf("after the move %+v", got)
	}

	in.Identifier, in.Boot = moved.NewIdentifier, &kea.Boot{}
	ok(e.mgr.UpdateReservation(ctx, "u", in))
	if got := boot(); got != (kea.Boot{}) {
		t.Errorf("not cleared: %+v", got)
	}
}

func TestClassBoot(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if res, err := e.mgr.CreateClass(ctx, "u", ClassInput{Name: "pxe", Boot: &pxe}); err != nil || res.Status != StatusOK {
		t.Fatalf("got %+v %v", res, err)
	}
	// without boot in the request the class keeps it
	if res, err := e.mgr.UpdateClass(ctx, "u", "pxe", ClassInput{}); err != nil || res.Status != StatusOK {
		t.Fatalf("got %+v %v", res, err)
	}
	if list, err := e.mgr.Classes(ctx); err != nil || list.Classes[0].Boot != pxe {
		t.Fatalf("got %+v %v", list, err)
	}
	if _, err := e.mgr.UpdateClass(ctx, "u", "pxe", ClassInput{Boot: &kea.Boot{}}); err == nil {
		t.Error("a class without any setting was accepted")
	}
}

func TestCheckBoot(t *testing.T) {
	for want, b := range map[string]kea.Boot{
		"no IPv4 address":  {NextServer: "tftp.example"},
		"\"0.0.0.0\"":      {NextServer: "0.0.0.0"},
		"longer than 63":   {ServerHostname: strings.Repeat("a", 64)},
		"longer than 127":  {BootFileName: strings.Repeat("a", 128)},
		"printable ASCII":  {BootFileName: "a\nb"},
		"server name may ": {ServerHostname: "bööt"},
	} {
		if got := strings.Join(checkBoot(&b), "; "); !strings.Contains(got, want) {
			t.Errorf("%+v: %q", b, got)
		}
	}
	if got := checkBoot(&kea.Boot{NextServer: "192.0.2.5", ServerHostname: strings.Repeat("a", 63), BootFileName: strings.Repeat("a", 127)}); len(got) > 0 {
		t.Errorf("got %v", got)
	}
}

func TestSubnetBoot(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.fake.Config["next-server"], e.fake.Config["boot-file-name"] = "192.0.2.9", "global.efi"
	update := func(b *kea.Boot) {
		t.Helper()
		in := subnetInput()
		in.Boot = b
		if res, err := e.mgr.UpdateSubnet(ctx, "u", 1, in); err != nil || res.Status != StatusOK {
			t.Fatalf("got %+v %v", res, err)
		}
	}
	view := func() SubnetView {
		t.Helper()
		list, err := e.mgr.Subnets(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return list.Subnets[0]
	}

	update(&kea.Boot{})
	if v := view(); v.Boot != (kea.Boot{}) || v.InheritedBoot != (kea.Boot{NextServer: "192.0.2.9", BootFileName: "global.efi"}) {
		t.Errorf("inherited values: %+v %+v", v.Boot, v.InheritedBoot)
	}
	update(&pxe)
	update(nil)
	if got := view().Boot; got != pxe {
		t.Errorf("got %+v, want %+v", got, pxe)
	}
	update(&kea.Boot{BootFileName: "own.efi"})
	if raw := e.rawSubnet(); raw["next-server"] != nil || raw["boot-file-name"] != "own.efi" {
		t.Errorf("subnet %v", raw)
	}
	in := subnetInput()
	in.Boot = &kea.Boot{NextServer: "tftp.lan"}
	if _, err := e.mgr.CheckSubnet(ctx, 1, in); err == nil {
		t.Error("a host name was accepted as TFTP server")
	}
}

func TestPoolClasses(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if res, err := e.mgr.CreateClass(ctx, "u", ClassInput{Name: "pxe", Additional: new(true), Boot: &pxe}); err != nil || res.Status != StatusOK {
		t.Fatalf("got %+v %v", res, err)
	}
	pool := func() map[string]any { return e.rawSubnet()["pools"].([]any)[0].(map[string]any) }
	pool()["client-class"] = "guests"

	in := subnetInput()
	in.PoolClasses = map[string][]string{in.Pools[0]: {"pxe"}}
	if res, err := e.mgr.UpdateSubnet(ctx, "u", 1, in); err != nil || res.Status != StatusOK {
		t.Fatalf("got %+v %v", res, err)
	}
	if got := fmt.Sprint(pool()["evaluate-additional-classes"], pool()["client-class"]); got != "[pxe]guests" {
		t.Errorf("pool %v", pool())
	}
	if list, _ := e.mgr.Classes(ctx); !slices.Equal(list.Classes[0].Subnets, []int64{1}) {
		t.Errorf("usage %+v", list.Classes[0])
	}
	if _, err := e.mgr.DeleteClass(ctx, "u", "pxe"); err == nil {
		t.Error("a class of a pool was deleted")
	}

	in.PoolClasses = nil
	if res, err := e.mgr.UpdateSubnet(ctx, "u", 1, in); err != nil || res.Status != StatusOK || pool()["evaluate-additional-classes"] == nil {
		t.Errorf("the list was not kept: %+v %v %v", res, err, pool())
	}

	for want, classes := range map[string]map[string][]string{
		"no pool of this subnet": {"192.0.2.1-192.0.2.2": {"pxe"}},
		"does not exist":         {in.Pools[0]: {"missing"}},
	} {
		in.PoolClasses = classes
		_, err := e.mgr.UpdateSubnet(ctx, "u", 1, in)
		if v, ok := errors.AsType[*ValidationError](err); !ok || !strings.Contains(v.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}

	in.PoolClasses = map[string][]string{in.Pools[0]: {}}
	if res, err := e.mgr.UpdateSubnet(ctx, "u", 1, in); err != nil || res.Status != StatusOK || pool()["evaluate-additional-classes"] != nil {
		t.Errorf("the list was not cleared: %+v %v %v", res, err, pool())
	}
}
