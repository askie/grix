package core

import (
	toolprotocol "github.com/askie/grix/backend/internal/agenttoolbar/protocol"
	"testing"
)

func TestAcpMenuOnlyNarrowsNativeCommands(t *testing.T) {
	base := []toolprotocol.CommandItem{{Name: "/status"}, {Name: "/stop"}, {Name: "/help"}, {Name: "/diff"}}
	for _, tc := range []struct {
		menu any
		want int
	}{
		{nil, 4}, {[]any{"help", "unknown"}, 3}, {[]string{}, 2},
	} {
		snapshot := toolprotocol.Snapshot{Items: []toolprotocol.Item{{ItemID: slashCommandsItemID, Commands: base}}}
		applyAcpCommandMenu(&snapshot, tc.menu)
		got := snapshot.Items[0].Commands
		if len(got) != tc.want || got[tc.want-1].Name != base[tc.want-1].Name {
			t.Fatalf("unexpected menu %+v", got)
		}
	}
}
