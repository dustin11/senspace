package address

import "testing"

func TestSpatialAddressTableNameAndTables(t *testing.T) {
	var row SpatialAddress
	if got := row.TableName(); got != "pla_spatial_address" {
		t.Fatalf("unexpected table name: %s", got)
	}
	tables := Tables()
	if len(tables) != 1 {
		t.Fatalf("expected 1 table, got %d", len(tables))
	}
	if _, ok := tables[0].(*SpatialAddress); !ok {
		t.Fatalf("expected *SpatialAddress, got %T", tables[0])
	}
}
