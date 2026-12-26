# Deliver replacement notices before disconnect

## Context
A queued kick can be lost when the socket closes. Clients then treat replacement as a network failure and may reclaim the connection immediately.

## Decision
Use the existing kicked command with reason replaced_by_new_connection for non-Hermes peers when a local replacement commits or an active higher epoch is confirmed for the same agent and owner. The sole writer bypasses queued work and has a 200 ms grace period before forced TCP close.

## Alternatives
Flushing the old queue risks stale delivery. A new Close code would require coordinated client upgrades.

## Consequences
Existing clients can apply replacement backoff. A stalled writer or broken socket can still lose the notice. Hermes behavior and failures with ambiguous authority retain existing disconnect semantics.

## Verification
TestReplacementNotice covers both local and remote ownership changes and negative controls. TestReplacementNoticeBypassesFullQueue checks wire ordering.

## Displaced connector retries

Connector 5.3.2 can retry a displaced connection immediately. For the same agent and owner, the Redis claim script remembers the last eight displaced devices while the current owner route is live. Retries get the existing connection superseded auth response (10001). Current-device reconnects retain history. Release, route expiry, and missing or mismatched device metadata reset it. Keeping only the predecessor would allow the first device to reclaim a three-device rotation.

The digest covers agent, owner, normalized hostname, platform and architecture. These self-reported fields are a reconnect heuristic. Identical machines can collide and renamed hosts can claim again. No raw host details enter the authority hash. Legacy peers and Hermes retain their claim behavior. Connector 5.3.2 can stop after five auth failures, so recovery after a long outage may require a fresh connection attempt.

TestDisplacedConnectorHandshake and TestDisplacedConnectorCrossNode cover rejection, metadata preservation, reconnects, mixed deployments and recovery.
