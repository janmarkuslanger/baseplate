package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
)

// Caller is who sends the requests, as the transport authenticated them.
type Caller struct {
	// UserID is the admin user the requests act for; saves are recorded
	// with it. 0 over stdio.
	UserID int64
	// ReadOnly offers only the tools marked ReadOnly.
	ReadOnly bool
}

type callerKey struct{}

func withCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// callerOf returns the caller of a request; the zero Caller over stdio.
func callerOf(ctx context.Context) Caller {
	c, _ := ctx.Value(callerKey{}).(Caller)
	return c
}

// Path is where `serve` offers the HTTP transport.
const Path = "/mcp"

// maxHTTPBody limits a request body: an entry with its rich text and
// blocks, with room to spare.
const maxHTTPBody = 8 << 20

// Authenticator returns the caller of an HTTP request. ok is false for a
// request without valid credentials; err means they could not be checked.
type Authenticator func(r *http.Request) (c Caller, ok bool, err error)

// HTTPHandler serves s over the Streamable HTTP transport of MCP on one
// endpoint: the client POSTs a JSON-RPC message (or a batch) and receives
// the answer as JSON. Every request must authenticate; there are no
// sessions, and the server sends no messages of its own, so it offers no
// event stream (GET answers 405).
func (s *Server) HTTPHandler(auth Authenticator) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// MCP requires checking Origin against DNS rebinding. Agents send
		// none; a browser may call only from the server's own origin.
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				http.Error(w, "origin not allowed", http.StatusForbidden)
				return
			}
		}
		c, ok, err := auth(r)
		if err != nil {
			s.log().Error("mcp: authenticate", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if !ok {
			challenge := `Bearer realm="baseplate"`
			if r.Header.Get("Authorization") != "" {
				challenge += `, error="invalid_token"`
			}
			w.Header().Set("WWW-Authenticate", challenge)
			http.Error(w, "unauthorized: send an API key from the admin as Authorization: Bearer <key>", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed: POST JSON-RPC messages", http.StatusMethodNotAllowed)
			return
		}
		if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !slices.Contains(protocolVersions, v) {
			http.Error(w, "unsupported MCP-Protocol-Version "+v, http.StatusBadRequest)
			return
		}
		if ct := r.Header.Get("Content-Type"); ct != "" {
			if mt, _, err := mime.ParseMediaType(ct); err != nil || mt != "application/json" {
				http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
				return
			}
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHTTPBody))
		if err != nil {
			if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
				http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "read request: "+err.Error(), http.StatusBadRequest)
			return
		}
		body = bytes.TrimSpace(body)
		if len(body) == 0 {
			writeJSON(w, http.StatusBadRequest, errorResponse(null, codeParse, "parse error: empty body"))
			return
		}
		res := s.handleLine(withCaller(r.Context(), c), body)
		if res == nil {
			w.WriteHeader(http.StatusAccepted) // notifications and responses only
			return
		}
		status := http.StatusOK
		// A message that could not be read has no id to answer to.
		if one, ok := res.(*response); ok && one.Error != nil && bytes.Equal(one.ID, null) {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, res)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		http.Error(w, "encode response: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(b.Bytes())
}
