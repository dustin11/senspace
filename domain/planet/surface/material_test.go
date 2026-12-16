package surface

import "testing"

// 覆盖地形与道路共用纹理的服务端白名单。
func TestIsMaterialID(t *testing.T) {
	for _, id := range []string{
		"plain",
		"limestone",
		"mountain",
		"loess",
		"grass",
		"alpine-grass",
		"muddy-grass",
		"mud",
		"sand",
		"moss",
		"river-pebble",
		"yellow-stone",
		"mossy-flagstone",
		"trail-fieldstone",
		"jade",
		"rockscape",
		"blue-snow",
		"warm-rockscape",
		"warm-marble",
		"marble",
		"asphalt",
		"brick",
		"storybook-limewash",
		"storybook-oakwood",
		"storybook-lightwood",
		"storybook-clock-gallery",
		"storybook-linen",
		"storybook-shop-paint",
		"storybook-painted-panels",
		"wood",
		"steel",
	} {
		if !IsMaterialID(id) {
			t.Fatalf("expected %q to be a material id", id)
		}
	}
	for _, removed := range []string{"stone", "pebble", "stone-paver", "yellow-pebble"} {
		if IsMaterialID(removed) {
			t.Fatalf("removed or renamed material %q must not be a canonical material id", removed)
		}
	}
	if got := NormalizeMaterialID("yellow-pebble"); got != "yellow-stone" {
		t.Fatalf("expected legacy yellow-pebble -> yellow-stone, got %q", got)
	}
	if got := NormalizeMaterialID("river-pebble"); got != "river-pebble" {
		t.Fatalf("expected canonical river-pebble unchanged, got %q", got)
	}
}

// 各表面共用纹理身份，围栏不能再使用另一份白名单。
func TestIsFenceMaterialID(t *testing.T) {
	for id := range materialIDs {
		if !IsFenceMaterialID(id) {
			t.Fatalf("围栏纹理 %q 未被支持", id)
		}
	}
	for _, id := range []string{"plastic", "stone", "missing"} {
		if IsFenceMaterialID(id) {
			t.Fatalf("接受了非法围栏纹理 %q", id)
		}
	}
}
