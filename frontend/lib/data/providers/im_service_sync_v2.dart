part of 'im_service.dart';

class _SyncOutboxDispatchResult {
  const _SyncOutboxDispatchResult.accepted()
    : accepted = true,
      terminal = false;

  const _SyncOutboxDispatchResult.retryable()
    : accepted = false,
      terminal = false;

  const _SyncOutboxDispatchResult.terminal()
    : accepted = false,
      terminal = true;

  final bool accepted;
  final bool terminal;
}

extension _ImServiceSyncV2 on ImService {
  Future<bool> _ensureSyncWriterLease() async {
    if (!kIsWeb) return true;
    final acquired = await LocalDb.tryAcquireSyncWriterLease(
      ownerId: _syncWriterLeaseOwnerId,
    );
    if (!acquired) {
      _isReadOnlySyncFollower.value = true;
      _syncWriterLeaseRenewTimer?.cancel();
      _syncWriterLeaseRenewTimer = null;
      return false;
    }
    _isReadOnlySyncFollower.value = false;
    _syncWriterLeaseRenewTimer ??= Timer.periodic(
      const Duration(seconds: 5),
      (_) => unawaited(_renewSyncWriterLease()),
    );
    return true;
  }

  Future<void> _renewSyncWriterLease() async {
    if (!kIsWeb || _syncWriterLeaseRenewing) return;
    _syncWriterLeaseRenewing = true;
    try {
      final renewed = await LocalDb.renewSyncWriterLease(
        ownerId: _syncWriterLeaseOwnerId,
      );
      if (renewed) return;
      _syncWriterLeaseRenewTimer?.cancel();
      _syncWriterLeaseRenewTimer = null;
      _isReadOnlySyncFollower.value = true;
      _allowReconnect = false;
      _handleDisconnect(finalStage: ImConnectionStage.disconnected);
    } finally {
      _syncWriterLeaseRenewing = false;
    }
  }

  Future<void> _releaseSyncWriterLease() async {
    _syncWriterLeaseRenewTimer?.cancel();
    _syncWriterLeaseRenewTimer = null;
    _syncWriterLeaseRenewing = false;
    if (kIsWeb) {
      await LocalDb.releaseSyncWriterLease(ownerId: _syncWriterLeaseOwnerId);
    }
    _isReadOnlySyncFollower.value = false;
  }

  Future<void> _handleSyncV2AuthSuccess({_ImConnectionOwner? owner}) async {
    final activeOwner = owner ?? _captureConnectionOwner();
    bool isCurrent() => _isConnectionOwnerCurrent(activeOwner);
    await _runPostAuthSuccessStep(
      'ensure_deleted_sessions_loaded',
      () => _ensureDeletedSessionsLoaded(owner: activeOwner),
    );
    if (!isCurrent()) return;
    await _runPostAuthSuccessStep(
      'ensure_pending_read_states_loaded',
      _ensurePendingReadStatesLoaded,
    );
    if (!isCurrent()) return;
    await _runPostAuthSuccessStep(
      'sync_deleted_session_history_resets',
      _syncDeletedSessionHistoryResets,
    );
    if (!isCurrent()) return;
    await _runPostAuthSuccessStep(
      'start_restored_session_check',
      _startRestoredSessionCheck,
    );
    if (!isCurrent()) return;
    await _runPostAuthSuccessStep(
      'queue_deleted_session_read_clears',
      _queueDeletedSessionReadClears,
    );

    if (!isCurrent()) return;
    final generation = const Uuid().v4();
    await LocalDb.prepareSyncGeneration(
      generation,
      expectedUserId: activeOwner.userId,
    );
    if (!isCurrent()) return;
    var state = await LocalDb.getSyncState(expectedUserId: activeOwner.userId);
    if (!isCurrent()) return;
    if (state.bootstrapCursor <= 0) {
      if (_syncV2BootstrapCircuitOpen) {
        _allowReconnect = false;
        _setConnectionStage(ImConnectionStage.syncFailed);
        return;
      }
      final now = ImService.nowMsProvider();
      if (_syncV2BootstrapNextRetryAtMs > now) {
        _armSyncV2BootstrapRetry();
        return;
      }
      final bootstrapped = await _bootstrapSessionsForSyncV2(activeOwner);
      if (!isCurrent()) return;
      if (!bootstrapped) {
        return;
      }
      state = await LocalDb.getSyncState(expectedUserId: activeOwner.userId);
    }
    if (!isCurrent() ||
        !_isConnected.value ||
        !_isAuthenticated.value ||
        _channel == null) {
      return;
    }
    final sent = _sendSyncV2Resume(generation, state.committedCursor);
    if (!sent) return;
    await ImService.syncV2ResumeSentForTest?.call();
    if (!isCurrent()) return;

    await _runPostAuthSuccessStep(
      'backfill_pending_message_outbox',
      () => LocalDb.backfillPendingMessageOutbox(
        expectedUserId: activeOwner.userId,
      ),
    );
    if (!isCurrent()) return;

    await _runPostAuthSuccessStep(
      'flush_pending_session_reads',
      _flushPendingSessionReads,
    );
    if (!isCurrent()) return;
    await _runPostAuthSuccessStep(
      'flush_sync_outbox',
      () => _flushSyncOutbox(owner: activeOwner),
    );
    if (!isCurrent()) return;
    await _runPostAuthSuccessStep(
      'trigger_delegate_list',
      _triggerDelegateList,
    );
    if (!isCurrent()) return;
    _runPostAuthSuccessStepInBackground('trigger_friend_sync', () async {
      if (!isCurrent()) return;
      // Friend requests are not a chat-domain durable event yet. Keep their
      // independent cursor until the server event catalog includes them.
      await _triggerFriendSync(owner: activeOwner);
    });
    await _runPostAuthSuccessStep(
      'restore_current_session_realtime_state',
      _restoreCurrentSessionRealtimeState,
    );
    if (!isCurrent()) return;
    _redoSupersededSessionRefresh();
  }

  bool _sendSyncV2Resume(String generation, int committedCursor) {
    _syncV2Generation = generation;
    // The server answers every resume with at least one batch, so the window
    // always closes on a has_more=false batch of this generation.
    _syncV2CatchingUp = true;
    final sent = _sendPacket({
      'cmd': 'sync_resume',
      'seq': _nextActionSeq(),
      'payload': {
        'generation': generation,
        'committed_cursor': committedCursor.toString(),
        'capabilities': const ['sync_v2', 'compound_v1'],
      },
    }, requireAuthenticated: true);
    if (sent) {
      _lastSyncV2ResumeAtMs = ImService.nowMsProvider();
      debugPrint('📤 sync_resume cursor=$committedCursor');
    }
    return sent;
  }

  void _queueSyncV2ForegroundResume() {
    if (_syncV2ForegroundResumeQueued ||
        _syncV2Generation.isEmpty ||
        _syncV2CatchingUp) {
      return;
    }
    final lastResumeAtMs = _lastSyncV2ResumeAtMs;
    if (lastResumeAtMs != null &&
        ImService.nowMsProvider() - lastResumeAtMs <
            ImService._syncV2ForegroundResumeThrottle.inMilliseconds) {
      return;
    }
    final connectEpoch = _connectEpoch;
    final previousGeneration = _syncV2Generation;
    _syncV2ForegroundResumeQueued = true;
    // Serialize with batch persistence/ACKs. A fresh generation rejects any
    // old batches arriving after the resume; an epoch check prevents a queued
    // foreground request from running on a replacement connection.
    Future<void> resume() async {
      bool isCurrentConnection() =>
          connectEpoch == _connectEpoch &&
          previousGeneration == _syncV2Generation &&
          _isConnected.value &&
          _isAuthenticated.value;
      try {
        if (!isCurrentConnection() ||
            _realtimeAppState != 'foreground' ||
            _syncV2CatchingUp) {
          return;
        }
        final state = await LocalDb.getSyncState();
        if (!isCurrentConnection() || _realtimeAppState != 'foreground') return;
        final generation = const Uuid().v4();
        // Once the durable generation changes, finish installing it even if
        // the app goes back to the background during the DB write.
        await LocalDb.prepareSyncGeneration(generation);
        if (!isCurrentConnection()) return;
        _sendSyncV2Resume(generation, state.committedCursor);
      } catch (e) {
        if (connectEpoch != _connectEpoch) return;
        debugPrint('sync_v2 foreground resume failed: $e');
        _allowReconnect = true;
        _handleDisconnect(finalStage: ImConnectionStage.reconnecting);
      } finally {
        if (connectEpoch == _connectEpoch) {
          _syncV2ForegroundResumeQueued = false;
        }
      }
    }

    _downstreamQueue = _downstreamQueue.then<void>(
      (_) => resume(),
      onError: (_) => resume(),
    );
  }

  void _recordSyncV2BootstrapFailure() {
    _syncV2BootstrapFailures++;
    if (_syncV2BootstrapFailures >= ImService._syncV2BootstrapMaxAttempts) {
      _syncV2BootstrapCircuitOpen = true;
      _syncV2BootstrapNextRetryAtMs = 0;
      _syncV2BootstrapRetryTimer?.cancel();
      _syncV2BootstrapRetryTimer = null;
      _allowReconnect = false;
      _setConnectionStage(ImConnectionStage.syncFailed);
      final fields = <String, Object?>{
        'attempts': _syncV2BootstrapFailures,
        'retry_after_seconds': _syncV2BootstrapRetryAfterSeconds,
      };
      debugPrint(
        '[SyncV2Bootstrap] circuit_open '
        '${fields.entries.map((entry) => '${entry.key}=${entry.value}').join(' ')}',
      );
      Sentry.addBreadcrumb(
        Breadcrumb(
          category: 'sync_v2_bootstrap',
          message: 'bootstrap circuit opened',
          data: fields,
          level: SentryLevel.error,
        ),
      );
      unawaited(
        Sentry.captureMessage(
          'sync_v2 bootstrap circuit opened',
          level: SentryLevel.error,
        ),
      );
      return;
    }

    final exponent = (_syncV2BootstrapFailures - 1).clamp(0, 6);
    var delay = Duration(seconds: 1 << exponent);
    if (_syncV2BootstrapRetryAfterSeconds > delay.inSeconds) {
      delay = Duration(seconds: _syncV2BootstrapRetryAfterSeconds);
    }
    if (delay > ImService._syncV2BootstrapMaxRetryDelay) {
      delay = ImService._syncV2BootstrapMaxRetryDelay;
    }
    delay = ImService.syncV2BootstrapRetryDelayForTest ?? delay;
    _syncV2BootstrapNextRetryAtMs =
        ImService.nowMsProvider() + delay.inMilliseconds;
    debugPrint(
      '[SyncV2Bootstrap] retry_scheduled '
      'attempt=$_syncV2BootstrapFailures delay_ms=${delay.inMilliseconds}',
    );
    _armSyncV2BootstrapRetry();
  }

  void _armSyncV2BootstrapRetry() {
    if (_syncV2BootstrapCircuitOpen ||
        (_syncV2BootstrapRetryTimer?.isActive ?? false)) {
      return;
    }
    final epoch = _connectEpoch;
    final userId = LocalDb.activeUserId;
    final remainingMs =
        (_syncV2BootstrapNextRetryAtMs - ImService.nowMsProvider()).clamp(
          0,
          1 << 31,
        );
    _syncV2BootstrapRetryTimer = Timer(Duration(milliseconds: remainingMs), () {
      _syncV2BootstrapRetryTimer = null;
      if (epoch != _connectEpoch ||
          userId != LocalDb.activeUserId ||
          !_isConnected.value ||
          !_isAuthenticated.value ||
          _activeSyncMode != 'v2' ||
          _syncV2BootstrapCircuitOpen) {
        return;
      }
      unawaited(_handleSyncV2AuthSuccess());
    });
  }

  void _resetSyncV2BootstrapRetryState() {
    _syncV2BootstrapRetryTimer?.cancel();
    _syncV2BootstrapRetryTimer = null;
    _syncV2BootstrapFailures = 0;
    _syncV2BootstrapNextRetryAtMs = 0;
    _syncV2BootstrapRetryAfterSeconds = 0;
    _syncV2BootstrapCircuitOpen = false;
  }

  Future<bool> _bootstrapSessionsForSyncV2(_ImConnectionOwner owner) {
    final inFlight = _syncV2BootstrapInFlight;
    if (inFlight != null &&
        inFlight.owner.epoch == owner.epoch &&
        inFlight.owner.userId == owner.userId) {
      return inFlight.future;
    }
    late final Future<bool> flight;
    late final _SyncV2BootstrapFlight ownedFlight;
    flight = _runSyncV2Bootstrap(owner).whenComplete(() {
      if (identical(_syncV2BootstrapInFlight, ownedFlight)) {
        _syncV2BootstrapInFlight = null;
      }
    });
    ownedFlight = _SyncV2BootstrapFlight(owner: owner, future: flight);
    _syncV2BootstrapInFlight = ownedFlight;
    return flight;
  }

  Future<bool> _runSyncV2Bootstrap(_ImConnectionOwner owner) async {
    final sessionService = _sessionServiceOrNull();
    if (sessionService == null) return false;
    bool isCurrent() => _isConnectionOwnerCurrent(owner);
    try {
      var state = await LocalDb.getSyncState(expectedUserId: owner.userId);
      if (!isCurrent()) return false;

      // An empty page cursor with in_progress=1 means every page was durably
      // recorded and only final reconciliation/commit was interrupted.
      if (state.bootstrapInProgress && state.bootstrapPageCursor.isEmpty) {
        return await _finalizeSyncV2Bootstrap(
          state,
          owner: owner,
          isCurrent: isCurrent,
        );
      }

      var inProgress = state.bootstrapInProgress;
      var pageCursor = inProgress ? state.bootstrapPageCursor : '';
      var headCursor = inProgress ? state.bootstrapHeadCursor : 0;
      var snapshotCursor = inProgress ? state.bootstrapSnapshotCursor : 0;

      while (true) {
        final result = await sessionService.fetchSyncV2BootstrapPageResult(
          limit: ImService._syncV2BootstrapSessionLimit,
          cursor: pageCursor,
          headCursor: inProgress ? headCursor : null,
        );
        if (!isCurrent()) return false;
        _syncV2BootstrapRetryAfterSeconds = result.retryAfterSeconds;
        if (!result.success) {
          _recordSyncV2BootstrapFailure();
          return false;
        }
        if (result.hasMore &&
            (result.bootstrapCursor.isEmpty ||
                result.bootstrapCursor == pageCursor)) {
          throw const FormatException(
            'sync_v2 bootstrap page did not advance its cursor',
          );
        }
        if (inProgress) {
          if (result.syncHeadCursor != headCursor) {
            throw StateError(
              'sync_v2 bootstrap head changed '
              '$headCursor -> ${result.syncHeadCursor}',
            );
          }
        } else {
          headCursor = result.syncHeadCursor;
          snapshotCursor = result.cursor;
        }

        await _upsertSessionsFromServerSnapshots(
          result.snapshots,
          owner: owner,
        );
        if (!isCurrent()) return false;
        await _applySyncV2BootstrapRecentMessages(
          result.snapshots,
          owner: owner,
        );
        if (!isCurrent()) return false;

        final nextCursor = result.hasMore ? result.bootstrapCursor : '';
        await LocalDb.recordSyncBootstrapPage(
          sessionIds: result.snapshots.map((snapshot) => snapshot.sessionId),
          nextCursor: nextCursor,
          headCursor: headCursor,
          snapshotCursor: snapshotCursor,
          reset: !inProgress,
          expectedUserId: owner.userId,
        );
        if (!isCurrent()) return false;
        // The circuit breaker tracks consecutive failures of the current
        // page. Once a page is durably advanced, later failures must start a
        // fresh streak instead of accumulating across a long bootstrap.
        _resetSyncV2BootstrapRetryState();
        inProgress = true;
        pageCursor = nextCursor;
        if (!result.hasMore) break;
      }

      state = await LocalDb.getSyncState(expectedUserId: owner.userId);
      if (!isCurrent()) return false;
      return await _finalizeSyncV2Bootstrap(
        state,
        owner: owner,
        isCurrent: isCurrent,
      );
    } catch (error, stackTrace) {
      debugPrint('[SyncV2Bootstrap] attempt_failed error=$error');
      Sentry.addBreadcrumb(
        Breadcrumb(
          category: 'sync_v2_bootstrap',
          message: 'bootstrap attempt failed',
          data: {'error': error.toString()},
          level: SentryLevel.warning,
        ),
      );
      unawaited(Sentry.captureException(error, stackTrace: stackTrace));
      if (isCurrent()) {
        _syncV2BootstrapRetryAfterSeconds = 0;
        _recordSyncV2BootstrapFailure();
      }
      return false;
    }
  }

  Future<bool> _finalizeSyncV2Bootstrap(
    LocalSyncState state, {
    required _ImConnectionOwner owner,
    required bool Function() isCurrent,
  }) async {
    if (!state.bootstrapInProgress ||
        state.bootstrapPageCursor.isNotEmpty ||
        !isCurrent()) {
      return false;
    }
    final sessionIds = await LocalDb.getSyncBootstrapSessionIDs(
      expectedUserId: owner.userId,
    );
    if (!isCurrent()) return false;
    await _removeSessionsMissingFromServerSessionIds(sessionIds, owner: owner);
    if (!isCurrent()) return false;
    await LocalDb.markSyncBootstrapComplete(
      state.bootstrapSnapshotCursor,
      committedCursor: state.bootstrapHeadCursor,
      expectedUserId: owner.userId,
    );
    if (!isCurrent()) return false;
    await loadSessions(
      refreshFromServer: false,
      backfillMissingPeerIdentities: false,
    );
    if (!isCurrent()) return false;
    _resetSyncV2BootstrapRetryState();
    return true;
  }

  /// Persists the recent_messages a sync_head snapshot attached to each
  /// session, so the first enterSession renders completely from LocalDb
  /// instead of waiting for the history backfill.
  ///
  /// Best-effort on purpose: these messages sit before the bootstrap head and
  /// never replay as sync events, but a write failure must not fail the
  /// bootstrap itself — the session upsert and the cursor commit keep their
  /// original order, and the enterSession history reconcile/backfill remains
  /// the fallback for anything that did not land here.
  Future<void> _applySyncV2BootstrapRecentMessages(
    List<SessionSnapshot> snapshots, {
    required _ImConnectionOwner owner,
  }) async {
    final messages = <Map<String, dynamic>>[];
    for (final snapshot in snapshots) {
      if (snapshot.recentMessages.isEmpty) continue;
      final sid = snapshot.sessionId.trim();
      if (sid.isEmpty) continue;
      // Mirror the session upsert suppression: writing messages for a locally
      // deleted session would resurrect it through the message-only
      // projection path.
      if (_shouldSuppressDeletedSession(sid, snapshot.updatedAt)) continue;
      messages.addAll(snapshot.recentMessages);
    }
    if (messages.isEmpty) return;
    try {
      // One call, one transaction: msg_id-keyed upserts behind the entity
      // version barrier make bootstrap retries and later sync events
      // idempotent, so the input order (msg_id DESC per session) is
      // irrelevant to the outcome.
      final result = await LocalDb.applyArchiveMessages(
        messages,
        expectedUserId: owner.userId,
      );
      if (!result.persisted) {
        debugPrint('sync_v2 bootstrap recent_messages not persisted');
      }
    } catch (e) {
      debugPrint('sync_v2 bootstrap recent_messages apply failed: $e');
    }
  }

  Future<void> _handleSyncV2Batch(
    Map<String, dynamic> payload, {
    required _ImConnectionOwner owner,
  }) async {
    bool isCurrent() => _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return;
    if (_activeSyncMode != 'v2') return;
    final generation = payload['generation']?.toString().trim() ?? '';
    if (generation.isEmpty || generation != _syncV2Generation) {
      debugPrint(
        'sync_v2 ignored stale generation=$generation active=$_syncV2Generation',
      );
      return;
    }
    if (_syncV2ApplyingBatch) {
      // The server guarantees one unacknowledged batch. Receiving another is
      // a protocol violation; reconnect from the durable local cursor.
      debugPrint('sync_v2 received concurrent batch; reconnecting');
      _allowReconnect = true;
      _handleDisconnect(finalStage: ImConnectionStage.reconnecting);
      return;
    }

    _syncV2ApplyingBatch = true;
    try {
      final result = await LocalDb.applySyncBatch(
        payload,
        expectedUserId: owner.userId,
      );
      if (!isCurrent()) return;
      if (!result.persisted) {
        throw StateError('sync_v2 local database unavailable');
      }
      _reviveDeletedSessionsWithNewMessages(result.changedMessageRows);
      _publishSyncV2Changes(
        result,
        // Resume replays the durable log while this flag is still set.
        // Historical approval cards must not each raise a banner; only a
        // live batch after catch-up does. The flag is cleared after this
        // publish, so the closing has_more=false page stays silent too.
        notifyApprovalBanners: !_syncV2CatchingUp,
      );
      final sessionsChanged =
          result.changedSessionIds.isNotEmpty ||
          result.deletedSessionIds.isNotEmpty;
      final hasMore = _toBool(payload['has_more']);
      if (hasMore) _syncV2CatchingUp = true;
      if (_syncV2CatchingUp) {
        if (sessionsChanged) _syncV2SessionReloadDeferred = true;
        // A resume replays the durable event log batch by batch, and that log
        // carries every historical unread_set/read_state value. Publishing the
        // session projection after each batch makes the tab badge walk through
        // that history (3, 4, 0, 5, ...). Only the batch with has_more=false
        // carries the authoritative final snapshot, so the projection is
        // published once there; the bounded cap keeps a very long catch-up
        // from hiding progress entirely.
        if (hasMore &&
            _syncV2DeferredBatchCount < ImService._syncV2MaxDeferredBatches) {
          _syncV2DeferredBatchCount++;
        } else {
          _syncV2DeferredBatchCount = 0;
          if (!hasMore) _syncV2CatchingUp = false;
          if (_syncV2SessionReloadDeferred) {
            _syncV2SessionReloadDeferred = false;
            _scheduleSyncV2SessionReload(
              backfillMissingPeerIdentities: !hasMore,
              owner: owner,
            );
          }
        }
      } else if (sessionsChanged) {
        // Caught up: a live batch names every session it touched, so only
        // those rows are re-projected. A full reload per live batch decoded
        // every session row and latest message and kept an idle device busy.
        await _applySyncV2SessionDelta(result, owner: owner);
      }
      if (!isCurrent() ||
          !_isConnected.value ||
          !_isAuthenticated.value ||
          _channel == null ||
          generation != _syncV2Generation) {
        return;
      }
      _sendPacket({
        'cmd': 'sync_ack',
        'seq': _nextActionSeq(),
        'payload': {
          'generation': generation,
          'committed_cursor': result.committedCursor.toString(),
        },
      }, requireAuthenticated: true);
      _syncOutboxRetryStreak = 0;
      unawaited(_flushSyncOutbox());
    } catch (e, st) {
      if (!isCurrent()) return;
      debugPrint('sync_v2 batch apply failed: $e\n$st');
      // Do not ACK. A fresh connection resumes from the transactionally
      // committed cursor and deterministically replays this batch.
      _allowReconnect = true;
      _handleDisconnect(finalStage: ImConnectionStage.reconnecting);
    } finally {
      if (isCurrent()) {
        _syncV2ApplyingBatch = false;
      }
    }
  }

  /// Flushes a deferred projection reload when the catch-up cannot finish on
  /// this connection, so LocalDb never stays ahead of the in-memory sessions
  /// for the whole offline period.
  void _flushDeferredSyncV2SessionReload() {
    _syncV2DeferredBatchCount = 0;
    _syncV2CatchingUp = false;
    if (!_syncV2SessionReloadDeferred) return;
    _syncV2SessionReloadDeferred = false;
    _scheduleSyncV2SessionReload();
  }

  void _scheduleSyncV2SessionReload({
    bool backfillMissingPeerIdentities = false,
    _ImConnectionOwner? owner,
  }) {
    final activeOwner = owner ?? _captureConnectionOwner();
    if (!_isConnectionOwnerCurrent(activeOwner)) return;
    final existing = _syncV2SessionReloadFlight;
    if (existing != null &&
        existing.owner.epoch == activeOwner.epoch &&
        existing.owner.userId == activeOwner.userId) {
      existing.requested = true;
      existing.backfillRequested =
          existing.backfillRequested || backfillMissingPeerIdentities;
      return;
    }
    final flight = _SyncV2SessionReloadFlight(activeOwner)
      ..backfillRequested = backfillMissingPeerIdentities;
    _syncV2SessionReloadFlight = flight;
    unawaited(() async {
      try {
        do {
          flight.requested = false;
          final backfill = flight.backfillRequested;
          flight.backfillRequested = false;
          if (!_isConnectionOwnerCurrent(activeOwner)) return;
          // Private rows that arrived through v2 events carry no peer identity
          // (the event payload is the bare session model). The backfill is
          // already limited to unread private rows without a peer and to one
          // attempt per session, so running it once per finished catch-up
          // adds no periodic traffic.
          await _loadSessionsOwned(
            refreshFromServer: false,
            backfillMissingPeerIdentities: backfill,
            owner: activeOwner,
          );
          if (!_isConnectionOwnerCurrent(activeOwner)) return;
          await _syncDeferredSystemUnreadBadgeAfterAuthoritativeRefresh();
        } while (flight.requested && _isConnectionOwnerCurrent(activeOwner));
      } finally {
        if (identical(_syncV2SessionReloadFlight, flight)) {
          _syncV2SessionReloadFlight = null;
        }
      }
    }());
  }

  /// Re-projects only the sessions a live batch changed: two point reads per
  /// session through the same normalization as [loadSessions], one sort and
  /// one publish. Deleted ids are re-read too, so a session the batch removed
  /// drops out while one it removed and then refilled stays, as a full reload
  /// would decide.
  Future<void> _applySyncV2SessionDelta(
    LocalSyncApplyResult result, {
    required _ImConnectionOwner owner,
  }) async {
    bool isCurrent() => _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return;
    final sids = <String>{
      for (final sid in result.changedSessionIds) sid.trim(),
      for (final sid in result.deletedSessionIds) sid.trim(),
    }..remove('');
    if (sids.isEmpty) return;
    try {
      await _ensureDeletedSessionsLoaded(owner: owner);
      if (!isCurrent()) return;
      await _ensureRevokedSessionsLoaded(owner: owner);
      if (!isCurrent()) return;
      final projected = <String, SessionModel?>{};
      final suppressedDeleted = <String>{};
      final suppressedRevoked = <String>{};
      for (final sid in sids) {
        final sessionRow = await LocalDb.getSessionRecord(
          sid,
          expectedUserId: owner.userId,
        );
        await ImService.ownershipAwaitGateForTest?.call(
          'sync_v2_delta_session_row:$sid',
        );
        if (!isCurrent()) return;
        final previewMessage = await LocalDb.getLatestPreviewableMessage(
          sid,
          expectedUserId: owner.userId,
        );
        if (!isCurrent()) return;
        projected[sid] = _sessionFromLocalRows(
          sid,
          sessionRow: sessionRow,
          previewMessage: previewMessage,
          suppressedDeleted: suppressedDeleted,
          suppressedRevoked: suppressedRevoked,
        );
      }

      final previousUnread = <String, int>{};
      final next = <SessionModel>[];
      for (final session in sessions) {
        final sid = session.sessionId.trim();
        if (projected.containsKey(sid)) {
          previousUnread[sid] = session.unreadCount;
        } else {
          next.add(session);
        }
      }
      for (final session in projected.values) {
        if (session != null) next.add(session);
      }
      next.sort(SessionModel.compareByPriority);
      if (!isCurrent()) return;
      // Published right after the last read, like loadSessions: LocalDb runs
      // serially, so publishes land in read order and an older full snapshot
      // can never overwrite these rows.
      _applyLoadedSessionsSnapshot(next);

      // Rows that arrive through sync events carry no peer identity; ask for
      // it the way live V1 messages do, only when a peerless private
      // session's unread actually grew.
      for (final entry in projected.entries) {
        final session = entry.value;
        if (session == null ||
            session.type != 'private' ||
            session.isVisitor ||
            session.peerId.trim().isNotEmpty ||
            session.unreadCount <= (previousUnread[entry.key] ?? 0)) {
          continue;
        }
        _schedulePeerIdentityBackfillForPeerlessSession(entry.key);
      }
      await _purgeSuppressedLocalSessions(
        suppressedDeleted,
        suppressedRevoked,
        owner: owner,
      );
      if (!isCurrent()) return;
      await _syncDeferredSystemUnreadBadgeAfterAuthoritativeRefresh();
    } catch (e) {
      // The batch is already durable; never fail its ACK over the projection.
      debugPrint('sync_v2 session delta failed: $e');
    }
  }

  /// Brings a locally deleted session back once a message newer than the
  /// deletion arrives, matching the server's own list and unread rules
  /// (`VisibleAfterCutoffExistsSQL`), which ignore streaming placeholders.
  void _reviveDeletedSessionsWithNewMessages(List<Map<String, dynamic>> rows) {
    if (_locallyDeletedSessions.isEmpty) return;
    var revived = false;
    for (final row in rows) {
      final sid = row['session_id']?.toString().trim() ?? '';
      if (!isSessionLocallyDeleted(sid) ||
          _toInt(row['msg_type']) == 4 ||
          _toBool(row['is_revoked'])) {
        continue;
      }
      final createdAt = _normalizeMessageCreatedAt(_toInt(row['created_at']));
      if (_shouldAcceptDeletedSessionActivity(sid, createdAt)) revived = true;
    }
    // Sync events carry neither title nor peer for the re-created row.
    if (revived) unawaited(_refreshSessionsAfterInFlight());
  }

  void _publishSyncV2Changes(
    LocalSyncApplyResult result, {
    bool notifyApprovalBanners = false,
  }) {
    for (final reconciliation in result.reconciledSendMessages) {
      _publishSendMessageReconciliation(reconciliation);
    }
    final bySession = <String, List<Map<String, dynamic>>>{};
    for (final row in result.changedMessageRows) {
      final sid = row['session_id']?.toString().trim() ?? '';
      if (sid.isEmpty) continue;
      bySession.putIfAbsent(sid, () => <Map<String, dynamic>>[]).add(row);
    }
    for (final entry in bySession.entries) {
      final ids = entry.value
          .map((row) => row['msg_id']?.toString().trim() ?? '')
          .where((id) => id.isNotEmpty)
          .toList(growable: false);
      if (ids.isEmpty) continue;
      final maxCreatedAt = entry.value.fold<int>(0, (current, row) {
        final value = _normalizeMessageCreatedAt(_toInt(row['created_at']));
        return value > current ? value : current;
      });
      LocalDbChangeBus.instance.emitMessageChange(
        LocalMessagesInserted(
          sessionId: entry.key,
          msgIds: ids,
          maxCreatedAt: maxCreatedAt,
          rows: entry.value,
        ),
      );
      // Drop any cached window so a later re-enter loads from LocalDb
      // instead of restoring a pre-upsert snapshot. An open chat for this
      // session already merged via the bus event above; this only affects
      // idle / previously-viewed sessions (V1 push_msg has the same bus
      // publish, but leaveSession caches before the next enter).
      _cachedSessionWindows.remove(entry.key);
    }

    final currentSid = _currentSessionId.value?.trim() ?? '';
    for (final entry in result.deletedMessagesBySession.entries) {
      for (final msgId in entry.value) {
        LocalDbChangeBus.instance.emitMessageChange(
          LocalMessageRevoked(sessionId: entry.key, msgId: msgId),
        );
        if (entry.key == currentSid) {
          removeMessageFromCurrentSession(msgId);
        }
      }
    }
    for (final sid in result.changedSessionIds) {
      if (sid.isEmpty) continue;
      LocalDbChangeBus.instance.emitSessionChange(
        LocalSessionChanged(sessionId: sid),
      );
    }
    for (final sid in result.membershipChangedSessionIds) {
      _bumpSessionMemberEventVersion(sid);
    }
    for (final sid in result.accessRevokedSessionIds) {
      _markSessionAccessRevoked(sid, reason: 'sync_v2');
      unawaited(revokeSessionAccess(sid));
    }
    if (notifyApprovalBanners) {
      _notifyApprovalBannersForSyncRows(result.changedMessageRows);
    }
  }

  /// sync_v2 clients never receive push_msg or stream_finish. Those commands
  /// used to raise the in-app approval banner; the card now arrives here as a
  /// changed message row.
  void _notifyApprovalBannersForSyncRows(List<Map<String, dynamic>> rows) {
    for (final row in rows) {
      final msgId = row['msg_id']?.toString().trim() ?? '';
      final sid = row['session_id']?.toString().trim() ?? '';
      final content = row['content']?.toString() ?? '';
      final senderId = row['sender_id']?.toString() ?? '';
      if (msgId.isEmpty || sid.isEmpty) continue;
      if (!content.contains('grix://card/exec_approval')) continue;
      if (!_approvalBannerShownMsgIds.add(msgId)) continue;
      if (_isCurrentSession(sid) || _isMessageFromCurrentUser(senderId)) {
        continue;
      }
      final decoded = ChatMessageCardCodec.decodeFromMessage(content: content);
      if (decoded is! ChatExecApprovalCardData) {
        _approvalBannerShownMsgIds.remove(msgId);
        continue;
      }
      _notifyInAppCardBanner(
        sessionId: sid,
        sessionType: _sessionTypeForApprovalBanner(sid),
        approvalCard: decoded,
      );
    }
  }

  String _sessionTypeForApprovalBanner(String sessionId) {
    final sid = sessionId.trim();
    for (final session in sessions) {
      if (session.sessionId == sid) {
        final type = session.type.trim();
        if (type.isNotEmpty) return type;
      }
    }
    final hinted = _sessionTypeHints[sid];
    if (hinted != null && hinted.trim().isNotEmpty) return hinted.trim();
    return 'private';
  }

  void _publishSendMessageReconciliation(
    LocalSendMessageReconciliation reconciliation,
  ) {
    _cancelSendAckTimer(reconciliation.clientMsgId);
    _cachedSessionWindows.remove(reconciliation.sessionId);
    final pendingIndex = currentMessages.indexWhere(
      (message) => message.clientMsgId == reconciliation.clientMsgId,
    );
    final hadPendingInWindow = pendingIndex >= 0;
    final hadCanonicalInWindow = currentMessages.any(
      (message) => message.msgId == reconciliation.serverMsgId,
    );
    if (pendingIndex >= 0) {
      _removeUIMessage(currentMessages[pendingIndex].msgId);
    }
    if (reconciliation.deleted) {
      _removeUIMessage(reconciliation.serverMsgId);
      LocalDbChangeBus.instance.emitMessageChange(
        LocalMessageRevoked(
          sessionId: reconciliation.sessionId,
          msgId: reconciliation.serverMsgId,
        ),
      );
      return;
    }
    final row = reconciliation.authoritativeMessage;
    if (row != null &&
        reconciliation.sessionId == (_currentSessionId.value ?? '').trim()) {
      final canonical = MessageModel.fromJson(row);
      if (hadPendingInWindow ||
          hadCanonicalInWindow ||
          !_isBeyondDetachedWindowEnd(canonical, currentMessages)) {
        _upsertUIMessageInOrder(canonical);
      }
    }
    LocalDbChangeBus.instance.emitMessageChange(
      LocalMessageUpdated(
        sessionId: reconciliation.sessionId,
        msgId: reconciliation.serverMsgId,
        row: row,
      ),
    );
  }

  Future<void> _flushSyncOutbox({_ImConnectionOwner? owner}) async {
    final activeOwner = owner ?? _captureConnectionOwner();
    bool isCurrent() => _isConnectionOwnerCurrent(activeOwner);
    if (!isCurrent()) return;
    final existing = _syncOutboxFlushFlight;
    if (existing != null &&
        existing.owner.epoch == activeOwner.epoch &&
        existing.owner.userId == activeOwner.userId) {
      existing.requested = true;
      return;
    }
    final flight = _SyncOutboxFlushFlight(activeOwner);
    _syncOutboxFlushFlight = flight;
    try {
      do {
        flight.requested = false;
        await _flushSyncOutboxPass(activeOwner);
      } while (flight.requested && isCurrent());
    } finally {
      if (identical(_syncOutboxFlushFlight, flight)) {
        _syncOutboxFlushFlight = null;
      }
    }
  }

  Future<void> _flushSyncOutboxPass(_ImConnectionOwner owner) async {
    bool isCurrent() => _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return;
    _syncOutboxRetryTimer?.cancel();
    _syncOutboxRetryTimer = null;
    if (!_isConnected.value || !_isAuthenticated.value || _channel == null) {
      return;
    }
    final commands = await LocalDb.getPendingOutboxCommands(
      expectedUserId: owner.userId,
    );
    if (!isCurrent()) return;
    if (commands.isEmpty) return;
    var sentAny = false;
    for (final command in commands) {
      if (!isCurrent()) break;
      if (!_isConnected.value || !_isAuthenticated.value || _channel == null) {
        break;
      }
      if (_activeSyncMode != 'v2' &&
          !ImService._v1RestOutboxCommands.contains(command.commandKind)) {
        continue;
      }
      if (command.attemptCount >= ImService._syncOutboxMaxAttempts) {
        // A command that no receipt settled after this many sends will not be
        // settled by the next one either; stop the endless 30s resend loop.
        debugPrint(
          'sync outbox rejected after ${command.attemptCount} attempts '
          'kind=${command.commandKind} id=${command.commandId}',
        );
        await _rejectSyncOutboxCommand(command, owner: owner);
        if (!isCurrent()) return;
        continue;
      }
      final dispatch = await _dispatchSyncOutboxCommand(command);
      if (!isCurrent()) return;
      if (dispatch.terminal) {
        await _rejectSyncOutboxCommand(command, owner: owner);
        if (!isCurrent()) return;
        continue;
      }
      if (dispatch.accepted && _activeSyncMode != 'v2') {
        // These REST responses are returned only after the backend mutation
        // transaction commits. v1 has no sync event receipt, so the response
        // is the terminal durable acknowledgement for rollback compatibility.
        await LocalDb.acknowledgeOutboxCommand(
          command.commandId,
          expectedUserId: owner.userId,
        );
        if (!isCurrent()) return;
        continue;
      }
      final attempt = command.attemptCount + 1;
      final backoffSeconds = attempt <= 1
          ? 2
          : attempt == 2
          ? 5
          : attempt == 3
          ? 15
          : 30;
      await LocalDb.markOutboxAttempt(
        command.commandId,
        nextAttemptAt:
            DateTime.now().millisecondsSinceEpoch + backoffSeconds * 1000,
        expectedUserId: owner.userId,
      );
      if (!isCurrent()) return;
      sentAny = true;
      if (!dispatch.accepted) break;
    }
    if (sentAny) {
      if (!isCurrent()) return;
      _syncOutboxRetryStreak = (_syncOutboxRetryStreak + 1).clamp(0, 4);
      final retrySeconds = _syncOutboxRetryStreak <= 1
          ? 2
          : _syncOutboxRetryStreak == 2
          ? 5
          : _syncOutboxRetryStreak == 3
          ? 15
          : 30;
      _syncOutboxRetryTimer = Timer(
        Duration(seconds: retrySeconds),
        () => unawaited(_flushSyncOutbox(owner: owner)),
      );
    }
  }

  Future<void> _rejectSyncOutboxCommand(
    LocalOutboxCommand command, {
    required _ImConnectionOwner owner,
  }) async {
    if (!_isConnectionOwnerCurrent(owner)) return;
    final rejected = await LocalDb.rejectOutboxCommand(
      command,
      expectedUserId: owner.userId,
    );
    if (!rejected || !_isConnectionOwnerCurrent(owner)) return;
    if (command.commandKind == 'send_msg') {
      final clientMsgId = command.commandId.trim();
      if (clientMsgId.isNotEmpty) {
        final local = await LocalDb.getMessageByLocalSeq(
          clientMsgId,
          expectedUserId: owner.userId,
        );
        if (!_isConnectionOwnerCurrent(owner)) return;
        final dbStatus = local?['status']?.toString() ?? '';
        final currentIndex = currentMessages.indexWhere(
          (entry) => entry.clientMsgId == clientMsgId,
        );
        final memStatus = currentIndex != -1
            ? (currentMessages[currentIndex].status ?? '')
            : '';
        final effectiveStatus = dbStatus.isNotEmpty ? dbStatus : memStatus;
        if (effectiveStatus.startsWith('sending')) {
          final isDelegate =
              memStatus.contains('delegate') || dbStatus.contains('delegate');
          final failedStatus = isDelegate ? 'failed_delegate' : 'failed';
          await LocalDb.updateMessageStatusByLocalSeq(
            clientMsgId,
            failedStatus,
            expectedUserId: owner.userId,
          );
          if (!_isConnectionOwnerCurrent(owner)) return;
          if (currentIndex != -1) {
            currentMessages[currentIndex] = currentMessages[currentIndex]
                .copyWith(status: failedStatus);
          }
          _cancelSendAckTimer(clientMsgId);
          CustomToast.show('chat_send_nack_save_failed'.tr);
        }
      }
    }
    _clearRejectedOutboxOverrides(command);
    await _loadSessionsOwned(
      refreshFromServer: false,
      backfillMissingPeerIdentities: false,
      owner: owner,
    );
  }

  Future<void> _enqueueSyncOutboxAndFlush({
    required String commandId,
    required String commandKind,
    required Map<String, dynamic> payload,
  }) async {
    await LocalDb.enqueueOutboxCommand(
      commandId: commandId,
      commandKind: commandKind,
      payload: payload,
    );
    await _flushSyncOutbox();
  }

  Future<_SyncOutboxDispatchResult> _dispatchSyncOutboxCommand(
    LocalOutboxCommand command,
  ) async {
    final payload = Map<String, dynamic>.from(command.payload);
    final sessionService = _sessionServiceOrNull();
    switch (command.commandKind) {
      case 'session.pin':
        if (sessionService == null) {
          return const _SyncOutboxDispatchResult.retryable();
        }
        final result = await sessionService.setSessionPinnedResult(
          payload['session_id']?.toString() ?? '',
          isPinned: _toBool(payload['is_pinned']),
          commandId: command.commandId,
        );
        return _classifyOutboxHttpResult(
          success: result.code == 0,
          httpStatus: result.httpStatus,
          networkError: result.networkError,
        );
      case 'session.mute':
        if (sessionService == null) {
          return const _SyncOutboxDispatchResult.retryable();
        }
        final result = await sessionService.setSessionMutedResult(
          payload['session_id']?.toString() ?? '',
          isMuted: _toBool(payload['is_muted']),
          commandId: command.commandId,
        );
        return _classifyOutboxHttpResult(
          success: result.code == 0,
          httpStatus: result.httpStatus,
          networkError: result.networkError,
        );
      case 'message.revoke':
        if (sessionService == null) {
          return const _SyncOutboxDispatchResult.retryable();
        }
        final result = await sessionService.deleteMessageCommandResult(
          sessionId: payload['session_id']?.toString() ?? '',
          msgId: payload['msg_id']?.toString() ?? '',
          commandId: command.commandId,
        );
        return _classifyOutboxHttpResult(
          success: result.success,
          httpStatus: result.httpStatus,
          networkError: result.networkError,
        );
      case 'peer.pin':
        if (!Get.isRegistered<FriendService>()) {
          return const _SyncOutboxDispatchResult.retryable();
        }
        final result = await Get.find<FriendService>()
            .setFriendPinnedCommandResult(
              friendUserId: payload['peer_user_id']?.toString() ?? '',
              isPinned: _toBool(payload['is_pinned']),
              commandId: command.commandId,
            );
        return _classifyOutboxHttpResult(
          success: result.success,
          httpStatus: result.httpStatus,
          networkError: result.networkError,
        );
      case 'peer.mute':
        if (!Get.isRegistered<FriendService>()) {
          return const _SyncOutboxDispatchResult.retryable();
        }
        final result = await Get.find<FriendService>()
            .setFriendMutedCommandResult(
              friendUserId: payload['peer_user_id']?.toString() ?? '',
              isMuted: _toBool(payload['is_muted']),
              commandId: command.commandId,
            );
        return _classifyOutboxHttpResult(
          success: result.success,
          httpStatus: result.httpStatus,
          networkError: result.networkError,
        );
      default:
        payload['command_id'] = command.commandId;
        final sent = _sendPacket({
          'cmd': command.commandKind,
          'seq': _nextActionSeq(),
          'payload': payload,
        }, requireAuthenticated: true);
        return sent
            ? const _SyncOutboxDispatchResult.accepted()
            : const _SyncOutboxDispatchResult.retryable();
    }
  }

  _SyncOutboxDispatchResult _classifyOutboxHttpResult({
    required bool success,
    required int httpStatus,
    required bool networkError,
  }) {
    if (success) return const _SyncOutboxDispatchResult.accepted();
    if (networkError ||
        httpStatus == 0 ||
        httpStatus == 408 ||
        httpStatus == 429 ||
        httpStatus >= 500) {
      return const _SyncOutboxDispatchResult.retryable();
    }
    return const _SyncOutboxDispatchResult.terminal();
  }

  void _clearRejectedOutboxOverrides(LocalOutboxCommand command) {
    final payload = command.payload;
    final sid = payload['session_id']?.toString().trim() ?? '';
    if (sid.isNotEmpty) {
      _localPinOverrides.remove(sid);
    }
    final peerId = payload['peer_user_id']?.toString().trim() ?? '';
    if (peerId.isNotEmpty) {
      _peerMuteOverrides.remove(peerId);
      _peerMuteState.remove(peerId);
    }
    final sessionIds = payload['session_ids'];
    if (sessionIds is List) {
      for (final raw in sessionIds) {
        _localPinOverrides.remove(raw?.toString().trim() ?? '');
      }
    }
  }

  Future<bool> _revokeMessageThroughSync(String sessionId, String msgId) async {
    final sid = sessionId.trim();
    final mid = msgId.trim();
    if (sid.isEmpty || mid.isEmpty) return false;
    if (_activeSyncMode == 'v2') {
      final commandId = const Uuid().v4();
      await LocalDb.enqueueOutboxCommand(
        commandId: commandId,
        commandKind: 'message.revoke',
        payload: {'session_id': sid, 'msg_id': mid},
      );
      unawaited(_flushSyncOutbox());
      return true;
    }
    final sessionService = _sessionServiceOrNull();
    if (sessionService == null) return false;
    final success = await sessionService.deleteMessage(
      sessionId: sid,
      msgId: mid,
    );
    if (!success) return false;
    await applyLocalMessageRevoke(
      sessionId: sid,
      msgId: mid,
      dbOpLabel: 'deleteMessage(chat_revoke_success)',
    );
    return true;
  }
}
