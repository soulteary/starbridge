package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEvidenceArtifactFailureRollsBackOnlyNewFiles(t *testing.T) {
	dir := fileTestDir(t)
	conflict := filepath.Join(dir, "summary.json")
	fileWriteTest(t, conflict, []byte("previous evidence"))
	artifacts := []evidenceArtifact{{name: "fresh.log", content: []byte("new evidence")}, {name: "summary.json", content: []byte("new summary")}}
	if files, err := saveEvidenceArtifacts(dir, artifacts, 1024); len(files) != 0 || !errors.Is(err, os.ErrExist) {
		t.Fatalf("artifact collision = %+v, %v", files, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "fresh.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed artifact set retained its partial: %v", err)
	}
	body, err := os.ReadFile(conflict)
	if err != nil || string(body) != "previous evidence" {
		t.Fatalf("previous evidence was changed: %q, %v", body, err)
	}
}

func TestEvidenceTaskOutputRejectsInvalidEncodingAndOverlongData(t *testing.T) {
	for _, value := range []any{nil, "not-base64", base64.StdEncoding.EncodeToString(make([]byte, 65537))} {
		artifacts, err := prepareEvidencePayload("result", "task.output", Success(map[string]any{"data_base64": value}))
		checkCode(t, err, "INVALID_GUEST_RESPONSE")
		if len(artifacts) != 0 {
			t.Fatalf("invalid output prepared an artifact: %+v", artifacts)
		}
	}
}

func TestEvidenceCancelledBeforeFirstObservationWritesPartialManifest(t *testing.T) {
	f := newFixture(t)
	dir := fileTestDir(t)
	p, err := normalizeEvidence(map[string]any{
		"output_directory": dir, "observations": []any{
			map[string]any{"name": "fixture", "action": "processes.list", "params": map[string]any{"pid": 42}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r, err := f.bridge.captureEvidence(ctx, syntheticWorkflowVM, p)
	if err != nil || f.calls != 0 {
		t.Fatalf("cancelled evidence capture = %+v, %v, guest calls=%d", r, err, f.calls)
	}
	out := mapValue(t, r["data"])
	encoded, err := os.ReadFile(out["manifest_file"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Complete     bool
		StopReason   string `json:"stop_reason"`
		Observations []any
		Requested    int `json:"requested_observations"`
	}
	if err := json.Unmarshal(encoded, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Complete || manifest.StopReason != "interrupted" || len(manifest.Observations) != 0 || manifest.Requested != 1 {
		t.Fatalf("unexpected cancellation manifest %+v", manifest)
	}
}

func TestWorkflowReferencesResolveNestedObjectsAndArrays(t *testing.T) {
	prior := map[string]any{"fetch": map[string]any{"data": []any{map[string]any{"name": "first"}}}}
	input := map[string]any{"entries": []any{
		map[string]any{"name": map[string]any{"$ref": "fetch.data.0.name"}},
		"untouched",
	}}
	expected := map[string]any{"entries": []any{map[string]any{"name": "first"}, "untouched"}}
	resolved, err := resolveDevelopmentReferences(input, prior)
	if err != nil || !reflect.DeepEqual(resolved, expected) {
		t.Fatalf("reference resolution = %+v, %v", resolved, err)
	}
	nested := mapValue(t, input["entries"].([]any)[0])
	if _, ok := nested["name"].(map[string]any); !ok {
		t.Fatal("resolving references modified the input")
	}
	for _, value := range []any{
		[]any{map[string]any{"$ref": "fetch.data.1.name"}},
		map[string]any{"item": map[string]any{"$ref": "fetch.data.0.absent"}},
	} {
		_, err := resolveDevelopmentReferences(value, prior)
		checkCode(t, err, "INVALID_PROFILE")
	}
}

func TestWorkflowCheckpointDoesNotOverwriteExistingJSON(t *testing.T) {
	path := filepath.Join(fileTestDir(t), "step.json")
	if err := writeDevelopmentJSON(path, map[string]any{"step": "original"}); err != nil {
		t.Fatal(err)
	}
	if err := writeDevelopmentJSON(path, map[string]any{"step": "replacement"}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("checkpoint replacement: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(body), "original") || strings.Contains(string(body), "replacement") {
		t.Fatalf("checkpoint contents = %q, %v", body, err)
	}
}

func TestEvidenceRunRejectsInvalidOutputLocationAndObservationIdentity(t *testing.T) {
	f := newFixture(t)
	dir := fileTestDir(t)
	output := filepath.Join(dir, "regular-file")
	fileWriteTest(t, output, []byte("existing evidence"))
	valid := map[string]any{"name": "status", "action": "system.info"}
	for _, tc := range []struct {
		items any
	}{
		{[]any{true}},
		{[]any{valid, valid}},
		{[]any{map[string]any{"name": "extra", "action": "system.info", "extra": true}}},
		{[]any{map[string]any{"name": "typed", "action": "system.info", "params": []any{}}}},
		{[]any{}},
	} {
		_, err := normalizeEvidence(map[string]any{"output_directory": dir, "observations": tc.items})
		checkCode(t, err, "INVALID_ARGUMENT")
	}
	p, err := normalizeEvidence(map[string]any{"output_directory": output, "observations": []any{valid}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.bridge.captureEvidence(t.Context(), "not-a-vm-uuid", p)
	checkCode(t, err, "INVALID_ARGUMENT")
	_, err = f.bridge.captureEvidence(t.Context(), syntheticWorkflowVM, p)
	checkCode(t, err, "IO_ERROR")
	if f.calls != 0 {
		t.Fatal("invalid local evidence run reached mocked guest")
	}
}

func TestWaitPredicateRequiresBoundedTextAndScalarValues(t *testing.T) {
	for _, tc := range []struct {
		name, operator string
		value          any
	}{
		{"string expected", "contains", false},
		{"bounded string expected", "contains", strings.Repeat("x", 4097)},
		{"scalar expected", "eq", map[string]any{"fixture": true}},
		{"no value supported", "empty", true},
		{"operator unsupported", "greater", 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := normalizeWait(map[string]any{
				"action": "vm.info", "predicate": map[string]any{"path": "data.name", "op": tc.operator, "value": tc.value},
			})
			checkCode(t, err, "INVALID_ARGUMENT")
		})
	}
	deep := Success(map[string]any{"items": []any{map[string]any{"name": "fixture"}, map[string]any{"name": "second"}}})
	if !matchesWait(deep, map[string]any{"path": "data.items.0.name", "op": "contains", "value": "fix"}) {
		t.Fatal("embedded array item did not satisfy contains predicate")
	}
	if matchesWait(deep, map[string]any{"path": "data.items.9.name", "op": "exists"}) {
		t.Fatal("unavailable array index reported as present")
	}
}

func TestEvidenceCapturesReadOnlyDeveloperSystemInfo(t *testing.T) {
	f := newFixture(t)
	f.response.stdout = developerResponse("system.info", false, systemInfoData())
	p, err := normalizeEvidence(map[string]any{
		"output_directory": fileTestDir(t), "observations": []any{map[string]any{"name": "host-compatibility", "action": "system.info"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.bridge.captureEvidence(t.Context(), syntheticWorkflowVM, p)
	if err != nil || f.calls != 1 {
		t.Fatalf("capturing developer system info = %+v, %v, calls %d", r, err, f.calls)
	}
	d := mapValue(t, r["data"])
	path := filepath.Join(filepath.Dir(d["manifest_file"].(string)), "host-compatibility.json")
	body, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(body), "powershell_version") || d["complete"] != true {
		t.Fatalf("recorded view = %q, %v; manifest result %+v", body, err, d)
	}
}
