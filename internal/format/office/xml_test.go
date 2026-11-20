package office

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"traceless/internal/format"
)

func testBudget() *format.Budget {
	return format.NewBudget(context.Background(), format.DefaultLimits)
}

const typesXML = `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`

const relsXML = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.org/" TargetMode="External"/></Relationships>`

const rootRelsXML = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`

const documentRelsXML = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.org/" TargetMode="External"/></Relationships>`

func TestParseControlParts(t *testing.T) {
	b := testBudget()
	ct, err := ParseContentTypes(b, strings.NewReader(typesXML))
	if err != nil {
		t.Fatal(err)
	}
	if ct.Defaults["rels"] != "application/vnd.openxmlformats-package.relationships+xml" ||
		ct.Overrides["/word/document.xml"] != "application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml" {
		t.Errorf("content types = %+v", ct)
	}
	rels, err := ParseRelationships(b, strings.NewReader(relsXML))
	if err != nil {
		t.Fatal(err)
	}
	if len(rels.Items) != 2 || rels.Items[0].External || !rels.Items[1].External {
		t.Errorf("relationships = %+v", rels.Items)
	}
	rels.Release()
	ct.Release()
	if got := b.Held(); got != 0 {
		t.Errorf("budget holds %d bytes", got)
	}
}

func TestControlPartsRejectAmbiguity(t *testing.T) {
	for name, input := range map[string]string{
		"duplicate default":   strings.Replace(typesXML, "</Types>", `<Default Extension="RELS" ContentType="application/xml"/></Types>`, 1),
		"duplicate override":  strings.Replace(typesXML, "</Types>", `<Override PartName="/word/document.xml" ContentType="application/xml"/></Types>`, 1),
		"traversal name":      strings.Replace(typesXML, "/word/document.xml", "/word/../secret.xml", 1),
		"foreign element":     strings.Replace(typesXML, "<Default", "<Unexpected", 1),
		"DTD":                 strings.Replace(typesXML, "<Types", `<!DOCTYPE Types [<!ENTITY x "secret">]><Types`, 1),
		"trailing root":       typesXML + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"duplicate namespace": strings.Replace(typesXML, `<Types xmlns="`, `<Types xmlns="`+contentTypesNS+`" xmlns="`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			b := testBudget()
			ct, err := ParseContentTypes(b, strings.NewReader(input))
			if err == nil {
				ct.Release()
				t.Fatal("accepted ambiguous control part")
			}
			if b.Held() != 0 {
				t.Errorf("budget holds %d bytes after failure", b.Held())
			}
		})
	}
	for name, input := range map[string]string{
		"duplicate ID": strings.Replace(relsXML, "</Relationships>", `<Relationship Id="rId1" Type="http://x/y" Target="other.xml"/></Relationships>`, 1),
		"bad mode":     strings.Replace(relsXML, `TargetMode="External"`, `TargetMode="Relative"`, 1),
		"nested":       strings.Replace(relsXML, "</Relationship", "<Nested/></Relationship", 1),
	} {
		t.Run(name, func(t *testing.T) {
			b := testBudget()
			rels, err := ParseRelationships(b, strings.NewReader(input))
			if err == nil {
				rels.Release()
				t.Fatal("accepted ambiguous relationships")
			}
			if b.Held() != 0 {
				t.Errorf("budget holds %d bytes after failure", b.Held())
			}
		})
	}
}

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

func TestControlPartReadError(t *testing.T) {
	want := errors.New("disk read failed")
	b := testBudget()
	_, err := ParseContentTypes(b, failingReader{want})
	if !errors.Is(err, want) {
		t.Errorf("ParseContentTypes = %v, want read error", err)
	}
	if b.Held() != 0 {
		t.Errorf("budget holds %d bytes", b.Held())
	}
}

func TestControlPartLimits(t *testing.T) {
	b := testBudget()
	_, err := ParseContentTypes(b, strings.NewReader(strings.Repeat(" ", maxXMLPartBytes+1)))
	if !errors.Is(err, format.ErrUnsupported) {
		t.Errorf("oversized XML = %v, want ErrUnsupported", err)
	}
	if b.Held() != 0 {
		t.Errorf("budget holds %d bytes", b.Held())
	}
	l := format.DefaultLimits
	l.Work = 1
	b = format.NewBudget(context.Background(), l)
	_, err = ParseContentTypes(b, io.LimitReader(strings.NewReader(typesXML), 5))
	if !errors.Is(err, format.ErrLimit) {
		t.Errorf("work-limited XML = %v, want ErrLimit", err)
	}
}
