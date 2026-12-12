package thumbnail

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"io"
)

// 大图按行还原，只分配两行原始像素和目标缩略图。像素上限同时约束解压和滤波的 CPU 开销。
const maxScanlinePixels = 96_000_000

// DecodeConfig 已校验 IHDR。仅为 8 位非交错 RGB 和 RGBA 启用逐行缩放。
func largePNGChannels(header []byte) int {
	if len(header) < 33 || header[24] != 8 || header[28] != 0 {
		return 0
	}
	switch header[25] {
	case 2:
		return 3
	case 6:
		return 4
	}
	return 0
}

// 在当前请求独占的原件缓冲中拼合 IDAT，避免为每个块分配或复制一整份压缩流。
func collectPNGData(ctx context.Context, data []byte, channels int) ([]byte, []byte, error) {
	var written int
	var transparency []byte
	var seenData, endedData bool
	for rest := data[33:]; len(rest) >= 12; {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		n := binary.BigEndian.Uint32(rest)
		if uint64(n) > uint64(len(rest)-12) {
			return nil, nil, io.ErrUnexpectedEOF
		}
		body := rest[8 : 8+n]
		if crc32.ChecksumIEEE(rest[4:8+n]) != binary.BigEndian.Uint32(rest[8+n:]) {
			return nil, nil, ErrUnsupported
		}
		kind := string(rest[4:8])
		if kind != "IDAT" && seenData {
			endedData = true
		}
		switch kind {
		case "IDAT":
			if endedData {
				return nil, nil, ErrUnsupported
			}
			seenData = true
			written += copy(data[written:], body)
		case "IEND":
			if written == 0 || n != 0 {
				return nil, nil, ErrUnsupported
			}
			return data[:written], transparency, nil
		case "tRNS":
			if seenData || transparency != nil || channels != 3 || n != 6 {
				return nil, nil, ErrUnsupported
			}
			// RGB 的透明键使用三个 16 位大端数。超出 8 位的键不会匹配任何像素。
			if body[0]|body[2]|body[4] == 0 {
				transparency = []byte{body[1], body[3], body[5]}
			}
		case "PLTE":
			if seenData || n == 0 || n%3 != 0 || n > 768 {
				return nil, nil, ErrUnsupported
			}
		default:
			if rest[4]&0x20 == 0 {
				return nil, nil, ErrUnsupported
			}
		}
		rest = rest[12+n:]
	}
	return nil, nil, io.ErrUnexpectedEOF
}

func scaleLargePNG(ctx context.Context, data []byte, cfg image.Config, variant Variant) (*image.NRGBA, error) {
	channels := largePNGChannels(data)
	compressed, transparent, err := collectPNGData(ctx, data, channels)
	if err != nil {
		return nil, err
	}
	stream, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	crop, size := thumbnailGeometry(image.Rect(0, 0, cfg.Width, cfg.Height), variant)
	thumb := image.NewNRGBA(image.Rectangle{Max: size})
	row := make([]byte, 1+cfg.Width*channels)
	prev := make([]byte, len(row))
	// 同一目标像素按面积累计预乘颜色，避免把透明背景混成黑边。
	bins := make([]pngArea, size.X)
	for y := 0; y < cfg.Height; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(stream, row); err != nil {
			return nil, err
		}
		if !unfilterPNG(row[1:], prev[1:], channels, row[0]) {
			return nil, ErrUnsupported
		}
		if y >= crop.Min.Y && y < crop.Max.Y {
			dy := ((y-crop.Min.Y+1)*size.Y - 1) / crop.Dy()
			startY := crop.Min.Y + dy*crop.Dy()/size.Y
			endY := crop.Min.Y + (dy+1)*crop.Dy()/size.Y
			for dx := range bins {
				start := crop.Min.X + dx*crop.Dx()/size.X
				end := crop.Min.X + (dx+1)*crop.Dx()/size.X
				bins[dx].add(row[1+start*channels:1+end*channels], channels, transparent)
				if y+1 == endY {
					thumb.SetNRGBA(dx, dy, bins[dx].color((end-start)*(endY-startY)))
					bins[dx] = pngArea{}
				}
			}
		}
		row, prev = prev, row
	}
	// 确认最后一行之后是 zlib 校验和及流末尾。
	if _, err := io.ReadFull(stream, row[:1]); err != io.EOF {
		return nil, ErrUnsupported
	}
	return thumb, nil
}

type pngArea struct{ r, g, b, a uint64 }

func (p *pngArea) add(pixels []byte, channels int, transparent []byte) {
	for len(pixels) >= channels {
		r, g, b := uint64(pixels[0]), uint64(pixels[1]), uint64(pixels[2])
		a := uint64(255)
		if channels == 4 {
			a = uint64(pixels[3])
		} else if transparent != nil && bytes.Equal(pixels[:3], transparent) {
			a = 0
		}
		p.r += r * a
		p.g += g * a
		p.b += b * a
		p.a += a
		pixels = pixels[channels:]
	}
}

func (p pngArea) color(count int) color.NRGBA {
	if p.a == 0 {
		return color.NRGBA{}
	}
	return color.NRGBA{
		R: uint8((p.r + p.a/2) / p.a), G: uint8((p.g + p.a/2) / p.a), B: uint8((p.b + p.a/2) / p.a),
		A: uint8((p.a + uint64(count)/2) / uint64(count)),
	}
}

func unfilterPNG(row, prev []byte, channels int, filter byte) bool {
	switch filter {
	case 0:
	case 1:
		for i := channels; i < len(row); i++ {
			row[i] += row[i-channels]
		}
	case 2:
		for i := range row {
			row[i] += prev[i]
		}
	case 3, 4:
		for i := range row {
			var left, upperLeft byte
			if i >= channels {
				left, upperLeft = row[i-channels], prev[i-channels]
			}
			if filter == 3 {
				row[i] += byte((int(left) + int(prev[i])) / 2)
			} else {
				row[i] += paethPredict(left, prev[i], upperLeft)
			}
		}
	default:
		return false
	}
	return true
}

func paethPredict(left, up, corner byte) byte {
	a, b, c := int(left), int(up), int(corner)
	p := a + b - c
	da, db, dc := max(p-a, a-p), max(p-b, b-p), max(p-c, c-p)
	if da <= db && da <= dc {
		return left
	}
	if db <= dc {
		return up
	}
	return corner
}
