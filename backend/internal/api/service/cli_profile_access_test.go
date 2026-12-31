package service

import (
	"testing"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/errcode"
	"github.com/askie/grix/backend/internal/store"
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
		_, err := SessionCreateGroup(5001, "fixture", []int64{5002, id}, []int16{1, 2})
		require.ErrorIs(t, err, ErrMemberAgentUnavailable, p.ID)
		_, err = SessionAddMembers(5001, group.SessionID, []int64{id}, []int16{2})
		require.ErrorIs(t, err, ErrMemberAgentUnavailable, p.ID)
	}
}
