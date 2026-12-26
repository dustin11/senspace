package terrain

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	address_domain "senspace/domain/planet/address"
	"senspace/pkg/bizerr"
	address_service "senspace/service/planet/address"
)

const (
	// maxSpatialCodeLength 空间编号最大字符长度（如 C01 / R001 / B001 / 101）。
	maxSpatialCodeLength = 16
	// maxSpatialNameRunes 空间显示名称最大字符数（按 Unicode 字符计数，保持简洁恰当）。
	maxSpatialNameRunes = 32
)

var (
	spatialCodePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,16}$`)
	roomUIDPattern     = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
)

// terrainAddressCounters 记录地形域单调递增的发号器计数（删旧不复用）。
type terrainAddressCounters struct {
	NextContinentSeq int64 `json:"nextContinentSeq,omitempty"`
	NextBuildingSeq  int64 `json:"nextBuildingSeq,omitempty"`
}

// terrainBuildingRoom 保存挂在组合体上的单个独立房间空间定义与编号。
type terrainBuildingRoom struct {
	Uid        string    `json:"uid"`
	Code       string    `json:"code"`
	Name       string    `json:"name,omitempty"`
	Floor      *int      `json:"floor,omitempty"`
	Min        []float64 `json:"min"`
	Max        []float64 `json:"max"`
	EntryPoint []float64 `json:"entryPoint,omitempty"`
}

// terrainBuildingSignAnchor 描述组合体局部坐标系下的 3D 建筑名牌固定挂点，免运行时按部件名猜位置。
type terrainBuildingSignAnchor struct {
	LocalPosition []float64 `json:"localPosition"`
	Yaw           *float64  `json:"yaw,omitempty"`
	Scale         *float64  `json:"scale,omitempty"`
}

// terrainBuildingMeta 保存组合体级的整栋建筑地址、临近道路及房间定义。
type terrainBuildingMeta struct {
	Sign             *address_service.SpatialSign `json:"sign,omitempty"`
	SignAnchor       *terrainBuildingSignAnchor   `json:"signAnchor,omitempty"`
	Code             string                       `json:"code"`
	PlatformId       string                       `json:"platformId,omitempty"`
	StreetCorridorId string                       `json:"streetCorridorId,omitempty"`
	EntryPoint       []float64                    `json:"entryPoint,omitempty"`
	Rooms            []terrainBuildingRoom        `json:"rooms,omitempty"`
	Portals          []terrainRoomPortal          `json:"portals,omitempty"`
	PortalSignature  string                       `json:"portalSignature,omitempty"`
}

func validateSpatialAddressCounters(counters *terrainAddressCounters) error {
	if counters == nil {
		return nil
	}
	if counters.NextContinentSeq < 0 || counters.NextContinentSeq > 1_000_000_000 ||
		counters.NextBuildingSeq < 0 || counters.NextBuildingSeq > 1_000_000_000 {
		return bizerr.Parameter("地形地址发号器计数无效")
	}
	return nil
}

func validateContinentAddress(platform *terrainPlatform, usedContinentCodes map[string]struct{}) error {
	platform.ContinentCode = strings.TrimSpace(platform.ContinentCode)
	platform.ContinentName = strings.TrimSpace(platform.ContinentName)
	if platform.ContinentCode != "" {
		if len(platform.ContinentCode) > maxSpatialCodeLength || !spatialCodePattern.MatchString(platform.ContinentCode) {
			return bizerr.Parameter("大陆编号仅支持 1~16 位字母、数字、下划线或短横线")
		}
		key := strings.ToUpper(platform.ContinentCode)
		if _, dup := usedContinentCodes[key]; dup {
			return bizerr.Parameter("同一星球存在重复的大陆编号：" + platform.ContinentCode)
		}
		usedContinentCodes[key] = struct{}{}
	}
	if platform.ContinentName != "" &&
		(utf8.RuneCountInString(platform.ContinentName) > maxSpatialNameRunes || hasDisallowedControlOrBidi(platform.ContinentName)) {
		return bizerr.Parameter("大陆名称不能超过 32 个字符")
	}
	return nil
}

func isValidSpatialPoint(p []float64) bool {
	if len(p) != 3 {
		return false
	}
	for _, n := range p {
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) > 10000 {
			return false
		}
	}
	return true
}

func validateAssemblyBuilding(
	assemblyName string,
	building *terrainBuildingMeta,
	platformIds map[string]struct{},
	usedBuildingCodes map[string]struct{},
	usedRoomUids map[string]struct{},
) error {
	if building == nil {
		return nil
	}
	trimmedName := strings.TrimSpace(assemblyName)
	if trimmedName == "" || utf8.RuneCountInString(trimmedName) > maxSpatialNameRunes || hasDisallowedControlOrBidi(trimmedName) {
		return bizerr.Parameter("建筑名称不能为空且不能超过 32 个字符")
	}
	building.Code = strings.TrimSpace(building.Code)
	if len(building.Code) > maxSpatialCodeLength || !spatialCodePattern.MatchString(building.Code) {
		return bizerr.Parameter("建筑编号仅支持 1~16 位字母、数字、下划线或短横线")
	}
	if err := building.Sign.Validate(); err != nil {
		return err
	}
	if anchor := building.SignAnchor; anchor != nil {
		if !isValidSpatialPoint(anchor.LocalPosition) {
			return bizerr.Parameter("建筑名牌挂点坐标无效")
		}
		if anchor.Yaw != nil && (math.IsNaN(*anchor.Yaw) || math.IsInf(*anchor.Yaw, 0) || math.Abs(*anchor.Yaw) > math.Pi*4) {
			return bizerr.Parameter("建筑名牌挂点偏航角无效")
		}
		if anchor.Scale != nil && (math.IsNaN(*anchor.Scale) || math.IsInf(*anchor.Scale, 0) || *anchor.Scale <= 0 || *anchor.Scale > 50) {
			return bizerr.Parameter("建筑名牌挂点缩放无效")
		}
	}
	codeKey := strings.ToUpper(building.Code)
	if _, dup := usedBuildingCodes[codeKey]; dup {
		return bizerr.Parameter("同一星球存在重复的建筑编号：" + building.Code)
	}
	usedBuildingCodes[codeKey] = struct{}{}

	building.PlatformId = strings.TrimSpace(building.PlatformId)
	if building.PlatformId != "" {
		if _, exists := platformIds[building.PlatformId]; !exists {
			return bizerr.Parameter("建筑所属大陆不存在")
		}
	}
	building.StreetCorridorId = strings.TrimSpace(building.StreetCorridorId)
	if building.StreetCorridorId != "" &&
		(len(building.StreetCorridorId) > 128 || hasDisallowedControlOrBidi(building.StreetCorridorId)) {
		return bizerr.Parameter("建筑关联道路标识无效")
	}
	if len(building.EntryPoint) > 0 && !isValidSpatialPoint(building.EntryPoint) {
		return bizerr.Parameter("建筑入口坐标无效")
	}
	if len(building.Rooms) > 64 {
		return bizerr.Parameter("单栋建筑房间数量超过上限")
	}
	if len(building.Portals) > 256 || len(building.PortalSignature) > 128 || hasDisallowedControlOrBidi(building.PortalSignature) {
		return bizerr.Parameter("建筑门窗开口或封闭指纹无效")
	}

	roomCodes := map[string]bool{"outside": true}
	roomCodeUpper := map[string]struct{}{}
	for i := range building.Rooms {
		room := &building.Rooms[i]
		room.Uid = strings.TrimSpace(room.Uid)
		room.Code = strings.TrimSpace(room.Code)
		room.Name = strings.TrimSpace(room.Name)
		if !roomUIDPattern.MatchString(room.Uid) {
			return bizerr.Parameter("房间永久标识无效")
		}
		if _, dup := usedRoomUids[room.Uid]; dup {
			return bizerr.Parameter("同一星球存在重复的房间永久标识：" + room.Uid)
		}
		usedRoomUids[room.Uid] = struct{}{}

		if len(room.Code) > maxSpatialCodeLength || !spatialCodePattern.MatchString(room.Code) || strings.EqualFold(room.Code, "outside") {
			return bizerr.Parameter("房间编号仅支持 1~16 位合法字符且不能为 outside")
		}
		upperCode := strings.ToUpper(room.Code)
		if _, dup := roomCodeUpper[upperCode]; dup {
			return bizerr.Parameter("同一建筑内存在重复的房间编号：" + room.Code)
		}
		roomCodeUpper[upperCode] = struct{}{}
		roomCodes[room.Code] = true

		if room.Name != "" && (utf8.RuneCountInString(room.Name) > maxSpatialNameRunes || hasDisallowedControlOrBidi(room.Name)) {
			return bizerr.Parameter("房间名称不能超过 32 个字符")
		}
		if room.Floor != nil && (*room.Floor < -20 || *room.Floor > 200) {
			return bizerr.Parameter("房间楼层超出范围")
		}
		if !isValidSpatialPoint(room.Min) || !isValidSpatialPoint(room.Max) {
			return bizerr.Parameter("房间包围盒坐标无效")
		}
		for axis := 0; axis < 3; axis++ {
			if room.Min[axis] >= room.Max[axis] {
				return bizerr.Parameter("房间包围盒最小角必须小于最大角")
			}
		}
		if len(room.EntryPoint) > 0 && !isValidSpatialPoint(room.EntryPoint) {
			return bizerr.Parameter("房间入口坐标无效")
		}
	}

	if len(building.Portals) > 0 {
		layout := &terrainRoomLayout{
			Signature: building.PortalSignature,
			Rooms:     make([]terrainRoom, 0, len(building.Rooms)),
			Portals:   building.Portals,
		}
		for _, room := range building.Rooms {
			layout.Rooms = append(layout.Rooms, terrainRoom{
				ID:  room.Code,
				Min: room.Min,
				Max: room.Max,
			})
		}
		if err := validateTerrainRooms(layout); err != nil {
			return err
		}
	}
	return nil
}

// transformLocalPointByTerrainTransform 按 Three.js 默认 XYZ 欧拉序将组合体局部点转至地形根坐标。
func transformLocalPointByTerrainTransform(t terrainTransform, local []float64) [3]float64 {
	lx, ly, lz := 0.0, 0.0, 0.0
	if len(local) == 3 {
		lx, ly, lz = local[0], local[1], local[2]
	}
	sx, sy, sz := 1.0, 1.0, 1.0
	if len(t.Scale) == 3 {
		sx, sy, sz = t.Scale[0], t.Scale[1], t.Scale[2]
	}
	px, py, pz := 0.0, 0.0, 0.0
	if len(t.Position) == 3 {
		px, py, pz = t.Position[0], t.Position[1], t.Position[2]
	}
	rx, ry, rz := 0.0, 0.0, 0.0
	if len(t.Rotation) == 3 {
		rx, ry, rz = t.Rotation[0], t.Rotation[1], t.Rotation[2]
	}
	x, y, z := lx*sx, ly*sy, lz*sz
	// Rx
	cx, sxr := math.Cos(rx), math.Sin(rx)
	y1 := y*cx - z*sxr
	z1 := y*sxr + z*cx
	// Ry
	cy, syr := math.Cos(ry), math.Sin(ry)
	x2 := x*cy + z1*syr
	z2 := -x*syr + z1*cy
	// Rz
	cz, szr := math.Cos(rz), math.Sin(rz)
	x3 := x2*cz - y1*szr
	y3 := x2*szr + y1*cz
	return [3]float64{x3 + px, y3 + py, z2 + pz}
}

func marshalBoundsJSON(minP, maxP [3]float64) string {
	payload := struct {
		Min [3]float64 `json:"min"`
		Max [3]float64 `json:"max"`
	}{
		Min: [3]float64{math.Round(minP[0]*1000) / 1000, math.Round(minP[1]*1000) / 1000, math.Round(minP[2]*1000) / 1000},
		Max: [3]float64{math.Round(maxP[0]*1000) / 1000, math.Round(maxP[1]*1000) / 1000, math.Round(maxP[2]*1000) / 1000},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return string(raw)
}

func transformBoxBounds(t terrainTransform, minLocal, maxLocal []float64) ([3]float64, [3]float64) {
	minOut := [3]float64{math.Inf(1), math.Inf(1), math.Inf(1)}
	maxOut := [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
	for ix := 0; ix < 2; ix++ {
		for iy := 0; iy < 2; iy++ {
			for iz := 0; iz < 2; iz++ {
				cx := minLocal[0]
				if ix == 1 {
					cx = maxLocal[0]
				}
				cy := minLocal[1]
				if iy == 1 {
					cy = maxLocal[1]
				}
				cz := minLocal[2]
				if iz == 1 {
					cz = maxLocal[2]
				}
				p := transformLocalPointByTerrainTransform(t, []float64{cx, cy, cz})
				for a := 0; a < 3; a++ {
					if p[a] < minOut[a] {
						minOut[a] = p[a]
					}
					if p[a] > maxOut[a] {
						maxOut[a] = p[a]
					}
				}
			}
		}
	}
	return minOut, maxOut
}

func resolveNearestPlatformId(platforms []terrainPlatform, point [3]float64) string {
	bestId := ""
	bestDistSq := math.Inf(1)
	for _, platform := range platforms {
		if len(platform.Transform.Position) != 3 || len(platform.Transform.Scale) != 3 {
			continue
		}
		halfX := math.Abs(platform.Transform.Scale[0]) * 0.5
		halfZ := math.Abs(platform.Transform.Scale[2]) * 0.5
		dx := point[0] - platform.Transform.Position[0]
		dz := point[2] - platform.Transform.Position[2]
		if math.Abs(dx) <= halfX+2 && math.Abs(dz) <= halfZ+2 {
			return platform.Id
		}
		distSq := dx*dx + dz*dz
		if distSq < bestDistSq {
			bestDistSq = distSq
			bestId = platform.Id
		}
	}
	return bestId
}

// ExtractSpatialAddresses 从已校验的地形状态中提取大陆、建筑与房间空间地址投影。
func ExtractSpatialAddresses(rawState json.RawMessage) ([]address_service.SyncEntry, error) {
	unpacked, _, err := expandTerrainObjectBlock(rawState)
	if err != nil {
		return nil, err
	}
	var state terrainState
	if err := json.Unmarshal(unpacked, &state); err != nil {
		return nil, err
	}
	return spatialAddressesFromState(&state), nil
}

// 发布时直接读取已规范化的物件和组合体，避免为地址投影再次解压整份地形。
func spatialAddressesFromState(state *terrainState) []address_service.SyncEntry {
	entries := make([]address_service.SyncEntry, 0, len(state.Platforms)+len(state.Assemblies)*2)
	for _, platform := range state.Platforms {
		if strings.TrimSpace(platform.ContinentCode) == "" {
			continue
		}
		pos := [3]float64{}
		scale := [3]float64{32, 1, 32}
		if len(platform.Transform.Position) == 3 {
			copy(pos[:], platform.Transform.Position)
		}
		if len(platform.Transform.Scale) == 3 {
			copy(scale[:], platform.Transform.Scale)
		}
		// 动态覆盖平台上的山体高度与湖盆深度，兼容 1:1 真实米制大高差大陆。
		minY := pos[1] - 8
		maxY := pos[1] + 48
		for _, m := range platform.Mountains {
			if top := pos[1] + m.Height + 6; top > maxY {
				maxY = top
			}
		}
		for _, l := range platform.HeightField.Lakes {
			if bottom := pos[1] - l.Depth - 2; bottom < minY {
				minY = bottom
			}
		}
		minP := [3]float64{pos[0] - math.Abs(scale[0])*0.5, minY, pos[2] - math.Abs(scale[2])*0.5}
		maxP := [3]float64{pos[0] + math.Abs(scale[0])*0.5, maxY, pos[2] + math.Abs(scale[2])*0.5}
		name := strings.TrimSpace(platform.ContinentName)
		if name == "" {
			name = platform.ContinentCode
		}
		entries = append(entries, address_service.SyncEntry{
			EntityKind:   address_domain.EntityKindContinent,
			EntityUid:    platform.Id,
			ContinentUid: platform.Id,
			Code:         platform.ContinentCode,
			Name:         name,
			AnchorX:      pos[0],
			AnchorY:      pos[1],
			AnchorZ:      pos[2],
			BoundsJson:   marshalBoundsJSON(minP, maxP),
		})
	}

	objectById := make(map[string][]float64, len(state.Objects))
	for i := range state.Objects {
		obj := &state.Objects[i]
		objectById[obj.Id] = obj.Transform.Position
	}

	for _, assembly := range state.Assemblies {
		if assembly.Building == nil || strings.TrimSpace(assembly.Building.Code) == "" {
			continue
		}
		b := assembly.Building
		anchor := transformLocalPointByTerrainTransform(assembly.Transform, b.EntryPoint)
		continentUid := b.PlatformId
		if continentUid == "" {
			continentUid = resolveNearestPlatformId(state.Platforms, anchor)
		}
		// 用成员中心估算建筑外包盒，供聚焦视角估算。
		bMin := [3]float64{anchor[0] - 2, anchor[1] - 1, anchor[2] - 2}
		bMax := [3]float64{anchor[0] + 2, anchor[1] + 4, anchor[2] + 2}
		hasMember := false
		for _, memberId := range assembly.MemberIds {
			if p := objectById[memberId]; len(p) == 3 {
				if !hasMember {
					bMin = [3]float64{p[0] - 1, p[1] - 1, p[2] - 1}
					bMax = [3]float64{p[0] + 1, p[1] + 1, p[2] + 1}
					hasMember = true
				} else {
					for a := 0; a < 3; a++ {
						if p[a]-1 < bMin[a] {
							bMin[a] = p[a] - 1
						}
						if p[a]+1 > bMax[a] {
							bMax[a] = p[a] + 1
						}
					}
				}
			}
		}
		entries = append(entries, address_service.SyncEntry{
			EntityKind:   address_domain.EntityKindBuilding,
			EntityUid:    assembly.Id,
			ContinentUid: continentUid,
			RoadUid:      b.StreetCorridorId,
			Code:         b.Code,
			Name:         assembly.Name,
			AnchorX:      anchor[0],
			AnchorY:      anchor[1],
			AnchorZ:      anchor[2],
			BoundsJson:   marshalBoundsJSON(bMin, bMax),
		})
		for _, room := range b.Rooms {
			localEntry := room.EntryPoint
			if len(localEntry) != 3 {
				localEntry = []float64{
					(room.Min[0] + room.Max[0]) * 0.5,
					room.Min[1] + math.Min(1.5, (room.Max[1]-room.Min[1])*0.5),
					(room.Min[2] + room.Max[2]) * 0.5,
				}
			}
			roomAnchor := transformLocalPointByTerrainTransform(assembly.Transform, localEntry)
			rMin, rMax := transformBoxBounds(assembly.Transform, room.Min, room.Max)
			floor := 1
			if room.Floor != nil {
				floor = *room.Floor
			}
			entries = append(entries, address_service.SyncEntry{
				EntityKind:   address_domain.EntityKindRoom,
				EntityUid:    room.Uid,
				ParentUid:    assembly.Id,
				ContinentUid: continentUid,
				RoadUid:      b.StreetCorridorId,
				Code:         room.Code,
				Name:         room.Name,
				Floor:        floor,
				AnchorX:      roomAnchor[0],
				AnchorY:      roomAnchor[1],
				AnchorZ:      roomAnchor[2],
				BoundsJson:   marshalBoundsJSON(rMin, rMax),
			})
		}
	}
	return entries
}
