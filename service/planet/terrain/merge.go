package terrain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ensureTerrainStateSlices 保证地形状态所有顶层集合字段非 nil，避免空切片与 nil 误判差异。
func ensureTerrainStateSlices(state *terrainState) {
	if state == nil {
		return
	}
	if state.Platforms == nil {
		state.Platforms = []terrainPlatform{}
	}
	if state.Objects == nil {
		state.Objects = []terrainObject{}
	}
	if state.Assemblies == nil {
		state.Assemblies = []terrainAssembly{}
	}
	if state.Prefabs == nil {
		state.Prefabs = []terrainPrefab{}
	}
	if state.VegetationPatches == nil {
		state.VegetationPatches = []terrainVegetationPatch{}
	}
	if state.VegetationCoverageLayers == nil {
		state.VegetationCoverageLayers = []terrainVegetationCoverageLayer{}
	}
}

// normalizeForMerge 消除非语义格式差异（如旧材质别名、退役过渡字段、空切片 nil），确保三方比对只识别真实改动。
func normalizeForMerge(state *terrainState) {
	if state == nil {
		return
	}
	ensureTerrainStateSlices(state)
	for i := range state.Platforms {
		p := &state.Platforms[i]
		p.ContinentCode = strings.TrimSpace(p.ContinentCode)
		p.ContinentName = strings.TrimSpace(p.ContinentName)
		p.MaterialId = normalizeSurfaceMaterialID(p.MaterialId)
		if p.HeightField.Chunks == nil {
			p.HeightField.Chunks = []terrainHeightChunk{}
		}
		for j := range p.HeightField.Lakes {
			p.HeightField.Lakes[j].LegacyShoreRanges = nil
		}
		for j := range p.Mountains {
			p.Mountains[j].LegacyFootprintRanges = nil
		}
	}
	for i := range state.Objects {
		o := &state.Objects[i]
		o.PresetId = normalizeObjectPresetID(o.PresetId)
		if o.MaterialId != "" {
			o.MaterialId = normalizeSurfaceMaterialID(o.MaterialId)
		}
	}
}

func jsonBytesEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(ab, bb)
}

func pick3Way[T any](base, current, submitted T) T {
	if jsonBytesEqual(submitted, base) {
		return current
	}
	return submitted
}

func pick3WayString(base, current, submitted string) string {
	if submitted == base {
		return current
	}
	return submitted
}

func pick3WayInt(base, current, submitted int) int {
	if submitted == base {
		return current
	}
	return submitted
}

func pick3WayInt64(base, current, submitted int64) int64 {
	if submitted == base {
		return current
	}
	return submitted
}

func pick3WayFloat64(base, current, submitted float64) float64 {
	if submitted == base {
		return current
	}
	return submitted
}

func pick3WayBool(base, current, submitted bool) bool {
	if submitted == base {
		return current
	}
	return submitted
}

// mergeKeyedSlice 对带稳定主键的集合执行确定性三方合并：
// 1. 保留服务端新增与未在客户端修改/删除的记录；
// 2. 应用客户端新增、修改与显式删除；
// 3. 当双方对同一主键均做了修改时，调用 mergeItem（若提供）做字段级合并，否则以客户端为准。
func mergeKeyedSlice[T any, K comparable](
	base, current, submitted []T,
	keyOf func(T) K,
	mergeItem func(base, current, submitted T) T,
) []T {
	baseMap := make(map[K]T, len(base))
	for _, item := range base {
		baseMap[keyOf(item)] = item
	}
	subMap := make(map[K]T, len(submitted))
	for _, item := range submitted {
		subMap[keyOf(item)] = item
	}
	currSet := make(map[K]struct{}, len(current))
	result := make([]T, 0, len(current)+len(submitted))

	for _, currItem := range current {
		k := keyOf(currItem)
		currSet[k] = struct{}{}
		baseItem, inBase := baseMap[k]
		subItem, inSub := subMap[k]
		if inBase {
			if !inSub {
				// 客户端显式删除了该记录。
				continue
			}
			if jsonBytesEqual(subItem, baseItem) {
				// 客户端未修改，保留服务端当前值（含服务端期间的更新）。
				result = append(result, currItem)
				continue
			}
			if mergeItem != nil {
				result = append(result, mergeItem(baseItem, currItem, subItem))
			} else {
				result = append(result, subItem)
			}
			continue
		}
		// 服务端在 base 之后新增的记录。
		if inSub {
			// 极少数情况双方新增了同一 ID，优先保留客户端结果（如提供细粒度合并则尽量保留两端新属性）。
			if mergeItem != nil {
				var zero T
				result = append(result, mergeItem(zero, currItem, subItem))
			} else {
				result = append(result, subItem)
			}
		} else {
			result = append(result, currItem)
		}
	}

	for _, subItem := range submitted {
		k := keyOf(subItem)
		if _, inCurr := currSet[k]; inCurr {
			continue
		}
		baseItem, inBase := baseMap[k]
		if !inBase {
			// 客户端新增的记录。
			result = append(result, subItem)
			continue
		}
		if !jsonBytesEqual(subItem, baseItem) {
			// 服务端期间删除了该记录，但客户端对其做了主动修改，保留用户修改避免静默丢数。
			result = append(result, subItem)
		}
	}

	return result
}

// mergeTerrainStates 基于共同历史基准 base，把客户端提交 submitted 的变更无损合入服务端最新态 current。
func mergeTerrainStates(base, current, submitted *terrainState) *terrainState {
	normalizeForMerge(base)
	normalizeForMerge(current)
	normalizeForMerge(submitted)

	merged := &terrainState{
		AddressCounters: mergeAddressCounters(base.AddressCounters, current.AddressCounters, submitted.AddressCounters),
	}

	// 1. 合并平台（含主题子字段、高度块、湖泊、河流、山体、道路山洞）。
	merged.Platforms = mergeKeyedSlice(
		base.Platforms,
		current.Platforms,
		submitted.Platforms,
		func(p terrainPlatform) string { return p.Id },
		mergeTerrainPlatform,
	)
	platformIDs := make(map[string]struct{}, len(merged.Platforms))
	for _, p := range merged.Platforms {
		platformIDs[p.Id] = struct{}{}
	}

	// 2. 合并独立物件（字段级三方合并，保证服务端补充的 roadHub 等新字段与客户端姿态编辑互不覆盖）。
	rawObjects := mergeKeyedSlice(
		base.Objects,
		current.Objects,
		submitted.Objects,
		func(o terrainObject) string { return o.Id },
		mergeTerrainObject,
	)
	// 过滤因客户端删除平台而悬空的服务端物件。
	merged.Objects = make([]terrainObject, 0, len(rawObjects))
	validObjectIDs := make(map[string]struct{}, len(rawObjects))
	for _, o := range rawObjects {
		if o.PlatformId != "" {
			if _, ok := platformIDs[o.PlatformId]; !ok {
				continue
			}
		}
		merged.Objects = append(merged.Objects, o)
		validObjectIDs[o.Id] = struct{}{}
	}

	// 3. 合并紧凑植被批次，并注册有效实例 ID（patchId#key）供组合体与表面挂点校验。
	rawPatches := mergeKeyedSlice(
		base.VegetationPatches,
		current.VegetationPatches,
		submitted.VegetationPatches,
		func(p terrainVegetationPatch) string { return p.Id },
		nil,
	)
	merged.VegetationPatches = filterValidVegetationPatches(rawPatches, platformIDs, validObjectIDs)
	for _, patch := range merged.VegetationPatches {
		for idx, instance := range patch.Instances {
			instanceID := fmt.Sprintf("%s#%d", patch.Id, terrainVegetationKey(instance, idx))
			validObjectIDs[instanceID] = struct{}{}
		}
	}

	// 清理悬空的表面贴附引用，防止一方删除宿主后另一方新增挂件触发校验失败。
	for i := range merged.Objects {
		if anchor := merged.Objects[i].SurfaceAttachment; anchor != nil {
			if _, exists := validObjectIDs[anchor.HostObjectId]; !exists {
				merged.Objects[i].SurfaceAttachment = nil
			}
		}
	}
	for i := range merged.VegetationPatches {
		for j := range merged.VegetationPatches[i].Instances {
			if anchor := merged.VegetationPatches[i].Instances[j].SurfaceAttachment; anchor != nil {
				if _, exists := validObjectIDs[anchor.HostObjectId]; !exists {
					merged.VegetationPatches[i].Instances[j].SurfaceAttachment = nil
				}
			}
		}
	}

	// 4. 合并组合体（字段级 + 建筑元信息子字段 + memberIds 集合级三方合并）。
	subAssemblyMap := make(map[string]terrainAssembly, len(submitted.Assemblies))
	for _, a := range submitted.Assemblies {
		subAssemblyMap[a.Id] = a
	}
	baseAssemblyMap := make(map[string]terrainAssembly, len(base.Assemblies))
	for _, a := range base.Assemblies {
		baseAssemblyMap[a.Id] = a
	}
	rawAssemblies := mergeKeyedSlice(
		base.Assemblies,
		current.Assemblies,
		submitted.Assemblies,
		func(a terrainAssembly) string { return a.Id },
		mergeTerrainAssembly,
	)
	merged.Assemblies = reconcileMergedAssemblies(
		rawAssemblies,
		baseAssemblyMap,
		subAssemblyMap,
		platformIDs,
		validObjectIDs,
		&merged.AddressCounters,
	)

	// 5. 合并预制体。
	merged.Prefabs = mergeKeyedSlice(
		base.Prefabs,
		current.Prefabs,
		submitted.Prefabs,
		func(p terrainPrefab) string { return p.Id },
		nil,
	)

	// 6. 合并植被覆盖层（同层支持按瓦片坐标三方合并）并过滤悬空宿主。
	rawLayers := mergeKeyedSlice(
		base.VegetationCoverageLayers,
		current.VegetationCoverageLayers,
		submitted.VegetationCoverageLayers,
		func(l terrainVegetationCoverageLayer) string { return l.Id },
		mergeVegetationCoverageLayer,
	)
	merged.VegetationCoverageLayers = filterValidCoverageLayers(rawLayers, platformIDs, validObjectIDs)

	ensureTerrainStateSlices(merged)
	return merged
}

func mergeAddressCounters(base, current, submitted *terrainAddressCounters) *terrainAddressCounters {
	if base == nil && current == nil && submitted == nil {
		return nil
	}
	var maxCont, maxBldg int64
	for _, c := range []*terrainAddressCounters{base, current, submitted} {
		if c == nil {
			continue
		}
		if c.NextContinentSeq > maxCont {
			maxCont = c.NextContinentSeq
		}
		if c.NextBuildingSeq > maxBldg {
			maxBldg = c.NextBuildingSeq
		}
	}
	return &terrainAddressCounters{
		NextContinentSeq: maxCont,
		NextBuildingSeq:  maxBldg,
	}
}

func mergeTerrainPlatform(base, current, submitted terrainPlatform) terrainPlatform {
	return terrainPlatform{
		Id:            submitted.Id,
		Kind:          submitted.Kind,
		ContinentCode: pick3WayString(base.ContinentCode, current.ContinentCode, submitted.ContinentCode),
		ContinentName: pick3WayString(base.ContinentName, current.ContinentName, submitted.ContinentName),
		MaterialId:    pick3WayString(base.MaterialId, current.MaterialId, submitted.MaterialId),
		Transform:     pick3Way(base.Transform, current.Transform, submitted.Transform),
		SurfaceBlend:  pick3Way(base.SurfaceBlend, current.SurfaceBlend, submitted.SurfaceBlend),
		Fence:         pick3Way(base.Fence, current.Fence, submitted.Fence),
		Theme:         mergePlatformTheme(base.Theme, current.Theme, submitted.Theme),
		HeightField:   mergeTerrainHeightField(base.HeightField, current.HeightField, submitted.HeightField),
		Mountains: mergeKeyedSlice(
			base.Mountains,
			current.Mountains,
			submitted.Mountains,
			func(m terrainMountain) string { return m.Id },
			nil,
		),
		RoadTunnels: mergeKeyedSlice(
			base.RoadTunnels,
			current.RoadTunnels,
			submitted.RoadTunnels,
			func(t terrainRoadTunnel) string { return t.Id },
			nil,
		),
	}
}

func mergePlatformTheme(base, current, submitted *terrainPlatformTheme) *terrainPlatformTheme {
	if jsonBytesEqual(submitted, base) {
		return current
	}
	if submitted == nil {
		return nil
	}
	if current == nil {
		return submitted
	}
	// 仅当两端处于同一主题标识时做子字段三方合并；
	// 若 base 无主题且服务端已升级为完整声明式主题，而客户端仅携带同落点的精简旧标识（无环境/地表/河道配置），保留服务端升级后的主题。
	if submitted.Id != current.Id {
		clientBareTheme := submitted.Environment == nil && submitted.GroundPigment == nil &&
			submitted.WaterwaysDataKey == "" && submitted.DefaultCamera == nil
		serverRichTheme := current.Environment != nil || current.GroundPigment != nil ||
			current.WaterwaysDataKey != ""
		if base == nil && clientBareTheme && serverRichTheme &&
			(submitted.Placement == nil || jsonBytesEqual(submitted.Placement, current.Placement)) {
			return current
		}
		return submitted
	}
	var baseVal terrainPlatformTheme
	if base != nil && base.Id == current.Id {
		baseVal = *base
	}
	return &terrainPlatformTheme{
		Id:               submitted.Id,
		Placement:        pick3Way(baseVal.Placement, current.Placement, submitted.Placement),
		Params:           pick3Way(baseVal.Params, current.Params, submitted.Params),
		Environment:      pick3Way(baseVal.Environment, current.Environment, submitted.Environment),
		GroundPigment:    pick3Way(baseVal.GroundPigment, current.GroundPigment, submitted.GroundPigment),
		WaterwaysDataKey: pick3WayString(baseVal.WaterwaysDataKey, current.WaterwaysDataKey, submitted.WaterwaysDataKey),
		DefaultCamera:    pick3Way(baseVal.DefaultCamera, current.DefaultCamera, submitted.DefaultCamera),
	}
}

type heightChunkKey struct {
	x int
	z int
}

func mergeTerrainHeightField(base, current, submitted terrainHeightField) terrainHeightField {
	if jsonBytesEqual(submitted, base) {
		return current
	}
	// 格距变更时两份块坐标空间不再等价，直接以本次提交的完整高度场为准，避免混块错位。
	if current.CellSize != submitted.CellSize && submitted.CellSize != base.CellSize {
		return submitted
	}
	chunks := mergeKeyedSlice(
		base.Chunks,
		current.Chunks,
		submitted.Chunks,
		func(c terrainHeightChunk) heightChunkKey { return heightChunkKey{x: c.X, z: c.Z} },
		nil,
	)
	if chunks == nil {
		chunks = []terrainHeightChunk{}
	}
	return terrainHeightField{
		Version:         pick3WayInt(base.Version, current.Version, submitted.Version),
		Enabled:         pick3WayBool(base.Enabled, current.Enabled, submitted.Enabled),
		BaseHeight:      pick3WayFloat64(base.BaseHeight, current.BaseHeight, submitted.BaseHeight),
		CellSize:        pick3WayFloat64(base.CellSize, current.CellSize, submitted.CellSize),
		SamplesPerChunk: pick3WayInt(base.SamplesPerChunk, current.SamplesPerChunk, submitted.SamplesPerChunk),
		HeightUnit:      pick3WayFloat64(base.HeightUnit, current.HeightUnit, submitted.HeightUnit),
		ZeroCode:        pick3WayInt(base.ZeroCode, current.ZeroCode, submitted.ZeroCode),
		Chunks:          chunks,
		Lakes: mergeKeyedSlice(
			base.Lakes,
			current.Lakes,
			submitted.Lakes,
			func(l terrainLake) string { return l.Id },
			nil,
		),
		Rivers: mergeKeyedSlice(
			base.Rivers,
			current.Rivers,
			submitted.Rivers,
			func(r terrainRiver) string { return r.Id },
			nil,
		),
	}
}

func mergeTerrainObject(base, current, submitted terrainObject) terrainObject {
	// 当双方各自新增同 ID 物件（base.Id == ""）时，以客户端提交为主，同时尽量保留服务端附加的 roadHub。
	if base.Id == "" {
		merged := submitted
		if merged.RoadHub == nil && current.RoadHub != nil {
			merged.RoadHub = current.RoadHub
		}
		return merged
	}
	return terrainObject{
		Id:                submitted.Id,
		Kind:              submitted.Kind,
		PlatformId:        pick3WayString(base.PlatformId, current.PlatformId, submitted.PlatformId),
		RoomId:            pick3WayString(base.RoomId, current.RoomId, submitted.RoomId),
		PresetId:          pick3WayString(base.PresetId, current.PresetId, submitted.PresetId),
		MaterialId:        pick3WayString(base.MaterialId, current.MaterialId, submitted.MaterialId),
		Transform:         pick3Way(base.Transform, current.Transform, submitted.Transform),
		VariantSeed:       pick3WayInt64(base.VariantSeed, current.VariantSeed, submitted.VariantSeed),
		SurfaceAttachment: pick3Way(base.SurfaceAttachment, current.SurfaceAttachment, submitted.SurfaceAttachment),
		Shape:             pick3Way(base.Shape, current.Shape, submitted.Shape),
		RoadHub:           pick3Way(base.RoadHub, current.RoadHub, submitted.RoadHub),
	}
}

func mergeTerrainAssembly(base, current, submitted terrainAssembly) terrainAssembly {
	// 旧客户端没有版本字段。合并时将包版本与陈设指纹一起保留，避免二者来自不同存档。
	if submitted.InteriorRevision == nil {
		submitted.InteriorRevision = current.InteriorRevision
	}
	if base.Id == "" {
		merged := submitted
		if merged.Building == nil && current.Building != nil {
			merged.Building = current.Building
		}
		if len(merged.RoadHubs) == 0 && len(current.RoadHubs) > 0 {
			merged.RoadHubs = current.RoadHubs
		}
		return merged
	}
	return terrainAssembly{
		Id:               submitted.Id,
		Kind:             submitted.Kind,
		Name:             pick3WayString(base.Name, current.Name, submitted.Name),
		Transform:        pick3Way(base.Transform, current.Transform, submitted.Transform),
		MemberIds:        mergeMemberIDs(base.MemberIds, current.MemberIds, submitted.MemberIds),
		InteriorRevision: pick3Way(base.InteriorRevision, current.InteriorRevision, submitted.InteriorRevision),
		Building:         mergeAssemblyBuilding(base.Building, current.Building, submitted.Building),
		RoadHubs:         pick3Way(base.RoadHubs, current.RoadHubs, submitted.RoadHubs),
	}
}

func mergeMemberIDs(base, current, submitted []string) []string {
	if jsonBytesEqual(submitted, base) {
		return append([]string(nil), current...)
	}
	baseSet := make(map[string]struct{}, len(base))
	for _, id := range base {
		baseSet[id] = struct{}{}
	}
	subSet := make(map[string]struct{}, len(submitted))
	for _, id := range submitted {
		subSet[id] = struct{}{}
	}
	result := make([]string, 0, len(current)+len(submitted))
	seen := make(map[string]struct{}, len(current)+len(submitted))
	for _, id := range current {
		if _, wasInBase := baseSet[id]; wasInBase {
			if _, stillInSub := subSet[id]; !stillInSub {
				// 客户端显式移出了该成员。
				continue
			}
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	for _, id := range submitted {
		if _, wasInBase := baseSet[id]; wasInBase {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result
}

func mergeAssemblyBuilding(base, current, submitted *terrainBuildingMeta) *terrainBuildingMeta {
	if jsonBytesEqual(submitted, base) {
		return current
	}
	if submitted == nil {
		return nil
	}
	if current == nil {
		return submitted
	}
	var baseVal terrainBuildingMeta
	if base != nil {
		baseVal = *base
	}
	return &terrainBuildingMeta{
		Sign:             pick3Way(baseVal.Sign, current.Sign, submitted.Sign),
		SignAnchor:       pick3Way(baseVal.SignAnchor, current.SignAnchor, submitted.SignAnchor),
		Code:             pick3WayString(baseVal.Code, current.Code, submitted.Code),
		PlatformId:       pick3WayString(baseVal.PlatformId, current.PlatformId, submitted.PlatformId),
		StreetCorridorId: pick3WayString(baseVal.StreetCorridorId, current.StreetCorridorId, submitted.StreetCorridorId),
		EntryPoint:       pick3Way(baseVal.EntryPoint, current.EntryPoint, submitted.EntryPoint),
		Rooms: mergeKeyedSlice(
			baseVal.Rooms,
			current.Rooms,
			submitted.Rooms,
			func(r terrainBuildingRoom) string { return r.Uid },
			nil,
		),
		Portals:         pick3Way(baseVal.Portals, current.Portals, submitted.Portals),
		PortalSignature: pick3WayString(baseVal.PortalSignature, current.PortalSignature, submitted.PortalSignature),
	}
}

// reconcileMergedAssemblies 维护组合体合并后的跨记录不变量：
// 1. 过滤不存在的成员 ID 并去重；
// 2. 防止同一物件同时挂在两个组合体下（客户端改动过的组合体归属优先）；
// 3. 过滤成员不足 2 个的空组合体，避免悬空地址与重复建筑编号。
func reconcileMergedAssemblies(
	assemblies []terrainAssembly,
	baseMap, subMap map[string]terrainAssembly,
	platformIDs, validObjectIDs map[string]struct{},
	counters **terrainAddressCounters,
) []terrainAssembly {
	// 先确定客户端主动加入成员的归属优先权，防止跨组合体转移成员时造成重复归属。
	clientPreferredOwner := make(map[string]string)
	for _, a := range assemblies {
		subA, inSub := subMap[a.Id]
		if !inSub {
			continue
		}
		baseA, inBase := baseMap[a.Id]
		if inBase && jsonBytesEqual(subA.MemberIds, baseA.MemberIds) {
			continue
		}
		baseMembers := make(map[string]struct{}, len(baseA.MemberIds))
		for _, id := range baseA.MemberIds {
			baseMembers[id] = struct{}{}
		}
		for _, id := range subA.MemberIds {
			if _, had := baseMembers[id]; !had {
				clientPreferredOwner[id] = a.Id
			}
		}
	}

	claimedMembers := make(map[string]struct{}, len(validObjectIDs))
	usedBuildingCodes := make(map[string]struct{}, len(assemblies))
	result := make([]terrainAssembly, 0, len(assemblies))

	for _, a := range assemblies {
		filtered := make([]string, 0, len(a.MemberIds))
		seen := make(map[string]struct{}, len(a.MemberIds))
		for _, id := range a.MemberIds {
			if _, exists := validObjectIDs[id]; !exists {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			if preferred, hasPref := clientPreferredOwner[id]; hasPref && preferred != a.Id {
				continue
			}
			if _, taken := claimedMembers[id]; taken {
				continue
			}
			seen[id] = struct{}{}
			claimedMembers[id] = struct{}{}
			filtered = append(filtered, id)
		}
		if len(filtered) < 2 {
			continue
		}
		a.MemberIds = filtered
		if a.Building != nil {
			buildingCopy := *a.Building
			if buildingCopy.PlatformId != "" {
				if _, exists := platformIDs[buildingCopy.PlatformId]; !exists {
					buildingCopy.PlatformId = ""
				}
			}
			codeKey := strings.ToUpper(strings.TrimSpace(buildingCopy.Code))
			if codeKey != "" {
				if _, dup := usedBuildingCodes[codeKey]; dup {
					// 若两端离线各自新建了撞号建筑，顺延发号器自动避让。
					if *counters == nil {
						*counters = &terrainAddressCounters{NextContinentSeq: 1, NextBuildingSeq: 1}
					}
					if (*counters).NextBuildingSeq < 1 {
						(*counters).NextBuildingSeq = 1
					}
					for {
						candidate := fmt.Sprintf("B%03d", (*counters).NextBuildingSeq)
						(*counters).NextBuildingSeq++
						if _, used := usedBuildingCodes[candidate]; !used {
							buildingCopy.Code = candidate
							codeKey = candidate
							break
						}
					}
				}
				usedBuildingCodes[codeKey] = struct{}{}
			}
			a.Building = &buildingCopy
		}
		result = append(result, a)
	}
	return result
}

func filterValidVegetationPatches(
	patches []terrainVegetationPatch,
	platformIDs, objectIDs map[string]struct{},
) []terrainVegetationPatch {
	result := make([]terrainVegetationPatch, 0, len(patches))
	for _, patch := range patches {
		detached := len(patch.Instances) > 0
		for _, instance := range patch.Instances {
			if instance.Transform == nil {
				detached = false
				break
			}
		}
		if !detached {
			if patch.Surface.Kind == "terrain" {
				if _, ok := platformIDs[patch.Surface.PlatformId]; !ok {
					continue
				}
			} else if patch.Surface.Kind == "object" {
				if _, ok := objectIDs[patch.Surface.HostObjectId]; !ok {
					continue
				}
			}
		}
		instances := append([]terrainVegetationPatchInstance(nil), patch.Instances...)
		for i := range instances {
			trimmed := bytes.TrimSpace(instances[i].PlatformId)
			if len(trimmed) > 0 && string(trimmed) != "null" {
				var pid string
				if err := json.Unmarshal(trimmed, &pid); err == nil {
					if _, exists := platformIDs[pid]; !exists {
						instances[i].PlatformId = json.RawMessage("null")
					}
				}
			}
		}
		patch.Instances = instances
		result = append(result, patch)
	}
	return result
}

type coverageTileKey struct {
	axis   string
	facing int
	tileX  int
	tileY  int
}

func mergeVegetationCoverageLayer(base, current, submitted terrainVegetationCoverageLayer) terrainVegetationCoverageLayer {
	if base.Id == "" {
		return submitted
	}
	tileKey := func(t terrainVegetationCoverageTile) coverageTileKey {
		facing := 1
		if t.ProjectionFacing != nil {
			facing = *t.ProjectionFacing
		}
		return coverageTileKey{
			axis:   t.ProjectionAxis,
			facing: facing,
			tileX:  t.TileX,
			tileY:  t.TileY,
		}
	}
	return terrainVegetationCoverageLayer{
		Id:         submitted.Id,
		Kind:       submitted.Kind,
		CategoryId: pick3WayString(base.CategoryId, current.CategoryId, submitted.CategoryId),
		Surface:    pick3Way(base.Surface, current.Surface, submitted.Surface),
		Seed:       pick3WayInt64(base.Seed, current.Seed, submitted.Seed),
		Projection: pick3WayString(base.Projection, current.Projection, submitted.Projection),
		Tiles:      mergeKeyedSlice(base.Tiles, current.Tiles, submitted.Tiles, tileKey, nil),
	}
}

func filterValidCoverageLayers(
	layers []terrainVegetationCoverageLayer,
	platformIDs, validObjectIDs map[string]struct{},
) []terrainVegetationCoverageLayer {
	result := make([]terrainVegetationCoverageLayer, 0, len(layers))
	for _, layer := range layers {
		if len(layer.Tiles) == 0 {
			continue
		}
		if layer.Surface.Kind == "terrain" {
			if _, ok := platformIDs[layer.Surface.PlatformId]; !ok {
				continue
			}
		} else if layer.Surface.Kind == "object" {
			if _, ok := validObjectIDs[layer.Surface.HostObjectId]; !ok {
				continue
			}
		}
		result = append(result, layer)
	}
	return result
}
