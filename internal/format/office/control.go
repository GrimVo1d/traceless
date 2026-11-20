package office

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strings"
)

// writeContentTypes derives one declaration per surviving part from its
// effective content type. A single fixed default covers relationship parts.
// This removes unused defaults and redundant override presence as channels.
func writeContentTypes(w io.Writer, ct *ContentTypes, parts map[string]bool) error {
	e := xml.NewEncoder(w)
	root := xml.StartElement{Name: xml.Name{Local: "Types"}, Attr: []xml.Attr{xmlAttribute("xmlns", contentTypesNS)}}
	if err := e.EncodeToken(root); err != nil {
		return err
	}
	if err := emptyElement(e, "Default", xmlAttribute("Extension", "rels"), xmlAttribute("ContentType", relationshipsContentType)); err != nil {
		return err
	}
	for _, part := range sortedParts(parts) {
		if part == "/[Content_Types].xml" {
			continue
		}
		typ := ct.TypeOf(part)
		if typ == "" {
			return malformed("part has no content type")
		}
		if strings.HasSuffix(part, ".rels") {
			if typ != relationshipsContentType {
				return malformed("invalid relationship content type")
			}
			continue
		}
		if err := emptyElement(e, "Override", xmlAttribute("PartName", part), xmlAttribute("ContentType", typ)); err != nil {
			return err
		}
	}
	if err := e.EncodeToken(root.End()); err != nil {
		return err
	}
	return e.Flush()
}

// writeRelationships requires graph-selected, canonically numbered edges.
// The package builder must rewrite each owning XML part's ID references
// before calling it. Internal targets use absolute part paths, so equivalent
// relative spellings cannot carry metadata.
func writeRelationships(w io.Writer, source string, rels *Relationships) error {
	e := xml.NewEncoder(w)
	root := xml.StartElement{Name: xml.Name{Local: "Relationships"}, Attr: []xml.Attr{xmlAttribute("xmlns", relationshipsNS)}}
	if err := e.EncodeToken(root); err != nil {
		return err
	}
	for i, rel := range rels.Items {
		if rel.ID != fmt.Sprintf("rId%d", i+1) {
			return unsupported("noncanonical relationship ID")
		}
		if i > 0 && compareRelationships(rels.Items[i-1], rel) >= 0 {
			return unsupported("noncanonical relationship order or duplicate")
		}
		if !rel.External {
			target, err := ResolveTarget(source, rel.Target)
			if err != nil {
				return err
			}
			if rel.Target != target {
				return unsupported("noncanonical relationship target")
			}
		}
		attrs := []xml.Attr{
			xmlAttribute("Id", rel.ID),
			xmlAttribute("Type", rel.Type),
			xmlAttribute("Target", rel.Target),
		}
		if rel.External {
			attrs = append(attrs, xmlAttribute("TargetMode", "External"))
		}
		if err := emptyElement(e, "Relationship", attrs...); err != nil {
			return err
		}
	}
	if err := e.EncodeToken(root.End()); err != nil {
		return err
	}
	return e.Flush()
}

func compareRelationships(a, b Relationship) int {
	if c := cmp.Compare(a.Type, b.Type); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Target, b.Target); c != 0 {
		return c
	}
	if a.External == b.External {
		return 0
	}
	if a.External {
		return 1
	}
	return -1
}

func xmlAttribute(name, value string) xml.Attr {
	return xml.Attr{Name: xml.Name{Local: name}, Value: value}
}

func emptyElement(e *xml.Encoder, name string, attrs ...xml.Attr) error {
	start := xml.StartElement{Name: xml.Name{Local: name}, Attr: attrs}
	if err := e.EncodeToken(start); err != nil {
		return err
	}
	return e.EncodeToken(start.End())
}

func sortedParts(m map[string]bool) []string {
	parts := make([]string, 0, len(m))
	for part, kept := range m {
		if kept {
			parts = append(parts, part)
		}
	}
	slices.Sort(parts)
	return parts
}
