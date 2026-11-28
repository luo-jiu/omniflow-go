package thumbnail

import (
	"bytes"
	"encoding/binary"
	"image"
	"io"

	"golang.org/x/image/riff"
)

var exifPrefix = []byte("Exif\x00\x00")

func readOrientation(data []byte, format string) uint16 {
	var metadata []byte
	switch format {
	case "jpeg":
		metadata = jpegExif(data)
	case "png":
		metadata = pngExif(data)
	case "webp":
		metadata = webpExif(data)
	}
	return exifOrientation(bytes.TrimPrefix(metadata, exifPrefix))
}

func jpegExif(data []byte) []byte {
	// APP1 元数据位于 SOI 之后、压缩扫描数据之前。
	if !bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		return nil
	}
	for rest := data[2:]; len(rest) > 0 && rest[0] == 0xff; {
		for len(rest) > 0 && rest[0] == 0xff {
			rest = rest[1:]
		}
		if len(rest) < 3 || rest[0] == 0xda || rest[0] == 0xd9 {
			return nil
		}
		length := int(binary.BigEndian.Uint16(rest[1:3]))
		if length < 2 || length > len(rest)-1 {
			return nil
		}
		payload := rest[3 : length+1]
		if rest[0] == 0xe1 && bytes.HasPrefix(payload, exifPrefix) {
			return payload
		}
		rest = rest[length+1:]
	}
	return nil
}

func pngExif(data []byte) []byte {
	if len(data) < 8 {
		return nil
	}
	for rest := data[8:]; len(rest) >= 12; {
		length := binary.BigEndian.Uint32(rest[:4])
		if uint64(length) > uint64(len(rest)-12) {
			return nil
		}
		switch string(rest[4:8]) {
		case "eXIf":
			return rest[8 : 8+int(length)]
		case "IEND":
			return nil
		}
		rest = rest[12+int(length):]
	}
	return nil
}

func webpExif(data []byte) []byte {
	_, reader, err := riff.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	for {
		chunk, size, payload, err := reader.Next()
		if err != nil {
			return nil
		}
		if chunk == (riff.FourCC{'E', 'X', 'I', 'F'}) {
			// 方向字段通常在 TIFF 首个 IFD，元数据读取不超过 JPEG APP1 上限。
			if size > 65535 {
				return nil
			}
			metadata := make([]byte, size)
			if _, err := io.ReadFull(payload, metadata); err != nil {
				return nil
			}
			return metadata
		}
	}
}

func exifOrientation(tiff []byte) uint16 {
	const unchanged = 1
	if len(tiff) < 8 {
		return unchanged
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return unchanged
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return unchanged
	}
	offset := order.Uint32(tiff[4:8])
	if offset < 8 || uint64(offset) > uint64(len(tiff)-2) {
		return unchanged
	}
	ifd := tiff[offset:]
	entries := order.Uint16(ifd[:2])
	for rest := ifd[2:]; entries > 0 && len(rest) >= 12; entries-- {
		if order.Uint16(rest[:2]) == 0x0112 && order.Uint16(rest[2:4]) == 3 && order.Uint32(rest[4:8]) == 1 {
			value := order.Uint16(rest[8:10])
			if value >= 1 && value <= 8 {
				return value
			}
			return unchanged
		}
		rest = rest[12:]
	}
	return unchanged
}

func orientImage(src *image.NRGBA, orientation uint16) *image.NRGBA {
	if orientation < 2 || orientation > 8 {
		return src
	}
	bounds := src.Bounds()
	size := bounds.Size()
	right, bottom := size.X-1, size.Y-1
	if orientation >= 5 {
		size.X, size.Y = size.Y, size.X
	}
	dst := image.NewNRGBA(image.Rectangle{Max: size})
	for y := range size.Y {
		for x := range size.X {
			var sx, sy int
			switch orientation {
			case 2:
				sx, sy = right-x, y
			case 3:
				sx, sy = right-x, bottom-y
			case 4:
				sx, sy = x, bottom-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, bottom-x
			case 7:
				sx, sy = right-y, bottom-x
			case 8:
				sx, sy = right-y, x
			}
			dst.SetNRGBA(x, y, src.NRGBAAt(bounds.Min.X+sx, bounds.Min.Y+sy))
		}
	}
	return dst
}
