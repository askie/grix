# Per-site agents for website widgets

## Context

Every widget site of an owner was served by the account-level text and voice
delegate agents, so an owner could not run different agents on different sites.

## Decision

- `widget_sites.text_agent_id` and `widget_sites.voice_agent_id` are nullable.
  `NULL` means "follow the account default", so existing sites are unchanged.
- `0` means the owner explicitly set no agent for the site, and the account
  default is not inherited. Without a text agent the owner replies in person;
  without a voice agent voice is off. A text agent is never mandatory.
- Precedence is session choice, then site agent, then account default. The
  voice-button check and the call handler share `ResolveSessionVoiceAgentID`.
- The text agent is bound to the session at visitor init and an existing binding
  is never replaced by another agent. Choosing another agent affects new
  sessions, or sessions with no active binding. Setting no text agent also ends
  the automatic bindings of existing sessions, on save and at visitor init. A
  binding the owner started or changed by hand is kept: `delegation_logs`
  separates `auto_start` from `start` and `update`. The site's own stop is
  logged as `auto_stop`, so choosing an agent later resumes service. Voice is resolved per call and changes immediately.
- A configured agent that is deleted, disabled, or no longer shared does not
  fall back to the account default. The site API flags it as unavailable.
- Site updates that omit the fields keep them; `null` or an empty string clears
  them (back to the account default). An unchanged agent is not revalidated, so a stale agent cannot block
  other site edits.

- The visitor page shows who is replying. Each reply is labelled from its origin
  markers, because a delegated reply carries the owner as sender. The current
  state comes with the visitor `auth_ack` and `widget_reception_changed`, so a
  switch by the owner is visible at once and after a reconnect. The AI notice is
  shown only while AI serves the session; older AI replies keep their label.
  While a human serves, the page shows the owner's avatar. AI replies show the
  agent's name and avatar. `auth_ack` lists every agent logged for the session,
  so replies of an agent that was replaced keep that agent's identity.
- When the owner's last delegation action in a session is a stop, visitor init
  does not bind an agent again. Otherwise a page reload or token refresh would
  silently undo the owner's takeover.

## Alternatives

Rebinding existing sessions when the site changes from one agent to another was
rejected because it would switch agents in the middle of a conversation. Falling back to the
account default was rejected because visitors could silently reach an unrelated
agent. Storing the ids in `display_config` was rejected because that object is
replaced as a whole by older clients.

## Consequences

The migration is additive and needs no backfill. While a configured agent is
unavailable, new sessions get no automatic text reply and voice is disabled
until the owner chooses another agent.

## Verification

`backend/internal/api/service/widget_site_agent_test.go` covers routing,
precedence, unavailable and revoked agents, and update semantics.
`frontend/test/modules/profile/widgets/widget_site_form_dialog_test.dart` covers
selection, prefill, and the unavailable state.
