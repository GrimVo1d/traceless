package edit

import "bytes"

const photoshop = "Photoshop 3.0\x00"

var tags = map[byte]string{5: "title", 25: "keywords", 80: "author", 120: "description"}

func jpegText(data []byte, c Changes) ([]byte, error) {
	if len(data) < 2 {
		return nil, invalid("short JPEG")
	}
	var out bytes.Buffer
	out.Write(data[:2])
	data = data[2:]
	_, comment := c["comment"]
	iptc := len(c) > 1 || !comment
	found := false
	for len(data) >= 2 {
		i := 0
		for i < len(data) && data[i] == 255 {
			i++
		}
		if i == 0 || i == len(data) {
			return nil, invalid("bad JPEG marker")
		}
		marker := data[i]
		if marker == 0xda {
			// Replacing a pre-scan field while leaving a later duplicate is unsafe.
			if comment && bytes.Contains(data, []byte{255, 254}) || iptc && bytes.Contains(data, []byte{255, 237}) {
				return nil, unsupported("metadata after first scan")
			}
			if iptc && !found {
				seg, err := resources(nil, c)
				if err != nil {
					return nil, err
				}
				out.Write(seg)
			}
			if c["comment"] != "" {
				out.Write(segment(254, []byte(c["comment"])))
			}
			out.Write(data)
			return out.Bytes(), nil
		}
		if len(data) < i+3 {
			return nil, invalid("short JPEG marker")
		}
		size := int(be.Uint16(data[i+1:]))
		if size < 2 || size > len(data)-i-1 {
			return nil, invalid("invalid JPEG marker length")
		}
		payload := data[i+3 : i+1+size]
		raw := data[:i+1+size]
		data = data[len(raw):]
		if marker == 226 && bytes.HasPrefix(payload, []byte("MPF\x00")) {
			return nil, unsupported("multi-picture JPEG offsets")
		}
		if marker == 254 && comment {
			continue
		}
		if marker == 237 && iptc && bytes.HasPrefix(payload, []byte(photoshop)) {
			if found {
				return nil, unsupported("multiple Photoshop segments")
			}
			found = true
			seg, err := resources(payload[len(photoshop):], c)
			if err != nil {
				return nil, err
			}
			out.Write(seg)
			continue
		}
		out.Write(raw)
	}
	return nil, invalid("missing JPEG scan")
}

func segment(marker byte, body []byte) []byte {
	// Both callers limit the body to 65533 bytes before framing.
	return append(be.AppendUint16([]byte{255, marker}, uint16(len(body)+2)), body...) //nolint:gosec // APP13 and COM lengths are bounded above.
}

func resources(data []byte, c Changes) ([]byte, error) {
	var result bytes.Buffer
	result.WriteString(photoshop)
	var old []byte
	for len(data) > 0 {
		if len(data) < 12 || string(data[:4]) != "8BIM" {
			return nil, unsupported("unknown Photoshop resource")
		}
		pos := 7 + int(data[6])
		pos += pos % 2
		if pos+4 > len(data) {
			return nil, invalid("short resource name")
		}
		size := int64(be.Uint32(data[pos:]))
		pos += 4
		end := int64(pos) + size + size%2
		if end > int64(len(data)) {
			return nil, invalid("short resource")
		}
		switch be.Uint16(data[4:]) {
		case 0x0404:
			if old != nil {
				return nil, unsupported("multiple IPTC records")
			}
			old = data[pos : int64(pos)+size]
		case 0x0425: // An existing IPTC digest becomes stale after editing.
		default:
			result.Write(data[:end])
		}
		data = data[end:]
	}
	records, err := datasets(old, c)
	if err != nil {
		return nil, err
	}
	length := len(records)
	if length > 65533 {
		return nil, unsupported("oversized IPTC data")
	}
	if length > 0 {
		result.WriteString("8BIM\x04\x04\x00\x00")
		result.Write(be.AppendUint32(nil, uint32(length)))
		result.Write(records)
		if len(records)%2 != 0 {
			result.WriteByte(0)
		}
	}
	if result.Len() == len(photoshop) {
		return nil, nil
	}
	if result.Len() > 65533 {
		return nil, unsupported("JPEG metadata exceeds segment size")
	}
	return segment(237, result.Bytes()), nil
}

func datasets(data []byte, c Changes) ([]byte, error) {
	var out bytes.Buffer
	ascii := true
	utf := false
	for len(data) > 0 {
		if len(data) < 5 || data[0] != 28 {
			return nil, invalid("bad IPTC record")
		}
		size := int(be.Uint16(data[3:]))
		if size >= 32768 || size > len(data)-5 {
			return nil, unsupported("unsupported IPTC dataset")
		}
		record := data[:size+5]
		data = data[size+5:]
		if record[1] == 1 && record[2] == 90 {
			if utf || string(record[5:]) != "\x1b%G" {
				return nil, unsupported("unsupported IPTC charset")
			}
			utf = true
			continue
		}
		if record[1] == 2 {
			if _, ok := c[tags[record[2]]]; ok {
				continue
			}
		}
		for _, v := range record[5:] {
			if v >= 128 {
				ascii = false
			}
		}
		out.Write(record)
	}
	for _, id := range []byte{5, 25, 80, 120} {
		v := c[tags[id]]
		if v == "" {
			continue
		}
		length := len(v)
		if length > 32767 {
			return nil, unsupported("oversized IPTC field")
		}
		out.Write(be.AppendUint16([]byte{28, 2, id}, uint16(length)))
		out.WriteString(v)
	}
	if out.Len() == 0 {
		return nil, nil
	}
	if !ascii && !utf {
		return nil, unsupported("ambiguous IPTC charset")
	}
	return append([]byte("\x1c\x01\x5a\x00\x03\x1b%G"), out.Bytes()...), nil
}
