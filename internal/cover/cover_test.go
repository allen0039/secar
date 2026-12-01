package cover

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
)

type imageFetcher struct{}

func (imageFetcher) Get(_ context.Context, _ fetch.Request) (*fetch.Response, error) {
	source := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for y := 0; y < 180; y++ {
		for x := 0; x < 320; x++ {
			source.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 120, A: 255})
		}
	}
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, source)
	return &fetch.Response{Status: 200, Body: buffer.Bytes(), Kind: fetch.OK}, nil
}

func TestRepairUsesScreenshot(t *testing.T) {
	dir := t.TempDir()
	service := &Service{Dir: dir, Fetcher: imageFetcher{}}
	result, err := service.Repair(context.Background(), domain.Movie{
		ID: "movie_1", Title: "Test", CoverURL: "https://img.test/broken.jpg",
	}, []string{"https://img.test/screenshot.png"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Source != "cover" || result.URL == "" {
		t.Fatalf("result=%#v", result)
	}
	info, err := os.Stat(dir + "/" + result.FileName)
	if err != nil || info.Size() == 0 {
		t.Fatalf("cover file missing: %v", err)
	}
}
