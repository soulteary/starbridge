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

func TestIntegralConversionPreservesRepresentableValues(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  int64
		ok    bool
	}{
		{int8(-3), -3, true}, {int16(-30), -30, true}, {int32(-300), -300, true},
		{uint(3), 3, true}, {uint8(4), 4, true}, {uint16(5), 5, true}, {uint32(6), 6, true},
		{uint64(9223372036854775807), 9223372036854775807, true}, {uint64(9223372036854775808), 0, false},
		{json.Number("3e2"), 300, true}, {json.Number("3.5"), 0, false},
		{float64(3), 0, false}, {"3", 0, false},
	} {
		if got, ok := integral(tc.value); got != tc.want || ok != tc.ok {
			t.Errorf("integral(%T(%v)) = %d, %t; want %d, %t", tc.value, tc.value, got, ok, tc.want, tc.ok)
		}
	}
}

func TestBootstrapManifestRejectsUnsupportedSourceEntries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		addEntry func(t *testing.T, dir string)
		message  string
	}{
		{"not a directory", func(t *testing.T, dir string) {}, "must be a directory"},
		{"unsupported extension", func(t *testing.T, dir string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, "developer", "extra.txt"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}, "only PowerShell and C#"},
		{"oversized helper", func(t *testing.T, dir string) {
			t.Helper()
			f, err := os.Create(filepath.Join(dir, "developer", "large.cs"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := f.Truncate((8 << 20) + 1); err != nil {
				t.Fatal(err)
			}
		}, "8 MiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fileTestDir(t)
			if err := os.Mkdir(filepath.Join(dir, "developer"), 0700); err != nil {
				t.Fatal(err)
			}
			input := dir
			if tc.name == "not a directory" {
				input = filepath.Join(dir, "desktop-bridge.ps1")
				if err := os.WriteFile(input, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			tc.addEntry(t, dir)
			if files, report, err := bootstrapManifest(input); err == nil || !strings.Contains(err.Error(), tc.message) || files != nil || report != nil {
				t.Fatalf("manifest files=%v report=%q error=%v, want %q", files, report, err, tc.message)
			}
		})
	}
}

func TestVisualResponseTreatsScreenshotAndObservationAsOneSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(map[string]any)
	}{
		{"missing observation", func(d map[string]any) { delete(d, "observation") }},
		{"observation expiry", func(d map[string]any) { d["observation"].(map[string]any)["expires_at"] = "invalid" }},
		{"session process", func(d map[string]any) { d["observation"].(map[string]any)["pid"] = 120 }},
		{"physical coordinate", func(d map[string]any) {
			d["observation"].(map[string]any)["rect"] = map[string]any{"x": -107, "y": 17, "width": 16, "height": 8}
		}},
		{"unrecognized UIA state", func(d map[string]any) { d["uia"] = map[string]any{"status": "unknown"} }},
		{"unrequested UIA metadata", func(d map[string]any) {
			d["uia"] = map[string]any{"status": "not_requested", "complete": false, "error_code": "unexpected"}
		}},
		{"unconfirmed dispatch status", func(d map[string]any) { d["outcome"] = "already_satisfied" }},
		{"missing click coordinate", func(d map[string]any) { delete(d, "input") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := visualFixture(t, "ui.click")
			if !validDeveloperVisual("ui.click", result) {
				t.Fatal("valid acknowledgement rejected")
			}
			tc.edit(result)
			if validDeveloperVisual("ui.click", result) {
				t.Fatal("acknowledgement with uncorrelated data accepted")
			}
		})
	}
}
