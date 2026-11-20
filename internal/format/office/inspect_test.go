package office

import (
	stdzip "archive/zip"
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"traceless/internal/format"
)

const documentXML = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Hello</w:t></w:r></w:p></w:body></w:document>`

func packageZIP(t *testing.T, types, relationships string) []byte {
	return packageZIPWithDocument(t, types, relationships, documentXML)
}

func packageZIPWithDocument(t *testing.T, types, relationships, document string) []byte {
	return packageZIPParts(t, []struct{ name, data string }{
		{"[Content_Types].xml", types},
		{"_rels/.rels", relationships},
		{"word/document.xml", document},
		{"word/_rels/document.xml.rels", documentRelsXML},
	})
}

func packageZIPParts(t *testing.T, parts []struct{ name, data string }) []byte {
	t.Helper()
	var out bytes.Buffer
	zw := stdzip.NewWriter(&out)
	for _, part := range parts {
		w, err := zw.Create(part.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(part.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestInspectDOCXPackage(t *testing.T) {
	b := testBudget()
	main, fields, err := InspectDOCXPackage(b, bytes.NewReader(packageZIP(t, typesXML, rootRelsXML)))
	if err != nil || main != "/word/document.xml" {
		t.Fatalf("InspectDOCXPackage = %q, %v, %v", main, fields, err)
	}
	if len(fields) == 0 {
		t.Error("the unhandled document part was not reported")
	}
	foundLink := false
	for _, f := range fields {
		if f.Value == "https://example.org/" {
			foundLink = true
		}
	}
	if !foundLink {
		t.Errorf("Inspect fields %v omit the external link", fields)
	}
	if held := b.Held(); held != 0 {
		t.Errorf("budget holds %d bytes", held)
	}
}

func TestInspectDOCXPackageReportsEmptyDocument(t *testing.T) {
	b := testBudget()
	_, fields, err := InspectDOCXPackage(b, bytes.NewReader(packageZIPWithDocument(t, typesXML, rootRelsXML, "")))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range fields {
		if f.Name == "Entries that can't be cleaned" && strings.Contains(f.Value, "word/document.xml") {
			found = true
		}
	}
	if !found {
		t.Errorf("Inspect fields %v omit the empty document part", fields)
	}
}

func TestInspectDOCXPackageRejectsBrokenGraph(t *testing.T) {
	bad := strings.Replace(rootRelsXML, "word/document.xml", "word/missing.xml", 1)
	for name, in := range map[string][]byte{
		"missing target": packageZIP(t, typesXML, bad),
		"bad types":      packageZIP(t, `<Types/>`, rootRelsXML),
	} {
		t.Run(name, func(t *testing.T) {
			b := testBudget()
			if _, _, err := InspectDOCXPackage(b, bytes.NewReader(in)); err == nil {
				t.Error("accepted invalid DOCX package")
			}
			if held := b.Held(); held != 0 {
				t.Errorf("budget holds %d bytes", held)
			}
		})
	}
	limits := format.DefaultLimits
	limits.Memory = 1 << 20
	b := format.NewBudget(context.Background(), limits)
	if _, _, err := InspectDOCXPackage(b, bytes.NewReader(packageZIP(t, typesXML, rootRelsXML))); !errors.Is(err, format.ErrLimit) {
		t.Errorf("limited InspectDOCXPackage = %v, want ErrLimit", err)
	}
	if held := b.Held(); held != 0 {
		t.Errorf("budget holds %d bytes after limit", held)
	}
}
