# Codex queue actions

## Context

A single Codex turn can consume several input events. A queued event can join the turn while a delete is in flight.

## Decision

The connector advertises `execution_role` and `execution_owner_event_id` on state and snapshot items. Only an owner advertises `stop_turn`. The client confirms the affected inputs and sends `agent_output_stop` with the owner run ID. Codex rejects row cancellation after admission. A waiting-only snapshot suppresses implicit stop resolution.

The queue tool correlates shared-turn cancellation by a server-generated request ID and checks the returned canceled state and latest snapshot. The short-lived receipt is scoped to owner and agent across replicas. The optional `merge_from_event_id` on `queue_edit` takes two waiting IDs and empty content. Both edits commit together in the connector before scheduling resumes.

## Alternatives

Inferring the owner from row order breaks on reconnect. A two-request merge can promote both inputs before the delete arrives. Removing a row locally cannot withdraw a submitted input.

## Consequences

Upgrade the connector first for protection against stale deletes from existing clients. Older servers and connectors reject empty-content merges. The client hides unsafe actions on unmarked Codex rows. Other adapters retain legacy edit and cancellation behavior. The shared-turn fields are optional and specific to the Codex app-server adapter.

## Verification

See `queue_snapshot_stop_target_test.go`, `agent_invoke_queue_test.go`, `event_lifecycle_hold_edit_test.go`, `im_service_queue_hold_edit_test.dart` and `chat_queue_sheet_drag_test.dart`.
