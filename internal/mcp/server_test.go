package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func testServer() *Server {
	return &Server{
		Name: "test", Version: "v1", Instructions: func(context.Context) (string, error) { return "read the docs", nil },
		Tools: []Tool{
			{Name: "echo", ReadOnly: true, InputSchema: object(nil, map[string]any{"a": prop("string", "")}), Call: func(_ context.Context, args json.RawMessage) (any, error) {
				var v map[string]any
				return v, json.Unmarshal(args, &v)
			}},
			{Name: "html", Call: func(context.Context, json.RawMessage) (any, error) { return "<p>a & b</p>", nil }},
			{Name: "fail", Call: func(context.Context, json.RawMessage) (any, error) { return nil, errors.New("title: required") }},
		},
	}
}

// serve sends the lines to a test server and returns the response lines.
func serve(t *testing.T, lines ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := testServer().Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	var res []map[string]any
	for l := range strings.Lines(out.String()) {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("response %q: %v", l, err)
		}
		res = append(res, m)
	}
	return res
}

func TestInitializeNegotiatesVersion(t *testing.T) {
	res := serve(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
	)
	if len(res) != 2 {
		t.Fatalf("responses: %v", res)
	}
	r := res[0]["result"].(map[string]any)
	if r["protocolVersion"] != "2025-06-18" || r["instructions"] != "read the docs" {
		t.Errorf("initialize: %v", r)
	}
	if info := r["serverInfo"].(map[string]any); info["name"] != "test" || info["version"] != "v1" {
		t.Errorf("serverInfo: %v", info)
	}
	if _, ok := r["capabilities"].(map[string]any)["tools"]; !ok {
		t.Errorf("capabilities: %v", r["capabilities"])
	}
	// An unknown version gets the newest one.
	if v := res[1]["result"].(map[string]any)["protocolVersion"]; v != protocolVersions[0] {
		t.Errorf("unknown version answered with %v", v)
	}
}

func TestNotificationsAndResponsesGetNoAnswer(t *testing.T) {
	res := serve(t,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`,
		`{"jsonrpc":"2.0","id":7,"result":{}}`,
		``,
		`{"jsonrpc":"2.0","id":"a","method":"ping"}`,
	)
	if len(res) != 1 || res[0]["id"] != "a" {
		t.Fatalf("only the ping is answered: %v", res)
	}
	if r, ok := res[0]["result"].(map[string]any); !ok || len(r) != 0 {
		t.Errorf("ping result: %v", res[0])
	}
}

func TestProtocolErrors(t *testing.T) {
	res := serve(t,
		`{not json`,
		`[]`,
		`{"jsonrpc":"1.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"missing"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":"x"}`,
		`5`,
		`{"jsonrpc":"2.0","id":6,"method":5}`,
		`{"jsonrpc":"2.0","id":7}`,
		`{"jsonrpc":"2.0","id":{"x":1},"method":"ping"}`,
		`{"id":8,"method":"ping"}`,
	)
	want := []struct {
		id   any
		code float64
	}{
		{nil, codeParse}, {nil, codeInvalidRequest}, {2.0, codeInvalidRequest}, {3.0, codeMethodNotFound}, {4.0, codeInvalidParams}, {5.0, codeInvalidParams},
		// Valid JSON that is no request is an invalid request, not a parse error.
		{nil, codeInvalidRequest}, {6.0, codeInvalidRequest}, {7.0, codeInvalidRequest}, {nil, codeInvalidRequest}, {8.0, codeInvalidRequest},
	}
	if len(res) != len(want) {
		t.Fatalf("responses: %v", res)
	}
	for i, w := range want {
		e, _ := res[i]["error"].(map[string]any)
		if res[i]["id"] != w.id || e["code"] != w.code {
			t.Errorf("response %d = %v, want id %v code %v", i, res[i], w.id, w.code)
		}
	}
}

func TestBatches(t *testing.T) {
	res := serve(t,
		`[{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":9,"result":{}}]`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
	)
	// A batch of notifications and responses gets no answer at all.
	if len(res) != 1 || res[0]["id"] != 3.0 {
		t.Fatalf("responses: %v", res)
	}
	var out bytes.Buffer
	if err := testServer().Serve(context.Background(), strings.NewReader(
		`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":2,"method":"nope"},5]`), &out); err != nil {
		t.Fatal(err)
	}
	var batch []map[string]any
	if err := json.Unmarshal(out.Bytes(), &batch); err != nil {
		t.Fatalf("batch answer %q: %v", out.String(), err)
	}
	if len(batch) != 3 || batch[0]["id"] != 1.0 || batch[0]["result"] == nil ||
		batch[1]["error"].(map[string]any)["code"] != float64(codeMethodNotFound) ||
		batch[2]["error"].(map[string]any)["code"] != float64(codeInvalidRequest) {
		t.Errorf("batch answer: %v", batch)
	}
}

func TestToolsListAndCall(t *testing.T) {
	res := serve(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"a":"<b>"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"html"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"fail","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"echo","arguments":{"A":"x"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo","arguments":[1]}}`,
	)
	tools := res[0]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("tools: %v", tools)
	}
	echo := tools[0].(map[string]any)
	if echo["name"] != "echo" || echo["inputSchema"].(map[string]any)["type"] != "object" ||
		echo["annotations"].(map[string]any)["readOnlyHint"] != true {
		t.Errorf("tool entry: %v", echo)
	}
	text := func(i int) (string, bool) {
		r := res[i]["result"].(map[string]any)
		return r["content"].([]any)[0].(map[string]any)["text"].(string), r["isError"].(bool)
	}
	cases := []struct {
		i       int
		text    string
		isError bool
	}{
		{1, `{"a":"<b>"}`, false}, // JSON without HTML escaping
		{2, `{}`, false},          // missing arguments are an empty object
		{3, `<p>a & b</p>`, false},
		{4, `title: required`, true},
		{5, `invalid arguments: unknown field "A"`, true}, // names match exactly
		{6, `invalid arguments: must be an object`, true},
	}
	for _, c := range cases {
		if got, isErr := text(c.i); got != c.text || isErr != c.isError {
			t.Errorf("call %d = %q (error %v), want %q (error %v)", c.i, got, isErr, c.text, c.isError)
		}
	}
}

func TestDecodeRejectsUnknownArguments(t *testing.T) {
	var a struct {
		Type string `json:"type"`
	}
	if err := decode(json.RawMessage(`{"typ":"page"}`), &a); err == nil || !strings.Contains(err.Error(), `"typ"`) {
		t.Errorf("decode = %v", err)
	}
}
