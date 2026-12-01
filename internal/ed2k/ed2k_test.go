package ed2k

import "testing"

func TestParseBuildAndMultipart(t *testing.T) {
	raw, err := Build("Movie Part 2.rar", 1024, "0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	link, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if link.Name != "Movie Part 2.rar" || link.Size != 1024 {
		t.Fatalf("unexpected link: %+v", link)
	}
	if got := MultipartGroup(link.Name); got != "movie" {
		t.Fatalf("unexpected group: %q", got)
	}
}

func TestGroupMultipart(t *testing.T) {
	links := []Link{
		{Name: "movie.001", Size: 10},
		{Name: "movie.002", Size: 20},
		{Name: "single.mkv", Size: 30},
	}
	standalone, groups := GroupMultipart(links)
	if len(standalone) != 1 || len(groups) != 1 {
		t.Fatalf("standalone=%d groups=%d", len(standalone), len(groups))
	}
	if groups[0].Key != "movie" || groups[0].Bytes != 30 {
		t.Fatalf("unexpected group: %+v", groups[0])
	}
}

func TestParseRejectsInvalidHash(t *testing.T) {
	if _, err := Parse("ed2k://|file|bad.mkv|1|xyz|/"); err == nil {
		t.Fatal("expected invalid hash error")
	}
}
