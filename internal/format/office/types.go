package office

import (
	"encoding/xml"
	"io"
	"path"
	"strings"

	"traceless/internal/format"
)

// ContentTypes is the package's extension defaults and part overrides. Call
// Release when package validation ends so its retained records leave the
// shared budget.
type ContentTypes struct {
	Defaults  map[string]string
	Overrides map[string]string
	budget    *format.Budget
	held      int64
}

// Release returns the memory reserved for the retained table.
func (ct *ContentTypes) Release() {
	if ct == nil || ct.budget == nil {
		return
	}
	ct.budget.Release(ct.held)
	ct.held = 0
	ct.budget = nil
}

// ParseContentTypes reads one OPC [Content_Types].xml part. The caller must
// also check that every package part has a declared type and that no unused
// override survives the rebuild.
func ParseContentTypes(b *format.Budget, r io.Reader) (_ *ContentTypes, err error) {
	ct := &ContentTypes{Defaults: make(map[string]string), Overrides: make(map[string]string), budget: b}
	defer func() {
		if err != nil {
			ct.Release()
		}
	}()
	depth, root, records := 0, false, 0
	err = xmlTokens(b, r, func(t xml.Token) error {
		switch x := t.(type) {
		case xml.StartElement:
			depth++
			switch depth {
			case 1:
				if root || x.Name.Space != contentTypesNS || x.Name.Local != "Types" {
					return malformed("invalid content types root")
				}
				root = true
				if a, e := attributes(x); e != nil || len(a) != 0 {
					if e != nil {
						return e
					}
					return unsupported("content types root attributes")
				}
			case 2:
				if records++; records > maxXMLRecords {
					return unsupported("more than %d content types", maxXMLRecords)
				}
				return ct.add(x)
			default:
				return unsupported("nested content type element")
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
		return nil, malformed("missing content types root")
	}
	return ct, nil
}

func (ct *ContentTypes) add(x xml.StartElement) error {
	if x.Name.Space != contentTypesNS {
		return unsupported("foreign content type element")
	}
	a, err := attributes(x)
	if err != nil {
		return err
	}
	if len(a) != 2 || !mediaType(a["ContentType"]) {
		return malformed("invalid content type attributes")
	}
	var key string
	var dst map[string]string
	switch x.Name.Local {
	case "Default":
		key = strings.ToLower(a["Extension"])
		if len(a["Extension"]) == 0 || len(key) > 32 || !asciiToken(key) {
			return malformed("invalid content type extension")
		}
		dst = ct.Defaults
	case "Override":
		key = a["PartName"]
		if !validPartName(key) {
			return malformed("invalid content type part name")
		}
		dst = ct.Overrides
	default:
		return unsupported("unknown content type element")
	}
	if _, exists := dst[key]; exists {
		return malformed("duplicate content type for %s", key)
	}
	n := int64(128 + len(key) + len(a["ContentType"]))
	if err := ct.budget.Hold(n); err != nil {
		return err
	}
	ct.held += n
	dst[key] = a["ContentType"]
	return nil
}

func mediaType(s string) bool {
	if len(s) < 3 || len(s) > 512 || !strings.Contains(s, "/") {
		return false
	}
	for _, c := range s {
		if c < '!' || c > '~' || c == ';' {
			return false
		}
	}
	return true
}

func asciiToken(s string) bool {
	for _, c := range s {
		if c < 'a' || c > 'z' && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// validPartName deliberately refuses percent escapes and path aliases until
// the package layer can prove every consumer resolves them identically.
func validPartName(s string) bool {
	if len(s) < 2 || len(s) > 4096 || s[0] != '/' || strings.ContainsAny(s, "\\%?#\x00") || path.Clean(s) != s {
		return false
	}
	for _, part := range strings.Split(s[1:], "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
