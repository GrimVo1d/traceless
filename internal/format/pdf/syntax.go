// Package pdf reads document metadata from single-revision PDF files.
package pdf

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"traceless/internal/format"
)

const (
	// maxDepth bounds recursive arrays and dictionaries.
	maxDepth = 24
	// maxValues limits the total number of nodes in metadata dictionaries.
	maxValues = 4096
	// maxString bounds decoded metadata values.
	maxString = 64 << 10
)

func malformed(reason string) error { return fmt.Errorf("pdf: %w: %s", format.ErrMalformed, reason) }
func unsupported(reason string) error {
	return fmt.Errorf("pdf: %w: %s", format.ErrUnsupported, reason)
}

type value struct {
	kind, text string
	dict       map[string]value
	items      []value
	ref        int
}

type parser struct {
	data                  []byte
	pos, nodes, textBytes int
}

func space(c byte) bool { return c == 0 || c == 9 || c == 10 || c == 12 || c == 13 || c == 32 }
func (p *parser) skip() {
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		switch {
		case c == '%':
			for p.pos < len(p.data) && p.data[p.pos] != '\n' && p.data[p.pos] != '\r' {
				p.pos++
			}
		case space(c):
			p.pos++
		default:
			return
		}
	}
}
func (p *parser) take(s string) bool {
	if !bytes.HasPrefix(p.data[p.pos:], []byte(s)) {
		return false
	}
	p.pos += len(s)
	return true
}
func (p *parser) word() string {
	p.skip()
	start := p.pos
	for p.pos < len(p.data) && !space(p.data[p.pos]) && !strings.ContainsRune("()<>[]{}/%", rune(p.data[p.pos])) {
		p.pos++
	}
	if p.pos-start > 256 {
		return ""
	}
	return string(p.data[start:p.pos])
}
func number(s string) int {
	n, err := strconv.ParseUint(s, 10, 31)
	if err != nil {
		return -1
	}
	return int(n)
}
func (p *parser) name() (string, error) {
	if !p.take("/") || p.pos == len(p.data) || space(p.data[p.pos]) || p.data[p.pos] == '%' {
		return "", malformed("invalid name")
	}
	s := p.word()
	if s == "" {
		return "", malformed("empty or oversized name")
	}
	var buf strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '#' {
			buf.WriteByte(s[i])
			continue
		}
		if len(s)-i < 3 {
			return "", malformed("short name escape")
		}
		v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil || v == 0 {
			return "", malformed("invalid name escape")
		}
		buf.WriteByte(byte(v))
		i += 2
	}
	return buf.String(), nil
}
func (p *parser) literal() (string, error) {
	var out strings.Builder
	depth := 1
	for p.pos < len(p.data) && out.Len() <= maxString {
		c := p.data[p.pos]
		p.pos++
		switch c {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return out.String(), nil
			}
		case '\r':
			p.take("\n")
			c = '\n'
		case '\\':
			if p.pos == len(p.data) {
				return "", malformed("incomplete escape")
			}
			c = p.data[p.pos]
			p.pos++
			switch c {
			case '\n':
				continue
			case '\r':
				p.take("\n")
				continue
			case 'n':
				c = '\n'
			case 't':
				c = '\t'
			case 'r':
				c = '\r'
			case 'f':
				c = '\f'
			case 'b':
				c = '\b'
			default:
				if c >= '0' && c <= '7' {
					c -= '0'
					for range 2 {
						if p.pos >= len(p.data) || p.data[p.pos] < '0' || p.data[p.pos] > '7' {
							break
						}
						c = c*8 + (p.data[p.pos] - '0')
						p.pos++
					}
				}
			}
		}
		out.WriteByte(c)
	}
	return "", malformed("unterminated or oversized string")
}

// Cap cumulative decoded strings as well as individual tokens.
const maxTextBytes = 1 << 20

func (p *parser) parse(depth int) (value, error) {
	v, err := p.readValue(depth)
	p.textBytes += len(v.text)
	if p.textBytes > maxTextBytes {
		return value{}, format.ErrLimit
	}
	return v, err
}
func (p *parser) readValue(depth int) (value, error) {
	p.nodes++
	if depth > maxDepth || p.nodes > maxValues {
		return value{}, format.ErrLimit
	}
	p.skip()
	switch {
	case p.take("<<"):
		d := map[string]value{}
		for {
			p.skip()
			if p.take(">>") {
				return value{kind: "dict", dict: d}, nil
			}
			key, err := p.name()
			if err != nil {
				return value{}, err
			}
			if _, ok := d[key]; ok {
				return value{}, malformed("duplicate dictionary key")
			}
			v, err := p.parse(depth + 1)
			if err != nil {
				return value{}, err
			}
			d[key] = v
		}
	case p.take("["):
		a := value{kind: "array"}
		for {
			p.skip()
			if p.take("]") {
				return a, nil
			}
			v, err := p.parse(depth + 1)
			if err != nil {
				return value{}, err
			}
			a.items = append(a.items, v)
		}
	case p.take("("):
		s, err := p.literal()
		return value{kind: "string", text: s}, err
	case p.take("<"):
		var h []byte
		for p.pos < len(p.data) && !p.take(">") {
			c := p.data[p.pos]
			p.pos++
			if !space(c) {
				h = append(h, c)
			}
			if len(h) > 2*maxString {
				return value{}, format.ErrLimit
			}
		}
		if p.data[p.pos-1] != '>' {
			return value{}, malformed("unterminated hex string")
		}
		if len(h)%2 != 0 {
			h = append(h, '0')
		}
		n, err := hex.Decode(h, h)
		if err != nil {
			return value{}, malformed("invalid hex string")
		}
		return value{kind: "string", text: string(h[:n])}, nil
	case p.pos < len(p.data) && p.data[p.pos] == '/':
		s, err := p.name()
		return value{kind: "name", text: s}, err
	default:
		s := p.word()
		if s == "true" || s == "false" || s == "null" {
			return value{kind: "keyword", text: s}, nil
		}
		n := number(s)
		if n > 0 {
			save := p.pos
			if generation := p.word(); generation == "0" && p.word() == "R" {
				return value{kind: "ref", ref: n}, nil
			}
			p.pos = save
		}
		if _, err := strconv.ParseFloat(s, 64); err != nil || strings.Trim(s, "0123456789+-.") != "" {
			return value{}, malformed("unexpected token")
		}
		return value{kind: "number", text: s}, nil
	}
}
