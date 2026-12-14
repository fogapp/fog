package people

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestNormalizeAvatarCropsAndScales(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 800, 400))
	for x := 0; x < 800; x++ {
		for y := 0; y < 400; y++ {
			c := color.RGBA{0, 0, 255, 255} // the centre square is blue
			if x < 200 || x >= 600 {
				c = color.RGBA{255, 0, 0, 255} // the sides, cropped away, red
			}
			src.Set(x, y, c)
		}
	}
	var in bytes.Buffer
	jpeg.Encode(&in, src, &jpeg.Options{Quality: 95})
	out, err := NormalizeAvatar(in.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("not a PNG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != AvatarSize || b.Dy() != AvatarSize {
		t.Fatalf("size = %v", b)
	}
	if r, _, bl, _ := img.At(2, AvatarSize/2).RGBA(); r > 0x4000 || bl < 0xc000 {
		t.Fatalf("the left edge kept the cropped-away side: r=%x b=%x", r, bl)
	}
}

func TestNormalizeAvatarRefuses(t *testing.T) {
	for name, b := range map[string][]byte{
		"empty": nil,
		"svg":   []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"text":  []byte("hello"),
		"huge":  make([]byte, AvatarMaxBytes+1),
	} {
		if _, err := NormalizeAvatar(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNormalizeAvatarKeepsASmallPictureSmall(t *testing.T) {
	var in bytes.Buffer
	png.Encode(&in, image.NewGray(image.Rect(0, 0, 40, 60)))
	out, err := NormalizeAvatar(in.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := png.DecodeConfig(bytes.NewReader(out))
	if cfg.Width != 40 || cfg.Height != 40 {
		t.Fatalf("size = %dx%d", cfg.Width, cfg.Height)
	}
}
