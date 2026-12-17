package office

import (
	"path"
	"strings"
)

const (
	writerCoreProperties       = "http://schemas.openxmlformats.org/officedocument/2006/relationships/metadata/core-properties"
	standardCoreProperties     = "http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties"
	officeDocumentRelationship = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument"
	officeRelationshipPrefix   = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	wordDocumentContentType    = "application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"
	relationshipsContentType   = "application/vnd.openxmlformats-package.relationships+xml"
)

// docxRelationshipTypes is deliberately narrower than OOXML. A relationship
// whose role is not understood must not make its target look safely handled.
var docxRelationshipTypes = map[string]string{
	thumbRel:                                    "image/*",
	officeRelationshipPrefix + "customXml":      "application/xml",
	officeRelationshipPrefix + "customXmlProps": "application/vnd.openxmlformats-officedocument.customXmlProperties+xml",
	"http://schemas.microsoft.com/office/2007/relationships/stylesWithEffects":     "application/vnd.ms-word.stylesWithEffects+xml",
	"http://schemas.microsoft.com/office/2011/relationships/commentsExtended":      "application/vnd.ms-word.commentsExtended+xml",
	"http://schemas.microsoft.com/office/2011/relationships/people":                "application/vnd.ms-word.people+xml",
	"http://schemas.microsoft.com/office/2016/09/relationships/commentsIds":        "application/vnd.ms-word.commentsIds+xml",
	"http://schemas.microsoft.com/office/2018/08/relationships/commentsExtensible": "application/vnd.ms-word.commentsExtensible+xml",
	officeDocumentRelationship:                       wordDocumentContentType,
	officeRelationshipPrefix + "styles":              "application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml",
	officeRelationshipPrefix + "numbering":           "application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml",
	officeRelationshipPrefix + "settings":            "application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml",
	officeRelationshipPrefix + "webSettings":         "application/vnd.openxmlformats-officedocument.wordprocessingml.webSettings+xml",
	officeRelationshipPrefix + "fontTable":           "application/vnd.openxmlformats-officedocument.wordprocessingml.fontTable+xml",
	officeRelationshipPrefix + "header":              "application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml",
	officeRelationshipPrefix + "footer":              "application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml",
	officeRelationshipPrefix + "footnotes":           "application/vnd.openxmlformats-officedocument.wordprocessingml.footnotes+xml",
	officeRelationshipPrefix + "endnotes":            "application/vnd.openxmlformats-officedocument.wordprocessingml.endnotes+xml",
	officeRelationshipPrefix + "comments":            "application/vnd.openxmlformats-officedocument.wordprocessingml.comments+xml",
	officeRelationshipPrefix + "theme":               "application/vnd.openxmlformats-officedocument.theme+xml",
	officeRelationshipPrefix + "image":               "image/*",
	officeRelationshipPrefix + "extended-properties": "application/vnd.openxmlformats-officedocument.extended-properties+xml",
	officeRelationshipPrefix + "custom-properties":   "application/vnd.openxmlformats-officedocument.custom-properties+xml",
	writerCoreProperties:                             "application/vnd.openxmlformats-package.core-properties+xml",
	standardCoreProperties:                           "application/vnd.openxmlformats-package.core-properties+xml",
}

// TypeOf returns the declared content type of a package part. Overrides win
// over extension defaults, as required by OPC.
func (ct *ContentTypes) TypeOf(part string) string {
	if ct == nil || !validPartName(part) {
		return ""
	}
	if typ := ct.Overrides[part]; typ != "" {
		return typ
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(part), "."))
	return ct.Defaults[ext]
}

// RelationshipSource maps a .rels part name to the package root or the part
// whose relationships it holds. It rejects names with no OPC relationship
// location so a consumer cannot attach the records to a different source.
func RelationshipSource(part string) (string, error) {
	if !validPartName(part) || !strings.HasSuffix(part, ".rels") {
		return "", malformed("invalid relationship part name")
	}
	if part == "/_rels/.rels" {
		return "/", nil
	}
	parent, file, ok := strings.Cut(part, "/_rels/")
	if !ok || file == "" || strings.Contains(file, "/") {
		return "", malformed("invalid relationship part name")
	}
	source := parent + "/" + strings.TrimSuffix(file, ".rels")
	if !validPartName(source) {
		return "", malformed("invalid relationship source")
	}
	return source, nil
}

// ResolveTarget resolves an internal relationship against its source part.
// Percent-encoded and fragmented targets are refused until all consumers'
// URI rules can be compared, rather than risking two views of one part.
func ResolveTarget(source, target string) (string, error) {
	if source != "/" && !validPartName(source) || !validTarget(target) ||
		strings.ContainsAny(target, "%?#") || strings.Contains(target, ":") {
		return "", unsupported("ambiguous internal relationship target")
	}
	var parts []string
	if !strings.HasPrefix(target, "/") && source != "/" {
		if dir := strings.TrimPrefix(path.Dir(source), "/"); dir != "" {
			parts = strings.Split(dir, "/")
		}
	}
	for _, part := range strings.Split(strings.TrimPrefix(target, "/"), "/") {
		switch part {
		case "", ".":
			return "", malformed("empty or dotted relationship path component")
		case "..":
			if len(parts) == 0 {
				return "", unsupported("relationship target leaves the package")
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, part)
		}
	}
	result := "/" + strings.Join(parts, "/")
	if !validPartName(result) {
		return "", malformed("invalid relationship target")
	}
	return result, nil
}

// ValidateDOCX checks package-wide references and returns the main document
// part. The caller must supply every non-junk ZIP part and every .rels table.
// Part handlers remain responsible for validating and rebuilding their own
// content; a valid package graph alone is not a clean document.
func ValidateDOCX(ct *ContentTypes, parts map[string]bool, rels map[string]*Relationships) (string, error) {
	return validateGraph(ct, parts, rels, docxRelationshipTypes)
}

func validateGraph(ct *ContentTypes, parts map[string]bool, rels map[string]*Relationships, types map[string]string) (string, error) {
	if ct == nil || !parts["/_rels/.rels"] || !parts["/[Content_Types].xml"] || rels["/"] == nil {
		return "", malformed("missing package control parts")
	}
	for part := range parts {
		if part == "/[Content_Types].xml" {
			continue
		}
		if !validPartName(part) || ct.TypeOf(part) == "" {
			return "", malformed("part has no content type")
		}
		if strings.HasSuffix(part, ".rels") {
			source, err := RelationshipSource(part)
			if err != nil || rels[source] == nil || ct.TypeOf(part) != relationshipsContentType {
				return "", malformed("invalid relationship part")
			}
		}
	}
	for part := range ct.Overrides {
		if !parts[part] {
			return "", malformed("content type for absent part")
		}
	}
	main := ""
	for source, table := range rels {
		if source != "/" && !parts[source] {
			return "", malformed("relationships for absent source")
		}
		relPart := "/_rels/.rels"
		if source != "/" {
			parent := path.Dir(source)
			if parent == "/" {
				parent = ""
			}
			relPart = parent + "/_rels/" + path.Base(source) + ".rels"
		}
		if !parts[relPart] || table == nil {
			return "", malformed("relationships table has no part")
		}
		for _, rel := range table.Items {
			if rel.External {
				if rel.Type != officeRelationshipPrefix+"hyperlink" || source == "/" {
					return "", unsupported("external relationship type is not understood")
				}
				continue
			}
			expected, understood := types[rel.Type]
			if !understood || rel.Type == officeDocumentRelationship && source != "/" {
				return "", unsupported("relationship type is not understood")
			}
			target, err := ResolveTarget(source, rel.Target)
			if err != nil {
				return "", err
			}
			if !parts[target] {
				return "", malformed("relationship points to absent part")
			}
			actual := ct.TypeOf(target)
			if expected == "image/*" {
				if actual != "image/png" && actual != "image/jpeg" {
					return "", unsupported("image relationship has an unsupported content type")
				}
			} else if actual != expected {
				return "", malformed("relationship target has the wrong content type")
			}
			if source == "/" && rel.Type == officeDocumentRelationship {
				if main != "" {
					return "", unsupported("ambiguous main document")
				}
				main = target
			}
		}
	}
	if main == "" {
		return "", unsupported("missing main Office document")
	}
	return main, nil
}
