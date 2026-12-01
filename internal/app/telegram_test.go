package app

import (
	"testing"
	"unicode/utf8"
)

func TestTruncateTextForTelegramKeepsValidUTF8(t *testing.T) {
	value := "中文标题" + "测试" + "结尾"
	truncated := truncateTextForTelegram(value, 10)
	if !utf8.ValidString(truncated) {
		t.Fatalf("truncated text is not valid UTF-8: %q", truncated)
	}
	if len(truncated) > 13 {
		t.Fatalf("truncated text is longer than expected: %q", truncated)
	}
	if truncateTextForTelegram("short", 20) != "short" {
		t.Fatal("short text was modified")
	}
}
