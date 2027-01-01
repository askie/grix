package service

import (
	"testing"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/errcode"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/systemsetting"
	"github.com/stretchr/testify/require"
)

func TestCLIProfileAccess(t *testing.T) {
	defer setupShareTest(t)()
	for _, p := range model.CLIProfiles() {
		t.Run(p.ID, func(t *testing.T) {
			change := func(id string) {
				require.NoError(t, store.DB.Model(&model.Agent{}).Where("id = ?", shareAgentX).Update("agent_client_type", id).Error)
			}
			change("claude")
			require.Nil(t, AgentShareCreate(shareOwnerA, shareAgentX, shareUserB))
			change(p.ID)
			require.Equal(t, &errcode.ErrAgentForbidden, AgentShareCreate(shareOwnerA, shareAgentX, shareUserB))
			allowed, err := canUseAgent(shareUserB, shareAgentX)
			require.NoError(t, err)
			require.False(t, allowed)
			require.ErrorIs(t, validateDirectSessionAgentPeer(shareUserB, shareAgentX), ErrMemberAgentNotOwned)
			require.NoError(t, validateDirectSessionAgentPeer(shareOwnerA, shareAgentX))
			shared, err := AgentSharedWithMe(shareUserB)
			require.NoError(t, err)
			require.Empty(t, shared)
			require.Nil(t, AgentShareRevoke(shareOwnerA, shareAgentX, shareUserB))
			require.Equal(t, &errcode.ErrAgentForbidden, AgentShareCreate(shareOwnerA, shareAgentX, shareUserB))
		})
	}
}

func TestCLIProfileGroups(t *testing.T) {
	db, cleanup := setupSessionTest(t)
	defer cleanup()
	seedUser(t, db, 5001)
	seedUser(t, db, 5002)
	seedFriendRelation(t, db, 5001, 5002)
	group, err := SessionCreateGroup(5001, "existing", []int64{5002}, []int16{1})
	require.NoError(t, err)
	for i, p := range model.CLIProfiles() {
		id := int64(5500 + i)
		seedAgent(t, db, id, 5001, 1)
		require.NoError(t, store.DB.Model(&model.Agent{}).Where("id = ?", id).Updates(map[string]any{"agent_client_type": p.ID, "provider_type": model.AgentProviderAPI}).Error)
		dm, err := SessionCreate(5001, id, 2)
		require.NoError(t, err)
		_, err = SessionConvertToGroup(5001, dm.SessionID, "forbidden")
		require.ErrorIs(t, err, ErrMemberAgentUnavailable, p.ID)
		var saved model.Session
		require.NoError(t, store.DB.Where("session_id = ?", dm.SessionID).First(&saved).Error)
		require.Equal(t, int16(model.SessionTypeDirect), saved.SessionType)
		require.NotNil(t, saved.DirectKey)
		_, err = SessionCreateGroup(5001, "fixture", []int64{5002, id}, []int16{1, 2})
		require.ErrorIs(t, err, ErrMemberAgentUnavailable, p.ID)
		_, err = SessionAddMembers(5001, group.SessionID, []int64{id}, []int16{2})
		require.ErrorIs(t, err, ErrMemberAgentUnavailable, p.ID)
	}
}

func TestCLIProfilePolicyTransitions(t *testing.T) {
	defer setupShareTest(t)()
	systemsetting.InvalidateAgentClientTypesSettingsCache()
	defer systemsetting.InvalidateAgentClientTypesSettingsCache()
	require.NoError(t, systemsetting.SaveAgentClientTypesSettings(systemsetting.AgentClientTypesSettings{Enabled: []string{"claude", "kilo", "codex"}}, nil))
	change := func(id string) *errcode.ErrCode {
		_, ec := AgentUpdate(shareOwnerA, shareAgentX, AgentUpdateReq{AgentClientType: &id})
		return ec
	}
	require.Nil(t, change("claude"))
	require.Nil(t, AgentShareCreate(shareOwnerA, shareAgentX, shareUserB))
	require.Nil(t, change("codex"))
	require.Equal(t, &errcode.ErrAgentHasShares, change("kilo"))
	require.ErrorIs(t, PersistAgentClientType(shareAgentX, "kilo"), ErrAgentHasShares)
	// Historical grant from before this guard. Reconnecting is fine, but
	// switching back must not silently restore the grant.
	require.NoError(t, store.DB.Model(&model.Agent{}).Where("id = ?", shareAgentX).Update("agent_client_type", "kilo").Error)
	require.NoError(t, PersistAgentClientType(shareAgentX, "kilo"))
	require.Equal(t, &errcode.ErrAgentHasShares, change("claude"))
	require.ErrorIs(t, PersistAgentClientType(shareAgentX, "claude"), ErrAgentHasShares)
	shares, ec := AgentShareList(shareOwnerA, shareAgentX)
	require.Nil(t, ec)
	require.Len(t, shares, 1)
	require.Nil(t, AgentShareRevoke(shareOwnerA, shareAgentX, shareUserB))
	require.Nil(t, change("claude"))
	ok, err := canUseAgent(shareUserB, shareAgentX)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, store.DB.Create(&model.Session{SessionID: "group", SessionType: model.SessionTypeGroup}).Error)
	require.NoError(t, store.DB.Create(&model.SessionMember{SessionID: "group", MemberID: shareAgentX, MemberType: 2}).Error)
	require.Equal(t, &errcode.ErrAgentInGroup, change("kilo"))
	require.ErrorIs(t, PersistAgentClientType(shareAgentX, "kilo"), ErrAgentInGroup)
	require.NoError(t, store.DB.Model(&model.Session{}).Where("session_id = ?", "group").Update("is_deleted", true).Error)
	require.Nil(t, change("kilo"))
	require.Nil(t, change("claude"))
}
