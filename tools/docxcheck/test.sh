#!/bin/sh
# Run from the repository root. The fixture and stripped output are mounted
# read-only. Rendering runs without network access.
set -eu
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go build -o "$work/traceless" ./cmd/traceless
docker build -q -t traceless-docxcheck tools/docxcheck
for fixture in writer-text writer-preformatted writer-mixed word-report word-mixed word-default word-inherited word-layout word-lists word-advanced word-sections word-pictures; do
    original="$PWD/internal/format/office/testdata/$fixture.docx"
    clean="$work/$fixture.clean.docx"
    again="$work/$fixture.again.docx"
    "$work/traceless" strip -o "$clean" "$original"
    "$work/traceless" verify "$clean"
    "$work/traceless" strip -o "$again" "$clean"
    cmp "$clean" "$again"
    # The unprivileged container user needs access to this single bind mount.
    chmod 644 "$clean"
    docker run --rm --network none --tmpfs /tmp:rw,size=384m,mode=1777 \
        -v "$original:/original.docx:ro" -v "$clean:/clean.docx:ro" \
        -v "$PWD/tools/docxcheck/check.sh:/check.sh:ro" \
        traceless-docxcheck sh /check.sh
done
