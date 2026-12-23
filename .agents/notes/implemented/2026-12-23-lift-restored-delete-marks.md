# Lift local delete marks for sessions restored on the server

## Context

Clients persist a local mark for every deleted session and hide it regardless of what the server returns. When a deletion was undone on the server, the session stayed hidden on that device until the app was reinstalled.

## Decision

After a sync v2 connection authenticates, a client that holds delete marks sends the existing `session_history_resets_query` and lifts a mark only when all of these hold:

- the outbox receipt for that exact deletion (`history_reset:<session>:<deleted_at>`) is `acknowledged`;
- the mark was covered by the query being answered and has not changed since;
- the session is missing from the returned list.

A `null` list means the query failed and changes nothing; an empty list is `[]`. In sync v2 the list never adds marks.

## Alternatives

- Reusing the v1 handler, which imports the list as marks: it would hide deleted sessions that have since received new messages.
- Comparing `deleted_at` when a row still exists: the server clamps future client clocks, so a lower value does not prove a restore.
- A new "restored" sync event: it needs protocol support on both sides and does not reach marks that already exist.

## Consequences

No server change is needed, but `null` versus `[]` in the reply is now a contract. A session whose older reset row still exists on the server stays hidden.

## Verification

`im_service_sync_v2_protocol_test.dart` (group "sessions restored on the server") and `session_history_resets_query_test.go`.
