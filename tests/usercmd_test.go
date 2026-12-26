package tests

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate"
)

// userCLI runs `user args...` like a second process on the data of the
// server whose dist directory is dist.
func userCLI(dist, stdin string, args ...string) (string, error) {
	app := baseplate.New(baseplate.Config{DataDir: filepath.Join(filepath.Dir(dist), "data"), DistDir: dist, Theme: testTheme,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	var out bytes.Buffer
	err := app.Run(context.Background(), append([]string{"user"}, args...), strings.NewReader(stdin), &out)
	return out.String(), err
}

func (c *client) wantLoggedOut(when string) {
	c.t.Helper()
	res, _ := c.do("GET", "/admin/", nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/admin/login") {
		c.t.Errorf("session after %s: %d %s", when, res.StatusCode, res.Header.Get("Location"))
	}
}

func (c *client) wantKey(key string, status int, when string) {
	c.t.Helper()
	if got, _ := c.mcpHTTP(key, map[string]any{"id": 1, "method": "ping"}); got != status {
		c.t.Errorf("API key after %s: %d, want %d", when, got, status)
	}
}

func TestUserPasswdAndRemove(t *testing.T) {
	dist, c := newTestApp(t)
	c.login()
	key := c.createKey("Claude", "write")

	out, err := userCLI(dist, "ganz-neu-4567\n", "passwd", "Admin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "API keys") {
		t.Errorf("passwd does not mention the API keys: %q", out)
	}
	c.wantLoggedOut("passwd")
	c.wantKey(key, http.StatusOK, "passwd")
	if res := postLogin(t, c.http, c.srv.URL, credentials("admin@example.com", "sehr-geheim-123")); res.StatusCode == http.StatusSeeOther {
		t.Error("old password still works")
	}
	if res := postLogin(t, c.http, c.srv.URL, credentials("admin@example.com", "ganz-neu-4567")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("login with the new password: %d", res.StatusCode)
	}
	if res, _ := c.do("GET", "/admin/", nil); res.StatusCode != http.StatusOK {
		t.Fatalf("new session: %d", res.StatusCode)
	}

	if _, err := userCLI(dist, "", "remove", "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	c.wantLoggedOut("remove")
	c.wantKey(key, http.StatusUnauthorized, "remove")
	if res := postLogin(t, c.http, c.srv.URL, credentials("admin@example.com", "ganz-neu-4567")); res.StatusCode == http.StatusSeeOther {
		t.Error("removed user can log in")
	}
}

func TestUserCommandErrors(t *testing.T) {
	dist, c := newTestApp(t)
	c.login()
	for name, tc := range map[string]struct {
		stdin string
		args  []string
		want  string
	}{
		"no command":       {"", nil, "usage"},
		"unknown command":  {"", []string{"rename", "admin@example.com"}, "usage"},
		"passwd no e-mail": {"", []string{"passwd"}, "usage"},
		"passwd unknown":   {"ganz-neu-4567\n", []string{"passwd", "x@example.com"}, "x@example.com"},
		"passwd too short": {"kurz\n", []string{"passwd", "admin@example.com"}, "at least 10"},
		"add too short":    {"kurz\n", []string{"add", "x@example.com"}, "at least 10"},
		"remove no e-mail": {"", []string{"remove"}, "usage"},
		"remove two":       {"", []string{"remove", "admin@example.com", "x@example.com"}, "usage"},
		"remove unknown":   {"", []string{"remove", "x@example.com"}, "x@example.com"},
	} {
		if _, err := userCLI(dist, tc.stdin, tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tc.want, err)
		}
	}
	// None of them touched the user.
	if res, _ := c.do("GET", "/admin/", nil); res.StatusCode != http.StatusOK {
		t.Errorf("session after failed commands: %d", res.StatusCode)
	}
}
