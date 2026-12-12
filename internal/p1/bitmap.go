package p1

import (
	"image"
	"image/color"
)

// Bitmap is a 1-bit image laid out like Pillow's mode "1": rows padded to whole
// bytes, MSB first, bit 1 = white and bit 0 = black. Padding bits are 0.
type Bitmap struct {
	W, H     int
	RowBytes int
	Pix      []byte
}

// NewBitmap returns an all-white bitmap (padding bits of each row stay 0, like Pillow).
func NewBitmap(w, h int) *Bitmap {
	rb := (w + 7) / 8
	b := &Bitmap{W: w, H: h, RowBytes: rb, Pix: make([]byte, rb*h)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			b.setBit(x, y, true)
		}
	}
	return b
}

func (b *Bitmap) setBit(x, y int, white bool) {
	i := y*b.RowBytes + x/8
	m := byte(0x80) >> uint(x%8)
	if white {
		b.Pix[i] |= m
	} else {
		b.Pix[i] &^= m
	}
}

// Black reports whether pixel (x, y) is black.
func (b *Bitmap) Black(x, y int) bool {
	return b.Pix[y*b.RowBytes+x/8]&(byte(0x80)>>uint(x%8)) == 0
}

// SetBlack paints pixel (x, y); out-of-range coordinates are ignored.
func (b *Bitmap) SetBlack(x, y int, black bool) {
	if x < 0 || y < 0 || x >= b.W || y >= b.H {
		return
	}
	b.setBit(x, y, !black)
}

// FillRect paints the inclusive rectangle [x0..x1] x [y0..y1].
func (b *Bitmap) FillRect(x0, y0, x1, y1 int, black bool) {
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			b.SetBlack(x, y, black)
		}
	}
}

// FromImage converts any image to a Bitmap; luminance >= 128 is white.
func FromImage(img image.Image) *Bitmap {
	r := img.Bounds()
	b := NewBitmap(r.Dx(), r.Dy())
	for y := 0; y < r.Dy(); y++ {
		for x := 0; x < r.Dx(); x++ {
			g := color.GrayModel.Convert(img.At(r.Min.X+x, r.Min.Y+y)).(color.Gray)
			b.SetBlack(x, y, g.Y < 128)
		}
	}
	return b
}

// ToImage returns a Gray image (0 = black, 255 = white).
func (b *Bitmap) ToImage() *image.Gray {
	g := image.NewGray(image.Rect(0, 0, b.W, b.H))
	for y := 0; y < b.H; y++ {
		for x := 0; x < b.W; x++ {
			if !b.Black(x, y) {
				g.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	return g
}
