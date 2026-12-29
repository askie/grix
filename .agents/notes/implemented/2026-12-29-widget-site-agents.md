# Per-site agents for website widgets

## Context

Every widget site of an owner was served by the account-level text and voice
delegate agents, so an owner could not run different agents on different sites.

## Decision

- `widget_sites.text_agent_id` and `widget_sites.voice_agent_id` are nullable.
  `NULL` means "follow the account default", so existing sites are unchanged.
- `voice_agent_id = 0` means the owner turned voice off for the site. It does not
  inherit the account default. Text has no such option: saving "follow the
  account default" is rejected when the account has no usable default text agent.
- Precedence is session choice, then site agent, then account default. The
  voice-button check and the call handler share `ResolveSessionVoiceAgentID`.
- The text agent is bound to the session at visitor init and an existing binding
  is never replaced. A site change affects new sessions, or sessions with no
  active binding. Voice is resolved per call and changes immediately.
- A configured agent that is deleted, disabled, or no longer shared does not
  fall back to the account default. The site API flags it as unavailable.
- Site updates that omit the fields keep them; `null` or an empty string clears
  them (back to the account default). An unchanged agent is not revalidated, so a stale agent cannot block
  other site edits.

## Alternatives

Rebinding existing text sessions was rejected because the stored binding does
not record whether it was automatic or chosen by the owner. Falling back to the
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
