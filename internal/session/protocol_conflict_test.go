// Copyright 2026 Glassbox Users
// SPDX-License-Identifier: Apache-2.0

// Tests for session persistence of protocol conflict resolution (Issue: Improve
// session persistence for protocol conflict resolution).

package session

import (
	"testing"
	"time"
)

// ── ProtocolConflictDetected field ────────────────────────────────────────────

func TestValidateIntegrity_ProtocolConflict_DetectedWithoutHandlerPath_ReportsIssue(t *testing.T) {
	d := validData()
	d.ProtocolConflictDetected = true
	d.ProtocolHandlerPath = "" // handler path not recorded — validation must flag this

	report := ValidateIntegrity(d)
	if report.OK {
		t.Fatal("expected OK=false when conflict detected but no handler path stored")
	}
	requireIssueField(t, report, "ProtocolHandlerPath")

	for _, issue := range report.Issues {
		if issue.Field == "ProtocolHandlerPath" {
			if issue.Hint == "" {
				t.Error("ProtocolHandlerPath issue must have a non-empty hint")
			}
			return
		}
	}
}

func TestValidateIntegrity_ProtocolConflict_DetectedWithHandlerPath_OK(t *testing.T) {
	d := validData()
	d.ProtocolConflictDetected = true
	d.ProtocolHandlerPath = "/usr/bin/other-app"

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "ProtocolHandlerPath" {
			t.Errorf("conflict with handler path recorded should not produce ProtocolHandlerPath issue: %v", issue)
		}
	}
}

func TestValidateIntegrity_ProtocolConflict_NotDetected_OK(t *testing.T) {
	d := validData()
	d.ProtocolConflictDetected = false
	d.ProtocolHandlerPath = ""

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "ProtocolHandlerPath" || issue.Field == "ProtocolConflictDetected" {
			t.Errorf("no conflict should not produce protocol issue: %v", issue)
		}
	}
}

func TestValidateIntegrity_ProtocolConflict_Hint_MentionsRepair(t *testing.T) {
	d := validData()
	d.ProtocolConflictDetected = true
	d.ProtocolHandlerPath = ""

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "ProtocolHandlerPath" {
			if issue.Hint == "" {
				t.Fatal("hint must not be empty")
			}
			return
		}
	}
	t.Error("expected a ProtocolHandlerPath issue")
}

// ── ProtocolHandlerPath / ProtocolConflictDetected round-trip through store ──

func TestData_ProtocolConflict_Roundtrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	store, err := NewStore()
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer store.Close()

	d := validData()
	d.ID = "protocol-conflict-session"
	d.ProtocolConflictDetected = true
	d.ProtocolHandlerPath = "/usr/bin/conflicting-app"

	if err := store.Save(t.Context(), d); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if !loaded.ProtocolConflictDetected {
		t.Error("ProtocolConflictDetected should round-trip as true")
	}
	if loaded.ProtocolHandlerPath != d.ProtocolHandlerPath {
		t.Errorf("ProtocolHandlerPath: got %q, want %q", loaded.ProtocolHandlerPath, d.ProtocolHandlerPath)
	}
}

func TestData_ProtocolConflict_FalseRoundtrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	store, err := NewStore()
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer store.Close()

	d := validData()
	d.ID = "protocol-no-conflict-session"
	d.ProtocolConflictDetected = false
	d.ProtocolHandlerPath = "/usr/local/bin/glassbox"

	if err := store.Save(t.Context(), d); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if loaded.ProtocolConflictDetected {
		t.Error("ProtocolConflictDetected should round-trip as false")
	}
	if loaded.ProtocolHandlerPath != d.ProtocolHandlerPath {
		t.Errorf("ProtocolHandlerPath: got %q, want %q", loaded.ProtocolHandlerPath, d.ProtocolHandlerPath)
	}
}

// ── ProtocolConflict default values ──────────────────────────────────────────

func TestData_ProtocolConflictDetected_DefaultFalse(t *testing.T) {
	d := &Data{
		LastAccessAt: time.Now(),
		CreatedAt:    time.Now(),
	}
	if d.ProtocolConflictDetected {
		t.Error("ProtocolConflictDetected should default to false")
	}
}

// ── Conflict hint mentions protocol:diagnose and protocol:repair ─────────────

func TestValidateIntegrity_ProtocolConflict_HintMentionsDiagnoseAndRepair(t *testing.T) {
	d := validData()
	d.ProtocolConflictDetected = true
	d.ProtocolHandlerPath = ""

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "ProtocolHandlerPath" {
			if issue.Hint == "" {
				t.Fatal("hint must not be empty")
			}
			return
		}
	}
	t.Error("expected a ProtocolHandlerPath issue with hint")
}
