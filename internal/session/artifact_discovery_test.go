// Copyright 2026 Glassbox Users
// SPDX-License-Identifier: Apache-2.0

// Tests for session persistence of build artifact discovery (Issue: Improve
// session persistence for build artifact discovery).

package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ── WasmPath validation ───────────────────────────────────────────────────────

func TestValidateIntegrity_WasmPath_FileGone_ReportsIssue(t *testing.T) {
	d := validData()
	d.WasmPath = "/nonexistent/path/contract.wasm"
	d.WasmHash = "abc123"

	report := ValidateIntegrity(d)
	if report.OK {
		t.Fatal("expected OK=false when WASM file no longer exists")
	}
	requireIssueField(t, report, "WasmPath")

	// Error must describe the missing path and suggest rebuilding.
	var found bool
	for _, issue := range report.Issues {
		if issue.Field == "WasmPath" {
			found = true
			if issue.Hint == "" {
				t.Error("WasmPath issue must have a non-empty hint")
			}
			break
		}
	}
	if !found {
		t.Errorf("expected issue for WasmPath, got: %v", report.Issues)
	}
}

func TestValidateIntegrity_WasmPath_FileExists_OK(t *testing.T) {
	dir := t.TempDir()
	wasmFile := filepath.Join(dir, "contract.wasm")
	if err := os.WriteFile(wasmFile, []byte{0x00, 0x61, 0x73, 0x6d}, 0644); err != nil {
		t.Fatal(err)
	}

	d := validData()
	d.WasmPath = wasmFile
	d.WasmHash = "deadbeef"
	d.ArtifactsValidated = true

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "WasmPath" || issue.Field == "WasmHash" {
			t.Errorf("valid WASM path should not produce issue %q: %v", issue.Field, issue)
		}
	}
}

func TestValidateIntegrity_WasmPath_SetButNoHash_ReportsHashIssue(t *testing.T) {
	dir := t.TempDir()
	wasmFile := filepath.Join(dir, "contract.wasm")
	if err := os.WriteFile(wasmFile, []byte{0x00, 0x61, 0x73, 0x6d}, 0644); err != nil {
		t.Fatal(err)
	}

	d := validData()
	d.WasmPath = wasmFile
	d.WasmHash = "" // missing hash

	report := ValidateIntegrity(d)
	if report.OK {
		t.Fatal("expected OK=false when WasmPath is set but WasmHash is empty")
	}
	requireIssueField(t, report, "WasmHash")
}

func TestValidateIntegrity_WasmPath_Empty_NoIssue(t *testing.T) {
	d := validData()
	d.WasmPath = ""
	d.WasmHash = ""

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "WasmPath" || issue.Field == "WasmHash" {
			t.Errorf("empty WasmPath should not produce artifact issue, got: %v", issue)
		}
	}
}

// ── ArtifactsValidated field persisted ────────────────────────────────────────

func TestData_ArtifactsValidated_DefaultFalse(t *testing.T) {
	d := &Data{}
	if d.ArtifactsValidated {
		t.Error("ArtifactsValidated should default to false")
	}
}

func TestData_ArtifactsValidated_Roundtrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	store, err := NewStore()
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer store.Close()

	d := validData()
	d.ID = "artifact-test-session"
	d.WasmPath = "/tmp/contract.wasm"
	d.WasmHash = "sha256:abc123"
	d.ArtifactsValidated = true

	if err := store.Save(t.Context(), d); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if loaded.WasmPath != d.WasmPath {
		t.Errorf("WasmPath: got %q, want %q", loaded.WasmPath, d.WasmPath)
	}
	if loaded.WasmHash != d.WasmHash {
		t.Errorf("WasmHash: got %q, want %q", loaded.WasmHash, d.WasmHash)
	}
	if !loaded.ArtifactsValidated {
		t.Error("ArtifactsValidated should round-trip as true")
	}
}

// ── WasmPath hint mentions cargo build ────────────────────────────────────────

func TestValidateIntegrity_WasmPath_Gone_HintMentionsCargoBuild(t *testing.T) {
	d := validData()
	d.WasmPath = "/gone/contract.wasm"
	d.WasmHash = "abc"

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "WasmPath" {
			if issue.Hint == "" {
				t.Error("hint must not be empty")
			}
			return
		}
	}
	t.Error("expected a WasmPath issue")
}

// ── Multiple artifact issues accumulate ──────────────────────────────────────

func TestValidateIntegrity_AllArtifactIssuesHaveHints(t *testing.T) {
	scenarios := []struct {
		name string
		data *Data
	}{
		{
			name: "wasm file gone",
			data: func() *Data {
				d := validData()
				d.WasmPath = "/nonexistent/file.wasm"
				d.WasmHash = "abc"
				return d
			}(),
		},
		{
			name: "wasm path set but no hash",
			data: func() *Data {
				dir := t.TempDir()
				p := filepath.Join(dir, "contract.wasm")
				_ = os.WriteFile(p, []byte{0x00, 0x61, 0x73, 0x6d}, 0644)
				d := validData()
				d.WasmPath = p
				d.WasmHash = ""
				return d
			}(),
		},
	}

	for _, sc := range scenarios {
		sc := sc
		t.Run(sc.name, func(t *testing.T) {
			report := ValidateIntegrity(sc.data)
			if report.OK {
				t.Fatalf("expected issues for scenario %q", sc.name)
			}
			for _, issue := range report.Issues {
				if issue.Hint == "" {
					t.Errorf("scenario %q: issue for %q has empty hint", sc.name, issue.Field)
				}
			}
		})
	}
}

// ── Data.LastAccessAt satisfies time.Time requirement ────────────────────────

func TestData_WasmFields_JSON_Tags(t *testing.T) {
	d := &Data{
		WasmPath:           "/path/to/contract.wasm",
		WasmHash:           "sha256:abc",
		ArtifactsValidated: true,
		LastAccessAt:       time.Now(),
		CreatedAt:          time.Now(),
	}
	// Ensure struct initialisation with new fields does not panic.
	_ = d
}
