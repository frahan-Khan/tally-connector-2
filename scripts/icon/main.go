// Command icon draws the connector's icon (a sheet with a link arrow) as a 256x256 PNG for go-winres.
//
//	go run ./scripts/icon out.png
package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
)

func main() {
	const n = 256
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	blue := color.NRGBA{0x1F, 0x5A, 0x8A, 0xFF}
	white := color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF}
	green := color.NRGBA{0x2E, 0xB8, 0x72, 0xFF}
	r := 44.0 // corner radius
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if inRounded(float64(x), float64(y), 8, 8, n-8, n-8, r) {
				img.Set(x, y, blue)
			}
		}
	}
	// the sheet: a white rectangle with a 3x4 grid
	fill(img, 52, 60, 170, 196, white)
	for _, y := range []int{94, 128, 162} {
		fill(img, 52, y, 170, y+4, blue)
	}
	for _, x := range []int{92, 130} {
		fill(img, x, 60, x+4, 196, blue)
	}
	// the arrow to TallyPrime
	fill(img, 150, 118, 200, 138, green)
	for i := 0; i < 34; i++ {
		fill(img, 196+i/2, 94+i, 198+i/2, 162-i, green)
	}
	f, err := os.Create(os.Args[1])
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		panic(err)
	}
}

func fill(img *image.NRGBA, x0, y0, x1, y1 int, c color.NRGBA) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.Set(x, y, c)
		}
	}
}

func inRounded(x, y, x0, y0, x1, y1, r float64) bool {
	if x < x0 || y < y0 || x >= x1 || y >= y1 {
		return false
	}
	cx, cy := x, y
	switch {
	case x < x0+r:
		cx = x0 + r
	case x > x1-r:
		cx = x1 - r
	}
	switch {
	case y < y0+r:
		cy = y0 + r
	case y > y1-r:
		cy = y1 - r
	}
	return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
}
