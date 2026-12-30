package providerkit

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/bits"

	"github.com/eslizn/society/core/domain"
)

type qrVersionSpec struct {
	ecPerBlock int
	g1Blocks   int
	g1Data     int
	g2Blocks   int
	g2Data     int
	align      []int
	remBits    int
}

// ISO/IEC 18004 Error Correction Level M parameters for Versions 1..20.
var qrLevelMSpecs = [21]qrVersionSpec{
	0:  {},
	1:  {ecPerBlock: 10, g1Blocks: 1, g1Data: 16, align: nil, remBits: 0},
	2:  {ecPerBlock: 16, g1Blocks: 1, g1Data: 28, align: []int{6, 18}, remBits: 7},
	3:  {ecPerBlock: 26, g1Blocks: 1, g1Data: 44, align: []int{6, 22}, remBits: 7},
	4:  {ecPerBlock: 18, g1Blocks: 2, g1Data: 32, align: []int{6, 26}, remBits: 7},
	5:  {ecPerBlock: 24, g1Blocks: 2, g1Data: 43, align: []int{6, 30}, remBits: 7},
	6:  {ecPerBlock: 16, g1Blocks: 4, g1Data: 27, align: []int{6, 34}, remBits: 7},
	7:  {ecPerBlock: 18, g1Blocks: 4, g1Data: 31, align: []int{6, 22, 38}, remBits: 0},
	8:  {ecPerBlock: 22, g1Blocks: 2, g1Data: 38, g2Blocks: 2, g2Data: 39, align: []int{6, 24, 42}, remBits: 0},
	9:  {ecPerBlock: 22, g1Blocks: 3, g1Data: 36, g2Blocks: 2, g2Data: 37, align: []int{6, 26, 46}, remBits: 0},
	10: {ecPerBlock: 26, g1Blocks: 4, g1Data: 43, g2Blocks: 1, g2Data: 44, align: []int{6, 28, 50}, remBits: 0},
	11: {ecPerBlock: 30, g1Blocks: 1, g1Data: 50, g2Blocks: 4, g2Data: 51, align: []int{6, 30, 54}, remBits: 0},
	12: {ecPerBlock: 22, g1Blocks: 6, g1Data: 36, g2Blocks: 2, g2Data: 37, align: []int{6, 32, 58}, remBits: 0},
	13: {ecPerBlock: 22, g1Blocks: 8, g1Data: 37, g2Blocks: 1, g2Data: 38, align: []int{6, 34, 62}, remBits: 0},
	14: {ecPerBlock: 24, g1Blocks: 4, g1Data: 40, g2Blocks: 5, g2Data: 41, align: []int{6, 26, 46, 66}, remBits: 3},
	15: {ecPerBlock: 24, g1Blocks: 5, g1Data: 41, g2Blocks: 5, g2Data: 42, align: []int{6, 26, 48, 70}, remBits: 3},
	16: {ecPerBlock: 28, g1Blocks: 7, g1Data: 45, g2Blocks: 3, g2Data: 46, align: []int{6, 26, 50, 74}, remBits: 3},
	17: {ecPerBlock: 28, g1Blocks: 10, g1Data: 46, g2Blocks: 1, g2Data: 47, align: []int{6, 30, 54, 78}, remBits: 3},
	18: {ecPerBlock: 26, g1Blocks: 9, g1Data: 43, g2Blocks: 4, g2Data: 44, align: []int{6, 30, 56, 82}, remBits: 3},
	19: {ecPerBlock: 26, g1Blocks: 3, g1Data: 44, g2Blocks: 11, g2Data: 45, align: []int{6, 30, 58, 86}, remBits: 3},
	20: {ecPerBlock: 26, g1Blocks: 3, g1Data: 41, g2Blocks: 13, g2Data: 42, align: []int{6, 34, 62, 90}, remBits: 3},
}

var (
	qrGFExp [512]byte
	qrGFLog [256]byte
)

func init() {
	x := 1
	for i := range 255 {
		qrGFExp[i] = byte(x)
		qrGFLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	for i := 255; i < 512; i++ {
		qrGFExp[i] = qrGFExp[i-255]
	}
}

func qrGFMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return qrGFExp[int(qrGFLog[a])+int(qrGFLog[b])]
}

func qrRSGenerator(degree int) []byte {
	gen := make([]byte, degree+1)
	gen[degree] = 1
	// Build polynomial descending from x^degree down to x^0.
	poly := []byte{1}
	for i := range degree {
		next := make([]byte, len(poly)+1)
		root := qrGFExp[i]
		for j, coef := range poly {
			next[j] ^= coef
			next[j+1] ^= qrGFMul(coef, root)
		}
		poly = next
	}
	copy(gen, poly)
	return gen
}

func qrRSRemainder(data []byte, ecLen int) []byte {
	gen := qrRSGenerator(ecLen)
	rem := make([]byte, ecLen)
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[ecLen-1] = 0
		if factor != 0 {
			for j := range ecLen {
				rem[j] ^= qrGFMul(gen[j+1], factor)
			}
		}
	}
	return rem
}

// EncodeQRPNG encodes content as an ISO/IEC 18004 QR code (Byte mode, ECC Level M,
// Versions 1–20, up to 666 bytes) rendered as a PNG image using only the Go stdlib.
func EncodeQRPNG(content string, sizePx int) ([]byte, error) {
	raw := []byte(content)
	if len(raw) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "QR code content must not be empty")
	}
	ver := qrSelectVersion(len(raw))
	if ver == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "QR code content exceeds maximum capacity (666 bytes)")
	}
	matrix := qrEncodeMatrix(raw, ver)
	return qrRenderPNG(matrix, sizePx)
}

func qrSelectVersion(byteLen int) int {
	for v := 1; v <= 20; v++ {
		sp := qrLevelMSpecs[v]
		totalData := sp.g1Blocks*sp.g1Data + sp.g2Blocks*sp.g2Data
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		if 4+countBits+8*byteLen <= totalData*8 {
			return v
		}
	}
	return 0
}

type qrBitBuf struct {
	bits []bool
}

func (b *qrBitBuf) appendBits(val uint32, length int) {
	for i := length - 1; i >= 0; i-- {
		b.bits = append(b.bits, ((val>>i)&1) == 1)
	}
}

func qrEncodeDataAndEC(raw []byte, ver int) []bool {
	sp := qrLevelMSpecs[ver]
	totalData := sp.g1Blocks*sp.g1Data + sp.g2Blocks*sp.g2Data
	totalBits := totalData * 8
	countBits := 8
	if ver >= 10 {
		countBits = 16
	}

	var bb qrBitBuf
	bb.appendBits(0b0100, 4) // Byte mode indicator
	bb.appendBits(uint32(len(raw)), countBits)
	for _, b := range raw {
		bb.appendBits(uint32(b), 8)
	}
	// Terminator: up to 4 zero bits.
	term := totalBits - len(bb.bits)
	if term > 4 {
		term = 4
	}
	bb.appendBits(0, term)
	// Pad to byte boundary.
	if rem := len(bb.bits) % 8; rem != 0 {
		bb.appendBits(0, 8-rem)
	}

	codewords := make([]byte, 0, totalData)
	for i := 0; i < len(bb.bits); i += 8 {
		var cw byte
		for j := range 8 {
			cw <<= 1
			if bb.bits[i+j] {
				cw |= 1
			}
		}
		codewords = append(codewords, cw)
	}
	padBytes := [2]byte{0xEC, 0x11}
	for i := 0; len(codewords) < totalData; i++ {
		codewords = append(codewords, padBytes[i&1])
	}

	type qrBlock struct {
		data []byte
		ec   []byte
	}
	totalBlocks := sp.g1Blocks + sp.g2Blocks
	blocks := make([]qrBlock, 0, totalBlocks)
	offset := 0
	for range sp.g1Blocks {
		d := codewords[offset : offset+sp.g1Data]
		offset += sp.g1Data
		blocks = append(blocks, qrBlock{data: d, ec: qrRSRemainder(d, sp.ecPerBlock)})
	}
	for range sp.g2Blocks {
		d := codewords[offset : offset+sp.g2Data]
		offset += sp.g2Data
		blocks = append(blocks, qrBlock{data: d, ec: qrRSRemainder(d, sp.ecPerBlock)})
	}

	maxData := sp.g1Data
	if sp.g2Data > maxData {
		maxData = sp.g2Data
	}
	interleaved := make([]byte, 0, totalData+totalBlocks*sp.ecPerBlock)
	for i := range maxData {
		for _, blk := range blocks {
			if i < len(blk.data) {
				interleaved = append(interleaved, blk.data[i])
			}
		}
	}
	for i := range sp.ecPerBlock {
		for _, blk := range blocks {
			interleaved = append(interleaved, blk.ec[i])
		}
	}

	var out qrBitBuf
	out.bits = make([]bool, 0, len(interleaved)*8+sp.remBits)
	for _, cw := range interleaved {
		out.appendBits(uint32(cw), 8)
	}
	out.appendBits(0, sp.remBits)
	return out.bits
}

func qrEncodeMatrix(raw []byte, ver int) [][]bool {
	n := 17 + 4*ver
	modules := make([][]bool, n)
	isFunc := make([][]bool, n)
	for y := range n {
		modules[y] = make([]bool, n)
		isFunc[y] = make([]bool, n)
	}

	setFunc := func(x, y int, dark bool) {
		if x < 0 || y < 0 || x >= n || y >= n {
			return
		}
		modules[y][x] = dark
		isFunc[y][x] = true
	}

	// Finder patterns + 1-module white separators.
	drawFinder := func(ox, oy int) {
		for dy := -1; dy <= 7; dy++ {
			for dx := -1; dx <= 7; dx++ {
				x, y := ox+dx, oy+dy
				if x < 0 || y < 0 || x >= n || y >= n {
					continue
				}
				if dx == -1 || dx == 7 || dy == -1 || dy == 7 {
					setFunc(x, y, false)
					continue
				}
				dark := dx == 0 || dx == 6 || dy == 0 || dy == 6 || (dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4)
				setFunc(x, y, dark)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(n-7, 0)
	drawFinder(0, n-7)

	// Alignment patterns.
	coords := qrLevelMSpecs[ver].align
	for i, cx := range coords {
		for j, cy := range coords {
			last := len(coords) - 1
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					dist := max(qrAbs(dx), qrAbs(dy))
					setFunc(cx+dx, cy+dy, dist != 1)
				}
			}
		}
	}

	// Timing patterns.
	for i := 8; i <= n-9; i++ {
		dark := i%2 == 0
		if !isFunc[6][i] {
			setFunc(i, 6, dark)
		}
		if !isFunc[i][6] {
			setFunc(6, i, dark)
		}
	}

	// Dark module.
	setFunc(8, 4*ver+9, true)

	// Reserve format info areas before data placement.
	for i := range 9 {
		if i != 6 {
			setFunc(i, 8, false)
			setFunc(8, i, false)
		}
	}
	for i := range 8 {
		setFunc(n-1-i, 8, false)
	}
	for i := range 7 {
		setFunc(8, n-1-i, false)
	}

	// Version info for versions >= 7.
	if ver >= 7 {
		rem := ver << 12
		for bits.Len(uint(rem)) >= 13 {
			rem ^= 0x1F25 << (bits.Len(uint(rem)) - 13)
		}
		verBits := (ver << 12) | rem
		for i := range 18 {
			dark := ((verBits >> i) & 1) == 1
			a := i / 3
			b := n - 11 + i%3
			setFunc(a, b, dark)
			setFunc(b, a, dark)
		}
	}

	// Place interleaved data + EC bits in standard zig-zag order.
	stream := qrEncodeDataAndEC(raw, ver)
	bitIdx := 0
	dir := -1
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right--
		}
		for vert := range n {
			y := vert
			if dir < 0 {
				y = n - 1 - vert
			}
			for j := range 2 {
				x := right - j
				if isFunc[y][x] {
					continue
				}
				if bitIdx < len(stream) {
					modules[y][x] = stream[bitIdx]
					bitIdx++
				}
			}
		}
		dir = -dir
	}

	// Try all 8 mask patterns and select the lowest penalty score.
	bestMask := 0
	bestPenalty := 1 << 30
	var best [][]bool
	for mask := range 8 {
		cand := qrCloneMatrix(modules)
		for y := range n {
			for x := range n {
				if !isFunc[y][x] && qrMaskBit(mask, x, y) {
					cand[y][x] = !cand[y][x]
				}
			}
		}
		qrWriteFormatBits(cand, n, mask)
		if p := qrPenalty(cand, n); p < bestPenalty {
			bestPenalty = p
			bestMask = mask
			best = cand
		}
	}
	_ = bestMask
	return best
}

func qrMaskBit(mask, x, y int) bool {
	switch mask {
	case 0:
		return (y+x)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (y+x)%3 == 0
	case 4:
		return (y/2+x/3)%2 == 0
	case 5:
		return (y*x)%2+(y*x)%3 == 0
	case 6:
		return ((y*x)%2+(y*x)%3)%2 == 0
	case 7:
		return ((y+x)%2+(y*x)%3)%2 == 0
	default:
		return false
	}
}

func qrWriteFormatBits(m [][]bool, n, mask int) {
	// ECC Level M format indicator bits = 00.
	data := (0b00 << 3) | mask
	rem := data << 10
	for bits.Len(uint(rem)) >= 11 {
		rem ^= 0x537 << (bits.Len(uint(rem)) - 11)
	}
	format := ((data << 10) | rem) ^ 0x5412

	bitAt := func(idx int) bool {
		return ((format >> (14 - idx)) & 1) == 1
	}

	// Copy 1: around top-left finder (MSB idx=0 at (0,8) .. LSB idx=14 at (8,0)).
	c1x := [15]int{0, 1, 2, 3, 4, 5, 7, 8, 8, 8, 8, 8, 8, 8, 8}
	c1y := [15]int{8, 8, 8, 8, 8, 8, 8, 8, 7, 5, 4, 3, 2, 1, 0}
	for i := range 15 {
		m[c1y[i]][c1x[i]] = bitAt(i)
	}
	// Copy 2: bottom-left column (idx=0..6) and top-right row (idx=7..14).
	for i := range 7 {
		m[n-1-i][8] = bitAt(i)
	}
	for i := range 8 {
		m[8][n-8+i] = bitAt(7 + i)
	}
}

func qrPenalty(m [][]bool, n int) int {
	score := 0
	// Rule 1: 5+ consecutive same-color modules in rows and columns.
	for y := range n {
		run := 1
		for x := 1; x < n; x++ {
			if m[y][x] == m[y][x-1] {
				run++
				if run == 5 {
					score += 3
				} else if run > 5 {
					score++
				}
			} else {
				run = 1
			}
		}
	}
	for x := range n {
		run := 1
		for y := 1; y < n; y++ {
			if m[y][x] == m[y-1][x] {
				run++
				if run == 5 {
					score += 3
				} else if run > 5 {
					score++
				}
			} else {
				run = 1
			}
		}
	}
	// Rule 2: 2x2 blocks of identical color.
	for y := range n - 1 {
		for x := range n - 1 {
			c := m[y][x]
			if m[y][x+1] == c && m[y+1][x] == c && m[y+1][x+1] == c {
				score += 3
			}
		}
	}
	// Rule 3: finder-like 1:1:3:1:1 patterns with 4 light modules on either side.
	p1 := [11]bool{true, false, true, true, true, false, true, false, false, false, false}
	p2 := [11]bool{false, false, false, false, true, false, true, true, true, false, true}
	for y := range n {
		for x := 0; x+11 <= n; x++ {
			if qrMatchRow(m, y, x, p1) || qrMatchRow(m, y, x, p2) {
				score += 40
			}
		}
	}
	for x := range n {
		for y := 0; y+11 <= n; y++ {
			if qrMatchCol(m, x, y, p1) || qrMatchCol(m, x, y, p2) {
				score += 40
			}
		}
	}
	// Rule 4: balance of dark modules.
	dark := 0
	for y := range n {
		for x := range n {
			if m[y][x] {
				dark++
			}
		}
	}
	total := n * n
	k := qrAbs(dark*20-total*10) / total
	score += k * 10
	return score
}

func qrMatchRow(m [][]bool, y, startX int, pat [11]bool) bool {
	for i := range 11 {
		if m[y][startX+i] != pat[i] {
			return false
		}
	}
	return true
}

func qrMatchCol(m [][]bool, x, startY int, pat [11]bool) bool {
	for i := range 11 {
		if m[startY+i][x] != pat[i] {
			return false
		}
	}
	return true
}

func qrCloneMatrix(src [][]bool) [][]bool {
	dst := make([][]bool, len(src))
	for i := range src {
		dst[i] = make([]bool, len(src[i]))
		copy(dst[i], src[i])
	}
	return dst
}

func qrAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func qrRenderPNG(matrix [][]bool, sizePx int) ([]byte, error) {
	if sizePx <= 0 {
		sizePx = 256
	}
	const quiet = 4
	n := len(matrix)
	totalMods := n + 2*quiet
	scale := max(1, sizePx/totalMods)
	dim := totalMods * scale
	img := image.NewGray(image.Rect(0, 0, dim, dim))
	white := color.Gray{Y: 255}
	black := color.Gray{Y: 0}
	for y := range dim {
		row := img.Pix[y*img.Stride : y*img.Stride+dim]
		for x := range row {
			row[x] = white.Y
		}
	}
	for my := range n {
		for mx := range n {
			if !matrix[my][mx] {
				continue
			}
			px0 := (mx + quiet) * scale
			py0 := (my + quiet) * scale
			for dy := range scale {
				row := img.Pix[(py0+dy)*img.Stride+px0 : (py0+dy)*img.Stride+px0+scale]
				for dx := range row {
					row[dx] = black.Y
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, "failed to encode QR PNG")
	}
	return buf.Bytes(), nil
}
