package terrain

import "testing"

// TestDocumentTableName 锁定 planet 表前缀与迁移清单。
func TestDocumentTableName(t *testing.T) {
	if tableName := (Document{}).TableName(); tableName != "pla_terrain_document" {
		t.Fatalf("unexpected document table name: %s", tableName)
	}
	if tableName := (Template{}).TableName(); tableName != "pla_terrain_template" {
		t.Fatalf("unexpected template table name: %s", tableName)
	}
	if tableName := (Asset{}).TableName(); tableName != "pla_terrain_asset" {
		t.Fatalf("unexpected asset table name: %s", tableName)
	}
	if tableName := (AssetRef{}).TableName(); tableName != "pla_terrain_asset_ref" {
		t.Fatalf("unexpected asset ref table name: %s", tableName)
	}
	if (Continent{}).TableName() != "pla_terrain_continent" || len(Tables()) != 5 {
		t.Fatalf("unexpected terrain table count: %d", len(Tables()))
	}
}
