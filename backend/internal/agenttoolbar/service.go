package agenttoolbar

import (
	"context"

	"github.com/askie/grix/backend/internal/agenttoolbar/agents/acp"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/agy"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/claude"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/codebuddy"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/codewhale"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/codex"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/copilot"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/cursor"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/deepseek"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/deveco"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/dim"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/gemini"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/grok"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/hermes"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/kimi"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/kiro"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/mcode"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/omp"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/openclaw"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/opencode"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/openhuman"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/pi"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/qodercli"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/qoderclicn"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/qwen"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/qwenpaw"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/reasonix"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/traecli"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/zeroclaw"
	"github.com/askie/grix/backend/internal/agenttoolbar/core"
	toolnotifier "github.com/askie/grix/backend/internal/agenttoolbar/notifier"
	toolprotocol "github.com/askie/grix/backend/internal/agenttoolbar/protocol"
	"github.com/askie/grix/backend/internal/agenttoolbar/quotaremind"
	"github.com/askie/grix/backend/internal/agenttoolbar/registry"
	"github.com/askie/grix/backend/internal/agenttoolbar/resolver"
	toolstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	"github.com/askie/grix/backend/internal/model"
	wsprotocol "github.com/askie/grix/backend/internal/ws/protocol"
)

type Dependencies struct {
	Fanout            toolnotifier.FanoutFunc
	Executor          core.Executor
	ActiveRunProvider resolver.ActiveRunProvider
	MessageSender     quotaremind.MessageSender
	LanguageResolver  quotaremind.LanguageResolver
	Limiter           quotaremind.Limiter
}

type Service struct {
	core *core.Service
}

func NewService(deps Dependencies) *Service {
	reg := registry.New()
	reg.Register(acp.New())
	for _, p := range model.CLIProfiles() {
		reg.Register(acp.ProfilePackage{Profile: p})
	}
	reg.Register(agy.New())
	reg.Register(claude.New())
	reg.Register(codex.New())
	reg.Register(cursor.New())
	reg.Register(deepseek.New())
	reg.Register(gemini.New())
	reg.Register(hermes.New())
	reg.Register(openclaw.New())
	reg.Register(openhuman.New())
	reg.Register(pi.New())
	reg.Register(qwen.New())
	reg.Register(reasonix.New())
	reg.Register(codewhale.New())
	reg.Register(opencode.New())
	reg.Register(deveco.New())
	reg.Register(kimi.New())
	reg.Register(kiro.New())
	reg.Register(copilot.New())
	reg.Register(qodercli.New())
	reg.Register(qoderclicn.New())
	reg.Register(mcode.New())
	reg.Register(dim.New())
	reg.Register(traecli.New())
	reg.Register(omp.New())
	reg.Register(codebuddy.New())
	reg.Register(grok.New())
	reg.Register(qwenpaw.New())
	reg.Register(zeroclaw.New())

	coreSvc := core.NewService(
		resolver.New(deps.ActiveRunProvider),
		reg,
		toolstore.NewCacheStore(),
		toolnotifier.New(deps.Fanout),
		deps.Executor,
	)
	if deps.MessageSender != nil {
		quotaSvc := quotaremind.NewService(deps.MessageSender, deps.LanguageResolver, deps.Limiter)
		quotaSvc.SetSessionActivity(quotaremind.NewDBSessionActivity())
		coreSvc.SetQuotaReminder(quotaSvc)
	}

	return &Service{
		core: coreSvc,
	}
}

func (s *Service) GetSnapshot(ctx context.Context, ownerID int64, sessionID string, targetAgentID int64) (toolprotocol.Snapshot, error) {
	return s.core.GetSnapshot(ctx, ownerID, sessionID, targetAgentID)
}

func (s *Service) HandleAction(ctx context.Context, ownerID int64, req toolprotocol.ActionRequest) (core.ActionAck, error) {
	return s.core.HandleAction(ctx, ownerID, req)
}

// StopOutputBySession 触发与工具栏「停止」按钮完全相同的 stop_output 动作，
// 供没有工具栏请求的调用方使用（如主人在会话里手打 /stop）。
func (s *Service) StopOutputBySession(
	ctx context.Context,
	ownerID int64,
	sessionID string,
	targetAgentID int64,
	clientActionID string,
) (core.ActionAck, error) {
	return s.core.StopOutputBySession(ctx, ownerID, sessionID, targetAgentID, clientActionID)
}

func (s *Service) InvalidateSession(ctx context.Context, ownerID int64, sessionID string) {
	if s == nil {
		return
	}
	s.core.InvalidateSession(ctx, ownerID, sessionID)
}

func (s *Service) RefreshSession(ctx context.Context, ownerID int64, sessionID, reason string) error {
	return s.core.RefreshSession(ctx, ownerID, sessionID, reason)
}

func (s *Service) RefreshSessionForAgent(ctx context.Context, ownerID int64, sessionID string, agentID int64, reason string) error {
	return s.core.RefreshSessionForAgent(ctx, ownerID, sessionID, agentID, reason)
}

func (s *Service) RefreshByAgent(ctx context.Context, ownerID, agentID int64, reason string) error {
	return s.core.RefreshByAgent(ctx, ownerID, agentID, reason)
}

func ToWireSnapshot(snapshot toolprotocol.Snapshot) wsprotocol.AgentToolbarSnapshotPayload {
	return toolnotifier.ToWireSnapshot(snapshot)
}

func ToWireActionAck(ack core.ActionAck) wsprotocol.AgentToolbarActionAckPayload {
	return wsprotocol.AgentToolbarActionAckPayload{
		SessionID:       ack.SessionID,
		ToolbarID:       toolprotocol.WireToolbarID(ack.ToolbarID),
		ClientActionID:  ack.ClientActionID,
		Accepted:        ack.Accepted,
		Duplicate:       ack.Duplicate,
		Code:            ack.Code,
		Msg:             ack.Message,
		CurrentRevision: ack.CurrentRevision,
		UpdatedAt:       ack.UpdatedAt,
	}
}
