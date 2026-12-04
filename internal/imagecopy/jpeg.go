package imagecopy

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
)

func JPEG(ctx context.Context, body []byte) []byte {
	var decodeConfig func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	switch http.DetectContentType(body) {
	case "image/jpeg":
		decodeConfig, decode = jpeg.DecodeConfig, jpeg.Decode
	case "image/png":
		decodeConfig, decode = png.DecodeConfig, png.Decode
	default:
		return nil
	}
	config, err := decodeConfig(bytes.NewReader(body))
	if err != nil || config.Width < 1 || config.Height < 1 ||
		config.Width > 4096 || config.Height > 4096 || config.Width*config.Height > 4_000_000 || ctx.Err() != nil {
		return nil
	}
	source, err := decode(cancellableReader{ctx, bytes.NewReader(body)})
	if err != nil || source.Bounds().Dx() != config.Width || source.Bounds().Dy() != config.Height {
		return nil
	}
	width, height := config.Width, config.Height
	if largest := max(width, height); largest > 512 {
		width, height = max(1, width*512/largest), max(1, height*512/largest)
	}
	dest := image.NewRGBA(image.Rect(0, 0, width, height))
	for row := range height {
		if ctx.Err() != nil {
			return nil
		}
		for col := range width {
			dest.Set(col, row, source.At(col*config.Width/width, row*config.Height/height))
		}
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, dest, &jpeg.Options{Quality: 75}) != nil || out.Len() > 128<<10 || ctx.Err() != nil {
		return nil
	}
	return out.Bytes()
}

type cancellableReader struct {
	ctx context.Context
	*bytes.Reader
}

func (reader cancellableReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.Reader.Read(buffer)
}
