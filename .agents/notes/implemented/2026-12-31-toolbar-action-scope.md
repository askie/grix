# Agent toolbar action scope

## Context

A chat can point at a different workspace or running event while a menu or confirmation dialog is open. A revision can change during ordinary streaming. Two consecutive runs can have identical buttons.

## Decision

Flutter echoes both the toolbar and item IDs captured by the control. The server appends an opaque binding fingerprint and, during a run, a separate event fingerprint. Neither conveys authorization. Resolve membership and the target agent on every request, compare the binding, and compare the run for stop, restart, unbind and compact. Disable unbind and compact while a turn is active. Recheck a compact confirmation against the latest visible toolbar before sending. Other options still undergo current-item validation. Push a fresh snapshot on mismatch. A typed /stop intentionally targets the current task.

For local workspace changes, send the resolved cwd, native ID and CLI generation inside toolbar_binding to the owning connector. Compare the pending scope again before applying selection receipts. Keep the existing separate versioned quota and import checks. Terminal unbind cards retire the row under the same lock used by action results. An empty path on a stopped worker is required. A worker stopped with a workspace remains bound.

Use ExecutorID for agent composing activity, including delegated speech. An old direct-mode record can identify its executor by the agent actor. Clear only the observed Redis record. A composing-only stop uses the activity references, or the heartbeat timestamp if neither reference exists.

Older Flutter versions require the exact Codex toolbar ID for the queue stop dialog. Keep it stable on GET, push and acknowledgement. Carry the fingerprints in echoed server item IDs and restore the internal scope before validating the action. Keep local command IDs unchanged.

A Node connector can replace a native session within the same workspace. Check the provider, workspace and predecessor under a row lock. A `binding_sync_v1` handshake enables reconnect reconciliation. A `binding_restored` report can fill the missing generation of a matching active disk ACP import from an older server. It cannot move the import, overwrite an existing generation or reset its history cursor. Normal history reads resume the existing import.

Before reserving an explicit disk ACP import, check the owner's current `acp_history_v1` capability. Check again on the dispatch node. A matching failed local reservation should offer a retry in the session list.

## Alternatives

Rejecting all revision changes would lose valid selections. Checking only the current item would silently retarget an old action. Raw native IDs and paths need not be added to the app protocol.

## Consequences

Either component can be upgraded first. Explicit disk ACP imports need a capable connector. An old snapshot without the new scope requires a refresh. Upgrade the connector for the extra delivery-time check. A legacy binding without a generation cannot distinguish a reopen with identical native ID and path. A heartbeat with no references may require a fresh click. Python Hermes and OpenClaw do not receive the Node workspace guard.

## Verification

TestToolbarScopeFollowsBindingAndStopTarget, TestComposingIsScopedToExecutor, TestUnbindDropsCatalogAndRejectsLateAck and the Flutter toolbar model tests exercise the boundaries. TestToolbarRespectsWithdrawnACPModes covers absent and empty catalogs. TestDeepSeekSkillsClearViaPendingResult covers empty skill lists. TestLegacyCodexQueueDialogKeepsScope exercises the wire projection. TestNativeReplacementReconcilesOnlyLiveBinding, TestUpgradeACPHistory and TestDiskImportNeedsCapabilityBeforeReservation cover both upgrade orders.
