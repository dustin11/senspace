package terrain

import (
	"encoding/json"
	"strings"
	"testing"

	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/app/security"
	"senspace/pkg/bizerr"
	"senspace/pkg/setting"
	"senspace/service/planet/snapshot"
)

func sampleValidTemplatePackageJSON(id string) json.RawMessage {
	return json.RawMessage(`{
		"schemaVersion": 1,
		"id": "` + id + `",
		"name": "幽谷松林",
		"actionLabel": "构建幽谷松林",
		"focusLabel": "聚焦幽谷松林",
		"thumbnailUrl": "/static/thumbs/pine-valley.webp",
		"extent": [48, 1, 48],
		"platform": {
			"materialId": "grass",
			"theme": {"id": "pine-valley"},
			"heightField": {
				"version": 2,
				"enabled": true,
				"baseHeight": 0.006,
				"cellSize": 0.5,
				"samplesPerChunk": 64,
				"heightUnit": 0.005,
				"zeroCode": 32768,
				"chunks": [{"x": 0, "z": 0, "encoding": "constant", "code": 32800}]
			}
		},
		"objects": [
			{"id": "o1", "kind": "object", "platformId": "$platform", "presetId": "mountain-pine", "variantSeed": 7, "transform": {"position": [1, 0, 2], "rotation": [0, 0, 0], "scale": [1, 1, 1]}}
		],
		"assemblies": [],
		"vegetationPatches": [],
		"roads": {
			"nodes": [
				{"id": "rn1", "anchor": {"kind": "surface", "surfaceId": "$terrain-surface", "regionId": "$platform", "surfacePoint": [0, 0, 0], "normalOffset": 0}, "tangentMode": "auto", "width": 3},
				{"id": "rn2", "anchor": {"kind": "surface", "surfaceId": "$terrain-surface", "regionId": "$platform", "surfacePoint": [8, 0, 0], "normalOffset": 0}, "tangentMode": "auto", "width": 3}
			],
			"edges": [
				{"id": "re1", "fromNodeId": "rn1", "toNodeId": "rn2", "styleId": "mossy-flagstone", "surfaceMode": "conform", "shoulderWidth": 0.3, "maxGrade": 0.35, "elevationOffset": 0, "direction": "both", "speedLimit": 8, "routeModes": ["ground"]}
			]
		}
	}`)
}

func TestValidateTemplatePackage(t *testing.T) {
	t.Run("accepts valid template package with terrain and roads", func(t *testing.T) {
		validated, err := ValidateTemplatePackage("pine-valley", sampleValidTemplatePackageJSON("pine-valley"))
		if err != nil {
			t.Fatalf("expected valid template package, got error: %v", err)
		}
		if validated.DefaultMaterialId != "grass" || validated.ThemeId != "pine-valley" {
			t.Fatalf("unexpected metadata: material=%q theme=%q", validated.DefaultMaterialId, validated.ThemeId)
		}
		if len(validated.ContentHash) != 64 || strings.Contains(string(validated.NormalizedJSON), "\n") {
			t.Fatalf("expected compact json and sha256 hash, got hash=%q", validated.ContentHash)
		}
	})

	t.Run("rejects invalid template packages", func(t *testing.T) {
		valid := string(sampleValidTemplatePackageJSON("pine-valley"))
		cases := map[string]struct {
			id   string
			body string
		}{
			"bad id traversal":   {id: "../evil", body: valid},
			"mismatched id":      {id: "other-id", body: valid},
			"unknown top field":  {id: "pine-valley", body: strings.Replace(valid, `"schemaVersion": 1,`, `"schemaVersion": 1, "evil": true,`, 1)},
			"invalid preset":     {id: "pine-valley", body: strings.Replace(valid, `"mountain-pine"`, `"unknown-preset-xyz"`, 1)},
			"invalid road style": {id: "pine-valley", body: strings.Replace(valid, `"mossy-flagstone"`, `"invalid-road-tex"`, 1)},
			"embedded plat id":   {id: "pine-valley", body: strings.Replace(valid, `"materialId": "grass",`, `"id":"x","materialId": "grass",`, 1)},
			"bad thumbnail url":  {id: "pine-valley", body: strings.Replace(valid, `/static/thumbs/pine-valley.webp`, `javascript:alert(1)`, 1)},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				if _, err := ValidateTemplatePackage(tc.id, json.RawMessage(tc.body)); err == nil {
					t.Fatalf("expected error for %s", name)
				}
			})
		}
	})
}

func TestEvaluateTemplatePackageAccess(t *testing.T) {
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = t.TempDir()
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	fileName := TemplatePackageFileName(TemplateSchemaVersion, 2, "hashabc123")
	dir := templateSnapshotDir("pine-valley")
	if _, err := snapshot.WriteAPIResponseGzipAtomic(dir, fileName, json.RawMessage(`{"schemaVersion":1,"id":"pine-valley"}`)); err != nil {
		t.Fatalf("write template fixture: %v", err)
	}

	row := terrain_domain.Template{
		Id:          "pine-valley",
		AuthorId:    100,
		License:     TemplateLicenseViewOnly,
		Status:      TemplateStatusPublished,
		Revision:    2,
		ContentHash: "hashabc123",
		PackageFile: fileName,
	}

	t.Run("rejects unauthenticated caller", func(t *testing.T) {
		_, err := EvaluateTemplatePackageAccess(row, "hashabc123", nil)
		if !bizerr.IsKind(err, bizerr.KindUnauthorized) {
			t.Fatalf("expected unauthorized, got %v", err)
		}
	})

	t.Run("rejects view-only for non-author", func(t *testing.T) {
		_, err := EvaluateTemplatePackageAccess(row, "hashabc123", &security.JwtUser{Id: 200})
		if !bizerr.IsKind(err, bizerr.KindForbidden) {
			t.Fatalf("expected forbidden for view-only non-author, got %v", err)
		}
	})

	t.Run("allows view-only for author itself", func(t *testing.T) {
		access, err := EvaluateTemplatePackageAccess(row, "hashabc123", &security.JwtUser{Id: 100})
		if err != nil {
			t.Fatalf("expected author allowed, got %v", err)
		}
		if access.CacheControl != "private, max-age=31536000, immutable" {
			t.Fatalf("expected immutable cache for matching v=, got %q", access.CacheControl)
		}
	})

	t.Run("allows use-only for logged-in user and uses no-cache without v=", func(t *testing.T) {
		useOnlyRow := row
		useOnlyRow.License = TemplateLicenseUseOnly
		access, err := EvaluateTemplatePackageAccess(useOnlyRow, "", &security.JwtUser{Id: 200})
		if err != nil {
			t.Fatalf("expected use-only allowed, got %v", err)
		}
		if access.CacheControl != "private, no-cache" {
			t.Fatalf("expected no-cache without v=, got %q", access.CacheControl)
		}
		if access.RelURLPath != "pine-valley/"+fileName {
			t.Fatalf("unexpected rel path: %q", access.RelURLPath)
		}
	})

	t.Run("hides unpublished template from non-author", func(t *testing.T) {
		draftRow := row
		draftRow.License = TemplateLicenseRemixable
		draftRow.Status = TemplateStatusUnpublished
		_, err := EvaluateTemplatePackageAccess(draftRow, "", &security.JwtUser{Id: 200})
		if !bizerr.IsKind(err, bizerr.KindNotFound) {
			t.Fatalf("expected not found for unpublished template, got %v", err)
		}
	})
}
