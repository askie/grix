package agentapi

import (
	"github.com/askie/grix/backend/internal/ws/protocol"
	"testing"
)

func TestToolbarPendingOutcomes(t *testing.T) {
	for _, kind := range []string{"model", "mode"} {
		pending := &pendingLocalAction{kind: "set_" + kind, displayLabel: "test"}
		for _, build := range []func(*pendingLocalAction, protocol.LocalActionResultPayload) pendingLocalActionReply{buildToolbarSelectionResultReply, buildGeminiToolbarSelectionResultReply} {
			reply := func(outcome string) string {
				return build(pending, protocol.LocalActionResultPayload{Status: "ok", Result: map[string]any{"outcome": outcome}}).content
			}
			saved := reply(kind + "_set_pending")
			if saved == "" || saved != reply("cli_model_set_pending") || saved == reply(kind+"_set") {
				t.Errorf("incorrect %s pending reply %q", kind, saved)
			}
		}
	}
}
