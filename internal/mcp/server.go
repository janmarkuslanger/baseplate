// Package mcp serves the content of a site to AI agents over the Model
// Context Protocol (https://modelcontextprotocol.io). It implements the
// tools part of the protocol and two transports: stdio (one JSON-RPC 2.0
// message per line on stdin and stdout), which the `mcp` command of the app
// runs, and Streamable HTTP with API keys, which `serve` offers at /mcp.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
)

// protocolVersions are the MCP revisions the server speaks, newest first.
// The subset it implements (tools with text results) is the same in all.
var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// Tool is one tool the server offers.
type Tool struct {
	Name        string
	Title       string
	Description string
	// InputSchema is the JSON Schema of the arguments (type "object").
	InputSchema map[string]any
	// ReadOnly marks tools that change nothing.
	ReadOnly bool
	// Call runs the tool. A string result is sent as is, anything else as
	// JSON. An error is reported to the agent as a failed tool call, so it
	// can correct the arguments.
	Call func(ctx context.Context, args json.RawMessage) (any, error)
}

// Server answers MCP requests with a fixed set of tools.
type Server struct {
	Name, Version string
	// Instructions tell the agent how to use the tools. They are read on
	// every initialize, so they can name the site as it is configured now.
	Instructions func(ctx context.Context) (string, error)
	Tools        []Tool
	Logger       *slog.Logger
}

type request struct {
	Method string
	Params json.RawMessage
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

var null = json.RawMessage("null")

// Serve reads requests from in and writes responses to out until in ends.
// Requests are handled one at a time, in order.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	r := bufio.NewReader(in)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for {
		line, err := r.ReadBytes('\n')
		if msg := bytes.TrimSpace(line); len(msg) > 0 {
			if res := s.handleLine(ctx, msg); res != nil {
				if werr := enc.Encode(res); werr != nil {
					return werr
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// handleLine answers one line: a message or a batch of them (MCP
// 2025-03-26 requires batches). nil means no response.
func (s *Server) handleLine(ctx context.Context, line []byte) any {
	if !json.Valid(line) {
		return errorResponse(null, codeParse, "parse error: invalid JSON")
	}
	if line[0] != '[' {
		if res := s.handle(ctx, line); res != nil {
			return res
		}
		return nil
	}
	var batch []json.RawMessage
	if err := json.Unmarshal(line, &batch); err != nil || len(batch) == 0 {
		return errorResponse(null, codeInvalidRequest, "invalid request: empty batch")
	}
	var out []*response
	for _, msg := range batch {
		if res := s.handle(ctx, msg); res != nil {
			out = append(out, res)
		}
	}
	if len(out) == 0 {
		return nil // only notifications and responses
	}
	return out
}

// handle answers one message (valid JSON); nil means no response
// (notifications and responses from the client).
func (s *Server) handle(ctx context.Context, msg []byte) *response {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(msg, &m); err != nil {
		return errorResponse(null, codeInvalidRequest, "invalid request: not an object")
	}
	id, hasID := m["id"]
	if hasID && !validID(id) {
		return errorResponse(null, codeInvalidRequest, "invalid request: id must be a string or a number")
	}
	if !hasID {
		id = null
	}
	rawMethod, hasMethod := m["method"]
	if !hasMethod {
		_, isResult := m["result"]
		_, isError := m["error"]
		if hasID && (isResult || isError) {
			return nil // a response to a request of ours; we send none
		}
		return errorResponse(id, codeInvalidRequest, "invalid request: no method")
	}
	var method, version string
	if json.Unmarshal(rawMethod, &method) != nil || method == "" {
		return errorResponse(id, codeInvalidRequest, "invalid request: method must be a non-empty string")
	}
	if !hasID {
		return nil // notifications/initialized, notifications/cancelled, …
	}
	if json.Unmarshal(m["jsonrpc"], &version) != nil || version != "2.0" {
		return errorResponse(id, codeInvalidRequest, `invalid request: jsonrpc must be "2.0"`)
	}
	result, rerr := s.dispatch(ctx, request{Method: method, Params: m["params"]})
	if rerr != nil {
		return &response{JSONRPC: "2.0", ID: id, Error: rerr}
	}
	return &response{JSONRPC: "2.0", ID: id, Result: result}
}

// validID reports whether a request id is a string or a number, as MCP
// requires.
func validID(id json.RawMessage) bool {
	var v any
	if json.Unmarshal(id, &v) != nil {
		return false
	}
	switch v.(type) {
	case string, float64:
		return true
	}
	return false
}

func errorResponse(id json.RawMessage, code int, msg string) *response {
	return &response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func (s *Server) dispatch(ctx context.Context, req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := unmarshalParams(req.Params, &p); err != nil {
			return nil, err
		}
		instr, err := s.Instructions(ctx)
		if err != nil {
			s.log().Error("mcp: instructions", "err", err)
			return nil, &rpcError{Code: codeInternal, Message: "internal error: " + err.Error()}
		}
		version := protocolVersions[0]
		if slices.Contains(protocolVersions, p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
			"instructions":    instr,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.toolList(ctx)}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := unmarshalParams(req.Params, &p); err != nil {
			return nil, err
		}
		i := slices.IndexFunc(s.Tools, func(t Tool) bool { return t.Name == p.Name })
		if i < 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("unknown tool %q", p.Name)}
		}
		if !s.Tools[i].ReadOnly && callerOf(ctx).ReadOnly {
			return textResult(fmt.Sprintf("not allowed: this connection may only read, %s changes content; "+
				"it needs an API key with write access from the admin", p.Name), true), nil
		}
		return s.call(ctx, s.Tools[i], p.Arguments), nil
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: fmt.Sprintf("method %q not found", req.Method)}
}

func unmarshalParams(raw json.RawMessage, v any) *rpcError {
	if len(raw) == 0 || bytes.Equal(raw, null) {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return &rpcError{Code: codeInvalidParams, Message: "invalid params: " + err.Error()}
	}
	return nil
}

// toolList lists the tools the caller may use.
func (s *Server) toolList(ctx context.Context) []map[string]any {
	readOnly := callerOf(ctx).ReadOnly
	out := []map[string]any{}
	for _, t := range s.Tools {
		if readOnly && !t.ReadOnly {
			continue
		}
		out = append(out, map[string]any{
			"name":        t.Name,
			"title":       t.Title,
			"description": t.Description,
			"inputSchema": t.InputSchema,
			// destructiveHint is left at its default (true) for tools that
			// write: a save overwrites draft fields.
			"annotations": map[string]any{
				"title":         t.Title,
				"readOnlyHint":  t.ReadOnly,
				"openWorldHint": false,
			},
		})
	}
	return out
}

// call runs a tool and wraps its result or error as a tool result.
func (s *Server) call(ctx context.Context, t Tool, args json.RawMessage) map[string]any {
	if len(args) == 0 || bytes.Equal(args, null) {
		args = json.RawMessage("{}")
	}
	v, err := checkArgs(t.InputSchema, args)
	if err == nil {
		v, err = t.Call(ctx, args)
	}
	if err != nil {
		s.log().Info("mcp tool failed", "tool", t.Name, "err", err)
		return textResult(err.Error(), true)
	}
	if str, ok := v.(string); ok {
		return textResult(str, false)
	}
	// Without HTML escaping: rich text stays readable ("<p>", not "\u003cp\u003e").
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return textResult("encode result: "+err.Error(), true)
	}
	return textResult(string(bytes.TrimSpace(b.Bytes())), false)
}

// checkArgs rejects arguments that are not an object and, if the schema
// allows no other properties, names it does not list. Unlike decoding into
// a struct, it matches names exactly ("ID" is not "id").
func checkArgs(schema map[string]any, args json.RawMessage) (any, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil || m == nil {
		return nil, errors.New("invalid arguments: must be an object")
	}
	if schema["additionalProperties"] != false {
		return nil, nil
	}
	props, _ := schema["properties"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(m)) {
		if _, ok := props[name]; !ok {
			return nil, fmt.Errorf("invalid arguments: unknown field %q", name)
		}
	}
	return nil, nil
}

func (s *Server) log() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func textResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isError,
	}
}
