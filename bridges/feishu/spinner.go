package feishu

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"math"
)

// generateSpinnerGIF synthesizes a lightweight 12-frame transparent animated rotating-arc GIF
// (40x40, ~720ms per rotation) using only Go's standard library so Feishu custom_icon actually spins.
func generateSpinnerGIF() ([]byte, error) {
	const (
		size       = 40
		frames     = 12
		delayCs    = 6 // 60ms per frame (~1.4 rotations/sec)
		center     = float64(size-1) / 2.0
		outerR     = 15.5
		innerR     = 10.5
		arcRadians = math.Pi * 1.15
	)

	// Palette: 0=transparent, 1=subtle track ring, 2=tail fade, 3=mid arc, 4=bright head (#60B8E8)
	palette := color.Palette{
		color.RGBA{0, 0, 0, 0},
		color.RGBA{148, 163, 184, 96},
		color.RGBA{125, 196, 236, 175},
		color.RGBA{96, 184, 232, 235},
		color.RGBA{56, 165, 224, 255},
	}

	anim := &gif.GIF{
		LoopCount: 0, // loop forever
		Config: image.Config{
			ColorModel: palette,
			Width:      size,
			Height:     size,
		},
	}

	for f := range frames {
		img := image.NewPaletted(image.Rect(0, 0, size, size), palette)
		headAngle := (float64(f) / float64(frames)) * 2 * math.Pi

		for y := range size {
			dy := float64(y) - center
			for x := range size {
				dx := float64(x) - center
				r := math.Hypot(dx, dy)
				if r < innerR || r > outerR {
					continue
				}
				angle := math.Atan2(dy, dx)
				if angle < 0 {
					angle += 2 * math.Pi
				}
				// Angular distance behind headAngle in [0, 2*pi).
				behind := headAngle - angle
				for behind < 0 {
					behind += 2 * math.Pi
				}
				for behind >= 2*math.Pi {
					behind -= 2 * math.Pi
				}

				switch {
				case behind <= arcRadians*0.35:
					img.SetColorIndex(x, y, 4)
				case behind <= arcRadians*0.70:
					img.SetColorIndex(x, y, 3)
				case behind <= arcRadians:
					img.SetColorIndex(x, y, 2)
				default:
					img.SetColorIndex(x, y, 1)
				}
			}
		}

		anim.Image = append(anim.Image, img)
		anim.Delay = append(anim.Delay, delayCs)
		anim.Disposal = append(anim.Disposal, gif.DisposalBackground)
	}

	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, anim); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
