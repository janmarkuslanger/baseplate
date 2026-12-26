package entries

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/i18n"
	"github.com/janmarkuslanger/baseplate/storage"
)

var (
	// mediaURL matches a text that is the URL of a media file, not one that
	// only starts like it. A page may live below /media/ too, but its path
	// has more segments or no extension.
	mediaURL = regexp.MustCompile(`^/media/([^\s/?#]+\.[A-Za-z0-9]+)(?:[?#]\S*)?$`)
	// mediaLink finds links in rich text. It is sanitized: links have no
	// other attribute, and a "<" in the text is escaped, so a mention of
	// such a link does not match.
	mediaLink = regexp.MustCompile(`<a href="(/media/[^"]+)">`)
)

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
// part of it, refers to: a text that is a media URL, or a link in rich
// text. field is the path content.Errors uses.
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
		for _, m := range mediaLink.FindAllStringSubmatch(v, -1) {
			if name := mediaName(html.UnescapeString(m[1])); name != "" {
				fn(field, name)
			}
		}
	}
}

// mediaName returns the name of the media file the URL u points at, "" if
// it is not the URL of one.
func mediaName(u string) string {
	m := mediaURL.FindStringSubmatch(u)
	if m == nil {
		return ""
	}
	if name, err := url.PathUnescape(m[1]); err == nil {
		return name
	}
	return m[1]
}
