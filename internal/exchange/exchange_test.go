package exchange

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/base64"
	"fmt"
	"hash/crc32"
	"os"
	"strings"
	"testing"

	"mgb-light/internal/domain"
)

func TestEncodeDecode(t *testing.T) {
	bundle := &domain.ExchangeBundle{
		Format: domain.ExchangeFormat,
		Movies: []domain.Movie{{ID: "movie_1", Title: "Test"}},
		Resources: []domain.ExchangeResource{{
			Resource: domain.Resource{ID: "resource_1", SourceID: "momo", AssetType: "magnet"},
			URI:      "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		}},
	}
	var buffer bytes.Buffer
	if err := Encode(&buffer, bundle); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(&buffer)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Resources) != 1 || decoded.Resources[0].URI == "" {
		t.Fatalf("unexpected bundle: %+v", decoded)
	}
}

func TestArchiveRejectsExpandedSizeBomb(t *testing.T) {
	var compressed bytes.Buffer
	deflater, err := flate.NewWriter(&compressed, flate.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	zeros := make([]byte, 1<<20)
	checksum := crc32.NewIEEE()
	for index := 0; index < int(MaxArchiveFile/(1<<20)); index++ {
		if _, err := deflater.Write(zeros); err != nil {
			t.Fatal(err)
		}
		if _, err := checksum.Write(zeros); err != nil {
			t.Fatal(err)
		}
	}
	if err := deflater.Close(); err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	zipWriter := zip.NewWriter(&buffer)
	for index := 0; index <= MaxArchiveExpanded/MaxArchiveFile; index++ {
		header := &zip.FileHeader{
			Name:               fmt.Sprintf("attachments/resource_%d/file.bin", index),
			Method:             zip.Deflate,
			UncompressedSize64: MaxArchiveFile,
			CompressedSize64:   uint64(compressed.Len()),
			CRC32:              checksum.Sum32(),
		}
		writer, err := zipWriter.CreateRaw(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(compressed.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = ReadArchive(bytes.NewReader(buffer.Bytes()), int64(buffer.Len()))
	if err == nil || !strings.Contains(err.Error(), "total size limit") {
		t.Fatalf("archive error = %v, want expanded-size rejection", err)
	}
}

func TestArchiveAttachment(t *testing.T) {
	bundle := &domain.ExchangeBundle{
		Format: domain.ExchangeFormat,
		Movies: []domain.Movie{{ID: "movie_1", Title: "Test"}},
		Resources: []domain.ExchangeResource{{
			Resource: domain.Resource{ID: "resource_1", SourceID: "momo", AssetType: "torrent_file"},
			URI:      "https://example.invalid/file.torrent",
		}},
	}
	attachment := Attachment{
		ResourceID: "resource_1", Name: "file.torrent",
		Data: []byte("d4:infod4:name4:teste"),
	}
	var buffer bytes.Buffer
	if err := EncodeArchive(&buffer, bundle, map[string]Attachment{"resource_1": attachment}); err != nil {
		t.Fatal(err)
	}
	archive, err := ReadArchive(bytes.NewReader(buffer.Bytes()), int64(buffer.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.Attachments) != 1 {
		t.Fatalf("unexpected attachments: %+v", archive.Attachments)
	}
	if err := MergeAttachments(archive.Bundle, archive.Attachments); err != nil {
		t.Fatal(err)
	}
	if archive.Bundle.Resources[0].PayloadBase64 != base64.StdEncoding.EncodeToString(attachment.Data) {
		t.Fatal("payload not merged")
	}
}

func TestArchiveRejectsSymlinkMember(t *testing.T) {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	header := &zip.FileHeader{Name: "attachments/resource_1/link", Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0o777)
	entry, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("/etc/passwd")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = ReadArchive(bytes.NewReader(buffer.Bytes()), int64(buffer.Len()))
	if err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("symlink archive error = %v", err)
	}
}

func TestArchiveRejectsBareDotDotMember(t *testing.T) {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entry, err := writer.Create("..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("escape")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = ReadArchive(bytes.NewReader(buffer.Bytes()), int64(buffer.Len()))
	if err == nil || !strings.Contains(err.Error(), "unsafe path") {
		t.Fatalf("bare .. archive error = %v", err)
	}
}
