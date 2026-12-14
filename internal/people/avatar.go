package people

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif" // the decoders a picture may arrive in
	_ "image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Avatar limits. A picture arrives as the browser cropped it, but fog
// trusts none of that: whatever comes in is decoded, cropped square,
// scaled and re-encoded here, so what is served is pixels fog drew — no
// metadata, no location, no SVG, nothing a browser could run.
const (
	// AvatarMaxBytes is the most an upload may be.
	AvatarMaxBytes = 4 << 20
	// AvatarSize is the served picture's side: crisp at the 80px the
	// sign-in page draws it, at twice the density.
	AvatarSize = 256
	// avatarMaxPixels refuses a decompression bomb before it is decoded.
	avatarMaxPixels = 40_000_000
)

// ErrAvatar is a picture fog can't use.
var ErrAvatar = errors.New("that picture couldn't be read: use a PNG, JPEG, GIF or WebP")

// NormalizeAvatar turns an uploaded picture into the PNG fog serves: the
// centre square, AvatarSize on a side.
func NormalizeAvatar(b []byte) ([]byte, error) {
	if len(b) == 0 || len(b) > AvatarMaxBytes {
		return nil, ErrAvatar
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > avatarMaxPixels {
		return nil, ErrAvatar
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, ErrAvatar
	}
	r := src.Bounds()
	side := min(r.Dx(), r.Dy())
	crop := image.Rect(0, 0, side, side).Add(image.Pt(r.Min.X+(r.Dx()-side)/2, r.Min.Y+(r.Dy()-side)/2))
	size := min(side, AvatarSize)
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Src, nil)
	var out bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
