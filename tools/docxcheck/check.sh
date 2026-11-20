#!/bin/sh
# Run inside traceless-docxcheck with /original.docx and /clean.docx mounted read-only.
set -eu
cd /tmp
libreoffice --headless --convert-to pdf --outdir /tmp /original.docx /clean.docx
for name in original clean; do
    pdftotext -layout "$name.pdf" "$name.txt"
    pdftoppm -r 144 "$name.pdf" "$name"
done
cmp original.txt clean.txt
test -s original.txt
for page in original-*.ppm; do
    cmp "$page" "clean-${page#original-}"
done
for page in clean-*.ppm; do
    test -f "original-${page#clean-}"
done
