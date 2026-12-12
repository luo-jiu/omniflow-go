package thumbnail

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestLargePNGCoversFullImageAndCropsGrid(t *testing.T) {
	// 超过常规整图预算的透明横幅，测试本身也按行生成。
	const w, h = 8000, 3100
	row := make([]byte, 1+4*w)
	for x := range w {
		p := row[1+x*4:]
		switch {
		case x < w/4:
			p[0], p[3] = 255, 255
		case x < 3*w/4:
			p[2], p[3] = 255, 128
		default:
			p[1], p[3] = 255, 255
		}
	}
	var compressed bytes.Buffer
	encoder, err := zlib.NewWriterLevel(&compressed, zlib.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	for range h {
		if _, err := encoder.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := encoder.Close(); err != nil {
		t.Fatal(err)
	}
	input := pngDimensions(w, h)
	input = append(input, pngChunk("eXIf", orientationTIFF(binary.BigEndian, 6))...)
	body := compressed.Bytes()
	input = append(input, pngChunk("IDAT", body[:len(body)/2])...)
	input = append(input, pngChunk("IDAT", body[len(body)/2:])...)
	input = append(input, pngChunk("IEND", nil)...)
	cover := generateTestImage(t, input, VariantCover, "image/png", image.Pt(248, 640))
	requireColor(t, cover.At(124, 10), color.NRGBA{R: 255, A: 255})
	requireColor(t, cover.At(124, 320), color.NRGBA{B: 255, A: 128})
	requireColor(t, cover.At(124, 630), color.NRGBA{G: 255, A: 255})
	grid := generateGridTestImage(t, input, "image/png")
	requireColor(t, grid.At(5, 5), color.NRGBA{B: 255, A: 128})
	requireColor(t, grid.At(315, 315), color.NRGBA{B: 255, A: 128})
}

func TestLargePNGFiltersMatchStandardDecoder(t *testing.T) {
	for _, channels := range []int{3, 4} {
		const w, h = 17, 10
		row := make([]byte, w*channels+1)
		var compressed bytes.Buffer
		encoder := zlib.NewWriter(&compressed)
		for y := range h {
			row[0] = byte(y % 5)
			for x := range row[1:] {
				row[x+1] = byte((x + 3) * (y + 1))
			}
			if _, err := encoder.Write(row); err != nil {
				t.Fatal(err)
			}
		}
		if err := encoder.Close(); err != nil {
			t.Fatal(err)
		}
		input := pngDimensions(w, h)
		if channels == 3 {
			header := bytes.Clone(input[16:29])
			header[9] = 2
			input = append(input[:8], pngChunk("IHDR", header)...)
			input = append(input, pngChunk("tRNS", []byte{0, 3, 0, 4, 0, 5})...)
		}
		input = append(input, pngChunk("IDAT", compressed.Bytes())...)
		input = append(input, pngChunk("IEND", nil)...)
		want, err := png.Decode(bytes.NewReader(input))
		if err != nil {
			t.Fatal(err)
		}
		got, err := scaleLargePNG(context.Background(), bytes.Clone(input), image.Config{Width: w, Height: h}, VariantCover)
		if err != nil {
			t.Fatal(err)
		}
		for y := range h {
			for x := range w {
				aR, aG, aB, aA := got.At(x, y).RGBA()
				bR, bG, bB, bA := want.At(x, y).RGBA()
				if aR != bR || aG != bG || aB != bB || aA != bA {
					t.Fatalf("%d channels, (%d,%d): got %v, want %v", channels, x, y, got.At(x, y), want.At(x, y))
				}
			}
		}
	}
}

func TestLargePNGRejectsUnsupportedEncodingAndInvalidStream(t *testing.T) {
	header := pngDimensions(8000, 3100)
	for _, field := range []struct {
		offset int
		value  byte
	}{{8, 16}, {9, 0}, {12, 1}} {
		payload := bytes.Clone(header[16:29])
		payload[field.offset] = field.value
		input := append(bytes.Clone(header[:8]), pngChunk("IHDR", payload)...)
		if _, err := Generate(context.Background(), bytes.NewReader(input), VariantGrid); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("IHDR[%d] = %d: %v", field.offset, field.value, err)
		}
	}
	var compressed bytes.Buffer
	encoder := zlib.NewWriter(&compressed)
	if _, err := encoder.Write([]byte{0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Close(); err != nil {
		t.Fatal(err)
	}
	chunk := pngChunk("IDAT", compressed.Bytes())
	for _, corruptCRC := range []bool{false, true} {
		if corruptCRC {
			chunk[len(chunk)-1] ^= 1
		}
		data := append(bytes.Clone(header), chunk...)
		data = append(data, pngChunk("IEND", nil)...)
		if _, err := Generate(context.Background(), bytes.NewReader(data), VariantCover); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("corruptCRC=%t: %v", corruptCRC, err)
		}
	}
}
