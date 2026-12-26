package entries

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/i18n"
	"github.com/janmarkuslanger/baseplate/storage"
)

const mediaPrefix = "/media/"

// mediaAttr finds media files in rich text (sanitized, so attributes are
// double-quoted).
var mediaAttr = regexp.MustCompile(`(?:src|href)="(` + mediaPrefix + `[^"]+)"`)

// checkMedia refuses data that refers to a file missing in the media
// library. A reference the stored draft already has is let through:
// otherwise nothing else in such an entry could be edited. It runs in the
// transaction of the save, and the admin deletes files in one too, so a file
// cannot disappear between the check and the write.
func (s *Service) checkMedia(ctx context.Context, st storage.Entries, e *storage.Entry) error {
	if s.MediaExists == nil {
		return nil
	}
	missing := map[string]string{} // field path → file name
	var err error
	eachMedia("", e.Data, func(field, name string) {
		if err != nil {
			return
		}
		ok, xerr := s.MediaExists(name)
		if xerr != nil {
			err = fmt.Errorf("look up media file %q: %w", name, xerr)
		} else if !ok {
			missing[field] = name
		}
	})
	if err != nil || len(missing) == 0 {
		return err
	}
	if e.ID != 0 {
		old, err := st.GetEntry(ctx, e.Type, e.ID, e.Locale, storage.Draft)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		if old != nil {
			known := map[string]bool{}
			eachMedia("", old.Data, func(_, name string) { known[name] = true })
			for field, name := range missing {
				if known[name] {
					delete(missing, field)
				}
			}
		}
	}
	if len(missing) == 0 {
		return nil
	}
	errs := content.Errors{}
	for field, name := range missing {
		errs[field] = i18n.M("validation.mediaMissing", name)
	}
	return errs
}

// eachMedia calls fn for every media file that v, validated entry data or a
// part of it, refers to: a text that is a media URL, or a link or image in
// rich text. field is the path content.Errors uses.
func eachMedia(field string, v any, fn func(field, name string)) {
	sub := func(key string) string {
		if field == "" {
			return key
		}
		return field + "." + key
	}
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			eachMedia(sub(k), x, fn)
		}
	case []any:
		for i, x := range v {
			eachMedia(sub(strconv.Itoa(i)), x, fn)
		}
	case string:
		if name := mediaName(v); name != "" {
			fn(field, name)
			return
		}
		for _, m := range mediaAttr.FindAllStringSubmatch(v, -1) {
			if name := mediaName(html.UnescapeString(m[1])); name != "" {
				fn(field, name)
			}
		}
	}
}

// mediaName returns the name of the file the URL u points at, "" if it is
// not one of the media library: a page may live below /media/ too, but its
// path has more segments or no extension.
func mediaName(u string) string {
	name, ok := strings.CutPrefix(u, mediaPrefix)
	if !ok {
		return ""
	}
	if i := strings.IndexAny(name, "?#"); i >= 0 {
		name = name[:i]
	}
	if dec, err := url.PathUnescape(name); err == nil {
		name = dec
	}
	if strings.ContainsAny(name, "/\n") || path.Ext(name) == "" {
		return ""
	}
	return name
}
