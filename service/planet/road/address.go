package road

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
	// maxRoadCodeLength 道路编号最大字符长度（如 R001）。
	maxRoadCodeLength = 16
	// maxRoadNameRunes 道路显示名称最大字符数（按 Unicode 字符计数，保持简洁恰当）。
	maxRoadNameRunes = 32
)

var roadCodePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,16}$`)

func hasDisallowedRoadNameChars(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return true
		}
	}
	return false
}

// roadAddressCounters 记录道路逻辑走廊单调递增的发号器计数（删旧不复用）。
type roadAddressCounters struct {
	NextRoadSeq int64 `json:"nextRoadSeq,omitempty"`
}

// roadCorridor 保存一条逻辑道路的稳定编号、名称及所属大陆列表（以 edge.corridorId 为主键）。
type roadCorridor struct {
	Sign        *address_service.SpatialSign `json:"sign,omitempty"`
	Id          string                       `json:"id"`
	Code        string                       `json:"code"`
	Name        string                       `json:"name,omitempty"`
	PlatformId  string                       `json:"platformId,omitempty"`
	PlatformIds []string                     `json:"platformIds,omitempty"`
}

func validateRoadCorridors(state *roadState) error {
	if state.AddressCounters != nil {
		if state.AddressCounters.NextRoadSeq < 0 || state.AddressCounters.NextRoadSeq > 1_000_000_000 {
			return bizerr.Parameter("道路地址发号器计数无效")
		}
	}
	if len(state.Corridors) > maxRoadEdges {
		return bizerr.Parameter("逻辑道路数量超过上限")
	}
	seenIds := make(map[string]struct{}, len(state.Corridors))
	seenCodes := make(map[string]struct{}, len(state.Corridors))
	for i := range state.Corridors {
		corridor := &state.Corridors[i]
		corridor.Id = strings.TrimSpace(corridor.Id)
		corridor.Code = strings.TrimSpace(corridor.Code)
		corridor.Name = strings.TrimSpace(corridor.Name)
		corridor.PlatformId = strings.TrimSpace(corridor.PlatformId)
		if !validReference(corridor.Id) {
			return bizerr.Parameter("逻辑道路标识无效")
		}
		if _, dup := seenIds[corridor.Id]; dup {
			return bizerr.Parameter("存在重复的逻辑道路标识")
		}
		seenIds[corridor.Id] = struct{}{}

		if len(corridor.Code) > maxRoadCodeLength || !roadCodePattern.MatchString(corridor.Code) {
			return bizerr.Parameter("道路编号仅支持 1~16 位字母、数字、下划线或短横线")
		}
		if err := corridor.Sign.Validate(); err != nil {
			return err
		}
		codeKey := strings.ToUpper(corridor.Code)
		if _, dup := seenCodes[codeKey]; dup {
			return bizerr.Parameter("同一星球存在重复的道路编号：" + corridor.Code)
		}
		seenCodes[codeKey] = struct{}{}

		if corridor.Name != "" && (utf8.RuneCountInString(corridor.Name) > maxRoadNameRunes || hasDisallowedRoadNameChars(corridor.Name)) {
			return bizerr.Parameter("道路名称不能超过 32 个字符")
		}
		if corridor.PlatformId != "" && !validReference(corridor.PlatformId) {
			return bizerr.Parameter("道路所属大陆标识无效")
		}
		if len(corridor.PlatformIds) > 32 {
			return bizerr.Parameter("道路途径大陆数量超过上限")
		}
		if len(corridor.PlatformIds) > 0 {
			cleaned := make([]string, 0, len(corridor.PlatformIds))
			seenPlat := make(map[string]struct{}, len(corridor.PlatformIds))
			for _, pid := range corridor.PlatformIds {
				pid = strings.TrimSpace(pid)
				if !validReference(pid) {
					return bizerr.Parameter("道路途径大陆标识无效")
				}
				if _, dup := seenPlat[pid]; dup {
					continue
				}
				seenPlat[pid] = struct{}{}
				cleaned = append(cleaned, pid)
			}
			corridor.PlatformIds = cleaned
		}
	}
	return nil
}

func pruneRoadCorridorsAfterPlatformRemoval(
	corridors []roadCorridor,
	keptEdges []roadEdge,
	removedPlatformIds map[string]struct{},
) []roadCorridor {
	if len(corridors) == 0 {
		return nil
	}
	activeCorridorIds := make(map[string]struct{}, len(keptEdges))
	for _, edge := range keptEdges {
		cid := edge.CorridorId
		if cid == "" {
			cid = edge.Id
		}
		activeCorridorIds[cid] = struct{}{}
	}
	kept := make([]roadCorridor, 0, len(corridors))
	for _, c := range corridors {
		if _, alive := activeCorridorIds[c.Id]; !alive {
			continue
		}
		if _, removed := removedPlatformIds[c.PlatformId]; removed {
			c.PlatformId = ""
		}
		if len(c.PlatformIds) > 0 {
			nextIds := make([]string, 0, len(c.PlatformIds))
			for _, pid := range c.PlatformIds {
				if _, removed := removedPlatformIds[pid]; !removed {
					nextIds = append(nextIds, pid)
				}
			}
			c.PlatformIds = nextIds
			if c.PlatformId == "" && len(nextIds) > 0 {
				c.PlatformId = nextIds[0]
			}
		}
		kept = append(kept, c)
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func nodeAnchorPoint(anchor roadAnchor) ([3]float64, string, bool) {
	switch anchor.Kind {
	case "surface":
		if len(anchor.SurfacePoint) == 3 {
			return [3]float64{anchor.SurfacePoint[0], anchor.SurfacePoint[1] + anchor.NormalOffset, anchor.SurfacePoint[2]}, anchor.RegionId, true
		}
	case "frame":
		if len(anchor.LocalPoint) == 3 {
			return [3]float64{anchor.LocalPoint[0], anchor.LocalPoint[1], anchor.LocalPoint[2]}, "", true
		}
	}
	return [3]float64{}, "", false
}

// extractRoadSpatialAddresses 从已校验的道路状态提取逻辑道路空间地址投影。
func extractRoadSpatialAddresses(rawState json.RawMessage) ([]address_service.SyncEntry, error) {
	var state roadState
	if err := json.Unmarshal(rawState, &state); err != nil {
		return nil, err
	}
	if len(state.Corridors) == 0 {
		return nil, nil
	}
	nodeById := make(map[string]roadNode, len(state.Nodes))
	for _, node := range state.Nodes {
		nodeById[node.Id] = node
	}
	type corridorStats struct {
		sumX, sumY, sumZ float64
		minX, minY, minZ float64
		maxX, maxY, maxZ float64
		count            int
		firstPlatformId  string
	}
	statsByCorridor := make(map[string]*corridorStats, len(state.Corridors))
	addPoint := func(cid string, p [3]float64, platId string) {
		st, ok := statsByCorridor[cid]
		if !ok {
			st = &corridorStats{
				minX: math.Inf(1), minY: math.Inf(1), minZ: math.Inf(1),
				maxX: math.Inf(-1), maxY: math.Inf(-1), maxZ: math.Inf(-1),
			}
			statsByCorridor[cid] = st
		}
		st.sumX += p[0]
		st.sumY += p[1]
		st.sumZ += p[2]
		if p[0] < st.minX {
			st.minX = p[0]
		}
		if p[1] < st.minY {
			st.minY = p[1]
		}
		if p[2] < st.minZ {
			st.minZ = p[2]
		}
		if p[0] > st.maxX {
			st.maxX = p[0]
		}
		if p[1] > st.maxY {
			st.maxY = p[1]
		}
		if p[2] > st.maxZ {
			st.maxZ = p[2]
		}
		st.count++
		if st.firstPlatformId == "" && platId != "" {
			st.firstPlatformId = platId
		}
	}
	for _, edge := range state.Edges {
		cid := edge.CorridorId
		if cid == "" {
			cid = edge.Id
		}
		if fromNode, ok := nodeById[edge.FromNodeId]; ok {
			if p, plat, valid := nodeAnchorPoint(fromNode.Anchor); valid {
				addPoint(cid, p, plat)
			}
		}
		if toNode, ok := nodeById[edge.ToNodeId]; ok {
			if p, plat, valid := nodeAnchorPoint(toNode.Anchor); valid {
				addPoint(cid, p, plat)
			}
		}
	}
	entries := make([]address_service.SyncEntry, 0, len(state.Corridors))
	for _, c := range state.Corridors {
		if strings.TrimSpace(c.Code) == "" {
			continue
		}
		continentUid := c.PlatformId
		if continentUid == "" && len(c.PlatformIds) > 0 {
			continentUid = c.PlatformIds[0]
		}
		var ax, ay, az float64
		boundsJson := ""
		if st, ok := statsByCorridor[c.Id]; ok && st.count > 0 {
			ax = st.sumX / float64(st.count)
			ay = st.sumY / float64(st.count)
			az = st.sumZ / float64(st.count)
			if continentUid == "" {
				continentUid = st.firstPlatformId
			}
			bPayload := struct {
				Min [3]float64 `json:"min"`
				Max [3]float64 `json:"max"`
			}{
				Min: [3]float64{math.Round(st.minX*1000) / 1000, math.Round(st.minY*1000) / 1000, math.Round(st.minZ*1000) / 1000},
				Max: [3]float64{math.Round(st.maxX*1000) / 1000, math.Round(st.maxY*1000) / 1000, math.Round(st.maxZ*1000) / 1000},
			}
			if raw, err := json.Marshal(bPayload); err == nil {
				boundsJson = string(raw)
			}
		}
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = c.Code
		}
		entries = append(entries, address_service.SyncEntry{
			EntityKind:   address_domain.EntityKindRoad,
			EntityUid:    c.Id,
			ContinentUid: continentUid,
			Code:         c.Code,
			Name:         name,
			AnchorX:      ax,
			AnchorY:      ay,
			AnchorZ:      az,
			BoundsJson:   boundsJson,
		})
	}
	return entries, nil
}
