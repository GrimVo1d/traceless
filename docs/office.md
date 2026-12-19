# Office package design

## Current implementation

DOCX inspection reports core properties such as creator, last editor and
timestamps, extended properties and scalar custom properties. When the
package graph is valid but cleanup cannot reproduce the layout, the first
field identifies a partial inspection. This report covers property values,
review markup, external hyperlinks, additional XML parts and metadata from
supported embedded images. It does not certify that a document is clean.
Malformed XML, invalid relationships, unknown package types and exceeded
resource limits still cause errors.

The stock python-docx template supports Normal, Title, Subtitle and
Heading 1–9 paragraphs, Body Text, No Spacing, Quote, Strong and Emphasis,
List Number and List Bullet styles 1–3, Header and Footer styles,
direct formatting, Table Normal and Table Grid. The handler recognizes the exact default
styles, theme, font table and settings, emits reduced styles and settings,
and drops the stock preview, empty bibliography and editing history.
Custom templates can require a partial inspection. The separate Writer
path has its own restrictions below.

A limited Google Docs export profile supports blank documents and simple
text paragraphs. The theme, styles, settings, Arial font table and empty
numbering definitions must match the recognized defaults. The handler
validates the document separately and rebuilds its effective formatting.
Other exports go through the general parsers and may only support inspection.

The DOCX handler validates the ZIP/OPC package and document properties
before writing output. It rebuilds text and basic direct formatting, keeps
external hyperlinks after reporting them, rebuilds headers and footers
with text and page counters, and removes package properties and editing
session IDs. It canonicalizes
redundant text/run boundaries and refuses invisible format characters, tiny
text, and low-contrast explicit colors. Strip, Inspect, Verify, fixtures, and
fuzz tests exist for this subset.

For simple named styles, the handler flattens paragraph and character
properties into direct formatting. Derived styles can override alignment,
color, underline and size. Paragraph spacing inherits individual attributes.
Direct formatting takes precedence. Cyclic references, missing or duplicate
style names and overlapping inherited toggles prevent cleanup.

Tables can combine horizontal grid spans and vertical merges. Cell widths
must agree with the grid. Each continuation must match the span above and
contain one empty paragraph. A document can nest tables up to eight levels
including the outer table. A cell must end with a paragraph. Table and cell
borders support single, double, dotted and dashed lines. Light solid fills
are supported. Explicit text colors must retain a contrast ratio of at
least 4.5 against the cell background.

Explicit lists support up to nine contiguous levels with decimal, letter,
Roman or bullet markers. The handler remaps IDs, retains the levels needed
by referenced counters, and rejects custom labels and overrides. The fixed
template uses its own reduced style and numbering definitions.

Paragraph section breaks can select different default headers and footers.
The handler renames up to 64 referenced page parts in first-use order.
First-page and even-page variants remain unsupported.

Static tables of contents can link to non-overlapping bookmarks in the body.
The handler assigns neutral names to up to 512 targets and refuses dangling
links. It does not evaluate or refresh dynamic TOC fields.

Inline Office Math supports visible unformatted text, fractions, superscripts
and subscripts. Hidden arguments, custom math properties and unsupported
operators prevent cleanup.

In default headers and footers, simple fields and a fixed sequence of
unformatted field runs can display `PAGE` and `NUMPAGES`. The handler replaces
numeric caches with 1. Readers that never recalculate fields may display
that placeholder. Other field commands are refused.

Footnotes with a label and paragraphs are rebuilt in reference order.
Footnotes and comments can use bold, italics, underline, color and size
within the same limits as body text. Custom footnote separators are refused.

The body can contain inline rectangular pictures and floating pictures
aligned left, center or right in the column with square or top-and-bottom
wrapping. The anchor requires zero vertical offset and explicit page
dimensions and margins. The picture and its wrap distances must fit the
printable area. Arbitrary offsets and behind-text anchors are refused.
PNG and JPEG pictures are rebuilt and
verified by the corresponding image handler. Cleaned bytes determine each
media part name. Picture names, source filenames, titles and descriptions
are removed. Crops, transforms other than the supported unscaled rectangle,
and pictures smaller than 12 points in either dimension are refused.
Widths, heights and other supported layout values remain visible properties.

The CLI detects supported hidden runs, tracked text insertions and deletions,
formatting revisions and review comments. Hidden text, revisions and comments
each have a separate per-file choice. Word authors,
dates and source IDs are removed even when the user keeps the annotation.
Replies in commentsExtended are linked by regenerated paragraph IDs.
Only the root comment has a document anchor. Cycles, missing parents,
overlapping ranges, hidden comment text and other collaboration parts
prevent cleanup. The handler accepts or keeps supported paragraph and run
formatting snapshots. Moves and hidden drawings remain unsupported. Top-level DOCX
detection checks the ZIP directory for a late manifest. The package walker
validates all ZIP entries before allowing output.

For Writer exports and compatible Word documents with explicit document
defaults, the handler resolves paragraph styles, including the default
paragraph style when declared. A uniform layout becomes document defaults.
Mixed layouts use up to 64 distinct sets of effective properties with
generated IDs in first-use order. The output contains only active font
records with recognized substitution hints. Unsupported text shaping,
conflicting font mappings and mixed hyphenation policies prevent cleanup.

The handler removes recognized Word document, paragraph, row and drawing
IDs, proofing markers and cached page breaks. Ignorable namespace declarations
do not permit arbitrary extension elements. It also drops zoom, proofing
status, unused tab stops and
inactive proofing locales. It keeps a settings part when one was present,
even if all its values were removed. Its presence affects how Writer
calculates paragraph spacing.

Run `sh tools/docxcheck/test.sh` from the repository root. The script checks
twelve synthetic DOCX fixtures, including multi-page reports, mixed styles,
inherited spacing, nested tables, borders, shading, merged cells, page fields,
floating images, linked contents, equations, lists and sections. It verifies each output and
compares the bytes after a second cleanup. LibreOffice and Poppler in Docker
compare extracted text and every page at 144 DPI. This checks layout in
LibreOffice. Rendering in Microsoft Word needs separate validation.

Run `go test ./internal/format/office -run '^$' -bench WordStrip -benchmem`
to measure cleanup time and allocations for the sections, pictures and
threaded review fixtures.

## Scope

DOCX and PPTX share the Office package layer. XLSX is planned. A filename suffix never decides the format. The ZIP walker reads the
archive once and identifies an Office package from its content types and
package relationships. A package that cannot be identified or validated is
refused; it is never treated as a clean ordinary ZIP.

The first DOCX handler must support the parts needed for ordinary documents,
including their images, styles, numbering, headers, footers, footnotes and
relationships. It must refuse any part or XML feature it cannot inspect and
rebuild. Macro, OLE, digital-signature and unknown extension parts are refused
until a specific handler can account for them. Nested media use the existing
core format handlers and the same budget.

## Package boundary

Keep the existing ZIP parser as the sole archive walker. It already checks
that local headers, decompressed data and the central directory agree. Add a
part-policy seam to that walker; the Office package layer uses it to choose
the parser for each part and validate package-wide references. Do not pass
the archive to a second ZIP reader with potentially different boundaries.

The package layer validates `[Content_Types].xml` and every `.rels` part,
resolves targets as package paths, checks that each internal target exists and
has the declared content type, and rejects duplicate or ambiguous names.
Directory ZIP entries are refused in an Office package; their names do not
represent OPC parts and would otherwise survive without part validation.
Package validation still reads control parts after the inspection report
reaches its field limit.
It must process relationships rather than assume that the main document lives
at `word/document.xml`. External relationships remain only when their use is
understood, and Inspect reports their targets. The package's relationship
graph is rebuilt from the parts that survive stripping, with stable IDs and
no dangling targets. The output's content types are rebuilt from those same
parts.

Canonical XML serializers for content types and relationship tables are
available, but they must run only after the full package graph and all part
cleanup decisions are known. The control-part handler still refuses Strip
and Verify: writing an early table would preserve unused declarations or
relationships to content removed later.
The serializers derive content type declarations from surviving parts and
require stable relationship IDs, order, and absolute internal targets. The
document XML builder must remap every reference to a relationship ID before
those tables can be written.
The relationship planner normalizes target paths, merges duplicate edges,
assigns stable IDs and returns the old-to-new ID map for that XML rewrite.
A budget-charged Word relationship-attribute helper currently understands external
hyperlinks, internal header/footer references and embedded PNG/JPEG images;
it refuses unknown relationship-bearing elements and missing or wrong-type
targets. It is not a document XML handler: the owning part still needs its
own token-size, element and attribute rules before this helper can be used
for output.

Page size and margins are kept for layout fidelity after range checks,
printable-area validation and decimal normalization. Their low twip digits remain a
residual metadata channel; narrowing them to presets would alter documents
whose line and page breaks depend on exact geometry. A redundant portrait
orientation attribute is omitted. A no-grid document-grid pitch and the
single-column spacing record are dropped because they have no effect in the
supported layout subset.

XML is parsed with depth, attribute, text, part-size and work limits. Each
supported part has its own allowlist of elements and attributes that affect
document content or rendering. Unknown markup and alternate-content branches
are refused until their effective view can be established. Comments,
processing instructions, unused namespaces and ignorable payloads do not
survive merely because they are well-formed XML. Every emitted XML part is
serialized from parsed values so Strip has one canonical output and Verify
can check its fixed point.

## Cleanup choices

The core receives explicit per-file decisions for comments, tracked changes
and hidden content. The CLI inspects a file before stripping, then asks once
per content type found in that file. An empty answer asks again. When stdin
is not a terminal, a file needing a decision is refused unless an explicit
flag supplies it. Multiple files do not share an inferred answer.

Deleting comments removes their text, authors and dates, anchors, related
parts and relationships. Accepting revisions leaves the final accepted
document state and removes deleted text and revision history. Hidden content
is kept unless the user chooses to delete it; deletion is refused when the
visible document cannot be kept working. External links are kept and
reported; their deletion is left to the user.

The user may choose to keep any optional content and still clean the rest.
Such output uses `.partial` rather than `.clean`. Verify requires the same
explicit keep/delete choices and reports retained content even when the
canonical check succeeds. In-place stripping cannot express a `.partial`
filename, so its result must be identified as partial in the CLI output.

## Verification and limits

Strip, Inspect and Verify share the package walker and part parsers. Strip's
output must pass Verify under the same choices, Inspect must report no
unrequested removals, and stripping twice under the same choices must write
identical bytes. Each nested image or other media part uses its own handler's
Strip and Verify. A failed output check prevents publication of the file.

Part names, content types, relationship IDs and targets, XML nesting, total
parts, decompressed bytes, memory held, work and output all need explicit
limits charged to the shared `format.Budget`. Parsing must never allocate
from an unchecked XML or ZIP length. The package walker must not retain the
whole archive merely to resolve a later relationship; bounded per-part data
and reference records are held only where the format requires them.

## Implementation order

1. Add the part-policy seam to the ZIP walker without changing ordinary ZIP
   behavior, and test that unknown entries still fail closed.
2. Identify and validate DOCX package content types and relationships.
3. Rebuild the supported DOCX XML parts and nested media; add cleanup choices
   and CLI prompts as soon as the first optional content is supported.
4. Add synthetic metadata fixtures, malformed and bomb cases, golden output,
   a fuzzer, and a DOCX openability check in Docker.
5. Run the security reviewer and leak checker, then `make lint` and
   `make race` before calling the handler complete.

The package and relationship rules follow [ECMA-376 Part 2](https://ecma-international.org/publications-and-standards/standards/ecma-376/).
The [Microsoft WordprocessingML structure guide](https://learn.microsoft.com/en-us/office/open-xml/word/structure-of-a-wordprocessingml-document)
describes the document parts that the DOCX handler must account for.

## PPTX slide decks

The Office-template handler accepts up to 256 ordered slides with the
standard title, title-and-content and blank layouts from the python-pptx
default Office template. It checks the complete master, theme, layout and
table-style parts against their known bytes. The physical slide presets
are 10 by 7.5 inches and 13⅓ by 7.5 inches. Typical supported content
includes multiple paragraphs, nested list levels
from the layout, bold and italic runs, explicit text sizes, external
hyperlinks, rectangular tables and uncropped PNG/JPEG pictures.

The builder remaps slide, shape and relationship IDs, removes source names,
drops document properties, the preview and recognized printer settings,
and rebuilds each referenced image with the same handlers used for
standalone files. Used link targets remain visible in the inspection report.
Slide order, text, box geometry, table widths and heights, image pixels and
rendered formatting are content. Geometry retains its low coordinate bits.
Unrecognized themes, masters, transitions, animation, overlapping or
off-slide shapes, unsupported scripts or styles and uninspectable package
parts prevent cleanup. These limits apply to files saved by any editor.

The CLI asks separately about speaker notes, classic comments and hidden
slides. Noninteractive calls can pass `-notes delete|keep`,
`-comments delete|keep`, and `-hidden delete|keep`. Kept comments use an
anonymous author and discard authors' names, initials and timestamps.
Keeping review content gives a partial result and verification asks for
the same choices. Deleting a hidden slide with attached review content
or deleting every slide is refused.

The test decks in `internal/format/office/testdata/office-deck.pptx` and
`office-review.pptx` cover an ordinary three-slide presentation and its
annotated variant. Pixel and text comparisons use LibreOffice Impress.
Native Microsoft PowerPoint rendering has not been verified.

### Single-slide Impress layout

The separate Impress path accepts one slide with one visible line of printable ASCII in the
18-point DejaVu Sans text box from the bundled Impress layout. The box may
move or resize within the slide if the full line fits. Its position and
size are visible layout properties and survive cleanup.

The layout reference in `internal/format/office/impress-blank.pptx` comes
from a synthetic LibreOffice Impress 7.4.7.2 export. It contains fixed master,
theme, layout, presentation and relationship parts. Its package properties
were removed, its shape IDs normalized and its sample text replaced with
a placeholder. Input must match those fixed parts. The cleaner builds
the slide from the reference, normalized coordinates and escaped text.
It removes supported document properties, shape names, descriptions, titles,
source IDs, XML comments on the slide and ZIP metadata. The full rebuilt
package must pass byte-for-byte verification. Notes, comments, images,
other masters and additional slides currently prevent cleanup.

The end-to-end fixture is `internal/format/office/testdata/impress-text.pptx`.
