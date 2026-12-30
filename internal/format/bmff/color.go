package bmff

import (
	"traceless/internal/format/icc"
)

// Recognize only profiles inside the HEIF property container. Never copy
// client-supplied profile bytes into a cleaned image.
func profile(data []byte) []byte {
	for _, name := range []string{"meta", "iprp", "ipco", "colr"} {
		var found []byte
		for count := 0; len(data) > 0; count++ {
			kind, payload, rest, err := nextBox(data)
			if err != nil || count >= maxBoxes {
				return nil
			}
			if kind == name {
				if found != nil {
					return nil
				}
				found = payload
			}
			data = rest
		}
		data = found
		if name == "meta" {
			if len(data) < 4 {
				return nil
			}
			data = data[4:]
		}
	}
	if len(data) < 4 || len(data)-4 > icc.MaxSize || string(data[:4]) != "prof" && string(data[:4]) != "rICC" {
		return nil
	}
	space := icc.Identify(data[4:])
	if space == icc.SRGB {
		return []byte{}
	}
	return icc.Profile(space)
}
