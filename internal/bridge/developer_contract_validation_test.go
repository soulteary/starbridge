package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncProfileValidationContracts(t *testing.T) {
	path := filepath.Join(fileTestDir(t), "profile.json")
	for _, tc := range []struct {
		name, body, message string
	}{
		{"unknown setting", `{"source":".","root":"workspace","unknown":true}`, "Invalid sync profile"},
		{"multiple objects", `{"source":".","root":"workspace"}{}`, "one object"},
		{"absolute source", `{"source":"/workspace","root":"workspace"}`, "relative"},
		{"empty source component", `{"source":"a//b","root":"workspace"}`, "parent directories"},
		{"invalid root", `{"source":".","root":"@root"}`, "Invalid sync root"},
		{"invalid remote path", `{"source":".","root":"workspace","path":"/invalid"}`, "unsupported segment"},
		{"invalid pattern", `{"source":".","root":"workspace","exclude":["[unterminated"]}`, "exclude glob"},
		{"absolute pattern", `{"source":".","root":"workspace","exclude":["/logs/**"]}`, "exclude glob"},
		{"size limit", strings.Repeat(" ", 65537), "65536 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := readSyncProfile(path); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("readSyncProfile: %v, want %q", err, tc.message)
			}
		})
	}
}

func TestDeveloperUIQueryValidatesOptionalStateAndPagination(t *testing.T) {
	params, err := normalizeDeveloperUIQuery(uiFixtureParams())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(map[string]any, map[string]any)
	}{
		{"invalid parent id", func(_ map[string]any, item map[string]any) { item["parent_id"] = 4 }},
		{"invalid runtime id", func(_ map[string]any, item map[string]any) { item["runtime_id"] = "bad" }},
		{"invalid runtime id member", func(_ map[string]any, item map[string]any) { item["runtime_id"] = []any{json.Number("2.1")} }},
		{"missing patterns", func(_ map[string]any, item map[string]any) { item["patterns"] = nil }},
		{"invalid state", func(_ map[string]any, item map[string]any) { item["state"] = nil }},
		{"invalid selected value", func(_ map[string]any, item map[string]any) { item["state"].(map[string]any)["is_selected"] = "yes" }},
		{"invalid range", func(_ map[string]any, item map[string]any) { item["state"].(map[string]any)["range_value"] = true }},
		{"invalid toggle", func(_ map[string]any, item map[string]any) { item["state"].(map[string]any)["toggle"] = 1 }},
		{"invalid expanded state", func(_ map[string]any, item map[string]any) { item["state"].(map[string]any)["expand_collapse"] = 1 }},
		{"non-boolean completeness", func(result, _ map[string]any) { result["complete"] = 1 }},
		{"missing items array", func(result, _ map[string]any) { result["items"] = nil }},
		{"unexpected mode", func(result, _ map[string]any) { result["mode"] = "snapshot" }},
		{"too few results", func(result, _ map[string]any) { result["matched_count"], result["has_more"] = 2, true }},
		{"inconsistent completion", func(result, _ map[string]any) { result["node_limit_reached"] = true }},
		{"invalid warnings", func(result, _ map[string]any) { result["warnings"] = nil }},
		{"empty warning", func(result, _ map[string]any) { result["warnings"] = []any{""} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := uiFixtureData(params)
			if !validDeveloperUIQueryResult(data) {
				t.Fatal("valid fixture rejected")
			}
			item := data["items"].([]any)[0].(map[string]any)
			tc.edit(data, item)
			if validDeveloperUIQueryResult(data) {
				t.Fatal("invalid UI query response accepted")
			}
		})
	}
}
