package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// keyAuth accepts the key "rw" (user 7, write) and "ro" (user 8, read
// only) and fails on "broken".
func keyAuth(r *http.Request) (Caller, bool, error) {
	switch r.Header.Get("Authorization") {
	case "Bearer rw":
		return Caller{UserID: 7}, true, nil
	case "Bearer ro":
		return Caller{UserID: 8, ReadOnly: true}, true, nil
	case "Bearer broken":
		return Caller{}, false, errors.New("store down")
	}
	return Caller{}, false, nil
}

// post sends body to h with the given key and headers.
func post(t *testing.T, h http.Handler, method, key, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://site.example/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return m
}

func TestHTTPRequiresAKey(t *testing.T) {
	h := testServer().HTTPHandler(keyAuth)
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
	w := post(t, h, "POST", "", init)
	if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != `Bearer realm="baseplate"` {
		t.Errorf("no key: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	w = post(t, h, "POST", "wrong", init)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Header().Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Errorf("wrong key: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	// A failed check is no reason to let the request in, nor to call it a
	// wrong key.
	if w = post(t, h, "POST", "broken", init); w.Code != http.StatusInternalServerError {
		t.Errorf("store error: %d", w.Code)
	}
	// Unauthenticated requests learn nothing, not even the allowed methods.
	if w = post(t, h, "GET", "", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("GET without key: %d", w.Code)
	}
}

func TestHTTPAnswersAsJSON(t *testing.T) {
	h := testServer().HTTPHandler(keyAuth)
	w := post(t, h, "POST", "rw", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("initialize: %d %s %s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	if r := decodeBody(t, w)["result"].(map[string]any); r["protocolVersion"] != "2025-11-25" {
		t.Errorf("initialize: %v", r)
	}
	w = post(t, h, "POST", "rw", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"html"}}`, "MCP-Protocol-Version", "2025-11-25")
	text := decodeBody(t, w)["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	if w.Code != http.StatusOK || text != "<p>a & b</p>" {
		t.Errorf("tools/call: %d %v", w.Code, text)
	}
	// Notifications get no answer.
	if w = post(t, h, "POST", "rw", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Errorf("notification: %d %q", w.Code, w.Body)
	}
	// Batches (MCP 2025-03-26) are answered as an array.
	w = post(t, h, "POST", "rw", `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"ping"}]`)
	var batch []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &batch); err != nil || len(batch) != 2 {
		t.Errorf("batch: %d %s", w.Code, w.Body)
	}
	// A request with an id is answered with 200, even with an error.
	if w = post(t, h, "POST", "rw", `{"jsonrpc":"2.0","id":3,"method":"nope"}`); w.Code != http.StatusOK || decodeBody(t, w)["error"] == nil {
		t.Errorf("unknown method: %d %s", w.Code, w.Body)
	}
}

func TestHTTPRejectsBadRequests(t *testing.T) {
	h := testServer().HTTPHandler(keyAuth)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for name, tc := range map[string]struct {
		method, body string
		headers      []string
		want         int
	}{
		"GET":              {"GET", "", nil, http.StatusMethodNotAllowed},
		"DELETE":           {"DELETE", "", nil, http.StatusMethodNotAllowed},
		"foreign origin":   {"POST", ping, []string{"Origin", "https://evil.example"}, http.StatusForbidden},
		"protocol version": {"POST", ping, []string{"MCP-Protocol-Version", "1999-01-01"}, http.StatusBadRequest},
		"content type":     {"POST", ping, []string{"Content-Type", "text/plain"}, http.StatusUnsupportedMediaType},
		"empty":            {"POST", "", nil, http.StatusBadRequest},
		"invalid JSON":     {"POST", "{", nil, http.StatusBadRequest},
		"not an object":    {"POST", "5", nil, http.StatusBadRequest},
		"too large":        {"POST", `{"x":"` + strings.Repeat("a", maxHTTPBody) + `"}`, nil, http.StatusRequestEntityTooLarge},
	} {
		if w := post(t, h, tc.method, "rw", tc.body, tc.headers...); w.Code != tc.want {
			t.Errorf("%s: %d, want %d (%s)", name, w.Code, tc.want, w.Body)
		}
	}
	if w := post(t, h, "GET", "rw", ""); w.Header().Get("Allow") != "POST" {
		t.Errorf("405 without Allow: %v", w.Header())
	}
	// The server's own origin may call, e.g. a page of the site.
	if w := post(t, h, "POST", "rw", ping, "Origin", "http://site.example"); w.Code != http.StatusOK {
		t.Errorf("own origin: %d", w.Code)
	}
}

func TestHTTPReadOnlyKeys(t *testing.T) {
	s := testServer()
	var callers []Caller
	s.Tools = append(s.Tools, Tool{Name: "whoami", ReadOnly: true, Call: func(ctx context.Context, _ json.RawMessage) (any, error) {
		callers = append(callers, callerOf(ctx))
		return "ok", nil
	}})
	h := s.HTTPHandler(keyAuth)
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	names := func(key string) []string {
		var out []string
		for _, tool := range decodeBody(t, post(t, h, "POST", key, list))["result"].(map[string]any)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return out
	}
	if got := strings.Join(names("ro"), ","); got != "echo,whoami" {
		t.Errorf("read-only key lists %s", got)
	}
	if got := strings.Join(names("rw"), ","); got != "echo,html,fail,whoami" {
		t.Errorf("write key lists %s", got)
	}
	w := post(t, h, "POST", "ro", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"html"}}`)
	r := decodeBody(t, w)["result"].(map[string]any)
	if r["isError"] != true || !strings.Contains(r["content"].([]any)[0].(map[string]any)["text"].(string), "only read") {
		t.Errorf("read-only key called a write tool: %v", r)
	}
	// Tools see who calls.
	post(t, h, "POST", "rw", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"whoami"}}`)
	post(t, h, "POST", "ro", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"whoami"}}`)
	if len(callers) != 2 || callers[0] != (Caller{UserID: 7}) || callers[1] != (Caller{UserID: 8, ReadOnly: true}) {
		t.Errorf("callers: %+v", callers)
	}
	// stdio has no caller: everything is allowed, saves have no user.
	var out strings.Builder
	if err := s.Serve(context.Background(), strings.NewReader(list), &out); err != nil || !strings.Contains(out.String(), `"html"`) {
		t.Errorf("stdio tools: %v %s", err, out.String())
	}
}
