// Copyright 2026 Glassbox Users
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dotandev/glassbox/internal/errors"
	"github.com/dotandev/glassbox/internal/session"
	"github.com/spf13/cobra"
)

var (
	sessionIDFlag          string
	sessionNameFlag        string
	sessionPinEndpointFlag string
)

// currentData holds the active session context from debug command
var currentData *session.Data

// SetCurrentSession stores the active session for later saving
func SetCurrentSession(data *session.Data) {
	currentData = data
}

// GetCurrentSession returns the active session if any
func GetCurrentSession() *session.Data {
	return currentData
}

var sessionCmd = &cobra.Command{
	Use:     "session",
	GroupID: "management",
	Short:   "Manage debugging sessions",
	Long: `Save, resume, and manage debugging sessions to preserve state across CLI invocations.

Sessions store complete transaction data, simulation results, and analysis context,
allowing you to:
  • Resume debugging work later
  • Share debugging context with team members
  • Build a history of investigated transactions
  • Analyze patterns across multiple sessions

Available subcommands:
  save    - Save current session to disk
  resume  - Restore a saved session
  list    - View all saved sessions
  delete  - Remove a saved session`,
	Example: `  # Save current debug session
  Glassbox session save

  # List all sessions
  Glassbox session list

  # Resume a specific session
  Glassbox session resume <session-id>

  # Save and load a named bookmark
  Glassbox session save --name payroll-bug
  Glassbox session load payroll-bug

  # Delete a session
  Glassbox session delete <session-id>`,
}

var sessionSaveCmd = &cobra.Command{
	Use:   "save",
	Short: "Save the current debugging session",
	Long: `Save the current debug session state to disk for later resumption.

You must run 'Glassbox debug <tx-hash>' first to create an active session.
The session ID can be auto-generated or specified with --id flag.`,
	Example: `  # Save with auto-generated ID
  Glassbox session save

  # Save with custom ID
  Glassbox session save --id my-debug-session

  # Save a named bookmark
  Glassbox session save --name payroll-bug`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()

		// Check if we have an active session
		data := GetCurrentSession()
		if data == nil {
			return errors.WrapSimulationLogicError("no active session to save. Run 'Glassbox debug <tx-hash>' first")
		}

		// Generate or use provided ID
		if sessionIDFlag != "" {
			data.ID = sessionIDFlag
		} else if data.ID == "" {
			data.ID = session.GenerateID(data.TxHash)
		}
		if sessionNameFlag != "" {
			data.Name = strings.TrimSpace(sessionNameFlag)
		}

		if sessionPinEndpointFlag != "" {
			data.PinnedEndpoint = sessionPinEndpointFlag
		}

		data.Status = "saved"
		data.LastAccessAt = time.Now()

		// Open session store
		store, err := session.NewStore()
		if err != nil {
			return errors.WrapValidationError(fmt.Sprintf("failed to open session store: %v", err))
		}
		defer store.Close()

		// Run cleanup before save
		err = store.Cleanup(ctx, session.DefaultTTL, session.DefaultMaxSessions)
		if err != nil {
			// Log but don't fail on cleanup errors
			fmt.Fprintf(os.Stderr, "Warning: cleanup failed: %v\n", err)
		}

		// Save session
		if err := store.Save(ctx, data); err != nil {
			return errors.WrapValidationError(fmt.Sprintf("failed to save session: %v", err))
		}

		fmt.Printf("Session saved: %s\n", data.ID)
		if data.Name != "" {
			fmt.Printf("  Name: %s\n", data.Name)
		}
		fmt.Printf("  Transaction: %s\n", data.TxHash)
		fmt.Printf("  Network: %s\n", data.Network)
		fmt.Printf("  Created: %s\n", data.CreatedAt.Format(time.RFC3339))

		return nil
	},
}

var sessionResumeCmd = &cobra.Command{
	Use:     "resume <session-id-or-name>",
	Aliases: []string{"load"},
	Short:   "Restore a saved debugging session",
	Long: `Resume a previously saved debug session by ID. This restores all transaction data,
simulation results, and analysis context from the saved session.

The command runs an integrity check on the loaded session before making it
active. Any data-consistency problems are reported with actionable hints so you
know exactly what to fix before continuing.

Use 'Glassbox session list' to see available session IDs and names.`,
	Example: `  # Resume a session
  Glassbox session resume abc123

  # Load by bookmark name
  Glassbox session load payroll-bug

  # List available sessions first
  Glassbox session list
  Glassbox session resume <session-id-or-name>`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		sessionID := args[0]

		// Validate the session ID argument is non-empty.
		if strings.TrimSpace(sessionID) == "" {
			return errors.WrapValidationError(
				"session ID is required\n" +
					"Usage: glassbox session resume <session-id-or-name>\n" +
					"Run 'glassbox session list' to see available sessions",
			)
		}

		// Open session store
		store, err := session.NewStore()
		if err != nil {
			return errors.WrapValidationError(fmt.Sprintf(
				"failed to open session store: %v\n"+
					"Hint: ensure ~/.Glassbox/ is writable and not corrupted", err))
		}
		defer store.Close()

		// Run cleanup (best-effort — don't fail resume on cleanup errors).
		if cleanErr := store.Cleanup(ctx, session.DefaultTTL, session.DefaultMaxSessions); cleanErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: session cleanup failed: %v\n", cleanErr)
		}

		// Resolve session by exact ID, partial ID prefix, tx hash, or fuzzy match.
		data, resolveErr := resolveSessionInput(ctx, store, sessionID)
		if resolveErr != nil {
			return fmt.Errorf(
				"session %q not found: %w\n"+
					"Hint: run 'glassbox session list' to see all available sessions",
				sessionID, resolveErr,
			)
		}

		// ── Integrity check ───────────────────────────────────────────────────
		// Run before making the session active so corrupt sessions never become
		// the current session and cause confusing downstream failures.
		report := session.ValidateIntegrity(data)
		if !report.OK {
			fmt.Fprintf(os.Stderr, "\nSession integrity check FAILED for %s:\n", data.ID)
			for i, issue := range report.Issues {
				fmt.Fprintf(os.Stderr, "  %d. [%s] %s\n", i+1, issue.Field, issue.Description)
				if issue.Hint != "" {
					fmt.Fprintf(os.Stderr, "     Hint: %s\n", issue.Hint)
				}
			}
			fmt.Fprintf(os.Stderr, "\nThis session cannot be resumed safely.\n")
			fmt.Fprintf(os.Stderr, "To remove it:  glassbox session delete %s\n", data.ID)
			fmt.Fprintf(os.Stderr, "To re-debug:   glassbox debug %s --network %s\n",
				data.TxHash, data.Network)
			return fmt.Errorf("session %s failed integrity validation (%d issue(s))", data.ID, len(report.Issues))
		}

		// Schema forward-compatibility check (also validated by ValidateIntegrity,
		// but we surface a cleaner error with upgrade guidance here).
		if !report.SchemaCompatible {
			return errors.WrapProtocolUnsupported(uint32(report.StoredSchemaVersion))
		}

		// Update status and make it current.
		data.Status = "resumed"
		SetCurrentSession(data)

		// Display session info
		fmt.Printf("Session resumed: %s\n", data.ID)
		if data.Name != "" {
			fmt.Printf("  Name: %s\n", data.Name)
		}
		fmt.Printf("  Transaction: %s\n", data.TxHash)
		fmt.Printf("  Network: %s\n", data.Network)
		if data.PinnedEndpoint != "" {
			fmt.Printf("  Pinned endpoint: %s\n", data.PinnedEndpoint)
		}
		fmt.Printf("  Created: %s\n", data.CreatedAt.Format(time.RFC3339))
		fmt.Printf("  Last accessed: %s\n", data.LastAccessAt.Format(time.RFC3339))

		// Show transaction envelope info
		if data.EnvelopeXdr != "" {
			fmt.Printf("\nTransaction Envelope:\n")
			fmt.Printf("  Size: %d bytes\n", len(data.EnvelopeXdr))
		}

		// ── Build artifact info ───────────────────────────────────────────────
		if data.WasmPath != "" {
			fmt.Printf("\nBuild Artifact:\n")
			fmt.Printf("  WASM path: %s\n", data.WasmPath)
			if data.WasmHash != "" {
				fmt.Printf("  WASM hash: %s\n", data.WasmHash)
			}
			if data.ArtifactsValidated {
				fmt.Printf("  Artifacts validated: yes\n")
			} else {
				fmt.Fprintf(os.Stderr, "  Warning: build artifacts were not validated when this session was saved.\n")
			}
		}

		// ── Protocol handler info ─────────────────────────────────────────────
		if data.ProtocolConflictDetected {
			fmt.Fprintf(os.Stderr,
				"\nWarning: a protocol handler conflict was recorded when this session was saved.\n"+
					"  Conflicting handler: %s\n"+
					"  Run 'glassbox protocol:diagnose' to check the current state.\n"+
					"  Run 'glassbox protocol:repair' to resolve the conflict.\n",
				data.ProtocolHandlerPath)
		}

		// ── RPC health info ───────────────────────────────────────────────────
		if data.RPCHealthStatus != "" {
			fmt.Printf("\nRPC Health (at save time):\n")
			fmt.Printf("  Status: %s\n", data.RPCHealthStatus)
			if !data.RPCHealthCheckedAt.IsZero() {
				fmt.Printf("  Checked at: %s\n", data.RPCHealthCheckedAt.Format(time.RFC3339))
			}
			if data.RPCHealthStatus != "healthy" {
				fmt.Fprintf(os.Stderr,
					"  Warning: RPC endpoint was not fully healthy when this session was saved (%s).\n"+
						"  Run 'glassbox doctor' to check the current RPC status.\n",
					data.RPCHealthStatus)
			}
		}

		// ── Source discovery info ─────────────────────────────────────────────
		if data.SourceDiscoveryPath != "" {
			fmt.Printf("\nSource Discovery:\n")
			fmt.Printf("  Path: %s\n", data.SourceDiscoveryPath)
			if data.SourceDiscoveryValidated {
				fmt.Printf("  Validated: yes\n")
			}
		}

		// Show simulation results if available
		if data.SimResponseJSON != "" {
			resp, simErr := data.ToSimulationResponse()
			if simErr == nil {
				fmt.Printf("\nSimulation Results:\n")
				fmt.Printf("  Status: %s\n", resp.Status)
				if resp.Error != "" {
					fmt.Printf("  Error: %s\n", resp.Error)
				}
				if len(resp.Events) > 0 {
					fmt.Printf("  Events: %d\n", len(resp.Events))
				}
				if len(resp.Logs) > 0 {
					fmt.Printf("  Logs: %d\n", len(resp.Logs))
				}
			} else {
				fmt.Fprintf(os.Stderr, "Warning: simulation response data is unreadable: %v\n", simErr)
				fmt.Fprintf(os.Stderr, "Hint: re-run 'glassbox debug %s --network %s' to regenerate it.\n",
					data.TxHash, data.Network)
			}
		}

		// Show persisted viewer state if any (best-effort).
		if uiStore, uiErr := session.NewUIStateStore(); uiErr == nil {
			defer uiStore.Close()
			if sections, secErr := uiStore.LoadSectionState(ctx, data.TxHash); secErr == nil && len(sections) > 0 {
				fmt.Printf("\nViewer state: [%s]\n", strings.Join(sections, ", "))
			}
			if queries, qErr := uiStore.RecentSearches(ctx, 5); qErr == nil && len(queries) > 0 {
				fmt.Printf("Recent searches: %s\n", strings.Join(queries, ", "))
			}
		}

		return nil
	},
}

var sessionListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all saved debugging sessions",
	Long: `List all saved debug sessions, ordered by most recently accessed.

Displays session ID, network, last access time, and transaction hash.`,
	Example: `  # List all sessions
  Glassbox session list`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()

		// Open session store
		store, err := session.NewStore()
		if err != nil {
			return errors.WrapValidationError(fmt.Sprintf("failed to open session store: %v", err))
		}
		defer store.Close()

		// Run cleanup
		err = store.Cleanup(ctx, session.DefaultTTL, session.DefaultMaxSessions)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: session cleanup failed: %v\n", err)
		}

		// List sessions
		sessions, err := store.List(ctx, 50)
		if err != nil {
			return errors.WrapValidationError(fmt.Sprintf("failed to list sessions: %v", err))
		}

		if len(sessions) == 0 {
			fmt.Println("No saved sessions found.")
			return nil
		}

		fmt.Printf("Saved sessions (%d):\n\n", len(sessions))
		fmt.Printf("%-20s %-20s %-12s %-20s %-66s\n", "ID", "Name", "Network", "Last Accessed", "Transaction Hash")
		fmt.Println("--------------------------------------------------------------------------------")

		for _, s := range sessions {
			lastAccess := s.LastAccessAt.Format("2006-01-02 15:04")
			txHash := s.TxHash
			if len(txHash) > 64 {
				txHash = txHash[:64] + "..."
			}
			name := s.Name
			if name == "" {
				name = "-"
			}
			fmt.Printf("%-20s %-20s %-12s %-20s %-66s\n", s.ID, name, s.Network, lastAccess, txHash)
		}

		return nil
	},
}

var sessionDeleteCmd = &cobra.Command{
	Use:   "delete <session-id>",
	Short: "Remove a saved debugging session",
	Long: `Delete a saved debug session by ID. This action cannot be undone.

Use 'Glassbox session list' to see available sessions.`,
	Example: `  # Delete a specific session
  Glassbox session delete abc123`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		sessionID := args[0]

		// Open session store
		store, err := session.NewStore()
		if err != nil {
			return errors.WrapValidationError(fmt.Sprintf("failed to open session store: %v", err))
		}
		defer store.Close()

		// Resolve to a valid session ID before deleting
		resolved, resolveErr := resolveSessionInput(ctx, store, sessionID)
		if resolveErr != nil {
			return resolveErr
		}

		if err := store.Delete(ctx, resolved.ID); err != nil {
			return errors.WrapValidationError(fmt.Sprintf("failed to delete session '%s': %v", resolved.ID, err))
		}

		fmt.Printf("Session deleted: %s\n", resolved.ID)
		return nil
	},
}

var sessionRecoverCmd = &cobra.Command{
	Use:   "recover",
	Short: "Restore a session interrupted by an unexpected process termination",
	Long: `Check for an orphaned session checkpoint left by a previous Glassbox process
that terminated unexpectedly (crash, SIGKILL, power loss).

If a recoverable checkpoint is found, the session is validated for integrity and
then restored. Any issues found during validation are reported with actionable
hints. The checkpoint is removed after a successful recovery.

If the checkpoint references a session that was never flushed to the store (the
process crashed before saving), the stale checkpoint is cleared and guidance is
printed so you know how to re-run the debug command.`,
	Example: `  # Check for and restore an orphaned session
  glassbox session recover`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()

		cp, err := session.LoadCheckpoint()
		if err != nil {
			// Surface a clear error when the checkpoint file exists but is malformed.
			return fmt.Errorf(
				"failed to read crash-recovery checkpoint: %w\n"+
					"Hint: the checkpoint file (~/.Glassbox/active_session.json) may be corrupt.\n"+
					"      Delete it manually to clear the error, then run 'glassbox debug' again.",
				err,
			)
		}
		if cp == nil {
			fmt.Println("No crash-recovery checkpoint found. Nothing to recover.")
			return nil
		}

		// Validate checkpoint fields before trusting them.
		var cpIssues []string
		if cp.SessionID == "" {
			cpIssues = append(cpIssues, "checkpoint is missing the session ID")
		}
		if cp.TxHash == "" {
			cpIssues = append(cpIssues, "checkpoint is missing the transaction hash")
		}
		if cp.Network == "" {
			cpIssues = append(cpIssues, "checkpoint is missing the network")
		}
		if cp.StartedAt.IsZero() {
			cpIssues = append(cpIssues, "checkpoint has a zero started_at timestamp")
		}
		if cp.PID <= 0 {
			cpIssues = append(cpIssues, fmt.Sprintf("checkpoint has an invalid PID: %d", cp.PID))
		}
		if len(cpIssues) > 0 {
			fmt.Fprintf(os.Stderr, "Checkpoint validation failed (%d issue(s)):\n", len(cpIssues))
			for i, issue := range cpIssues {
				fmt.Fprintf(os.Stderr, "  %d. %s\n", i+1, issue)
			}
			fmt.Fprintf(os.Stderr, "\nClearing corrupt checkpoint.\n")
			fmt.Fprintf(os.Stderr, "Hint: re-run 'glassbox debug <tx-hash>' to start a fresh session.\n")
			if clearErr := session.ClearCheckpoint(); clearErr != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to clear checkpoint: %v\n", clearErr)
			}
			return fmt.Errorf("checkpoint is corrupt and cannot be recovered (%d issue(s))", len(cpIssues))
		}

		// Liveness probe: the process must be gone before we can take over the session.
		if !cp.IsOrphaned() {
			fmt.Fprintf(os.Stderr,
				"Checkpoint found but the owning process (PID %d) is still running.\n"+
					"Hint: use 'glassbox session list' to view active sessions,\n"+
					"      or wait for that process to exit before recovering.\n",
				cp.PID)
			return fmt.Errorf(
				"process PID %d is still alive — session %s cannot be recovered yet",
				cp.PID, cp.SessionID,
			)
		}

		fmt.Printf("Orphaned session checkpoint detected (PID %d no longer running).\n", cp.PID)
		fmt.Printf("  Session : %s\n", cp.SessionID)
		fmt.Printf("  Tx Hash : %s\n", cp.TxHash)
		fmt.Printf("  Network : %s\n", cp.Network)
		fmt.Printf("  Started : %s\n", cp.StartedAt.Format(time.RFC3339))
		fmt.Println()

		// Attempt to load the session from the store.
		store, storeErr := session.NewStore()
		if storeErr != nil {
			return errors.WrapValidationError(fmt.Sprintf(
				"failed to open session store: %v\n"+
					"Hint: ensure ~/.Glassbox/ is writable and not corrupted", storeErr))
		}
		defer store.Close()

		data, loadErr := store.Load(ctx, cp.SessionID)
		if loadErr != nil {
			// Checkpoint exists but the session was never flushed to the store
			// (process crashed before the first save).
			fmt.Fprintf(os.Stderr,
				"Warning: session %s not found in the store (%v).\n"+
					"This means the process crashed before saving any session data.\n",
				cp.SessionID, loadErr)
			fmt.Fprintf(os.Stderr, "Clearing stale checkpoint.\n")
			fmt.Fprintf(os.Stderr,
				"Hint: to re-debug, run: glassbox debug %s --network %s\n",
				cp.TxHash, cp.Network)
			if clearErr := session.ClearCheckpoint(); clearErr != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to clear checkpoint: %v\n", clearErr)
			}
			return nil
		}

		// Integrity check on the loaded session data before making it active.
		report := session.ValidateIntegrity(data)
		if !report.OK {
			fmt.Fprintf(os.Stderr, "\nSession integrity check FAILED for %s:\n", data.ID)
			for i, issue := range report.Issues {
				fmt.Fprintf(os.Stderr, "  %d. [%s] %s\n", i+1, issue.Field, issue.Description)
				if issue.Hint != "" {
					fmt.Fprintf(os.Stderr, "     Hint: %s\n", issue.Hint)
				}
			}
			fmt.Fprintf(os.Stderr, "\nThe session exists in the store but has data integrity problems.\n")
			fmt.Fprintf(os.Stderr, "To remove it:  glassbox session delete %s\n", data.ID)
			fmt.Fprintf(os.Stderr, "To re-debug:   glassbox debug %s --network %s\n",
				cp.TxHash, cp.Network)
			// Clear the orphaned checkpoint even for a corrupt session so
			// subsequent invocations don't keep hitting the same error.
			_ = session.ClearCheckpoint()
			return fmt.Errorf(
				"recovered session %s failed integrity validation (%d issue(s)) — checkpoint cleared",
				data.ID, len(report.Issues),
			)
		}

		data.Status = "recovered"
		data.LastAccessAt = time.Now()
		if saveErr := store.Save(ctx, data); saveErr != nil {
			return errors.WrapValidationError(fmt.Sprintf(
				"failed to update recovered session: %v", saveErr))
		}

		SetCurrentSession(data)

		// Remove the checkpoint now that the session is safely restored.
		if clearErr := session.ClearCheckpoint(); clearErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to clear checkpoint: %v\n", clearErr)
		}

		fmt.Printf("Session recovered: %s\n", data.ID)
		fmt.Println("Use 'glassbox session resume <id>' to re-enter the session,")
		fmt.Println("or 'glassbox session list' to view all sessions.")
		return nil
	},
}

func init() {
	sessionSaveCmd.Flags().StringVar(&sessionIDFlag, "id", "", "Custom session ID (default: auto-generated)")
	sessionSaveCmd.Flags().StringVar(&sessionNameFlag, "name", "", "Bookmark name for this session snapshot")
	sessionSaveCmd.Flags().StringVar(&sessionPinEndpointFlag, "pin-endpoint", "", "Pin an RPC endpoint URL with this session")

	sessionCmd.AddCommand(sessionSaveCmd)
	sessionCmd.AddCommand(sessionResumeCmd)
	sessionCmd.AddCommand(sessionListCmd)
	sessionCmd.AddCommand(sessionDeleteCmd)
	sessionCmd.AddCommand(sessionRecoverCmd)

	rootCmd.AddCommand(sessionCmd)
}
