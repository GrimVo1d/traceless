package office

import (
	"bytes"
	"context"
	"testing"

	"traceless/internal/format"
)

func FuzzControlParts(f *testing.F) {
	f.Add([]byte(typesXML))
	f.Add([]byte(relsXML))
	f.Add([]byte(`<!DOCTYPE Types [<!ENTITY x "secret">]><Types/>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, parse := range []func(*format.Budget, *bytes.Reader) (func(), error){
			func(b *format.Budget, r *bytes.Reader) (func(), error) {
				ct, err := ParseContentTypes(b, r)
				if err != nil {
					return nil, err
				}
				return ct.Release, nil
			},
			func(b *format.Budget, r *bytes.Reader) (func(), error) {
				rels, err := ParseRelationships(b, r)
				if err != nil {
					return nil, err
				}
				return rels.Release, nil
			},
		} {
			limits := format.DefaultLimits
			limits.Memory = 16 << 20
			limits.Work = 8 << 20
			b := format.NewBudget(context.Background(), limits)
			release, _ := parse(b, bytes.NewReader(data))
			if release != nil {
				release()
			}
			if held := b.Held(); held != 0 {
				t.Fatalf("parser holds %d bytes after return", held)
			}
		}
	})
}
