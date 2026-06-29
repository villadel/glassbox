// Copyright 2026 Glassbox Users
// SPDX-License-Identifier: Apache-2.0

// Tests for session persistence of source discovery and fallback (Issue:
// Improve session persistence for source discovery and fallback).

package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ── SourceDiscoveryPath validation ────────────────────────────────────────────

func TestValidateIntegrity_SourceDiscoveryPath_Gone_ReportsIssue(t *testing.T) {
	d := validData()
	d.SourceDiscoveryPath = "/nonexistent/source/directory"

	report := ValidateIntegrity(d)
	if report.OK {
		t.Fatal("expected OK=false when SourceDiscoveryPath directory no longer exists")
	}
	requireIssueField(t, report, "SourceDiscoveryPath")

	for _, issue := range report.Issues {
		if issue.Field == "SourceDiscoveryPath" {
			if issue.Hint == "" {
				t.Error("SourceDiscoveryPath issue must have a non-empty hint")
			}
			return
		}
	}
}

func TestValidateIntegrity_SourceDiscoveryPath_IsFile_ReportsIssue(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "lib.rs")
	if err := os.WriteFile(filePath, []byte("fn main() {}"), 0644); err != nil {
		t.Fatal(err)
	}

	d := validData()
	d.SourceDiscoveryPath = filePath // a file, not a directory

	report := ValidateIntegrity(d)
	if report.OK {
		t.Fatal("expected OK=false when SourceDiscoveryPath points to a file")
	}
	requireIssueField(t, report, "SourceDiscoveryPath")
}

func TestValidateIntegrity_SourceDiscoveryPath_ValidDir_OK(t *testing.T) {
	dir := t.TempDir()

	d := validData()
	d.SourceDiscoveryPath = dir

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "SourceDiscoveryPath" {
			t.Errorf("valid SourceDiscoveryPath should not produce an issue, got: %v", issue)
		}
	}
}

func TestValidateIntegrity_SourceDiscoveryPath_Empty_OK(t *testing.T) {
	d := validData()
	d.SourceDiscoveryPath = ""

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "SourceDiscoveryPath" {
			t.Errorf("empty SourceDiscoveryPath should not produce an issue, got: %v", issue)
		}
	}
}

// ── SourceAliasMap JSON validation ────────────────────────────────────────────

func TestValidateIntegrity_SourceAliasMap_InvalidJSON_ReportsIssue(t *testing.T) {
	d := validData()
	d.SourceAliasMap = "{not valid json}"

	report := ValidateIntegrity(d)
	if report.OK {
		t.Fatal("expected OK=false when SourceAliasMap is invalid JSON")
	}
	requireIssueField(t, report, "SourceAliasMap")

	for _, issue := range report.Issues {
		if issue.Field == "SourceAliasMap" {
			if issue.Hint == "" {
				t.Error("SourceAliasMap issue must have a non-empty hint")
			}
			return
		}
	}
}

func TestValidateIntegrity_SourceAliasMap_ValidJSON_OK(t *testing.T) {
	aliasMap := map[string]string{"my_crate": "/path/to/src"}
	data, _ := json.Marshal(aliasMap)

	d := validData()
	d.SourceAliasMap = string(data)

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "SourceAliasMap" {
			t.Errorf("valid SourceAliasMap JSON should not produce an issue, got: %v", issue)
		}
	}
}

func TestValidateIntegrity_SourceAliasMap_Empty_OK(t *testing.T) {
	d := validData()
	d.SourceAliasMap = ""

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "SourceAliasMap" {
			t.Errorf("empty SourceAliasMap should not produce an issue, got: %v", issue)
		}
	}
}

// ── SourceDiscoveryValidated field persisted ──────────────────────────────────

func TestData_SourceDiscoveryValidated_DefaultFalse(t *testing.T) {
	d := &Data{
		LastAccessAt: time.Now(),
		CreatedAt:    time.Now(),
	}
	if d.SourceDiscoveryValidated {
		t.Error("SourceDiscoveryValidated should default to false")
	}
}

// ── Round-trip through the store ─────────────────────────────────────────────

func TestData_SourceDiscovery_Roundtrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()

	store, err := NewStore()
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer store.Close()

	aliasMap := map[string]string{"my_crate": "/path/to/my_crate"}
	aliasJSON, _ := json.Marshal(aliasMap)

	d := validData()
	d.ID = "source-discovery-session"
	d.SourceDiscoveryPath = dir
	d.SourceAliasMap = string(aliasJSON)
	d.SourceDiscoveryValidated = true

	if err := store.Save(t.Context(), d); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if loaded.SourceDiscoveryPath != d.SourceDiscoveryPath {
		t.Errorf("SourceDiscoveryPath: got %q, want %q", loaded.SourceDiscoveryPath, d.SourceDiscoveryPath)
	}
	if loaded.SourceAliasMap != d.SourceAliasMap {
		t.Errorf("SourceAliasMap: got %q, want %q", loaded.SourceAliasMap, d.SourceAliasMap)
	}
	if !loaded.SourceDiscoveryValidated {
		t.Error("SourceDiscoveryValidated should round-trip as true")
	}
}

func TestData_SourceDiscovery_EmptyRoundtrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	store, err := NewStore()
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer store.Close()

	d := validData()
	d.ID = "source-discovery-empty-session"
	d.SourceDiscoveryPath = ""
	d.SourceAliasMap = ""
	d.SourceDiscoveryValidated = false

	if err := store.Save(t.Context(), d); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if loaded.SourceDiscoveryPath != "" {
		t.Errorf("empty SourceDiscoveryPath should round-trip as empty, got %q", loaded.SourceDiscoveryPath)
	}
	if loaded.SourceAliasMap != "" {
		t.Errorf("empty SourceAliasMap should round-trip as empty, got %q", loaded.SourceAliasMap)
	}
	if loaded.SourceDiscoveryValidated {
		t.Error("false SourceDiscoveryValidated should round-trip as false")
	}
}

// ── All source discovery issues have hints ────────────────────────────────────

func TestValidateIntegrity_SourceDiscoveryIssues_AllHaveHints(t *testing.T) {
	scenarios := []struct {
		name string
		data *Data
	}{
		{
			name: "source dir gone",
			data: func() *Data {
				d := validData()
				d.SourceDiscoveryPath = "/nonexistent/dir"
				return d
			}(),
		},
		{
			name: "source path is file",
			data: func() *Data {
				dir := t.TempDir()
				p := filepath.Join(dir, "lib.rs")
				_ = os.WriteFile(p, []byte("fn f() {}"), 0644)
				d := validData()
				d.SourceDiscoveryPath = p
				return d
			}(),
		},
		{
			name: "invalid alias map JSON",
			data: func() *Data {
				d := validData()
				d.SourceAliasMap = "{bad json"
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
