package thumbnail

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"testing"
)

func TestGenerateCropsAndOrientsJPEG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 640, 320))
	draw.Draw(src, src.Bounds(), image.NewUniform(color.RGBA{G: 255, A: 255}), image.Point{}, draw.Src)
	draw.Draw(src, image.Rect(160, 0, 320, 320), image.NewUniform(color.RGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	draw.Draw(src, image.Rect(320, 0, 480, 320), image.NewUniform(color.RGBA{B: 255, A: 255}), image.Point{}, draw.Src)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, src, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}

	withoutOrientation := generateGridTestImage(t, encoded.Bytes(), "image/jpeg")
	requireColor(t, withoutOrientation.At(16, 100), color.NRGBA{R: 255, A: 255})
	requireColor(t, withoutOrientation.At(304, 100), color.NRGBA{B: 255, A: 255})

	exif := append([]byte("Exif\x00\x00"), orientationTIFF(binary.LittleEndian, 6)...)
	withOrientation := append([]byte{0xff, 0xd8, 0xff, 0xe1}, binary.BigEndian.AppendUint16(nil, uint16(2+len(exif)))...)
	withOrientation = append(append(withOrientation, exif...), encoded.Bytes()[2:]...)
	rotated := generateGridTestImage(t, withOrientation, "image/jpeg")
	requireColor(t, rotated.At(100, 16), color.NRGBA{R: 255, A: 255})
	requireColor(t, rotated.At(100, 304), color.NRGBA{B: 255, A: 255})

	cover := generateTestImage(t, withOrientation, VariantCover, "image/jpeg", image.Pt(320, 640))
	requireColor(t, cover.At(100, 16), color.NRGBA{G: 255, A: 255})
	requireColor(t, cover.At(100, 176), color.NRGBA{R: 255, A: 255})
	requireColor(t, cover.At(100, 336), color.NRGBA{B: 255, A: 255})
	requireColor(t, cover.At(100, 624), color.NRGBA{G: 255, A: 255})
}

func TestGenerateCoverDownscalesAndOrientsPNG(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 200, 800))
	red := color.NRGBA{R: 255, A: 255}
	blue := color.NRGBA{B: 255, A: 128}
	draw.Draw(src, image.Rect(0, 0, 200, 400), image.NewUniform(red), image.Point{}, draw.Src)
	draw.Draw(src, image.Rect(0, 400, 200, 800), image.NewUniform(blue), image.Point{}, draw.Src)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, src); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	const firstChunkEnd = 33 // PNG 文件签名加 IHDR。
	withOrientation := append(bytes.Clone(data[:firstChunkEnd]), pngChunk("eXIf", orientationTIFF(binary.BigEndian, 8))...)
	withOrientation = append(withOrientation, data[firstChunkEnd:]...)

	cover := generateTestImage(t, withOrientation, VariantCover, "image/png", image.Pt(640, 160))
	requireColor(t, cover.At(16, 80), red)
	requireColor(t, cover.At(624, 80), blue)
}

func TestGenerateCoverDoesNotUpscaleWebP(t *testing.T) {
	// 8 × 4 px 的无损 WebP，左半红色、右半半透明蓝色。
	const webP = "UklGRiAAAABXRUJQVlA4TBMAAAAvB8AAEA8Q+z//D/yPCoWP6H8AAA=="
	data, err := base64.StdEncoding.DecodeString(webP)
	if err != nil {
		t.Fatal(err)
	}
	exif := orientationTIFF(binary.LittleEndian, 8)
	data = append(data, "EXIF"...)
	data = append(binary.LittleEndian.AppendUint32(data, uint32(len(exif))), exif...)
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))

	cover := generateTestImage(t, data, VariantCover, "image/png", image.Pt(4, 8))
	requireColor(t, cover.At(1, 0), color.NRGBA{B: 255, A: 128})
	requireColor(t, cover.At(1, 7), color.NRGBA{R: 255, A: 255})
}

func TestGeneratePreservesTransparency(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	blue := color.NRGBA{B: 255, A: 128}
	draw.Draw(src, src.Bounds(), image.NewUniform(blue), image.Point{}, draw.Src)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, src); err != nil {
		t.Fatal(err)
	}
	fromPNG := generateGridTestImage(t, encoded.Bytes(), "image/png")
	requireColor(t, fromPNG.At(120, 120), blue)

	const webPWithAlpha = "UklGRhwAAABXRUJQVlA4TA8AAAAvA8AAEAcQ0f8CBiKi/wEA"
	webP, err := base64.StdEncoding.DecodeString(webPWithAlpha)
	if err != nil {
		t.Fatal(err)
	}
	fromWebP := generateGridTestImage(t, webP, "image/png")
	requireColor(t, fromWebP.At(120, 120), blue)
}

func TestGenerateUsesFirstGIFFrame(t *testing.T) {
	red := color.NRGBA{R: 255, A: 255}
	blue := color.NRGBA{B: 255, A: 255}
	palette := color.Palette{red, blue}
	first := image.NewPaletted(image.Rect(0, 0, 8, 8), palette)
	second := image.NewPaletted(first.Bounds(), palette)
	for i := range second.Pix {
		second.Pix[i] = 1
	}
	var encoded bytes.Buffer
	if err := gif.EncodeAll(&encoded, &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{10, 10}}); err != nil {
		t.Fatal(err)
	}
	thumb := generateGridTestImage(t, encoded.Bytes(), "image/jpeg")
	requireColor(t, thumb.At(120, 120), red)
}

func TestGenerateRejectsInvalidOrOversizedSources(t *testing.T) {
	tests := []struct {
		name   string
		source io.Reader
		want   error
	}{
		{name: "unsupported", source: strings.NewReader("not an image"), want: ErrUnsupported},
		{name: "corrupt JPEG", source: bytes.NewReader([]byte{0xff, 0xd8, 0xff}), want: ErrUnsupported},
		{name: "pixel budget", source: bytes.NewReader(pngDimensions(10000, 10000)), want: ErrTooLarge},
		{name: "dimension budget", source: bytes.NewReader(pngDimensions(16_385, 40)), want: ErrTooLarge},
		{
			name:   "byte budget",
			source: io.LimitReader(io.MultiReader(bytes.NewReader(pngDimensions(16, 16)), repeatingBytes{}), MaxSourceBytes+1),
			want:   ErrTooLarge,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Generate(context.Background(), test.source, VariantCover)
			if !errors.Is(err, test.want) {
				t.Fatalf("Generate returned %v, want %v", err, test.want)
			}
		})
	}
}

func TestGenerateRejectsFromHeaderWithoutReadingSourceBody(t *testing.T) {
	readErr := errors.New("unexpected read after source header")
	for _, test := range []struct {
		header []byte
		want   error
	}{
		{[]byte("unsupported file format"), ErrUnsupported},
		{pngDimensions(10000, 10000), ErrTooLarge},
	} {
		source := io.MultiReader(bytes.NewReader(test.header), failingReader{readErr})
		_, err := Generate(context.Background(), source, VariantGrid)
		if !errors.Is(err, test.want) {
			t.Fatalf("Generate returned %v, want %v", err, test.want)
		}
	}

	source := io.MultiReader(bytes.NewReader(pngDimensions(16, 16)), failingReader{readErr})
	_, err := Generate(context.Background(), source, VariantGrid)
	if !errors.Is(err, readErr) {
		t.Fatalf("Generate returned %v, want original read error", err)
	}
}

func TestGeneratePreservesCancellationAndReadErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Generate(ctx, strings.NewReader("should not read"), VariantGrid)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Generate returned %v, want cancellation", err)
	}
	readErr := errors.New("object read failed")
	_, err = Generate(context.Background(), failingReader{readErr}, VariantGrid)
	if !errors.Is(err, readErr) {
		t.Fatalf("Generate returned %v, want original read error", err)
	}
}

func TestReadPNGAndWebPOrientation(t *testing.T) {
	exif := orientationTIFF(binary.BigEndian, 8)
	pngWithEXIF := append(pngDimensions(16, 16), pngChunk("eXIf", exif)...)
	if got := readOrientation(pngWithEXIF, "png"); got != 8 {
		t.Fatalf("PNG orientation = %d, want 8", got)
	}
	webp := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(12+len(exif)))...)
	webp = append(webp, []byte("WEBPEXIF")...)
	webp = append(binary.LittleEndian.AppendUint32(webp, uint32(len(exif))), exif...)
	if got := readOrientation(webp, "webp"); got != 8 {
		t.Fatalf("WebP orientation = %d, want 8", got)
	}
	webp = webp[:len(webp)-1]
	if got := readOrientation(webp, "webp"); got != 1 {
		t.Fatalf("truncated WebP orientation = %d, want unchanged", got)
	}
}

func generateGridTestImage(t *testing.T, data []byte, contentType string) image.Image {
	t.Helper()
	return generateTestImage(t, data, VariantGrid, contentType, image.Pt(Size, Size))
}

func generateTestImage(t *testing.T, data []byte, variant Variant, contentType string, size image.Point) image.Image {
	t.Helper()
	result, err := Generate(context.Background(), bytes.NewReader(data), variant)
	if err != nil {
		t.Fatal(err)
	}
	if result.ContentType != contentType {
		t.Fatalf("content type = %q, want %q", result.ContentType, contentType)
	}
	thumb, _, err := image.Decode(bytes.NewReader(result.Bytes))
	if err != nil {
		t.Fatal(err)
	}
	if thumb.Bounds().Size() != size {
		t.Fatalf("thumbnail size = %v, want %v", thumb.Bounds().Size(), size)
	}
	return thumb
}

func requireColor(t *testing.T, value color.Color, want color.NRGBA) {
	t.Helper()
	got := color.NRGBAModel.Convert(value).(color.NRGBA)
	near := func(a, b uint8) bool { return int(a)-int(b) >= -3 && int(a)-int(b) <= 3 }
	if !near(got.R, want.R) || !near(got.G, want.G) || !near(got.B, want.B) || !near(got.A, want.A) {
		t.Fatalf("color = %#v, want %#v", got, want)
	}
}

func pngDimensions(width, height uint32) []byte {
	header := binary.BigEndian.AppendUint32(nil, width)
	header = binary.BigEndian.AppendUint32(header, height)
	header = append(header, 8, 6, 0, 0, 0)
	return append([]byte("\x89PNG\r\n\x1a\n"), pngChunk("IHDR", header)...)
}

func pngChunk(kind string, data []byte) []byte {
	payload := append([]byte(kind), data...)
	chunk := append(binary.BigEndian.AppendUint32(nil, uint32(len(data))), payload...)
	return binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(payload))
}

func orientationTIFF(order binary.ByteOrder, orientation uint16) []byte {
	tiff := make([]byte, 26)
	copy(tiff, "II")
	if order == binary.BigEndian {
		copy(tiff, "MM")
	}
	order.PutUint16(tiff[2:4], 42)
	order.PutUint32(tiff[4:8], 8)
	order.PutUint16(tiff[8:10], 1)
	order.PutUint16(tiff[10:12], 0x0112)
	order.PutUint16(tiff[12:14], 3)
	order.PutUint32(tiff[14:18], 1)
	order.PutUint16(tiff[18:20], orientation)
	return tiff
}

type repeatingBytes struct{}

func (repeatingBytes) Read(data []byte) (int, error) {
	clear(data)
	return len(data), nil
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }
