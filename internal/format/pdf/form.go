package pdf

import "strconv"

// Form rendering uses the stored appearance, never a reconstructed value.
// Every widget must occur exactly once in both the field and page trees.
func (d *document) formWidgets(form value) (map[int]bool, error) {
	m := d.resolve(form).dict
	fields := d.resolve(m["Fields"])
	if fields.kind != "array" {
		return nil, malformed("invalid form fields")
	}
	if _, ok := m["XFA"]; ok {
		return nil, unsupported("dynamic XFA form")
	}
	if v, ok := m["NeedAppearances"]; ok && (v.kind != "keyword" || v.text != "false") {
		return nil, unsupported("form needs new appearances")
	}
	seen, widgets := map[int]bool{}, map[int]bool{}
	var visit func(value, int, int, value, int, value) error
	visit = func(ref value, parent, depth int, kind value, flags int, selected value) error {
		if depth > maxDepth || ref.kind != "ref" || seen[ref.ref] {
			return malformed("invalid or repeated form field")
		}
		seen[ref.ref] = true
		v := d.objects[ref.ref]
		if v.kind != "dict" || v.stream != nil || v.dict["Parent"].ref != parent {
			return malformed("invalid field parent")
		}
		if ft, ok := v.dict["FT"]; ok {
			if ft.kind != "name" || kind.kind != "" && kind.text != ft.text {
				return malformed("conflicting form field types")
			}
			kind = ft
		}
		if ff, ok := v.dict["Ff"]; ok {
			flags = ff.unsigned()
		}
		if flags < 0 {
			return malformed("invalid field flags")
		}
		if (kind.text == "Tx" || kind.kind == "") && flags&(1<<13|1<<20) != 0 {
			return unsupported("password or file field")
		}
		if val, ok := v.dict["V"]; ok {
			selected = d.resolve(val)
		}
		if _, ok := v.dict["OC"]; ok {
			return unsupported("optional form content")
		}
		if kids, ok := v.dict["Kids"]; ok {
			children := d.resolve(kids)
			if len(children.items) == 0 || v.dict["Subtype"].kind != "" {
				return malformed("invalid widget children")
			}
			for _, child := range children.items {
				if err := visit(child, ref.ref, depth+1, kind, flags, selected); err != nil {
					return err
				}
			}
			return nil
		}
		if v.dict["Subtype"].kind != "name" || v.dict["Subtype"].text != "Widget" || kind.kind != "name" {
			return unsupported("missing form widget")
		}
		switch kind.text {
		case "Tx", "Btn", "Ch":
		default:
			return unsupported("form field type")
		}
		if f, ok := v.dict["F"]; ok && f.unsigned()&(1|2|32) != 0 {
			return unsupported("hidden widget")
		}
		if !validRect(d.resolve(v.dict["Rect"])) {
			return malformed("invalid widget rectangle")
		}
		normal := d.resolve(v.dict["AP"]).dict["N"]
		if kind.text == "Btn" && flags&(1<<16) == 0 {
			state := v.dict["AS"]
			states := d.resolve(normal).dict
			if selected.kind != "" && selected.kind != "name" {
				return malformed("invalid button value")
			}
			expected := "Off"
			if _, ok := states[selected.text]; ok && selected.kind == "name" {
				expected = selected.text
			} else if selected.kind != "" && selected.text != "Off" && flags&(1<<15) == 0 {
				return malformed("unknown checkbox value")
			}
			if state.kind != "name" || state.text != expected {
				return malformed("inconsistent button appearance")
			}
		}
		if d.objects[normal.ref].stream == nil {
			state := v.dict["AS"]
			if state.kind != "name" {
				return unsupported("missing widget state")
			}
			normal = d.resolve(normal).dict[state.text]
		}
		appearance := d.objects[normal.ref]
		if _, ok := appearance.dict["OC"]; ok {
			return unsupported("optional widget appearance")
		}
		if !validRect(d.resolve(appearance.dict["BBox"])) || appearance.dict["Subtype"].kind != "name" || len(appearance.stream) == 0 || appearance.dict["Subtype"].text != "Form" {
			return unsupported("missing widget appearance")
		}
		widgets[ref.ref] = true
		return nil
	}
	for _, ref := range fields.items {
		if err := visit(ref, 0, 0, value{}, 0, value{}); err != nil {
			return nil, err
		}
	}
	return widgets, nil
}

func validRect(v value) bool {
	if len(v.items) != 4 {
		return false
	}
	var coords [4]float64
	for i, n := range v.items {
		s, err := decimal(n)
		if err != nil {
			return false
		}
		coords[i], _ = strconv.ParseFloat(s, 64)
	}
	return coords[0] < coords[2] && coords[1] < coords[3]
}
