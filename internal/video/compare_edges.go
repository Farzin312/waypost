package video

import (
	"image"
	"image/color"
	"math"
	"slices"
)

// Edges that agree add up to near white. Edges that moved leave a cyan line
// where the reference has one and a magenta line where the candidate has it.
var (
	compareGround = color.RGBA{18, 18, 22, 255}
	compareRef    = color.RGBA{0, 220, 240, 255}
	compareCand   = color.RGBA{240, 60, 220, 255}
)

const (
	edgeNoise = 1.0  // a gradient this weak is not a line
	edgeFloor = 10.0 // about three levels of brightness; keeps a flat card flat
)

// overlayEdges needs two tiles of the same size.
func overlayEdges(ref, cand *image.RGBA) *image.RGBA {
	a, b := edgeMap(ref), edgeMap(cand)
	out := image.NewRGBA(ref.Rect)
	ground := [3]uint8{compareGround.R, compareGround.G, compareGround.B}
	first := [3]uint8{compareRef.R, compareRef.G, compareRef.B}
	second := [3]uint8{compareCand.R, compareCand.G, compareCand.B}
	for i := range a {
		for c := range 3 {
			g := float64(ground[c])
			v := g + a[i]*(float64(first[c])-g) + b[i]*(float64(second[c])-g)
			out.Pix[4*i+c] = uint8(math.Round(min(255, max(0, v))))
		}
		out.Pix[4*i+3] = 255
	}
	return out
}

// edgeMap gives the strength of each edge from 0 to 1. Each picture is measured
// against its own strong edges, or a grey blockout would vanish beside ink.
func edgeMap(tile *image.RGBA) []float64 {
	width, height := tile.Rect.Dx(), tile.Rect.Dy()
	luma := make([]float64, width*height)
	for i := range luma {
		p := tile.Pix[4*i:]
		luma[i] = (54*float64(p[0]) + 183*float64(p[1]) + 19*float64(p[2])) / 256
	}
	// Weights the 3x3 neighbours of each pixel and repeats the border outward.
	around := func(from []float64, x, y int, weights *[9]float64) (sum float64) {
		for k, weight := range weights {
			if weight != 0 {
				at := min(height-1, max(0, y+k/3-1))*width + min(width-1, max(0, x+k%3-1))
				sum += weight * from[at]
			}
		}
		return sum
	}
	blur := &[9]float64{1. / 16, 2. / 16, 1. / 16, 2. / 16, 4. / 16, 2. / 16, 1. / 16, 2. / 16, 1. / 16}
	across := &[9]float64{-1, 0, 1, -2, 0, 2, -1, 0, 1}
	down := &[9]float64{-1, -2, -1, 0, 0, 0, 1, 2, 1}

	soft, edges := make([]float64, len(luma)), make([]float64, len(luma))
	for i := range soft {
		soft[i] = around(luma, i%width, i/width, blur)
	}
	var strong []float64
	for i := range edges {
		x, y := i%width, i/width
		edges[i] = math.Hypot(around(soft, x, y, across), around(soft, x, y, down))
		if edges[i] > edgeNoise {
			strong = append(strong, edges[i])
		}
	}
	// The 99th percentile of the edges alone: a few thin lines are under 1% of a
	// picture, and one bright speck should not dim the rest.
	scale := edgeFloor
	if len(strong) > 0 {
		slices.Sort(strong)
		scale = max(scale, strong[(len(strong)-1)*99/100])
	}
	for i := range edges {
		edges[i] = min(1, edges[i]/scale)
	}
	return edges
}
