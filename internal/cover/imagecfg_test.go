package cover

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	source := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			source.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 90, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, source); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	source := image.NewRGBA(image.Rect(0, 0, width, height))
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, source, nil); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testGIF(t *testing.T, width, height int) []byte {
	t.Helper()
	source := image.NewPaletted(image.Rect(0, 0, width, height), color.Palette{
		color.RGBA{A: 255}, color.RGBA{R: 200, A: 255},
	})
	var buffer bytes.Buffer
	if err := gif.Encode(&buffer, source, nil); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestDecodeImageConfigRejectsTruncatedBodies(t *testing.T) {
	pngData := testPNG(t, 32, 48)
	jpegData := testJPEG(t, 32, 48)
	gifData := testGIF(t, 32, 48)
	// A RIFF/WebP header whose declared file size is larger than the body.
	webp := make([]byte, 30)
	copy(webp[0:4], "RIFF")
	binary.LittleEndian.PutUint32(webp[4:8], 200)
	copy(webp[8:12], "WEBP")
	copy(webp[12:16], "VP8 ")
	copy(webp[23:26], []byte{0x9d, 0x01, 0x2a})
	binary.LittleEndian.PutUint16(webp[26:28], 32)
	binary.LittleEndian.PutUint16(webp[28:30], 48)

	cases := map[string][]byte{
		// 33 bytes is exactly the PNG signature plus a complete IHDR chunk:
		// the dimension header parses, but the body is gone.
		"png":  pngData[:33],
		"jpeg": jpegData[:len(jpegData)-2],
		"gif":  gifData[:len(gifData)-1],
		"webp": webp,
	}
	for format, data := range cases {
		if _, _, _, err := decodeImageConfig(data); err == nil {
			t.Fatalf("%s with a valid header and truncated body was accepted", format)
		}
	}
}

func TestValidateCoverDataDecodesSmallImagesEndToEnd(t *testing.T) {
	data := testPNG(t, 40, 40)
	// Flip one byte inside the first IDAT chunk. The container structure stays
	// complete, so only a full decode can notice the corrupt stream.
	position := 8
	for position+12 <= len(data) {
		length := int(binary.BigEndian.Uint32(data[position : position+4]))
		if string(data[position+4:position+8]) == "IDAT" && length > 4 {
			data[position+8+length/2] ^= 0xFF
			break
		}
		position += 12 + length
	}
	if _, _, _, err := decodeImageConfig(data); err != nil {
		t.Fatalf("header-only validation should accept the complete container: %v", err)
	}
	if _, _, _, err := ValidateCoverData(data); err == nil {
		t.Fatal("manual confirmation accepted a corrupt compressed stream")
	}
}

// testWebP is a complete 4x6 lossless WebP produced by cwebp. It is embedded
// because x/image provides a decoder only; the fixture is what proves the
// manual-confirmation path accepts a real WebP rather than only its header.
func testWebP(t *testing.T) []byte {
	t.Helper()
	const encoded = "UklGRioAAABXRUJQVlA4TB0AAAAvA0ABALkKRPQ/dhHR/4BAIAlnf8oRhmfwIikpFgA="
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestValidateCoverDataAcceptsAValidWebP(t *testing.T) {
	data := testWebP(t)
	format, width, height, err := decodeImageConfig(data)
	if err != nil {
		t.Fatalf("header validation rejected a valid WebP: %v", err)
	}
	if format != "webp" || width != 4 || height != 6 {
		t.Fatalf("WebP header = %s %dx%d", format, width, height)
	}
	format, width, height, err = ValidateCoverData(data)
	if err != nil {
		t.Fatalf("manual confirmation rejected a valid WebP: %v", err)
	}
	if format != "webp" || width != 4 || height != 6 {
		t.Fatalf("validated WebP = %s %dx%d", format, width, height)
	}
}

func TestValidateCoverDataRejectsCorruptWebP(t *testing.T) {
	data := testWebP(t)
	for index := 25; index < len(data); index++ {
		data[index] = 0xFF
	}
	// The RIFF container and VP8L header are intact, so only the bounded full
	// decode can tell that the compressed stream is not usable.
	if _, _, _, err := decodeImageConfig(data); err != nil {
		t.Fatalf("header-only validation should accept the complete container: %v", err)
	}
	if _, _, _, err := ValidateCoverData(data); err == nil {
		t.Fatal("manual confirmation accepted a corrupt WebP stream")
	}
}
