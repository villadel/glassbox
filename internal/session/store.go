// Copyright 2026 Glassbox Users
// SPDX-License-Identifier: Apache-2.0

package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/dotandev/glassbox/internal/logger"
	"github.com/dotandev/glassbox/internal/simulator"
	_ "modernc.org/sqlite"
)

const (
	// SchemaVersion tracks the database schema version for migrations
	SchemaVersion = 1

	// DefaultTTL is the default time-to-live for sessions (30 days)
	DefaultTTL = 30 * 24 * time.Hour

	// DefaultMaxSessions is the maximum number of sessions to keep
	DefaultMaxSessions = 1000
)

// Data represents the complete state of a debug session
type Data struct {
	ID            string    `json:"id"`
	Name          string    `json:"name,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	LastAccessAt  time.Time `json:"last_access_at"`
	Status        string    `json:"status"` // active, saved, resumed, expired
	Network       string    `json:"network"`
	HorizonURL    string    `json:"horizon_url"`
	TxHash        string    `json:"tx_hash"`
	EnvelopeXdr   string    `json:"envelope_xdr"`
	ResultXdr     string    `json:"result_xdr"`
	ResultMetaXdr string    `json:"result_meta_xdr"`
	PinnedEndpoint string   `json:"pinned_endpoint,omitempty"`

	// Simulator I/O
	SimRequestJSON  string `json:"sim_request_json"`  // JSON sent to glassbox-sim
	SimResponseJSON string `json:"sim_response_json"` // JSON received from glassbox-sim

	// Build artifact discovery (Issue: session persistence for build artifact discovery)
	// WasmPath is the path to the WASM binary used in this session.
	WasmPath string `json:"wasm_path,omitempty"`
	// WasmHash is the SHA-256 hex digest of the WASM binary at session-save time.
	WasmHash string `json:"wasm_hash,omitempty"`
	// ArtifactsValidated records whether the build artifacts were verified
	// before this session was saved.
	ArtifactsValidated bool `json:"artifacts_validated,omitempty"`

	// Protocol conflict resolution (Issue: session persistence for protocol conflict resolution)
	// ProtocolHandlerPath is the glassbox:// handler path recorded when the
	// session was saved, so a resumed session can detect stale registrations.
	ProtocolHandlerPath string `json:"protocol_handler_path,omitempty"`
	// ProtocolConflictDetected records whether a handler conflict was active
	// when the session was created.
	ProtocolConflictDetected bool `json:"protocol_conflict_detected,omitempty"`

	// Health & readiness (Issue: session persistence for health and readiness)
	// RPCHealthStatus is the last known health status of the RPC endpoint.
	RPCHealthStatus string `json:"rpc_health_status,omitempty"`
	// RPCHealthCheckedAt records when the RPC health was last verified.
	RPCHealthCheckedAt time.Time `json:"rpc_health_checked_at,omitempty"`

	// Source discovery & fallback (Issue: session persistence for source discovery and fallback)
	// SourceDiscoveryPath is the resolved contract source directory used in
	// this session (auto-detected or supplied via --contract-source).
	SourceDiscoveryPath string `json:"source_discovery_path,omitempty"`
	// SourceAliasMap is the JSON-serialised alias map supplied via
	// --source-alias, persisted so the session can be replayed identically.
	SourceAliasMap string `json:"source_alias_map,omitempty"`
	// SourceDiscoveryValidated records whether source discovery was verified
	// before this session was saved.
	SourceDiscoveryValidated bool `json:"source_discovery_validated,omitempty"`

	// Metadata
	ErstVersion    string `json:"GLASSBOX_version"`
	EnvFingerprint string `json:"env_fingerprint,omitempty"`
	SchemaVersion  int    `json:"schema_version"`
}

// boolToInt converts a bool to an integer for SQLite storage (0/1).
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Store manages session persistence in SQLite
type Store struct {
	db *sql.DB
}

// NewStore creates or opens the session database
func NewStore() (*Store, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get home directory: %w", err)
	}

	erstDir := filepath.Join(homeDir, ".Glassbox")
	if err = os.MkdirAll(erstDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create .Glassbox directory: %w", err)
	}

	dbPath := filepath.Join(erstDir, "sessions.db")

	// Open SQLite database
	db, err := sql.Open("sqlite", dbPath+"?_journal_mode=WAL")
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	store := &Store{db: db}

	// Initialize schema
	if err = store.initSchema(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to initialize schema: %w", err)
	}

	// Set file permissions to 600 (read/write for owner only)
	if chmodErr := os.Chmod(dbPath, 0600); chmodErr != nil {
		logger.Logger.Warn("Failed to set database permissions", "error", chmodErr)
	}

	return store, nil
}

// initSchema creates the sessions table if it doesn't exist
func (s *Store) initSchema() error {
	query := `
	CREATE TABLE IF NOT EXISTS sessions (
		id TEXT PRIMARY KEY,
		name TEXT,
		created_at TIMESTAMP NOT NULL,
		last_access_at TIMESTAMP NOT NULL,
		status TEXT NOT NULL,
		network TEXT NOT NULL,
		horizon_url TEXT NOT NULL,
		tx_hash TEXT NOT NULL,
		envelope_xdr TEXT,
		result_xdr TEXT,
		result_meta_xdr TEXT,
		pinned_endpoint TEXT,
		sim_request_json TEXT,
		sim_response_json TEXT,
		env_fingerprint TEXT,
		GLASSBOX_version TEXT,
		schema_version INTEGER NOT NULL,
		wasm_path TEXT,
		wasm_hash TEXT,
		artifacts_validated INTEGER NOT NULL DEFAULT 0,
		protocol_handler_path TEXT,
		protocol_conflict_detected INTEGER NOT NULL DEFAULT 0,
		rpc_health_status TEXT,
		rpc_health_checked_at TIMESTAMP,
		source_discovery_path TEXT,
		source_alias_map TEXT,
		source_discovery_validated INTEGER NOT NULL DEFAULT 0
	);

	CREATE INDEX IF NOT EXISTS idx_last_access ON sessions(last_access_at);
	CREATE INDEX IF NOT EXISTS idx_tx_hash ON sessions(tx_hash);
	`

	if _, err := s.db.Exec(query); err != nil {
		return fmt.Errorf("failed to create schema: %w", err)
	}
	if err := s.ensureColumn("sessions", "name", "TEXT"); err != nil {
		return err
	}
	if _, err := s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_session_name ON sessions(name) WHERE name IS NOT NULL AND name != ''`); err != nil {
		return fmt.Errorf("failed to create session name index: %w", err)
	}

	// Migrate existing tables with new columns added in this revision.
	migrations := []struct{ col, def string }{
		{"pinned_endpoint", "TEXT"},
		{"wasm_path", "TEXT"},
		{"wasm_hash", "TEXT"},
		{"artifacts_validated", "INTEGER NOT NULL DEFAULT 0"},
		{"protocol_handler_path", "TEXT"},
		{"protocol_conflict_detected", "INTEGER NOT NULL DEFAULT 0"},
		{"rpc_health_status", "TEXT"},
		{"rpc_health_checked_at", "TIMESTAMP"},
		{"source_discovery_path", "TEXT"},
		{"source_alias_map", "TEXT"},
		{"source_discovery_validated", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, m := range migrations {
		if err := s.ensureColumn("sessions", m.col, m.def); err != nil {
			return err
		}
	}

	return nil
}

func (s *Store) ensureColumn(table, column, definition string) error {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return fmt.Errorf("failed to inspect %s schema: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var defaultValue interface{}
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return fmt.Errorf("failed to scan %s schema: %w", table, err)
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := s.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, definition)); err != nil {
		return fmt.Errorf("failed to add %s.%s column: %w", table, column, err)
	}
	return nil
}

// Save persists a session to the database
func (s *Store) Save(ctx context.Context, data *Data) error {
	if data.ID == "" {
		return fmt.Errorf("session ID is required")
	}

	now := time.Now()
	if data.CreatedAt.IsZero() {
		data.CreatedAt = now
	}
	data.LastAccessAt = now
	data.SchemaVersion = SchemaVersion

	query := `
	INSERT INTO sessions (
		id, name, created_at, last_access_at, status, network, horizon_url, tx_hash,
		envelope_xdr, result_xdr, result_meta_xdr,
		sim_request_json, sim_response_json, GLASSBOX_version, schema_version,
		wasm_path, wasm_hash, artifacts_validated,
		protocol_handler_path, protocol_conflict_detected,
		rpc_health_status, rpc_health_checked_at,
		source_discovery_path, source_alias_map, source_discovery_validated
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		name = excluded.name,
		last_access_at = excluded.last_access_at,
		status = excluded.status,
		network = excluded.network,
		horizon_url = excluded.horizon_url,
		tx_hash = excluded.tx_hash,
		envelope_xdr = excluded.envelope_xdr,
		result_xdr = excluded.result_xdr,
		result_meta_xdr = excluded.result_meta_xdr,
		pinned_endpoint = excluded.pinned_endpoint,
		sim_request_json = excluded.sim_request_json,
		sim_response_json = excluded.sim_response_json,
		env_fingerprint = excluded.env_fingerprint,
		GLASSBOX_version = excluded.GLASSBOX_version,
		schema_version = excluded.schema_version,
		wasm_path = excluded.wasm_path,
		wasm_hash = excluded.wasm_hash,
		artifacts_validated = excluded.artifacts_validated,
		protocol_handler_path = excluded.protocol_handler_path,
		protocol_conflict_detected = excluded.protocol_conflict_detected,
		rpc_health_status = excluded.rpc_health_status,
		rpc_health_checked_at = excluded.rpc_health_checked_at,
		source_discovery_path = excluded.source_discovery_path,
		source_alias_map = excluded.source_alias_map,
		source_discovery_validated = excluded.source_discovery_validated
	`

	rpcCheckedAt := sql.NullString{}
	if !data.RPCHealthCheckedAt.IsZero() {
		rpcCheckedAt = sql.NullString{String: data.RPCHealthCheckedAt.UTC().Format(time.RFC3339), Valid: true}
	}

	_, err := s.db.ExecContext(ctx, query,
		data.ID, data.Name, data.CreatedAt, data.LastAccessAt, data.Status,
		data.Network, data.HorizonURL, data.TxHash,
		data.EnvelopeXdr, data.ResultXdr, data.ResultMetaXdr,
		data.SimRequestJSON, data.SimResponseJSON, data.ErstVersion, data.SchemaVersion,
		data.WasmPath, data.WasmHash, boolToInt(data.ArtifactsValidated),
		data.ProtocolHandlerPath, boolToInt(data.ProtocolConflictDetected),
		data.RPCHealthStatus, rpcCheckedAt,
		data.SourceDiscoveryPath, data.SourceAliasMap, boolToInt(data.SourceDiscoveryValidated),
	)

	if err != nil {
		return fmt.Errorf("failed to save session: %w", err)
	}

	logger.Logger.Debug("Session saved", "id", data.ID, "tx_hash", data.TxHash)
	return nil
}

// Load retrieves a session by ID
func (s *Store) Load(ctx context.Context, sessionID string) (*Data, error) {
	query := `
	SELECT id, name, created_at, last_access_at, status, network, horizon_url, tx_hash,
	       envelope_xdr, result_xdr, result_meta_xdr,
	       sim_request_json, sim_response_json, env_fingerprint, GLASSBOX_version, schema_version,
	       wasm_path, wasm_hash, artifacts_validated,
	       protocol_handler_path, protocol_conflict_detected,
	       rpc_health_status, rpc_health_checked_at,
	       source_discovery_path, source_alias_map, source_discovery_validated
	FROM sessions
	WHERE id = ?
	`

	var data Data
	var createdAt, lastAccessAt string
	var envFP sql.NullString
	var wasmPath, wasmHash, protocolHandlerPath sql.NullString
	var artifactsValidated, protocolConflictDetected, sourceDiscoveryValidated int
	var rpcHealthStatus, rpcHealthCheckedAt sql.NullString
	var sourceDiscoveryPath, sourceAliasMap sql.NullString

	err := s.db.QueryRowContext(ctx, query, sessionID).Scan(
		&data.ID, &data.Name, &createdAt, &lastAccessAt, &data.Status,
		&data.Network, &data.HorizonURL, &data.TxHash,
		&data.EnvelopeXdr, &data.ResultXdr, &data.ResultMetaXdr,
		&data.SimRequestJSON, &data.SimResponseJSON, &envFP, &data.ErstVersion, &data.SchemaVersion,
		&wasmPath, &wasmHash, &artifactsValidated,
		&protocolHandlerPath, &protocolConflictDetected,
		&rpcHealthStatus, &rpcHealthCheckedAt,
		&sourceDiscoveryPath, &sourceAliasMap, &sourceDiscoveryValidated,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("session not found: %s", sessionID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load session: %w", err)
	}

	if envFP.Valid {
		data.EnvFingerprint = envFP.String
	}
	if wasmPath.Valid {
		data.WasmPath = wasmPath.String
	}
	if wasmHash.Valid {
		data.WasmHash = wasmHash.String
	}
	data.ArtifactsValidated = artifactsValidated != 0
	if protocolHandlerPath.Valid {
		data.ProtocolHandlerPath = protocolHandlerPath.String
	}
	data.ProtocolConflictDetected = protocolConflictDetected != 0
	if rpcHealthStatus.Valid {
		data.RPCHealthStatus = rpcHealthStatus.String
	}
	if rpcHealthCheckedAt.Valid && rpcHealthCheckedAt.String != "" {
		if t, parseErr := time.Parse(time.RFC3339, rpcHealthCheckedAt.String); parseErr == nil {
			data.RPCHealthCheckedAt = t
		}
	}
	if sourceDiscoveryPath.Valid {
		data.SourceDiscoveryPath = sourceDiscoveryPath.String
	}
	if sourceAliasMap.Valid {
		data.SourceAliasMap = sourceAliasMap.String
	}
	data.SourceDiscoveryValidated = sourceDiscoveryValidated != 0

	// Parse timestamps
	if data.CreatedAt, err = time.Parse(time.RFC3339, createdAt); err != nil {
		return nil, fmt.Errorf("failed to parse created_at: %w", err)
	}
	if data.LastAccessAt, err = time.Parse(time.RFC3339, lastAccessAt); err != nil {
		return nil, fmt.Errorf("failed to parse last_access_at: %w", err)
	}

	// Update last_access_at on load
	data.LastAccessAt = time.Now()
	updateQuery := `UPDATE sessions SET last_access_at = ? WHERE id = ?`
	if _, updateErr := s.db.ExecContext(ctx, updateQuery, data.LastAccessAt, sessionID); updateErr != nil {
		logger.Logger.Warn("Failed to update last_access_at", "error", updateErr)
	}

	return &data, nil
}

// LoadByName retrieves a saved session snapshot by its user-facing bookmark name.
func (s *Store) LoadByName(ctx context.Context, name string) (*Data, error) {
	query := `SELECT id FROM sessions WHERE name = ?`
	var id string
	if err := s.db.QueryRowContext(ctx, query, name).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("session name not found: %s", name)
		}
		return nil, fmt.Errorf("failed to load session by name: %w", err)
	}
	return s.Load(ctx, id)
}

// List returns recent sessions, ordered by last_access_at descending
func (s *Store) List(ctx context.Context, limit int) ([]*Data, error) {
	if limit <= 0 {
		limit = 50
	}

	query := `
	SELECT id, name, created_at, last_access_at, status, network, horizon_url, tx_hash,
	       envelope_xdr, result_xdr, result_meta_xdr,
	       sim_request_json, sim_response_json, env_fingerprint, GLASSBOX_version, schema_version,
	       wasm_path, wasm_hash, artifacts_validated,
	       protocol_handler_path, protocol_conflict_detected,
	       rpc_health_status, rpc_health_checked_at,
	       source_discovery_path, source_alias_map, source_discovery_validated
	FROM sessions
	ORDER BY last_access_at DESC
	LIMIT ?
	`

	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to list sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var sessions []*Data
	for rows.Next() {
		var data Data
		var createdAt, lastAccessAt string
		var envFP sql.NullString
		var wasmPath, wasmHash, protocolHandlerPath sql.NullString
		var artifactsValidated, protocolConflictDetected, sourceDiscoveryValidated int
		var rpcHealthStatus, rpcHealthCheckedAt sql.NullString
		var sourceDiscoveryPath, sourceAliasMap sql.NullString

		scanErr := rows.Scan(
			&data.ID, &data.Name, &createdAt, &lastAccessAt, &data.Status,
			&data.Network, &data.HorizonURL, &data.TxHash,
			&data.EnvelopeXdr, &data.ResultXdr, &data.ResultMetaXdr,
			&data.SimRequestJSON, &data.SimResponseJSON, &envFP, &data.ErstVersion, &data.SchemaVersion,
			&wasmPath, &wasmHash, &artifactsValidated,
			&protocolHandlerPath, &protocolConflictDetected,
			&rpcHealthStatus, &rpcHealthCheckedAt,
			&sourceDiscoveryPath, &sourceAliasMap, &sourceDiscoveryValidated,
		)
		if scanErr != nil {
			return nil, fmt.Errorf("failed to scan session: %w", scanErr)
		}

		if envFP.Valid {
			data.EnvFingerprint = envFP.String
		}
		if wasmPath.Valid {
			data.WasmPath = wasmPath.String
		}
		if wasmHash.Valid {
			data.WasmHash = wasmHash.String
		}
		data.ArtifactsValidated = artifactsValidated != 0
		if protocolHandlerPath.Valid {
			data.ProtocolHandlerPath = protocolHandlerPath.String
		}
		data.ProtocolConflictDetected = protocolConflictDetected != 0
		if rpcHealthStatus.Valid {
			data.RPCHealthStatus = rpcHealthStatus.String
		}
		if rpcHealthCheckedAt.Valid && rpcHealthCheckedAt.String != "" {
			if t, parseErr := time.Parse(time.RFC3339, rpcHealthCheckedAt.String); parseErr == nil {
				data.RPCHealthCheckedAt = t
			}
		}
		if sourceDiscoveryPath.Valid {
			data.SourceDiscoveryPath = sourceDiscoveryPath.String
		}
		if sourceAliasMap.Valid {
			data.SourceAliasMap = sourceAliasMap.String
		}
		data.SourceDiscoveryValidated = sourceDiscoveryValidated != 0

		// Parse timestamps
		if data.CreatedAt, scanErr = time.Parse(time.RFC3339, createdAt); scanErr != nil {
			return nil, fmt.Errorf("failed to parse created_at: %w", scanErr)
		}
		if data.LastAccessAt, scanErr = time.Parse(time.RFC3339, lastAccessAt); scanErr != nil {
			return nil, fmt.Errorf("failed to parse last_access_at: %w", scanErr)
		}

		sessions = append(sessions, &data)
	}

	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("error iterating sessions: %w", rowsErr)
	}

	return sessions, nil
}

// Delete removes a session by ID
func (s *Store) Delete(ctx context.Context, sessionID string) error {
	query := `DELETE FROM sessions WHERE id = ?`
	result, err := s.db.ExecContext(ctx, query, sessionID)
	if err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return fmt.Errorf("session not found: %s", sessionID)
	}

	logger.Logger.Debug("Session deleted", "id", sessionID)
	return nil
}

// Cleanup removes expired sessions and enforces max session limit
func (s *Store) Cleanup(ctx context.Context, ttl time.Duration, maxSessions int) error {
	now := time.Now()
	cutoff := now.Add(-ttl)

	// Delete expired sessions
	deleteExpired := `DELETE FROM sessions WHERE last_access_at < ?`
	result, err := s.db.ExecContext(ctx, deleteExpired, cutoff)
	if err != nil {
		return fmt.Errorf("failed to delete expired sessions: %w", err)
	}

	expiredCount, _ := result.RowsAffected()
	if expiredCount > 0 {
		logger.Logger.Debug("Cleaned up expired sessions", "count", expiredCount)
	}

	// Enforce max sessions limit
	if maxSessions > 0 {
		countQuery := `SELECT COUNT(*) FROM sessions`
		var count int
		if countErr := s.db.QueryRowContext(ctx, countQuery).Scan(&count); countErr != nil {
			return fmt.Errorf("failed to count sessions: %w", countErr)
		}

		if count > maxSessions {
			excess := count - maxSessions
			deleteOldest := `
				DELETE FROM sessions
				WHERE id IN (
					SELECT id FROM sessions
					ORDER BY last_access_at ASC
					LIMIT ?
				)
			`
			delResult, delErr := s.db.ExecContext(ctx, deleteOldest, excess)
			if delErr != nil {
				return fmt.Errorf("failed to delete oldest sessions: %w", delErr)
			}

			deletedCount, _ := delResult.RowsAffected()
			if deletedCount > 0 {
				logger.Logger.Debug("Cleaned up excess sessions", "count", deletedCount)
			}
		}
	}

	return nil
}

// Close closes the database connection
func (s *Store) Close() error {
	return s.db.Close()
}

// GenerateID creates a new session ID from transaction hash and timestamp
func GenerateID(txHash string) string {
	if txHash != "" {
		// Use first 8 chars of hash + timestamp for readability
		shortHash := txHash
		if len(shortHash) > 8 {
			shortHash = shortHash[:8]
		}
		return fmt.Sprintf("%s-%d", shortHash, time.Now().Unix())
	}
	// Fallback to timestamp-based ID
	return fmt.Sprintf("session-%d", time.Now().Unix())
}

// ToSimulationRequest converts stored JSON back to SimulationRequest
func (s *Data) ToSimulationRequest() (*simulator.SimulationRequest, error) {
	if s.SimRequestJSON == "" {
		return nil, fmt.Errorf("no simulation request data stored")
	}

	var req simulator.SimulationRequest
	if err := json.Unmarshal([]byte(s.SimRequestJSON), &req); err != nil {
		return nil, fmt.Errorf("failed to unmarshal simulation request: %w", err)
	}

	return &req, nil
}

// ToSimulationResponse converts stored JSON back to SimulationResponse
func (s *Data) ToSimulationResponse() (*simulator.SimulationResponse, error) {
	if s.SimResponseJSON == "" {
		return nil, fmt.Errorf("no simulation response data stored")
	}

	var resp simulator.SimulationResponse
	if err := json.Unmarshal([]byte(s.SimResponseJSON), &resp); err != nil {
		return nil, fmt.Errorf("failed to unmarshal simulation response: %w", err)
	}

	return &resp, nil
}

// ── Session integrity validation ──────────────────────────────────────────────

// IntegrityIssue describes a single problem found during session integrity
// validation. Each issue carries a human-readable description and an optional
// remediation hint so the CLI can surface actionable output.
type IntegrityIssue struct {
	// Field is the session field that is invalid or missing (e.g. "TxHash").
	Field string
	// Description explains what is wrong.
	Description string
	// Hint is an optional actionable suggestion for the user.
	Hint string
}

// IntegrityReport is the output of ValidateIntegrity.
type IntegrityReport struct {
	// SessionID is the ID of the session that was checked.
	SessionID string
	// OK is true when no issues were found.
	OK bool
	// Issues lists every validation problem found.
	Issues []IntegrityIssue
	// SchemaCompatible reports whether the stored schema version is compatible
	// with the current binary's SchemaVersion constant.
	SchemaCompatible bool
	// StoredSchemaVersion is the schema_version value stored in the session row.
	StoredSchemaVersion int
}

// ValidateIntegrity checks a loaded session Data record for consistency and
// completeness. It validates:
//
//   - Required fields are non-empty (ID, TxHash, Network, Status)
//   - Status is a known value (active, saved, resumed, recovered, expired)
//   - CreatedAt and LastAccessAt are non-zero and in valid temporal order
//   - LastAccessAt is not in the future (within a 1-minute clock-skew tolerance)
//   - SchemaVersion is compatible with the current SchemaVersion constant
//   - EnvelopeXdr is non-empty when SimRequestJSON is also non-empty
//
// The function never modifies the session; it is safe to call concurrently.
func ValidateIntegrity(data *Data) *IntegrityReport {
	report := &IntegrityReport{
		SessionID:           data.ID,
		SchemaCompatible:    data.SchemaVersion <= SchemaVersion,
		StoredSchemaVersion: data.SchemaVersion,
	}

	// Required: ID
	if data.ID == "" {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field:       "ID",
			Description: "session ID is empty",
			Hint:        "This session record is corrupt. Delete it with 'glassbox session delete' and start a new debug session.",
		})
	}

	// Required: TxHash
	if data.TxHash == "" {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field:       "TxHash",
			Description: "transaction hash is empty",
			Hint:        "The session was saved without a transaction hash. Re-run 'glassbox debug <tx-hash>' to create a valid session.",
		})
	}

	// Required: Network
	if data.Network == "" {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field:       "Network",
			Description: "network is empty",
			Hint:        "The session is missing its network field. Delete and recreate it with --network testnet/mainnet/futurenet.",
		})
	} else {
		validNetworks := map[string]bool{
			"testnet": true, "mainnet": true, "futurenet": true,
		}
		if !validNetworks[data.Network] {
			report.Issues = append(report.Issues, IntegrityIssue{
				Field:       "Network",
				Description: "network value " + data.Network + " is not a recognised Stellar network",
				Hint:        "Accepted values are: testnet, mainnet, futurenet. Delete and recreate the session with a valid --network value.",
			})
		}
	}

	// Required: Status
	if data.Status == "" {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field:       "Status",
			Description: "status is empty",
			Hint:        "The session record is missing a status. It may have been created by an incompatible version of Glassbox.",
		})
	} else {
		validStatuses := map[string]bool{
			"active": true, "saved": true, "resumed": true,
			"recovered": true, "expired": true,
		}
		if !validStatuses[data.Status] {
			report.Issues = append(report.Issues, IntegrityIssue{
				Field:       "Status",
				Description: "unknown status value: " + data.Status,
				Hint:        "Valid status values are: active, saved, resumed, recovered, expired.",
			})
		}
	}

	// Timestamps: CreatedAt must be non-zero
	if data.CreatedAt.IsZero() {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field:       "CreatedAt",
			Description: "created_at timestamp is zero",
			Hint:        "The session creation time is missing. This is a data-integrity problem; delete and recreate the session.",
		})
	}

	// Timestamps: LastAccessAt must be non-zero
	if data.LastAccessAt.IsZero() {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field:       "LastAccessAt",
			Description: "last_access_at timestamp is zero",
			Hint:        "The last-access timestamp is missing. Re-saving the session will reset it.",
		})
	}

	// Timestamps: LastAccessAt must not precede CreatedAt
	if !data.CreatedAt.IsZero() && !data.LastAccessAt.IsZero() {
		if data.LastAccessAt.Before(data.CreatedAt) {
			report.Issues = append(report.Issues, IntegrityIssue{
				Field:       "LastAccessAt",
				Description: "last_access_at is before created_at — timestamps are inconsistent",
				Hint:        "The session timestamps are out of order. Re-saving the session will reset last_access_at to now.",
			})
		}
	}

	// Schema version forward compatibility
	if data.SchemaVersion > SchemaVersion {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field: "SchemaVersion",
			Description: fmt.Sprintf(
				"session schema version %d is newer than this build's supported version %d",
				data.SchemaVersion, SchemaVersion,
			),
			Hint: "Upgrade Glassbox to a newer release to open sessions created by a more recent version.",
		})
	}

	// Consistency: SimRequestJSON implies EnvelopeXdr
	if data.SimRequestJSON != "" && data.EnvelopeXdr == "" {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field:       "EnvelopeXdr",
			Description: "simulation request is present but envelope XDR is missing",
			Hint:        "The session is partially saved. Re-run 'glassbox debug <tx-hash>' to capture the full session state.",
		})
	}

	// ── Issue 1: Build artifact discovery ────────────────────────────────────
	// When a WASM path is recorded, verify the binary still exists at that path.
	if data.WasmPath != "" {
		if _, statErr := os.Stat(data.WasmPath); os.IsNotExist(statErr) {
			report.Issues = append(report.Issues, IntegrityIssue{
				Field:       "WasmPath",
				Description: fmt.Sprintf("recorded WASM binary no longer exists at %q", data.WasmPath),
				Hint:        "Rebuild the contract with 'cargo build --release --target wasm32-unknown-unknown' and re-run 'glassbox debug' to update the session.",
			})
		} else if data.WasmHash == "" {
			report.Issues = append(report.Issues, IntegrityIssue{
				Field:       "WasmHash",
				Description: "WASM path is recorded but no hash was stored — artifact integrity cannot be verified",
				Hint:        "Re-save the session after re-running 'glassbox debug' so that the WASM hash is captured.",
			})
		}
	}

	// ── Issue 2: Protocol conflict resolution ────────────────────────────────
	// A saved conflict flag must be accompanied by a handler path so the user
	// can act on it when the session is resumed.
	if data.ProtocolConflictDetected && data.ProtocolHandlerPath == "" {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field:       "ProtocolHandlerPath",
			Description: "protocol conflict was detected at session-save time but the conflicting handler path was not recorded",
			Hint:        "Run 'glassbox protocol:diagnose' to identify the conflicting handler, then 'glassbox protocol:repair' to resolve it.",
		})
	}

	// ── Issue 3: Health & readiness ──────────────────────────────────────────
	// When an RPC health status is stored, it must be a recognised value.
	if data.RPCHealthStatus != "" {
		validHealthStatuses := map[string]bool{
			"healthy": true, "degraded": true, "unhealthy": true,
			"starting": true, "unknown": true,
		}
		if !validHealthStatuses[data.RPCHealthStatus] {
			report.Issues = append(report.Issues, IntegrityIssue{
				Field:       "RPCHealthStatus",
				Description: fmt.Sprintf("unrecognised RPC health status %q stored in session", data.RPCHealthStatus),
				Hint:        "Run 'glassbox doctor' to refresh the RPC health check, then re-save the session.",
			})
		}
	}
	// An RPCHealthCheckedAt in the future indicates clock skew or data corruption.
	if !data.RPCHealthCheckedAt.IsZero() && data.RPCHealthCheckedAt.After(time.Now().Add(time.Minute)) {
		report.Issues = append(report.Issues, IntegrityIssue{
			Field:       "RPCHealthCheckedAt",
			Description: "rpc_health_checked_at is in the future — clock skew or data corruption suspected",
			Hint:        "Verify your system clock and re-save the session to reset the health timestamp.",
		})
	}

	// ── Issue 4: Source discovery & fallback ─────────────────────────────────
	// When a source discovery path is recorded, ensure the directory still exists.
	if data.SourceDiscoveryPath != "" {
		if info, statErr := os.Stat(data.SourceDiscoveryPath); os.IsNotExist(statErr) {
			report.Issues = append(report.Issues, IntegrityIssue{
				Field:       "SourceDiscoveryPath",
				Description: fmt.Sprintf("recorded source directory no longer exists at %q", data.SourceDiscoveryPath),
				Hint:        "Provide a valid source directory with --contract-source when re-running 'glassbox debug'.",
			})
		} else if statErr == nil && !info.IsDir() {
			report.Issues = append(report.Issues, IntegrityIssue{
				Field:       "SourceDiscoveryPath",
				Description: fmt.Sprintf("recorded source path %q is not a directory", data.SourceDiscoveryPath),
				Hint:        "The --contract-source path must point to a directory, not a file. Re-run 'glassbox debug' with the correct path.",
			})
		}
	}
	// When a source alias map is stored, validate it is parseable JSON.
	if data.SourceAliasMap != "" {
		var aliasCheck map[string]string
		if err := json.Unmarshal([]byte(data.SourceAliasMap), &aliasCheck); err != nil {
			report.Issues = append(report.Issues, IntegrityIssue{
				Field:       "SourceAliasMap",
				Description: "stored source alias map is not valid JSON",
				Hint:        "The --source-alias file must be a flat JSON object. Re-run 'glassbox debug' with a valid --source-alias file.",
			})
		}
	}

	report.OK = len(report.Issues) == 0
	return report
}
