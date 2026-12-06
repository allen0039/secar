package cover

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	// The standard decoders validate the formats the proxy advertises.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
)

// decodeImageConfig validates an image header and returns its format and
// intrinsic size. WebP is not in the standard library, but it is common on the
// sites this catalogue imports from and browsers render it natively, so its
// header is parsed here instead of rejecting an otherwise usable cover.
func decodeImageConfig(data []byte) (string, int, int, error) {
	if len(data) == 0 {
		return "", 0, 0, errors.New("cover image is empty")
	}
	if config, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		return format, config.Width, config.Height, nil
	}
	if width, height, ok := webpConfig(data); ok {
		return "webp", width, height, nil
	}
	return "", 0, 0, errors.New("cover image cannot be decoded")
}

// webpConfig reads the dimensions of a RIFF/WebP container. Only the header is
// inspected; the original bytes are served to the browser, which does the
// actual WebP decoding.
func webpConfig(data []byte) (int, int, bool) {
	if len(data) < 20 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	chunk := string(data[12:16])
	payload := data[20:]
	switch chunk {
	case "VP8 ":
		// Lossy: a 3-byte frame tag, the 0x9d 0x01 0x2a start code, then
		// 14-bit width and height.
		if len(payload) < 10 || payload[3] != 0x9d || payload[4] != 0x01 || payload[5] != 0x2a {
			return 0, 0, false
		}
		width := int(binary.LittleEndian.Uint16(payload[6:8]) & 0x3fff)
		height := int(binary.LittleEndian.Uint16(payload[8:10]) & 0x3fff)
		return width, height, width > 0 && height > 0
	case "VP8L":
		// Lossless: signature 0x2f then 14-bit width-1 and height-1 packed
		// across four bytes.
		if len(payload) < 5 || payload[0] != 0x2f {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(payload[1:5])
		width := int(bits&0x3fff) + 1
		height := int((bits>>14)&0x3fff) + 1
		return width, height, true
	case "VP8X":
		// Extended: 24-bit canvas width-1 and height-1 after flags/reserved.
		if len(payload) < 10 {
			return 0, 0, false
		}
		width := int(uint32(payload[4])|uint32(payload[5])<<8|uint32(payload[6])<<16) + 1
		height := int(uint32(payload[7])|uint32(payload[8])<<8|uint32(payload[9])<<16) + 1
		return width, height, true
	default:
		return 0, 0, false
	}
}
