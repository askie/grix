# Show a locally deleted session again when a newer message arrives

## Context

Sync v1 cleared the local delete mark on newer activity. Sync v2 never did, so the device that deleted a session kept hiding it and dropped its new messages, while the server and other devices showed them.

## Decision

A client clears the mark when it sees a message created after the deletion: live through `message.upsert`, or through the session list's `last_msg_time`. Streaming placeholders (`msg_type` 4) and revoked messages do not count, matching `VisibleAfterCutoffExistsSQL`. The deletion time is never earlier than the session's latest known activity.

## Alternatives

- Comparing the session's `updated_at`: the deletion itself bumps it, so every deleted session would return.
- Keeping deleted sessions hidden for good: new messages would be missed on that device only.

## Consequences

Sessions deleted earlier that already received newer messages reappear after upgrading. The deletion-time floor protects devices with a slow clock.

## Verification

`im_service_sync_v2_protocol_test.dart`, group "sessions restored on the server".
