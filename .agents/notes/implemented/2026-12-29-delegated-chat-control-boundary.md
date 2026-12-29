# Delegated Chat Control Boundary and Trigger Rate

- Status: implemented
- Date: 2026-12-29
- Areas: backend, grix-connector

## Context

In a delegated chat (website widget visitors, friends, or a delegated owner in a group) the agent answers someone who is not its owner. Two behaviors were unsafe or lossy:

- `/grix ...` commands, `grix://` action URIs, and approval directives are ordinary chat text. The backend escaped `/grix` with a leading space, but connectors trim the message before parsing, so a visitor could open a directory, change the approval mode, or restart the session.
- A fixed 3-second lock turned rapid follow-up messages into `record_only` events. Connectors acknowledge and drop those, so the agent never saw them.

## Decision

- `NeutralizeDelegatedControlText` rewrites control text from a non-owner in a delegated event to a quoted line (`> ...`). The prefix survives trimming, so connectors that are already installed are protected without an upgrade.
- Approval directives keep their existing behavior: actionable events are swallowed by the interceptor. `record_only` events skip interceptors and are rewritten.
- Connectors independently ignore control text in a private chat when `sender_id` differs from `owner_id`.
- Private human messages use a counter of 20 triggers per minute per session instead of the 3-second lock. Group, voice, and delegate-origin limits are unchanged.

## Alternatives

- Fix only the connector: leaves every installed version exposed.
- Apply the rule to direct group mentions: rejected because those members are approved by the owner through the access gate and binding a directory from the group card is supported.
- Merge rapid messages behind a delay timer: needs durable timers across nodes and can lose text on restart. The agent queue already serializes turns.

## Consequences

- A visitor message that starts with `/` reaches the agent as a quoted line.
- A visitor who sends several messages quickly can receive several replies. Messages beyond the limit are still recorded but not answered.

## Verification

- `TestNeutralizeDelegatedControlText`, `TestCheckDelegatesVisitorBurstReachesAgent`, and `TestHandleSendMsgGroupOpenSessionSubmitTargetsIndexedCardAgent`.
- `tests/control-authority.test.ts` in grix-connector.
