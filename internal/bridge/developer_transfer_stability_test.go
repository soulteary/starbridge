package bridge

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadRejectsChangedLocalDataAndMismatchedCommit(t *testing.T) {
	for _, mode := range []string{"source changed", "wrong commit", "failed commit"} {
		t.Run(mode, func(t *testing.T) {
			local := filepath.Join(fileTestDir(t), "fixture.bin")
			fileWriteTest(t, local, []byte("original"))
			f := newFixture(t)
			var calls []string
			f.bridge.runner = func(_ context.Context, _ string, args []string) (commandResult, error) {
				req := requestFromArgs(t, args)
				action := req["action"].(string)
				calls = append(calls, action)
				if mode == "source changed" && action == "file.begin" {
					fileWriteTest(t, local, []byte("replacement contents"))
				}
				return uploadStabilityResponse(t, action, mode, mapValue(t, req["params"]))
			}
			_, err := f.bridge.Developer(t.Context(), "fixture-vm", "files.upload", map[string]any{
				"root": "workspace", "path": "fixture.bin", "local_path": local,
			}, true)
			switch mode {
			case "source changed":
				problem := checkCode(t, err, "FILE_CHANGED")
				if problem.Details["transfer_id"] != fixtureTaskID || len(calls) != 2 {
					t.Fatalf("changed upload = %+v, calls %v", problem.Details, calls)
				}
			case "wrong commit":
				checkCode(t, err, "INVALID_GUEST_RESPONSE")
			case "failed commit":
				problem := checkCode(t, err, "FILE_IO")
				if problem.Details["transfer_id"] != fixtureTaskID {
					t.Fatalf("commit error lost its transfer identity: %+v", problem)
				}
			}
		})
	}
}

func uploadStabilityResponse(t *testing.T, action, mode string, params map[string]any) (commandResult, error) {
	t.Helper()
	data := map[string]any{"root": "workspace", "transfer_id": fixtureTaskID}
	switch action {
	case "file.begin":
		data["path"], data["offset"] = "fixture.bin", 0
	case "file.write":
		payload, err := base64.StdEncoding.DecodeString(params["data_base64"].(string))
		if err != nil {
			t.Fatal(err)
		}
		data["next_offset"] = len(payload)
	case "file.commit":
		if mode == "failed commit" {
			reply := Failure(NewError("FILE_IO", "Commit failed.", nil))
			reply["meta"] = map[string]any{"protocol_version": DeveloperProtocol, "action": action, "read_only": false, "session_id": 1, "user_interactive": true}
			encoded, err := json.Marshal(reply)
			return commandResult{stdout: string(encoded)}, err
		}
		data["path"], data["size_bytes"], data["sha256"] = "fixture.bin", 1, strings.Repeat("a", 64)
	default:
		t.Fatalf("unexpected call %s", action)
	}
	return commandResult{stdout: fileEnvelope(action, data)}, nil
}

func TestBootstrapRefusesChangedHelperSourceBeforeTransfer(t *testing.T) {
	dir := fileTestDir(t)
	if err := os.Mkdir(filepath.Join(dir, "developer"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"desktop-bridge.ps1", "developer-bridge.ps1", "developer/system.ps1"} {
		fileWriteTest(t, filepath.Join(dir, filepath.FromSlash(name)), []byte("# placeholder\n"))
	}
	f := newFixture(t)
	calls := 0
	f.bridge.runner = func(_ context.Context, _ string, args []string) (commandResult, error) {
		req := decodeBootstrap(t, args)
		calls++
		if req["op"] != "prepare" {
			t.Fatalf("changed helper reached transfer: %+v", req)
		}
		fileWriteTest(t, filepath.Join(dir, "desktop-bridge.ps1"), []byte("# revised placeholder\n"))
		return commandResult{stdout: bootstrapEnvelope(map[string]any{"installation_id": fixtureTaskID})}, nil
	}
	_, err := f.bridge.Developer(t.Context(), "fixture-vm", "bootstrap.install", map[string]any{
		"source_dir": dir, "target_dir": `C:\Synthetic\Helper`,
	}, true)
	problem := checkCode(t, err, "FILE_CHANGED")
	if calls != 1 || problem.Details["installation_id"] != fixtureTaskID {
		t.Fatalf("changed helper error = %+v after %d calls", problem, calls)
	}
}

func TestFileReadRequiresMatchingVersionAndBoundsBeforeDispatch(t *testing.T) {
	for _, tc := range []struct {
		field string
		value any
	}{
		{"limit", 0},
		{"offset", -1},
		{"expected_size", nil},
		{"expected_version", nil},
		{"expected_version", strings.Repeat("v", 257)},
		{"path", 7},
	} {
		t.Run(fmt.Sprintf("%s=%T", tc.field, tc.value), func(t *testing.T) {
			f := newFixture(t)
			p := map[string]any{"root": "workspace", "path": "fixture.bin", "offset": 0, "limit": 10, "expected_size": 10, "expected_version": "fixture"}
			p[tc.field] = tc.value
			_, err := f.bridge.Developer(t.Context(), "fixture-vm", "file.read", p, false)
			checkCode(t, err, "INVALID_ARGUMENT")
			if f.calls != 0 {
				t.Fatal("invalid read reached the guest")
			}
		})
	}
	_, err := normalizeFileParameters("file.begin", map[string]any{
		"root": "workspace", "path": "fixture.bin", "sha256": hex.EncodeToString(make([]byte, 32)),
	})
	checkCode(t, err, "INVALID_ARGUMENT")
}
