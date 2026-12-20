package auth

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const storePassword = "a long passphrase"

func storeWithUsers(t *testing.T) (*Users, string) {
	t.Helper()
	dir := t.TempDir()
	u, err := LoadUsers(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, role := range map[string]Role{"admin": RoleAdmin, "viewer": RoleViewer} {
		if err := u.Add(name, role, storePassword, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	return u, dir
}

// changes is every way to change the accounts, each one valid on storeWithUsers.
var changes = map[string]func(u *Users) error{
	"add":    func(u *Users) error { return u.Add("new", RoleViewer, storePassword, time.Now()) },
	"update": func(u *Users) error { return u.Update("viewer", RoleAdmin, storePassword+"!", true) },
	"totp":   func(u *Users) error { return u.SetTOTP("viewer", "JBSWY3DPEHPK3PXP") },
	"delete": func(u *Users) error { return u.Delete("viewer") },
	"link":   func(u *Users) error { return u.LinkOIDC("viewer", "subject") },
	"unlink": func(u *Users) error { return u.UnlinkOIDC("viewer") },
	"sso":    func(u *Users) error { return u.AddOIDC("new", RoleViewer, "subject", time.Now()) },
}

// A change that cannot be saved must not apply in memory either, or it would be gone
// after a restart.
func TestAccountsStayWhenSavingFails(t *testing.T) {
	block := map[string]func(dir string) error{
		"temporary file": func(dir string) error { return os.Mkdir(filepath.Join(dir, usersFile+".tmp"), 0o700) },
		"replacing": func(dir string) error {
			file := filepath.Join(dir, usersFile)
			return errors.Join(os.Remove(file), os.MkdirAll(filepath.Join(file, "full"), 0o700))
		},
	}
	for reason, blocked := range block {
		u, dir := storeWithUsers(t)
		if err := blocked(dir); err != nil {
			t.Fatal(err)
		}
		before := u.List()
		for name, change := range changes {
			if err := change(u); err == nil {
				t.Errorf("%s, %s: no error", reason, name)
			}
			if after := u.List(); !reflect.DeepEqual(after, before) {
				t.Errorf("%s, %s: changed to %+v", reason, name, after)
			}
		}
	}
}

func TestChangesAreRefused(t *testing.T) {
	u, dir := storeWithUsers(t)
	if err := u.LinkOIDC("viewer", "taken"); err != nil {
		t.Fatal(err)
	}
	if err := u.AddOIDC("sso", RoleViewer, "only", time.Now()); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(filepath.Join(dir, usersFile))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for name, c := range map[string]struct {
		got  error
		want error // nil: any error will do
	}{
		"unknown user":          {u.Update("nobody", RoleAdmin, "", false), ErrUnknownUser},
		"totp of nobody":        {u.SetTOTP("nobody", "x"), ErrUnknownUser},
		"link of nobody":        {u.LinkOIDC("nobody", "x"), ErrUnknownUser},
		"unlink of nobody":      {u.UnlinkOIDC("nobody"), ErrUnknownUser},
		"unlink the only login": {u.UnlinkOIDC("sso"), ErrOnlyLogin},
		"second link":           {u.LinkOIDC("viewer", "other"), ErrLinked},
		"link twice":            {u.LinkOIDC("admin", "taken"), ErrLinked},
		"sso name taken":        {u.AddOIDC("Admin", RoleViewer, "x", now), ErrUserExists},
		"sso login taken":       {u.AddOIDC("new", RoleViewer, "taken", now), ErrLinked},
		"sso name":              {u.AddOIDC("a b", RoleViewer, "x", now), nil},
		"sso role":              {u.AddOIDC("new", "root", "x", now), nil},
		"sso without login":     {u.AddOIDC("new", RoleViewer, "", now), nil},
		"role":                  {u.Update("viewer", "root", "", false), nil},
		"short password":        {u.Update("viewer", "", "short", false), nil},
	} {
		if c.got == nil || c.want != nil && !errors.Is(c.got, c.want) {
			t.Errorf("%s: %v", name, c.got)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(dir, usersFile)); string(after) != string(saved) {
		t.Errorf("a refused change was saved: %s", after)
	}
}

func TestDamagedAccountsAreNotLoaded(t *testing.T) {
	for name, text := range map[string]string{
		"no JSON":  `{`,
		"no list":  `{}`,
		"name":     `[{"name":"a b","role":"admin","hash":"x"}]`,
		"role":     `[{"name":"a","role":"root","hash":"x"}]`,
		"no login": `[{"name":"a","role":"admin"}]`,
		"twice":    `[{"name":"a","role":"admin","hash":"x"},{"name":"A","role":"viewer","hash":"x"}]`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, usersFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadUsers(dir); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, usersFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadUsers(dir); err == nil {
		t.Error("a folder was loaded")
	}
}

// A damaged hash must refuse the login, never let it pass or crash.
func TestDamagedHashesNeverMatch(t *testing.T) {
	good, err := HashPassword(storePassword)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(good, "$")
	for i, bad := range map[int]string{1: "bcrypt", 2: "v=1", 3: "m=0,t=0,p=0", 4: "!", 5: ""} {
		damaged := append([]string{}, parts...)
		damaged[i] = bad
		if ok, err := checkPassword(strings.Join(damaged, "$"), storePassword); ok || err == nil {
			t.Errorf("part %d as %q: %v %v", i, bad, ok, err)
		}
	}
}

func TestExpiredSessionsAreDropped(t *testing.T) {
	now := time.Now()
	s := NewSessions(time.Hour, 24*time.Hour, func() time.Time { return now })
	old, err := s.Create("admin")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := s.Create("admin"); err != nil {
		t.Fatal(err)
	}
	if _, kept := s.byHash[tokenHash(old)]; kept || len(s.byHash) != 1 {
		t.Errorf("%d sessions, the expired one kept: %v", len(s.byHash), kept)
	}
}
