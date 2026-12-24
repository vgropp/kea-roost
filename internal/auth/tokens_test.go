package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTokens(t *testing.T) {
	dir := t.TempDir()
	tokens, err := LoadTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := tokens.Add("homeassistant", ScopeRead, "admin", time.Now())
	if err != nil || !strings.HasPrefix(secret, TokenPrefix) {
		t.Fatalf("add: %q %v", secret, err)
	}
	if _, err := tokens.Add("HomeAssistant", ScopeRead, "admin", time.Now()); !errors.Is(err, ErrTokenExists) {
		t.Errorf("same name: %v", err)
	}
	for _, bad := range []struct {
		name  string
		scope Scope
	}{{"", ScopeRead}, {"a b", ScopeRead}, {"new\nline", ScopeRead}, {"other", "admin"}, {"other", ""}} {
		if _, err := tokens.Add(bad.name, bad.scope, "admin", time.Now()); err == nil {
			t.Errorf("%q with scope %q was accepted", bad.name, bad.scope)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, tokensFile))
	if err != nil || strings.Contains(string(data), secret) {
		t.Fatalf("the file holds the secret or is missing: %v", err)
	}
	if info, _ := os.Stat(filepath.Join(dir, tokensFile)); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode())
	}

	// a restart keeps them
	if tokens, err = LoadTokens(dir); err != nil {
		t.Fatal(err)
	}
	if got, ok := tokens.Verify(secret); !ok || got.Name != "homeassistant" || got.Scope != ScopeRead {
		t.Errorf("verify: %+v %v", got, ok)
	}
	for _, wrong := range []string{"", TokenPrefix, secret + "x", strings.TrimPrefix(secret, TokenPrefix)} {
		if _, ok := tokens.Verify(wrong); ok {
			t.Errorf("%q was accepted", wrong)
		}
	}
	if list := tokens.List(); len(list) != 1 || list[0].Hash != "" || list[0].CreatedBy != "admin" {
		t.Errorf("list: %+v", list)
	}
	if err := tokens.Delete("nobody"); !errors.Is(err, ErrUnknownToken) {
		t.Errorf("delete unknown: %v", err)
	}
	if err := tokens.Delete("HOMEASSISTANT"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tokens.Verify(secret); ok {
		t.Error("a deleted token still works")
	}
}

func TestBrokenTokenFile(t *testing.T) {
	for _, text := range []string{
		`{`,
		`[{"name":"a","scope":"admin","hash":"x"}]`,
		`[{"name":"a","scope":"read"}]`,
		`[{"name":"a","scope":"read","hash":"x"},{"name":"A","scope":"read","hash":"y"}]`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, tokensFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTokens(dir); err == nil {
			t.Errorf("%s was accepted", text)
		}
	}
}
