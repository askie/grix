package agentapi

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/testutil"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/ws/protocol"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestDisplacedConnectorHandshake(t *testing.T) {
	previous := store.RDB
	store.RDB = testutil.NewMockRedis()
	t.Cleanup(func() { _ = store.RDB.Close(); store.RDB = previous })
	mgr := setupAuthCodeTest(t)
	mgr.SetNodeID("node")
	var seq atomic.Int64
	mgr.SetConnectionEpochAllocator(func(context.Context, int64, int64) (int64, error) { return seq.Add(1), nil })
	const agentID, ownerID, apiKey = 96100, 86100, "test-key"
	createAuthCodeAgent(t, agentID, ownerID, model.AgentStatusActive, apiKey)
	srv, stop := newAgentWSTestServer(mgr)
	defer stop()
	dial := func(host string, version string, code int) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close() })
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		require.NoError(t, c.WriteJSON(protocol.Packet{Cmd: "auth", Seq: 1, Payload: mustMarshalRawJSON(t, map[string]any{
			"agent_id": "96100", "api_key": apiKey, "client": "grix-connector", "client_type": "claude", "client_version": version,
			"host_meta": map[string]string{"hostname": host, "platform": "linux", "arch": "arm64"},
		})}))
		var packet protocol.Packet
		require.NoError(t, c.ReadJSON(&packet))
		require.Equal(t, "auth_ack", packet.Cmd)
		var ack AuthAckPayload
		require.NoError(t, json.Unmarshal(packet.Payload, &ack))
		require.Equal(t, code, ack.Code)
		return c
	}
	a := dial("machine-a", "5.3.2", 0)
	b := dial("machine-b", "5.3.3", 0)
	var packet protocol.Packet
	require.NoError(t, a.ReadJSON(&packet))
	require.Equal(t, protocol.CmdKicked, packet.Cmd)
	for range 5 {
		dial("machine-a", "5.3.2", 10001)
	}
	var agent model.Agent
	require.NoError(t, store.DB.First(&agent, agentID).Error)
	require.Contains(t, string(agent.Config), "machine-b")
	require.Equal(t, "5.3.3", agent.ConnectorVersion)
	var count int64
	require.NoError(t, store.DB.Model(&model.AgentConnectionLog{}).Where("agent_id = ?", agentID).Count(&count).Error)
	require.Equal(t, int64(2), count)
	authority, ok, err := loadAgentConnectionAuthority(context.Background(), agentID, ownerID)
	require.NoError(t, err)
	require.True(t, ok && authority.Active)
	require.Equal(t, int64(2), authority.ConnectionEpoch)
	require.NoError(t, b.Close())
	require.Eventually(t, func() bool {
		a, ok, _ := loadAgentConnectionAuthority(context.Background(), agentID, ownerID)
		return ok && !a.Active
	}, time.Second, time.Millisecond*10)
	dial("machine-a", "5.3.2", 0)
}

func TestDisplacedConnectorCrossNode(t *testing.T) {
	previous := store.RDB
	store.RDB = testutil.NewMockRedis()
	defer func() { _ = store.RDB.Close(); store.RDB = previous }()
	a, b := NewManager("", 30*time.Second, nil, nil, nil, nil), NewManager("", 30*time.Second, nil, nil, nil, nil)
	a.SetNodeID("a")
	b.SetNodeID("b")
	defer a.Shutdown()
	defer b.Shutdown()
	const id, owner int64 = 111, 222
	device := func(name string, epoch int64) *agentConn {
		c := authorityTestConn(id, owner, epoch, 0, "claude")
		if name != "" {
			c.deviceFingerprint = connectorDeviceFingerprint(id, owner, AuthPayload{Client: "grix-connector", HostMeta: marshalPayload(map[string]string{"hostname": name, "arch": "arm64", "platform": "linux"})})
			require.Len(t, c.deviceFingerprint, 64)
		}
		return c
	}
	claim := func(m *Manager, c *agentConn, want bool) {
		t.Helper()
		ok, err := m.claimAgentConnectionAuthority(c, time.Minute)
		require.NoError(t, err)
		require.Equal(t, want, ok)
	}
	claim(a, device("a", 1), true)
	claim(b, device("b", 2), true)
	claim(a, device("a", 3), false)
	claim(a, device("B", 4), true)
	claim(b, device("a", 5), false)
	claim(b, device("c", 6), true)
	claim(a, device("a", 7), false)
	claim(a, device("b", 8), false)
	other := device("a", 9)
	other.ownerID++
	other.isPrimary = false
	claim(a, other, true)
	require.True(t, b.isAgentConnectionAuthoritative(device("c", 6)))
	ctx := context.Background()
	require.NoError(t, store.RDB.Del(ctx, agentRouteKeyForOwner(id, owner)).Err())
	claim(a, device("a", 10), true)
	claim(b, device("c", 11), true)
	claim(a, device("", 12), true)
	claim(b, device("a", 13), true)
	claim(a, device("b", 14), true)
	// Older servers only update the epoch during a mixed-version deployment.
	require.NoError(t, store.RDB.HSet(ctx, agentConnectionAuthorityKey(id, owner), "connection_epoch", "15").Err())
	claim(b, device("a", 16), true)
	// Lua may render large epochs using scientific notation via tostring.
	const large = 1_000_000_000_000_000
	claim(a, device("c", large), true)
	claim(b, device("a", large+1), false)
}

func TestConnectorDeviceFingerprint(t *testing.T) {
	auth := AuthPayload{Client: "grix-connector", HostMeta: json.RawMessage(`{"hostname":"Laptop","platform":"linux","arch":"arm64","os_release":"1"}`)}
	fp := connectorDeviceFingerprint(11, 22, auth)
	require.Len(t, fp, 64)
	auth.HostMeta = json.RawMessage(`{"hostname":" laptop ","platform":"linux","arch":"arm64","os_release":"2","tailnet_ip":"192.0.2.1"}`)
	require.Equal(t, fp, connectorDeviceFingerprint(11, 22, auth))
	require.NotEqual(t, fp, connectorDeviceFingerprint(11, 23, auth))
	require.NotEqual(t, fp, connectorDeviceFingerprint(12, 22, auth))
	auth.ClientType = "hermes"
	require.Empty(t, connectorDeviceFingerprint(11, 22, auth))
	auth.ClientType = "claude"
	auth.Client = "third-party"
	require.Empty(t, connectorDeviceFingerprint(11, 22, auth))
	auth.Client = "grix-connector"
	auth.HostMeta = json.RawMessage(`{"hostname":"Laptop"}`)
	require.Empty(t, connectorDeviceFingerprint(11, 22, auth))
}
