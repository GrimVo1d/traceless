package pdf

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"strconv"

	"traceless/internal/format"
)

// Limit each RGB page to 12 megapixels and all pages to maxExpanded.
const maxPixels = 12_000_000

func imageProgram(width, height string) string {
	return "q " + width + " 0 0 " + height + " 0 0 cm /Im Do Q\n"
}

func points(n int) string { return strconv.FormatFloat(float64(n)/2, 'f', -1, 64) }

func (w *builder) image(width, height int, pixels []byte) error {
	var out bytes.Buffer
	enc := zlib.NewWriter(&out)
	if _, err := enc.Write(pixels); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	attrs := fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode", width, height)
	id := w.add(streamBody(attrs, out.Bytes()))
	a, b := points(width), points(height)
	return w.page("0 0 "+a+" "+b, fmt.Sprintf("/XObject << /Im %d 0 R >>", id), []byte(imageProgram(a, b)))
}

func (w *builder) readImages(b *format.Budget, r io.Reader, count int) error {
	src := bufio.NewReader(r)
	total := 0
	for range count {
		magic, err := src.ReadSlice('\n')
		if err != nil || string(magic) != "P6\n" {
			return malformed("renderer did not produce RGB")
		}
		dims, err := src.ReadSlice('\n')
		if err != nil {
			return malformed("missing image dimensions")
		}
		var width, height int
		if _, err = fmt.Sscanf(string(dims), "%d %d", &width, &height); err != nil || width < 1 || height < 1 || width > maxPixels/height || width > 2*maxPoints || height > 2*maxPoints {
			return format.ErrLimit
		}
		size := width * height * 3
		total += size
		if total > maxExpanded {
			return format.ErrLimit
		}
		if err = b.Work(int64(size)); err != nil {
			return err
		}
		scale, err := src.ReadSlice('\n')
		if err != nil || string(scale) != "255\n" {
			return malformed("invalid RGB depth")
		}
		pixels := make([]byte, size)
		if _, err = io.ReadFull(src, pixels); err != nil {
			return malformed("incomplete rendered page")
		}
		if err = w.image(width, height, pixels); err != nil {
			return err
		}
	}
	if _, err := src.ReadByte(); err != io.EOF {
		return malformed("extra rendered pages")
	}
	return nil
}

func (d *document) rebuildImage(w *builder, p page, box, a, b string) error {
	image := d.objects[p.resources.dict["XObject"].dict["Im"].ref]
	m := image.dict
	width, height := m["Width"].unsigned(), m["Height"].unsigned()
	if width <= 0 || height <= 0 || width > maxPixels/height || a != points(width) || b != points(height) || box != "0 0 "+a+" "+b {
		return unsupported("image dimensions")
	}
	if len(m) != 8 || m["Type"].text != "XObject" || m["Subtype"].text != "Image" || m["ColorSpace"].text != "DeviceRGB" || m["BitsPerComponent"].unsigned() != 8 || m["Filter"].text != "FlateDecode" {
		return unsupported("image encoding")
	}
	size := width * height * 3
	pixels, err := d.decode(image, size)
	if err != nil {
		return err
	}
	if len(pixels) != size {
		return malformed("short page image")
	}
	return w.image(width, height, pixels)
}
