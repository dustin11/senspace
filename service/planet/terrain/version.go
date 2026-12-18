package terrain

import (
	"encoding/json"
	"fmt"

	"senspace/pkg/bizerr"
)

// PreviousSchemaVersion 是未声明读取版本的已发布编辑器使用的协议。
const PreviousSchemaVersion = 10

// SupportsSchemaVersion 限定可读写的客户端版本；更早的数据库存档仍走历史迁移。
func SupportsSchemaVersion(version int) bool {
	return version == currentSchemaVersion || version == PreviousSchemaVersion
}

// DocumentForSchema 只裁剪返回给旧编辑器的副本。摘要始终指向完整存档，ETag 另含读取版本。
func DocumentForSchema(doc *DocumentResponse, version int) (*DocumentResponse, error) {
	if !SupportsSchemaVersion(version) || doc.SchemaVersion != currentSchemaVersion {
		return nil, bizerr.Parameter("地形格式不兼容，请更新编辑器")
	}
	if version == currentSchemaVersion {
		return doc, nil
	}
	var state terrainState
	if err := json.Unmarshal(doc.State, &state); err != nil {
		return nil, fmt.Errorf("read terrain for v10: %w", err)
	}
	for i := range state.Platforms {
		if theme := state.Platforms[i].Theme; theme != nil {
			theme.GroundPigment = nil
			theme.WaterwaysDataKey = ""
		}
	}
	for i := range state.Objects {
		state.Objects[i].RoadHub = nil
		hideInteriorFace(state.Objects[i].Shape)
	}
	for i := range state.Assemblies {
		a := &state.Assemblies[i]
		a.RoadHubs = nil
		if a.Building != nil {
			a.Building.SignAnchor = nil
		}
	}
	for _, prefab := range state.Prefabs {
		for i := range prefab.Parts {
			prefab.Parts[i].RoadHub = nil
			hideInteriorFace(prefab.Parts[i].Shape)
		}
	}
	projected := *doc
	projected.SchemaVersion = version
	data, err := json.Marshal(state)
	if err != nil {
		return nil, fmt.Errorf("encode terrain for v10: %w", err)
	}
	projected.State = data
	return &projected, nil
}

func hideInteriorFace(shape *terrainShape) {
	if shape == nil {
		return
	}
	shape.InteriorFace = nil
	if shape.Recipe != nil {
		for _, operand := range shape.Recipe.Operands {
			hideInteriorFace(operand.Shape)
		}
	}
}

// 只回填 V10 不能表达的属性。以提交的记录集合为准，删除的记录不会复活。
func restoreV11Fields(next, base *terrainState) {
	platforms := make(map[string]*terrainPlatformTheme, len(base.Platforms))
	for _, p := range base.Platforms {
		platforms[p.Id] = p.Theme
	}
	for _, p := range next.Platforms {
		old := platforms[p.Id]
		if old == nil || p.Theme == nil || p.Theme.Id != old.Id {
			continue
		}
		if p.Theme.GroundPigment == nil {
			p.Theme.GroundPigment = old.GroundPigment
		}
		if p.Theme.WaterwaysDataKey == "" {
			p.Theme.WaterwaysDataKey = old.WaterwaysDataKey
		}
	}
	objects := make(map[string]*terrainObject, len(base.Objects))
	for i := range base.Objects {
		objects[base.Objects[i].Id] = &base.Objects[i]
	}
	for i := range next.Objects {
		o := &next.Objects[i]
		old := objects[o.Id]
		if old == nil || o.PresetId != old.PresetId {
			continue
		}
		if o.RoadHub == nil {
			o.RoadHub = old.RoadHub
		}
		restoreInteriorFace(o.Shape, old.Shape)
	}
	assemblies := make(map[string]*terrainAssembly, len(base.Assemblies))
	for i := range base.Assemblies {
		assemblies[base.Assemblies[i].Id] = &base.Assemblies[i]
	}
	for i := range next.Assemblies {
		a := &next.Assemblies[i]
		old := assemblies[a.Id]
		if old == nil {
			continue
		}
		if a.RoadHubs == nil {
			a.RoadHubs = old.RoadHubs
		}
		if a.Building != nil && old.Building != nil && a.Building.SignAnchor == nil {
			a.Building.SignAnchor = old.Building.SignAnchor
		}
	}
	prefabs := make(map[string][]terrainPrefabPart, len(base.Prefabs))
	for _, p := range base.Prefabs {
		prefabs[p.Id] = p.Parts
	}
	for _, p := range next.Prefabs {
		parts := prefabs[p.Id]
		// 预制体内按部件槽位引用宿主，仅沿用相同布局、相同预设的部件属性。
		if len(parts) != len(p.Parts) {
			continue
		}
		for i := range p.Parts {
			part := &p.Parts[i]
			if part.PresetId != parts[i].PresetId {
				continue
			}
			if part.RoadHub == nil {
				part.RoadHub = parts[i].RoadHub
			}
			restoreInteriorFace(part.Shape, parts[i].Shape)
		}
	}
}

func restoreInteriorFace(next, base *terrainShape) {
	if next == nil || base == nil {
		return
	}
	if next.InteriorFace == nil {
		next.InteriorFace = base.InteriorFace
	}
	if next.Recipe == nil || base.Recipe == nil || next.Recipe.Operation != base.Recipe.Operation ||
		len(next.Recipe.Operands) != len(base.Recipe.Operands) {
		return
	}
	for i, operand := range next.Recipe.Operands {
		old := base.Recipe.Operands[i]
		if operand.PresetID == old.PresetID {
			restoreInteriorFace(operand.Shape, old.Shape)
		}
	}
}
