package auth_service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"senspace/domain"
	"senspace/domain/d_util"
	"senspace/domain/ds"
	planet_domain "senspace/domain/planet/planet"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/domain/sys"
	"senspace/domain/task"
	"senspace/pkg/app/security"
	"senspace/pkg/bizerr"
	"senspace/pkg/setting"
	"senspace/pkg/util"
	"senspace/service/ds_service"
	planet_service "senspace/service/planet/planet"
	"senspace/service/planet/terrain"
	"senspace/service/task_service"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 独立 ldev 测试库，避免测试占用业务库的自增号段。首次建库验证起号，重跑验证连续发号与幂等。
func TestPlanetContinentRegistration(t *testing.T) {
	if os.Getenv("SENSPACE_TEST_PLANET_IDS") != "1" {
		t.Skip("设置 SENSPACE_TEST_PLANET_IDS=1 运行 ldev MySQL 集成测试")
	}
	t.Chdir("../..")
	t.Setenv("SENSPACE_ENV", "ldev")
	prev, prevDB, prevWorker := setting.Config, domain.Db, util.IdWorker
	t.Cleanup(func() { setting.Config, domain.Db, util.IdWorker = prev, prevDB, prevWorker })
	setting.Config = &setting.Configuration{}
	setting.Setup()
	setting.Config.App.RuntimeRootPath = t.TempDir()
	setting.Config.Database.Name = "senspace_ldev_planet_id_test"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(d_util.EnsureDatabaseExists(setting.Config.Database.Name))
	must(domain.Setup())
	domain.Db.Logger = logger.Default.LogMode(logger.Silent)
	d_util.InitTable(domain.Db)
	// 验证 sys_user.addr 唯一索引已生效且 EnsurePlanetIDRanges 幂等。
	must(d_util.EnsureUserAddrUniqueIndex(domain.Db))
	must(d_util.EnsurePlanetIDRanges(domain.Db))
	var uniqueIdxCount int64
	must(domain.Db.Raw(`SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'sys_user' AND COLUMN_NAME = 'addr' AND NON_UNIQUE = 0`).Scan(&uniqueIdxCount).Error)
	if uniqueIdxCount == 0 {
		t.Fatal("sys_user.addr 缺少唯一索引")
	}
	// 可选的发布演练只在独立库和临时运行根目录中执行。
	if root := os.Getenv("SENSPACE_TEST_OFFICIAL_ROOT"); root != "" {
		temporary := setting.Config.App.RuntimeRootPath
		setting.Config.App.RuntimeRootPath = root
		pack, err := d_util.ReadOfficialContinent()
		must(err)
		must(domain.Db.Model(&terrain_domain.Continent{}).Where("id=1").Updates(map[string]any{"revision": pack.Revision - 1, "manifest_hash": "previous", "name": "测试官方大陆"}).Error)
		must(d_util.SeedOfficialContinents(domain.Db))
		must(d_util.SeedOfficialContinents(domain.Db))
		var registered terrain_domain.Continent
		must(domain.Db.Take(&registered, 1).Error)
		if registered.Revision != pack.Revision || registered.ManifestHash != pack.ManifestHash || registered.StorageBytes != pack.StorageBytes || registered.Name != "测试官方大陆" || registered.WorldTemplateMetaJson != pack.WorldTemplateMetaJson {
			t.Fatal("官方大陆版本或资源元数据未同步")
		}
		setting.Config.App.RuntimeRootPath = temporary
	}
	util.Setup()
	raw, err := os.ReadFile("asset/database/planet_continent_id_test.sql")
	must(err)
	for _, stmt := range strings.Split(string(raw), ";") {
		if strings.TrimSpace(stmt) != "" {
			must(domain.Db.Exec(stmt).Error)
		}
	}
	const wallet = "0x0000000000000000000000000000000000900002"
	a, err := ensureLoginUser(wallet)
	must(err)
	again, err := ensureLoginUser(wallet)
	must(err)
	if a.PlanetId != 1002 || again.PlanetId != a.PlanetId || a.Id != again.Id {
		t.Fatalf("重复注册星球不一致: %d %d", a.PlanetId, again.PlanetId)
	}
	meta, err := planet_service.GetMeta(uint64(a.PlanetId))
	must(err)
	if meta.Host.Addr != wallet || meta.Id != 1002 {
		t.Fatalf("星球主人错误 %+v", meta)
	}
	author := a.ToJwtUser()
	other := security.JwtUser{Id: 900001, PlanetId: 1001}
	t.Run("插件拒绝未登记星球且允许跨星球转移", func(t *testing.T) {
		scope := ds.PluginAssetScope{Kind: ds.PluginAssetScopeFact, OwnerKey: "water-test", FactAssetId: 900002, PluginId: "FishTank"}
		const current = "terrain-water:1002:platform-one:lake-a"
		const otherWater = "terrain-water:1001:platform-one:lake-a"
		for i, check := range []struct{ input, want string }{
			{current, current},
			{otherWater, otherWater},
			{"terrain-water:1002:platform-one:lake-b", "terrain-water:1002:platform-one:lake-b"},
		} {
			input := ds_service.StateSaveInput{State: map[string]any{
				"s": "face-PlanetTerrain:1002", "face": map[string]any{"wl": check.input},
				"p": []int{i, 2, 3}, "d": map[string]any{"wl": check.input},
			}}
			if _, err := ds_service.SaveStateInScope(author, scope, input); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(ds.PluginAssetStatePath(scope))
			if err != nil {
				t.Fatal(err)
			}
			var snapshot struct {
				State struct {
					Face, D struct{ Wl string }
					P       [3]int
				}
			}
			if err := json.Unmarshal(raw, &snapshot); err != nil {
				t.Fatal(err)
			}
			for _, invalid := range []map[string]any{
				{"s": "face-PlanetRoad:987654"},
				{"s": "face-PlanetRoad:1000"},
				{"face": map[string]any{"wl": "terrain-water:987654:platform-one:lake-a"}},
			} {
				_, perr := ds_service.SaveStateInScope(author, scope, ds_service.StateSaveInput{State: invalid})
				if !bizerr.IsKind(perr, bizerr.KindParameter) {
					t.Fatalf("期望 400 参数错误，实际得到: %v", perr)
				}
				after, err := os.ReadFile(ds.PluginAssetStatePath(scope))
				if err != nil || string(raw) != string(after) {
					t.Fatalf("拒绝写入后快照变化: %v", err)
				}
			}
			if snapshot.State.Face.Wl != check.want || snapshot.State.D.Wl != check.input || snapshot.State.P != [3]int{i, 2, 3} {
				t.Fatalf("插件水面或自有数据不符: %+v", snapshot.State)
			}
		}
	})
	// 验证过期 JWT（PlanetId=0）仍按数据库真实归属创建与查询大陆。
	staleAuthor := security.JwtUser{Id: author.Id, PlanetId: 0}
	var count int64
	must(domain.Db.Model(&terrain_domain.Continent{}).Where("id >= 1001").Count(&count).Error)
	first, err := terrain.CreateContinent(terrain.CreateContinentRequest{Name: "测试甲"}, &staleAuthor)
	must(err)
	second, err := terrain.CreateContinent(terrain.CreateContinentRequest{Name: "测试乙", Origin: "ai"}, &author)
	must(err)
	if count == 0 && first.Id != 1001 || second.Id != first.Id+1 {
		t.Fatalf("大陆发号异常: %d %d", first.Id, second.Id)
	}
	// 验证按星球列出大陆：本人可见草稿，访客不可见草稿；保留号 1000 返回 400，未登记星球返回 404。
	mineOnPlanet, err := terrain.ListPlanetContinents(uint64(author.PlanetId), author.Id)
	must(err)
	if len(mineOnPlanet) < 2 {
		t.Fatalf("星球主人应可见本人草稿大陆: %+v", mineOnPlanet)
	}
	guestOnPlanet, err := terrain.ListPlanetContinents(uint64(author.PlanetId), 0)
	must(err)
	for _, c := range guestOnPlanet {
		if c.Id == first.Id || c.Id == second.Id {
			t.Fatalf("访客不应看到草稿大陆: %+v", c)
		}
	}
	if _, err := terrain.ListPlanetContinents(1000, 0); !bizerr.IsKind(err, bizerr.KindParameter) {
		t.Fatalf("期望 1000 返回 400，得到 %v", err)
	}
	if _, err := terrain.ListPlanetContinents(987654, 0); !bizerr.IsKind(err, bizerr.KindNotFound) {
		t.Fatalf("期望未登记星球返回 404，得到 %v", err)
	}
	cid := strconv.FormatUint(first.Id, 10)
	req := terrain.SaveAssetRequest{Id: "probe", Scope: "continent", Kind: "data", OwnerContinentId: cid, Name: "数据", RawBytes: []byte("{}")}
	forbidden := func(err error) {
		t.Helper()
		if !bizerr.IsKind(err, bizerr.KindForbidden) {
			t.Fatalf("需要 403，得到 %v", err)
		}
	}
	must(planet_service.AssertOwner(domain.Db, author.PlanetId, author.Id))
	forbidden(planet_service.AssertOwner(domain.Db, author.PlanetId, other.Id))
	_, err = terrain.SaveAsset(req, &other)
	forbidden(err)
	_, _, err = terrain.GetContinentManifest(cid, other.Id)
	forbidden(err)
	asset, err := terrain.SaveAsset(req, &author)
	must(err)
	rows, err := terrain.ListMyContinents(&author)
	must(err)
	if len(rows) != 2 || rows[0].StorageBytes != 2 || rows[0].Revision != 2 {
		t.Fatalf("清单未同步: %+v", rows)
	}
	// 写盘失败必须保留原数据。用同名目录模拟目标路径异常，避免依赖本机用户权限。
	var stored terrain_domain.Asset
	must(domain.Db.Where("id = ?", asset.Id).Take(&stored).Error)
	path := filepath.Join(setting.Config.App.RuntimeRootPath, "terrain-continents", stored.FilePath)
	failed := req
	failed.RawBytes = []byte("[]")
	blocked := filepath.Join(filepath.Dir(path), "probe-r2-4f53cda18c2baa0c.json")
	must(os.Mkdir(blocked, 0755))
	if _, err = terrain.SaveAsset(failed, &author); err == nil {
		t.Fatal("写盘失败仍报告成功")
	}
	must(os.Remove(blocked))
	old := time.Now().Add(-time.Hour)
	must(os.Chtimes(path, old, old))
	must(domain.Db.Model(first).Update("storage_bytes", 1<<30).Error)
	update := req
	update.RawBytes = []byte(`{"larger":true}`)
	_, err = terrain.SaveAsset(update, &author)
	if !bizerr.IsKind(err, bizerr.KindConflict) {
		t.Fatalf("未拒绝配额超限: %v", err)
	}
	must(domain.Db.Model(first).Update("storage_bytes", 2).Error)
	data, err := os.ReadFile(path)
	must(err)
	entries, err := os.ReadDir(filepath.Dir(path))
	must(err)
	if string(data) != "{}" || len(entries) != 1 {
		t.Fatalf("回滚后资产错误: %s %v", data, entries)
	}
	// 仅阻止优化任务入队。原件已经提交，上传响应和登记表都应能看到优化失败。
	var tex bytes.Buffer
	must(png.Encode(&tex, image.NewRGBA(image.Rect(0, 0, 64, 64))))
	texture := terrain.SaveAssetRequest{Id: "test-tex", Kind: "texture", Scope: "continent", OwnerContinentId: cid, Name: "测试材质", RawBytes: tex.Bytes()}
	const failQueue = "test:fail_terrain_queue"
	must(domain.Db.Callback().Create().Before("gorm:create").Register(failQueue, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*task.AsyncTask); ok {
			tx.AddError(errors.New("模拟入队失败"))
		}
	}))
	uploaded, queueErr := terrain.SaveAsset(texture, &author)
	must(domain.Db.Callback().Create().Remove(failQueue))
	must(queueErr)
	var texRow terrain_domain.Asset
	must(domain.Db.Where("id = ?", uploaded.Id).Take(&texRow).Error)
	if uploaded.OptimizeStatus != terrain.AssetOptimizeStatusFailed || texRow.OptimizeStatus != uploaded.OptimizeStatus || uploaded.OptimizeError == "" {
		t.Fatalf("入队失败后状态错误 %+v", uploaded)
	}
	original, err := os.ReadFile(filepath.Join(setting.Config.App.RuntimeRootPath, "terrain-continents", texRow.FilePath))
	must(err)
	if !bytes.Equal(original, tex.Bytes()) {
		t.Fatal("入队失败破坏了原件")
	}
	// 模拟任务重放，不能把已完成的资源重新置为处理中或覆盖原有结果。
	uploaded, err = terrain.SaveAsset(texture, &author)
	must(err)
	must(domain.Db.Model(&texRow).Update("optimize_status", terrain.AssetOptimizeStatusReady).Error)
	must(task_service.RunPendingTasks(1))
	var replay task.AsyncTask
	must(domain.Db.Where("task_type = ? AND task_key LIKE ?", task.TypeTerrainAssetOptimize, uploaded.Id+":%").First(&replay).Error)
	must(domain.Db.First(&texRow).Error)
	if replay.Status != task.StatusReady || texRow.OptimizeStatus != terrain.AssetOptimizeStatusReady {
		t.Fatalf("重放任务改变了优化结果 %s %s", replay.Status, texRow.OptimizeStatus)
	}
	must(terrain.DeleteAsset(uploaded.Id, &author))
	sibling := req
	sibling.Id = "probe-red"
	neighbor, err := terrain.SaveAsset(sibling, &author)
	must(err)
	var adjacent terrain_domain.Asset
	must(domain.Db.Where("id = ?", neighbor.Id).Take(&adjacent).Error)
	neighborPath := filepath.Join(filepath.Dir(path), filepath.Base(adjacent.FilePath))
	must(os.Chtimes(neighborPath, old, old))
	_, err = terrain.SaveAsset(update, &author)
	must(err)
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("过期版本未清理")
	}
	_, err = os.Stat(neighborPath)
	must(err)
	collected, err := terrain.CollectOrphanContinentAssetIfUnreferenced(neighbor.Id)
	must(err)
	if !collected {
		t.Fatal("孤立资产未回收")
	}
	// 草稿/私有大陆在公开发布前，连作者本人也不得保存到公开星球，防止访客全部 403。
	published := terrain.SaveRequest{SchemaVersion: 11, State: json.RawMessage(`{
        "platforms":[{"id":"ground","kind":"platform","theme":{"id":"` + cid + `"},"materialId":"grass",
        "heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]},
        "transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[64,1,64]}}],
        "objects":[],"assemblies":[],"vegetationPatches":[]}`)}
	// 仅清理独立测试库的本轮模拟文档，保留发号状态。
	must(domain.Db.Where("planet_id IN ?", []int{other.PlanetId, author.PlanetId}).Delete(&terrain_domain.Document{}).Error)
	if _, err := terrain.SavePublished(author.PlanetId, published, &author); !bizerr.IsKind(err, bizerr.KindConflict) {
		t.Fatalf("私有草稿大陆不应被保存到公开星球，得到: %v", err)
	}
	// ListAssets 按 ownerContinentId 查询私有大陆：本人可见，他人返回空且 total=0。
	ownerList, err := terrain.ListAssets(terrain.AssetListQuery{OwnerContinentId: cid, CallerUserID: author.Id})
	must(err)
	if ownerList.Total != 1 || len(ownerList.Assets) != 1 {
		t.Fatalf("作者按大陆查询资产数异常: %+v", ownerList)
	}
	guestList, err := terrain.ListAssets(terrain.AssetListQuery{OwnerContinentId: cid, CallerUserID: 0})
	must(err)
	if guestList.Total != 0 || len(guestList.Assets) != 0 {
		t.Fatalf("访客不应看到私有大陆资产: %+v", guestList)
	}

	status, visibility := "published", "public"
	_, err = terrain.UpdateContinentMeta(first.Id, terrain.UpdateContinentRequest{Status: &status, Visibility: &visibility}, &author)
	must(err)
	_, _, err = terrain.GetContinentManifest(cid, other.Id)
	must(err)
	previous, err := terrain.SavePublished(other.PlanetId, published, &other)
	must(err)
	refs, err := terrain.GetContinentReferences(first.Id, &author)
	must(err)
	if len(refs.PlanetIds) != 1 || refs.PlanetIds[0] != "1001" || refs.Action != "archived" {
		t.Fatalf("引用详情错误 %+v", refs)
	}
	_, err = terrain.GetContinentReferences(first.Id, &other)
	forbidden(err)
	private, draft := "private", "draft"
	for _, change := range []terrain.UpdateContinentRequest{{Visibility: &private}, {Status: &draft}} {
		if _, err := terrain.UpdateContinentMeta(first.Id, change, &author); !bizerr.IsKind(err, bizerr.KindConflict) {
			t.Fatalf("错误允许断开访问: %v", err)
		}
	}
	status, err = terrain.ArchiveOrDeleteContinent(first.Id, &author)
	must(err)
	if status != "archived" {
		t.Fatal("有引用的大陆被删除")
	}
	// 已归档大陆禁止继续上传/修改或晋升资产。
	_, err = terrain.SaveAsset(update, &author)
	forbidden(err)
	_, err = terrain.PromoteAssetToShared(asset.Id, &author)
	forbidden(err)
	_, _, err = terrain.GetContinentManifest(cid, other.Id)
	must(err)
	forbidden(terrain.ValidateReferencedAssetsWritableByUser([]string{asset.Id}, author.Id, false))
	_, err = terrain.SavePublished(author.PlanetId, published, &author)
	forbidden(err)
	published.ExpectedRevision = previous.Revision
	_, err = terrain.SavePublished(other.PlanetId, published, &other)
	must(err)
	must(domain.Db.Where("planet_id = ?", other.PlanetId).Delete(&terrain_domain.Document{}).Error)
	if _, err = terrain.ConfirmContinentRemoval(first.Id, &author, "archived"); !bizerr.IsKind(err, bizerr.KindConflict) {
		t.Fatal("确认归档时意外执行了物理删除")
	}

	status = "published"
	_, err = terrain.UpdateContinentMeta(first.Id, terrain.UpdateContinentRequest{Status: &status}, &author)
	must(err)
	_, err = terrain.PromoteAssetToShared(asset.Id, &author)
	must(err)
	// 晋升公用后仍保留在原大陆清单中，且再次更新未传 visibility 时维持 public，显式改 private 被拒绝。
	promotedManifest, _, err := terrain.GetContinentManifest(cid, other.Id)
	must(err)
	if _, ok := promotedManifest.Data["probe"]; !ok {
		t.Fatal("晋升公用后的资产从原大陆清单中丢失")
	}
	reUpdated, err := terrain.SaveAsset(update, &author)
	must(err)
	if reUpdated.Scope != terrain.AssetScopeShared || reUpdated.Visibility != terrain.AssetVisibilityPublic {
		t.Fatalf("已晋升资产再次更新后可见性或作用域退化: %+v", reUpdated)
	}
	privateAttempt := update
	privateAttempt.Visibility = terrain.AssetVisibilityPrivate
	if _, err := terrain.SaveAsset(privateAttempt, &author); !bizerr.IsKind(err, bizerr.KindConflict) {
		t.Fatalf("已晋升公用资产不应允许改回私有，得到: %v", err)
	}
	access, err := terrain.ResolveAssetFileAccess(asset.Id, "")
	must(err)
	if access.InternalPrefix != "/_internal/terrain-continents/" || !strings.HasPrefix(access.RelURLPath, cid+"/") {
		t.Fatal("晋升后物理路径错误")
	}
	status, err = terrain.ArchiveOrDeleteContinent(first.Id, &author)
	must(err)
	if status != "archived" {
		t.Fatal("已晋升公用资产不能被回收")
	}
	must(terrain.DeleteAsset(asset.Id, &author))
	for _, row := range []*terrain_domain.Continent{first, second} {
		status, err = terrain.ArchiveOrDeleteContinent(row.Id, &author)
		must(err)
		if status != "deleted" {
			t.Fatal("未清理无引用大陆")
		}
	}
	// 验证已删除大陆目录异步清理可安全回收残留目录，但不会影响官方 1 号大陆。
	leftoverDir := filepath.Join(setting.Config.App.RuntimeRootPath, "terrain-continents", cid)
	must(os.MkdirAll(leftoverDir, 0o755))
	must(terrain.CollectDeletedContinentDir(first.Id))
	if _, err := os.Stat(leftoverDir); !os.IsNotExist(err) {
		t.Fatal("已删除大陆的残留目录未被回收")
	}

	// 并发首次登录压测：同一全新钱包同时发起 6 路登录，必须只产生 1 条用户记录与 1 颗星球。
	t.Run("并发首次登录严格保持一用户一星球", func(t *testing.T) {
		raceWallet := fmt.Sprintf("0x%040x", time.Now().UnixNano())
		const workers = 6
		var wg sync.WaitGroup
		results := make([]*sys.User, workers)
		errs := make([]error, workers)
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				results[idx], errs[idx] = ensureLoginUser(raceWallet)
			}(i)
		}
		close(start)
		wg.Wait()
		var baseUserID uint64
		var basePlanetID int
		for i := 0; i < workers; i++ {
			if errs[i] != nil {
				t.Fatalf("worker %d 登录失败: %v", i, errs[i])
			}
			if i == 0 {
				baseUserID = results[i].Id
				basePlanetID = results[i].PlanetId
			} else if results[i].Id != baseUserID || results[i].PlanetId != basePlanetID {
				t.Fatalf("并发登录产生不一致身份: got (%d,%d) want (%d,%d)", results[i].Id, results[i].PlanetId, baseUserID, basePlanetID)
			}
		}
		var userCnt, planetCnt int64
		must(domain.Db.Model(&sys.User{}).Where("addr = ?", raceWallet).Count(&userCnt).Error)
		must(domain.Db.Model(&planet_domain.Planet{}).Where("owner_user_id = ?", baseUserID).Count(&planetCnt).Error)
		if userCnt != 1 || planetCnt != 1 {
			t.Fatalf("并发注册破坏唯一性: users=%d planets=%d", userCnt, planetCnt)
		}
		// 清理临时压测钱包数据（不回退自增号段）。
		must(domain.Db.Where("id = ?", basePlanetID).Delete(&planet_domain.Planet{}).Error)
		must(domain.Db.Where("id = ?", baseUserID).Delete(&sys.User{}).Error)
	})

	// 并发建大陆与传资产锁序压测：确认无 InnoDB 1213 死锁。
	t.Run("并发建大陆与写资产无死锁", func(t *testing.T) {
		base, err := terrain.CreateContinent(terrain.CreateContinentRequest{Name: "并发锁序大陆"}, &author)
		must(err)
		baseCID := strconv.FormatUint(base.Id, 10)
		var wg sync.WaitGroup
		errCh := make(chan error, 8)
		createdIDs := make(chan uint64, 4)
		for i := 0; i < 4; i++ {
			wg.Add(2)
			go func(idx int) {
				defer wg.Done()
				c, cerr := terrain.CreateContinent(terrain.CreateContinentRequest{Name: fmt.Sprintf("并发-%d", idx)}, &author)
				if cerr != nil {
					errCh <- cerr
					return
				}
				createdIDs <- c.Id
			}(i)
			go func(idx int) {
				defer wg.Done()
				_, aerr := terrain.SaveAsset(terrain.SaveAssetRequest{
					Id:               fmt.Sprintf("conc-%d", idx),
					Scope:            terrain.AssetScopeContinent,
					OwnerContinentId: baseCID,
					Kind:             terrain.AssetKindData,
					Name:             "并发数据",
					RawBytes:         []byte(`{"ok":true}`),
				}, &author)
				if aerr != nil {
					errCh <- aerr
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		close(createdIDs)
		for cerr := range errCh {
			t.Fatalf("并发操作失败（疑似锁序死锁）: %v", cerr)
		}
		must(func() error { _, e := terrain.ArchiveOrDeleteContinent(base.Id, &author); return e }())
		for id := range createdIDs {
			_, derr := terrain.ArchiveOrDeleteContinent(id, &author)
			must(derr)
		}
	})

	req.OwnerContinentId = "1"
	_, err = terrain.SaveAsset(req, &author)
	forbidden(err)
	_, err = terrain.ArchiveOrDeleteContinent(1, &author)
	forbidden(err)
	t.Logf("planet=%d continents=%d,%d", a.PlanetId, first.Id, second.Id)
}

// 验证从零创建全新数据库时，sys_user.addr 唯一索引及星球/大陆 1001 起步自增号段全部自动生效。
func TestFreshDatabaseInit_UserAddrUniqueAndRanges(t *testing.T) {
	if os.Getenv("SENSPACE_TEST_PLANET_IDS") != "1" {
		t.Skip("设置 SENSPACE_TEST_PLANET_IDS=1 运行全新环境冷初始化测试")
	}
	t.Chdir("../..")
	t.Setenv("SENSPACE_ENV", "ldev")
	prev, prevDB, prevWorker := setting.Config, domain.Db, util.IdWorker
	t.Cleanup(func() { setting.Config, domain.Db, util.IdWorker = prev, prevDB, prevWorker })
	setting.Config = &setting.Configuration{}
	setting.Setup()
	setting.Config.App.RuntimeRootPath = t.TempDir()
	const freshDB = "senspace_ldev_fresh_init_test"
	setting.Config.Database.Name = freshDB

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(d_util.EnsureDatabaseExists(freshDB))
	must(domain.Setup())
	domain.Db.Logger = logger.Default.LogMode(logger.Silent)
	must(domain.Db.Exec("DROP DATABASE IF EXISTS `" + freshDB + "`").Error)
	must(d_util.EnsureDatabaseExists(freshDB))
	must(domain.Setup())
	domain.Db.Logger = logger.Default.LogMode(logger.Silent)
	t.Cleanup(func() {
		if domain.Db != nil {
			_ = domain.Db.Exec("DROP DATABASE IF EXISTS `" + freshDB + "`").Error
		}
	})

	d_util.InitTable(domain.Db)
	util.Setup()

	// 1. 核对 sys_user.addr 唯一索引存在且阻止重复插入。
	var idxCnt int64
	must(domain.Db.Raw(`
		SELECT COUNT(*) FROM information_schema.STATISTICS
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'sys_user' AND COLUMN_NAME = 'addr' AND NON_UNIQUE = 0
	`).Scan(&idxCnt).Error)
	if idxCnt == 0 {
		t.Fatal("全新数据库建表后缺少 sys_user.addr 唯一索引")
	}

	// 2. 核对全新库首个用户登录获得 1001 号星球，首个用户大陆获得 1001 号大陆，官方 1 号大陆已预置。
	u, err := ensureLoginUser("0x000000000000000000000000000000000000beef")
	must(err)
	if u.PlanetId != 1001 {
		t.Fatalf("全新库首个用户星球应为 1001，实际得到 %d", u.PlanetId)
	}
	// 尝试直接写入同钱包第二行必须被数据库唯一索引拦截。
	dup := sys.User{Id: u.Id + 1, Addr: "0x000000000000000000000000000000000000BEEF"}
	if err := domain.Db.Create(&dup).Error; err == nil {
		t.Fatal("sys_user.addr 唯一索引未拦截重复地址插入")
	}
	jwtUser := u.ToJwtUser()
	c, err := terrain.CreateContinent(terrain.CreateContinentRequest{Name: "全新库首个大陆"}, &jwtUser)
	must(err)
	if c.Id != 1001 {
		t.Fatalf("全新库首个用户大陆应为 1001，实际得到 %d", c.Id)
	}
	// 3. 核对零官方大陆包时，全新库启动不强行写死官方 1 号大陆（主服务完全不依赖任何具体大陆包）。
	var officialCnt int64
	must(domain.Db.Model(&terrain_domain.Continent{}).Where("origin = 'official'").Count(&officialCnt).Error)
	if officialCnt != 0 {
		t.Fatalf("未安装官方大陆包的新库不应预置写死的官方大陆，实际 count=%d", officialCnt)
	}
}
