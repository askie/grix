# Session-scoped ACP command menus

## Context

A static brand catalog may list commands that the running ACP session has withdrawn.

## Decision

Treat an array in binding metadata `acp_commands` as the current native menu. Intersect built-in names with it before merging custom commands. Keep existing local status and stop commands. An explicit empty list withdraws native commands. A missing or null menu retains legacy catalog behavior.

For explicit imports of disk-backed ACP sessions, derive the history provider from the owned agent and reject conflicting client input. Serialize reservation, ready metadata and open acknowledgements on the binding row. Keep the command array, model snapshot and `cli_binding_id` across acknowledgements and retries. Preserve the retired generation when the same direct chat is rebound.

## Alternatives

Publishing arbitrary names from the process would expand the curated catalog. Treating an empty list as missing would preserve stale options.

## Consequences

Older connectors can continue using static menus. The manual CLI profiles keep their separate `cli_commands` contract. A pending setting receipt indicates a saved preference for later use.

New disk-backed imports require a generation before the first history page. This prevents a delayed open acknowledgement from selecting the unversioned sync path. Ordinary ACP chats keep their existing flow.

## Verification

See TestAcpMenuOnlyNarrowsNativeCommands and TestToolbarPendingOutcomes in the backend tests.

Import coverage includes TestSessionBindProviderFromOwnedAgent, TestConfirmACPImportKeepsReadyState, TestDiskACPImportCardGeneration, TestACPImportRetryAndRebind and TestCLIHistoryRetainsSnapshotOnCursorRejection.
