// Copyright 2026 Glassbox Users
// SPDX-License-Identifier: Apache-2.0

// Tests for session persistence of health and readiness (Issue: Improve
// session persistence for health and readiness).

package session

import (
	"testing"
	"time"
)

// ── RPCHealthStatus validation ────────────────────────────────────────────────

func TestValidateIntegrity_RPCHealthStatus_Unknown_ReportsIssue(t *testing.T) {
	d := validData()
	d.RPCHealthStatus = "definitely-not-valid"

	report := ValidateIntegrity(d)
	if report.OK {
		t.Fatal("expected OK=false for unrecognised RPCHealthStatus")
	}
	requireIssueField(t, report, "RPCHealthStatus")

	for _, issue := range report.Issues {
		if issue.Field == "RPCHealthStatus" {
			if issue.Hint == "" {
				t.Error("RPCHealthStatus issue must have a non-empty hint")
			}
			return
		}
	}
}

func TestValidateIntegrity_RPCHealthStatus_ValidValues_OK(t *testing.T) {
	for _, status := range []string{"healthy", "degraded", "unhealthy", "starting", "unknown"} {
		d := validData()
		d.RPCHealthStatus = status

		report := ValidateIntegrity(d)
		for _, issue := range report.Issues {
			if issue.Field == "RPCHealthStatus" {
				t.Errorf("valid RPC health status %q should not produce an issue, got: %v", status, issue)
			}
		}
	}
}

func TestValidateIntegrity_RPCHealthStatus_Empty_OK(t *testing.T) {
	d := validData()
	d.RPCHealthStatus = "" // not recorded — that's fine

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "RPCHealthStatus" {
			t.Errorf("empty RPCHealthStatus should not produce an issue, got: %v", issue)
		}
	}
}

// ── RPCHealthCheckedAt validation ─────────────────────────────────────────────

func TestValidateIntegrity_RPCHealthCheckedAt_Future_ReportsIssue(t *testing.T) {
	d := validData()
	d.RPCHealthCheckedAt = time.Now().Add(2 * time.Hour) // clearly in the future

	report := ValidateIntegrity(d)
	if report.OK {
		t.Fatal("expected OK=false when RPCHealthCheckedAt is in the future")
	}
	requireIssueField(t, report, "RPCHealthCheckedAt")
}

func TestValidateIntegrity_RPCHealthCheckedAt_PastTimestamp_OK(t *testing.T) {
	d := validData()
	d.RPCHealthCheckedAt = time.Now().Add(-5 * time.Minute)

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "RPCHealthCheckedAt" {
			t.Errorf("past timestamp should not produce RPCHealthCheckedAt issue, got: %v", issue)
		}
	}
}

func TestValidateIntegrity_RPCHealthCheckedAt_Zero_OK(t *testing.T) {
	d := validData()
	d.RPCHealthCheckedAt = time.Time{} // zero means not checked yet — fine

	report := ValidateIntegrity(d)
	for _, issue := range report.Issues {
		if issue.Field == "RPCHealthCheckedAt" {
			t.Errorf("zero RPCHealthCheckedAt should not produce an issue, got: %v", issue)
		}
	}
}

// ── RPCHealthStatus / RPCHealthCheckedAt round-trip ──────────────────────────

func TestData_RPCHealth_Roundtrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	store, err := NewStore()
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer store.Close()

	now := time.Now().Truncate(time.Second).UTC()
	d := validData()
	d.ID = "rpc-health-session"
	d.RPCHealthStatus = "healthy"
	d.RPCHealthCheckedAt = now

	if err := store.Save(t.Context(), d); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if loaded.RPCHealthStatus != "healthy" {
		t.Errorf("RPCHealthStatus: got %q, want %q", loaded.RPCHealthStatus, "healthy")
	}
	if loaded.RPCHealthCheckedAt.IsZero() {
		t.Error("RPCHealthCheckedAt should not be zero after round-trip")
	}
	if !loaded.RPCHealthCheckedAt.Equal(now) {
		t.Errorf("RPCHealthCheckedAt: got %v, want %v", loaded.RPCHealthCheckedAt, now)
	}
}

func TestData_RPCHealth_EmptyRoundtrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	store, err := NewStore()
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer store.Close()

	d := validData()
	d.ID = "rpc-health-empty-session"
	d.RPCHealthStatus = ""
	d.RPCHealthCheckedAt = time.Time{}

	if err := store.Save(t.Context(), d); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if loaded.RPCHealthStatus != "" {
		t.Errorf("empty RPCHealthStatus should round-trip as empty, got %q", loaded.RPCHealthStatus)
	}
	if !loaded.RPCHealthCheckedAt.IsZero() {
		t.Errorf("zero RPCHealthCheckedAt should round-trip as zero, got %v", loaded.RPCHealthCheckedAt)
	}
}

// ── All health issues have hints ──────────────────────────────────────────────

func TestValidateIntegrity_HealthIssues_AllHaveHints(t *testing.T) {
	scenarios := []struct {
		name string
		data *Data
	}{
		{
			name: "unrecognised status",
			data: func() *Data {
				d := validData()
				d.RPCHealthStatus = "bogus"
				return d
			}(),
		},
		{
			name: "future health check timestamp",
			data: func() *Data {
				d := validData()
				d.RPCHealthCheckedAt = time.Now().Add(time.Hour)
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
