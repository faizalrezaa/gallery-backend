package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"strings"

	"github.com/buckket/go-blurhash"
	"github.com/chai2010/webp"
	"github.com/disintegration/imaging"

	"github.com/NeoRecasata/film-gallery/backend/internal/config"
)

type Variant struct {
	Data          []byte
	Width, Height int
}

type Processed struct {
	Width, Height       int
	Extension, BlurHash string
	Variants            map[string]*Variant
}

type Processor struct {
	cfg *config.Config
}

func NewProcessor(cfg *config.Config) *Processor { return &Processor{cfg: cfg} }

// Inspect the same bounded file that will be decoded. Use only the matching
// JPEG/PNG parser, never dispatch untrusted headers to other registered codecs.
func (p *Processor) Process(file *io.SectionReader, filename string) (*Processed, error) {
	c := p.cfg
	if file.Size() <= 0 || file.Size() > int64(c.UploadMaxFileMB)<<20 {
		return nil, errors.New("invalid file size")
	}
	ext := strings.ToLower(filepath.Ext(filename))
	var header image.Config
	var err error
	switch ext {
	case ".jpg", ".jpeg":
		header, err = jpeg.DecodeConfig(file)
	case ".png":
		header, err = png.DecodeConfig(file)
	default:
		return nil, errors.New("only JPEG and PNG files are supported")
	}
	if err != nil || header.Width < 1 || header.Height < 1 {
		return nil, errors.New("invalid image or mismatched file extension")
	}
	if header.Width > c.ImageMaxWidth || header.Height > c.ImageMaxHeight || header.Width > c.ImageMaxPixels/header.Height {
		return nil, fmt.Errorf("image exceeds %d × %d or %d pixels", c.ImageMaxWidth, c.ImageMaxHeight, c.ImageMaxPixels)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, err := imaging.Decode(file, imaging.AutoOrientation(true))
	if err != nil {
		return nil, errors.New("invalid image data")
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w > c.ImageMaxWidth || h > c.ImageMaxHeight || !((w == header.Width && h == header.Height) || (w == header.Height && h == header.Width)) {
		return nil, errors.New("invalid oriented dimensions")
	}
	result := &Processed{Width: header.Width, Height: header.Height, Extension: ext, Variants: make(map[string]*Variant, 3)}
	for name, maxWidth := range map[string]int{"thumb": c.ImageThumbWidth, "medium": c.ImageMediumWidth, "full": c.ImageFullWidth} {
		resized := src
		if w > maxWidth {
			resized = imaging.Resize(src, maxWidth, 0, imaging.Lanczos)
		}
		if name == "thumb" {
			result.BlurHash, err = blurhash.Encode(4, 3, imaging.Fit(resized, 400, 400, imaging.Lanczos))
			if err != nil {
				return nil, errors.New("failed to generate blur hash")
			}
		}
		var buf bytes.Buffer
		if err := webp.Encode(&buf, resized, &webp.Options{Quality: 85}); err != nil {
			return nil, fmt.Errorf("failed to encode %s", name)
		}
		result.Variants[name] = &Variant{Data: buf.Bytes(), Width: resized.Bounds().Dx(), Height: resized.Bounds().Dy()}
	}
	return result, nil
}
