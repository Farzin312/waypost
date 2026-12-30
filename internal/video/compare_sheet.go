package video

import (
	"fmt"
	"image"
	"image/draw"
	"math"
)

// draw decodes every pair and lays them out in rows of REF, CAND and, when both
// share a shape, EDGE.
func (r *CompareReport) draw(ref, cand *comparedInput) (*image.RGBA, error) {
	refIndices, candIndices := make([]int, len(r.Pairs)), make([]int, len(r.Pairs))
	for i, p := range r.Pairs {
		refIndices[i], candIndices[i] = p.RefIndex, p.CandIndex
	}
	refSize := fitTile(r.Reference.Aspect)
	candSize := refSize // within the 2% that an overlay accepts
	if !r.Overlay {
		candSize = fitTile(r.Candidate.Aspect)
	}
	refTiles, err := ref.tiles(refIndices, refSize.X, refSize.Y)
	if err != nil {
		return nil, err
	}
	candTiles, err := cand.tiles(candIndices, candSize.X, candSize.Y)
	if err != nil {
		return nil, err
	}
	box := image.Pt(max(refSize.X, candSize.X), max(refSize.Y, candSize.Y))
	r.TileWidth, r.TileHeight = box.X, box.Y

	var tiles []*image.RGBA
	var labels []string
	columns := 2
	for i, p := range r.Pairs {
		tiles = append(tiles, padTile(refTiles[i], box), padTile(candTiles[i], box))
		labels = append(labels, "REF "+r.Reference.label(p.RefIndex, p.RefTime), "CAND "+r.Candidate.label(p.CandIndex, p.CandTime))
		if r.Overlay {
			columns = 3
			tiles = append(tiles, overlayEdges(refTiles[i], candTiles[i]))
			labels = append(labels, "EDGE")
		}
	}
	return drawTiles(tiles, labels, columns), nil
}

func (s CompareSource) label(index int, at float64) string {
	if s.Kind == "still" {
		return "STILL"
	}
	return fmt.Sprintf("%d: %.3f", index, at)
}

// fitTile gives the largest size of this shape with a longest side of compareTile.
func fitTile(aspect float64) image.Point {
	if aspect >= 1 {
		return image.Pt(compareTile, max(1, int(math.Round(compareTile/aspect))))
	}
	return image.Pt(max(1, int(math.Round(compareTile*aspect))), compareTile)
}

// padTile centres a picture in the box without scaling it.
func padTile(tile *image.RGBA, box image.Point) *image.RGBA {
	if tile.Rect.Size() == box {
		return tile
	}
	padded := image.NewRGBA(image.Rectangle{Max: box})
	draw.Draw(padded, padded.Rect, image.NewUniform(compareGround), image.Point{}, draw.Src)
	at := box.Sub(tile.Rect.Size()).Div(2)
	draw.Draw(padded, tile.Rect.Add(at), tile, image.Point{}, draw.Src)
	return padded
}
