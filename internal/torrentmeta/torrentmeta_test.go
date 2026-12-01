package torrentmeta

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

func TestInfoHashUsesExactInfoDictionary(t *testing.T) {
	data := []byte("d4:infod6:lengthi1024e4:name4:test12:piece lengthi16384e6:pieces20:AAAAAAAAAAAAAAAAAAAAee\n")
	hash, err := InfoHash(data)
	if err != nil {
		t.Fatal(err)
	}
	info := []byte("d6:lengthi1024e4:name4:test12:piece lengthi16384e6:pieces20:AAAAAAAAAAAAAAAAAAAAe")
	sum := sha1.Sum(info)
	if hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("infohash = %q", hash)
	}
}

func TestRejectsMalformedBencode(t *testing.T) {
	for _, input := range []string{
		"",
		"d4:infoe",
		"d4:infod4:name3:abce",
		"d4:info4:sparee",
		"4:spare",
		"d4:infod4:name4:testeee",
	} {
		if _, err := InfoHash([]byte(input)); err == nil {
			t.Fatalf("accepted malformed bencode %q", input)
		}
	}
}

func TestRejectsDeeplyNestedBencode(t *testing.T) {
	payload := []byte("d4:info" + strings.Repeat("l", maxDepth+10) +
		strings.Repeat("e", maxDepth+10) + "e")
	if _, err := InfoHash(payload); !errors.Is(err, ErrInvalidBencode) {
		t.Fatalf("deeply nested bencode err = %v, want ErrInvalidBencode", err)
	}
}
