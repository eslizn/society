package ui

import (
	"fmt"
	"sort"
)

// DAGLayout holds deterministic server-computed geometry for an interactive SVG workflow graph.
type DAGLayout struct {
	Width  int
	Height int
	Nodes  []PositionedDAGNode
	Edges  []PositionedDAGEdge
}

// PositionedDAGNode pairs a DAGNode with top-left pixel coordinates and dimensions.
type PositionedDAGNode struct {
	Node DAGNode
	X    int
	Y    int
	W    int
	H    int
}

// PositionedDAGEdge stores an SVG cubic bezier path connecting two laid-out nodes.
type PositionedDAGEdge struct {
	Edge   DAGEdge
	PathD  string
	LabelX int
	LabelY int
}

// ComputeDAGLayout computes a clean left-to-right layered DAG layout in pure Go
// so the web server emits crisp interactive SVG with zero client-side graph library bloat.
func ComputeDAGLayout(nodes []DAGNode, edges []DAGEdge) DAGLayout {
	const (
		nodeW = 176
		nodeH = 64
		gapX  = 68
		gapY  = 28
		padX  = 28
		padY  = 28
	)
	if len(nodes) == 0 {
		return DAGLayout{Width: 320, Height: 120}
	}

	indexByID := make(map[string]int, len(nodes))
	inDeg := make(map[string]int, len(nodes))
	adj := make(map[string][]string, len(nodes))
	layer := make(map[string]int, len(nodes))

	for i, n := range nodes {
		indexByID[n.ID] = i
		inDeg[n.ID] = 0
		layer[n.ID] = 0
	}
	for _, e := range edges {
		if _, ok1 := indexByID[e.From]; !ok1 {
			continue
		}
		if _, ok2 := indexByID[e.To]; !ok2 {
			continue
		}
		adj[e.From] = append(adj[e.From], e.To)
		inDeg[e.To]++
	}

	// Longest-path topological layer assignment (bounded to handle accidental cycles safely).
	var queue []string
	for _, n := range nodes {
		if inDeg[n.ID] == 0 {
			queue = append(queue, n.ID)
		}
	}
	sort.Strings(queue)
	visited := 0
	for len(queue) > 0 && visited < len(nodes)*2 {
		cur := queue[0]
		queue = queue[1:]
		visited++
		for _, nxt := range adj[cur] {
			if layer[cur]+1 > layer[nxt] && layer[cur]+1 < len(nodes) {
				layer[nxt] = layer[cur] + 1
			}
			inDeg[nxt]--
			if inDeg[nxt] == 0 {
				queue = append(queue, nxt)
			}
		}
	}

	// Group nodes by layer preserving original declaration order.
	maxLayer := 0
	buckets := make(map[int][]DAGNode)
	for _, n := range nodes {
		l := layer[n.ID]
		if l > maxLayer {
			maxLayer = l
		}
		buckets[l] = append(buckets[l], n)
	}

	maxRows := 1
	for _, b := range buckets {
		if len(b) > maxRows {
			maxRows = len(b)
		}
	}
	totalH := padY*2 + maxRows*nodeH + (maxRows-1)*gapY
	totalW := padX*2 + (maxLayer+1)*nodeW + maxLayer*gapX

	posMap := make(map[string]PositionedDAGNode, len(nodes))
	positioned := make([]PositionedDAGNode, 0, len(nodes))
	for l := 0; l <= maxLayer; l++ {
		col := buckets[l]
		colH := len(col)*nodeH + max(0, len(col)-1)*gapY
		startY := (totalH - colH) / 2
		x := padX + l*(nodeW+gapX)
		for row, n := range col {
			y := startY + row*(nodeH+gapY)
			pn := PositionedDAGNode{Node: n, X: x, Y: y, W: nodeW, H: nodeH}
			posMap[n.ID] = pn
			positioned = append(positioned, pn)
		}
	}

	laidEdges := make([]PositionedDAGEdge, 0, len(edges))
	for _, e := range edges {
		src, ok1 := posMap[e.From]
		dst, ok2 := posMap[e.To]
		if !ok1 || !ok2 {
			continue
		}
		sx := src.X + src.W
		sy := src.Y + src.H/2
		tx := dst.X
		ty := dst.Y + dst.H/2
		cx := (sx + tx) / 2
		pathD := fmt.Sprintf("M %d %d C %d %d, %d %d, %d %d", sx, sy, cx, sy, cx, ty, tx, ty)
		laidEdges = append(laidEdges, PositionedDAGEdge{
			Edge:   e,
			PathD:  pathD,
			LabelX: cx,
			LabelY: (sy+ty)/2 - 6,
		})
	}

	return DAGLayout{
		Width:  totalW,
		Height: totalH,
		Nodes:  positioned,
		Edges:  laidEdges,
	}
}
