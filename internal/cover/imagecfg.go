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
	"strings"

	// x/image provides the bounded WebP decoder used for the manual-confirmation
	// check. Without it a valid small WebP passes the header check but cannot be
	// fully decoded, so a real candidate would be rejected as truncated.
	_ "golang.org/x/image/webp"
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
		if err := validateImageComplete(data, format); err != nil {
			return "", 0, 0, err
		}
		return format, config.Width, config.Height, nil
	}
	if width, height, ok := webpConfig(data); ok {
		if err := validateImageComplete(data, "webp"); err != nil {
			return "", 0, 0, err
		}
		return "webp", width, height, nil
	}
	return "", 0, 0, errors.New("cover image cannot be decoded")
}

// maxFullDecodePixels bounds the manual-confirmation decode. A 2 MP RGBA frame
// is about 8 MB; larger images are only checked structurally so a page of
// confirmations cannot allocate several hundred megabytes at once.
const maxFullDecodePixels = 2_000_000

// ValidateCoverData is the stricter check used before a manual selection is
// saved. Besides the header, it proves the container is complete and, for a
// bounded image size, that the compressed stream decodes end to end. A
// dimension header alone must never make a truncated image selectable.
func ValidateCoverData(data []byte) (string, int, int, error) {
	format, width, height, err := decodeImageConfig(data)
	if err != nil {
		return "", 0, 0, err
	}
	if int64(width)*int64(height) <= maxFullDecodePixels {
		if _, _, decodeErr := image.Decode(bytes.NewReader(data)); decodeErr != nil {
			return "", 0, 0, errors.New("cover image is truncated")
		}
	}
	return format, width, height, nil
}

// validateImageComplete rejects a payload whose header is valid but whose body
// was cut off. image.DecodeConfig only reads the beginning, so without this a
// truncated response would be cached and served as a working cover.
func validateImageComplete(data []byte, format string) error {
	switch strings.ToLower(format) {
	case "jpeg":
		// Entropy-coded JPEG data cannot contain 0xFFD9: 0xFF is byte-stuffed,
		// so an end-of-image marker near the end is a reliable completeness
		// signal. A thumbnail's EOI is far from the end of a real photo.
		tail := data
		if len(tail) > 64 {
			tail = tail[len(tail)-64:]
		}
		if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 ||
			!bytes.Contains(tail, []byte{0xFF, 0xD9}) {
			return errors.New("cover image is truncated")
		}
	case "png":
		if !pngComplete(data) {
			return errors.New("cover image is truncated")
		}
	case "gif":
		if len(data) < 14 ||
			(string(data[0:6]) != "GIF87a" && string(data[0:6]) != "GIF89a") ||
			data[len(data)-1] != 0x3B {
			return errors.New("cover image is truncated")
		}
	case "webp":
		if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			return errors.New("cover image is truncated")
		}
		declared := int64(binary.LittleEndian.Uint32(data[4:8])) + 8
		if declared > int64(len(data)) {
			return errors.New("cover image is truncated")
		}
	default:
		return errors.New("cover image cannot be decoded")
	}
	return nil
}

func pngComplete(data []byte) bool {
	signature := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}
	if len(data) < 8 || !bytes.Equal(data[:8], signature) {
		return false
	}
	position := 8
	for position+12 <= len(data) {
		length := int(binary.BigEndian.Uint32(data[position : position+4]))
		if length < 0 || length > len(data)-position-12 {
			// A chunk that claims more bytes than the response contains is the
			// signature of a cut-off download.
			return false
		}
		chunkType := string(data[position+4 : position+8])
		position += 12 + length
		if chunkType == "IEND" {
			return position <= len(data)
		}
	}
	return false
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
