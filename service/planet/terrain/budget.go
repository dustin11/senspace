package terrain

import (
	"strings"

	"senspace/pkg/bizerr"
)

const (
	terrainGlobalPlatformScope  = "__global__"
	terrainStandaloneRoomScope  = "__standalone__"
)

// resolveTerrainObjectRoomID 读取物件记录的结构化室内房号（优先顶层 roomId，兼容 shape.roomId）。
func resolveTerrainObjectRoomID(object terrainObject) string {
	if id := strings.TrimSpace(object.RoomId); id != "" && id != "outside" {
		return id
	}
	if object.Shape != nil {
		if id := strings.TrimSpace(object.Shape.RoomID); id != "" && id != "outside" {
			return id
		}
	}
	return ""
}

// validateTerrainObjectBudgets 仅在发布保存与模板入库校验阶段执行：
// 按大陆/平台（platformId）隔离统计室外外壳物件，按（组合体 + roomId）独立统计室内物件，
// 并以 maxTotalObjects 兜底全星球总记录数，确保预览期零额外开销且与前端预算规则严格一致。
func validateTerrainObjectBudgets(objects []terrainObject, assemblies []terrainAssembly) error {
	if len(objects) > maxTotalObjects {
		return bizerr.Parameter("地形物件总数超过安全上限")
	}
	assemblyByMember := make(map[string]string, len(objects))
	for _, assembly := range assemblies {
		for _, memberID := range assembly.MemberIds {
			assemblyByMember[memberID] = assembly.Id
		}
	}
	platformShellCounts := make(map[string]int)
	roomCounts := make(map[string]int)
	for _, object := range objects {
		if roomID := resolveTerrainObjectRoomID(object); roomID != "" {
			asmScope := assemblyByMember[object.Id]
			if asmScope == "" {
				asmScope = terrainStandaloneRoomScope
			}
			key := asmScope + ":" + roomID
			roomCounts[key]++
			if roomCounts[key] > maxObjectsPerRoom {
				return bizerr.Parameter("单个房间内物件数量超过上限")
			}
			continue
		}
		platformScope := strings.TrimSpace(object.PlatformId)
		if platformScope == "" {
			platformScope = terrainGlobalPlatformScope
		}
		platformShellCounts[platformScope]++
		if platformShellCounts[platformScope] > maxObjectsPerPlatform {
			return bizerr.Parameter("单个大陆室外物件数量超过上限")
		}
	}
	return nil
}
