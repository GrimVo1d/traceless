package pdf

import (
	"bytes"
	"compress/zlib"
	"io"

	"traceless/internal/format"
)

// Bound the aggregate expansion of structural, page and image streams.
const maxExpanded = 96 << 20

func (v value) unsigned() int {
	if v.kind != "number" {
		return -1
	}
	return number(v.text)
}

func (d *document) decode(o object, limit int) ([]byte, error) {
	if o.stream == nil {
		return nil, malformed("expected stream")
	}
	if _, ok := o.dict["F"]; ok {
		return nil, unsupported("external stream")
	}
	limit = min(limit, maxExpanded-d.inflated)
	if limit < 0 {
		return nil, format.ErrLimit
	}
	data := o.stream
	if f, ok := o.dict["Filter"]; ok {
		if f.kind == "array" && len(f.items) == 1 {
			f = f.items[0]
		}
		if f.kind != "name" || f.text != "FlateDecode" {
			return nil, unsupported("stream filter")
		}
		src := bytes.NewReader(data)
		r, err := zlib.NewReader(src)
		if err != nil {
			return nil, malformed("invalid zlib header")
		}
		defer r.Close()
		var out bytes.Buffer
		var block [32768]byte
		for {
			n, e := r.Read(block[:])
			if n > limit-out.Len() {
				return nil, format.ErrLimit
			}
			if err := d.budget.Inflate(int64(n)); err != nil {
				return nil, err
			}
			out.Write(block[:n])
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, malformed("invalid compressed stream")
			}
		}
		if src.Len() != 0 {
			return nil, malformed("trailing compressed bytes")
		}
		data = out.Bytes()
	}
	if len(data) > limit {
		return nil, format.ErrLimit
	}
	d.inflated += len(data)
	if err := d.budget.Work(int64(len(data))); err != nil {
		return nil, err
	}
	if params, ok := o.dict["DecodeParms"]; ok {
		if o.dict["Type"].text != "XRef" || params.kind != "dict" {
			return nil, unsupported("stream parameters")
		}
		return predictor(data, params.dict)
	}
	return data, nil
}

// Cross-reference writers often apply PNG row prediction before deflation.
func predictor(data []byte, params map[string]value) ([]byte, error) {
	width := params["Columns"].unsigned()
	pred := params["Predictor"].unsigned()
	if width < 1 || width > 24 || pred < 10 || pred > 15 || len(data)%(width+1) != 0 {
		return nil, unsupported("xref predictor")
	}
	for k, v := range params {
		switch k {
		case "Columns", "Predictor":
		case "Colors":
			if v.unsigned() != 1 {
				return nil, unsupported("xref colors")
			}
		case "BitsPerComponent":
			if v.unsigned() != 8 {
				return nil, unsupported("xref bits")
			}
		default:
			return nil, unsupported("xref parameters")
		}
	}
	out := make([]byte, 0, len(data))
	for len(data) > 0 {
		filter := data[0]
		for i, c := range data[1 : width+1] {
			switch filter {
			case 0:
			case 1:
				if i != 0 {
					c += out[len(out)-1]
				}
			case 2:
				if len(out) >= width {
					c += out[len(out)-width]
				}
			case 3, 4:
				var left, up, corner byte
				if i > 0 {
					left = out[len(out)-1]
				}
				if len(out) >= width {
					up = out[len(out)-width]
					if i > 0 {
						corner = out[len(out)-width-1]
					}
				}
				if filter == 3 {
					c += left/2 + up/2 + (left & up & 1)
				} else {
					c += paeth(left, up, corner)
				}
			default:
				return nil, unsupported("xref row filter")
			}
			out = append(out, c)
		}
		data = data[width+1:]
	}
	return out, nil
}

// Paeth selects the nearest neighbor, preferring left and then above on ties.
func paeth(a, b, c byte) byte {
	abs := func(x int) int { return max(x, -x) }
	p := int(a) + int(b) - int(c)
	da, db, dc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	if da <= db && da <= dc {
		return a
	}
	if db <= dc {
		return b
	}
	return c
}
