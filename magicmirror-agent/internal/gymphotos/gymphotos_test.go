package gymphotos

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"sync"
	"testing"
)

func pngBytes(t *testing.T, w, h int, transparent bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(255)
			if transparent && x < w/2 {
				a = 0
			}
			img.SetNRGBA(x, y, color.NRGBA{200, 0, 0, a})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A PNG signature plus an IHDR chunk claiming the given size, and nothing
// else: enough for DecodeConfig, never decoded.
func pngHeaderOnly(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6 // 8-bit RGBA
	chunk := append([]byte("IHDR"), ihdr...)
	binary.Write(&buf, binary.BigEndian, uint32(13))
	buf.Write(chunk)
	binary.Write(&buf, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return buf.Bytes()
}

func TestPrepareRejectsJPEG(t *testing.T) {
	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 10, 10)), nil)
	if _, _, err := Prepare(&buf); !errors.Is(err, ErrNotPNG) {
		t.Fatalf("want ErrNotPNG, got %v", err)
	}
}

func TestPrepareRejectsOver8MB(t *testing.T) {
	big := append(pngBytes(t, 4, 4, true), make([]byte, MaxBytes)...)
	if _, _, err := Prepare(bytes.NewReader(big)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("want ErrTooLarge, got %v", err)
	}
}

func TestPrepareRejects45MegapixelHeader(t *testing.T) {
	if _, _, err := Prepare(bytes.NewReader(pngHeaderOnly(9000, 5000))); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("want ErrTooLarge, got %v", err)
	}
}

func TestPrepareWarnsOnOpaque(t *testing.T) {
	_, warnings, err := Prepare(bytes.NewReader(pngBytes(t, 20, 40, false)))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || warnings[0] != WarnOpaque {
		t.Fatalf("want opaque warning, got %v", warnings)
	}
}

func TestPrepareKeepsSmallFileAsIs(t *testing.T) {
	in := pngBytes(t, 20, 40, true)
	out, warnings, err := Prepare(bytes.NewReader(in))
	if err != nil || len(warnings) != 0 {
		t.Fatalf("err %v warnings %v", err, warnings)
	}
	if !bytes.Equal(in, out) {
		t.Fatal("small PNG should pass through unchanged")
	}
}

func TestPrepareResizesTallAndKeepsTransparency(t *testing.T) {
	out, _, err := Prepare(bytes.NewReader(pngBytes(t, 300, 3000, true)))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dy() != MaxHeight {
		t.Fatalf("height %d, want %d", img.Bounds().Dy(), MaxHeight)
	}
	if _, _, _, a := img.At(5, 700).RGBA(); a != 0 {
		t.Fatalf("left half should stay transparent, alpha %d", a)
	}
}

func entry(file string, order int) Entry {
	return Entry{File: file, Name: file, Kind: "athlete", Enabled: true, Order: order}
}

func TestUpdateRejectsBadKindAndDuplicateOrder(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	_, err := s.Update(func(m *Manifest) error {
		e := entry("a.png", 1)
		e.Kind = "fan"
		m.Items = append(m.Items, e)
		return nil
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid for kind, got %v", err)
	}
	_, err = s.Update(func(m *Manifest) error {
		m.Items = append(m.Items, entry("a.png", 1), entry("b.png", 1))
		return nil
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid for order, got %v", err)
	}
	m, _ := s.Load()
	if len(m.Items) != 0 {
		t.Fatal("failed updates must not write")
	}
}

func TestMissingManifestLoadsEmpty(t *testing.T) {
	m, err := NewStore(filepath.Join(t.TempDir(), "manifest.json")).Load()
	if err != nil || len(m.Items) != 0 || m.SchemaVersion != 1 {
		t.Fatalf("got %+v, %v", m, err)
	}
}

func TestConcurrentUpdatesKeepEveryEntry(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.Update(func(m *Manifest) error {
				m.Items = append(m.Items, entry(filepath.Base(t.Name())+string(rune('a'+i))+".png", m.NextOrder()))
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	m, _ := s.Load()
	if len(m.Items) != 20 {
		t.Fatalf("got %d entries, want 20", len(m.Items))
	}
}
