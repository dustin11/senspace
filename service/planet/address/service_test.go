package address

import (
	"strings"
	"testing"
	"time"

	address_domain "senspace/domain/planet/address"
)

func TestReconcileDomainAddresses_FullHierarchyAndPeerSync(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	peerRoads := []address_domain.SpatialAddress{
		{
			Id:           1,
			PlanetId:     10001,
			EntityKind:   address_domain.EntityKindRoad,
			EntityUid:    "corridor-1",
			ContinentUid: "plat-1",
			Code:         "R001",
			FullAddress:  "P10001/R001",
			ShortCode:    "R001",
			Name:         "枫叶大道",
			SourceDomain: address_domain.SourceDomainRoad,
			Status:       address_domain.StatusActive,
		},
	}
	incoming := []SyncEntry{
		{
			EntityKind:   address_domain.EntityKindContinent,
			EntityUid:    "plat-1",
			ContinentUid: "plat-1",
			Code:         "C01",
			Name:         "童话大陆",
		},
		{
			EntityKind:   address_domain.EntityKindBuilding,
			EntityUid:    "asm-1",
			ContinentUid: "plat-1",
			RoadUid:      "corridor-1",
			Code:         "B001",
			Name:         "花窗小屋",
		},
		{
			EntityKind:   address_domain.EntityKindRoom,
			EntityUid:    "room-uid-1",
			ParentUid:    "asm-1",
			ContinentUid: "plat-1",
			RoadUid:      "corridor-1",
			Code:         "101",
			Name:         "客厅",
			Floor:        1,
		},
	}

	plan, err := ReconcileDomainAddresses(10001, address_domain.SourceDomainTerrain, peerRoads, incoming, 42, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(plan.ToInsert) != 3 {
		t.Fatalf("expected 3 inserts, got %d", len(plan.ToInsert))
	}
	byKind := map[address_domain.SpatialAddressEntityKind]address_domain.SpatialAddress{}
	for _, row := range plan.ToInsert {
		byKind[row.EntityKind] = row
	}
	if got := byKind[address_domain.EntityKindContinent].FullAddress; got != "P10001/C01" {
		t.Fatalf("unexpected continent address: %s", got)
	}
	if got := byKind[address_domain.EntityKindBuilding].FullAddress; got != "P10001/C01/R001/B001" {
		t.Fatalf("unexpected building address: %s", got)
	}
	if got := byKind[address_domain.EntityKindRoom].FullAddress; got != "P10001/C01/R001/B001/101" {
		t.Fatalf("unexpected room address: %s", got)
	}
	if got := byKind[address_domain.EntityKindRoom].ShortCode; got != "B001-101" {
		t.Fatalf("unexpected room shortCode: %s", got)
	}
	// 跨域联动刷新：原道路缺少大陆号，现同步大陆后应把道路完整地址补为 P10001/C01/R001。
	if len(plan.ToUpdate) != 1 || plan.ToUpdate[0].FullAddress != "P10001/C01/R001" {
		t.Fatalf("expected road peer fullAddress update, got %+v", plan.ToUpdate)
	}
}

func TestReconcileDomainAddresses_NftLockAndDuplicateProtection(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	existing := []address_domain.SpatialAddress{
		{
			Id:           10,
			PlanetId:     10001,
			EntityKind:   address_domain.EntityKindBuilding,
			EntityUid:    "asm-minted",
			ContinentUid: "plat-1",
			Code:         "B001",
			FullAddress:  "P10001/C01/B001",
			ShortCode:    "B001",
			Name:         "已铸造小屋",
			SourceDomain: address_domain.SourceDomainTerrain,
			Status:       address_domain.StatusActive,
			NftLocked:    true,
			NftTokenRef:  "nft:10001:1",
		},
	}

	// 删除已铸造 NFT 建筑必须被拦截。
	if _, err := ReconcileDomainAddresses(10001, address_domain.SourceDomainTerrain, existing, nil, 1, now); err == nil {
		t.Fatal("expected deleting nft-locked building to fail")
	}

	// 篡改已铸造 NFT 编号必须被拦截。
	if _, err := ReconcileDomainAddresses(10001, address_domain.SourceDomainTerrain, existing, []SyncEntry{
		{EntityKind: address_domain.EntityKindBuilding, EntityUid: "asm-minted", ContinentUid: "plat-1", Code: "B009", Name: "改号"},
	}, 1, now); err == nil {
		t.Fatal("expected changing code of nft-locked building to fail")
	}

	// 保留编号仅改名称与坐标允许通过。
	plan, err := ReconcileDomainAddresses(10001, address_domain.SourceDomainTerrain, existing, []SyncEntry{
		{EntityKind: address_domain.EntityKindBuilding, EntityUid: "asm-minted", ContinentUid: "plat-1", Code: "B001", Name: "翻新小屋", AnchorX: 12},
	}, 1, now)
	if err != nil {
		t.Fatalf("expected renaming nft-locked building to succeed, got %v", err)
	}
	if len(plan.ToUpdate) != 1 || plan.ToUpdate[0].Name != "翻新小屋" || !plan.ToUpdate[0].NftLocked {
		t.Fatalf("unexpected update plan: %+v", plan.ToUpdate)
	}

	// 同级重复编号必须拒绝。
	if _, err := ReconcileDomainAddresses(10001, address_domain.SourceDomainTerrain, nil, []SyncEntry{
		{EntityKind: address_domain.EntityKindBuilding, EntityUid: "a1", Code: "B001"},
		{EntityKind: address_domain.EntityKindBuilding, EntityUid: "a2", Code: "b001"},
	}, 1, now); err == nil {
		t.Fatal("expected duplicate building code to fail")
	}
}

func TestReconcileDomainAddresses_TwoPhaseUniqueCodeSwapAndShift(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	existing := []address_domain.SpatialAddress{
		{
			Id:           42,
			PlanetId:     10001,
			EntityKind:   address_domain.EntityKindBuilding,
			EntityUid:    "twivp36n-g10",
			ContinentUid: "plat-1",
			Code:         "B031",
			FullAddress:  "P10001/C01/B031",
			ShortCode:    "B031",
			Name:         "西巷北塔",
			SourceDomain: address_domain.SourceDomainTerrain,
			Status:       address_domain.StatusActive,
		},
		{
			Id:           51,
			PlanetId:     10001,
			EntityKind:   address_domain.EntityKindBuilding,
			EntityUid:    "twivp36n-g19",
			ContinentUid: "plat-1",
			Code:         "B042",
			FullAddress:  "P10001/C01/B042",
			ShortCode:    "B042",
			Name:         "村中风磨",
			SourceDomain: address_domain.SourceDomainTerrain,
			Status:       address_domain.StatusActive,
		},
		{
			Id:           60,
			PlanetId:     10001,
			EntityKind:   address_domain.EntityKindBuilding,
			EntityUid:    "twivp36n-g20",
			ContinentUid: "plat-1",
			Code:         "B043",
			FullAddress:  "P10001/C01/B043",
			ShortCode:    "B043",
			Name:         "东岭木屋",
			SourceDomain: address_domain.SourceDomainTerrain,
			Status:       address_domain.StatusActive,
		},
	}

	// 模拟真实报错场景：g10 占用原 g19 的 B042，g19 顺延占 B043，g20 改号为 B031（3 行循环轮换）。
	incoming := []SyncEntry{
		{EntityKind: address_domain.EntityKindBuilding, EntityUid: "twivp36n-g10", ContinentUid: "plat-1", Code: "B042", Name: "西山口望楼"},
		{EntityKind: address_domain.EntityKindBuilding, EntityUid: "twivp36n-g19", ContinentUid: "plat-1", Code: "B043", Name: "村中风磨"},
		{EntityKind: address_domain.EntityKindBuilding, EntityUid: "twivp36n-g20", ContinentUid: "plat-1", Code: "B031", Name: "东岭木屋"},
	}

	plan, err := ReconcileDomainAddresses(10001, address_domain.SourceDomainTerrain, existing, incoming, 7, now)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}
	if len(plan.ToStageUniqueKey) != 3 {
		t.Fatalf("expected 3 staged rows for code swap/shift, got %+v", plan.ToStageUniqueKey)
	}

	// 严格模拟 MySQL 单条语句实时唯一约束 (planet_id, entity_kind, parent_uid, UPPER(code))。
	rowsById := map[uint64]address_domain.SpatialAddress{}
	for _, r := range existing {
		rowsById[r.Id] = r
	}
	assertNoUniqueViolation := func(step string) {
		t.Helper()
		seen := map[codeKey]uint64{}
		for id, r := range rowsById {
			ck := codeKey{kind: r.EntityKind, parentUid: r.ParentUid, code: strings.ToUpper(r.Code)}
			if otherId, dup := seen[ck]; dup {
				t.Fatalf("MySQL 1062 violation at %s: key=%+v shared by id=%d and id=%d", step, ck, otherId, id)
			}
			seen[ck] = id
		}
	}

	// 1. Delete
	for _, id := range plan.ToDelete {
		delete(rowsById, id)
	}
	// 2. Stage unique keys on temporary >16-char codes
	for _, id := range plan.ToStageUniqueKey {
		row := rowsById[id]
		tmp := temporaryReconcileCode(id)
		if len(tmp) <= 16 || len(tmp) > 64 {
			t.Fatalf("invalid temporary code length %d: %q", len(tmp), tmp)
		}
		row.Code = tmp
		rowsById[id] = row
		assertNoUniqueViolation("stage")
	}
	// 3. Final updates
	for _, updated := range plan.ToUpdate {
		rowsById[updated.Id] = updated
		assertNoUniqueViolation("update")
	}
	// 4. Inserts
	nextId := uint64(1000)
	for _, inserted := range plan.ToInsert {
		inserted.Id = nextId
		nextId++
		rowsById[inserted.Id] = inserted
		assertNoUniqueViolation("insert")
	}

	if rowsById[42].Code != "B042" || rowsById[51].Code != "B043" || rowsById[60].Code != "B031" {
		t.Fatalf("unexpected final codes: 42=%s 51=%s 60=%s", rowsById[42].Code, rowsById[51].Code, rowsById[60].Code)
	}
}
