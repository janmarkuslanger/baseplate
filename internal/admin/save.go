package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/i18n"
	"github.com/janmarkuslanger/baseplate/internal/auth"
	"github.com/janmarkuslanger/baseplate/storage"
)

// save stores the editor form as the draft and, with publish, publishes it.
// The form names the revision it was loaded with, so a draft saved in the
// meantime is not overwritten unnoticed; without that field the last save
// wins.
func (a *Admin) save(w http.ResponseWriter, r *http.Request) {
	t, ok := a.contentType(w, r)
	if !ok {
		return
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(r.FormValue("data")), &raw); err != nil {
		http.Error(w, a.t("error.badData"), http.StatusBadRequest)
		return
	}
	in := entries.Save{Type: t.Name, Data: raw, Publish: r.FormValue("publish") != ""}
	in.ID, _ = strconv.ParseInt(r.FormValue("id"), 10, 64)
	if r.Form.Has("revision") {
		rev, err := strconv.ParseInt(r.FormValue("revision"), 10, 64)
		if err != nil || rev < 0 {
			http.Error(w, a.t("error.badData"), http.StatusBadRequest)
			return
		}
		in.Revision, in.CheckRevision = rev, true
	}
	if cur := auth.FromContext(r.Context()); cur != nil {
		in.UserID = cur.User.ID
	}
	res, err := a.Reg.Entries.Save(r.Context(), in)
	var errs content.Errors
	switch {
	case errors.Is(err, entries.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(err, entries.ErrConflict):
		a.renderRefused(w, r, http.StatusConflict, t, in, content.Errors{"_": i18n.M("edit.conflict")})
		return
	case errors.As(err, &errs):
		a.renderRefused(w, r, http.StatusUnprocessableEntity, t, in, errs)
		return
	case err != nil:
		a.fail(w, err)
		return
	}
	fl := "saved"
	if in.Publish {
		fl = "published"
	}
	target := fmt.Sprintf("/admin/c/%s/%d?flash=%s", t.Name, res.Entry.ID, fl)
	if t.Singleton {
		target = "/admin/c/" + t.Name + "?flash=" + fl
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// renderRefused shows the editor again with what the editor typed. After a
// conflict the form carries the current revision, so saving it again
// overwrites deliberately. After any other error it keeps the submitted
// one, so a conflict is still found by the next save.
func (a *Admin) renderRefused(w http.ResponseWriter, r *http.Request, status int, t *content.Type, in entries.Save, errs content.Errors) {
	e, err := a.draft(r.Context(), t, in.ID)
	if errors.Is(err, storage.ErrNotFound) {
		// Deleted in the meantime.
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	e.Data = in.Data
	if in.CheckRevision && status != http.StatusConflict {
		e.Revision = in.Revision
	}
	a.renderEdit(w, r, status, t, e, in.Data, errs)
}
