package agentsync

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/store"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CLIPageCheckpoint belongs to one workspace generation. Persist it in the
// same transaction as the messages, including the terminal one-shot import.
type CLIPageCheckpoint struct {
	Generation string
	NextCursor string
	More       bool
}

func cliSyncRow(db *gorm.DB, ident SyncIdentity, cursor string) *gorm.DB {
	return db.Model(&model.AgentSessionSyncState{}).
		Where("agent_id = ? AND owner_id = ? AND session_id = ? AND provider_key = ? AND binding_id = ?",
			ident.AgentID, ident.OwnerID, ident.SessionID, ident.ProviderKey, ident.BindingID).
		Where("cursor = ? AND status <> ?", cursor, model.AgentSessionSyncStatusCompleted)
}

func BeginCLIPage(ctx context.Context, ident SyncIdentity, cursor string) error {
	if err := validateIdentity(ident); err != nil {
		return err
	}
	result := cliSyncRow(store.DB.WithContext(ctx), ident, cursor).Updates(map[string]any{
		"sync_run_id": ident.SyncRunID, "status": model.AgentSessionSyncStatusRunning,
		"started_at": time.Now().UTC(), "last_error": "",
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("CLI import cursor changed")
	}
	return nil
}

func FailCLIPage(ctx context.Context, ident SyncIdentity, cursor string, cause error) error {
	msg := []rune(cause.Error())
	if len(msg) > 1024 {
		msg = msg[:1024]
	}
	return cliSyncRow(store.DB.WithContext(ctx), ident, cursor).
		Where("sync_run_id = ? AND status = ?", ident.SyncRunID, model.AgentSessionSyncStatusRunning).
		Updates(map[string]any{"status": model.AgentSessionSyncStatusFailed, "last_error": string(msg)}).Error
}

func validateCLIBinding(tx *gorm.DB, p ImportPageParams) error {
	var binding model.AgentSessionBinding
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("agent_id = ? AND session_id = ? AND provider_key = ? AND binding_id = ?", p.AgentID, p.SessionID, p.ProviderKey, p.BindingID).
		First(&binding).Error; err != nil {
		return err
	}
	var meta struct {
		Generation string `json:"cli_binding_id"`
	}
	if strings.TrimSpace(binding.Cwd) == "" || json.Unmarshal(binding.MetaJSON, &meta) != nil || meta.Generation != p.CLI.Generation {
		return errors.New("CLI workspace changed during import")
	}
	return nil
}

func commitCLIPage(tx *gorm.DB, p ImportPageParams, imported int) error {
	now := time.Now().UTC()
	updates := map[string]any{
		"cursor": p.CLI.NextCursor, "imported": gorm.Expr("imported + ?", imported),
		"status": model.AgentSessionSyncStatusPartial, "last_synced_at": now,
	}
	if !p.CLI.More {
		updates["status"] = model.AgentSessionSyncStatusCompleted
		updates["completed_at"] = now
	}
	result := cliSyncRow(tx, p.SyncIdentity, p.Cursor).
		Where("sync_run_id = ? AND status = ?", p.SyncRunID, model.AgentSessionSyncStatusRunning).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("CLI import superseded")
	}
	return nil
}
