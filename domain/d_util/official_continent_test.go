package d_util

import (
	"testing"

	"senspace/domain/planet/terrain"
)

// 发布和启动共同执行版本保护，避免同一版清单命中不同的长期缓存。
func TestValidateOfficialRevision(t *testing.T) {
	previous := terrain.Continent{Revision: 5, ManifestHash: "before"}
	for _, test := range []struct {
		revision int64
		hash     string
		valid    bool
	}{{4, "before", false}, {5, "modified", false}, {5, "before", true}, {6, "after", true}} {
		next := terrain.Continent{Revision: test.revision, ManifestHash: test.hash}
		if err := ValidateOfficialRevision(previous, next); (err == nil) != test.valid {
			t.Fatalf("错误的修订判定 r%d %s: %v", test.revision, test.hash, err)
		}
	}
}
