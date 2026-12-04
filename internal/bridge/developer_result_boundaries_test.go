package bridge

import (
	"context"
	"strings"
	"testing"
)

func TestDeveloperUIRejectsMalformedAcknowledgements(t *testing.T) {
	for _, tc := range []struct {
		name, action string
		edit         func(map[string]any)
	}{
		{"missing window", "window.focus", func(d map[string]any) { delete(d, "window") }},
		{"unexpected invalid window", "window.focus", func(d map[string]any) { d["window"].(map[string]any)["hwnd"] = "invalid" }},
		{"extraneous window field", "window.focus", func(d map[string]any) { d["window"].(map[string]any)["title"] = "Unexpected" }},
		{"malformed response time", "window.focus", func(d map[string]any) { d["timestamp"] = "later" }},
		{"resize not dispatched", "window.resize", func(d map[string]any) { d["outcome"] = "already_satisfied" }},
		{"missing element role", "ui.act", func(d map[string]any) { d["element"].(map[string]any)["control_type"] = "" }},
		{"missing runtime identity", "ui.act", func(d map[string]any) { d["element"].(map[string]any)["runtime_id"] = []any{} }},
		{"invalid runtime number", "ui.act", func(d map[string]any) { d["element"].(map[string]any)["runtime_id"] = []any{"not an integer"} }},
		{"extraneous element field", "ui.act", func(d map[string]any) { d["element"].(map[string]any)["name"] = "Unexpected" }},
		{"zero width", "window.resize", func(d map[string]any) { d["rect"].(map[string]any)["width"] = 0 }},
		{"invalid input count", "input.key", func(d map[string]any) { d["input_count"] = 50 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			params := uiActionFixtureParams(tc.action)
			malformed := uiActionFixtureData(tc.action, params)
			tc.edit(malformed)
			f.response.stdout = uiActionFixtureResponse(t, tc.action, malformed)
			got, err := f.bridge.Developer(t.Context(), "fixture-vm", tc.action, params, true)
			checkCode(t, err, "INVALID_GUEST_RESPONSE")
			if got != nil || f.calls != 1 {
				t.Fatalf("malformed response was published or retried: result=%+v calls=%d", got, f.calls)
			}
		})
	}
}

func TestTaskStatusRejectsInvalidStateMetadata(t *testing.T) {
	for _, tc := range []struct {
		field string
		value any
	}{
		{"status", "unknown"}, {"profile", "wrong profile"}, {"stderr_bytes", -1},
		{"stdout_truncated", "no"}, {"pid", 0}, {"start_time_utc", true}, {"exit_code", "1"},
		{"created_at", nil},
	} {
		t.Run(tc.field, func(t *testing.T) {
			f := newFixture(t)
			data := taskData()
			data[tc.field] = tc.value
			f.response.stdout = taskEnvelope("task.status", data)
			_, err := f.bridge.Developer(t.Context(), "fixture-vm", "task.status", map[string]any{"task_id": fixtureTaskID}, false)
			checkCode(t, err, "INVALID_GUEST_RESPONSE")
		})
	}
}

func TestBootstrapRollbackMatchesInstallationIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, reply, want string
	}{
		{"successful rollback", bootstrapEnvelope(map[string]any{"installation_id": fixtureTaskID, "rolled_back": true}), ""},
		{"not rolled back", bootstrapEnvelope(map[string]any{"installation_id": fixtureTaskID, "rolled_back": false}), "INVALID_GUEST_RESPONSE"},
		{"wrong installation", bootstrapEnvelope(map[string]any{"installation_id": strings.Repeat("a", 32), "rolled_back": true}), "INVALID_GUEST_RESPONSE"},
		{"bad installation identifier", bootstrapEnvelope(map[string]any{"installation_id": "invalid", "rolled_back": true}), "INVALID_GUEST_RESPONSE"},
		{"invalid response object", `{"ok":true,"data":[]}`, "INVALID_GUEST_RESPONSE"},
		{"guest failure", `{"ok":false,"error":{"code":"FILE_NOT_FOUND","message":"No such installation."}}`, "FILE_NOT_FOUND"},
		{"missing error details", `{"ok":false}`, "INVALID_GUEST_RESPONSE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			calls := 0
			f.bridge.runner = func(_ context.Context, _ string, args []string) (commandResult, error) {
				calls++
				req := decodeBootstrap(t, args)
				if req["op"] != "rollback" || req["installation_id"] != fixtureTaskID {
					t.Errorf("unexpected bootstrap request %+v", req)
				}
				return commandResult{stdout: tc.reply}, nil
			}
			got, err := f.bridge.Developer(t.Context(), "fixture-vm", "bootstrap.rollback", map[string]any{"target_dir": `C:\Synthetic\Helper`, "installation_id": fixtureTaskID}, true)
			if tc.want != "" {
				checkCode(t, err, tc.want)
			} else if err != nil || mapValue(t, got["data"])["rolled_back"] != true {
				t.Fatalf("successful rollback = %+v %v", got, err)
			}
			if calls != 1 {
				t.Fatalf("rollback ran %d transport calls", calls)
			}
		})
	}
}

func TestTaskSubmissionRejectsOversizedArgumentAndEnvironmentLists(t *testing.T) {
	f := newFixture(t)
	env := make(map[string]string)
	for i := byte('A'); i <= byte('Z'); i++ {
		env["BUILD_"+string(i)] = "fixture"
		env["OUTPUT_"+string(i)] = "fixture"
	}
	for _, fields := range []map[string]any{
		{"args": make([]string, 65)},
		{"env": []string{"BUILD_ALPHA"}},
		{"env": env},
	} {
		fields["profile"] = "build"
		_, err := f.bridge.Developer(t.Context(), "fixture-vm", "task.start", fields, true)
		checkCode(t, err, "INVALID_ARGUMENT")
	}
	if f.calls != 0 {
		t.Fatalf("oversized task request reached the guest %d times", f.calls)
	}
}
