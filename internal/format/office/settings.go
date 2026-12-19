package office

import (
	"bytes"
	"encoding/xml"
	"io"
	"strconv"

	"traceless/internal/format"
)

const (
	canonicalSettings = "/word/settings.xml"
	compatibilityURI  = "http://schemas.microsoft.com/office/word"
)

// wordSettings contains layout settings used by the supported Word stories.
// Zoom is a view preference. An empty theme language supplies no language.
type wordSettings struct {
	tabStop, hyphenation, compatibility string
}

func parseSettings(b *format.Budget, data []byte) (*wordSettings, error) {
	s := new(wordSettings)
	seen := map[string]bool{}
	var stack []string
	err := wordTokens(b, bytes.NewReader(data), func(token xml.Token) error {
		switch t := token.(type) {
		case xml.StartElement:
			parent, name := simpleParent(stack), t.Name.Local
			if parent == "" {
				var err error
				t, err = withoutEditorHints(t)
				if err != nil {
					return err
				}
			}
			if parent == "settings" && name == "docId" && (t.Name.Space == w14NS || t.Name.Space == w15NS) {
				key := t.Name.Space + "#docId"
				if seen[key] || !validWordDocID(t) {
					return malformed("invalid document editing ID")
				}
				seen[key] = true
				stack = append(stack, name)
				return nil
			}
			if t.Name.Space != wordprocessingNS || seen[name] && name != "rsid" {
				return unsupported("unknown or repeated Word setting")
			}
			a, err := styleAttrs(t)
			if err != nil {
				return err
			}
			switch {
			case parent == "" && name == "settings", parent == "settings" && (name == "compat" || name == "rsids"):
				if len(a) != 0 {
					return unsupported("unexpected settings attributes")
				}
			case parent == "rsids" && (name == "rsid" || name == "rsidRoot"):
				if _, err := strconv.ParseUint(a["val"], 16, 32); err != nil || len(a) != 1 || len(a["val"]) != 8 {
					return malformed("invalid editing session ID")
				}
			case parent == "settings" && name == "proofState":
				for k, v := range a {
					if (k != "spelling" && k != "grammar") || (v != "clean" && v != "dirty") {
						return unsupported("unknown proofing status")
					}
				}
			case parent == "settings" && name == "zoom":
				value, err := strconv.ParseUint(a["percent"], 10, 16)
				if len(a) != 1 || err != nil || value < 10 || value > 500 {
					return unsupported("unsupported zoom setting")
				}
			case parent == "settings" && name == "defaultTabStop":
				value, err := strconv.ParseUint(a["val"], 10, 16)
				if len(a) != 1 || err != nil || value == 0 || value > 31680 {
					return unsupported("invalid default tab stop")
				}
				s.tabStop = strconv.FormatUint(value, 10)
			case parent == "settings" && name == "autoHyphenation":
				switch {
				case len(a) == 0 || len(a) == 1 && (a["val"] == "true" || a["val"] == "on" || a["val"] == "1"):
					s.hyphenation = "1"
				case len(a) == 1 && (a["val"] == "false" || a["val"] == "off" || a["val"] == "0"):
				default:
					return unsupported("invalid automatic hyphenation setting")
				}
			case parent == "compat" && name == "compatSetting":
				if len(a) != 3 || a["name"] != "compatibilityMode" || a["uri"] != compatibilityURI {
					return unsupported("unknown compatibility setting")
				}
				switch a["val"] {
				case "12", "14", "15":
					s.compatibility = a["val"]
				default:
					return unsupported("unknown compatibility mode")
				}
			case parent == "settings" && name == "themeFontLang":
				for k, v := range a {
					if (k != "val" && k != "eastAsia" && k != "bidi") || v != "" {
						return unsupported("active theme font language")
					}
				}
			default:
				return unsupported("unsupported Word setting")
			}
			seen[name] = true
			stack = append(stack, name)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			return onlyWhitespace(t)
		default:
			return unsupported("unknown settings markup")
		}
		return nil
	})
	return s, err
}

func (s *wordSettings) write(w io.Writer) error {
	xml := `<w:settings xmlns:w="` + wordprocessingNS + `">`
	if s.tabStop != "" {
		xml += `<w:defaultTabStop w:val="` + s.tabStop + `"/>`
	}
	if s.hyphenation != "" {
		xml += `<w:autoHyphenation/>`
	}
	if s.compatibility != "" {
		xml += `<w:compat><w:compatSetting w:name="compatibilityMode" w:uri="` + compatibilityURI + `" w:val="` + s.compatibility + `"/></w:compat>`
	}
	return writeString(w, xml+"</w:settings>")
}
