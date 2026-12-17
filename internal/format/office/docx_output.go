package office

import (
	"bytes"
	"io"

	"traceless/internal/format"
)

func (d *docBuilder) build(origins map[string]string) (_ map[string]*format.Buffer, err error) {
	out := make(map[string]*format.Buffer, 4)
	defer func() {
		if err != nil {
			releaseParts(out)
		}
	}()
	ct := &ContentTypes{Defaults: map[string]string{"rels": relationshipsContentType}, Overrides: map[string]string{canonicalDocument: wordDocumentContentType}}
	kept := map[string]bool{canonicalTypes: true, canonicalRootRels: true, canonicalDocument: true}

	if err = d.writeParts(origins, out, ct, kept); err != nil {
		return nil, err
	}
	if d.finalPlan != nil {
		kept[relationshipPartName(canonicalDocument)] = true
	}
	if err = addOutputPart(d.b, out, canonicalTypes, func(w io.Writer) error { return writeContentTypes(w, ct, kept) }); err != nil {
		return nil, err
	}
	if err = addOutputPart(d.b, out, canonicalRootRels, func(w io.Writer) error {
		return writeRelationships(w, "/", &Relationships{Items: []Relationship{{ID: "rId1", Type: officeDocumentRelationship, Target: canonicalDocument}}})
	}); err != nil {
		return nil, err
	}
	if err = addOutputPart(d.b, out, canonicalDocument, func(w io.Writer) error {
		return rewriteStyledStory(d.b, bytes.NewReader(d.p.parts[d.p.main].Bytes()), w, "document", d.finalPlan, nil, d.styles, d.choices)
	}); err != nil {
		return nil, err
	}
	if d.headerSource != "" {
		if err = addOutputPart(d.b, out, canonicalHeader, func(w io.Writer) error {
			return rewriteStyledStory(d.b, bytes.NewReader(d.p.parts[d.headerSource].Bytes()), w, "hdr", nil, nil, d.styles, d.choices)
		}); err != nil {
			return nil, err
		}
	}
	if d.footerSource != "" {
		if err = addOutputPart(d.b, out, canonicalFooter, func(w io.Writer) error {
			return rewriteStyledStory(d.b, bytes.NewReader(d.p.parts[d.footerSource].Bytes()), w, "ftr", nil, nil, d.styles, d.choices)
		}); err != nil {
			return nil, err
		}
	}
	if d.finalPlan != nil {
		if err = addOutputPart(d.b, out, relationshipPartName(canonicalDocument), d.finalPlan.Write); err != nil {
			return nil, err
		}
	}
	if origins != nil {
		origins[canonicalTypes] = canonicalTypes
		origins[canonicalRootRels] = canonicalRootRels
		origins[canonicalDocument] = d.p.main
		if d.finalPlan != nil {
			origins[relationshipPartName(canonicalDocument)] = d.docRelsName
		}
		if d.headerSource != "" {
			origins[canonicalHeader] = d.headerSource
		}
		if d.footerSource != "" {
			origins[canonicalFooter] = d.footerSource
		}
	}
	return out, nil
}

func (d *docBuilder) writeParts(origins map[string]string, out map[string]*format.Buffer, ct *ContentTypes, kept map[string]bool) error {
	if d.choices.template {
		if err := wordTemplateOutput(d.b, d.p, out, origins, ct, kept); err != nil {
			return err
		}
	}
	if d.headerSource != "" {
		ct.Overrides[canonicalHeader] = docxRelationshipTypes[officeRelationshipPrefix+"header"]
		kept[canonicalHeader] = true
	}
	if d.footerSource != "" {
		ct.Overrides[canonicalFooter] = docxRelationshipTypes[officeRelationshipPrefix+"footer"]
		kept[canonicalFooter] = true
	}
	add := func(name, kind, source string, write func(io.Writer) error) error {
		if err := addOutputPart(d.b, out, name, write); err != nil {
			return err
		}
		ct.Overrides[name] = docxRelationshipTypes[officeRelationshipPrefix+kind]
		kept[name] = true
		if origins != nil {
			origins[name] = source
		}
		return nil
	}
	if d.choices.writer != nil {
		if err := add(canonicalStyles, "styles", d.styleSource, d.choices.writer.write); err != nil {
			return err
		}
	}
	if d.selectedFont != "" {
		if err := add(canonicalFonts, "fontTable", d.fontSource, func(w io.Writer) error { return writeString(w, d.selectedFont) }); err != nil {
			return err
		}
	}
	if d.settings != nil {
		if err := add(canonicalSettings, "settings", d.settingsSource, d.settings.write); err != nil {
			return err
		}
	}
	if d.choices.lists != nil && len(d.choices.lists.order) > 0 {
		if err := add(canonicalNumbering, "numbering", d.listSource, d.choices.lists.write); err != nil {
			return err
		}
	}
	if d.choices.footnotes != nil && len(d.choices.footnotes.seen) > 0 {
		if err := add(canonicalFootnotes, "footnotes", d.footSource, func(w io.Writer) error { return d.choices.footnotes.write(d.b, w) }); err != nil {
			return err
		}
	}
	if d.choices.comments == Keep && d.choices.foundComments {
		if err := add(canonicalComments, "comments", d.commentSource, func(w io.Writer) error { return d.choices.notes.write(d.b, w) }); err != nil {
			return err
		}
	}
	for _, rel := range d.selected {
		if rel.Type != officeRelationshipPrefix+"image" || kept[rel.Target] {
			continue
		}
		original, e := ResolveTarget(d.p.main, d.firstPlan.ByID[rel.ID].Target)
		if e != nil {
			return e
		}
		name := rel.Target
		out[name] = d.media[name]
		delete(d.media, name)
		if origins != nil {
			origins[name] = original
		}
		ct.Overrides[name] = d.p.ct.TypeOf(original)
		kept[name] = true
	}
	return nil
}
