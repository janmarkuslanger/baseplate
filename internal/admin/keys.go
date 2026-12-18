package admin

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/janmarkuslanger/baseplate/i18n"
	"github.com/janmarkuslanger/baseplate/internal/auth"
	"github.com/janmarkuslanger/baseplate/internal/mcp"
	"github.com/janmarkuslanger/baseplate/storage"
)

// maxKeyName limits the name of an API key.
const maxKeyName = 100

var errKeyName = i18n.Key("keys.error.name")

// keysView is the data of the page that manages API keys for AI agents.
type keysView struct {
	Keys []keyRow
	// Endpoint is the URL agents connect to.
	Endpoint string
	// Created is the key just created, shown once; Name and Scope keep the
	// form's values after an error.
	Created     string
	Name, Scope string
	Error       string
}

type keyRow struct {
	storage.APIKey
	Owner string
}

func (a *Admin) keysPage(w http.ResponseWriter, r *http.Request) {
	var flash string
	if r.URL.Query().Get("flash") == "revoked" {
		flash = a.t("keys.revoked")
	}
	a.renderKeys(w, r, http.StatusOK, flash, keysView{Scope: auth.ScopeWrite})
}

func (a *Admin) renderKeys(w http.ResponseWriter, r *http.Request, status int, flash string, v keysView) {
	keys, err := a.store().ListAPIKeys(r.Context())
	if err != nil {
		a.fail(w, fmt.Errorf("list api keys: %w", err))
		return
	}
	owners := map[int64]string{}
	for _, k := range keys {
		if _, ok := owners[k.UserID]; ok {
			continue
		}
		u, err := a.store().GetUser(r.Context(), k.UserID)
		switch {
		case errors.Is(err, storage.ErrNotFound):
			owners[k.UserID] = "–"
		case err != nil:
			a.fail(w, fmt.Errorf("get user %d: %w", k.UserID, err))
			return
		default:
			owners[k.UserID] = u.Email
		}
	}
	for _, k := range keys {
		v.Keys = append(v.Keys, keyRow{APIKey: k, Owner: owners[k.UserID]})
	}
	scheme := "http"
	if r.TLS != nil || a.Auth.SecureCookies {
		scheme = "https"
	}
	v.Endpoint = scheme + "://" + r.Host + mcp.Path
	if v.Created != "" {
		w.Header().Set("Cache-Control", "no-store") // the key must not stay in a cache
	}
	a.render(w, r, status, a.pages["keys"], view{Title: a.t("nav.keys"), Active: "keys", Flash: flash, Page: v})
}

func (a *Admin) createKey(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	scope := r.FormValue("scope")
	v := keysView{Name: name, Scope: scope}
	if name == "" || utf8.RuneCountInString(name) > maxKeyName {
		v.Error = a.t(string(errKeyName), maxKeyName)
		a.renderKeys(w, r, http.StatusUnprocessableEntity, "", v)
		return
	}
	key, _, err := a.Auth.CreateAPIKey(r.Context(), auth.FromContext(r.Context()).User.ID, name, scope)
	if errors.Is(err, auth.ErrScope) {
		v.Error = a.tr(err)
		a.renderKeys(w, r, http.StatusUnprocessableEntity, "", v)
		return
	}
	if err != nil {
		a.fail(w, fmt.Errorf("create api key: %w", err))
		return
	}
	a.renderKeys(w, r, http.StatusOK, "", keysView{Created: key, Scope: auth.ScopeWrite})
}

func (a *Admin) revokeKey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch err := a.store().DeleteAPIKey(r.Context(), id); {
	case errors.Is(err, storage.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		a.fail(w, fmt.Errorf("delete api key %d: %w", id, err))
		return
	}
	http.Redirect(w, r, "/admin/keys?flash=revoked", http.StatusSeeOther)
}
