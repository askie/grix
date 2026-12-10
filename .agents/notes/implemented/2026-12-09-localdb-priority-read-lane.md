# LocalDb queue: priority lane for first-paint reads

## Context

Every `LocalDb` operation runs through a single serialized queue so account
switches (`setActiveUser` closes and reopens the SQLite handle) never
interleave with in-flight work. The queue was a strict FIFO promise chain.
Background sync bursts — startup catch-up, reconnect resume, archive
backfills — enqueue thousands of tiny writes at once. Profiling on Windows
(2-day-old release instance vs fresh profile build) showed ~2000 queued ops
each waiting ~2.1s behind such a burst, and one 2045ms write blocking the
queue outright. A chat open during congestion stalled its initial
`getLatestMessages` read behind that backlog, leaving the chat page on the
empty state (agent activity pill, no messages) for seconds even though the
read itself takes single-digit milliseconds.

## Decision

- The queue keeps running ops strictly one at a time, but pending ops now sit
  in two FIFO lanes: `priority` and `normal`. The drain loop always takes the
  next priority op first; a priority op never preempts a *running* op.
- Anti-starvation: after 8 consecutive priority picks the drain takes one
  normal op (when any waits), so sustained priority traffic cannot postpone
  normal ops indefinitely.
- Scheduling parity with the old chain is deliberate: the drain starts via
  `scheduleMicrotask`, so an op never runs synchronously inside the call stack
  that enqueued it. Callers rely on this (e.g. search `isCancelled` guards are
  flipped synchronously right after enqueueing and must be observed when the
  op runs). Per-op `onTiming` reporting fires before the caller's future
  resumes, as before.
- Only chat-window reads that gate first paint or a user-visible page turn use
  the priority lane: `getLatestMessages` from `_readInitialMessageRows`, and
  `getMessagesBefore`/`getMessagesAfter` from older/newer window paging.
  Background work (sync writes, backfills, preview refreshes, search) and
  lifecycle ops (`setActiveUser`) stay in the normal lane. Lifecycle ops must
  NOT jump pending writes: a write enqueued before a user switch belongs to
  the old user's database and has to run before the handle closes.
- Jumping ahead of queued *writes* is safe for the prioritized reads because
  the message window self-heals: when the skipped writes commit,
  `LocalDbChangeBus` events merge the rows into the live window, and the
  initial load already reconciles against the server archive page.
- Diagnostics: slow-queue warnings now carry an op label (`getLatestMessages`,
  `writeMessages(n)`, ...), and the `msg_window / loadInitialMessages complete`
  Sentry breadcrumb records `db_queue_wait_ms` / `db_read_run_ms` so field
  reports can distinguish queue congestion from query cost.

## Alternatives

- Batch the sync write floods instead: worthwhile but larger, touches every
  producer, and still leaves any future burst able to starve interactive
  reads. Not mutually exclusive with the lane.
- A second SQLite connection for reads (WAL allows concurrent readers): bigger
  win but breaks the single-handle lifecycle assumption (`setActiveUser`,
  per-user DB files) and needs its own consistency story.
- Keep strict FIFO and accept the stalls: rejected; the blank-chat symptom is
  user-visible and recurrent on busy accounts.

## Consequences

- Pending-op order is no longer globally FIFO: a later priority op can run
  before an earlier normal op. Callers must not rely on cross-lane enqueue
  order; same-lane order is unchanged. Ops that must observe a write's effects
  already await that write, so they enqueue after it completes and are
  unaffected.
- Interactive paging no longer waits for the backlog its own page triggered.
  Under strict FIFO a page's read implicitly throttled callers to the drain
  rate; with lanes, a driver that fires page after page (the twenty-page
  widget-test harness holding SQLite transactions) can outrun the drain and
  leave a larger normal-lane backlog for teardown. Production paging is
  user-paced and unaffected; the harness teardown budget was raised to match.
- Several home-view widget tests seeded in-memory sessions and passed only
  because a previous test had accidentally wedged the old queue, so the page's
  legitimate `loadSessions` empty-DB snapshot never landed. With a healthy
  queue the snapshot lands and wipes the seed; the affected fakes now override
  `loadSessions` so the in-memory seed is authoritative. Running any of those
  tests standalone on the old code failed the same way, confirming the
  order-dependence pre-dated this change.
- `blockQueueForTest` semantics are unchanged (blocker occupies the drain
  loop; pending ops accumulate in their lanes).

## Verification

- `frontend/test/data/providers/local_db_queue_priority_test.dart`: a priority
  read enqueued after a normal write runs first and does not observe that
  write; normal ops keep FIFO order; `onTiming` fires before the caller
  resumes.
- `local_db_search_repository_test.dart` (isCancelled observed at run time)
  passes, pinning the microtask-deferral parity.
- Focused battery: all `local_db_*`, `im_service_message_order_test`,
  `im_service_sync_v2_protocol_test`, `chat_history_window_test`,
  `conversations_view_quick_actions_test`, `conversations_view_search_pin_test`,
  `home_view_contacts_badge_test` pass.
- Full `flutter test` matches the pre-change baseline (remaining failures are
  the pre-existing environment-dependent golden/watchdog/node-runtime tests
  that fail identically on an unmodified checkout on this machine).
- Field check: profile-build log shows `[PrivateChatOpenPerf]
  first_messages_applied` in tens of milliseconds while `LocalDb slow queue`
  warnings report background congestion with op labels.
