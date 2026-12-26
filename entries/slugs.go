package entries

import (
	"slices"
	"strings"

	"github.com/janmarkuslanger/baseplate/content"
)

// slugsFor returns the slugs an entry of type t can have if its URL is u.
// Some may not lead to u (with {parents} that depends on the parents), but
// none is missing: "index", which is empty in a URL, and what stands in u
// where the path pattern has its first {slug}.
//
// It relies on slugs being required and of kind "slug" (fields.Slug, see
// fields.RoutableFields). Without that a slug may be empty or span
// segments; the answer is then "", which matches every slug in a
// storage.ListQuery.
func slugsFor(t *content.Type, u string) []string {
	if f := t.Field("slug"); f == nil || f.Kind != "slug" || !f.Required {
		return []string{""}
	}
	before, after, _ := strings.Cut(t.PathPattern(), slugVar)
	dirs, prefix := cutLast(before)
	suffix, rest, _ := strings.Cut(after, "/")
	// {parents} stands for any number of segments and any text, so next to
	// it neither the position nor the edge of the slug is known.
	fromStart := !strings.Contains(before, parentsVar)
	fromEnd := !strings.Contains(after, parentsVar)

	out := []string{"index"}
	segs := segments(u)
	for i, seg := range segs {
		if fromStart && i != len(segments(dirs)) || fromEnd && len(segs)-1-i != len(segments(rest)) {
			continue
		}
		out = append(out, between(seg, prefix, suffix)...)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if usesParents(t) {
		return out
	}
	return slices.DeleteFunc(out, func(slug string) bool { return t.URL(slug, nil) != u })
}

// between returns the non-empty texts in seg that prefix and suffix, parts
// of a path pattern, can enclose. A placeholder in them stands for any
// text, so only the literal next to the slug is compared then.
func between(seg, prefix, suffix string) []string {
	anyStart, anyEnd := false, false
	if i := strings.LastIndex(prefix, "}"); i >= 0 {
		prefix, anyStart = prefix[i+1:], true
	}
	if i := strings.Index(suffix, "{"); i >= 0 {
		suffix, anyEnd = suffix[:i], true
	}
	var out []string
	for from := len(prefix); from < len(seg); from++ {
		if !anyStart && from > len(prefix) {
			break
		}
		if !strings.HasSuffix(seg[:from], prefix) {
			continue
		}
		for to := len(seg) - len(suffix); to > from; to-- {
			if strings.HasPrefix(seg[to:], suffix) {
				out = append(out, seg[from:to])
			}
			if !anyEnd {
				break
			}
		}
	}
	return out
}

// cutLast splits s after its last "/".
func cutLast(s string) (dirs, last string) {
	i := strings.LastIndex(s, "/")
	return s[:i+1], s[i+1:]
}

func segments(p string) []string {
	return strings.FieldsFunc(p, func(r rune) bool { return r == '/' })
}
