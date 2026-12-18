// Package mcp serves the content of a site to AI agents over the Model
// Context Protocol (https://modelcontextprotocol.io). It implements the
// stdio transport (one JSON-RPC 2.0 message per line on stdin and stdout)
// and the tools part of the protocol; the `mcp` command of the app runs it.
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
	// Instructions tell the agent how to use the tools.
	Instructions string
	Tools        []Tool
	Logger       *slog.Logger
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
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
			if res := s.handle(ctx, msg); res != nil {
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

// handle answers one message; nil means no response (notifications and
// responses from the client).
func (s *Server) handle(ctx context.Context, msg []byte) *response {
	if msg[0] == '[' {
		return errorResponse(null, codeInvalidRequest, "batches are not supported")
	}
	var req request
	if err := json.Unmarshal(msg, &req); err != nil {
		return errorResponse(null, codeParse, "parse error: "+err.Error())
	}
	isNotification := req.ID == nil
	if req.Method == "" {
		if isNotification {
			return errorResponse(null, codeInvalidRequest, "invalid request: no method")
		}
		return nil // a response to a request of ours; we send none
	}
	if req.JSONRPC != "2.0" {
		if isNotification {
			return nil
		}
		return errorResponse(req.ID, codeInvalidRequest, `invalid request: jsonrpc must be "2.0"`)
	}
	if isNotification {
		return nil // notifications/initialized, notifications/cancelled, …
	}
	result, rerr := s.dispatch(ctx, req)
	if rerr != nil {
		return &response{JSONRPC: "2.0", ID: req.ID, Error: rerr}
	}
	return &response{JSONRPC: "2.0", ID: req.ID, Result: result}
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
		version := protocolVersions[0]
		if slices.Contains(protocolVersions, p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
			"instructions":    s.Instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.toolList()}, nil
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

func (s *Server) toolList() []map[string]any {
	out := make([]map[string]any, len(s.Tools))
	for i, t := range s.Tools {
		out[i] = map[string]any{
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
		}
	}
	return out
}

// call runs a tool and wraps its result or error as a tool result.
func (s *Server) call(ctx context.Context, t Tool, args json.RawMessage) map[string]any {
	if len(args) == 0 || bytes.Equal(args, null) {
		args = json.RawMessage("{}")
	}
	v, err := t.Call(ctx, args)
	if err != nil {
		if s.Logger != nil {
			s.Logger.Info("mcp tool failed", "tool", t.Name, "err", err)
		}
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

func textResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isError,
	}
}
