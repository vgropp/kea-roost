package kea_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/vgropp/kea-roost/internal/kea"
	"github.com/vgropp/kea-roost/internal/keatest"
)

func writePEM(t *testing.T, name, kind string, data []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// The control socket over TLS: only with the right CA, and with a client certificate if
// the server asks for one.
func TestTLS(t *testing.T) {
	srv := httptest.NewUnstartedServer(keatest.New())
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	key, err := x509.MarshalPKCS8PrivateKey(srv.TLS.Certificates[0].PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	ca := writePEM(t, "ca.pem", "CERTIFICATE", srv.Certificate().Raw)
	keyFile := writePEM(t, "key.pem", "PRIVATE KEY", key)

	for name, c := range map[string]struct {
		options kea.Options
		works   bool
	}{
		"all":                        {kea.Options{CAFile: ca, ClientCert: ca, ClientKey: keyFile}, true},
		"unknown CA":                 {kea.Options{ClientCert: ca, ClientKey: keyFile}, false},
		"without client certificate": {kea.Options{CAFile: ca}, false},
	} {
		c.options.URL = srv.URL
		client, err := kea.NewClient(c.options)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.Version(context.Background()); (err == nil) != c.works {
			t.Errorf("%s: %v", name, err)
		}
	}

	for name, options := range map[string]kea.Options{
		"missing CA":   {CAFile: filepath.Join(t.TempDir(), "missing")},
		"CA is a key":  {CAFile: keyFile},
		"missing key":  {ClientCert: ca},
		"key mismatch": {ClientCert: keyFile, ClientKey: ca},
	} {
		if _, err := kea.NewClient(options); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Kea reports the subnet of a reservation as a number, the interface sends it back in
// other forms.
func TestHostSubnetID(t *testing.T) {
	for _, v := range []any{int64(7), json.Number("7"), float64(7), "7"} {
		if got := (kea.Host{"subnet-id": v}).SubnetID(); got != 7 {
			t.Errorf("%T: %d", v, got)
		}
	}
	if got := (kea.Host{}).SubnetID(); got != 0 {
		t.Errorf("missing: %d", got)
	}
}
