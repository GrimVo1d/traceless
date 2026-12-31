<div align="center">

# ![traceless · Go · CLI · Offline · Privacy · MIT](docs/traceless.svg)

**See what your files reveal about you, then make them forget it.**

A fast metadata remover that rebuilds files from scratch,
so even data hidden where other tools don't look is gone.

</div>

---

A photo can carry your home's GPS coordinates. A screenshot can name your
phone. A PNG can carry anything after its last byte, and most viewers will
never show it. traceless finds all of it and removes it.

```console
$ traceless inspect photo.png
photo.png (PNG):
  ICC profile: Pixel 7 Pro camera (49 bytes)
  tEXt Author: Jane Doe
  ...
  EXIF Model: Pixel 7 Pro
  ...
  EXIF CameraOwnerName: Jane Doe
  EXIF BodySerialNumber: SN-1234567
  EXIF GPS position: 52.520000, 13.405000
  EXIF Thumbnail: 5120 bytes
  Modified: 2024-05-01 12:30:00 UTC
  prVt chunk: 16 bytes
  Trailing data: 14 bytes after IEND

$ traceless strip photo.png
photo.png -> photo.clean.png (PNG)

$ traceless verify photo.clean.png
photo.clean.png (PNG): clean
```

## What other tools miss

Metadata tools look for the fields they know. Data hidden anywhere else is
never shown, and often survives cleaning. Tested on PNG files with planted
secrets (exiftool 12.57):

| Hidden data | `exiftool` shows it | `exiftool -all=` removes it | traceless |
|:--|:--:|:--:|:--:|
| Author, comments, XMP, EXIF, timestamps, ICC profile | ✅ | ✅ | ✅ |
| Private, unknown chunks | ❌ | ❌ | ✅ |
| Data after the compressed image stream | ❌ | ❌ | ✅ |
| Extra image chunks, orphaned APNG frames | ❌ | ❌ | ✅ |
| Data after the end of the file | ⚠️ warning | ✅ | ✅ |
| Data appended to color chunks (gAMA, pHYs) | ❌ | ✅ | ✅ |

mat2 removes all of this too, but by re-rendering the image: 16-bit images
come out as 8-bit, and palette images as full RGBA. traceless keeps the
pixels, bit depth and color type exactly as they were.

## How it works

```mermaid
flowchart LR
    A[input file] --> B{format?}
    B -- unknown --> R[refuse]
    B -- PNG --> C[check every chunk:<br/>CRC, size, order, values]
    C --> D[keep only what<br/>viewers use]
    C --> E[decompress pixels,<br/>check, re-encode]
    D --> T[temp file]
    E --> T
    T --> V{verify}
    V -- clean --> O[output]
    V -- not clean --> R
```

- **Rebuild, don't filter.** Only the parts needed to display the image
  survive, and only with the exact size and position a viewer expects and
  values in their valid range.
- **Re-encoded pixels.** Data appended to the image stream, hidden in padding
  bits or in out-of-range palette indexes is removed, along with the original
  encoder's fingerprint.
- **Fail closed.** Unknown formats, broken files and unsupported features are
  errors, never "clean".
- **Verified output.** Every result is checked again before it is written,
  and a failed or cancelled run leaves no partial files.
- **Hostile input.** Every length and offset is bounds-checked, memory and
  decompression are capped, and the parsers are fuzzed.

## Getting started

Build it from the repository root with Go 1.27 or newer:

```sh
go build -o traceless ./cmd/traceless
```

| Command | Does |
|:--|:--|
| `traceless inspect FILE...` | list the metadata in each file |
| `traceless inspect -json FILE...` | the same, as JSON |
| `traceless set [flags] FILE...` | edit metadata in a new `NAME.set.EXT` copy |
| `traceless strip FILE...` | write `NAME.clean.EXT` next to each file |
| `traceless strip -o OUT FILE` | choose the output path |
| `traceless strip -inplace FILE...` | replace the originals |
| `traceless verify FILE...` | check that files are clean |

traceless never overwrites an existing file unless you pass `-inplace`.
Publishing a separate copy requires hard links on the destination volume.
If the volume lacks support, choose an output path on another volume with `-o`.

For supported Office files, the CLI asks about comments, tracked changes,
hidden text, hidden slides, speaker notes, hidden spreadsheet data and XLSX hyperlinks. For noninteractive runs, pass the applicable
flags to both `strip` and `verify`: `-comments delete|keep`,
`-notes delete|keep`, `-revisions accept|keep`, `-links delete|keep` and `-hidden delete|keep`. Keeping optional content
produces a `.partial` file and verification reports what was kept.

`verify` is strict: it passes only files that are exactly what `strip`
writes, since an encoder's free choices (compression, Huffman tables, chunk
and header layout) can hide data in a file that shows no metadata. A photo
straight from a camera fails it even after `inspect` comes back empty.

The EXIF orientation is kept, as a minimal EXIF block holding only that
tag, so rotated photos still display upright.

### Editing metadata

```sh
traceless set photo.jpg
traceless set --clear-empty slides.pptx
traceless set --author "Jane Doe" --title "Field notes" notes.pdf
traceless set --clear-empty --author= report.docx
traceless set --comment "Release 1" bundle.zip
```

Without field flags, the CLI asks about each editable field. Press Enter to
keep its current value. With `--clear-empty`, Enter deletes that field.
Field flags skip the prompts and affect only the named fields. For example,
`--clear-empty --author=` deletes the author and keeps the title. Skipping
every field writes no copy. Use `-o PATH` for a single input.

| Format | Field flags | Storage |
|:--|:--|:--|
| PNG | `--author`, `--title`, `--description`, `--keywords`, `--comment` | Text chunks, preserving localized variants |
| JPEG | Same as PNG | IPTC and JPEG comment markers |
| DOCX, PPTX, XLSX | `--author`, `--title`, `--subject`, `--description`, `--keywords` | Core properties |
| PDF | `--author`, `--title`, `--subject`, `--keywords` | Document information dictionary and existing catalog XMP |
| HEIC, MP4, MOV | Same as PNG | XMP only. EXIF and QuickTime tags stay unchanged. |
| ZIP | `--comment` | Archive comment only |

**Editing preserves other metadata.** Old values may remain in EXIF, XMP
or embedded files. Use `strip` for cleanup where supported. Editing limits
both input and output to 32 MiB and each value to 1,024 UTF-8 bytes.

## Formats

| Format | Status |
|:--|:--|
| PNG | ✅ supported |
| JPEG | ✅ baseline, extended and progressive |
| ZIP | ✅ archives of files traceless cleans, nested archives too |
| DOCX | Inspect reports document properties and flags partial results when cleanup is unavailable. Cleanup supports selected Word templates and Writer exports, mixed and inherited styles, nested tables and lists, sections, internal links, basic equations, selected PNG/JPEG layouts and threaded comments. See [DOCX scope](docs/office.md). |
| XLSX | `inspect` reports workbook properties and flags partial results. `strip` and `verify` support selected formulas, styles, tables, filters, charts, images and simple pivots. See [XLSX scope](#xlsx-workbooks). |
| PPTX | Local `inspect` reports core and custom properties, extended properties, classic comment and notes parts, external hyperlinks and findings in supported PNG/JPEG media. `strip` and `verify` rebuild supported Office-template decks with titles, text, lists, tables, pictures and hyperlinks. Speaker notes, classic comments and hidden slides have per-file choices. See [PPTX scope](docs/office.md#pptx-slide-decks). |
| PDF | Inspect and edit document properties, rebuild simple text pages or explicitly render pages as images. See [PDF scope](#pdf). |
| HEIC / HEIF | Selected HEVC stills. See [Media](#media). |
| MP4 / MOV | Selected single-video files with optional audio. See [Media](#media). |
| Other Office documents, audio | 🗺️ planned |

### XLSX workbooks

```sh
traceless inspect budget.xlsx
traceless strip -comments delete -links delete -hidden delete -o clean.xlsx budget.xlsx
traceless verify clean.xlsx
```

Omit the choice flags to answer prompts for each workbook. Use `keep` to
retain a category and pass the same flags to `verify` for a partial result.

- `-hidden delete` removes hidden and very hidden sheets and clears hidden
  rows and columns without shifting addresses. This includes filtered rows.
  Formula results can change. Cleanup refuses references to removed sheets
  and ambiguous combinations such as hidden data inside a table.
- `-comments keep` rebuilds classic notes with plain text and an anonymous
  author. `-links keep` supports local cell references and HTTP(S) links.
  Removing a link leaves its displayed cell text, which can itself be a URL.
- Cleanup preserves merged ranges, selected borders, alignment, date and
  currency formats, range names, ordinary and shared formulas, simple tables,
  value filters, comparison and expression rules, color scales and data bars.
- PNG and JPEG pictures are rebuilt. Bar, line and pie charts use local
  worksheet references. Chart styling and layout can change.
- Simple pivots support one row field and one aggregate over a local range.
  Stored records and old field values are discarded. The file requests a
  refresh on opening. Check the results in a spreadsheet application.

Review a copy before sharing. Formula and chart caches, view settings and print
settings are removed. Cell text, formulas, names, filter criteria and displayed
pivot results may contain personal data. Unsupported features include threaded
comments, complex pivot layouts, external workbooks, macros and protection.

### Media

All four commands for HEIC, MP4 and MOV require a local Docker Unix socket.
Build the worker once from the repository root. The build downloads packages
and uses only the `tools/media` directory. Each operation runs offline in a
disposable container with no host mounts. Input and output travel through
pipes. The worker uses temporary memory-backed storage.

```sh
docker build -t traceless-media tools/media
traceless inspect photo.heic
traceless set --title "Field notes" clip.mov
traceless strip photo.heic clip.mov video.mp4
traceless verify photo.clean.heic clip.clean.mov video.clean.mp4
```

- `inspect` includes technical fields even after cleanup. Use `verify` to
  check for a byte-identical rebuild with the same codec versions.
- `set` updates XMP Creator, Title, Description, Subject and UserComment.
  Native camera tags and GPS may still be present. Use `strip` for cleanup.
- `strip` requires a separate copy. It re-encodes decoded media and drops
  source metadata, thumbnails and nonessential codec side data. Keep the
  original. Copies can be much larger and some players may lack support
  for lossless HEVC, H.264 or ALAC.
- HEIC cleanup targets a single even-sized, 8-bit 4:2:0 image. It checks
  decoded planes and rebuilds supported color information. Unsupported
  profiles, alpha, depth and some tiled or transformed files are refused.
  Different HEVC decoders may display small pixel differences.
- Video cleanup targets unfragmented SDR with one supported video track
  and optional mono or stereo audio. It checks decoded frame hashes and
  timestamps and compares audio at 24-bit precision. Unsupported tracks,
  chapters, protected content and HDR are refused. Captions embedded
  in codec side data may be lost.
- Limits are 128 MiB per input and output (32 MiB for editing), 12
  megapixels per video frame and 40 megapixels per still. Container
  memory and runtime limits can reject files below those limits.

To run the local codec integration tests after building the worker, use
`TRACELESS_MEDIA_TEST=1 go test -count=1 ./internal/format/bmff`.

### PDF

```sh
traceless inspect report.pdf
traceless strip report.pdf
traceless verify report.clean.pdf
```

- `inspect` reads the active Info dictionary and common catalog XMP properties.
  It reports revision counts and indicators of attachments, annotations,
  forms, actions and layers. It does not list every historical value.
- `set` writes a single revision and updates corresponding properties in
  existing catalog XMP. Editing a multi-value property replaces the whole
  property, including translations. Other objects can still contain copies.
- `strip` keeps selectable text on simple pages using standard Type 1 fonts
  and supported text operators. It discards earlier revisions, metadata,
  attachments, actions, text notes and links. Check the copy before sharing.
  Cleanup does not redact document content or guarantee that every glyph is visible.
- `verify` requires a byte-for-byte match with a fresh rebuild, including
  for image-only pages produced by traceless.

For some text-only exports using embedded TrueType or Identity-H fonts,
`traceless strip --substitute-fonts report.pdf` reconstructs selectable
text with Helvetica. It requires simple one-to-one ToUnicode mappings
and WinAnsi characters. Font metrics and spacing can change. A document
can supply misleading character mappings, so compare the copy against
the original before sharing it. This option requires a separate copy.

For complex pages, explicitly choose an image-only copy. This loses text
selection, search, links, annotations and interactive features. On macOS builds with cgo, ordinary pages use a separate
CoreGraphics process with network and file writes disabled. This handles
embedded images and scanned pages without OCR. Forms and builds without
the macOS renderer use Poppler. For these cases build the Docker image
once from the repository root. The local Docker container receives
the PDF on standard input, with networking disabled and no host mounts.

```sh
docker build -t traceless-docxcheck tools/docxcheck
traceless strip --rasterize -o rendered.pdf report.pdf
traceless verify rendered.pdf
```

Rendering uses 144 dpi RGB, up to 12 megapixels per page. It cannot be
combined with `--inplace`. Poppler requires a local Docker Unix socket.
For static AcroForms, `--rasterize` preserves the stored appearance of text
fields, choices and buttons. **Visible answers remain readable** in the
image. Check the result against the original, especially if saved appearances
may be stale. Password fields, file selectors, hidden widgets, missing
appearances, dynamic XFA and forms mixed with other annotations are refused.
Both cleanup modes refuse signed or linearized files, unapplied redactions
and unsupported visual annotations.

The parser accepts classic tables, supported cross-reference and object
streams, and up to 64 linked revisions. Limits include 32 MiB per file
and 512 pages for cleanup. Encrypted files, hybrid indexes, nonzero
object generations and some compression methods are unsupported.
Rasterization also requires the input to pass structural checks.

## Limitations

- Animated PNG (APNG) and arithmetic-coded JPEG are refused for now.
- ICC color profiles for sRGB, Display P3 and Adobe RGB are replaced by
  canonical color information without the original profile's metadata.
  Images with an active profile whose colors cannot be reproduced (e.g.
  ProPhoto RGB) are refused rather than silently changing their appearance.
- ZIP archives are refused if they hold a file traceless can't clean, or
  use encryption, ZIP64 or names that are unsafe on Windows or macOS.
  Entry dates, permissions (except the execute bit), comments and macOS
  and Windows system files are removed.
- Office entries in ZIP archives use the same inspection and cleanup rules.
  A document that requires a decision must be processed separately.
  Probing a nested ZIP with a late Office manifest can require buffering
  the entire entry within the shared memory limit.
- JPEG image data is re-encoded losslessly with the standard Huffman tables:
  the pixels stay identical, but files that used optimized tables grow by
  about 5-10%. Progressive JPEGs come out as baseline ones.
- JPEG edge blocks that are partly outside the image keep their invisible
  part, since changing it would mean re-compressing the visible pixels.
- Values viewers need (PNG gamma and primaries, JPEG quantization tables
  and density) are range-checked but kept as they are.
- Data hidden in the pixel values themselves (steganography) is out of scope.
- `-inplace` writes a new file. The old data may stay on disk until the space
  is reused.

## Development

```sh
go test ./...
go test ./internal/core -run '^$' -bench BenchmarkCleanup -benchmem
sh tools/quality/check.sh
go test ./internal/format/png -run '^$' -fuzz FuzzHandler -fuzztime 60s
```

The local quality check runs vet, race tests, benchmarks, lint and DOCX
render comparisons. Docker is required for lint and rendering. The initial
tool builds can download dependencies. The checks run locally without
uploading documents. Benchmarks measure detection, cleanup and verification
in memory on repository fixtures.

Pure Go: the standard library plus golang.org/x/text, for Unicode
normalization of ZIP entry names.

## License

[MIT](LICENSE)
