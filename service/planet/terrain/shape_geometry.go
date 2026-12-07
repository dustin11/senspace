package terrain

import (
	"math"
	"senspace/pkg/bizerr"
)

const (
	shapeEpsilon = 1e-8
	// 单份地形文档允许的多边形线段相交检测总预算，防止压缩物件块放大 CPU 开销。
	maxTotalPolygonSegmentChecks = 12_000_000
	// 单份地形文档允许的静态网格总顶点数（positions 长度为 3 倍）。
	maxTotalShapeMeshVertices = 250_000
	// 单份地形文档允许的静态网格总索引数（400,000 个三角形）。
	maxTotalShapeMeshIndices = 1_200_000
	// 单份地形文档允许的 GLB 导入源解码总字节数。
	maxTotalShapeImportSourceBytes = 2 * 1024 * 1024
)

// terrainShapeBudget 在整份地形文档校验期间累计高成本几何与导入源预算。
type terrainShapeBudget struct {
	polygonSegmentChecks int
	meshVertices         int
	meshIndices          int
	importSourceBytes    int
}

func (b *terrainShapeBudget) consumePolygonChecks(count int) error {
	if b == nil || count <= 0 {
		return nil
	}
	b.polygonSegmentChecks += count
	if b.polygonSegmentChecks > maxTotalPolygonSegmentChecks {
		return bizerr.Parameter("地形多边形轮廓复杂度超过总预算")
	}
	return nil
}

func (b *terrainShapeBudget) consumeMesh(vertices, indices int) error {
	if b == nil {
		return nil
	}
	b.meshVertices += vertices
	b.meshIndices += indices
	if b.meshVertices > maxTotalShapeMeshVertices || b.meshIndices > maxTotalShapeMeshIndices {
		return bizerr.Parameter("地形静态网格总顶点数或三角形数超过上限")
	}
	return nil
}

func (b *terrainShapeBudget) consumeImportSource(byteCount int) error {
	if b == nil {
		return nil
	}
	b.importSourceBytes += byteCount
	if b.importSourceBytes > maxTotalShapeImportSourceBytes {
		return bizerr.Parameter("地形导入源总大小超过上限")
	}
	return nil
}

type shapeRingBounds struct {
	minX, maxX, minY, maxY float64
}

func computeShapeRingBounds(ring [][]float64) shapeRingBounds {
	bounds := shapeRingBounds{
		minX: ring[0][0],
		maxX: ring[0][0],
		minY: ring[0][1],
		maxY: ring[0][1],
	}
	for _, point := range ring[1:] {
		if point[0] < bounds.minX {
			bounds.minX = point[0]
		}
		if point[0] > bounds.maxX {
			bounds.maxX = point[0]
		}
		if point[1] < bounds.minY {
			bounds.minY = point[1]
		}
		if point[1] > bounds.maxY {
			bounds.maxY = point[1]
		}
	}
	return bounds
}

func shapeRingBoundsOverlap(a, b shapeRingBounds) bool {
	return a.maxX+shapeEpsilon >= b.minX &&
		b.maxX+shapeEpsilon >= a.minX &&
		a.maxY+shapeEpsilon >= b.minY &&
		b.maxY+shapeEpsilon >= a.minY
}

// 有向面积用于与前端一致的闭合轮廓相交检测。
func shapeCross(a, b, c []float64) float64 {
	return (b[0]-a[0])*(c[1]-a[1]) - (b[1]-a[1])*(c[0]-a[0])
}
func shapeSegmentsIntersect(a, b, c, d []float64) bool {
	for axis := 0; axis < 2; axis++ {
		if math.Max(a[axis], b[axis])+shapeEpsilon < math.Min(c[axis], d[axis]) || math.Max(c[axis], d[axis])+shapeEpsilon < math.Min(a[axis], b[axis]) {
			return false
		}
	}
	return shapeCross(a, b, c)*shapeCross(a, b, d) <= shapeEpsilon && shapeCross(c, d, a)*shapeCross(c, d, b) <= shapeEpsilon
}
func shapePointInside(point []float64, polygon [][]float64) bool {
	inside := false
	for i, a := range polygon {
		b := polygon[(i+len(polygon)-1)%len(polygon)]
		if (a[1] > point[1]) != (b[1] > point[1]) && point[0] < (b[0]-a[0])*(point[1]-a[1])/(b[1]-a[1])+a[0] {
			inside = !inside
		}
	}
	return inside
}

// 发布前拒绝自交、零面积、越界和相互重叠的孔洞，避免存档无法重新加载。
func validateShapePolygon(profile [][]float64, holes [][][]float64) error {
	return validateShapePolygonWithBudget(profile, holes, nil)
}

func validateShapePolygonWithBudget(profile [][]float64, holes [][][]float64, budget *terrainShapeBudget) error {
	rings := append([][][]float64{profile}, holes...)
	bounds := make([]shapeRingBounds, len(rings))
	for r, ring := range rings {
		bounds[r] = computeShapeRingBounds(ring)
		area := 0.0
		if err := budget.consumePolygonChecks(len(ring) * (len(ring) - 3) / 2); err != nil {
			return err
		}
		for i, a := range ring {
			b := ring[(i+1)%len(ring)]
			if math.Hypot(a[0]-b[0], a[1]-b[1]) < shapeEpsilon {
				return bizerr.Parameter("轮廓存在重复相邻点")
			}
			area += a[0]*b[1] - b[0]*a[1]
			for j := i + 2; j < len(ring); j++ {
				if i == 0 && j == len(ring)-1 {
					continue
				}
				if shapeSegmentsIntersect(a, b, ring[j], ring[(j+1)%len(ring)]) {
					return bizerr.Parameter("轮廓不能自相交")
				}
			}
		}
		if math.Abs(area) < shapeEpsilon {
			return bizerr.Parameter("轮廓面积不能为零")
		}
	}
	for r := 1; r < len(rings); r++ {
		if !shapePointInside(rings[r][0], profile) {
			return bizerr.Parameter("孔洞必须位于外轮廓内部")
		}
		for s := 0; s < r; s++ {
			if shapeRingBoundsOverlap(bounds[r], bounds[s]) {
				if err := budget.consumePolygonChecks(len(rings[r]) * len(rings[s])); err != nil {
					return err
				}
				for i, a := range rings[r] {
					for j, c := range rings[s] {
						if shapeSegmentsIntersect(a, rings[r][(i+1)%len(rings[r])], c, rings[s][(j+1)%len(rings[s])]) {
							return bizerr.Parameter("孔洞不能与其他边界接触")
						}
					}
				}
			}
			if s > 0 && shapeRingBoundsOverlap(bounds[r], bounds[s]) &&
				(shapePointInside(rings[r][0], rings[s]) || shapePointInside(rings[s][0], rings[r])) {
				return bizerr.Parameter("孔洞不能重叠或嵌套")
			}
		}
	}
	return nil
}

// 扫掠路径拒绝重复点和原地折返；尚不验证任意曲线的全局自交。
func validateShapePath(path [][]float64) error {
	for i := 1; i < len(path); i++ {
		var length, previous, dot float64
		for axis := 0; axis < 3; axis++ {
			v := path[i][axis] - path[i-1][axis]
			length += v * v
			if i > 1 {
				u := path[i-1][axis] - path[i-2][axis]
				previous += u * u
				dot += u * v
			}
		}
		if math.Sqrt(length) < 1e-5 {
			return bizerr.Parameter("路径相邻点不能重复")
		}
		if i > 1 && dot/math.Sqrt(length*previous) < -0.99 {
			return bizerr.Parameter("路径不能原地折返")
		}
	}
	return nil
}
