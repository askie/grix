package service

import (
	"time"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/syncstream"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SessionResetHistory hides a session's history for one user using the same
// cutoff, tombstone event, and sync notification as the WebSocket delete flow.
func SessionResetHistory(userID int64, sessionID string, deletedAtMs int64, commandID string) (bool, int64, error) {
	now := time.Now()
	if deletedAtMs <= 0 {
		deletedAtMs = now.UnixMilli()
	}
	// Never trust future client clocks for cutoff.
	if deletedAtMs > now.UnixMilli() {
		deletedAtMs = now.UnixMilli()
	}
	deletedBefore := time.UnixMilli(deletedAtMs)

	changed := false
	err := store.DB.Transaction(func(tx *gorm.DB) error {
		claimed, err := syncstream.ClaimCommandTx(tx, userID, "session.history_reset", commandID, map[string]any{"session_id": sessionID, "deleted_at": deletedAtMs})
		if err != nil {
			return err
		}
		if !claimed {
			return nil
		}
		row := model.SessionHistoryReset{
			SessionID:     sessionID,
			UserID:        userID,
			DeletedBefore: deletedBefore,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		result := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "session_id"}, {Name: "user_id"}},
			DoUpdates: clause.Assignments(map[string]any{
				"deleted_before": deletedBefore.UTC(),
				"updated_at":     now.UTC(),
				"state_version":  gorm.Expr("session_history_resets.state_version + 1"),
			}),
			Where: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "session_history_resets.deleted_before < EXCLUDED.deleted_before"}}},
		}).Create(&row)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		changed = true
		if err := tx.Model(&model.Session{}).Where("session_id = ?", sessionID).
			Updates(map[string]any{"updated_at": now.UTC(), "state_version": gorm.Expr("state_version + 1")}).Error; err != nil {
			return err
		}
		var currentSession model.Session
		if err := tx.First(&currentSession, "session_id = ?", sessionID).Error; err != nil {
			return err
		}
		var currentReset model.SessionHistoryReset
		if err := tx.First(&currentReset, "session_id = ? AND user_id = ?", sessionID, userID).Error; err != nil {
			return err
		}
		_, err = syncstream.AppendTx(tx, []syncstream.Event{{UserID: userID, Kind: "session.remove", EntityType: "session", EntityID: sessionID, EntityVersion: currentSession.StateVersion, Tombstone: true, CommandID: commandID, Payload: map[string]any{"session": currentSession, "reason": "history_reset", "deleted_at": currentReset.DeletedBefore.UnixMilli(), "state_version": currentReset.StateVersion}}})
		return err
	})
	if err != nil {
		return false, deletedAtMs, err
	}
	if changed {
		notifySyncV2Dirty(userID)
	}
	return changed, deletedAtMs, nil
}
