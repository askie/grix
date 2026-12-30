# Agent toolbar action scope

## Context

A chat can point at a different workspace or running event while a menu or confirmation dialog is open. A revision can change during ordinary streaming. Two consecutive runs can have identical buttons.

## Decision

Flutter echoes the entire toolbar ID captured by the control. The server appends an opaque binding fingerprint and, during a run, a separate event fingerprint. Neither conveys authorization. Resolve membership and the target agent on every request, compare the binding, and compare the run for stop and restart. Other options still undergo current-item validation. Push a fresh snapshot on mismatch. A typed /stop intentionally targets the current task.

For local workspace changes, send the resolved cwd, native ID and CLI generation inside toolbar_binding to the owning connector. Compare the pending scope again before applying selection receipts. Keep the existing separate versioned quota and import checks. Terminal unbind cards retire the row under the same lock used by action results. An empty path on a stopped worker is required. A worker stopped with a workspace remains bound.

Use ExecutorID for agent composing activity, including delegated speech. An old direct-mode record can identify its executor by the agent actor. Clear only the observed Redis record. A composing-only stop uses the activity references, or the heartbeat timestamp if neither reference exists.

## Alternatives

Rejecting all revision changes would lose valid selections. Checking only the current item would silently retarget an old action. Raw native IDs and paths need not be added to the app protocol.

## Consequences

Roll out Flutter support for scoped Codex IDs before the backend to keep the queue confirmation shortcut. An old snapshot without the new scope requires a refresh. Upgrade the connector for the extra delivery-time check. A legacy binding without a generation cannot distinguish a reopen with identical native ID and path. A heartbeat with no references may require a fresh click. Python Hermes and OpenClaw do not receive the Node workspace guard.

## Verification

TestToolbarScopeFollowsBindingAndStopTarget, TestComposingIsScopedToExecutor, TestUnbindDropsCatalogAndRejectsLateAck and the Flutter toolbar model tests exercise the boundaries. TestToolbarRespectsWithdrawnACPModes covers absent and empty catalogs. TestDeepSeekSkillsClearViaPendingResult covers empty skill lists. GET and push use the same wire projection.
