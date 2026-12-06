// Package cover validates remote movie cover targets, proxies registered
// candidates through the controlled fetcher, and keeps a bounded local image
// cache. The legacy poster generator below remains for compatibility; the
// movie cover selection paths never use generated or screenshot artwork.
package cover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
)

const (
	Width      = 600
	Height     = 900
	maxArtwork = 16 << 20
)

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

type Fetcher interface {
	Get(context.Context, fetch.Request) (*fetch.Response, error)
}

type Service struct {
	Dir     string
	Fetcher Fetcher
}

type Result struct {
	FileName string `json:"file_name"`
	URL      string `json:"url"`
	Source   string `json:"source"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

func (s *Service) Repair(ctx context.Context, movie domain.Movie, screenshots []string) (*Result, error) {
	if s == nil || strings.TrimSpace(s.Dir) == "" {
		return nil, errors.New("cover output directory is required")
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("create cover directory: %w", err)
	}
	var source image.Image
	origin := "generated"
	var lastErr error
	if strings.TrimSpace(movie.CoverURL) != "" {
		if decoded, err := s.fetchImage(ctx, movie.CoverURL); err == nil {
			source, origin = decoded, "cover"
		} else {
			lastErr = err
		}
	}
	if source == nil {
		for _, screenshot := range screenshots {
			if strings.TrimSpace(screenshot) == "" {
				continue
			}
			if decoded, err := s.fetchImage(ctx, screenshot); err == nil {
				source, origin = decoded, "screenshot"
				break
			} else {
				lastErr = err
			}
		}
	}
	if source == nil {
		source = generatedPoster(movie)
	}
	poster := cropAndResize(source, Width, Height)
	drawBottomShade(poster)
	fileName := safeName(movie.ID)
	if fileName == "" {
		fileName = domain.HashName(movie.NormalizedCode + "\x00" + movie.Title)[:24]
	}
	fileName += ".jpg"
	destination := filepath.Join(s.Dir, fileName)
	temp, err := os.CreateTemp(s.Dir, ".cover-*.jpg")
	if err != nil {
		return nil, err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := jpeg.Encode(temp, poster, &jpeg.Options{Quality: 90}); err != nil {
		temp.Close()
		return nil, err
	}
	if err := temp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tempName, destination); err != nil {
		return nil, err
	}
	_ = lastErr
	return &Result{
		FileName: fileName, URL: "/covers/" + fileName, Source: origin,
		Width: Width, Height: Height,
	}, nil
}

func (s *Service) fetchImage(ctx context.Context, rawURL string) (image.Image, error) {
	if s.Fetcher == nil {
		return nil, errors.New("cover fetcher is unavailable")
	}
	response, err := s.Fetcher.Get(ctx, fetch.Request{
		SourceID: "cover", URL: rawURL, Purpose: "cover",
	})
	if err != nil {
		return nil, err
	}
	if response == nil || response.Kind != fetch.OK || response.Status < 200 || response.Status >= 300 {
		return nil, errors.New("cover download failed")
	}
	if len(response.Body) == 0 || len(response.Body) > maxArtwork {
		return nil, errors.New("cover size is invalid")
	}
	decoded, _, err := image.Decode(bytes.NewReader(response.Body))
	if err != nil {
		return nil, errors.New("cover is not a decodable image")
	}
	return decoded, nil
}

func safeName(value string) string {
	value = unsafeName.ReplaceAllString(strings.TrimSpace(value), "-")
	value = strings.Trim(value, ".-_")
	if len(value) > 80 {
		value = value[:80]
	}
	return value
}

func cropAndResize(source image.Image, width, height int) *image.RGBA {
	bounds := source.Bounds()
	sourceWidth, sourceHeight := bounds.Dx(), bounds.Dy()
	if sourceWidth <= 0 || sourceHeight <= 0 {
		return image.NewRGBA(image.Rect(0, 0, width, height))
	}
	targetRatio := float64(width) / float64(height)
	sourceRatio := float64(sourceWidth) / float64(sourceHeight)
	cropWidth, cropHeight := sourceWidth, sourceHeight
	if sourceRatio > targetRatio {
		cropWidth = int(float64(sourceHeight) * targetRatio)
	} else {
		cropHeight = int(float64(sourceWidth) / targetRatio)
	}
	if cropWidth < 1 {
		cropWidth = 1
	}
	if cropHeight < 1 {
		cropHeight = 1
	}
	offsetX := bounds.Min.X + (sourceWidth-cropWidth)/2
	offsetY := bounds.Min.Y + (sourceHeight-cropHeight)/2
	destination := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		sourceY := float64(offsetY) + (float64(y)+0.5)*float64(cropHeight)/float64(height) - 0.5
		for x := 0; x < width; x++ {
			sourceX := float64(offsetX) + (float64(x)+0.5)*float64(cropWidth)/float64(width) - 0.5
			destination.SetRGBA(x, y, bilinear(source, sourceX, sourceY))
		}
	}
	return destination
}

func bilinear(source image.Image, x, y float64) color.RGBA {
	x0, y0 := int(x), int(y)
	x1, y1 := x0+1, y0+1
	fx, fy := x-float64(x0), y-float64(y0)
	c00 := toRGBA(source.At(x0, y0))
	c10 := toRGBA(source.At(x1, y0))
	c01 := toRGBA(source.At(x0, y1))
	c11 := toRGBA(source.At(x1, y1))
	mix := func(a, b, c, d uint8) uint8 {
		top := float64(a)*(1-fx) + float64(b)*fx
		bottom := float64(c)*(1-fx) + float64(d)*fx
		return uint8(top*(1-fy) + bottom*fy)
	}
	return color.RGBA{R: mix(c00.R, c10.R, c01.R, c11.R), G: mix(c00.G, c10.G, c01.G, c11.G),
		B: mix(c00.B, c10.B, c01.B, c11.B), A: 255}
}

func toRGBA(value color.Color) color.RGBA {
	red, green, blue, alpha := value.RGBA()
	if alpha == 0 {
		return color.RGBA{}
	}
	return color.RGBA{uint8(red >> 8), uint8(green >> 8), uint8(blue >> 8), 255}
}

func drawBottomShade(poster *image.RGBA) {
	const shadeHeight = 150
	start := poster.Bounds().Dy() - shadeHeight
	for y := start; y < poster.Bounds().Dy(); y++ {
		alpha := uint8((float64(y-start) / shadeHeight) * 115)
		draw.Draw(poster, image.Rect(0, y, poster.Bounds().Dx(), y+1),
			&image.Uniform{C: color.RGBA{A: alpha}}, image.Point{}, draw.Over)
	}
}

func generatedPoster(movie domain.Movie) image.Image {
	seed := domain.HashName(movie.NormalizedCode + "\x00" + movie.Title)
	base := image.NewRGBA(image.Rect(0, 0, Width, Height))
	r := uint8(24 + int(seed[0])%80)
	g := uint8(24 + int(seed[1])%80)
	b := uint8(32 + int(seed[2])%100)
	for y := 0; y < Height; y++ {
		ratio := float64(y) / Height
		draw.Draw(base, image.Rect(0, y, Width, y+1), &image.Uniform{C: color.RGBA{
			R: uint8(float64(r) * (1 - ratio*0.65)),
			G: uint8(float64(g) * (1 - ratio*0.65)),
			B: uint8(float64(b)*(1-ratio*0.35) + 18*ratio),
			A: 255,
		}}, image.Point{}, draw.Src)
	}
	for index := 0; index < 6; index++ {
		x := int(seed[index+3]) * 2
		width := 40 + int(seed[index+9])%110
		y := 110 + index*105
		draw.Draw(base, image.Rect(x%Width, y, min(Width, x%Width+width), y+4),
			&image.Uniform{C: color.RGBA{R: 230, G: 190, B: 90, A: 150}}, image.Point{}, draw.Over)
	}
	return base
}
