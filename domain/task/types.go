package task

// 状态。
type Status string

const (
	// 待执行。
	StatusPending Status = "pending"
	// 执行中。
	StatusBuilding Status = "building"
	// 已完成。
	StatusReady Status = "ready"
	// 执行失败，等待重试。
	StatusFailed Status = "failed"
	// 超过最大重试次数，不再自动执行。
	StatusDead Status = "dead"
)

// 任务类型。
type Type string

const (
	// 发布任务。
	TypePublish Type = "publish"
	// 铸造任务。
	TypeMint Type = "mint"
	// 动态地形资产优化任务（gltfpack 三档 LOD 自动减面与 KTX2 压缩）。
	TypeTerrainAssetOptimize Type = "terrain_asset_optimize"
	// 大陆私有资产引用归零延迟回收任务（复用 sys_async_task，零新增常驻协程）。
	TypeTerrainAssetGC Type = "terrain_asset_gc"
)
