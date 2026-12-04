package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"testing"
)

func TestTransferRejectsUnavailableLocalFilesBeforeGuestCall(t *testing.T) {
	dir := fileTestDir(t)
	badParent := filepath.Join(dir, "regular")
	fileWriteTest(t, badParent, nil)
	for _, tc := range []struct{ action, name, want string }{
		{"files.download", "missing/result.bin", "FILE_IO"},
		{"files.download", "regular/result.bin", "FILE_IO"},
		{"files.download", ".", "INVALID_ARGUMENT"},
		{"files.upload", "missing", "FILE_IO"},
		{"files.upload", ".", "INVALID_ARGUMENT"},
	} {
		t.Run(tc.action+"/"+tc.name, func(t *testing.T) {
			f := newFixture(t)
			_, err := f.bridge.Developer(t.Context(), "fixture-vm", tc.action, map[string]any{
				"root": "workspace", "path": "result.bin", "local_path": filepath.Join(dir, tc.name), "overwrite": true,
			}, true)
			checkCode(t, err, tc.want)
			if f.calls != 0 {
				t.Fatalf("invalid path reached guest %d times", f.calls)
			}
		})
	}
}

func TestDownloadPublishesWithoutOverwriteAndRetainsPartialOnBadFinalHash(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint("bad final hash=", fail), func(t *testing.T) {
			dir := fileTestDir(t)
			dest := filepath.Join(dir, "artifact.bin")
			content := []byte("local receipt")
			sum := sha256.Sum256(content)
			digest := hex.EncodeToString(sum[:])
			f := newFixture(t)
			hashes := 0
			f.bridge.runner = func(_ context.Context, _ string, args []string) (commandResult, error) {
				return downloadReceiptResponse(t, args, content, digest, &hashes, fail), nil
			}
			r, e := f.bridge.Developer(t.Context(), "fixture-vm", "files.download",
				map[string]any{"root": "artifacts", "path": "artifact.bin", "local_path": dest}, true)
			if hashes != 2 {
				t.Fatalf("download used %d source checks; want 2", hashes)
			}
			entries, err := filepath.Glob(filepath.Join(dir, ".starbridge-part-*"))
			if err != nil {
				t.Fatal(err)
			}
			if fail {
				checkCode(t, e, "FILE_CHANGED")
				if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) || len(entries) != 1 {
					t.Fatalf("failed transfer published a destination or lost its partial: %v, %v", err, entries)
				}
				dest = entries[0]
			} else if e != nil || r["ok"] != true || len(entries) != 0 {
				t.Fatalf("successful transfer = %+v, %v; partials %v", r, e, entries)
			}
			body, err := os.ReadFile(dest)
			if err != nil || string(body) != string(content) {
				t.Fatalf("receipt bytes = %q, %v", body, err)
			}
		})
	}
}

func downloadReceiptResponse(t *testing.T, args []string, content []byte, digest string, hashes *int, fail bool) commandResult {
	t.Helper()
	action := requestFromArgs(t, args)["action"].(string)
	result := map[string]any{"root": "artifacts", "path": "artifact.bin", "size_bytes": len(content), "version": "receipt-v1"}
	switch action {
	case "file.hash":
		*hashes++
		result["sha256"] = digest
		if fail && *hashes == 2 {
			sum := sha256.Sum256([]byte("newer receipt"))
			result["sha256"] = hex.EncodeToString(sum[:])
		}
	case "file.read":
		result["data_base64"] = base64.StdEncoding.EncodeToString(content)
		result["offset"], result["next_offset"], result["eof"] = 0, len(content), true
	default:
		t.Fatalf("unexpected file request: %s", action)
	}
	return commandResult{stdout: fileEnvelope(action, result)}
}

func TestSyncRejectsIneligibleSourcesBeforeAnyTransfer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string) string
	}{
		{"missing source", func(_ *testing.T, _ string) string { return "missing" }},
		{"source is a file", func(t *testing.T, dir string) string {
			fileWriteTest(t, filepath.Join(dir, "file.txt"), nil)
			return "file.txt"
		}},
		{"directory contains an oversized entry", func(t *testing.T, dir string) string {
			t.Helper()
			f, err := os.Create(filepath.Join(dir, "subject", "large.bin"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := f.Truncate(maxTransferBytes + 1); err != nil {
				t.Fatal(err)
			}
			return "subject"
		}},
		{"directory contains an invalid Windows filename", func(t *testing.T, dir string) string {
			fileWriteTest(t, filepath.Join(dir, "subject", "report."), nil)
			return "subject"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fileTestDir(t)
			if err := os.Mkdir(filepath.Join(dir, "subject"), 0700); err != nil {
				t.Fatal(err)
			}
			profile := filepath.Join(dir, "profile.json")
			config, _ := json.Marshal(syncProfile{Source: tc.setup(t, dir), Root: "workspace"})
			fileWriteTest(t, profile, config)
			f := newFixture(t)
			_, err := f.bridge.Developer(t.Context(), "fixture-vm", "files.sync", map[string]any{"profile": profile}, true)
			if err == nil || f.calls != 0 {
				t.Fatalf("invalid source reached transport: %v (calls=%d)", err, f.calls)
			}
		})
	}
}

func TestDownloadDoesNotWriteIfDestinationDirectoryDisappears(t *testing.T) {
	dir := fileTestDir(t)
	child := filepath.Join(dir, "downloads")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	calls := 0
	f.bridge.runner = func(_ context.Context, _ string, args []string) (commandResult, error) {
		calls++
		if requestFromArgs(t, args)["action"] != "file.hash" {
			t.Fatal("download tried to read the guest file without a destination")
		}
		if err := os.Rename(child, child+"-renamed"); err != nil {
			t.Fatal(err)
		}
		return commandResult{stdout: fileEnvelope("file.hash", map[string]any{
			"root": "workspace", "path": "report.bin", "version": "v1", "size_bytes": 10,
			"sha256": "b50c478265f4c5c4822e5d0b9610297dd68edea3acfff2f0b4c311414956174e",
		})}, nil
	}
	_, err := f.bridge.Developer(t.Context(), "fixture-vm", "files.download", map[string]any{
		"root": "workspace", "path": "report.bin", "local_path": filepath.Join(child, "report.bin"),
	}, true)
	checkCode(t, err, "FILE_IO")
	entries, err := os.ReadDir(child + "-renamed")
	if err != nil || len(entries) != 0 || calls != 1 {
		t.Fatalf("download created an unexpected partial: %v, %v, calls=%d", entries, err, calls)
	}
}

func TestSyncProfileRejectsUnboundedOrUnsuitableExcludeLists(t *testing.T) {
	dir := fileTestDir(t)
	file := filepath.Join(dir, "sync.json")
	many := make([]string, 65)
	for index := range many {
		many[index] = "build/**"
	}
	for _, tc := range []struct {
		globs []string
		want  string
	}{
		{many, "At most 64 exclude globs"},
		{[]string{"build/../output"}, "Invalid exclude glob"},
	} {
		encoded, err := json.Marshal(syncProfile{Source: ".", Root: "workspace", Exclude: tc.globs})
		if err != nil {
			t.Fatal(err)
		}
		fileWriteTest(t, file, encoded)
		_, err = readSyncProfile(file)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("invalid exclude list error = %v, want %q", err, tc.want)
		}
	}
}
