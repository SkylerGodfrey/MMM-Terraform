package gymphotos

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"

	"github.com/disintegration/imaging"
)

const (
	// MaxBytes caps one upload.
	MaxBytes = 8 << 20
	// MaxPixels is checked from the PNG header before decoding, so a small
	// file that decodes to a huge image can't exhaust the Pi's memory.
	MaxPixels = 40_000_000
	// MaxHeight: taller images are resized down at upload.
	MaxHeight = 1400
)

var (
	ErrNotPNG   = errors.New("not a PNG")
	ErrTooLarge = errors.New("image too large")
)

// WarnOpaque is returned when the photo has no transparent pixels.
const WarnOpaque = "This photo has no transparent background."

// Prepare reads an upload, checks it, and returns PNG bytes ready for
// photos.Store.Save, plus any warnings.
func Prepare(r io.Reader) ([]byte, []string, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > MaxBytes {
		return nil, nil, fmt.Errorf("%w: over %d MB", ErrTooLarge, MaxBytes>>20)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, nil, ErrNotPNG
	}
	if cfg.Width*cfg.Height > MaxPixels {
		return nil, nil, fmt.Errorf("%w: %dx%d is over %d megapixels", ErrTooLarge, cfg.Width, cfg.Height, MaxPixels/1_000_000)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, nil, ErrNotPNG
	}

	var warnings []string
	if !hasTransparency(img) {
		warnings = append(warnings, WarnOpaque)
	}
	if img.Bounds().Dy() <= MaxHeight {
		return data, warnings, nil
	}
	resized := imaging.Resize(img, 0, MaxHeight, imaging.Lanczos)
	var buf bytes.Buffer
	if err := png.Encode(&buf, resized); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), warnings, nil
}

// hasTransparency reports whether any pixel has alpha below 255. Image types
// with an Opaque method answer directly; others (gray, 16-bit) are scanned.
func hasTransparency(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return !o.Opaque()
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a < 0xffff {
				return true
			}
		}
	}
	return false
}
