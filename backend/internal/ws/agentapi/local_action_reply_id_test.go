package agentapi

import (
	"strings"
	"testing"
)

func TestLocalActionReplyClientMsgIDFitsSyncCommandID(t *testing.T) {
	if got := localActionReplyClientMsgID(" abc "); got != "local_action_abc_reply" {
		t.Fatalf("short id=%q", got)
	}

	// Shape of a real session_control action id (151 bytes once wrapped).
	long := "session_control:4979a14f-1caf-49de-9333-e88b6c7eeeba:" +
		"2030840865701756928:2090084739145793536:2135476515541356544:2135476515541356544"
	got := localActionReplyClientMsgID(long)
	if len(got) > maxReplyClientMsgIDLen {
		t.Fatalf("len=%d want<=%d", len(got), maxReplyClientMsgIDLen)
	}
	if !strings.HasPrefix(got, "local_action_") || !strings.HasSuffix(got, "_reply") {
		t.Fatalf("unexpected shape %q", got)
	}
	if got != localActionReplyClientMsgID(long) {
		t.Fatal("id must be deterministic")
	}
	if got == localActionReplyClientMsgID(long+"1") {
		t.Fatal("different actions must not share an id")
	}
}
