// Package momo imports the MOMO/1080 CSV export without depending on the
// original application. The reader is streaming so a 150k-row export never has
// to be held in memory as raw strings.
package momo

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

var headerAliases = map[string]string{
	"id":                     "id",
	"编号":                     "id",
	"序号":                     "id",
	"title":                  "title",
	"标题":                     "title",
	"名称":                     "title",
	"影片名称":                   "title",
	"content":                "content",
	"正文":                     "content",
	"内容":                     "content",
	"url":                    "url",
	"链接":                     "url",
	"地址":                     "url",
	"images":                 "images",
	"图片":                     "images",
	"截图":                     "screenshot_urls",
	"magnets":                "magnets",
	"磁力":                     "magnets",
	"磁力链接":                   "magnets",
	"code":                   "code",
	"番号":                     "code",
	"识别码":                    "code",
	"size":                   "size",
	"大小":                     "size",
	"is_uncensored":          "is_uncensored",
	"是否无码":                   "is_uncensored",
	"author":                 "author",
	"作者":                     "author",
	"forum_id":               "forum_id",
	"板块id":                   "forum_id",
	"forum_type":             "forum_type",
	"板块类型":                   "forum_type",
	"forum_name":             "forum_name",
	"板块名称":                   "forum_name",
	"magnet_hash":            "magnet_hash",
	"published_at":           "published_at",
	"发布时间":                   "published_at",
	"created_at":             "created_at",
	"抓取时间":                   "created_at",
	"source_site":            "source_site",
	"来源站点":                   "source_site",
	"duration":               "duration",
	"resolution":             "resolution",
	"format":                 "format",
	"language":               "language",
	"subtitles":              "subtitles",
	"字幕":                     "subtitles",
	"cover_url":              "cover_url",
	"封面":                     "cover_url",
	"local_cover_path":       "local_cover_path",
	"screenshot_urls":        "screenshot_urls",
	"local_screenshot_paths": "local_screenshot_paths",
	"poster_urls":            "poster_urls",
	"tags":                   "tags",
	"标签":                     "tags",
	"categories":             "categories",
	"分类":                     "categories",
	"download_count":         "download_count",
	"view_count":             "view_count",
	"rating":                 "rating",
	"in_emby":                "in_emby",
	"emby_item_id":           "emby_item_id",
	"emby_checked_at":        "emby_checked_at",
	"image_download_status":  "image_download_status",
	"image_retry_count":      "image_retry_count",
	"image_last_attempt_at":  "image_last_attempt_at",
	"image_error_message":    "image_error_message",
	"is_downloaded":          "is_downloaded",
	"import_identity":        "import_identity",
}

type Reader struct {
	csv    *csv.Reader
	header map[string]int
	row    int
}

func NewReader(input io.Reader) (*Reader, error) {
	if input == nil {
		return nil, errors.New("resource CSV input is required")
	}
	buffered := bufio.NewReaderSize(input, 256<<10)
	parser := csv.NewReader(buffered)
	parser.FieldsPerRecord = -1
	parser.ReuseRecord = true
	parser.LazyQuotes = true
	parser.TrimLeadingSpace = true
	headerRecord, err := parser.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("resource CSV is empty")
		}
		return nil, fmt.Errorf("read resource CSV header: %w", err)
	}
	header := make(map[string]int, len(headerRecord))
	for index, raw := range headerRecord {
		name := normalizeHeader(raw)
		if canonical, ok := headerAliases[name]; ok {
			name = canonical
		}
		if name == "" {
			continue
		}
		if _, exists := header[name]; !exists {
			header[name] = index
		}
	}
	for _, required := range []string{"title", "magnets", "is_uncensored", "forum_id", "magnet_hash"} {
		if _, ok := header[required]; !ok {
			return nil, fmt.Errorf("resource CSV is missing required column %q", required)
		}
	}
	return &Reader{csv: parser, header: header}, nil
}

func (r *Reader) Read() (*Row, error) {
	for {
		record, err := r.csv.Read()
		if err != nil {
			return nil, err
		}
		if recordEmpty(record) {
			continue
		}
		// Count logical data records only, so the first data record is always 1
		// even when the export contains blank lines.
		r.row++
		row, err := parseRecord(r.header, record, r.row)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", r.row, err)
		}
		return row, nil
	}
}

func (r *Reader) value(record []string, key string) string {
	index, ok := r.header[key]
	if !ok || index < 0 || index >= len(record) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(record[index], "\ufeff"))
}

func normalizeHeader(value string) string {
	value = strings.TrimPrefix(strings.TrimSpace(value), "\ufeff")
	value = strings.Map(func(char rune) rune {
		switch char {
		case ' ', '\t', '\r', '\n', '-':
			return '_'
		default:
			return unicode.ToLower(char)
		}
	}, value)
	value = strings.Trim(value, "_")
	if canonical, ok := headerAliases[value]; ok {
		return canonical
	}
	return value
}

func recordEmpty(record []string) bool {
	for _, value := range record {
		if strings.TrimSpace(value) != "" {
			return false
		}
	}
	return true
}
