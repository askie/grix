package store

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/askie/grix/backend/internal/model"
	appstore "github.com/askie/grix/backend/internal/store"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BindingRecord struct {
	AgentID      int64
	SessionID    string
	ProviderKey  string
	BindingID    string
	Cwd          string
	Status       string
	WorkerStatus string
	Meta         map[string]any
}

func LoadBinding(ctx context.Context, agentID int64, sessionID string) (BindingRecord, bool, error) {
	if appstore.DB == nil || agentID <= 0 || strings.TrimSpace(sessionID) == "" {
		return BindingRecord{}, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var records []model.AgentSessionBinding
	err := appstore.DB.WithContext(ctx).
		Where("agent_id = ? AND session_id = ?", agentID, strings.TrimSpace(sessionID)).
		Limit(1).
		Find(&records).Error
	if err != nil {
		return BindingRecord{}, false, err
	}
	if len(records) == 0 {
		return BindingRecord{}, false, nil
	}
	record := records[0]
	out := BindingRecord{
		AgentID:      record.AgentID,
		SessionID:    record.SessionID,
		ProviderKey:  strings.TrimSpace(record.ProviderKey),
		BindingID:    strings.TrimSpace(record.BindingID),
		Cwd:          strings.TrimSpace(record.Cwd),
		Status:       strings.TrimSpace(record.Status),
		WorkerStatus: strings.TrimSpace(record.WorkerStatus),
	}
	if len(record.MetaJSON) > 0 {
		_ = json.Unmarshal(record.MetaJSON, &out.Meta)
	}
	return out, true, nil
}

// ListSyncableBindingsBySession returns every binding of the session that
// carries a provider-native session identity, regardless of binding status.
// History import must not depend on the status string: toolbar local-action
// results overwrite it with arbitrary outcomes ("opened", "model_set", ...),
// which used to silently stop an in-flight import. The actual import gate is
// the agentsync state row, not the binding status.
func ListSyncableBindingsBySession(ctx context.Context, sessionID string) ([]BindingRecord, error) {
	if appstore.DB == nil || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var records []model.AgentSessionBinding
	if err := appstore.DB.WithContext(ctx).
		Where("session_id = ?", strings.TrimSpace(sessionID)).
		Order("agent_id ASC").
		Find(&records).Error; err != nil {
		return nil, err
	}
	out := make([]BindingRecord, 0, len(records))
	for _, record := range records {
		binding := bindingRecordFromModel(record)
		if binding.BindingID == "" || binding.ProviderKey == "" {
			continue
		}
		out = append(out, binding)
	}
	return out, nil
}

func LoadBindingByProvider(ctx context.Context, agentID int64, providerKey string, bindingID string) (BindingRecord, bool, error) {
	if appstore.DB == nil || agentID <= 0 || strings.TrimSpace(providerKey) == "" || strings.TrimSpace(bindingID) == "" {
		return BindingRecord{}, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var records []model.AgentSessionBinding
	err := appstore.DB.WithContext(ctx).
		Where("agent_id = ? AND provider_key = ? AND binding_id = ? AND status <> ?", agentID, strings.TrimSpace(providerKey), strings.TrimSpace(bindingID), "deleted").
		Order("updated_at DESC").
		Limit(1).
		Find(&records).Error
	if err != nil {
		return BindingRecord{}, false, err
	}
	if len(records) == 0 {
		return BindingRecord{}, false, nil
	}
	return bindingRecordFromModel(records[0]), true, nil
}

func bindingRecordFromModel(record model.AgentSessionBinding) BindingRecord {
	out := BindingRecord{
		AgentID:      record.AgentID,
		SessionID:    record.SessionID,
		ProviderKey:  strings.TrimSpace(record.ProviderKey),
		BindingID:    strings.TrimSpace(record.BindingID),
		Cwd:          strings.TrimSpace(record.Cwd),
		Status:       strings.TrimSpace(record.Status),
		WorkerStatus: strings.TrimSpace(record.WorkerStatus),
	}
	if len(record.MetaJSON) > 0 {
		_ = json.Unmarshal(record.MetaJSON, &out.Meta)
	}
	return out
}

func UpsertBinding(ctx context.Context, record BindingRecord) error {
	if appstore.DB == nil || record.AgentID <= 0 || strings.TrimSpace(record.SessionID) == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	meta := record.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	dbRecord := model.AgentSessionBinding{
		AgentID:      record.AgentID,
		SessionID:    strings.TrimSpace(record.SessionID),
		ProviderKey:  strings.TrimSpace(record.ProviderKey),
		BindingID:    strings.TrimSpace(record.BindingID),
		Cwd:          strings.TrimSpace(record.Cwd),
		Status:       strings.TrimSpace(record.Status),
		WorkerStatus: strings.TrimSpace(record.WorkerStatus),
		MetaJSON:     metaJSON,
	}
	return appstore.DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "agent_id"}, {Name: "session_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"provider_key",
			"binding_id",
			"cwd",
			"status",
			"worker_status",
			"meta_json",
			"updated_at",
		}),
	}).Create(&dbRecord).Error
}

// FinishPendingBinding resolves an app-initiated open only if the connector has
// not already published a ready card, unbound, or changed the session.
func FinishPendingBinding(ctx context.Context, record BindingRecord) (bool, error) {
	if appstore.DB == nil || record.AgentID <= 0 || record.SessionID == "" {
		return false, nil
	}
	data, err := json.Marshal(record.Meta)
	if err != nil {
		return false, err
	}
	res := appstore.DB.WithContext(ctx).Model(&model.AgentSessionBinding{}).
		Where("agent_id = ? AND session_id = ? AND provider_key = ? AND status = ? AND worker_status = ?",
			record.AgentID, record.SessionID, record.ProviderKey, "pending", "pending").
		Select("binding_id", "cwd", "status", "worker_status", "meta_json", "updated_at").
		Updates(model.AgentSessionBinding{
			BindingID: record.BindingID, Cwd: record.Cwd, Status: record.Status,
			WorkerStatus: record.WorkerStatus, MetaJSON: data,
		})
	return res.RowsAffected > 0, res.Error
}

// ReserveACPImport keeps an existing import intact on retry. The same direct
// chat can be reused after unbind, so carry the retired generation forward.
func ReserveACPImport(ctx context.Context, pending BindingRecord) (bool, error) {
	return changeACPImport(ctx, pending.AgentID, pending.SessionID, true, func(row *BindingRecord) bool {
		if row.Status == "deleted" || pending.ProviderKey != "acp" || pending.BindingID == "" || pending.Cwd == "" {
			return false
		}
		if row.Cwd != "" {
			if row.Cwd != pending.Cwd || row.BindingID != pending.BindingID {
				return false
			}
			if row.Status != "failed" {
				return true
			}
		}
		if pending.Meta == nil {
			pending.Meta = map[string]any{}
		}
		if retired, _ := row.Meta["retired_cli_binding_id"].(string); retired != "" {
			pending.Meta["retired_cli_binding_id"] = retired
		}
		pending.Meta["requires_cli_binding_id"] = true
		*row = pending
		return true
	})
}

// UpdateACPImport serializes the ready card and the app's open acknowledgement.
// A late writer must never recreate an unbound row or replace a newer generation.
func UpdateACPImport(ctx context.Context, agentID int64, sessionID string, change func(*BindingRecord) bool) (bool, error) {
	return changeACPImport(ctx, agentID, sessionID, false, change)
}

func changeACPImport(ctx context.Context, agentID int64, sessionID string, reserve bool, change func(*BindingRecord) bool) (bool, error) {
	if appstore.DB == nil {
		return false, nil
	}
	applied := false
	err := appstore.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if reserve {
			initial := model.AgentSessionBinding{AgentID: agentID, SessionID: sessionID, ProviderKey: "acp"}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
				return err
			}
		}
		var row model.AgentSessionBinding
		result := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("agent_id = ? AND session_id = ? AND provider_key = ?", agentID, sessionID, "acp").Limit(1).Find(&row)
		if result.Error != nil || result.RowsAffected != 1 {
			return result.Error
		}
		record := bindingRecordFromModel(row)
		if !reserve && (record.Status == "deleted" || record.Status == "unbound" || record.Cwd == "") || !change(&record) {
			return nil
		}
		data, err := json.Marshal(record.Meta)
		if err != nil {
			return err
		}
		applied = true
		return tx.Model(&row).Updates(map[string]any{
			"status": record.Status, "worker_status": record.WorkerStatus,
			"meta_json": datatypes.JSON(data), "cwd": record.Cwd, "binding_id": record.BindingID,
		}).Error
	})
	return applied && err == nil, err
}
