package mcp

import (
	"context"
	"encoding/json"

	"github.com/janmarkuslanger/baseplate/content"
)

// schema_describe

type typeInfo struct {
	Name        string      `json:"name"`
	Label       string      `json:"label"`
	LabelPlural string      `json:"labelPlural,omitempty"`
	Singleton   bool        `json:"singleton,omitempty"`
	Routable    bool        `json:"routable,omitempty"`
	Hidden      bool        `json:"hidden,omitempty"`
	Path        string      `json:"path,omitempty"`
	TitleField  string      `json:"titleField"`
	Fields      []fieldInfo `json:"fields"`
}

type blockInfo struct {
	Name       string      `json:"name"`
	Label      string      `json:"label"`
	Restricted bool        `json:"restricted,omitempty"`
	Fields     []fieldInfo `json:"fields"`
}

type fieldInfo struct {
	Name      string       `json:"name"`
	Label     string       `json:"label,omitempty"`
	Kind      string       `json:"kind"`
	Value     string       `json:"value"`
	Help      string       `json:"help,omitempty"`
	Required  bool         `json:"required,omitempty"`
	MaxLength int          `json:"maxLength,omitempty"`
	Options   []optionInfo `json:"options,omitempty"`
	Ref       string       `json:"ref,omitempty"`
	Many      bool         `json:"many,omitempty"`
	Inverse   string       `json:"inverse,omitempty"`
	Blocks    []string     `json:"blocks,omitempty"`
	Fields    []fieldInfo  `json:"fields,omitempty"`
}

type optionInfo struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

func (c *tools) describe(_ context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type string `json:"type"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	types := c.reg.Schema.Types()
	if a.Type != "" {
		t, err := c.contentType(a.Type)
		if err != nil {
			return nil, err
		}
		types = []*content.Type{t}
	}
	out := struct {
		Types  []typeInfo  `json:"types"`
		Blocks []blockInfo `json:"blocks"`
	}{Types: []typeInfo{}, Blocks: []blockInfo{}}
	for _, t := range types {
		ti := typeInfo{
			Name: t.Name, Label: c.t(t.Label), LabelPlural: c.t(t.LabelPlural), Singleton: t.Singleton,
			Routable: t.Routable, Hidden: t.Hidden, TitleField: t.Title(), Fields: c.fields(t.Fields),
		}
		if t.Routable {
			ti.Path = t.PathPattern()
		}
		out.Types = append(out.Types, ti)
	}
	for _, b := range c.reg.Schema.AllBlocks() {
		out.Blocks = append(out.Blocks, blockInfo{Name: b.Name, Label: c.t(b.Label), Restricted: b.Restricted, Fields: c.fields(b.Fields)})
	}
	return out, nil
}

func (c *tools) fields(fs []content.Field) []fieldInfo {
	out := make([]fieldInfo, len(fs))
	for i, f := range fs {
		k, _ := c.reg.Schema.Kind(f.Kind)
		fi := fieldInfo{
			Name: f.Name, Label: c.t(f.Label), Kind: f.Kind, Value: valueType(k.Storage, f.Many), Help: c.t(f.Help),
			Required: f.Required, MaxLength: f.Max, Ref: f.Ref, Many: f.Many, Inverse: f.Inverse, Fields: c.fields(f.Fields),
		}
		for _, o := range f.Options {
			fi.Options = append(fi.Options, optionInfo{Value: o.Value, Label: c.t(o.Label)})
		}
		if k.Storage == content.StoreBlocks {
			for _, b := range c.reg.Schema.Blocks(f) {
				fi.Blocks = append(fi.Blocks, b.Name)
			}
		}
		out[i] = fi
	}
	return out
}

// valueType is the JSON type of a field's value.
func valueType(s content.Storage, many bool) string {
	switch s {
	case content.StoreNumber:
		return "number"
	case content.StoreBool:
		return "boolean"
	case content.StoreGroup:
		return "object"
	case content.StoreList, content.StoreBlocks:
		return "array"
	case content.StoreRelation:
		if many {
			return "array"
		}
		return "integer"
	}
	return "string"
}
