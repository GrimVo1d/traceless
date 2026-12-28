package pdf

import (
	"bytes"
	"maps"

	"traceless/internal/format"
)

const (
	// Limit historical tables and the total cost of repeated indexing.
	maxRevisions = 64
	maxEntries   = 4 * maxObjects
	// Keep decompressed indexing structures small even with many revisions.
	maxIndexBytes = 4 << 20
)

type location struct{ kind, at, index int }
type table map[int]location

func (t table) add(id int, l location) error {
	if id < 0 || id >= maxObjects || l.at < 0 || l.index < 0 || l.kind < 0 || l.kind > 2 || id == 0 && l.kind != 0 {
		return malformed("invalid xref entry")
	}
	if _, exists := t[id]; exists {
		return malformed("duplicate xref entry")
	}
	if l.kind == 1 && l.index != 0 {
		return unsupported("nonzero object generation")
	}
	t[id] = l
	return nil
}

func classic(p *parser, t table) (map[string]value, error) {
	for {
		p.skip()
		if p.take("trailer") {
			break
		}
		first, n := p.integer(), p.integer()
		if first < 0 || n <= 0 || n > maxObjects-first {
			return nil, malformed("invalid xref range")
		}
		for i := range n {
			l := location{at: p.integer(), index: p.integer()}
			switch p.word() {
			case "n":
				l.kind = 1
			case "f":
			default:
				return nil, malformed("invalid xref flag")
			}
			if err := t.add(first+i, l); err != nil {
				return nil, err
			}
		}
	}
	v, err := p.parse(0)
	return v.dict, err
}

func (d *document) binaryIndex(o object, t table) error {
	w := o.dict["W"].items
	if len(w) != 3 {
		return malformed("invalid xref widths")
	}
	var widths [3]int
	for i, v := range w {
		widths[i] = v.unsigned()
		if widths[i] < 0 || widths[i] > 8 {
			return unsupported("xref width")
		}
	}
	data, err := d.decode(o, maxIndexBytes)
	if err != nil {
		return err
	}
	spans := []int{0, o.dict["Size"].unsigned()}
	if index, ok := o.dict["Index"]; ok {
		spans = nil
		for _, v := range index.items {
			spans = append(spans, v.unsigned())
		}
	}
	if len(spans) == 0 || len(spans)%2 != 0 || widths[1] == 0 {
		return malformed("invalid xref index")
	}
	for len(spans) > 0 {
		first, n := spans[0], spans[1]
		if first < 0 || n <= 0 || n > maxObjects-first {
			return malformed("invalid xref span")
		}
		for i := range n {
			var fields [3]int
			for j, width := range widths {
				if width > len(data) {
					return malformed("short xref stream")
				}
				for _, c := range data[:width] {
					if fields[j] > 0x7fffff {
						return format.ErrLimit
					}
					fields[j] = fields[j]*256 + int(c)
				}
				data = data[width:]
			}
			if widths[0] == 0 {
				fields[0] = 1
			}
			if err := t.add(first+i, location{fields[0], fields[1], fields[2]}); err != nil {
				return err
			}
		}
		spans = spans[2:]
	}
	if len(data) != 0 {
		return malformed("trailing xref data")
	}
	return nil
}

func (d *document) unpack(id int, o object, t table, changed map[int]object) error {
	data, err := d.decode(o, maxIndexBytes)
	if err != nil {
		return err
	}
	n, first := o.dict["N"].unsigned(), o.dict["First"].unsigned()
	if first <= 0 || first > len(data) || n <= 0 || n > maxObjects || n > first/3 {
		return malformed("object stream header")
	}
	header := parser{data: data[:first]}
	body := parser{data: data[first:]}
	for i := range n {
		key, off := header.integer(), header.integer()
		body.skip()
		if changed[key].kind != "" || key <= 0 || off != body.pos || t[key] != (location{2, id, i}) {
			return malformed("object stream index mismatch")
		}
		v, err := body.parse(0)
		if err != nil {
			return err
		}
		changed[key] = object{value: v, raw: body.data[off:body.pos]}
	}
	header.skip()
	body.skip()
	if header.pos != first || body.pos != len(body.data) {
		return malformed("extra object stream bytes")
	}
	d.nodes += body.nodes
	if d.nodes > maxValues {
		return format.ErrLimit
	}
	return nil
}

func readObject(p *parser) (int, object, error) {
	o := object{offset: p.pos}
	id := p.integer()
	if id < 1 || id >= maxObjects || p.integer() != 0 || p.word() != "obj" {
		return 0, o, malformed("invalid object header")
	}
	p.skip()
	start := p.pos
	v, err := p.parse(0)
	if err != nil {
		return 0, o, err
	}
	o.value = v
	end := p.pos
	word := p.word()
	if word == "stream" {
		if v.kind != "dict" || !(p.take("\r\n") || p.take("\n")) {
			return 0, o, malformed("invalid stream header")
		}
		size := v.dict["Length"]
		n := size.unsigned()
		if size.kind == "ref" {
			// Provisional boundary only. Require an exact match with the resolved length below.
			n = bytes.Index(p.data[p.pos:], []byte("endstream"))
		}
		if n < 0 || n > len(p.data)-p.pos {
			return 0, o, malformed("invalid stream length")
		}
		o.stream = p.data[p.pos : p.pos+n]
		p.pos += n
		p.take("\r")
		p.take("\n")
		if !p.take("endstream") {
			return 0, o, malformed("invalid stream boundary")
		}
		end = p.pos
		word = p.word()
	}
	if word != "endobj" {
		return 0, o, malformed("missing endobj")
	}
	o.raw = p.data[start:end]
	return id, o, nil
}

// Walk physical objects in order. No xref may point into a stream or
// resurrect an older object by changing its apparent offset.
func (d *document) revision(p *parser, prev int) (int, error) {
	d.revisions++
	if d.revisions > maxRevisions {
		return 0, format.ErrLimit
	}
	changed := map[int]object{}
	t := table{}
	var trailer map[string]value
	var x int
	for {
		p.skip()
		x = p.pos
		if p.take("xref") {
			var err error
			trailer, err = classic(p, t)
			if err != nil {
				return 0, err
			}
			break
		}
		id, o, err := readObject(p)
		if err != nil {
			return 0, err
		}
		if _, dup := changed[id]; dup {
			return 0, malformed("duplicate object")
		}
		changed[id] = o
		if o.dict["Type"].text == "XRef" {
			if err := d.binaryIndex(o, t); err != nil {
				return 0, err
			}
			trailer = o.dict
			break
		}
	}
	size := trailer["Size"].unsigned()
	if prev == 0 && len(t) != size {
		return 0, malformed("incomplete initial xref")
	}
	if size < 2 || size > maxObjects || size < d.trailer["Size"].unsigned() {
		return 0, malformed("invalid trailer size")
	}
	if v, ok := trailer["Prev"]; ok && (prev == 0 || v.unsigned() != prev) || !ok && prev != 0 {
		return 0, malformed("invalid revision chain")
	}
	for k, v := range trailer {
		switch k {
		case "Encrypt", "XRefStm":
			return 0, unsupported("encrypted or hybrid PDF")
		case "Root", "Info", "ID", "Size":
			d.trailer[k] = v
		}
	}
	d.entries += len(t)
	if d.entries > maxEntries || d.nodes+p.nodes > maxValues {
		return 0, format.ErrLimit
	}
	for id, o := range maps.Clone(changed) {
		if o.dict["Type"].text == "ObjStm" {
			if err := d.unpack(id, o, t, changed); err != nil {
				return 0, err
			}
		}
	}
	for id, l := range t {
		if id >= size {
			return 0, malformed("object outside trailer size")
		}
		o, found := changed[id]
		switch l.kind {
		case 0:
			delete(d.objects, id)
		case 1:
			if !found {
				o = d.objects[id]
			}
			if o.offset != l.at || l.at < 9 {
				return 0, malformed("xref offset mismatch")
			}
		case 2:
			if !found || o.offset != 0 {
				return 0, malformed("missing compressed object")
			}
		}
	}
	for id, o := range changed {
		l := t[id]
		if l.kind == 0 || l.kind == 2 && o.offset != 0 {
			return 0, malformed("unindexed object")
		}
		if o.stream != nil && o.dict["Length"].kind == "ref" {
			ref := o.dict["Length"].ref
			length, ok := changed[ref]
			if !ok {
				length = d.objects[ref]
			}
			n := length.unsigned()
			if n < 0 || n > len(o.stream) || len(o.stream)-n > 2 || !validDelimiter(string(o.stream[n:])) {
				return 0, malformed("indirect stream length")
			}
			o.stream = o.stream[:n]
			changed[id] = o
		}
	}
	maps.Copy(d.objects, changed)
	if p.word() != "startxref" || p.integer() != x {
		return 0, malformed("cross-reference pointer mismatch")
	}
	for p.pos < len(p.data) && space(p.data[p.pos]) {
		p.pos++
	}
	if !p.take("%%EOF") || p.pos < len(p.data) && !space(p.data[p.pos]) {
		return 0, malformed("invalid EOF marker")
	}
	p.skip()
	return x, d.budget.Work(int64(len(changed) + len(t)))
}

func validDelimiter(s string) bool { return s == "" || s == "\n" || s == "\r" || s == "\r\n" }
