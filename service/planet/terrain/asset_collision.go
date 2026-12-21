package terrain

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
)

const (
	gltfComponentTypeUnsignedInt = 5125
	gltfComponentTypeFloat32     = 5126

	defaultMaxCollisionMeshTriangles = 1200
)

type glbFullDocument struct {
	Buffers []struct {
		ByteLength int `json:"byteLength"`
	} `json:"buffers"`
	BufferViews []struct {
		Buffer     int `json:"buffer"`
		ByteOffset int `json:"byteOffset"`
		ByteLength int `json:"byteLength"`
		ByteStride int `json:"byteStride"`
	} `json:"bufferViews"`
	Accessors []struct {
		BufferView    *int   `json:"bufferView"`
		ByteOffset    int    `json:"byteOffset"`
		ComponentType int    `json:"componentType"`
		Normalized    bool   `json:"normalized"`
		Count         int    `json:"count"`
		Type          string `json:"type"`
	} `json:"accessors"`
	Nodes []struct {
		Mesh        *int      `json:"mesh"`
		Children    []int     `json:"children"`
		Matrix      []float64 `json:"matrix"`
		Translation []float64 `json:"translation"`
		Rotation    []float64 `json:"rotation"`
		Scale       []float64 `json:"scale"`
	} `json:"nodes"`
	Meshes []struct {
		Primitives []struct {
			Attributes map[string]int `json:"attributes"`
			Indices    *int           `json:"indices"`
			Mode       *int           `json:"mode"`
		} `json:"primitives"`
	} `json:"meshes"`
}

// mat4 列主序 4×4 变换矩阵（与 glTF 2.0 规范完全一致）。
type gltfMat4 [16]float64

func gltfMat4Identity() gltfMat4 {
	return gltfMat4{
		1, 0, 0, 0,
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}
}

func gltfMat4Mul(a, b gltfMat4) gltfMat4 {
	var out gltfMat4
	for col := 0; col < 4; col++ {
		for row := 0; row < 4; row++ {
			out[col*4+row] = a[0*4+row]*b[col*4+0] +
				a[1*4+row]*b[col*4+1] +
				a[2*4+row]*b[col*4+2] +
				a[3*4+row]*b[col*4+3]
		}
	}
	return out
}

func gltfMat4FromTRS(t, r, s []float64) gltfMat4 {
	tx, ty, tz := 0.0, 0.0, 0.0
	if len(t) == 3 {
		tx, ty, tz = t[0], t[1], t[2]
	}
	qx, qy, qz, qw := 0.0, 0.0, 0.0, 1.0
	if len(r) == 4 {
		qx, qy, qz, qw = r[0], r[1], r[2], r[3]
	}
	sx, sy, sz := 1.0, 1.0, 1.0
	if len(s) == 3 {
		sx, sy, sz = s[0], s[1], s[2]
	}
	x2, y2, z2 := qx+qx, qy+qy, qz+qz
	xx, xy, xz := qx*x2, qx*y2, qx*z2
	yy, yz, zz := qy*y2, qy*z2, qz*z2
	wx, wy, wz := qw*x2, qw*y2, qw*z2

	return gltfMat4{
		(1 - (yy + zz)) * sx, (xy + wz) * sx, (xz - wy) * sx, 0,
		(xy - wz) * sy, (1 - (xx + zz)) * sy, (yz + wx) * sy, 0,
		(xz + wy) * sz, (yz - wx) * sz, (1 - (xx + yy)) * sz, 0,
		tx, ty, tz, 1,
	}
}

func gltfMat4TransformPoint(m gltfMat4, x, y, z float64) (float64, float64, float64) {
	return m[0]*x + m[4]*y + m[8]*z + m[12],
		m[1]*x + m[5]*y + m[9]*z + m[13],
		m[2]*x + m[6]*y + m[10]*z + m[14]
}

func roundCollisionCoord(v float64) float64 {
	r := math.Round(v*1e5) / 1e5
	if r == 0 {
		return 0
	}
	return r
}

func boolPtr(v bool) *bool {
	return &v
}

// ExtractGLBCollisionMesh 从未压缩标准 glTF 2.0 GLB（如经 gltfpack -noq 减面输出）直接提取局部碰撞网格。
// 支持节点完整 4×4 变换、顶点焊接、零面积与重复面清理，确保与视觉模型严格同坐标系。
func ExtractGLBCollisionMesh(raw []byte, maxTriangles int) (*AssetCollisionMesh, error) {
	if maxTriangles <= 0 {
		maxTriangles = defaultMaxCollisionMeshTriangles
	}
	if len(raw) < 20 {
		return nil, fmt.Errorf("glb too short")
	}
	if binary.LittleEndian.Uint32(raw[0:4]) != glbMagic || binary.LittleEndian.Uint32(raw[4:8]) != glbVersion2 {
		return nil, fmt.Errorf("invalid glb header")
	}

	var jsonChunk, binChunk []byte
	offset := 12
	for offset+8 <= len(raw) {
		chunkLen := int(binary.LittleEndian.Uint32(raw[offset : offset+4]))
		chunkType := binary.LittleEndian.Uint32(raw[offset+4 : offset+8])
		offset += 8
		if chunkLen < 0 || offset+chunkLen > len(raw) {
			return nil, fmt.Errorf("invalid glb chunk length")
		}
		data := raw[offset : offset+chunkLen]
		offset += chunkLen
		if chunkType == glbChunkJSON && jsonChunk == nil {
			jsonChunk = bytes.TrimRight(data, " \t\r\n\x00")
		} else if chunkType == glbChunkBIN && binChunk == nil {
			binChunk = data
		}
	}
	if len(jsonChunk) == 0 || len(binChunk) == 0 {
		return nil, fmt.Errorf("glb missing json or bin chunk")
	}

	var doc glbFullDocument
	if err := json.Unmarshal(jsonChunk, &doc); err != nil {
		return nil, fmt.Errorf("parse glb json: %w", err)
	}

	// 计算每个网格被哪些节点引用及其世界矩阵。
	meshMatrices := make(map[int][]gltfMat4)
	hasParent := make([]bool, len(doc.Nodes))
	for _, node := range doc.Nodes {
		for _, childIdx := range node.Children {
			if childIdx >= 0 && childIdx < len(doc.Nodes) {
				hasParent[childIdx] = true
			}
		}
	}
	inStack := make([]bool, len(doc.Nodes))
	var walk func(idx int, parent gltfMat4, depth int)
	walk = func(idx int, parent gltfMat4, depth int) {
		if idx < 0 || idx >= len(doc.Nodes) || inStack[idx] || depth > maxGLBNodes {
			return
		}
		inStack[idx] = true
		defer func() { inStack[idx] = false }()

		node := doc.Nodes[idx]
		var local gltfMat4
		if len(node.Matrix) == 16 {
			copy(local[:], node.Matrix)
		} else {
			local = gltfMat4FromTRS(node.Translation, node.Rotation, node.Scale)
		}
		world := gltfMat4Mul(parent, local)
		if node.Mesh != nil && *node.Mesh >= 0 {
			meshMatrices[*node.Mesh] = append(meshMatrices[*node.Mesh], world)
		}
		for _, childIdx := range node.Children {
			walk(childIdx, world, depth+1)
		}
	}
	identity := gltfMat4Identity()
	for idx := range doc.Nodes {
		if !hasParent[idx] {
			walk(idx, identity, 0)
		}
	}

	type weldKey struct{ x, y, z int64 }
	type triKey struct{ a, b, c int }
	vertexMap := make(map[weldKey]int)
	seenTris := make(map[triKey]struct{})
	positions := make([]float64, 0, 1024)
	indices := make([]int, 0, 1024)

	addVertex := func(x, y, z float64) int {
		rx := roundCollisionCoord(x)
		ry := roundCollisionCoord(y)
		rz := roundCollisionCoord(z)
		key := weldKey{
			x: int64(math.Round(rx * 1e4)),
			y: int64(math.Round(ry * 1e4)),
			z: int64(math.Round(rz * 1e4)),
		}
		if id, ok := vertexMap[key]; ok {
			return id
		}
		id := len(positions) / 3
		vertexMap[key] = id
		positions = append(positions, rx, ry, rz)
		return id
	}

	for meshIdx, mesh := range doc.Meshes {
		matrices := meshMatrices[meshIdx]
		if len(matrices) == 0 {
			matrices = []gltfMat4{identity}
		}
		for _, prim := range mesh.Primitives {
			mode := 4
			if prim.Mode != nil {
				mode = *prim.Mode
			}
			if mode != 4 {
				continue
			}
			posAccIdx, ok := prim.Attributes["POSITION"]
			if !ok || posAccIdx < 0 || posAccIdx >= len(doc.Accessors) {
				continue
			}
			posAcc := doc.Accessors[posAccIdx]
			if posAcc.BufferView == nil || posAcc.ComponentType != gltfComponentTypeFloat32 || posAcc.Type != "VEC3" || posAcc.Count <= 0 {
				return nil, fmt.Errorf("unsupported position accessor format")
			}
			posBVIdx := *posAcc.BufferView
			if posBVIdx < 0 || posBVIdx >= len(doc.BufferViews) {
				return nil, fmt.Errorf("position bufferView out of range")
			}
			posBV := doc.BufferViews[posBVIdx]
			posStride := posBV.ByteStride
			if posStride == 0 {
				posStride = 12
			}
			if posStride < 12 {
				return nil, fmt.Errorf("invalid position byteStride")
			}
			posBase := posBV.ByteOffset + posAcc.ByteOffset
			if posBase < 0 || posBase+(posAcc.Count-1)*posStride+12 > len(binChunk) {
				return nil, fmt.Errorf("position buffer out of range")
			}

			var rawIndices []int
			if prim.Indices != nil {
				idxAccIdx := *prim.Indices
				if idxAccIdx < 0 || idxAccIdx >= len(doc.Accessors) {
					return nil, fmt.Errorf("indices accessor out of range")
				}
				idxAcc := doc.Accessors[idxAccIdx]
				if idxAcc.BufferView == nil || idxAcc.Count < 3 {
					continue
				}
				idxBVIdx := *idxAcc.BufferView
				if idxBVIdx < 0 || idxBVIdx >= len(doc.BufferViews) {
					return nil, fmt.Errorf("indices bufferView out of range")
				}
				idxBV := doc.BufferViews[idxBVIdx]
				var elemSize int
				switch idxAcc.ComponentType {
				case gltfComponentTypeUnsignedByte:
					elemSize = 1
				case gltfComponentTypeUnsignedShort:
					elemSize = 2
				case gltfComponentTypeUnsignedInt:
					elemSize = 4
				default:
					return nil, fmt.Errorf("unsupported index componentType %d", idxAcc.ComponentType)
				}
				idxStride := idxBV.ByteStride
				if idxStride == 0 {
					idxStride = elemSize
				}
				idxBase := idxBV.ByteOffset + idxAcc.ByteOffset
				if idxBase < 0 || idxBase+(idxAcc.Count-1)*idxStride+elemSize > len(binChunk) {
					return nil, fmt.Errorf("indices buffer out of range")
				}
				rawIndices = make([]int, idxAcc.Count)
				for i := 0; i < idxAcc.Count; i++ {
					off := idxBase + i*idxStride
					switch idxAcc.ComponentType {
					case gltfComponentTypeUnsignedByte:
						rawIndices[i] = int(binChunk[off])
					case gltfComponentTypeUnsignedShort:
						rawIndices[i] = int(binary.LittleEndian.Uint16(binChunk[off : off+2]))
					case gltfComponentTypeUnsignedInt:
						rawIndices[i] = int(binary.LittleEndian.Uint32(binChunk[off : off+4]))
					}
				}
			} else {
				rawIndices = make([]int, posAcc.Count)
				for i := 0; i < posAcc.Count; i++ {
					rawIndices[i] = i
				}
			}

			for _, mat := range matrices {
				mapped := make([]int, posAcc.Count)
				for i := 0; i < posAcc.Count; i++ {
					off := posBase + i*posStride
					fx := float64(math.Float32frombits(binary.LittleEndian.Uint32(binChunk[off : off+4])))
					fy := float64(math.Float32frombits(binary.LittleEndian.Uint32(binChunk[off+4 : off+8])))
					fz := float64(math.Float32frombits(binary.LittleEndian.Uint32(binChunk[off+8 : off+12])))
					if !isFiniteNumber(fx) || !isFiniteNumber(fy) || !isFiniteNumber(fz) {
						return nil, fmt.Errorf("non-finite vertex position")
					}
					wx, wy, wz := gltfMat4TransformPoint(mat, fx, fy, fz)
					mapped[i] = addVertex(wx, wy, wz)
				}

				for i := 0; i+2 < len(rawIndices); i += 3 {
					r0, r1, r2 := rawIndices[i], rawIndices[i+1], rawIndices[i+2]
					if r0 < 0 || r0 >= posAcc.Count || r1 < 0 || r1 >= posAcc.Count || r2 < 0 || r2 >= posAcc.Count {
						continue
					}
					i0, i1, i2 := mapped[r0], mapped[r1], mapped[r2]
					if i0 == i1 || i1 == i2 || i2 == i0 {
						continue
					}
					// 过滤零面积退化三角形。
					ax, ay, az := positions[i0*3], positions[i0*3+1], positions[i0*3+2]
					bx, by, bz := positions[i1*3], positions[i1*3+1], positions[i1*3+2]
					cx, cy, cz := positions[i2*3], positions[i2*3+1], positions[i2*3+2]
					abx, aby, abz := bx-ax, by-ay, bz-az
					acx, acy, acz := cx-ax, cy-ay, cz-az
					crx := aby*acz - abz*acy
					cry := abz*acx - abx*acz
					crz := abx*acy - aby*acx
					if crx*crx+cry*cry+crz*crz <= 1e-12 {
						continue
					}
					s0, s1, s2 := i0, i1, i2
					if s0 > s1 {
						s0, s1 = s1, s0
					}
					if s1 > s2 {
						s1, s2 = s2, s1
					}
					if s0 > s1 {
						s0, s1 = s1, s0
					}
					tk := triKey{s0, s1, s2}
					if _, dup := seenTris[tk]; dup {
						continue
					}
					seenTris[tk] = struct{}{}
					indices = append(indices, i0, i1, i2)
					if len(indices)/3 > maxTriangles {
						return nil, fmt.Errorf("collision mesh exceeds max triangles (%d)", maxTriangles)
					}
				}
			}
		}
	}

	if len(indices) < 3 {
		return nil, fmt.Errorf("collision mesh has no valid triangles")
	}

	// 压缩未引用顶点，保持 JSON 体积最小。
	vertCount := len(positions) / 3
	remap := make([]int, vertCount)
	for i := range remap {
		remap[i] = -1
	}
	compactPos := make([]float64, 0, len(positions))
	compactIdx := make([]int, len(indices))
	for i, src := range indices {
		dst := remap[src]
		if dst < 0 {
			dst = len(compactPos) / 3
			remap[src] = dst
			compactPos = append(compactPos, positions[src*3], positions[src*3+1], positions[src*3+2])
		}
		compactIdx[i] = dst
	}

	return &AssetCollisionMesh{
		Positions: compactPos,
		Indices:   compactIdx,
	}, nil
}
