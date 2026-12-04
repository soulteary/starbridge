package mcpserver

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/soulteary/starbridge/internal/bridge"
)

const workspaceTestVM = "ad802e99-33cd-44f9-8054-a3660f46c8fb"

func TestWorkspaceObservationGrants(t *testing.T) {
	dir := t.TempDir()
	workspace, err := newDeveloperWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	options := ServerOptions{AllowGuestWrite: true}
	for _, tc := range []struct {
		name, action string
		params       map[string]any
		grants       []string
	}{
		{"shutdown grant", "vm.recycle", map[string]any{"mode": "stop"}, []string{"vm_stop"}},
		{"wait read", "wait.until", map[string]any{"action": "processes.list"}, []string{"dev.wait.until", "guest_processes"}},
		{"assert read", "assert.matches", map[string]any{"action": "vm.info", "params": map[string]any{}}, []string{"dev.assert.matches", "vm_info"}},
		{"evidence reads", "evidence.capture", map[string]any{
			"output_directory": filepath.Join(dir, "out"),
			"observations": []any{
				map[string]any{"name": "state", "action": "vm.info"},
				map[string]any{"name": "windows", "action": "windows.list"},
			},
		}, []string{"dev.evidence.capture", "vm_info", "guest_windows"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := options
			config.AllowVMWrite = true
			grants, err := workspace.validate(config, tc.action, tc.params, workspaceTestVM, 0)
			if err != nil || !slices.Equal(grants, tc.grants) {
				t.Fatalf("grants = %v, error = %v, want %v", grants, err, tc.grants)
			}
		})
	}
}

func TestWorkspaceRejectsInvalidObservationBeforeExecution(t *testing.T) {
	dir := t.TempDir()
	workspace, err := newDeveloperWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, action string
		params       map[string]any
		depth        int
	}{
		{"depth limit", "vm.info", nil, 9},
		{"unexpected VM metadata parameters", "vm.info", map[string]any{"name": "example"}, 0},
		{"VM write disabled", "vm.start", nil, 0},
		{"recycle disabled", "vm.recycle", nil, 0},
		{"undeclared action", "mock.unregistered", nil, 0},
		{"wait requires a read", "wait.until", map[string]any{"action": "vm.start"}, 0},
		{"assert requires an object", "assert.matches", map[string]any{"action": "vm.info", "params": "bad"}, 0},
		{"cleanup needs profile", "workflow.cleanup", map[string]any{"output_directory": dir}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := workspace.validate(ServerOptions{AllowGuestWrite: true}, tc.action, tc.params, workspaceTestVM, tc.depth)
			var structured *bridge.Error
			if !errors.As(err, &structured) {
				t.Fatalf("validation error = %v, want structured denial", err)
			}
		})
	}
	for _, tc := range []struct {
		name         string
		observations any
	}{
		{"empty", []any{}},
		{"invalid entry", []any{"vm.info"}},
		{"mutating action", []any{map[string]any{"action": "vm.stop"}}},
		{"invalid parameters", []any{map[string]any{"action": "vm.info", "params": []any{}}}},
		{"invalid read", []any{map[string]any{"action": "vm.info", "params": map[string]any{"name": "example"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := workspace.validate(ServerOptions{AllowGuestWrite: true}, "evidence.capture",
				map[string]any{"output_directory": filepath.Join(dir, "out"), "observations": tc.observations}, workspaceTestVM, 0)
			var structured *bridge.Error
			if !errors.As(err, &structured) {
				t.Fatalf("validation error = %v, want structured denial", err)
			}
		})
	}
}

func TestWorkspaceWorkflowStructure(t *testing.T) {
	dir := t.TempDir()
	workspace, err := newDeveloperWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	options := ServerOptions{AllowGuestWrite: true, AllowVMWrite: true}
	path := filepath.Join(dir, "profile.json")
	for _, tc := range []struct {
		name        string
		field       string
		value       any
		cleanupOnly bool
	}{
		{"unsupported version", "version", 2, false},
		{"timeout type", "timeout_seconds", "1", false},
		{"timeout limit", "timeout_seconds", 601, false},
		{"timeout precision", "timeout_seconds", 3.5, false},
		{"missing stages", "steps", []any{}, false},
		{"malformed stage", "steps", []any{"vm.info"}, false},
		{"duplicate stage", "steps", []any{map[string]any{"name": "info", "action": "vm.info"}, map[string]any{"name": "info", "action": "vm.info"}}, false},
		{"malformed cleanup", "cleanup", []any{}, false},
		{"missing cleanup", "cleanup", nil, true},
		{"wrong cleanup action", "cleanup", map[string]any{"action": "vm.info"}, true},
		{"malformed skipped params", "steps", []any{map[string]any{"name": "info", "action": "vm.info", "params": []any{}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := map[string]any{
				"version": 1, "vm": workspaceTestVM,
				"steps":   []any{map[string]any{"name": "info", "action": "vm.info"}},
				"cleanup": map[string]any{"action": "vm.recycle", "params": map[string]any{"mode": "stop"}},
			}
			profile[tc.field] = tc.value
			b, err := json.Marshal(profile)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, b, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := workspace.workflow(options, path, workspaceTestVM, 0, tc.cleanupOnly); err == nil {
				t.Fatal("workflow accepted invalid profile")
			}
		})
	}
}
