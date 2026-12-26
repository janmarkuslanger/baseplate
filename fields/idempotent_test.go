package fields

import (
	"reflect"
	"testing"

	"github.com/janmarkuslanger/baseplate/content"
)

// A save validates twice, before and after the BeforeSave hooks: every
// built-in kind must return its own results unchanged.
func TestNormalizeIsIdempotent(t *testing.T) {
	r := registry(t)
	sub := []content.Field{{Name: "text", Kind: Text}, {Name: "at", Kind: DateTime}, {Name: "to", Kind: Relation, Ref: PageType}, {Name: "on", Kind: Bool}}
	inputs := map[string][]any{
		Text:     {nil, "  a  ", 1.5, 2026, int64(7)},
		Textarea: {" a\r\nb "},
		RichText: {`<p onclick="x">a & "b" &amp;lt; <u>c</p>`, "<script>x</script>", "&nbsp;<textarea><p>x</textarea>", `<a href="/?a=1&b=2">x</a>`},
		Slug:     {" Ueber-Uns "},
		Number:   {nil, "", " 1.50 ", 2.0, 3, int64(4)},
		Bool:     {nil, "on", "no", true},
		Select:   {" a ", ""},
		Image:    {" /media/a.png "},
		Email:    {" a@b.de "},
		URL:      {" /team/ "},
		Relation: {nil, "", "7", 7.0, 0.0, 7},
		Group:    {nil, map[string]any{"_key": "g:1", "text": " a ", "at": "2024-05-01T00:00:00Z", "to": "7", "x": 1}},
		List:     {nil, []any{map[string]any{"_key": "l:1", "text": " a ", "at": 5.0}, map[string]any{"_key": "bad"}, nil}},
		Blocks: {nil, []any{
			map[string]any{"_type": "richtext", "_key": "block_richtext:3", "html": `<p>"a"</p>`},
			map[string]any{"_type": "heading", "_key": "bad", "text": " a ", "level": "h2"},
		}},
		Date:     {nil, "", 5.9, "2024-05-01T00:00:00+02:00", 5},
		DateTime: {5.0, int64(5)},
		Timezone: {" Europe/Berlin "},
	}
	for _, k := range Kinds() {
		if len(inputs[k.Name]) == 0 {
			t.Errorf("kind %s has no input here", k.Name)
		}
		for _, in := range inputs[k.Name] {
			f := content.Field{Name: "f", Kind: k.Name, Ref: PageType, Options: []content.Option{{Value: "a"}}}
			if k.Name == Group || k.Name == List {
				f.Fields = sub
			}
			assertIdempotent(t, r.Schema, f, in)
		}
	}
	assertIdempotent(t, r.Schema, content.Field{Name: "f", Kind: Relation, Ref: PageType, Many: true}, []any{"7", 7.0, 8, nil, 0.0})
}

func assertIdempotent(t *testing.T, s *content.Schema, f content.Field, in any) {
	t.Helper()
	fs := []content.Field{f}
	once, err := s.Validate(fs, map[string]any{"f": in})
	if err != nil {
		t.Errorf("%s %#v: %v", f.Kind, in, err)
		return
	}
	twice, err := s.Validate(fs, once)
	if err != nil || !reflect.DeepEqual(once, twice) {
		t.Errorf("%s %#v: first %#v, then %#v (%v)", f.Kind, in, once, twice, err)
	}
}

// Max counts rich text without the markup that is removed and with quotes
// as one character, though they are stored as entities. What passes once
// passes when it is saved again.
func TestRichTextMax(t *testing.T) {
	r := registry(t)
	fs := []content.Field{{Name: "f", Kind: RichText, Max: 10}}
	for in, ok := range map[string]bool{
		`<p>"a"</p>`:         true, // 10 characters, stored as 18
		`<p>"ab"</p>`:        false,
		`<p class="x">a</p>`: true,
		`<p>a &amp;</p>`:     false,
		`<p>a &</p>`:         false, // stored as &amp;
	} {
		out, err := r.Schema.Validate(fs, map[string]any{"f": in})
		if (err == nil) != ok {
			t.Errorf("%s: %v %v", in, out, err)
			continue
		}
		if ok {
			assertIdempotent(t, r.Schema, fs[0], in)
		}
	}
}
