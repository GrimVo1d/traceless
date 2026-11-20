package office

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"traceless/internal/format"
)

func TestPlanRelationshipsCanonicalizesAliasesAndIDs(t *testing.T) {
	image := officeRelationshipPrefix + "image"
	hyperlink := officeRelationshipPrefix + "hyperlink"
	first := []Relationship{
		{ID: "camera", Type: image, Target: "media/a.png"},
		{ID: "secret", Type: image, Target: "x/../media/a.png"},
		{ID: "link77", Type: hyperlink, Target: "https://example.org/?a=1&b=2", External: true},
	}
	second := []Relationship{
		{ID: "rId900", Type: image, Target: "/word/media/a.png"},
		{ID: "rId13", Type: hyperlink, Target: "https://example.org/?a=1&b=2", External: true},
	}
	var outputs [2][]byte
	for i, input := range [][]Relationship{first, second} {
		b := testBudget()
		plan, err := planRelationships(b, "/word/document.xml", input)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Items) != 2 || plan.IDs[input[0].ID] == "" {
			t.Errorf("plan = %+v", plan)
		}
		if i == 0 && plan.IDs["camera"] != plan.IDs["secret"] {
			t.Errorf("duplicate edges have different IDs: %v", plan.IDs)
		}
		if i == 0 && (plan.IDs["link77"] != "rId1" || plan.IDs["camera"] != "rId2") {
			t.Errorf("ID mapping is not in canonical edge order: %v", plan.IDs)
		}
		var out bytes.Buffer
		if err := plan.Write(&out); err != nil {
			t.Fatal(err)
		}
		outputs[i] = out.Bytes()
		plan.Release()
		if b.Held() != 0 {
			t.Errorf("plan holds %d bytes after Release", b.Held())
		}
	}
	if !bytes.Equal(outputs[0], outputs[1]) {
		t.Errorf("equivalent graphs differ:\n%s\n%s", outputs[0], outputs[1])
	}
}

func TestPlanRelationshipsRejectsBadInputAndLimits(t *testing.T) {
	for name, input := range map[string][]Relationship{
		"duplicate ID": {
			{ID: "same", Type: officeRelationshipPrefix + "image", Target: "media/a.png"},
			{ID: "same", Type: officeRelationshipPrefix + "image", Target: "media/b.png"},
		},
		"escaping target": {{ID: "rId1", Type: officeRelationshipPrefix + "image", Target: "../../secret.png"}},
	} {
		t.Run(name, func(t *testing.T) {
			b := testBudget()
			if plan, err := planRelationships(b, "/word/document.xml", input); err == nil {
				plan.Release()
				t.Error("accepted malformed relationship plan")
			}
			if b.Held() != 0 {
				t.Errorf("failed plan holds %d bytes", b.Held())
			}
		})
	}
	l := format.DefaultLimits
	l.Memory = 1
	b := format.NewBudget(context.Background(), l)
	_, err := planRelationships(b, "/word/document.xml", []Relationship{{ID: "rId1", Type: officeRelationshipPrefix + "image", Target: "media/a.png"}})
	if !errors.Is(err, format.ErrLimit) || b.Held() != 0 {
		t.Errorf("memory-limited plan = %v, held %d", err, b.Held())
	}
}

func TestPlanRelationshipsRootSource(t *testing.T) {
	b := testBudget()
	plan, err := planRelationships(b, "/", []Relationship{
		{ID: "main", Type: officeDocumentRelationship, Target: "word/document.xml"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Items) != 1 || plan.Items[0].Target != "/word/document.xml" || plan.IDs["main"] != "rId1" {
		t.Errorf("root relationship plan = %+v", plan)
	}
	plan.Release()
	if b.Held() != 0 {
		t.Errorf("root plan holds %d bytes", b.Held())
	}
}
