package detect

import (
	"bytes"
	"math"
)

// MotionScore compares two raw RGB frames and returns a normalized score
// between 0.0 (identical) and 1.0 (completely different).
// Both frames must be the same length (width * height * 3 for RGB24).
func MotionScore(prev, curr []byte) float64 {
	if len(prev) != len(curr) || len(prev) == 0 {
		return 0
	}

	var totalDiff uint64
	pixels := len(prev) / 3

	for i := 0; i < len(prev); i += 3 {
		// Average the RGB channels for a simple luminance approximation
		prevLum := int(prev[i]) + int(prev[i+1]) + int(prev[i+2])
		currLum := int(curr[i]) + int(curr[i+1]) + int(curr[i+2])
		diff := prevLum - currLum
		if diff < 0 {
			diff = -diff
		}
		totalDiff += uint64(diff)
	}

	// Normalize: max diff per pixel is 255*3 = 765
	maxDiff := float64(pixels) * 765.0
	score := float64(totalDiff) / maxDiff

	return math.Min(score, 1.0)
}

// MotionRegion represents a contiguous area of detected motion.
type MotionRegion struct {
	Box   [4]int // x1, y1, x2, y2
	Area  int
	Score float64 // fraction of pixels above threshold within the region
}

// MotionDetector performs contour-based motion detection using a running
// background model with adaptive alpha blending.
type MotionDetector struct {
	threshold uint8
	minArea   int
	// bgAlpha is the blending factor and bg the background model, one grey
	// level per pixel, both in fixed point with bgFracBits fractional bits.
	bgAlpha int64
	bg      []int32
	width   int

	// Pre-allocated working buffers, sized on first Detect call.
	blurred      []uint8
	binary       []uint8
	labels       []int
	components   []motionComponent
	lastCoverage float64
}

// fixedBlend returns the blending factor as a fixed-point fraction, held to
// the range 0 to 1. A positive factor too small to represent becomes the
// smallest step, so a background meant to adapt slowly is never frozen. A
// factor that is not a number gives a static background.
func fixedBlend(alpha float64) int64 {
	if math.IsNaN(alpha) || alpha <= 0 {
		return 0
	}
	return max(int64(math.Round(min(alpha, 1)*(1<<bgFracBits))), 1)
}

// NewMotionDetector creates a MotionDetector.
// threshold: pixel difference threshold for binary mask (0-255).
// minArea: minimum number of pixels for a motion region to be reported.
// bgAlpha: blending factor for background update (0.0 = static, 1.0 = instant).
func NewMotionDetector(threshold uint8, minArea int, bgAlpha float64) *MotionDetector {
	return &MotionDetector{
		threshold: threshold,
		minArea:   minArea,
		bgAlpha:   fixedBlend(bgAlpha),
	}
}

// bgFracBits is the number of fractional bits in the background model. A grey
// level shifted by it stays inside an int32, and with 16 bits the smallest
// blending step is far below one grey level for any usable blending factor.
const bgFracBits = 16

// Detect processes a frame of one grey level per pixel, such as the luma plane
// of a decoded picture, and returns bounding boxes of motion regions. It does
// not keep the frame.
func (m *MotionDetector) Detect(gray []byte, width, height int) []MotionRegion {
	pixels := width * height
	if width <= 0 || height <= 0 || pixels <= 0 || len(gray) != pixels {
		return nil
	}

	// Ensure working buffers are allocated and correctly sized.
	if cap(m.blurred) < pixels {
		m.blurred = make([]uint8, pixels)
		m.binary = make([]uint8, pixels)
	}
	m.blurred = m.blurred[:pixels]
	m.binary = m.binary[:pixels]

	// Initialize background model on first frame
	if len(m.bg) != pixels || m.width != width {
		m.width = width
		m.bg = make([]int32, pixels)
		for i, v := range gray {
			m.bg[i] = int32(v) << bgFracBits
		}
		m.lastCoverage = 0
		return nil
	}

	// Apply 3x3 box blur to reduce noise
	boxBlur3x3(gray, m.blurred, width, height)

	// One pass marks every pixel that differs from the background by more
	// than the threshold and then blends the pixel into the background. The
	// pass is free of branches: on a quiet scene the sign of the difference is
	// sensor noise, which a branch predictor cannot follow.
	bg := m.bg[:pixels]
	blurred := m.blurred[:pixels]
	binary := m.binary[:pixels]
	threshold := int32(m.threshold) << bgFracBits
	alpha := m.bgAlpha
	var totalFG int
	n := len(blurred)
	i := 0
	if alpha == 0 {
		// Static background: the blend step is exactly a no-op, so only
		// classify foreground pixels.
		for i, v := range blurred {
			diff := int32(v)<<bgFracBits - bg[i]
			sign := diff >> 31
			magnitude := (diff ^ sign) - sign
			fg := uint8(uint32(threshold-magnitude) >> 31)
			binary[i] = fg
			totalFG += int(fg)
		}
	} else {
		for ; i+3 < n; i += 4 {
			{
				idx := i + 0
				v := blurred[idx]
				level := bg[idx]
				diff := int32(v)<<bgFracBits - level
				sign := diff >> 31
				magnitude := (diff ^ sign) - sign
				fg := uint8(uint32(threshold-magnitude) >> 31)
				binary[idx] = fg
				totalFG += int(fg)
				awayFromZero := int64(^sign) & (1<<bgFracBits - 1)
				bg[idx] = level + int32((int64(diff)*alpha+awayFromZero)>>bgFracBits)
			}
			{
				idx := i + 1
				v := blurred[idx]
				level := bg[idx]
				diff := int32(v)<<bgFracBits - level
				sign := diff >> 31
				magnitude := (diff ^ sign) - sign
				fg := uint8(uint32(threshold-magnitude) >> 31)
				binary[idx] = fg
				totalFG += int(fg)
				awayFromZero := int64(^sign) & (1<<bgFracBits - 1)
				bg[idx] = level + int32((int64(diff)*alpha+awayFromZero)>>bgFracBits)
			}
			{
				idx := i + 2
				v := blurred[idx]
				level := bg[idx]
				diff := int32(v)<<bgFracBits - level
				sign := diff >> 31
				magnitude := (diff ^ sign) - sign
				fg := uint8(uint32(threshold-magnitude) >> 31)
				binary[idx] = fg
				totalFG += int(fg)
				awayFromZero := int64(^sign) & (1<<bgFracBits - 1)
				bg[idx] = level + int32((int64(diff)*alpha+awayFromZero)>>bgFracBits)
			}
			{
				idx := i + 3
				v := blurred[idx]
				level := bg[idx]
				diff := int32(v)<<bgFracBits - level
				sign := diff >> 31
				magnitude := (diff ^ sign) - sign
				fg := uint8(uint32(threshold-magnitude) >> 31)
				binary[idx] = fg
				totalFG += int(fg)
				awayFromZero := int64(^sign) & (1<<bgFracBits - 1)
				bg[idx] = level + int32((int64(diff)*alpha+awayFromZero)>>bgFracBits)
			}
		}
		for ; i < n; i++ {
			v := blurred[i]
			level := bg[i]
			diff := int32(v)<<bgFracBits - level
			sign := diff >> 31
			magnitude := (diff ^ sign) - sign
			fg := uint8(uint32(threshold-magnitude) >> 31)
			binary[i] = fg
			totalFG += int(fg)
			awayFromZero := int64(^sign) & (1<<bgFracBits - 1)
			bg[i] = level + int32((int64(diff)*alpha+awayFromZero)>>bgFracBits)
		}
	}

	m.lastCoverage = float64(totalFG) / float64(pixels)

	if totalFG == 0 || totalFG < m.minArea {
		return nil
	}

	// Connected component labeling to find contiguous motion regions
	// Empty rows cannot connect regions. Skip them without branching on
	// sensor noise in the per-pixel background pass.
	first := bytes.IndexByte(binary, 1) / width
	last := bytes.LastIndexByte(binary, 1) / width
	regions := m.connectedComponents(width, first, last+1)

	// Compute score for each region
	for i := range regions {
		r := &regions[i]
		regionPixels := (r.Box[2] - r.Box[0]) * (r.Box[3] - r.Box[1])
		if regionPixels > 0 {
			r.Score = float64(r.Area) / float64(regionPixels)
		}
	}

	return regions
}

// boxBlur3x3 writes into dst the mean of each src pixel and its neighbours.
// A pixel on the border averages only the neighbours that exist.
//
// Nearly every pixel is interior, with all nine neighbours present, so those
// are summed from three row slices without a bounds or edge test per
// neighbour; the border goes through blurBorderPixel.
func boxBlur3x3(src, dst []uint8, w, h int) {
	if w <= 0 || h <= 0 {
		return
	}
	// A single column has no interior and no second column to start the sums from.
	if w < 2 {
		for y := range h {
			for x := range w {
				dst[y*w+x] = blurBorderPixel(src, w, h, x, y)
			}
		}
		return
	}
	for x := range w {
		dst[x] = blurBorderPixel(src, w, h, x, 0)
		dst[(h-1)*w+x] = blurBorderPixel(src, w, h, x, h-1)
	}
	for y := 1; y < h-1; y++ {
		above := src[(y-1)*w : y*w]
		row := src[y*w : (y+1)*w]
		below := src[(y+1)*w : (y+2)*w]
		out := dst[y*w : (y+1)*w]
		out[0] = blurBorderPixel(src, w, h, 0, y)
		out[w-1] = blurBorderPixel(src, w, h, w-1, y)
		// Each column's three pixels are summed once and reused by the three
		// output pixels that column contributes to. Four outputs per iteration
		// give the scheduler independent loads and sums to overlap.
		col := func(x int) uint32 {
			return uint32(above[x]) + uint32(row[x]) + uint32(below[x])
		}
		left := col(0)
		mid := col(1)
		x := 1
		for ; x+3 < w-1; x += 4 {
			c2 := col(x + 1)
			c3 := col(x + 2)
			c4 := col(x + 3)
			c5 := col(x + 4)
			out[x] = uint8((left + mid + c2) / 9)
			out[x+1] = uint8((mid + c2 + c3) / 9)
			out[x+2] = uint8((c2 + c3 + c4) / 9)
			out[x+3] = uint8((c3 + c4 + c5) / 9)
			left, mid = c4, c5
		}
		for ; x < w-1; x++ {
			right := col(x + 1)
			out[x] = uint8((left + mid + right) / 9)
			left, mid = mid, right
		}
	}
}

// blurBorderPixel returns the mean of the pixel at (x, y) and whichever of its
// eight neighbours lie inside the image.
func blurBorderPixel(src []uint8, w, h, x, y int) uint8 {
	var sum, count int
	for ny := max(y-1, 0); ny <= min(y+1, h-1); ny++ {
		for nx := max(x-1, 0); nx <= min(x+1, w-1); nx++ {
			sum += int(src[ny*w+nx])
			count++
		}
	}
	return uint8(sum / count)
}

// A component's parent is its own label until it joins an earlier component.
type motionComponent struct {
	parent               int
	x1, y1, x2, y2, area int
}

// A new label needs a foreground pixel with neither a left nor an upper
// neighbour. Count these only on unusually fragmented masks to avoid a
// succession of large allocations. Filtered runs make this an upper bound.
func growMotionComponents(components []motionComponent, mask []byte, w int) []motionComponent {
	n := 1 // background
	for i, pixel := range mask {
		if pixel != 0 && (i < w || mask[i-w] == 0) && (i%w == 0 || mask[i-1] == 0) {
			n++
		}
	}
	grown := make([]motionComponent, len(components), n)
	copy(grown, components)
	return grown
}

// A horizontal run below the area cutoff can be skipped entirely if it
// touches neither adjacent row. Otherwise the caller must label it from x.
func isolatedRunEnd(row, above, below []byte, x, minArea int) int {
	stop := x
	for stop < len(row) && row[stop] != 0 {
		if stop-x+1 >= minArea || (above != nil && above[stop] != 0) || (below != nil && below[stop] != 0) {
			return x
		}
		stop++
	}
	return stop
}

// connectedComponents labels four-connected foreground pixels in scan order.
// Only the left and upper neighbours can connect a new pixel to earlier ones,
// so one row of labels suffices. Accumulate bounds and area as we go.
func (m *MotionDetector) connectedComponents(w, first, end int) []MotionRegion {
	if cap(m.labels) < w {
		m.labels = make([]int, w)
	} else {
		m.labels = m.labels[:w]
	}
	labels := m.labels
	components := append(m.components[:0], motionComponent{}) // zero is background
	find := func(x int) int {
		for components[x].parent != x {
			components[x].parent = components[components[x].parent].parent
			x = components[x].parent
		}
		return x
	}

	h := end - first
	for y := range h {
		offset := (first + y) * w
		row := m.binary[offset : offset+w]
		var prev, next []byte
		if y > 0 {
			prev = m.binary[offset-w : offset]
		}
		if y+1 < h {
			next = m.binary[offset+w : offset+2*w]
		}
		left := 0 // Always the root of the current run, or zero after a gap.
		for x := 0; x < w; x++ {
			if row[x] == 0 {
				skip := bytes.IndexByte(row[x:], 1)
				if skip < 0 {
					break
				}
				x += skip
				left = 0
			}

			// Skipped columns keep stale labels. Read one only when the
			// previous row actually wrote a foreground pixel there.
			above := 0
			if prev != nil && prev[x] != 0 {
				above = find(labels[x])
			}
			switch {
			case left == 0 && above == 0:
				if stop := isolatedRunEnd(row, prev, next, x, m.minArea); stop > x {
					x = stop
					continue
				}
				left = len(components)
				if left == cap(components) && left >= w {
					components = growMotionComponents(components, m.binary[first*w:end*w], w)
				}
				components = append(components, motionComponent{parent: left, x1: x, y1: y})
			case left == 0:
				left = above
			case above != 0 && above != left:
				// The earlier label sets output order and the top edge.
				// Both components reach the current row on joining.
				root, child := min(left, above), max(left, above)
				a, b := &components[root], &components[child]
				a.x1 = min(a.x1, b.x1)
				a.x2 = max(a.x2, b.x2)
				a.area += b.area
				*b = motionComponent{parent: root}
				left = root
			}
			labels[x] = left
			c := &components[left]
			c.x1 = min(c.x1, x)
			c.x2 = max(c.x2, x+1)
			c.y2 = y + 1
			c.area++
		}
	}
	// Keep the row and its reusable components within one int per active
	// pixel. Each component holds six ints. Allow a few even on tiny masks.
	if cap(components) <= max(8, (h-1)*w/6) {
		m.components = components
	}

	// Size the caller-owned result once, including empty slots at minArea 0.
	count := 0
	for i := 1; i < len(components); i++ {
		if components[i].area >= m.minArea {
			count++
		}
	}
	if count == 0 {
		return nil
	}
	regions := make([]MotionRegion, 0, count)
	for _, c := range components[1:] {
		if c.area >= m.minArea {
			regions = append(regions, MotionRegion{
				Box:  [4]int{c.x1, c.y1 + first, c.x2, c.y2 + first},
				Area: c.area,
			})
		}
	}
	return regions
}

// FrameCoverage returns the fraction of foreground pixels from the last Detect call.
func (m *MotionDetector) FrameCoverage() float64 {
	return m.lastCoverage
}
