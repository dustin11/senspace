package d_util

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"senspace/domain/active"
	"senspace/domain/auth"
	"senspace/domain/dev"
	"senspace/domain/ds"
	"senspace/domain/factory"
	"senspace/domain/planet/address"
	"senspace/domain/planet/planet"
	"senspace/domain/planet/road"
	"senspace/domain/planet/terrain"
	"senspace/domain/sys"
	"senspace/domain/task"
	"senspace/pkg/setting"
	"senspace/pkg/setting/consts"
	"strconv"

	_ "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

var tables = []interface{}{
	&sys.User{},
	&auth.AuthNonce{},
	&auth.RefreshToken{},

	&ds.Book{},
	&ds.Image{},
	&ds.Note{},
	&ds.PluginAsset{},
	&ds.PluginAssetBinding{},
	&ds.PluginInstanceState{},
	&ds.PluginInstanceDraft{},
	&ds.PluginComment{},
	&ds.PluginShare{},

	&active.Like{},

	&dev.Plugin{},
}

func InitTable(db *gorm.DB) {
	allTables := append([]interface{}{}, tables...)
	allTables = append(allTables, factory.Tables()...)
	allTables = append(allTables, planet.Tables()...)
	allTables = append(allTables, address.Tables()...)
	allTables = append(allTables, road.Tables()...)
	allTables = append(allTables, terrain.Tables()...)
	allTables = append(allTables, task.Tables()...)
	for _, table := range allTables {
		if !db.Migrator().HasTable(table) {
			err := db.Migrator().CreateTable(table)
			if err != nil {
				log.Fatal("create table err: ", err.Error())
				break
			}
			log.Printf("create table %v success.", table)
		}
		if _, ok := table.(*ds.PluginInstanceState); ok {
			if err := migratePluginInstanceStateColumns(db); err != nil {
				log.Printf("migrate plugin instance state columns failed: %v", err)
			}
		}
		if _, ok := table.(*ds.PluginShare); ok {
			if err := dropUnusedPluginShareColumns(db); err != nil {
				log.Printf("drop unused plugin share columns failed: %v", err)
			}
		}
		// auto‑migrate – 保证结构体中的新字段自动加入已有表
		if err := db.AutoMigrate(table); err != nil {
			log.Printf("automigrate %T failed: %v", table, err)
		}
		if err := migrateAuditTimeColumns(db, table); err != nil {
			log.Printf("migrate audit time columns %T failed: %v", table, err)
		}
	}
	if err := factory.DropUnusedNFTInventoryPoolColumns(db); err != nil {
		log.Printf("drop unused nft inventory pool columns failed: %v", err)
	}

	// ensure ds_book auto_increment starts at 10000 (MySQL). Safe no-op if DB/dialect differs.
	if err := EnsureTableAutoIncrement(db, "ds_book", 10000); err != nil {
		log.Printf("ensure auto_increment ds_book failed: %v", err)
	}
	if err := EnsureTableAutoIncrement(db, "ds_image", 1000); err != nil {
		log.Printf("ensure auto_increment ds_image failed: %v", err)
	}
	if err := EnsureTableAutoIncrement(db, "ds_note", 1000); err != nil {
		log.Printf("ensure auto_increment ds_note failed: %v", err)
	}

	if err := EnsureUserAddrUniqueIndex(db); err != nil {
		log.Fatal("初始化用户地址唯一索引失败: ", err)
	}
	if err := EnsurePlanetIDRanges(db); err != nil {
		log.Fatal("初始化星球与大陆号段失败: ", err)
	}
	if err := SeedOfficialContinents(db); err != nil {
		log.Fatal("初始化官方大陆失败: ", err)
	}
	if err := EnsurePlanetIDRanges(db); err != nil {
		log.Fatal("复核星球与大陆号段失败: ", err)
	}
	factory.SeedBuiltinReleases(db)
}

// EnsureUserAddrUniqueIndex 确保新旧库 sys_user.addr 均具备唯一索引，防止并发首次登录破坏一用户一星球。
func EnsureUserAddrUniqueIndex(db *gorm.DB) error {
	var uniqueCount int64
	if err := db.Raw(`
		SELECT COUNT(DISTINCT INDEX_NAME)
		FROM information_schema.STATISTICS
		WHERE TABLE_SCHEMA = DATABASE()
		  AND TABLE_NAME = 'sys_user'
		  AND COLUMN_NAME = 'addr'
		  AND NON_UNIQUE = 0
		  AND SEQ_IN_INDEX = 1
	`).Scan(&uniqueCount).Error; err != nil {
		return fmt.Errorf("check sys_user.addr unique index failed: %w", err)
	}
	if uniqueCount > 0 {
		return nil
	}
	var dupAddr string
	var dupCount int64
	err := db.Raw(`
		SELECT LOWER(addr) AS addr, COUNT(*) AS cnt
		FROM sys_user
		GROUP BY LOWER(addr)
		HAVING cnt > 1
		LIMIT 1
	`).Row().Scan(&dupAddr, &dupCount)
	if err == nil && dupCount > 1 {
		return fmt.Errorf("sys_user 存在重复钱包地址 %s（%d 条），请先清理后再创建唯一索引", dupAddr, dupCount)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check duplicate sys_user.addr failed: %w", err)
	}
	if err := db.Migrator().CreateIndex(&sys.User{}, "uk_sys_user_addr"); err != nil {
		return fmt.Errorf("create sys_user.addr unique index failed: %w", err)
	}
	return nil
}

// 建表与一次性迁移共用号段下限，不重置已使用的编号。
func EnsurePlanetIDRanges(db *gorm.DB) error {
	for _, table := range []string{(planet.Planet{}).TableName(), (terrain.Continent{}).TableName()} {
		if err := EnsureTableAutoIncrement(db, table, planet.UserIDStart); err != nil {
			return err
		}
	}
	return nil
}

// 首次登记并同步更高的官方发布修订，保留管理员维护的名称、状态与权限。
func SeedOfficialContinents(db *gorm.DB) error {
	rows, err := ReadOfficialContinents(ds.TerrainContinentsRoot())
	env := setting.CurrentEnv()
	if env == "" {
		env = consts.Getenv()
	}
	if err != nil && (!os.IsNotExist(err) || !consts.IsDevLikeEnv(env)) {
		return err
	}
	if len(rows) == 0 {
		if !consts.IsDevLikeEnv(env) {
			return fmt.Errorf("未安装官方大陆包")
		}
		// 本地开发环境下尚未导出任何官方大陆包时，允许主服务空大陆零依赖启动。
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			if err := seedOfficialContinent(tx, row); err != nil {
				return err
			}
		}
		return nil
	})
}

func seedOfficialContinent(db *gorm.DB, row terrain.Continent) error {
	var existing terrain.Continent
	if err := db.Where("id = ?", row.Id).Attrs(row).FirstOrCreate(&existing).Error; err != nil {
		return err
	}
	if existing.Origin != "official" || existing.OwnerPlanetId != 0 || existing.AuthorId != 0 || existing.Code == nil || *existing.Code != *row.Code {
		return fmt.Errorf("官方大陆 %d 登记冲突", row.Id)
	}
	if row.ManifestHash == "" {
		return nil
	}
	if err := ValidateOfficialRevision(existing, row); err != nil {
		return err
	}
	if existing.Revision == row.Revision && existing.ManifestHash == row.ManifestHash {
		return nil
	}
	result := db.Model(&existing).Where("revision = ? AND manifest_hash = ?", existing.Revision, existing.ManifestHash).
		Select("revision", "manifest_hash", "storage_bytes", "world_template_meta_json").Updates(&row)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("官方大陆登记已变化，请重新启动")
	}
	return nil
}

// dropUnusedPluginShareColumns 删除不再参与分享运行时的旧字段。
func dropUnusedPluginShareColumns(db *gorm.DB) error {
	table := &ds.PluginShare{}
	if db.Migrator().HasColumn(table, "background_key") {
		return db.Migrator().DropColumn(table, "background_key")
	}
	return nil
}

// migratePluginInstanceStateColumns 将旧资源状态和位姿字段迁移到新的状态字段。
func migratePluginInstanceStateColumns(db *gorm.DB) error {
	table := &ds.PluginInstanceState{}
	if db.Migrator().HasColumn(table, "state_json") &&
		!db.Migrator().HasColumn(table, "resource_state_json") {
		if err := db.Migrator().RenameColumn(table, "state_json", "resource_state_json"); err != nil {
			return err
		}
	}
	if db.Migrator().HasColumn(table, "pose_json") &&
		!db.Migrator().HasColumn(table, "state_json") {
		if err := db.Migrator().RenameColumn(table, "pose_json", "state_json"); err != nil {
			return err
		}
	}
	return nil
}

// migrateAuditTimeColumns 将旧审计字段 created_on/updated_on 迁移到 CreatedAt/UpdatedAt 对应列。
func migrateAuditTimeColumns(db *gorm.DB, table interface{}) error {
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(table); err != nil {
		return err
	}
	tableName := stmt.Schema.Table
	if tableName == "" {
		return nil
	}

	if err := migrateAuditTimeColumn(db, table, tableName, "created_on", "created_at"); err != nil {
		return err
	}
	return migrateAuditTimeColumn(db, table, tableName, "updated_on", "updated_at")
}

func migrateAuditTimeColumn(db *gorm.DB, table interface{}, tableName string, oldColumn string, newColumn string) error {
	if !db.Migrator().HasColumn(table, oldColumn) || !db.Migrator().HasColumn(table, newColumn) {
		return nil
	}
	copySQL := fmt.Sprintf(
		"UPDATE `%s` SET `%s` = `%s` WHERE `%s` IS NOT NULL AND `%s` IS NULL",
		tableName,
		newColumn,
		oldColumn,
		oldColumn,
		newColumn,
	)
	if err := db.Exec(copySQL).Error; err != nil {
		return err
	}
	return db.Migrator().DropColumn(table, oldColumn)
}

var showCreateAutoIncrementPattern = regexp.MustCompile(`AUTO_INCREMENT=(\d+)`)

// EnsureTableAutoIncrement ensures the AUTO_INCREMENT for a MySQL table is at least start.
// 先查实际最大主键与 SHOW CREATE TABLE，规避 MySQL 8 information_schema 统计缓存导致每次重启重复执行 ALTER TABLE。
func EnsureTableAutoIncrement(db *gorm.DB, table string, start int64) error {
	var maxID sql.NullInt64
	if err := db.Raw(fmt.Sprintf("SELECT MAX(`id`) FROM `%s`", table)).Row().Scan(&maxID); err == nil && maxID.Valid && maxID.Int64 >= start {
		return nil
	}

	var tableName, createDDL string
	if err := db.Raw(fmt.Sprintf("SHOW CREATE TABLE `%s`", table)).Row().Scan(&tableName, &createDDL); err == nil {
		if m := showCreateAutoIncrementPattern.FindStringSubmatch(createDDL); len(m) == 2 {
			if ai, perr := strconv.ParseInt(m[1], 10, 64); perr == nil && ai >= start {
				return nil
			}
		}
		sqlStr := fmt.Sprintf("ALTER TABLE `%s` AUTO_INCREMENT = %d", table, start)
		if err := db.Exec(sqlStr).Error; err != nil {
			return fmt.Errorf("set auto_increment failed: %w", err)
		}
		return nil
	}

	var ai sql.NullInt64
	row := db.Raw(`
        SELECT AUTO_INCREMENT
        FROM information_schema.TABLES
        WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?
    `, table).Row()

	if err := row.Scan(&ai); err != nil {
		return fmt.Errorf("read auto_increment failed: %w", err)
	}

	if !ai.Valid || ai.Int64 < start {
		sqlStr := fmt.Sprintf("ALTER TABLE `%s` AUTO_INCREMENT = %d", table, start)
		if err := db.Exec(sqlStr).Error; err != nil {
			return fmt.Errorf("set auto_increment failed: %w", err)
		}
	}
	return nil
}

// EnsureDatabaseExists connects to MySQL without selecting a database and
// creates the database if it does not exist. Caller must ensure the
// configured MySQL user has CREATE DATABASE privilege.
func EnsureDatabaseExists(name string) error {
	dsnNoDB := fmt.Sprintf("%s:%s@tcp(%s)/?charset=utf8mb4&parseTime=True&loc=Local",
		setting.Config.Database.User,
		setting.Config.Database.Password,
		setting.Config.Database.Host,
	)

	sqlDB, err := sql.Open("mysql", dsnNoDB)
	if err != nil {
		return fmt.Errorf("open mysql (no db) failed: %w", err)
	}
	defer sqlDB.Close()

	_, err = sqlDB.Exec(fmt.Sprintf(
		"CREATE DATABASE IF NOT EXISTS `%s` DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci",
		name,
	))
	if err != nil {
		return fmt.Errorf("create database %s failed: %w", name, err)
	}
	return nil
}
