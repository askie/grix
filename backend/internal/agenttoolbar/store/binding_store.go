package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	if record.Status == "pending" && record.WorkerStatus == "pending" && record.BindingID != "" && record.Meta["agent_session_id"] == record.BindingID && (record.ProviderKey == "acp" || manualProvider(record.ProviderKey)) {
		ok, err := ReserveCLIImport(ctx, record)
		if err == nil && !ok {
			return errors.New("CLI reservation changed")
		}
		return err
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
	return ChangeBinding(ctx, record.AgentID, record.SessionID, false, func(row *BindingRecord) bool {
		if row.ProviderKey != record.ProviderKey || row.Status != "pending" || row.WorkerStatus != "pending" {
			return false
		}
		id, _ := record.Meta["cli_binding_id"].(string)
		if row.Retired(id) || row.Meta["requires_cli_binding_id"] == true && id == "" && record.Status == "active" {
			return false
		}
		if record.Meta == nil {
			record.Meta = map[string]any{}
		}
		carryRetired(&record, row.Meta)
		*row = record
		return true
	})
}

func manualProvider(provider string) bool {
	for _, p := range model.CLIProfiles() {
		if p.Provider == provider {
			return true
		}
	}
	return false
}

// Retain every retired ID for this chat, including the singular field used by older servers.
func (r BindingRecord) Retired(id string) bool {
	if id == "" {
		return false
	}
	ids, _ := r.Meta["retired_cli_binding_ids"].(map[string]any)
	return r.Meta["retired_cli_binding_id"] == id || ids[id] == true
}

func carryRetired(dst *BindingRecord, from map[string]any) {
	ids, _ := from["retired_cli_binding_ids"].(map[string]any)
	if last, _ := from["retired_cli_binding_id"].(string); last != "" {
		if ids == nil {
			ids = map[string]any{}
		}
		ids[last] = true
		dst.Meta["retired_cli_binding_id"] = last
	}
	if len(ids) > 0 {
		dst.Meta["retired_cli_binding_ids"] = ids
	}
}

func (r *BindingRecord) Retire(id string) {
	old := r.Meta
	r.Cwd, r.BindingID, r.Status, r.WorkerStatus = "", "", "unbound", "stopped"
	r.Meta = map[string]any{}
	carryRetired(r, old)
	if id != "" {
		r.Meta["retired_cli_binding_id"] = id
	}
}

// ReserveACPImport keeps an existing import intact on retry. The same direct
// chat can be reused after unbind, so carry the retired generation forward.
func ReserveACPImport(ctx context.Context, pending BindingRecord) (bool, error) {
	if pending.ProviderKey != "acp" {
		return false, nil
	}
	return ReserveCLIImport(ctx, pending)
}

func ReserveCLIImport(ctx context.Context, pending BindingRecord) (bool, error) {
	return ChangeBinding(ctx, pending.AgentID, pending.SessionID, true, func(row *BindingRecord) bool {
		if row.Status == "deleted" || row.ProviderKey != "" && row.ProviderKey != pending.ProviderKey || pending.BindingID == "" || pending.Cwd == "" {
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
		carryRetired(&pending, row.Meta)
		pending.Meta["requires_cli_binding_id"] = true
		*row = pending
		return true
	})
}

// UpdateACPImport serializes the ready card and the app's open acknowledgement.
// A late writer must never recreate an unbound row or replace a newer generation.
func UpdateACPImport(ctx context.Context, agentID int64, sessionID string, change func(*BindingRecord) bool) (bool, error) {
	return ChangeBinding(ctx, agentID, sessionID, false, func(row *BindingRecord) bool {
		return row.ProviderKey == "acp" && row.Status != "deleted" && row.Status != "unbound" && row.Cwd != "" && change(row)
	})
}

var errRejected = errors.New("binding change rejected")

// ChangeBinding checks the generation and writes the projection under one row lock.
// Roll back even a newly inserted placeholder when a packet is rejected.
func ChangeBinding(ctx context.Context, agentID int64, sessionID string, reserve bool, change func(*BindingRecord) bool) (bool, error) {
	if appstore.DB == nil {
		return false, nil
	}
	applied := false
	err := appstore.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if reserve {
			initial := model.AgentSessionBinding{AgentID: agentID, SessionID: sessionID}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
				return err
			}
		}
		var row model.AgentSessionBinding
		result := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("agent_id = ? AND session_id = ?", agentID, sessionID).Limit(1).Find(&row)
		if result.Error != nil || result.RowsAffected != 1 {
			return result.Error
		}
		record := bindingRecordFromModel(row)
		if !change(&record) {
			return errRejected
		}
		if row.Status == "unbound" && record.Status == "pending" && record.Meta["requires_cli_binding_id"] == true {
			if retired, _ := record.Meta["retired_cli_binding_id"].(string); retired != "" {
				if err := resumeCLIImport(tx, record, retired); err != nil {
					return err
				}
			}
		}
		data, err := json.Marshal(record.Meta)
		if err != nil {
			return err
		}
		applied = true
		return tx.Model(&row).Updates(map[string]any{
			"provider_key": record.ProviderKey, "status": record.Status, "worker_status": record.WorkerStatus,
			"meta_json": datatypes.JSON(data), "cwd": record.Cwd, "binding_id": record.BindingID,
		}).Error
	})
	if errors.Is(err, errRejected) {
		return false, nil
	}
	return applied && err == nil, err
}

// Keep the opaque snapshot and offset across a rebind. Only the connector can
// validate the previous scope and content. Never restart a positional import.
func resumeCLIImport(tx *gorm.DB, r BindingRecord, previous string) error {
	var state model.AgentSessionSyncState
	res := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("agent_id = ? AND session_id = ? AND provider_key = ? AND binding_id = ? AND status <> ? AND cursor <> ?", r.AgentID, r.SessionID, r.ProviderKey, r.BindingID, model.AgentSessionSyncStatusCompleted, "").Limit(1).Find(&state)
	if res.Error != nil || res.RowsAffected == 0 {
		return res.Error
	}
	if strings.HasPrefix(state.Cursor, "resume:") {
		return nil
	}
	cursor := "resume:" + base64.RawURLEncoding.EncodeToString([]byte(previous)) + ":" + state.Cursor
	if len(cursor) > 2048 {
		return errors.New("CLI history resume cursor too long")
	}
	return tx.Model(&state).Updates(map[string]any{"cursor": cursor, "status": model.AgentSessionSyncStatusQueued, "last_error": "", "sync_run_id": ""}).Error
}

// FailedACPImports returns the small set of reservations that may need an
// explicit retry. The connector can still list them as locally bound.
func FailedACPImports(ctx context.Context, agentID int64) (map[string]BindingRecord, error) {
	if appstore.DB == nil || agentID <= 0 {
		return nil, nil
	}
	var rows []model.AgentSessionBinding
	if err := appstore.DB.WithContext(ctx).Where("agent_id = ? AND provider_key = ? AND status = ?", agentID, "acp", "failed").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]BindingRecord, len(rows))
	for _, row := range rows {
		b := bindingRecordFromModel(row)
		if b.BindingID != "" && b.Cwd != "" && b.Meta["requires_cli_binding_id"] == true && b.Meta["cli_binding_id"] == nil && b.Meta["agent_session_id"] == b.BindingID {
			out[b.SessionID] = b
		}
	}
	return out, nil
}
