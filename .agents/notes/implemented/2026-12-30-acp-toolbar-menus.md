# Session-scoped ACP command menus

## Context

A static brand catalog may list commands that the running ACP session has withdrawn.

## Decision

Treat an array in binding metadata `acp_commands` as the current native menu. Intersect built-in names with it before merging custom commands. Keep existing local status and stop commands. An explicit empty list withdraws native commands. A missing or null menu retains legacy catalog behavior.

For explicit imports of disk-backed ACP sessions, derive the history provider from the owned agent and reject conflicting client input. Serialize reservation, ready metadata and open acknowledgements on the binding row. Keep the command array, model snapshot and `cli_binding_id` across acknowledgements and retries. Preserve the retired generation when the same direct chat is rebound.

Manual profiles and disk imports reserve the same binding row before seeding history. Reject missing IDs on versioned rows and retain retired generations across rebinds. When an incomplete import is rebound, wrap its nonempty cursor as `resume:<base64url(previous generation)>:<cursor>` under the binding lock. The connector checks the previous scope and original content digest before resuming. The backend checks the current generation at commit. Completed imports stay closed.

On a plain open after unbinding a versioned disk ACP session, the owning node sends the last retired generation in `acp_reopen_after`. The connector persists a fresh generation and reports both generations, the directory and the native session on ready and opened. Either message can activate the row under lock. Ignore retired generations and metadata-only attempts to activate the row. Keep the busy state across duplicate confirmations and quota updates. Only plain sessions may replace a lost native session through a matching recreation event.

For new legacy ACP chats, merge the open acknowledgement into the pending reservation under the same row lock used by worker cards. Preserve command snapshots and live worker status. Reject confirmations after a conflicting binding change.

For versioned ACP quota refreshes, send `cwd`, `acp_session_id` and `cli_binding_id` in `get_rate_limits` params. Compare the request snapshot, result and locked row before merging quota fields. Missing context data leaves the previous sample intact.

## Alternatives

Publishing arbitrary names from the process would expand the curated catalog. Treating an empty list as missing would preserve stale options.

## Consequences

Older connectors can continue using static menus. The manual CLI profiles keep their separate `cli_commands` contract. A pending setting receipt indicates a saved preference for later use.

New disk-backed imports require a generation before the first history page. This prevents a delayed open acknowledgement from selecting the unversioned sync path. Ordinary chats without a versioned binding keep their existing flow. Both peers need reopen support for previously versioned chats. An older peer cannot reactivate the row with unversioned messages.

A connector without resume support cannot continue a wrapped cursor until upgraded. Resetting to page zero could mix a changed source with positional message IDs already committed.

Older connectors cannot refresh versioned ACP quota rows manually until they echo all three fields. Existing unversioned sessions remain compatible.

## Verification

See TestAcpMenuOnlyNarrowsNativeCommands and TestToolbarPendingOutcomes in the backend tests.

Import coverage includes TestSessionBindProviderFromOwnedAgent, TestConfirmACPImportKeepsReadyState, TestDiskACPImportCardGeneration, TestACPImportRetryAndRebind and TestCLIHistoryRetainsSnapshotOnCursorRejection. The TestCLIRegression cases exercise missing IDs, multiple retired generations, delayed pages and partial import recovery.

TestDiskACPPlainReopen covers all eight disk-backed ACP brands, including duplicate opens, repeated unbinds and delayed messages.

TestPlainACPClients, TestPlainACPAppBinding and TestPlainACPMetadataKeepsBusy exercise legacy opens. TestACPQuotaDispatch and TestACPQuotaResultScope cover the request payload and stale quota results.
