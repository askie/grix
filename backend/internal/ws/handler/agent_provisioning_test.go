package handler

import (
	"errors"
	"testing"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/systemsetting"
	wsagentapi "github.com/askie/grix/backend/internal/ws/agentapi"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestConnectorAdminProvisioningAtomicity(t *testing.T) {
	for _, tc := range []struct {
		name, failCreate, failUpdate, wantCode string
		wantCalls                              int
		wantRows                               int64
	}{
		{"create_session", "Session", "", "50001", 0, 0},
		{"create_members", "SessionMember", "", "50001", 0, 0},
		{"rollback_share", "", "AgentShare", "rollback_failed", 1, 1},
		{"rollback_agent", "", "Agent", "rollback_failed", 1, 1},
		{"rollback_session", "", "Session", "rollback_failed", 1, 1},
		{"reject_control", "", "", "internal_error", 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanup := setupSendMsgTest(t)
			defer cleanup()
			systemsetting.InvalidateAgentClientTypesSettingsCache()
			defer systemsetting.InvalidateAgentClientTypesSettingsCache()
			if err := systemsetting.SaveAgentClientTypesSettings(systemsetting.AgentClientTypesSettings{Enabled: []string{"kilo"}}, nil); err != nil {
				t.Fatal(err)
			}
			seedConnectorAdminOwner(t, 9120)
			called := 0
			stubConnectorAdminDispatch(t, func(string, map[string]any) (*wsagentapi.ConnectorAdminResult, error) {
				called++
				return &wsagentapi.ConnectorAdminResult{Error: "fixture rejection", ErrorCode: "internal_error"}, nil
			})
			target := tc.failCreate + tc.failUpdate
			hit := false
			fail := func(tx *gorm.DB) {
				if tx.Statement.Schema != nil && tx.Statement.Schema.Name == target {
					hit = true
					tx.AddError(errors.New("injected provisioning failure"))
				}
			}
			if tc.failCreate != "" {
				require.NoError(t, store.DB.Callback().Create().Before("gorm:create").Register("fixture:create", fail))
			} else if tc.failUpdate != "" {
				require.NoError(t, store.DB.Callback().Update().Before("gorm:update").Register("fixture:update", fail))
			}
			resp := runConnectorAdminCreateAgent(nil, 9120, 9121, map[string]any{"agent_name": "trial", "client_type": "kilo"})
			require.Equal(t, target != "", hit)
			require.Equal(t, tc.wantCode, resp.ErrorCode)
			require.Equal(t, tc.wantCalls, called)
			var agents, sessions int64
			require.NoError(t, store.DB.Model(&model.Agent{}).Where("owner_id = ? AND status != 3", 9120).Count(&agents).Error)
			require.NoError(t, store.DB.Model(&model.Session{}).Where("owner_id = ? AND is_deleted = ?", 9120, false).Count(&sessions).Error)
			require.Equal(t, tc.wantRows, agents)
			require.Equal(t, tc.wantRows, sessions)
			if tc.failCreate != "" {
				require.NoError(t, store.DB.Callback().Create().Remove("fixture:create"))
				retry := runConnectorAdminCreateAgent(nil, 9120, 9121, map[string]any{"agent_name": "trial", "client_type": "kilo"})
				require.Equal(t, "internal_error", retry.ErrorCode)
				require.Equal(t, 1, called)
			}
		})
	}
}
