package office

import (
	"encoding/xml"
	"io"
	"strings"

	"traceless/internal/format"
)

// Relationship is one OPC edge from the package or a source part.
type Relationship struct {
	ID, Type, Target string
	External         bool
}

// Relationships holds a validated relationship table. The package layer
// must resolve internal targets against their source part and check them
// against the package's actual parts before writing output.
type Relationships struct {
	Items  []Relationship
	budget *format.Budget
	held   int64
}

// Release returns the memory reserved for retained relationships.
func (rels *Relationships) Release() {
	if rels == nil || rels.budget == nil {
		return
	}
	rels.budget.Release(rels.held)
	rels.held = 0
	rels.budget = nil
}

// ParseRelationships reads one OPC .rels part with bounded records and XML.
func ParseRelationships(b *format.Budget, r io.Reader) (_ *Relationships, err error) {
	rels := &Relationships{budget: b}
	defer func() {
		if err != nil {
			rels.Release()
		}
	}()
	depth, root := 0, false
	ids := make(map[string]bool)
	err = xmlTokens(b, r, func(t xml.Token) error {
		switch x := t.(type) {
		case xml.StartElement:
			depth++
			switch depth {
			case 1:
				if root || x.Name.Space != relationshipsNS || x.Name.Local != "Relationships" {
					return malformed("invalid relationships root")
				}
				root = true
				if a, e := attributes(x); e != nil || len(a) != 0 {
					if e != nil {
						return e
					}
					return unsupported("relationships root attributes")
				}
			case 2:
				if len(rels.Items) >= maxXMLRecords {
					return unsupported("more than %d relationships", maxXMLRecords)
				}
				item, e := relationship(x)
				if e != nil {
					return e
				}
				if ids[item.ID] {
					return malformed("duplicate relationship ID %s", item.ID)
				}
				n := int64(160 + len(item.ID) + len(item.Type) + len(item.Target))
				if e = b.Hold(n); e != nil {
					return e
				}
				rels.held += n
				ids[item.ID] = true
				rels.Items = append(rels.Items, item)
			default:
				return unsupported("nested relationship element")
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			return onlyWhitespace(t)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !root || depth != 0 {
		return nil, malformed("missing relationships root")
	}
	return rels, nil
}

func relationship(x xml.StartElement) (Relationship, error) {
	if x.Name.Space != relationshipsNS || x.Name.Local != "Relationship" {
		return Relationship{}, unsupported("foreign relationship element")
	}
	a, err := attributes(x)
	if err != nil {
		return Relationship{}, err
	}
	if len(a) < 3 || len(a) > 4 || !validID(a["Id"]) || !validURI(a["Type"]) || !validTarget(a["Target"]) {
		return Relationship{}, malformed("invalid relationship attributes")
	}
	mode := a["TargetMode"]
	if mode != "" && mode != "Internal" && mode != "External" {
		return Relationship{}, unsupported("relationship target mode %s", mode)
	}
	if len(a) == 4 && mode == "" {
		return Relationship{}, malformed("unknown relationship attribute")
	}
	return Relationship{ID: a["Id"], Type: a["Type"], Target: a["Target"], External: mode == "External"}, nil
}

func validID(s string) bool {
	if len(s) < 1 || len(s) > 128 || !asciiLetter(s[0]) && s[0] != '_' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !asciiLetter(c) && (c < '0' || c > '9') && c != '_' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func asciiLetter(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

func validURI(s string) bool {
	if len(s) < 1 || len(s) > 1024 || !strings.Contains(s, ":") {
		return false
	}
	for _, c := range s {
		if c <= ' ' || c > '~' || c == '<' || c == '>' || c == '"' {
			return false
		}
	}
	return true
}

func validTarget(s string) bool {
	if len(s) < 1 || len(s) > 4096 {
		return false
	}
	for _, c := range s {
		if c < ' ' || c == 0x7f || c == '\\' {
			return false
		}
	}
	return true
}
