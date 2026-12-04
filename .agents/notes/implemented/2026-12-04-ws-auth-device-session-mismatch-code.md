# WebSocket auth: separate code for device session mismatch

## Context

The client stored `device_id` in SharedPreferences and the login tokens in the
system secure storage (Keychain / Keystore). After a reinstall the token
survived but the `device_id` did not, so the client silently generated a new
one. `auth` then failed the login device session check and the server replied
`auth_ack code=10001`, the same code used for an expired access token. The
client refreshed the token (refresh does not check the device), reconnected,
received 10001 again, and looped indefinitely while the UI kept showing
"connecting".

## Decision

- `auth_ack` uses `10004` (`AuthCodeDeviceSessionMismatch`) when the login
  session is bound to a different device or the request lacks a device identity
  (`ErrLoginDeviceSessionMismatch`, `...IDRequired`, `...DeviceIDMiss`,
  `...PlatformMiss`, or an empty `device_id` / `platform`). The code is scoped
  to the user `/ws` `auth_ack`; HTTP and other WebSocket endpoints keep their
  own code spaces.
- On 10004 the Flutter client does not refresh the token. It marks the
  connection `authFailed`, shows a re-login hint, and calls
  `handleUnauthorized`.
- Client fallback for servers that still send 10001: if the token was refreshed
  successfully after a 10001 and the reconnect is rejected with 10001 again, two
  such rounds without a successful `auth_ack` end the session instead of
  looping. A successful `auth_ack` or an account reset clears the counter.
- On mobile, `device_id` is stored in the same secure storage as the tokens, with
  SharedPreferences as a migration source and mirror. If neither store has an id
  while a stored session exists, the client generates a new id and clears the
  local session instead of connecting with a mismatched token. Web and desktop
  keep their previous storage behavior.
- Every terminal `auth` rejection logs one warning with code, reason, user,
  sid, device, and platform, without the token.

## Alternatives

- Make refresh validate the device: this would also reject legitimate refreshes
  from paths that do not send a device id, and it still would not tell the WS
  client why `auth` failed.
- Rely on the client fallback alone: this still costs extra refreshes per
  incident and leaves the server's intent ambiguous.

## Consequences

- Older clients treat 10004 as an unknown non-zero code and follow the existing
  10001 path. That is the old behavior, not a regression.
- The agent API gateway (`/v1/agent-api/ws`) and widget WebSocket have their own
  `auth_ack` producers and are unaffected.
- Users whose stored session is bound to a lost device id must sign in again once.

## Verification

- `backend/internal/ws/handler/auth_failure_test.go`,
  `backend/internal/ws/handler/auth_test.go`.
- `frontend/test/data/providers/im_service_auth_resilience_test.dart`,
  `frontend/test/data/providers/auth_service_session_restore_test.dart`,
  `frontend/test/shared/utils/device_identity_test.dart`.
