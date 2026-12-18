package tests

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/plugin"
	"github.com/janmarkuslanger/baseplate/storage"
)

// saveUsers records the user of every save.
type saveUsers struct{ ids *[]int64 }

func (saveUsers) Name() string { return "save-users" }
func (p saveUsers) Register(r *plugin.Registry) error {
	entries.AfterSave.On(r, func(_ context.Context, e *entries.Event) error {
		*p.ids = append(*p.ids, e.UserID)
		return nil
	})
	return nil
}

var apiKeyRe = regexp.MustCompile(`bpk_[0-9A-Za-z]+`)

// createKey creates an API key in the admin and returns it.
func (c *client) createKey(name, scope string) string {
	c.t.Helper()
	res, body := c.do("POST", "/admin/keys", url.Values{"csrf": {c.csrf}, "name": {name}, "scope": {scope}})
	key := apiKeyRe.FindString(body)
	if res.StatusCode != http.StatusOK || key == "" {
		c.t.Fatalf("create key: %d\n%s", res.StatusCode, body)
	}
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		c.t.Errorf("page with the new key: Cache-Control %q", cc)
	}
	return key
}

// mcpHTTP sends one JSON-RPC request to /mcp with the key and returns the
// status and the decoded answer (nil without a JSON body).
func (c *client) mcpHTTP(key string, req map[string]any) (int, map[string]any) {
	c.t.Helper()
	req["jsonrpc"] = "2.0"
	b, _ := json.Marshal(req)
	r, _ := http.NewRequest("POST", c.srv.URL+"/mcp", strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := http.DefaultClient.Do(r) // no admin cookies
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		m = nil
	}
	return res.StatusCode, m
}

// toolHTTP calls a tool over HTTP and returns its result.
func (c *client) toolHTTP(key, tool string, args map[string]any) mcpResult {
	c.t.Helper()
	status, m := c.mcpHTTP(key, map[string]any{"id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	if status != http.StatusOK || m["result"] == nil {
		c.t.Fatalf("%s: %d %v", tool, status, m)
	}
	r := m["result"].(map[string]any)
	return mcpResult{r["content"].([]any)[0].(map[string]any)["text"].(string), r["isError"] == true}
}

func TestMCPOverHTTPWithAPIKeys(t *testing.T) {
	var users []int64
	app, _, c := startApp(t, io.Discard, saveUsers{ids: &users})
	ctx := context.Background()
	page, err := app.Registry.Entries.Save(ctx, entries.Save{Type: fields.PageType, Publish: true, Data: map[string]any{"title": "About", "slug": "about"}})
	if err != nil {
		t.Fatal(err)
	}
	users = nil

	// Without a key there is nothing to see.
	if status, _ := c.mcpHTTP("", map[string]any{"id": 1, "method": "initialize", "params": map[string]any{}}); status != http.StatusUnauthorized {
		t.Fatalf("without key: %d", status)
	}

	c.login()
	_, html := c.do("GET", "/admin/keys", nil)
	if !strings.Contains(html, c.srv.URL+"/mcp") || !strings.Contains(html, `href="/admin/keys"`) {
		t.Fatalf("keys page lacks the endpoint or the nav item:\n%s", html)
	}
	writer := c.createKey("Claude", "write")
	reader := c.createKey("Report bot", "read")

	status, m := c.mcpHTTP(writer, map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-11-25"}})
	if status != http.StatusOK || m["result"].(map[string]any)["protocolVersion"] != "2025-11-25" {
		t.Fatalf("initialize: %d %v", status, m)
	}

	// A write key saves drafts in the name of the admin who created it.
	res := c.toolHTTP(writer, "entries_save", map[string]any{"type": "page", "id": page.Entry.ID, "data": map[string]any{"title": "About us"}}).json(t)
	if res["data"].(map[string]any)["title"] != "About us" {
		t.Fatalf("save: %v", res)
	}
	admin, err := app.Registry.Store.GetUserByEmail(ctx, "admin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0] != admin.ID {
		t.Errorf("save recorded for users %v, want [%d]", users, admin.ID)
	}
	published, err := app.Registry.Store.GetEntry(ctx, "page", page.Entry.ID, "", storage.Published)
	if err != nil || published.Data["title"] != "About" {
		t.Errorf("published version changed: %v %v", published, err)
	}

	// A read key reads but does not see or run entries_save.
	if got := c.toolHTTP(reader, "entries_get", map[string]any{"type": "page", "id": page.Entry.ID}).json(t); got["data"].(map[string]any)["title"] != "About us" {
		t.Errorf("read: %v", got)
	}
	_, list := c.mcpHTTP(reader, map[string]any{"id": 2, "method": "tools/list"})
	var names []string
	for _, tool := range list["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	if got := strings.Join(names, ","); got != "schema_describe,entries_list,entries_get,entries_preview" {
		t.Errorf("read key tools: %s", got)
	}
	if r := c.toolHTTP(reader, "entries_save", map[string]any{"type": "page", "id": page.Entry.ID, "data": map[string]any{"title": "x"}}); !r.isError {
		t.Errorf("read key saved: %s", r.text)
	}

	// The admin lists keys by name and hint, never the key itself.
	_, html = c.do("GET", "/admin/keys", nil)
	if !strings.Contains(html, "Claude") || !strings.Contains(html, writer[:8]+"…") || strings.Contains(html, writer) || strings.Contains(html, reader) {
		t.Errorf("keys page:\n%s", html)
	}

	// Revoking takes effect at once.
	keys, err := app.Registry.Store.ListAPIKeys(ctx)
	if err != nil || len(keys) != 2 {
		t.Fatalf("keys: %v %v", keys, err)
	}
	var writerID int64
	for _, k := range keys {
		if k.Name == "Claude" {
			writerID = k.ID
		}
	}
	resp, _ := c.do("POST", "/admin/keys/"+strconv.FormatInt(writerID, 10)+"/revoke", url.Values{"csrf": {c.csrf}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/keys?flash=revoked" {
		t.Fatalf("revoke: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if status, _ := c.mcpHTTP(writer, map[string]any{"id": 3, "method": "ping"}); status != http.StatusUnauthorized {
		t.Errorf("revoked key: %d", status)
	}
	if status, _ := c.mcpHTTP(reader, map[string]any{"id": 4, "method": "ping"}); status != http.StatusOK {
		t.Errorf("other key after revoke: %d", status)
	}
}

func TestAPIKeyForm(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	for name, form := range map[string]url.Values{
		"no name":       {"name": {"  "}, "scope": {"write"}},
		"long name":     {"name": {strings.Repeat("x", 101)}, "scope": {"write"}},
		"unknown scope": {"name": {"Bot"}, "scope": {"publish"}},
	} {
		form.Set("csrf", c.csrf)
		res, body := c.do("POST", "/admin/keys", form)
		if res.StatusCode != http.StatusUnprocessableEntity || apiKeyRe.MatchString(body) || !strings.Contains(body, "alert--error") {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	// Without the CSRF token no key is created.
	if res, _ := c.do("POST", "/admin/keys", url.Values{"name": {"Bot"}, "scope": {"write"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("without csrf: %d", res.StatusCode)
	}
	if res, _ := c.do("POST", "/admin/keys/999/revoke", url.Values{"csrf": {c.csrf}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("revoke unknown key: %d", res.StatusCode)
	}
}
