package zip

import (
	"bytes"
	"encoding/binary"
	"io"

	"traceless/internal/format"
)

// HasOPCManifest looks for the reserved OPC part in a seekable ZIP. The
// result only selects a parser. The streaming walker validates every header
// again, and refuses an OPC manifest in generic archive mode.
func HasOPCManifest(b *format.Budget, r io.ReaderAt, size int64) (bool, error) {
	const endSize = 22
	const manifest = "[Content_Types].xml"
	if size < endSize {
		return false, nil
	}
	n := min(size, endSize+65535)
	if err := b.Hold(n); err != nil {
		return false, err
	}
	defer b.Release(n)
	tail := make([]byte, n)
	if _, err := r.ReadAt(tail, size-n); err != nil {
		return false, err
	}
	i := bytes.LastIndex(tail, []byte("PK\x05\x06"))
	if i < 0 || len(tail)-i < endSize {
		return false, nil
	}
	end := tail[i:]
	order := binary.LittleEndian
	count := int(order.Uint16(end[10:]))
	pos := int64(order.Uint32(end[16:]))
	limit := size - n + int64(i)
	var record [46]byte
	var name [len(manifest)]byte
	for range count {
		if err := b.Work(1); err != nil {
			return false, err
		}
		if pos > limit-int64(len(record)) {
			return false, nil
		}
		if _, err := r.ReadAt(record[:], pos); err != nil {
			return false, err
		}
		if !bytes.HasPrefix(record[:], []byte("PK\x01\x02")) {
			return false, nil
		}
		pos += int64(len(record))
		length := int64(order.Uint16(record[28:]))
		if length == int64(len(name)) && pos <= limit-length {
			if _, err := r.ReadAt(name[:], pos); err != nil {
				return false, err
			}
			if string(name[:]) == manifest {
				return true, nil
			}
		}
		pos += length + int64(order.Uint16(record[30:])) + int64(order.Uint16(record[32:]))
	}
	return false, nil
}
