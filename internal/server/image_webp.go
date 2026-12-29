package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"

	"github.com/gen2brain/gav1d/avif"
	"github.com/jotadrilo/webp/encode"
	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/webp"
	"github.com/whhhh1500/goimgtools"
	"github.com/whhhh1500/goimgtools/pipeline"

	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const (
	maxWebPDimension = 1<<14 - 1
	maxInputPixels   = maxWebPDimension * maxWebPDimension
)

func encodeWebP(ctx context.Context, data []byte, target *platform.ImageSize) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	src, err := webPPixels(ctx, data, target)
	if err != nil {
		return nil, err
	}
	return encodeWebPPixels(ctx, src)
}

func webPPixels(ctx context.Context, data []byte, target *platform.ImageSize) (image.Image, error) {
	var recipe *goimgtools.Image
	var info goimgtools.Info
	var err error

	jpeg := bytes.HasPrefix(data, []byte("\xff\xd8"))
	png := bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n"))
	isAVIF := len(data) >= 12 && string(data[4:8]) == "ftyp"
	isTIFF := bytes.HasPrefix(data, []byte("II*\x00")) || bytes.HasPrefix(data, []byte("MM\x00*"))
	switch {
	case isAVIF:
		cfg, e := avif.DecodeConfig(bytes.NewReader(data))
		if e != nil {
			return nil, fmt.Errorf("Input buffer has corrupt header: %w", e)
		}
		info.Width, info.Height = cfg.Width, cfg.Height
		recipe = goimgtools.FromSource(func(env *pipeline.Env) (pipeline.Source, error) {
			m, ci, err := avif.DecodeColor(bytes.NewReader(data), avif.Options{FrameSizeLimit: maxInputPixels})
			if err != nil {
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return avifPixels(m, ci, env), nil
		}).WithContext(ctx)
	case png, jpeg, isTIFF,
		bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")),
		len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP",
		bytes.Contains(data[:min(len(data), 1000)], []byte("<svg")):
		if jpeg {
			scan := jpegScan(data)
			if scan == nil {
				return nil, errors.New("Input buffer has corrupt header: VipsJpeg: premature end of JPEG image")
			}
			if !bytes.Contains(scan, []byte{0xff, 0xd9}) {
				return nil, errors.New("VipsJpeg: premature end of JPEG image")
			}
		}
		recipe = goimgtools.FromBytes(data).WithContext(ctx).LimitInputPixels(maxInputPixels)
		info, err = recipe.Metadata()
		if errors.Is(err, goimgtools.ErrPixelLimit) {
			return nil, errors.New("Input image exceeds pixel limit")
		}
		// Some TIFF writers leave the sample layout to the individual JPEG
		// strips. The regular TIFF reader requires it in the directory.
		if isTIFF && errors.Is(err, goimgtools.ErrFormat) {
			if d, ok := jpegTIFFDirectory(data); ok {
				cfg, e := d.config()
				if e != nil {
					return nil, e
				}
				info.Width, info.Height = cfg.Width, cfg.Height
				recipe = goimgtools.FromSource(func(env *pipeline.Env) (pipeline.Source, error) {
					m, err := d.decode(ctx)
					if err != nil {
						return nil, err
					}
					return pipeline.FromImage(m, env), nil
				}).WithContext(ctx)
				err = nil
			}
		}
		if err != nil {
			return nil, fmt.Errorf("Input buffer has corrupt header: %w", err)
		}
	default:
		return nil, errors.New("Input buffer contains unsupported image format")
	}
	width, height := info.Width, info.Height
	if width <= 0 || height <= 0 {
		return nil, errors.New("Input buffer has corrupt header: invalid image size")
	}
	if width > maxInputPixels/height {
		return nil, errors.New("Input image exceeds pixel limit")
	}
	w, h := resizeDimensions(width, height, target)
	if max(w, h) > maxWebPDimension {
		return nil, errors.New("Processed image is too large for the WebP format")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w != width || h != height {
		// Sharp converts tagged pixels before resampling. Wrapping a JPEG
		// would disable reduced IDCT, which starts at a 3x reduction.
		if isAVIF || info.HasICC && (!jpeg || max(float64(width)/target.Width, float64(height)/target.Height) < 3) {
			recipe = goimgtools.FromSource(recipe.ToSRGB().Stream).WithContext(ctx)
		}
		recipe.Resize(int(target.Width), int(target.Height), goimgtools.ResizeOptions{
			Method: goimgtools.MethodLibvips, Kernel: goimgtools.KernelLanczos3,
			FastShrinkOnLoad: true, WithoutEnlargement: true,
		})
	}
	// ToImage accounts for the whole output in addition to the strip buffers.
	src, err := recipe.MemoryLimit(goimgtools.DefaultMemoryLimit + 8*int64(w)*int64(h)).ToSRGB().ToImage()
	if err != nil && png && errors.Is(err, goimgtools.ErrFormat) {
		return nil, errors.New("vipspng: libpng read error")
	}
	return src, err
}

type profiledPixels struct {
	pipeline.Source
	icc []byte
}

func (p profiledPixels) Meta() pipeline.Meta { return pipeline.Meta{ICC: p.icc} }

func avifPixels(m image.Image, ci avif.ColorInfo, env *pipeline.Env) pipeline.Source {
	src := pipeline.FromImage(m, env)
	profile := ci.ICCP
	// CICP 12/13 specifies P3-D65 primaries with the sRGB transfer curve.
	if len(profile) == 0 && ci.Primaries == 12 && ci.Transfer == 13 {
		profile = goimgtools.ProfileDisplayP3()
	}
	if len(profile) == 0 || len(profile) > pipeline.MaxMetaBytes {
		return src
	}
	return profiledPixels{src, profile}
}

// Use the bit-exact libwebp port for thumbnails. Above 128x128 pixels its
// extra CPU time grows from a few milliseconds to hundreds on megapixel images.
func encodeWebPPixels(ctx context.Context, src image.Image) ([]byte, error) {
	var out bytes.Buffer
	if b := src.Bounds(); b.Dx()*b.Dy() <= 128*128 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := encode.Encode(&out, src, &encode.Options{Quality: platform.WebPQuality, Method: 4}); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return out.Bytes(), nil
	}
	opts, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, platform.WebPQuality)
	if err != nil {
		return nil, err
	}
	opts.Method = 4
	if err = webp.EncodeContext(ctx, &out, src, opts); err != nil {
		return nil, err
	}
	encoded := out.Bytes()
	alignVP8Chunk(encoded)
	return encoded, nil
}

// The reference muxer includes the final zero padding byte in the VP8 payload
// size. Both layouts occupy the same number of bytes in the RIFF container.
func alignVP8Chunk(data []byte) {
	for pos := 12; pos+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[pos+4:]))
		end := pos + 8 + size
		if string(data[pos:pos+4]) == "VP8 " {
			if size%2 != 0 && end+1 == len(data) && data[end] == 0 {
				binary.LittleEndian.PutUint32(data[pos+4:], uint32(size+1))
			}
			return
		}
		pos = end + size%2
	}
}
