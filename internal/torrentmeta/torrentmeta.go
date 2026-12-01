package torrentmeta

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"strconv"
)

var ErrInvalidBencode = errors.New("invalid bencode")

// maxDepth bounds list/dictionary nesting. Bencode is recursive by nature; a
// crafted "llll…" payload would otherwise exhaust the goroutine stack.
const maxDepth = 64

// InfoHash returns the lowercase SHA-1 of the exact bencoded top-level info
// dictionary. It intentionally does not re-encode the dictionary.
func InfoHash(data []byte) (string, error) {
	start, end, err := infoRange(data)
	if err != nil {
		return "", err
	}
	sum := sha1.Sum(data[start:end])
	return hex.EncodeToString(sum[:]), nil
}

func Validate(data []byte) error {
	_, _, err := infoRange(data)
	return err
}

func infoRange(data []byte) (int, int, error) {
	data = trimTrailingSpace(data)
	if len(data) == 0 || data[0] != 'd' {
		return 0, 0, ErrInvalidBencode
	}
	pos := 1
	infoStart, infoEnd := -1, -1
	for pos < len(data) && data[pos] != 'e' {
		key, next, err := parseString(data, pos)
		if err != nil {
			return 0, 0, err
		}
		valueStart := next
		valueEnd, err := skipValue(data, valueStart, 0)
		if err != nil {
			return 0, 0, err
		}
		if string(data[key[0]:key[1]]) == "info" {
			if data[valueStart] != 'd' || infoStart >= 0 {
				return 0, 0, ErrInvalidBencode
			}
			infoStart, infoEnd = valueStart, valueEnd
		}
		pos = valueEnd
	}
	if pos >= len(data) || data[pos] != 'e' || infoStart < 0 {
		return 0, 0, ErrInvalidBencode
	}
	if len(trimTrailingSpace(data[pos+1:])) != 0 {
		return 0, 0, ErrInvalidBencode
	}
	return infoStart, infoEnd, nil
}

func skipValue(data []byte, pos, depth int) (int, error) {
	if pos >= len(data) || depth > maxDepth {
		return 0, ErrInvalidBencode
	}
	switch data[pos] {
	case 'i':
		end := pos + 1
		for end < len(data) && data[end] != 'e' {
			end++
		}
		if end >= len(data) || end == pos+1 {
			return 0, ErrInvalidBencode
		}
		if _, err := strconv.ParseInt(string(data[pos+1:end]), 10, 64); err != nil {
			return 0, ErrInvalidBencode
		}
		return end + 1, nil
	case 'l':
		pos++
		for pos < len(data) && data[pos] != 'e' {
			next, err := skipValue(data, pos, depth+1)
			if err != nil {
				return 0, err
			}
			pos = next
		}
		if pos >= len(data) || data[pos] != 'e' {
			return 0, ErrInvalidBencode
		}
		return pos + 1, nil
	case 'd':
		pos++
		for pos < len(data) && data[pos] != 'e' {
			_, next, err := parseString(data, pos)
			if err != nil {
				return 0, err
			}
			pos, err = skipValue(data, next, depth+1)
			if err != nil {
				return 0, err
			}
		}
		if pos >= len(data) || data[pos] != 'e' {
			return 0, ErrInvalidBencode
		}
		return pos + 1, nil
	default:
		_, next, err := parseString(data, pos)
		return next, err
	}
}

func parseString(data []byte, pos int) ([2]int, int, error) {
	start := pos
	for pos < len(data) && data[pos] >= '0' && data[pos] <= '9' {
		pos++
	}
	if pos == start || pos >= len(data) || data[pos] != ':' {
		return [2]int{}, 0, ErrInvalidBencode
	}
	length, err := strconv.Atoi(string(data[start:pos]))
	if err != nil || length < 0 || length > len(data)-pos-1 {
		return [2]int{}, 0, ErrInvalidBencode
	}
	valueStart := pos + 1
	valueEnd := valueStart + length
	return [2]int{valueStart, valueEnd}, valueEnd, nil
}

func trimTrailingSpace(data []byte) []byte {
	end := len(data)
	for end > 0 {
		switch data[end-1] {
		case ' ', '\t', '\r', '\n':
			end--
		default:
			return data[:end]
		}
	}
	return data[:end]
}
