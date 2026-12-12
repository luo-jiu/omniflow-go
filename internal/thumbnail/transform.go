package thumbnail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// Size 是图集网格缩略图的边长，单位为像素。
	Size = 320
	// maxCoverSize 是归档封面缩略图的最长边，单位为像素。
	maxCoverSize = 640
	// MaxSourceBytes 限制生成时读取的原始对象大小。
	MaxSourceBytes     = 32 << 20
	maxSourcePixels    = 24_000_000
	maxSourceDimension = 16_384
)

// Variant 指定缩略图的裁切和缩放方式。
type Variant string

const (
	// VariantGrid 从图片中心裁切正方形，供图集网格使用。
	VariantGrid Variant = "grid"
	// VariantCover 保留原图比例，供归档封面使用。
	VariantCover Variant = "cover"
)

var (
	// ErrUnsupported 表示文件无法解码为支持的图片。
	ErrUnsupported = errors.New("unsupported thumbnail image")
	// ErrTooLarge 表示原图超出单次生成的资源上限。
	ErrTooLarge = errors.New("thumbnail source is too large")
)

// Rendition 保存已压缩的缩略图和对应的媒体类型。
type Rendition struct {
	Bytes       []byte
	ContentType string
}

// Generate 读取有界图片数据，按指定规格生成缩略图。
func Generate(ctx context.Context, source io.Reader, variant Variant) (Rendition, error) {
	reader := &checkedReader{ctx: ctx, Reader: source}
	remaining := &io.LimitedReader{R: reader, N: MaxSourceBytes + 1}
	var captured bytes.Buffer
	// 先验证图片头，回放解码器读过的所有字节，包括它多读的缓冲数据。
	cfg, format, err := image.DecodeConfig(io.TeeReader(remaining, &captured))
	if captured.Len() > MaxSourceBytes {
		return Rendition{}, ErrTooLarge
	}
	if reader.readErr != nil {
		return Rendition{}, fmt.Errorf("read thumbnail source: %w", reader.readErr)
	}
	if err != nil {
		return Rendition{}, thumbnailDecodeError(ctx, err)
	}
	switch format {
	case "jpeg", "png", "gif", "webp":
	default:
		return Rendition{}, ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return Rendition{}, ErrUnsupported
	}
	if cfg.Width > maxSourceDimension || cfg.Height > maxSourceDimension {
		return Rendition{}, ErrTooLarge
	}
	large := cfg.Width > maxSourcePixels/cfg.Height
	if large && (format != "png" || cfg.Width > maxScanlinePixels/cfg.Height || largePNGChannels(captured.Bytes()) == 0) {
		return Rendition{}, ErrTooLarge
	}

	if _, err := captured.ReadFrom(remaining); err != nil {
		return Rendition{}, fmt.Errorf("read thumbnail source: %w", err)
	}
	if captured.Len() > MaxSourceBytes {
		return Rendition{}, ErrTooLarge
	}
	data := captured.Bytes()
	orientation := readOrientation(data, format)
	var thumb *image.NRGBA
	if large {
		thumb, err = scaleLargePNG(ctx, data, cfg, variant)
	} else {
		thumb, err = scaleImage(ctx, data, variant)
	}
	if err != nil {
		return Rendition{}, thumbnailDecodeError(ctx, err)
	}
	// 在缩放的小图上应用方向，避免再分配一份原尺寸位图。
	thumb = orientImage(thumb, orientation)
	if err := ctx.Err(); err != nil {
		return Rendition{}, err
	}

	var output bytes.Buffer
	contentType := "image/jpeg"
	if thumb.Opaque() {
		err = jpeg.Encode(&output, thumb, &jpeg.Options{Quality: 82})
	} else {
		contentType = "image/png"
		err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&output, thumb)
	}
	if err != nil {
		return Rendition{}, fmt.Errorf("encode thumbnail: %w", err)
	}
	return Rendition{Bytes: output.Bytes(), ContentType: contentType}, nil
}

func scaleImage(ctx context.Context, data []byte, variant Variant) (*image.NRGBA, error) {
	src, _, err := image.Decode(&checkedReader{ctx: ctx, Reader: bytes.NewReader(data)})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if src.Bounds().Empty() {
		return nil, ErrUnsupported
	}
	crop, size := thumbnailGeometry(src.Bounds(), variant)
	thumb := image.NewNRGBA(image.Rectangle{Max: size})
	draw.CatmullRom.Scale(thumb, thumb.Bounds(), src, crop, draw.Src, nil)
	return thumb, nil
}

func thumbnailGeometry(bounds image.Rectangle, variant Variant) (image.Rectangle, image.Point) {
	if variant != VariantCover {
		return centerSquare(bounds), image.Pt(Size, Size)
	}
	size := bounds.Size()
	edge := max(size.X, size.Y)
	if edge <= maxCoverSize {
		return bounds, size
	}
	return bounds, image.Pt(
		max(1, (size.X*maxCoverSize+edge/2)/edge),
		max(1, (size.Y*maxCoverSize+edge/2)/edge),
	)
}

func thumbnailDecodeError(ctx context.Context, err error) error {
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	return fmt.Errorf("%w: %v", ErrUnsupported, err)
}

func centerSquare(bounds image.Rectangle) image.Rectangle {
	edge := min(bounds.Dx(), bounds.Dy())
	start := bounds.Min.Add(image.Pt((bounds.Dx()-edge)/2, (bounds.Dy()-edge)/2))
	return image.Rectangle{Min: start, Max: start.Add(image.Pt(edge, edge))}
}

type checkedReader struct {
	ctx     context.Context
	readErr error
	io.Reader
}

func (r *checkedReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.Reader.Read(data)
	if err != nil && err != io.EOF && r.readErr == nil {
		r.readErr = err
	}
	return n, err
}
