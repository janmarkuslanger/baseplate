package tests

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The admin refuses to unpublish a page with published children and to
// publish a parent cycle, and shows the reason in the editor.
func TestAdminURLRules(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	id := func(res *http.Response) string {
		t.Helper()
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("save: %d", res.StatusCode)
		}
		return strings.Split(strings.TrimPrefix(res.Header.Get("Location"), "/admin/c/page/"), "?")[0]
	}
	res, _ := c.save("page", "published", map[string]any{"title": "Über uns", "slug": "ueber"})
	parent := id(res)
	res, _ = c.save("page", "published", map[string]any{"title": "Das Team", "slug": "team", "parent": parent})
	child := id(res)

	unpublish := func(page string) (*http.Response, string) {
		return c.do("POST", "/admin/c/page/"+page+"/unpublish", url.Values{"csrf": {c.csrf}})
	}
	res, body := unpublish(parent)
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "1 veröffentlichte Unterseite(n)") || !strings.Contains(body, "Das Team") {
		t.Fatalf("unpublish parent: %d", res.StatusCode)
	}
	if !strings.Contains(body, `id="unpublish"`) {
		t.Error("the refused page must still show as published")
	}

	raw := `{"title":"Über uns","slug":"ueber","parent":` + child + `}`
	res, body = c.do("POST", "/admin/c/page/save", url.Values{"csrf": {c.csrf}, "id": {parent}, "publish": {"1"}, "data": {raw}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "zyklische Eltern-Beziehung") {
		t.Errorf("publish a cycle: %d", res.StatusCode)
	}

	for _, p := range []string{child, parent} {
		if res, _ := unpublish(p); res.StatusCode != http.StatusSeeOther {
			t.Errorf("unpublish %s: %d", p, res.StatusCode)
		}
	}
}
