part of 'im_service.dart';

extension _ImServiceSessions on ImService {
  Future<void> _loadSessionsOwned({
    bool refreshFromServer = true,
    bool backfillMissingPeerIdentities = true,
    _ImConnectionOwner? owner,
  }) async {
    final activeOwner = owner ?? _captureConnectionOwner();
    bool isCurrent() => _isConnectionOwnerCurrent(activeOwner);
    if (!isCurrent()) return;
    try {
      await _ensureDeletedSessionsLoaded(owner: activeOwner);
      if (!isCurrent()) return;
      await _ensureRevokedSessionsLoaded(owner: activeOwner);
      if (!isCurrent()) return;
      final dbSessions = await LocalDb.getSessions(
        expectedUserId: activeOwner.userId,
      );
      await ImService.ownershipAwaitGateForTest?.call('load_sessions_rows');
      if (!isCurrent()) return;
      final lastMsgs = await LocalDb.getLastMessages(
        expectedUserId: activeOwner.userId,
      );
      if (!isCurrent()) return;

      final sessionRows = <String, Map<String, dynamic>>{};
      for (final s in dbSessions) {
        final sid = (s['session_id'] ?? '').toString().trim();
        if (sid.isEmpty) continue;
        sessionRows[sid] = s;
      }
      final previewMessages = <String, Map<String, dynamic>>{};
      for (final entry in lastMsgs.entries) {
        final sid = entry.key.trim();
        if (sid.isEmpty) continue;
        previewMessages[sid] = entry.value;
      }

      final suppressedDeleted = <String>{};
      final suppressedRevoked = <String>{};
      final nextSessions = <SessionModel>[];
      for (final sid in {...sessionRows.keys, ...previewMessages.keys}) {
        final session = _sessionFromLocalRows(
          sid,
          sessionRow: sessionRows[sid],
          previewMessage: previewMessages[sid],
          suppressedDeleted: suppressedDeleted,
          suppressedRevoked: suppressedRevoked,
        );
        if (session != null) nextSessions.add(session);
      }
      nextSessions.sort(SessionModel.compareByPriority);
      if (!isCurrent()) return;
      // 读完库立刻同步发布，再清理被抑制的行：LocalDb 串行执行，发布顺序因此
      // 与读库顺序一致，读得早的整表快照不会盖掉之后 sync v2 增量投影发布的新行。
      _applyLoadedSessionsSnapshot(nextSessions);
      sessionsLoadTick.value++;
      await _purgeSuppressedLocalSessions(
        suppressedDeleted,
        suppressedRevoked,
        owner: activeOwner,
      );
      if (!isCurrent()) return;
    } catch (e) {
      debugPrint('Load sessions error: $e');
    }

    if (backfillMissingPeerIdentities) {
      if (!isCurrent()) return;
      unawaited(_backfillMissingPrivatePeerIdentities(owner: activeOwner));
    }

    if (refreshFromServer) {
      if (!isCurrent()) return;
      unawaited(
        _syncSessionsFromServerIfNeeded(
          force: true,
          limit: ImService._coldStartSessionSnapshotLimit,
          maxPages: ImService._coldStartSessionSnapshotMaxPages,
          fullSync: false,
          owner: activeOwner,
        ),
      );
    }
  }

  /// 把本地库里一个会话的行和它最近一条可预览消息投影成首页 [SessionModel]。
  ///
  /// 整表重载与 sync v2 在线增量投影共用这一套口径：类型、置顶/免打扰、未读、
  /// 标题、摘要与活跃时间的归一化只在这里做。被本地删除/撤销标记抑制的会话记入
  /// [suppressedDeleted]/[suppressedRevoked]，由调用方清理本地库；行和消息都没有
  /// （或都被抑制）时返回 null。
  SessionModel? _sessionFromLocalRows(
    String sid, {
    Map<String, dynamic>? sessionRow,
    Map<String, dynamic>? previewMessage,
    required Set<String> suppressedDeleted,
    required Set<String> suppressedRevoked,
  }) {
    Map<String, dynamic>? row;
    if (sessionRow != null) {
      final updatedAt = _requireIntLike(
        sessionRow['updated_at'] ?? 0,
        fieldName: 'sessions.updated_at',
      );
      if (_shouldSuppressDeletedSession(sid, updatedAt)) {
        suppressedDeleted.add(sid);
      } else if (_shouldSuppressAccessRevokedSession(sid)) {
        suppressedRevoked.add(sid);
      } else {
        row = Map<String, dynamic>.from(sessionRow);
        row['type'] = _normalizeSessionType(
          row['type']?.toString() ?? '',
          fallback: _sessionTypeHints[sid] ?? 'private',
        );
        row['is_pinned'] = _toBool(row['is_pinned']);
        row['is_muted'] = _toBool(row['is_muted']);
        row['friend_is_muted'] = _toBool(row['friend_is_muted']);
        row['pinned_at'] = _requireIntLike(
          row['pinned_at'] ?? 0,
          fieldName: 'sessions.pinned_at',
        );
        row['unread_count'] = _normalizeUnreadForSession(
          sid,
          _requireIntLike(
            row['unread_count'] ?? 0,
            fieldName: 'sessions.unread_count',
          ),
        );
        row['title'] = _normalizeStoredTitle(
          sid,
          row['title']?.toString() ?? '',
        );
        final lastMessageTime = _requireIntLike(
          row['last_message_time'] ?? 0,
          fieldName: 'sessions.last_message_time',
        );
        // 服务端会话快照的摘要已在服务端按聊天历史同口径过滤（per-user cutoff +
        // visible_to），是用户在聊天页能打开的消息，可直接展示。保留它作为预览兜底：
        // 新设备本地尚无消息时直接显示服务端摘要，本地一旦拉到更新消息再由下面的
        // 最近可预览消息覆盖，避免首页全是占位"..."。
        row['last_message'] = row['last_message']?.toString() ?? '';
        row['last_message_time'] = lastMessageTime;
      }
    }

    if (previewMessage != null) {
      final msgCreatedAt = _requireIntLike(
        previewMessage['created_at'] ?? 0,
        fieldName: 'messages.created_at',
      );
      if (_shouldSuppressDeletedSession(sid, msgCreatedAt)) {
        suppressedDeleted.add(sid);
      } else if (_shouldSuppressAccessRevokedSession(sid)) {
        suppressedRevoked.add(sid);
      } else {
        row ??= {
          'session_id': sid,
          'title': '',
          'type': _sessionTypeHints[sid] ?? 'private',
          'peer_id': '',
          'peer_type': 0,
          'peer_nickname': '',
          'peer_username': '',
          'updated_at': previewMessage['created_at'],
          'is_pinned': false,
          'is_muted': false,
          'pinned_at': 0,
          'unread_count': 0,
          'last_message': '',
          'last_message_time': 0,
        };
        final currentUpdatedAt = _requireIntLike(
          row['updated_at'] ?? 0,
          fieldName: 'sessions.updated_at',
        );
        if (msgCreatedAt > currentUpdatedAt) {
          row['updated_at'] = msgCreatedAt;
        }
        if (_shouldUseLatestLocalMessagePreview(
          row,
          localMessageCreatedAt: msgCreatedAt,
        )) {
          row['last_message'] = previewMessage['content'] ?? '';
          row['last_message_time'] = previewMessage['created_at'];
        }
      }
    }

    if (row == null) return null;
    final model = SessionModel.fromJson(row);
    return model.copyWith(
      // 落库的 is_visitor 是持久真值；内存集合只补本轮新到达、尚未写库的标记。
      isVisitor:
          model.isVisitor ||
          _visitorSessionIds.contains(model.sessionId.trim()),
    );
  }

  /// 清掉投影时被本地删除/撤销标记抑制的会话残留（事件或快照重新写回的行）。
  Future<void> _purgeSuppressedLocalSessions(
    Set<String> suppressedDeleted,
    Set<String> suppressedRevoked, {
    _ImConnectionOwner? owner,
  }) async {
    bool isCurrent() => owner == null || _isConnectionOwnerCurrent(owner);
    for (final sid in suppressedDeleted) {
      if (!isCurrent()) return;
      // The mark may have been lifted since the projection was read.
      if (!isSessionLocallyDeleted(sid)) continue;
      await LocalDb.deleteConversation(sid, expectedUserId: owner?.userId);
      if (!isCurrent()) return;
    }
    for (final sid in suppressedRevoked) {
      if (!isCurrent()) return;
      await LocalDb.deleteSessionRecord(sid, expectedUserId: owner?.userId);
      if (!isCurrent()) return;
    }
  }

  SessionService? _sessionServiceOrNull() {
    if (!Get.isRegistered<SessionService>()) return null;
    return Get.find<SessionService>();
  }

  /// 无对端身份的私聊会话又涨了未读时，立刻安排一次对端身份回填。
  ///
  /// 这类占位行的归组键退化成 `session:<sid>`，与服务端会话摘要的
  /// `private:<peerType>:<peerId>` 对不上：未读只会记进底部角标，列表那一行
  /// 却看不到——即"底部有数、列表没角标"。回填此前只挂在 loadSessions 之后，
  /// 安静期可能几十秒才来一次，这就是"等一会儿列表才出现未读"的由来。
  ///
  /// 触发条件收得很窄：私聊 + 非访客 + 仍无 peer + 本次确实增加了未读。
  /// 不新增定时器、不做轮询、不改任何刷新节流。
  ///
  /// 每个会话最多由消息触发 [ImService._peerIdentityBackfillMaxMessageTriggers]
  /// 次，无论那几次是成功、4003/4004 放弃还是网络抖动：只按"尝试过几次"计数，
  /// 回填才不会退化成每条消息一次网络请求。达到上限后该会话只剩 loadSessions
  /// 那条原有节奏，频率与改动前一致。
  ///
  /// 计数同时兼作 4003/4004 永久标记的有限次放行：那类会话通常是真的没了，
  /// 不能被每条新消息无限重打，但也不该被一次失败永久封死。
  void _schedulePeerIdentityBackfillForPeerlessSession(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    if (_visitorSessionIds.contains(sid)) return;
    final triggers = _peerIdentityBackfillMessageTriggerCount[sid] ?? 0;
    if (triggers >= ImService._peerIdentityBackfillMaxMessageTriggers) return;
    _peerIdentityBackfillMessageTriggerCount[sid] = triggers + 1;
    _peerIdentityBackfillAttempted.remove(sid);
    unawaited(_backfillMissingPrivatePeerIdentities());
  }

  /// 由消息/未读快照创建的本地私聊会话记录缺对端身份（peer_id 为空），
  /// 会话列表按对端归组时会失配，未读对账随之错位。这里按需补拉会话详情，
  /// 把对端身份回填到本地库与内存，使归组口径收敛。
  ///
  /// [triedInChain] 是本条续跑链上已经尝试过的 sid 集合（跨轮穿透）：
  /// pending 选取与续跑判断都要排除它。否则"前 6 个占位全部瞬时失败且
  /// 还有第 7 个"时，每轮都取到同样的失败 6 个、第 7 个永远排不进批次，
  /// 却又每轮都满足续跑条件——退化成饿死事件循环的自旋/请求风暴。
  /// 链外（下一次 loadSessions 新开一条链）瞬时失败仍可重试，语义不变。
  Future<void> _backfillMissingPrivatePeerIdentities({
    Set<String>? triedInChain,
    _ImConnectionOwner? owner,
  }) async {
    final activeOwner = owner ?? _captureConnectionOwner();
    bool isCurrent() => _isConnectionOwnerCurrent(activeOwner);
    if (!isCurrent()) return;
    final inFlightOwner = _peerIdentityBackfillOwner;
    if (_peerIdentityBackfillInFlight &&
        inFlightOwner != null &&
        inFlightOwner.epoch == activeOwner.epoch &&
        inFlightOwner.userId == activeOwner.userId) {
      return;
    }
    final sessionService = _sessionServiceOrNull();
    if (sessionService == null || !sessionService.isInitialized) return;
    final tried = triedInChain ?? <String>{};
    final pending = sessions
        .where(
          (s) =>
              s.type == 'private' &&
              !s.isVisitor &&
              s.peerId.trim().isEmpty &&
              s.unreadCount > 0 &&
              !tried.contains(s.sessionId.trim()) &&
              !_peerIdentityBackfillAttempted.contains(s.sessionId.trim()),
        )
        .take(ImService._peerIdentityBackfillBatchLimit)
        .toList();
    if (pending.isEmpty) return;
    // 本轮处理过的 sid：链内每轮并入 tried，保证链上每个 sid 至多尝试一次。
    final attemptedThisRun = pending
        .map((s) => s.sessionId.trim())
        .where((sid) => sid.isNotEmpty)
        .toSet();
    _peerIdentityBackfillInFlight = true;
    _peerIdentityBackfillOwner = activeOwner;
    try {
      final myUserId = activeOwner.userId?.trim() ?? '';
      var changed = false;
      for (final session in pending) {
        if (!isCurrent()) return;
        final sid = session.sessionId.trim();
        if (sid.isEmpty) continue;
        final detailResult = await sessionService.fetchSessionDetailResult(sid);
        if (!isCurrent()) return;
        final data = detailResult.data;
        if (data == null) {
          // 只有拿到明确的业务性失败（无权限/会话不存在）才放弃；网络抖动、
          // 服务端临时错误等留给下一轮 loadSessions 重试。API 层自带按会话
          // 的失败退避与请求排队，重试不会放大请求量。
          if (detailResult.code == 4003 || detailResult.code == 4004) {
            _peerIdentityBackfillAttempted.add(sid);
          }
          continue;
        }
        _peerIdentityBackfillAttempted.add(sid);
        if (_toInt(data['session_type']) != 1) continue;
        final members = data['members'];
        if (members is! List) continue;
        var peerId = '';
        var peerType = 0;
        var peerNickname = '';
        for (final member in members) {
          if (member is! Map) continue;
          final memberId = (member['member_id'] ?? '').toString().trim();
          if (memberId.isEmpty) continue;
          final memberType = _toInt(member['member_type']);
          if (memberType == 1 && memberId == myUserId) continue;
          peerId = memberId;
          peerType = memberType;
          peerNickname = (member['nickname'] ?? '').toString().trim();
          break;
        }
        if (peerId.isEmpty) continue;
        await _guardDbOp(
          LocalDb.updateSessionPeerIdentity(
            sid,
            peerId: peerId,
            peerType: peerType,
            peerNickname: peerNickname,
            expectedUserId: activeOwner.userId,
          ),
          op: 'updateSessionPeerIdentity(backfill)',
        );
        if (!isCurrent()) return;
        final idx = sessions.indexWhere((s) => s.sessionId == sid);
        if (idx >= 0) {
          final prev = sessions[idx];
          sessions[idx] = prev.copyWith(
            peerId: peerId,
            peerType: peerType,
            peerNickname: peerNickname.isNotEmpty
                ? peerNickname
                : prev.peerNickname,
          );
          changed = true;
        }
      }
      if (changed) {
        if (!isCurrent()) return;
        sessions.refresh();
      }
    } finally {
      if (identical(_peerIdentityBackfillOwner, activeOwner)) {
        _peerIdentityBackfillInFlight = false;
        _peerIdentityBackfillOwner = null;
      }
    }
    if (!isCurrent()) return;
    // 续跑：本轮进行期间新落库的无 peer 未读占位、或超出批量的剩余占位，
    // 不再干等下一次 loadSessions（安静期可能很久才来），立即再跑一轮，
    // 把"底部有未读数、列表无角标"的窗口收敛到一次网络往返。
    // 本链已尝试过的 sid（含瞬时失败）不再参与本轮续跑，仍走链外
    // loadSessions 的重试节奏，链长因此有界。
    tried.addAll(attemptedThisRun);
    final hasMorePending = sessions.any(
      (s) =>
          s.type == 'private' &&
          !s.isVisitor &&
          s.peerId.trim().isEmpty &&
          s.unreadCount > 0 &&
          !tried.contains(s.sessionId.trim()) &&
          !_peerIdentityBackfillAttempted.contains(s.sessionId.trim()),
    );
    if (hasMorePending) {
      unawaited(
        _backfillMissingPrivatePeerIdentities(
          triedInChain: tried,
          owner: activeOwner,
        ),
      );
    }
  }

  String _normalizeStoredTitle(String sessionId, String rawTitle) {
    final sid = sessionId.trim();
    final title = rawTitle.trim();
    if (title.isEmpty) return '';
    if (sid.isNotEmpty && title == sid) return '';
    return title;
  }

  String _normalizeSessionType(String type, {String fallback = 'private'}) {
    final normalized = type.trim().toLowerCase();
    if (normalized == 'group') return 'group';
    if (normalized == 'private') return 'private';
    return fallback;
  }

  String _normalizeSessionTypeFromWire(
    dynamic raw, {
    String fallback = 'private',
  }) {
    final iv = _toInt(raw);
    if (iv == 2) return 'group';
    if (iv == 1) return 'private';
    final text = raw?.toString().trim().toLowerCase() ?? '';
    if (text == 'group' || text == '2') return 'group';
    if (text == 'private' || text == '1') return 'private';
    return _normalizeSessionType(fallback);
  }

  bool _shouldUseLatestLocalMessagePreview(
    Map<String, dynamic> sessionRow, {
    required int localMessageCreatedAt,
  }) {
    final storedPreview = sessionRow['last_message']?.toString().trim() ?? '';
    if (storedPreview.isEmpty) {
      return true;
    }
    final storedPreviewTime = _requireIntLike(
      sessionRow['last_message_time'] ?? 0,
      fieldName: 'sessions.last_message_time',
    );
    if (storedPreviewTime <= 0) {
      // 无真实时间戳的预览来自没有可见消息时间的服务端会话快照。该摘要可作为
      // 预览兜底直接展示，但本地最新可见消息带有准确时间戳、且一定是用户拉到的
      // 最新内容，存在时以本地为准更精确。
      return true;
    }
    return localMessageCreatedAt >= storedPreviewTime;
  }

  Future<void> _syncSessionsFromServer({
    int limit = 200,
    int maxPages = 5,
    bool fullSync = true,
    _ImConnectionOwner? owner,
  }) async {
    final activeOwner = owner ?? _captureConnectionOwner();
    bool isCurrent() => _isConnectionOwnerCurrent(activeOwner);
    if (!isCurrent()) return;
    final sessionService = _sessionServiceOrNull();
    if (sessionService == null) return;
    await _ensureSessionSyncCursorLoaded(owner: activeOwner);
    if (!isCurrent()) return;
    await _ensureDeletedSessionsLoaded(owner: activeOwner);
    if (!isCurrent()) return;
    await _ensureRevokedSessionsLoaded(owner: activeOwner);
    if (!isCurrent()) return;

    final result = await sessionService.fetchSessionSnapshotsResult(
      limit: limit,
      maxPages: maxPages,
    );
    if (!isCurrent()) {
      _noteSupersededSessionRefresh(activeOwner);
      return;
    }
    final snapshots = result.snapshots;
    if (snapshots.isEmpty && !result.success) return;

    await _upsertSessionsFromServerSnapshots(snapshots, owner: activeOwner);
    if (!isCurrent()) {
      _noteSupersededSessionRefresh(activeOwner);
      return;
    }
    if (!fullSync) {
      _observeSessionWindowPaginationResult(result);
    }
    // 整表对账（删除本地多余会话）只有在快照确实拉完时才成立：会话数超过
    // limit*maxPages 时快照只覆盖最新一段，拿它比对会误删窗口外的本地会话。
    if (result.success && !result.hasMore && fullSync) {
      await _removeSessionsMissingFromServerSnapshots(
        snapshots,
        owner: activeOwner,
      );
      if (!isCurrent()) return;
    }
    await _loadSessionsOwned(refreshFromServer: false, owner: activeOwner);
    if (!isCurrent()) return;
    if (result.success) {
      _lastAuthoritativeSessionRefreshAtMs =
          DateTime.now().millisecondsSinceEpoch;
      // 拉取成功即可用服务端 cursor 作为后续增量 sync 的基线游标——增量 sync 要的
      // 是一个时间基线，不是一份完整快照：cursor 之后的新增/变更/删除都会由
      // /sessions/sync 补回来。会话量超过全量上限的账号也因此能切到增量，
      // 不必每次刷新都退回全量拉 maxPages 页。
      if (result.cursor > 0) {
        _observeSessionSyncCursor(result.cursor, owner: activeOwner);
      }
    }
    if (result.success && fullSync) {
      await _syncDeferredSystemUnreadBadgeAfterAuthoritativeRefresh();
    }
  }

  /// 增量同步：基于服务端 cursor 仅拉取变化的会话与被移除的会话，替代日常的全量
  /// /sessions/list 比对。无基线游标（首次 / 重置）时回退到全量拉取建立基线。
  /// 删除对账由服务端 deleted_session_ids 驱动，无需整表比对。
  Future<void> _syncSessionsIncremental() async {
    final owner = _captureConnectionOwner();
    bool isCurrent() => _isConnectionOwnerCurrent(owner);
    final existingOwner = _sessionSyncIncrementalOwner;
    if (_sessionSyncIncrementalInFlight &&
        existingOwner?.epoch == owner.epoch &&
        existingOwner?.userId == owner.userId) {
      return;
    }
    _sessionSyncIncrementalInFlight = true;
    _sessionSyncIncrementalOwner = owner;
    try {
      if (!isCurrent()) return;
      final sessionService = _sessionServiceOrNull();
      if (sessionService == null) return;
      await _ensureSessionSyncCursorLoaded(owner: owner);
      if (!isCurrent()) return;
      await _ensureDeletedSessionsLoaded(owner: owner);
      if (!isCurrent()) return;
      await _ensureRevokedSessionsLoaded(owner: owner);
      if (!isCurrent()) return;

      if (_lastSessionSyncCursor <= 0) {
        await _syncSessionsFromServer(
          limit: 200,
          maxPages: 5,
          fullSync: true,
          owner: owner,
        );
        return;
      }

      final result = await sessionService.fetchSessionSyncResult(
        since: _lastSessionSyncCursor,
        limit: 200,
      );
      if (!isCurrent()) return;
      if (!result.success) return;

      await _upsertSessionsFromServerSnapshots(result.snapshots, owner: owner);
      if (!isCurrent()) return;
      var changed = result.snapshots.isNotEmpty;
      for (final sid in result.deletedSessionIds) {
        final s = sid.trim();
        if (s.isEmpty) continue;
        await LocalDb.deleteSessionRecord(s, expectedUserId: owner.userId);
        if (!isCurrent()) return;
        _visitorSessionIds.remove(s);
        changed = true;
      }
      // 变更量超过单次上限：本页只覆盖最近的一段，剩下的没有续拉入口
      // （/sessions/sync 只有 since，没有 offset）。此时不能把游标推到服务端
      // 当前时刻，否则未拉到的那部分变更会被永久跳过；改用全量窗口刷新兜住，
      // 并由它重新建立基线游标。
      if (result.hasMore) {
        if (changed) {
          await _loadSessionsOwned(refreshFromServer: false, owner: owner);
          if (!isCurrent()) return;
        }
        await _syncSessionsFromServer(
          limit: 200,
          maxPages: 5,
          fullSync: true,
          owner: owner,
        );
        return;
      }
      if (result.cursor > 0) {
        _observeSessionSyncCursor(result.cursor, owner: owner);
      }
      if (changed) {
        await _loadSessionsOwned(refreshFromServer: false, owner: owner);
        if (!isCurrent()) return;
      }
      _lastAuthoritativeSessionRefreshAtMs =
          DateTime.now().millisecondsSinceEpoch;
    } finally {
      if (identical(_sessionSyncIncrementalOwner, owner)) {
        _sessionSyncIncrementalInFlight = false;
        _sessionSyncIncrementalOwner = null;
      }
    }
  }

  /// Sync events carry neither title nor peer, so a list refresh dropped by a
  /// connection change has to be repeated or those rows stay untitled.
  void _noteSupersededSessionRefresh(_ImConnectionOwner owner) {
    if (owner.userId == null || owner.userId != LocalDb.activeUserId) return;
    _sessionRefreshSuperseded = true;
    _redoSupersededSessionRefresh();
  }

  void _redoSupersededSessionRefresh() {
    if (!_sessionRefreshSuperseded ||
        _activeSyncMode != 'v2' ||
        !_isConnected.value ||
        !_isAuthenticated.value) {
      return;
    }
    _sessionRefreshSuperseded = false;
    unawaited(_refreshSessionsAfterInFlight());
  }

  /// Refreshes the list with data fetched after this call. An in-flight
  /// refresh may already have skipped sessions, so it is waited for, not
  /// reused.
  Future<void> _refreshSessionsAfterInFlight() async {
    final owner = _captureConnectionOwner();
    while (true) {
      final inFlight = _sessionsAuthoritativeRefreshFuture;
      final inFlightOwner = _sessionsAuthoritativeRefreshOwner;
      if (inFlight == null ||
          inFlightOwner?.epoch != owner.epoch ||
          inFlightOwner?.userId != owner.userId) {
        break;
      }
      try {
        await inFlight;
      } catch (_) {}
      if (!_isConnectionOwnerCurrent(owner)) return;
    }
    try {
      await _syncSessionsFromServerIfNeeded(
        force: true,
        limit: ImService._coldStartSessionSnapshotLimit,
        maxPages: ImService._coldStartSessionSnapshotMaxPages,
        fullSync: false,
        owner: owner,
      );
    } catch (e) {
      debugPrint('session refresh after in-flight failed: $e');
    }
  }

  Future<void> refreshSessionsNow() async {
    await _syncSessionsFromServerIfNeeded(
      force: true,
      limit: 200,
      maxPages: 5,
      fullSync: true,
    );
  }

  Future<void> refreshSessionsWindowNow() async {
    final inFlight = _sessionsAuthoritativeRefreshFuture;
    if (inFlight != null) {
      return inFlight;
    }
    final nowMs = DateTime.now().millisecondsSinceEpoch;
    if (_lastSessionWindowRefreshAttemptAtMs > 0 &&
        nowMs - _lastSessionWindowRefreshAttemptAtMs <
            ImService._sessionWindowRefreshMinInterval.inMilliseconds) {
      return;
    }
    _lastSessionWindowRefreshAttemptAtMs = nowMs;
    await _syncSessionsFromServerIfNeeded(
      force: true,
      limit: ImService._coldStartSessionSnapshotLimit,
      maxPages: ImService._coldStartSessionSnapshotMaxPages,
      fullSync: false,
    );
  }

  Future<void> refreshSessionsIfStale({
    Duration maxAge = const Duration(seconds: 45),
  }) async {
    final owner = _captureConnectionOwner();
    bool isCurrent() => _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return;
    if (sessions.isEmpty) {
      await refreshSessionsWindowNow();
      return;
    }
    if (_hasFreshAuthoritativeSessionSnapshot(maxAge)) {
      return;
    }
    // 已有增量基线游标 → 走轻量增量 sync（仅变化会话 + 删除列表），替代全量比对。
    await _ensureSessionSyncCursorLoaded(owner: owner);
    if (!isCurrent()) return;
    if (_lastSessionSyncCursor > 0) {
      await _syncSessionsIncremental();
      return;
    }
    // 尚无基线（首次 / 重置）→ 沿用窗口全量刷新，其成功路径会顺带建立基线游标，
    // 后续即可切到增量。
    await _syncSessionsFromServerIfNeeded(
      force: false,
      maxAge: maxAge,
      limit: ImService._coldStartSessionSnapshotLimit,
      maxPages: ImService._coldStartSessionSnapshotMaxPages,
      fullSync: false,
    );
  }

  bool get canLoadMoreSessionWindow {
    if (!_sessionWindowPaginationHasMore) return false;
    if (_sessionWindowPaginationInFlight) return false;
    final nowMs = DateTime.now().millisecondsSinceEpoch;
    return nowMs >= _sessionWindowPaginationNextAllowedAtMs;
  }

  Future<bool> loadMoreSessionWindowIfNeeded({bool force = false}) async {
    final owner = _captureConnectionOwner();
    bool isCurrent() => _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return false;
    final sessionService = _sessionServiceOrNull();
    if (sessionService == null) return false;
    if (!_sessionWindowPaginationHasMore) return false;
    if (_sessionWindowPaginationInFlight &&
        _sessionWindowPaginationOwner?.epoch == owner.epoch &&
        _sessionWindowPaginationOwner?.userId == owner.userId) {
      return false;
    }

    final nowMs = DateTime.now().millisecondsSinceEpoch;
    if (!force && nowMs < _sessionWindowPaginationNextAllowedAtMs) {
      return false;
    }

    _sessionWindowPaginationInFlight = true;
    _sessionWindowPaginationOwner = owner;
    try {
      final result = await sessionService.fetchSessionSnapshotPageResult(
        limit: ImService._sessionWindowPaginationLimit,
        offset: _sessionWindowPaginationNextOffset,
      );
      if (!isCurrent()) return false;
      if (!result.success) {
        _sessionWindowPaginationNextAllowedAtMs =
            DateTime.now().millisecondsSinceEpoch +
            (result.rateLimited
                ? ImService
                      ._sessionWindowPaginationRateLimitBackoff
                      .inMilliseconds
                : ImService
                      ._sessionWindowPaginationNetworkBackoff
                      .inMilliseconds);
        return false;
      }

      await _upsertSessionsFromServerSnapshots(result.snapshots, owner: owner);
      if (!isCurrent()) return false;
      _observeSessionWindowPaginationResult(result);
      await _loadSessionsOwned(refreshFromServer: false, owner: owner);
      if (!isCurrent()) return false;
      _sessionWindowPaginationNextAllowedAtMs =
          DateTime.now().millisecondsSinceEpoch +
          ImService._sessionWindowPaginationInterval.inMilliseconds;
      return result.snapshots.isNotEmpty;
    } finally {
      if (identical(_sessionWindowPaginationOwner, owner)) {
        _sessionWindowPaginationInFlight = false;
        _sessionWindowPaginationOwner = null;
      }
    }
  }

  void _observeSessionWindowPaginationResult(
    SessionSnapshotFetchResult result,
  ) {
    final nextOffset = result.nextOffset > 0
        ? result.nextOffset
        : result.snapshots.length;
    if (nextOffset > _sessionWindowPaginationNextOffset) {
      _sessionWindowPaginationNextOffset = nextOffset;
    }
    _sessionWindowPaginationHasMore = result.hasMore;
    if (!result.hasMore) {
      _sessionWindowPaginationNextAllowedAtMs = 0;
    }
  }

  Future<void> _upsertSessionsFromServerSnapshots(
    List<SessionSnapshot> snapshots, {
    _ImConnectionOwner? owner,
  }) async {
    if (snapshots.isEmpty) return;
    final activeOwner = owner ?? _captureConnectionOwner();
    bool isCurrent() => _isConnectionOwnerCurrent(activeOwner);
    await _ensureDeletedSessionsLoaded(owner: activeOwner);
    if (!isCurrent()) return;
    await _ensureRevokedSessionsLoaded(owner: activeOwner);
    if (!isCurrent()) return;

    final nowMs = DateTime.now().millisecondsSinceEpoch;
    for (final snapshot in snapshots) {
      if (!isCurrent()) return;
      final sid = snapshot.sessionId.trim();
      if (sid.isEmpty) continue;
      final type = _normalizeSessionType(snapshot.type);
      final normalizedTitle = _normalizeStoredTitle(sid, snapshot.title);
      var unread = snapshot.unreadCount < 0 ? 0 : snapshot.unreadCount;
      // If the user recently cleared/marked unread locally but the server
      // hasn't processed the read receipt yet, the server snapshot still
      // carries the stale count.  Use the local override instead.
      final localOverride = _localUnreadOverrides[sid];
      if (localOverride != null) {
        unread = localOverride.unreadCount;
      }
      // Current session always wins — the user is actively viewing it.
      if (_isCurrentSession(sid)) {
        unread = 0;
      }
      final peerId = snapshot.peerId.trim();
      final peerType = snapshot.peerType;
      final peerNickname = snapshot.peerNickname.trim();
      final peerUsername = snapshot.peerUsername.trim();
      var sessionPinnedAt = snapshot.isPinned ? snapshot.pinnedAt : 0;
      var sessionIsPinned = snapshot.isPinned;
      var friendIsPinned = snapshot.friendIsPinned;
      var friendPinnedAt = snapshot.friendPinnedAt;
      var friendIsMuted = snapshot.friendIsMuted;
      // `lastMessageTime` only covers messages after the server's cutoff, so a
      // later one arrived after the deletion. `updatedAt` cannot be used: the
      // deletion itself bumps it.
      if (!_shouldAcceptDeletedSessionActivity(sid, snapshot.lastMessageTime)) {
        continue;
      }
      final updatedAt = snapshot.updatedAt > 0 ? snapshot.updatedAt : nowMs;
      // If the user recently changed pin state locally but the server
      // snapshot hasn't caught up yet, preserve the local override.
      // Overrides stamp `pinnedAt` with the device millisecond clock while
      // the API returns server second-level timestamps (x1000), so the
      // timestamps never compare equal; matching `isPinned` alone is enough
      // to treat the server as caught up and clear the override.
      final localPin = _localPinOverrides[sid];
      var clearLocalPinOverride = false;
      if (localPin != null) {
        if (localPin.isFriendPin) {
          if (friendIsPinned == localPin.isPinned) {
            clearLocalPinOverride = true;
          } else {
            friendIsPinned = localPin.isPinned;
            friendPinnedAt = localPin.pinnedAt;
          }
        } else {
          if (sessionIsPinned == localPin.isPinned) {
            clearLocalPinOverride = true;
          } else {
            sessionIsPinned = localPin.isPinned;
            sessionPinnedAt = localPin.pinnedAt;
          }
        }
      }

      if (peerId.isNotEmpty) {
        friendIsMuted = _peerMuteOverrides[peerId] ?? friendIsMuted;
      }

      final persisted = await LocalDb.applySessionSnapshot(
        session: {
          'session_id': sid,
          'title': normalizedTitle,
          'type': type,
          'peer_id': peerId,
          'peer_type': peerType,
          'peer_nickname': peerNickname,
          'peer_username': peerUsername,
          'updated_at': updatedAt,
          'is_pinned': sessionIsPinned,
          'is_muted': snapshot.isMuted,
          'pinned_at': sessionPinnedAt,
          'friend_is_pinned': friendIsPinned,
          'friend_pinned_at': friendPinnedAt,
          'friend_is_muted': friendIsMuted,
          'is_visitor': snapshot.isVisitor,
          'visitor_site_id': snapshot.visitorSiteId,
          'visitor_site_domain': snapshot.visitorSiteDomain,
          'unread_count': unread,
          // 快照摘要是权威值：服务端已按与聊天页一致的口径（排除卡片与流式占位）取
          // 最后一条可预览消息，为空即该会话已无可预览消息（如被撤回/清历史），
          // 必须原样落库，否则撤回后的旧摘要会一直挂在会话列表上。
          'last_message': snapshot.lastMessage,
          // Session snapshot updated_at is not the last message timestamp: cards,
          // tool-status and other invisible messages bump it too. The list shows
          // `last_message_time` (last visible message) and only sorts by the
          // activity time, so keep the two apart. Stored verbatim like the
          // summary above — a recall/clear-history makes it move backwards, and
          // a newer local message overrides it in loadSessions.
          'last_message_time': snapshot.lastMessageTime,
        },
        sessionStateVersion: snapshot.sessionStateVersion,
        memberStateVersion: snapshot.memberStateVersion,
        expectedUserId: activeOwner.userId,
      );
      await ImService.sessionSnapshotPersistedForTest?.call(sid);
      if (!isCurrent()) return;
      if (!persisted) continue;
      _clearSessionLocalRevokedMark(sid);
      _clearSessionAccessRevokedReason(sid);
      if (clearLocalPinOverride) {
        _localPinOverrides.remove(sid);
      }
      if (peerId.isNotEmpty) {
        reconcilePeerMuteFromServer(peerId, snapshot.friendIsMuted);
      }
      _sessionTypeHints[sid] = type;
      if (snapshot.isVisitor) {
        _visitorSessionIds.add(sid);
      } else {
        _visitorSessionIds.remove(sid);
      }
    }
  }

  Future<void> _removeSessionsMissingFromServerSnapshots(
    List<SessionSnapshot> snapshots, {
    _ImConnectionOwner? owner,
  }) async {
    final expected = <String>{};
    for (final snapshot in snapshots) {
      final sid = snapshot.sessionId.trim();
      if (sid.isNotEmpty) {
        expected.add(sid);
      }
    }

    await _removeSessionsMissingFromServerSessionIds(expected, owner: owner);
  }

  Future<void> _removeSessionsMissingFromServerSessionIds(
    Set<String> expected, {
    _ImConnectionOwner? owner,
  }) async {
    bool isCurrent() => owner == null || _isConnectionOwnerCurrent(owner);
    final rows = await LocalDb.getSessions(expectedUserId: owner?.userId);
    if (!isCurrent()) return;
    for (final row in rows) {
      if (!isCurrent()) return;
      final sid = (row['session_id'] ?? '').toString().trim();
      if (sid.isEmpty || expected.contains(sid)) {
        continue;
      }
      await LocalDb.deleteSessionRecord(sid, expectedUserId: owner?.userId);
      if (!isCurrent()) return;
      _visitorSessionIds.remove(sid);
    }
  }

  Future<void> bindSessionDisplayTitle(
    String sessionId,
    String title, {
    String type = 'private',
    String peerId = '',
    int peerType = 0,
  }) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    final normalized = _normalizeStoredTitle(sid, title);
    if (normalized.isEmpty) return;
    await setSessionDisplayTitle(
      sid,
      normalized,
      type: type,
      peerId: peerId,
      peerType: peerType,
    );
  }

  Future<void> setSessionDisplayTitle(
    String sessionId,
    String title, {
    String type = 'private',
    String peerId = '',
    int peerType = 0,
  }) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    final normalized = _normalizeStoredTitle(sid, title);
    final normalizedType = _normalizeSessionType(type);
    _sessionTypeHints[sid] = normalizedType;
    _clearSessionLocalDeleteMark(sid);

    await LocalDb.upsertSessionTitle(sid, normalized, type: normalizedType);

    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx == -1) {
      if (normalized.isEmpty) return;
      _upsertSessionAndResortInMemory(
        SessionModel(
          sessionId: sid,
          title: normalized,
          type: normalizedType,
          peerId: peerId,
          peerType: peerType,
          updatedAt: DateTime.now().millisecondsSinceEpoch,
          isPinned: false,
          pinnedAt: 0,
          unreadCount: 0,
          lastMessageTime: 0,
        ),
      );
      return;
    }

    final prev = sessions[idx];
    if (prev.title == normalized) return;
    sessions[idx] = prev.copyWith(title: normalized);
  }

  String resolveSessionDisplayTitle(SessionModel session) {
    return resolveSessionDisplayTitleById(
      session.sessionId,
      fallbackTitle: session.title,
      type: session.type,
    );
  }

  String resolveSessionTypeById(
    String sessionId, {
    String fallback = 'private',
  }) {
    final sid = sessionId.trim();
    if (sid.isEmpty) {
      return _normalizeSessionType(fallback);
    }

    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx != -1) {
      return _normalizeSessionType(sessions[idx].type, fallback: fallback);
    }

    final hinted = _sessionTypeHints[sid];
    if (hinted != null && hinted.trim().isNotEmpty) {
      return _normalizeSessionType(hinted, fallback: fallback);
    }

    return _normalizeSessionType(fallback);
  }

  SessionModel? findSessionById(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return null;
    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx < 0) return null;
    return sessions[idx];
  }

  Future<void> syncPrivateAgentSessions(
    Map<String, String> currentAgentNames, {
    Map<String, String> previousAgentNames = const <String, String>{},
  }) async {
    if (currentAgentNames.isEmpty || sessions.isEmpty) {
      return;
    }

    final normalizedCurrent = <String, String>{};
    for (final entry in currentAgentNames.entries) {
      final agentId = entry.key.trim();
      final agentName = entry.value.trim();
      if (agentId.isEmpty || agentName.isEmpty) {
        continue;
      }
      normalizedCurrent[agentId] = agentName;
    }
    if (normalizedCurrent.isEmpty) {
      return;
    }

    final normalizedPrevious = <String, String>{};
    for (final entry in previousAgentNames.entries) {
      final agentId = entry.key.trim();
      final agentName = entry.value.trim();
      if (agentId.isEmpty || agentName.isEmpty) {
        continue;
      }
      normalizedPrevious[agentId] = agentName;
    }

    final updatedSessions = <SessionModel>[];
    for (var i = 0; i < sessions.length; i++) {
      final session = sessions[i];
      if (session.type != 'private' || session.peerType != 2) {
        continue;
      }

      final agentId = session.peerId.trim();
      final currentAgentName = normalizedCurrent[agentId];
      if (currentAgentName == null) {
        continue;
      }

      final previousAgentName = normalizedPrevious[agentId] ?? '';
      final nextSession = _syncPrivateAgentSessionSnapshot(
        session,
        currentAgentName: currentAgentName,
        previousAgentName: previousAgentName,
      );
      if (nextSession == null) {
        continue;
      }

      sessions[i] = nextSession;
      updatedSessions.add(nextSession);
    }

    for (final session in updatedSessions) {
      await LocalDb.upsertSession(session.toJson());
    }
  }

  SessionModel? _syncPrivateAgentSessionSnapshot(
    SessionModel session, {
    required String currentAgentName,
    required String previousAgentName,
  }) {
    final currentPeerNickname = session.peerNickname.trim();
    final nextPeerNickname = _syncPrivateAgentPeerNickname(
      currentPeerNickname: currentPeerNickname,
      currentAgentName: currentAgentName,
      previousAgentName: previousAgentName,
    );
    final nextTitle = _syncPrivateAgentSessionTitle(
      session,
      currentTitle: session.title.trim(),
      currentPeerNickname: currentPeerNickname,
      nextPeerNickname: nextPeerNickname,
      previousAgentName: previousAgentName,
    );

    if (nextPeerNickname == currentPeerNickname &&
        nextTitle == session.title.trim()) {
      return null;
    }

    return session.copyWith(title: nextTitle, peerNickname: nextPeerNickname);
  }

  String _syncPrivateAgentPeerNickname({
    required String currentPeerNickname,
    required String currentAgentName,
    required String previousAgentName,
  }) {
    if (currentPeerNickname.isEmpty) {
      return currentAgentName;
    }
    if (previousAgentName.isNotEmpty &&
        currentPeerNickname == previousAgentName) {
      return currentAgentName;
    }
    return currentPeerNickname;
  }

  String _syncPrivateAgentSessionTitle(
    SessionModel session, {
    required String currentTitle,
    required String currentPeerNickname,
    required String nextPeerNickname,
    required String previousAgentName,
  }) {
    final sid = session.sessionId.trim();
    if (currentTitle.isEmpty || currentTitle == sid) {
      return nextPeerNickname;
    }
    if (currentPeerNickname.isNotEmpty && currentTitle == currentPeerNickname) {
      return nextPeerNickname;
    }
    if (previousAgentName.isNotEmpty && currentTitle == previousAgentName) {
      return nextPeerNickname;
    }
    return currentTitle;
  }

  PeerPresenceState resolveSessionPeerPresence(String sessionId) {
    final session = findSessionById(sessionId);
    if (session == null || session.type != 'private') {
      return PeerPresenceState.unknown;
    }
    if (session.peerType != 2) {
      return PeerPresenceState.unknown;
    }
    return isAgentChannelOnline(session.peerId)
        ? PeerPresenceState.online
        : PeerPresenceState.offline;
  }

  bool isAgentChannelOnline(String agentId) {
    _agentStateExpiryTick.value;
    if (!_isConnected.value || !_isAuthenticated.value) {
      return false;
    }
    final normalizedAgentId = agentId.trim();
    if (normalizedAgentId.isEmpty) {
      return false;
    }
    final state = agentStates[normalizedAgentId];
    if (state == null) {
      return false;
    }
    if ((state['state']?.toString().trim() ?? '') != 'online') {
      return false;
    }
    final leaseUntil = _toInt(state['lease_until']);
    if (leaseUntil <= 0) {
      return false;
    }
    return DateTime.now().millisecondsSinceEpoch < leaseUntil;
  }

  bool hasAgentChannelState(String agentId) {
    _agentStateExpiryTick.value;
    final normalizedAgentId = agentId.trim();
    if (normalizedAgentId.isEmpty) {
      return false;
    }
    return agentStates.containsKey(normalizedAgentId);
  }

  bool hasSessionTypeHint(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return false;
    if (_sessionTypeHints.containsKey(sid)) return true;
    return sessions.any((s) => s.sessionId == sid);
  }

  bool _hasSessionDisplayTitle(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return false;
    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx == -1) return false;
    final normalized = _normalizeStoredTitle(sid, sessions[idx].title);
    return normalized.isNotEmpty;
  }

  bool hasSessionDisplayTitleById(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return false;
    return _hasSessionDisplayTitle(sid);
  }

  int getSessionMemberEventVersion(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return 0;
    return sessionMemberEventVersions[sid] ?? 0;
  }

  void _bumpSessionMemberEventVersion(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) {
      return;
    }
    sessionMemberEventVersions[sid] =
        (sessionMemberEventVersions[sid] ?? 0) + 1;
    _invalidateSessionDetailCache(sid);
  }

  void _invalidateSessionDetailCache(String sessionId) {
    if (!Get.isRegistered<SessionService>()) return;
    Get.find<SessionService>().invalidateSessionDetailCache(sessionId);
  }

  int getSessionAccessRevokedVersion(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return 0;
    return sessionAccessRevokedVersions[sid] ?? 0;
  }

  String getSessionAccessRevokedReason(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return '';
    return _sessionAccessRevokedReasons[sid] ?? '';
  }

  int getSessionReadVersion(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return 0;
    return sessionReadVersions[sid] ?? 0;
  }

  String getSessionReadCursor(String sessionId, String memberId) {
    final sid = sessionId.trim();
    final mid = memberId.trim();
    if (sid.isEmpty || mid.isEmpty) return '';
    final sessionState = _sessionReadCursorBySession[sid];
    if (sessionState == null) return '';
    return sessionState[mid] ?? '';
  }

  // 雪花消息号在 Web 端不能转 int（精度丢失），统一以字符串归一化：有效正值原样
  // 返回，非法/空值返回空串。
  String _parseServerMessageId(String rawMsgId) {
    final normalized = rawMsgId.trim();
    return _isValidMsgId(normalized) ? normalized : '';
  }

  String _resolveCurrentSessionReadBoundaryFromMemory(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty || sid != currentSessionId) {
      return '';
    }
    var maxMsgId = '';
    for (final message in currentMessages) {
      final parsed = _parseServerMessageId(message.msgId);
      if (_isValidMsgId(parsed) && _compareMsgId(parsed, maxMsgId) > 0) {
        maxMsgId = parsed;
      }
    }
    return maxMsgId;
  }

  Future<String> _resolveSessionReadBoundary(String sessionId) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return '';

    final currentBoundary = _resolveCurrentSessionReadBoundaryFromMemory(sid);
    if (_isValidMsgId(currentBoundary)) {
      return currentBoundary;
    }

    return LocalDb.getLatestServerMessageId(sid);
  }

  Future<void> _queueSessionReadByKnownBoundary(String sessionId) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    final lastReadMsgId = await _resolveSessionReadBoundary(sid);
    if (!_isValidMsgId(lastReadMsgId)) return;
    _markSessionReadRemote(sid, lastReadMsgId: lastReadMsgId);
  }

  String resolveSessionDisplayTitleById(
    String sessionId, {
    String fallbackTitle = '',
    String type = 'private',
  }) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return '';

    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx != -1) {
      final session = sessions[idx];
      // 私聊会话优先返回 peer 显示名（peerNickname/peerUsername），
      // 与左侧会话列表 _getConversationPrimaryTitle 保持一致；
      // session.title 仅作为最终回退。
      if (session.type == 'private') {
        final peerNickname = session.peerNickname.trim();
        if (peerNickname.isNotEmpty) return peerNickname;
        final peerUsername = session.peerUsername.trim();
        if (peerUsername.isNotEmpty) return peerUsername;
      }
      final normalizedFromSession = _normalizeStoredTitle(sid, session.title);
      if (normalizedFromSession.isNotEmpty) {
        return normalizedFromSession;
      }
      // 私聊会话：session.title 为空时回退到 peerNickname/peerUsername，
      // 与聊天页 AppBar 标题解析保持一致。
      if (session.type == 'private') {
        final peerNickname = session.peerNickname.trim();
        if (peerNickname.isNotEmpty) return peerNickname;
        final peerUsername = session.peerUsername.trim();
        if (peerUsername.isNotEmpty) return peerUsername;
      }
      type = session.type;
    }

    final normalizedFallback = _normalizeStoredTitle(sid, fallbackTitle);
    if (normalizedFallback.isNotEmpty) {
      return normalizedFallback;
    }

    return sid;
  }

  void clearUnread(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    LocalDb.clearUnread(sid);
    _localUnreadOverrides[sid] = _LocalUnreadOverride(
      unreadCount: 0,
      setAtMs: DateTime.now().millisecondsSinceEpoch,
    );
    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx != -1 && sessions[idx].unreadCount != 0) {
      sessions[idx] = sessions[idx].copyWith(unreadCount: 0);
    }
    unawaited(_queueSessionReadByKnownBoundary(sid));
    _syncSystemUnreadBadgeFromLocalAction();
  }

  void markUnread(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    LocalDb.setUnreadCount(sid, 1);
    _localUnreadOverrides[sid] = _LocalUnreadOverride(
      unreadCount: 1,
      setAtMs: DateTime.now().millisecondsSinceEpoch,
    );
    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx != -1) {
      sessions[idx] = sessions[idx].copyWith(unreadCount: 1);
    }
    _syncSystemUnreadBadgeFromLocalAction();
  }

  Future<void> _setSessionUnreadCountLocal(
    String sessionId,
    int unreadCount, {
    _ImConnectionOwner? owner,
  }) async {
    bool isCurrent() => owner == null || _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return;
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    // If there is a local override (clearUnread/markUnread), the server's
    // authoritative count may be stale — honour the local override instead.
    final override = _localUnreadOverrides[sid];
    final effectiveUnread = override != null
        ? override.unreadCount
        : unreadCount;
    final normalizedUnread = _normalizeUnreadForSession(sid, effectiveUnread);
    await _guardDbOp(
      LocalDb.setUnreadCount(
        sid,
        normalizedUnread,
        expectedUserId: owner?.userId,
      ),
      op: 'setUnreadCount(local)',
    );
    if (!isCurrent()) return;
    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx != -1) {
      sessions[idx] = sessions[idx].copyWith(unreadCount: normalizedUnread);
      _resortSessionsInMemory();
    }
  }

  /// 批量同步服务端未读：单次内存发布 + 单事务 DB。
  Future<void> syncSessionUnreadCountsFromServerBatch(
    Iterable<SessionModel> serverSessions,
  ) async {
    final updates = <String, int>{};
    for (final session in serverSessions) {
      final sid = session.sessionId.trim();
      if (sid.isEmpty) continue;
      final override = _localUnreadOverrides[sid];
      final effectiveUnread = override != null
          ? override.unreadCount
          : session.unreadCount;
      updates[sid] = _normalizeUnreadForSession(sid, effectiveUnread);
    }
    if (updates.isEmpty) return;

    final next = List<SessionModel>.of(sessions);
    var changed = false;
    for (var i = 0; i < next.length; i++) {
      final unread = updates[next[i].sessionId];
      if (unread == null || next[i].unreadCount == unread) continue;
      next[i] = next[i].copyWith(unreadCount: unread);
      changed = true;
    }
    if (changed) {
      if (next.length > 1) {
        next.sort(SessionModel.compareByPriority);
      }
      // 一次赋值，只触发一次 sessions Rx（随后列表 debounce 对齐至多一次）。
      sessions.value = next;
    }

    await _guardDbOp(
      LocalDb.setUnreadCounts(updates),
      op: 'setUnreadCounts(batch)',
    );
  }

  Future<bool> setSessionPinned(
    String sessionId, {
    required bool isPinned,
  }) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return false;
    final now = DateTime.now().millisecondsSinceEpoch;
    var effectivePinnedAt = isPinned ? now : 0;
    if (_activeSyncMode == 'v2') {
      final commandId = const Uuid().v4();
      final previous = sessions.firstWhereOrNull((s) => s.sessionId == sid);
      await LocalDb.applySessionCommandWithOutbox(
        sessionId: sid,
        sessionValues: {
          'is_pinned': isPinned ? 1 : 0,
          'pinned_at': effectivePinnedAt,
        },
        commandId: commandId,
        commandKind: 'session.pin',
        payload: {
          'session_id': sid,
          'is_pinned': isPinned,
          'previous_is_pinned': previous?.isPinned ?? false,
          'previous_pinned_at': previous?.pinnedAt ?? 0,
        },
      );
      unawaited(_flushSyncOutbox());
    } else {
      final sessionService = _sessionServiceOrNull();
      if (sessionService == null) return false;
      final result = await sessionService.setSessionPinnedResult(
        sid,
        isPinned: isPinned,
      );
      if (result.code != 0) return false;
      effectivePinnedAt = isPinned
          ? (result.pinnedAt > 0 ? result.pinnedAt : now)
          : 0;
      await LocalDb.setSessionPinned(
        sid,
        isPinned: isPinned,
        pinnedAt: effectivePinnedAt,
      );
    }

    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx >= 0) {
      sessions[idx] = sessions[idx].copyWith(
        isPinned: isPinned,
        pinnedAt: effectivePinnedAt,
      );
      _resortSessionsInMemory();
    }
    // Register local pin override so that subsequent server syncs
    // don't overwrite this pin state until the server catches up.
    _localPinOverrides[sid] = _LocalPinOverride(
      isPinned: isPinned,
      isFriendPin: false,
      pinnedAt: effectivePinnedAt,
      setAtMs: now,
    );
    return true;
  }

  Future<void> applyLocalFriendPin({
    required List<String> sessionIds,
    required bool isPinned,
    required int pinnedAt,
  }) async {
    final effectivePinnedAt = isPinned
        ? (pinnedAt > 0 ? pinnedAt : DateTime.now().millisecondsSinceEpoch)
        : 0;
    final result = await _writeFriendPinLocal(
      sessionIds: sessionIds,
      isPinned: isPinned,
      pinnedAt: effectivePinnedAt,
    );
    if (result.ids.isEmpty) return;
    registerFriendPinOverrides(
      result.ids,
      isPinned: isPinned,
      pinnedAt: effectivePinnedAt,
    );
    if (result.wrote) {
      _resortSessionsInMemory();
    }
  }

  Future<bool> setPeerPinned({
    required String peerId,
    required List<String> sessionIds,
    required bool isPinned,
  }) async {
    final peer = peerId.trim();
    final ids = sessionIds
        .map((id) => id.trim())
        .where((id) => id.isNotEmpty)
        .toSet()
        .toList(growable: false);
    if (peer.isEmpty || ids.isEmpty) return false;
    final pinnedAt = isPinned ? DateTime.now().millisecondsSinceEpoch : 0;
    if (_activeSyncMode == 'v2') {
      final commandId = const Uuid().v4();
      final previousStates = <Map<String, dynamic>>[
        for (final session in sessions)
          if (ids.contains(session.sessionId))
            {
              'session_id': session.sessionId,
              'is_pinned': session.friendIsPinned,
              'pinned_at': session.friendPinnedAt,
            },
      ];
      await LocalDb.applyPeerCommandWithOutbox(
        sessionIds: ids,
        sessionValues: {
          'friend_is_pinned': isPinned ? 1 : 0,
          'friend_pinned_at': pinnedAt,
        },
        commandId: commandId,
        commandKind: 'peer.pin',
        payload: {
          'peer_user_id': peer,
          'is_pinned': isPinned,
          'session_ids': ids,
          'previous_states': previousStates,
        },
      );
      _applyOptimisticPeerPinInMemory(
        sessionIds: ids,
        isPinned: isPinned,
        pinnedAt: pinnedAt,
      );
      unawaited(_flushSyncOutbox());
      return true;
    } else {
      final friendService = Get.isRegistered<FriendService>()
          ? Get.find<FriendService>()
          : null;
      if (friendService == null ||
          !await friendService.setFriendPinned(
            friendUserId: peer,
            isPinned: isPinned,
          )) {
        return false;
      }
    }
    await applyLocalFriendPin(
      sessionIds: ids,
      isPinned: isPinned,
      pinnedAt: pinnedAt,
    );
    return true;
  }

  void _applyOptimisticPeerPinInMemory({
    required List<String> sessionIds,
    required bool isPinned,
    required int pinnedAt,
  }) {
    final ids = sessionIds.toSet();
    registerFriendPinOverrides(
      ids.toList(growable: false),
      isPinned: isPinned,
      pinnedAt: pinnedAt,
    );
    for (var i = 0; i < sessions.length; i++) {
      if (!ids.contains(sessions[i].sessionId)) continue;
      sessions[i] = sessions[i].copyWith(
        friendIsPinned: isPinned,
        friendPinnedAt: pinnedAt,
      );
    }
    _resortSessionsInMemory();
  }

  Future<void> applyLocalFriendMute({
    required String peerId,
    required List<String> sessionIds,
    required bool isMuted,
  }) async {
    final normalizedPeer = peerId.trim();
    if (normalizedPeer.isNotEmpty) {
      _peerMuteState[normalizedPeer] = isMuted;
      _peerMuteOverrides[normalizedPeer] = isMuted;
    }

    final ids = <String>{};
    for (final raw in sessionIds) {
      final sid = raw.trim();
      if (sid.isNotEmpty) ids.add(sid);
    }
    if (normalizedPeer.isNotEmpty) {
      for (final session in sessions) {
        if (session.type == 'private' &&
            session.peerId.trim() == normalizedPeer) {
          ids.add(session.sessionId);
        }
      }
    }
    if (ids.isEmpty) return;

    var wrote = false;
    for (final sid in ids) {
      final idx = sessions.indexWhere((s) => s.sessionId == sid);
      if (idx >= 0 && sessions[idx].friendIsMuted == isMuted) {
        continue;
      }
      await LocalDb.setFriendMuted(sid, isMuted: isMuted);
      wrote = true;
      if (idx >= 0) {
        sessions[idx] = sessions[idx].copyWith(friendIsMuted: isMuted);
      }
    }
    if (wrote) {
      _resortSessionsInMemory();
    }
  }

  Future<bool> setPeerMuted({
    required String peerId,
    required List<String> sessionIds,
    required bool isMuted,
  }) async {
    final peer = peerId.trim();
    final ids = sessionIds
        .map((id) => id.trim())
        .where((id) => id.isNotEmpty)
        .toSet()
        .toList(growable: false);
    if (peer.isEmpty || ids.isEmpty) return false;
    if (_activeSyncMode == 'v2') {
      final commandId = const Uuid().v4();
      final previousStates = <Map<String, dynamic>>[
        for (final session in sessions)
          if (ids.contains(session.sessionId))
            {
              'session_id': session.sessionId,
              'is_muted': session.friendIsMuted,
            },
      ];
      await LocalDb.applyPeerCommandWithOutbox(
        sessionIds: ids,
        sessionValues: {'friend_is_muted': isMuted ? 1 : 0},
        commandId: commandId,
        commandKind: 'peer.mute',
        payload: {
          'peer_user_id': peer,
          'is_muted': isMuted,
          'session_ids': ids,
          'previous_states': previousStates,
        },
      );
      _applyOptimisticPeerMuteInMemory(
        peerId: peer,
        sessionIds: ids,
        isMuted: isMuted,
      );
      unawaited(_flushSyncOutbox());
      return true;
    } else {
      final friendService = Get.isRegistered<FriendService>()
          ? Get.find<FriendService>()
          : null;
      if (friendService == null ||
          !await friendService.setFriendMuted(
            friendUserId: peer,
            isMuted: isMuted,
          )) {
        return false;
      }
    }
    await applyLocalFriendMute(peerId: peer, sessionIds: ids, isMuted: isMuted);
    return true;
  }

  void _applyOptimisticPeerMuteInMemory({
    required String peerId,
    required List<String> sessionIds,
    required bool isMuted,
  }) {
    _peerMuteState[peerId] = isMuted;
    _peerMuteOverrides[peerId] = isMuted;
    final ids = sessionIds.toSet();
    for (var i = 0; i < sessions.length; i++) {
      final session = sessions[i];
      final matchesPeer =
          session.type == 'private' && session.peerId.trim() == peerId;
      if (!matchesPeer && !ids.contains(session.sessionId)) continue;
      sessions[i] = session.copyWith(friendIsMuted: isMuted);
    }
    _resortSessionsInMemory();
  }

  Future<({List<String> ids, bool wrote})> _writeFriendPinLocal({
    required List<String> sessionIds,
    required bool isPinned,
    required int pinnedAt,
  }) async {
    final normalizedIds = <String>[];
    for (final raw in sessionIds) {
      final sid = raw.trim();
      if (sid.isEmpty || normalizedIds.contains(sid)) continue;
      normalizedIds.add(sid);
    }
    var wrote = false;
    for (final sid in normalizedIds) {
      final idx = sessions.indexWhere((s) => s.sessionId == sid);
      if (idx >= 0) {
        final prev = sessions[idx];
        final alreadyMatches =
            prev.friendIsPinned == isPinned &&
            (isPinned ? prev.friendPinnedAt == pinnedAt : true);
        if (alreadyMatches) {
          continue;
        }
      }
      await LocalDb.setFriendPinned(
        sid,
        isPinned: isPinned,
        pinnedAt: pinnedAt,
      );
      wrote = true;
      if (idx >= 0) {
        sessions[idx] = sessions[idx].copyWith(
          friendIsPinned: isPinned,
          friendPinnedAt: pinnedAt,
        );
      }
    }
    return (ids: normalizedIds, wrote: wrote);
  }

  /// Persist `/sessions/conversations` identity fields into LocalDb.
  ///
  /// The conversation list API only filled UI memory, so a conversation that
  /// never went through session-window sync had no `sessions` row at all and
  /// local search could never find it. Write the summary's identity fields
  /// back so search sees every conversation the list page already shows.
  ///
  /// Only identity/display fields are written: `title`, `peer_*`,
  /// `updated_at`, `last_message` and `last_message_time`. Counters and flags
  /// with their own reconciliation (`unread_count`, `is_pinned`,
  /// `friend_is_*`, `is_muted`) are never touched here — `upsertSession`
  /// merges the patch onto the existing row, so their stored values survive.
  ///
  /// Locally deleted or access-revoked sessions stay suppressed, same as the
  /// session-window snapshot path, so this never resurrects a row the user
  /// already removed. Rows are only written when a field actually changes, so
  /// repeated refreshes are idempotent and cause no extra writes.
  Future<void> persistConversationSummaryIdentities(
    List<ConversationSummaryModel> items,
  ) async {
    if (items.isEmpty) return;
    await _ensureDeletedSessionsLoaded();
    await _ensureRevokedSessionsLoaded();

    var visitorFlagChanged = false;
    final privateSummaryPeersById = <String, SessionModel?>{};
    for (final summary in items) {
      final latest = summary.toLatestSessionModel();
      final sid = latest.sessionId.trim();
      if (sid.isEmpty) continue;
      if (_shouldSuppressDeletedSession(sid, latest.updatedAt)) continue;
      if (_shouldSuppressAccessRevokedSession(sid)) continue;

      // 访客标记必须跟会话一起落库：它曾经只存在内存集合里，冷启动从本地
      // 重建列表时整行退化成「type=private、peer_id 为空」的占位，既不并入
      // 合成的访客行，又会被对端身份回填当成普通私聊去补拉详情（widget
      // 会话服务端本来就不下发成员）。摘要自带权威的 is_visitor，这里同时
      // 对齐内存与数据库。
      if (summary.isVisitor) {
        if (_visitorSessionIds.add(sid)) {
          final idx = sessions.indexWhere((s) => s.sessionId == sid);
          if (idx >= 0 && !sessions[idx].isVisitor) {
            sessions[idx] = sessions[idx].copyWith(isVisitor: true);
            visitorFlagChanged = true;
          }
        }
      } else if (_visitorSessionIds.remove(sid)) {
        final idx = sessions.indexWhere((s) => s.sessionId == sid);
        if (idx >= 0 && sessions[idx].isVisitor) {
          sessions[idx] = sessions[idx].copyWith(isVisitor: false);
          visitorFlagChanged = true;
        }
      }
      if (summary.isVisitor) {
        // 站点归属决定访客会话落在哪个站点组。摘要到达时内存行可能还是
        // 事件新建、只带 is_visitor 的占位；不对齐就得等下一次冷启动。
        final idx = sessions.indexWhere((s) => s.sessionId == sid);
        if (idx >= 0) {
          final local = sessions[idx];
          if (local.visitorSiteId != latest.visitorSiteId ||
              local.visitorSiteDomain != latest.visitorSiteDomain) {
            sessions[idx] = local.copyWith(
              visitorSiteId: latest.visitorSiteId,
              visitorSiteDomain: latest.visitorSiteDomain,
            );
            visitorFlagChanged = true;
          }
        }
      }

      final existing = await LocalDb.getSessionRecord(sid);
      final patch = <String, dynamic>{'session_id': sid};

      void put(String column, dynamic value) {
        if (existing != null && existing[column] == value) return;
        patch[column] = value;
      }

      final title = _normalizeStoredTitle(sid, latest.title);
      // An empty summary title must not wipe a title the local row already
      // has; clearing a title stays owned by the snapshot sync path.
      if (title.isNotEmpty) {
        put('title', title);
      }
      put('type', _normalizeSessionType(latest.type));
      put('is_visitor', latest.isVisitor ? 1 : 0);
      put('visitor_site_id', latest.visitorSiteId);
      put('visitor_site_domain', latest.visitorSiteDomain);
      final peerId = latest.peerId.trim();
      if (peerId.isNotEmpty) {
        put('peer_id', peerId);
      }
      if (latest.peerType > 0) {
        put('peer_type', latest.peerType);
      }
      final peerNickname = latest.peerNickname.trim();
      if (peerNickname.isNotEmpty) {
        put('peer_nickname', peerNickname);
      }
      final peerUsername = latest.peerUsername.trim();
      if (peerUsername.isNotEmpty) {
        put('peer_username', peerUsername);
      }

      // The conversation page can lag behind a realtime message that already
      // landed locally, so only move the message fields forward.
      //
      // 例外：本地行还没有可见消息时间时，它的 updated_at 只是活跃时间，可能
      // 早就被卡片/工具状态这类不可预览事件推到了"现在"。这种行不能用"只许
      // 前移"挡住服务端摘要，否则被顶成"刚刚"的老会话永远纠不回来。服务端
      // 摘要在这件事上是权威，直接落地。
      final storedUpdatedAt = _toInt(existing?['updated_at']);
      final storedLastMessageTime = _toInt(existing?['last_message_time']);
      if (latest.updatedAt >= storedUpdatedAt || storedLastMessageTime <= 0) {
        put('updated_at', latest.updatedAt);
        put('last_message', latest.lastMessage);
        put('last_message_time', latest.lastMessageTime);
      }

      if (existing == null || patch.length > 1) {
        await LocalDb.upsertSession(patch);
      }

      // 摘要落库不会重载 sessions；旧占位必须同步补齐内存身份，否则下一轮
      // 本地重建仍退化成 session:<id>。即使数据库已正确、patch 无变化也要
      // 对账内存，只复制身份字段，保留实时消息、未读、置顶等本地状态。
      if (latest.type == 'private' &&
          !latest.isVisitor &&
          peerId.isNotEmpty &&
          latest.peerType > 0) {
        if (!privateSummaryPeersById.containsKey(peerId) ||
            privateSummaryPeersById[peerId]?.peerType == latest.peerType) {
          privateSummaryPeersById[peerId] = latest;
        } else {
          privateSummaryPeersById[peerId] = null;
        }
        final idx = sessions.indexWhere((s) => s.sessionId == sid);
        if (idx >= 0 &&
            sessions[idx].type == 'private' &&
            !sessions[idx].isVisitor) {
          final local = sessions[idx];
          final repaired = local.copyWith(
            peerId: peerId,
            peerType: latest.peerType,
            peerNickname: peerNickname.isNotEmpty
                ? peerNickname
                : local.peerNickname,
            peerUsername: peerUsername.isNotEmpty
                ? peerUsername
                : local.peerUsername,
          );
          if (repaired != local) {
            sessions[idx] = repaired;
          }
        }
      }
    }
    // 旧线程已知 peer_id、只缺类型时也可以明确匹配同 peer 摘要；完全缺 peer
    // 且不是 latest 的线程没有关联证据，继续交给详情回填与未读兜底。
    for (final local in sessions.toList(growable: false)) {
      if (local.type != 'private' || local.isVisitor || local.peerType > 0) {
        continue;
      }
      final peer = privateSummaryPeersById[local.peerId.trim()];
      if (peer == null) continue;
      final sid = local.sessionId;
      if (_shouldSuppressDeletedSession(sid, local.updatedAt) ||
          _shouldSuppressAccessRevokedSession(sid)) {
        continue;
      }
      final existing = await LocalDb.getSessionRecord(sid);
      if (existing != null && existing['peer_id']?.toString() != local.peerId) {
        continue;
      }
      final storedPeerType = _toInt(existing?['peer_type']);
      final resolvedPeerType = storedPeerType > 0
          ? storedPeerType
          : peer.peerType;
      if (existing != null && storedPeerType <= 0) {
        await LocalDb.updateSessionPeerIdentity(
          sid,
          peerId: local.peerId,
          peerType: resolvedPeerType,
        );
      }
      final idx = sessions.indexWhere((s) => s.sessionId == sid);
      if (idx >= 0 &&
          sessions[idx].peerId == local.peerId &&
          sessions[idx].peerType <= 0) {
        sessions[idx] = sessions[idx].copyWith(peerType: resolvedPeerType);
      }
    }
    // 只有确实翻过标记才通知一次，避免每轮摘要刷新都触发列表重建。
    if (visitorFlagChanged) {
      sessions.refresh();
    }
  }

  /// Persist `/sessions/conversations` pin truth into LocalDb/memory.
  ///
  /// Conversation list API previously only refreshed UI memory; LocalDb kept
  /// stale `is_pinned` / `friend_is_pinned`. Weak-network fallback then rebuilt
  /// from LocalDb and resurrected old pins. When the loaded pages already cover
  /// the full pinned set (no more pages, or an unpinned row appears — server
  /// sorts pins first), clear any other local pins not in that set.
  ///
  /// Recent local pin overrides win over a still-stale conversations page, same
  /// as snapshot upsert: only clear an override once API pin state matches it.
  ///
  /// Pin dimensions coexist: the friend-level pin (`friend_is_pinned`) drives
  /// the main conversation list, while the session-level pin (`is_pinned`) is
  /// owned by the profile-page series list and the thread popup. Reconcile
  /// only maintains the friend-level dimension for private chats and never
  /// clears session-level pins.
  Future<void> reconcilePinsFromConversationSummaries(
    List<ConversationSummaryModel> items, {
    required bool hasMore,
  }) async {
    final authoritativePinnedSessionIds = <String>{};
    final authoritativePinnedPeerIds = <String>{};
    var mutated = false;

    for (final summary in items) {
      final latest = summary.toLatestSessionModel();
      final sid = latest.sessionId.trim();
      if (sid.isEmpty) continue;

      if (latest.type == 'private') {
        final peerId = latest.peerId.trim();
        final targetIds = <String>{sid};
        if (peerId.isNotEmpty) {
          for (final session in sessions) {
            if (session.type == 'private' && session.peerId.trim() == peerId) {
              targetIds.add(session.sessionId);
            }
          }
        }
        final effectivePinnedAt = latest.friendIsPinned
            ? (latest.friendPinnedAt > 0
                  ? latest.friendPinnedAt
                  : DateTime.now().millisecondsSinceEpoch)
            : 0;

        final overrideDecision = _resolvePinOverrideForTargets(
          targetIds,
          isFriendPin: true,
          apiIsPinned: latest.friendIsPinned,
        );
        if (overrideDecision.keepLocalOverride) {
          if (overrideDecision.effectiveIsPinned && peerId.isNotEmpty) {
            authoritativePinnedPeerIds.add(peerId);
          }
          continue;
        }

        final result = await _writeFriendPinLocal(
          sessionIds: targetIds.toList(growable: false),
          isPinned: latest.friendIsPinned,
          pinnedAt: effectivePinnedAt,
        );
        mutated = mutated || result.wrote;
        // Friend-level pin drives the main conversation list only. The
        // session-level `is_pinned` is owned by the profile-page series list
        // and the thread popup, so reconcile must not clear it here.
        if (latest.friendIsPinned && peerId.isNotEmpty) {
          authoritativePinnedPeerIds.add(peerId);
        }
      } else {
        final effectivePinnedAt = latest.isPinned
            ? (latest.pinnedAt > 0
                  ? latest.pinnedAt
                  : DateTime.now().millisecondsSinceEpoch)
            : 0;
        final overrideDecision = _resolvePinOverrideForTargets(
          <String>{sid},
          isFriendPin: false,
          apiIsPinned: latest.isPinned,
        );
        if (overrideDecision.keepLocalOverride) {
          if (overrideDecision.effectiveIsPinned) {
            authoritativePinnedSessionIds.add(sid);
          }
          continue;
        }

        final idx = sessions.indexWhere((s) => s.sessionId == sid);
        final alreadyMatches =
            idx >= 0 &&
            sessions[idx].isPinned == latest.isPinned &&
            (latest.isPinned
                ? sessions[idx].pinnedAt == effectivePinnedAt
                : true);
        if (!alreadyMatches) {
          await LocalDb.setSessionPinned(
            sid,
            isPinned: latest.isPinned,
            pinnedAt: effectivePinnedAt,
          );
          if (idx >= 0) {
            sessions[idx] = sessions[idx].copyWith(
              isPinned: latest.isPinned,
              pinnedAt: effectivePinnedAt,
            );
          }
          mutated = true;
        }
        if (latest.isPinned) {
          authoritativePinnedSessionIds.add(sid);
        }
      }
    }

    // Pins sort ahead of unpinned rows server-side. Once an unpinned row is
    // visible (or the list is exhausted), loaded pages hold every pin.
    final pinSetComplete = !hasMore || items.any((item) => !item.isPinned);
    if (!pinSetComplete) {
      if (mutated) {
        _resortSessionsInMemory();
      }
      return;
    }

    final rows = await LocalDb.getSessions();
    for (final row in rows) {
      final sid = (row['session_id'] ?? '').toString().trim();
      if (sid.isEmpty) continue;
      final override = _localPinOverrides[sid];
      if (override != null && override.isPinned) {
        // Preserve a newer local pin that has not reached the server yet.
        continue;
      }

      final type = _normalizeSessionType(
        row['type']?.toString() ?? '',
        fallback: _sessionTypeHints[sid] ?? 'private',
      );
      if (type == 'private') {
        final peerId = (row['peer_id'] ?? '').toString().trim();
        final shouldPin =
            peerId.isNotEmpty && authoritativePinnedPeerIds.contains(peerId);
        final currentFriendPinned = _toBool(row['friend_is_pinned']);
        if (currentFriendPinned != shouldPin) {
          await LocalDb.setFriendPinned(
            sid,
            isPinned: shouldPin,
            pinnedAt: shouldPin ? _toInt(row['friend_pinned_at']) : 0,
          );
          final idx = sessions.indexWhere((s) => s.sessionId == sid);
          if (idx >= 0) {
            sessions[idx] = sessions[idx].copyWith(
              friendIsPinned: shouldPin,
              friendPinnedAt: shouldPin ? sessions[idx].friendPinnedAt : 0,
            );
          }
          mutated = true;
        }
        // Session-level `is_pinned` is independent from the friend-level pin
        // and is preserved here on purpose (series list / thread popup).
      } else {
        final shouldPin = authoritativePinnedSessionIds.contains(sid);
        final currentPinned = _toBool(row['is_pinned']);
        if (currentPinned == shouldPin) continue;
        await LocalDb.setSessionPinned(
          sid,
          isPinned: shouldPin,
          pinnedAt: shouldPin ? _toInt(row['pinned_at']) : 0,
        );
        final idx = sessions.indexWhere((s) => s.sessionId == sid);
        if (idx >= 0) {
          sessions[idx] = sessions[idx].copyWith(
            isPinned: shouldPin,
            pinnedAt: shouldPin ? sessions[idx].pinnedAt : 0,
          );
        }
        mutated = true;
      }
    }

    if (mutated) {
      _resortSessionsInMemory();
    }
  }

  /// Reconcile session-level pins of a peer's thread list from the server
  /// thread page. Each device only learns pins through its own bootstrap
  /// snapshot plus later events, so two devices can hold different
  /// `is_pinned` sets for the same threads (for example a pin recorded
  /// before that device bootstrapped). The profile page already fetches the
  /// server thread rows; treat them as the pin truth for those sessions,
  /// keeping a pending local override until the server catches up.
  Future<void> reconcileSessionPinsFromThreads(
    List<SessionModel> threads,
  ) async {
    var mutated = false;
    for (final thread in threads) {
      final sid = thread.sessionId.trim();
      if (sid.isEmpty) continue;
      final decision = _resolvePinOverrideForTargets(
        <String>{sid},
        isFriendPin: false,
        apiIsPinned: thread.isPinned,
      );
      if (decision.keepLocalOverride) continue;
      final effectivePinnedAt = thread.isPinned
          ? (thread.pinnedAt > 0
                ? thread.pinnedAt
                : DateTime.now().millisecondsSinceEpoch)
          : 0;
      final idx = sessions.indexWhere((s) => s.sessionId == sid);
      if (idx < 0) continue;
      final local = sessions[idx];
      if (local.isPinned == thread.isPinned &&
          (!thread.isPinned || local.pinnedAt == effectivePinnedAt)) {
        continue;
      }
      await _guardDbOp(
        LocalDb.setSessionPinned(
          sid,
          isPinned: thread.isPinned,
          pinnedAt: effectivePinnedAt,
        ),
        op: 'setSessionPinned(threadReconcile)',
      );
      sessions[idx] = local.copyWith(
        isPinned: thread.isPinned,
        pinnedAt: effectivePinnedAt,
      );
      mutated = true;
    }
    if (mutated) {
      _resortSessionsInMemory();
    }
  }

  /// Align conversations-page pin writes with snapshot upsert override rules.
  _PinOverrideDecision _resolvePinOverrideForTargets(
    Set<String> targetIds, {
    required bool isFriendPin,
    required bool apiIsPinned,
  }) {
    _LocalPinOverride? matched;
    for (final sid in targetIds) {
      final override = _localPinOverrides[sid];
      if (override == null || override.isFriendPin != isFriendPin) {
        continue;
      }
      matched = override;
      break;
    }
    if (matched == null) {
      return const _PinOverrideDecision(
        keepLocalOverride: false,
        effectiveIsPinned: false,
      );
    }
    // Local overrides stamp `pinnedAt` with the device millisecond clock
    // while the API returns server second-level timestamps (x1000), so an
    // exact timestamp match almost never holds. Matching `isPinned` alone is
    // enough to consider the server caught up and drop the override.
    if (matched.isPinned == apiIsPinned) {
      for (final sid in targetIds) {
        final override = _localPinOverrides[sid];
        if (override != null && override.isFriendPin == isFriendPin) {
          _localPinOverrides.remove(sid);
        }
      }
      return _PinOverrideDecision(
        keepLocalOverride: false,
        effectiveIsPinned: apiIsPinned,
      );
    }
    return _PinOverrideDecision(
      keepLocalOverride: true,
      effectiveIsPinned: matched.isPinned,
    );
  }

  Future<bool> setSessionMuted(
    String sessionId, {
    required bool isMuted,
  }) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return false;
    if (_activeSyncMode == 'v2') {
      final commandId = const Uuid().v4();
      final previous = sessions.firstWhereOrNull((s) => s.sessionId == sid);
      await LocalDb.applySessionCommandWithOutbox(
        sessionId: sid,
        sessionValues: {'is_muted': isMuted ? 1 : 0},
        commandId: commandId,
        commandKind: 'session.mute',
        payload: {
          'session_id': sid,
          'is_muted': isMuted,
          'previous_is_muted': previous?.isMuted ?? false,
        },
      );
      unawaited(_flushSyncOutbox());
    } else {
      final sessionService = _sessionServiceOrNull();
      if (sessionService == null) return false;
      final result = await sessionService.setSessionMutedResult(
        sid,
        isMuted: isMuted,
      );
      if (result.code != 0) return false;
      await LocalDb.setSessionMuted(sid, isMuted: isMuted);
    }

    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx >= 0) {
      sessions[idx] = sessions[idx].copyWith(isMuted: isMuted);
    }
    return true;
  }

  Future<void> _deleteConversationImpl(String sessionId) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    await _ensureDeletedSessionsLoaded();
    // Message times come from the server. With a slow device clock the last
    // message would look newer than the deletion and bring the session back.
    var deletedAt = DateTime.now().millisecondsSinceEpoch;
    final existing = sessions.firstWhereOrNull((s) => s.sessionId == sid);
    if (existing != null) {
      for (final at in [existing.updatedAt, existing.lastMessageTime]) {
        if (at > deletedAt) deletedAt = at;
      }
    }
    _locallyDeletedSessions[sid] = deletedAt;
    _persistDeletedSessions();
    _sendSessionHistoryReset(sid, deletedAt);
    unawaited(_queueSessionReadByKnownBoundary(sid));
    await _clearSessionDraft(sid);
    await _removeSessionLocally(sid, preserveMessages: false);
  }

  Future<void> revokeSessionAccess(String sessionId) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    await _ensureRevokedSessionsLoaded();
    _locallyRevokedSessions[sid] = DateTime.now().millisecondsSinceEpoch;
    _persistRevokedSessions();
    await _clearSessionDraft(sid);
    await _removeSessionLocally(sid, preserveMessages: true);
  }

  Future<void> _clearSessionDraft(String sessionId) async {
    final userId = Get.isRegistered<AuthService>()
        ? (Get.find<AuthService>().userId?.trim() ?? '')
        : '';
    if (userId.isEmpty) return;
    await ChatDraftIndex.clearSessionDraft(
      userId: userId,
      sessionId: sessionId,
    );
  }

  Future<void> _handleSessionMemberChangedEvent(
    String sessionId,
    Map<String, dynamic> payload,
  ) async {
    final action = payload['action']?.toString().trim() ?? '';
    if (!_isSessionMemberChangeActionSupported(action)) {
      return;
    }

    final myUserId = Get.isRegistered<AuthService>()
        ? (Get.find<AuthService>().userId?.trim() ?? '')
        : '';
    if (myUserId.isEmpty) {
      return;
    }

    final removedUserIDs = _parseIdSet(payload['removed_user_ids']);
    if (action == 'dissolve') {
      final appliesToMe =
          removedUserIDs.isEmpty || removedUserIDs.contains(myUserId);
      if (!appliesToMe) {
        return;
      }
      _markSessionAccessRevoked(sessionId, reason: 'dissolve');
      final service = this;
      await service.deleteConversation(sessionId);
      return;
    }

    if (action == 'rename') {
      if (!_hasSessionLocal(sessionId)) {
        return;
      }
      final incomingTitle = payload['title']?.toString() ?? '';
      final normalizedType = resolveSessionTypeById(sessionId);
      if (incomingTitle.trim().isNotEmpty) {
        await setSessionDisplayTitle(
          sessionId,
          incomingTitle,
          type: normalizedType,
        );
        return;
      }

      await setSessionDisplayTitle(sessionId, '', type: normalizedType);
      await refreshSessionsNow();
      return;
    }

    if (action == 'nickname') {
      return;
    }

    if (action == 'convert') {
      // 本地若还没同步到这条私聊，先兜底拉取，避免转换通知被静默丢弃（比照 add 分支）。
      final ready = await _ensureSessionPresentForAddEvent(sessionId);
      if (!ready) {
        return;
      }
      final incomingTitle = payload['title']?.toString() ?? '';
      // 本地标记为群聊并从服务端拉取最新会话类型/成员。
      await setSessionDisplayTitle(sessionId, incomingTitle, type: 'group');
      await refreshSessionsNow();
      await _appendSessionMemberChangedSystemMessage(
        sessionId,
        action: action,
        payload: payload,
      );
      return;
    }

    if (action == 'add') {
      final ready = await _ensureSessionPresentForAddEvent(sessionId);
      if (!ready) {
        return;
      }
      await _appendSessionMemberChangedSystemMessage(
        sessionId,
        action: action,
        payload: payload,
      );
      return;
    }

    if (action == 'role' || action == 'transfer_owner') {
      await _appendSessionMemberChangedSystemMessage(
        sessionId,
        action: action,
        payload: payload,
      );
      return;
    }

    if (removedUserIDs.isNotEmpty) {
      if (!removedUserIDs.contains(myUserId)) {
        await _appendSessionMemberChangedSystemMessage(
          sessionId,
          action: action,
          payload: payload,
        );
        return;
      }
      _markSessionAccessRevoked(sessionId, reason: 'removed');
      final service = this;
      await service.deleteConversation(sessionId);
      return;
    }

    if (!_hasSessionLocal(sessionId)) {
      return;
    }
    await _probeSessionAccessAfterMemberChange(sessionId);
    if (!_hasSessionLocal(sessionId)) {
      return;
    }
    await _appendSessionMemberChangedSystemMessage(
      sessionId,
      action: action,
      payload: payload,
    );
  }

  bool _isSessionMemberChangeActionSupported(String action) {
    return action == 'add' ||
        action == 'remove' ||
        action == 'role' ||
        action == 'transfer_owner' ||
        action == 'rename' ||
        action == 'nickname' ||
        action == 'convert' ||
        action == 'dissolve';
  }

  bool _hasSessionLocal(String sessionId) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return false;
    if (_currentSessionId.value == sid) return true;
    return sessions.any((s) => s.sessionId == sid);
  }

  Future<bool> _ensureSessionPresentForAddEvent(String sessionId) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return false;
    if (_hasSessionLocal(sid)) return true;
    await refreshSessionsNow();
    if (_hasSessionLocal(sid)) return true;
    return _ensureSessionInMemoryFromLocalStore(sid);
  }

  Future<bool> _ensureSessionInMemoryFromLocalStore(String sessionId) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return false;
    if (_hasSessionLocal(sid)) return true;

    final rows = await LocalDb.getSessions();
    Map<String, dynamic>? matched;
    for (final row in rows) {
      final rowSid = (row['session_id'] ?? '').toString().trim();
      if (rowSid != sid) {
        continue;
      }
      matched = Map<String, dynamic>.from(row);
      break;
    }
    if (matched == null) {
      return false;
    }

    final type = _normalizeSessionType(
      matched['type']?.toString() ?? '',
      fallback: _sessionTypeHints[sid] ?? 'private',
    );
    final model = SessionModel.fromJson({
      'session_id': sid,
      'title': _normalizeStoredTitle(sid, matched['title']?.toString() ?? ''),
      'type': type,
      'peer_id': matched['peer_id']?.toString() ?? '',
      'peer_type': _toInt(matched['peer_type']),
      'peer_nickname': matched['peer_nickname']?.toString() ?? '',
      'peer_username': matched['peer_username']?.toString() ?? '',
      'updated_at': _toInt(matched['updated_at']),
      'is_pinned': _toBool(matched['is_pinned']),
      'is_muted': _toBool(matched['is_muted']),
      'pinned_at': _toInt(matched['pinned_at']),
      'friend_is_muted': _toBool(matched['friend_is_muted']),
      'is_visitor': _toBool(matched['is_visitor']),
      'visitor_site_id': matched['visitor_site_id']?.toString() ?? '',
      'visitor_site_domain': matched['visitor_site_domain']?.toString() ?? '',
      'unread_count': _normalizeUnreadForSession(
        sid,
        _toInt(matched['unread_count']),
      ),
      'last_message': matched['last_message']?.toString() ?? '',
      'last_message_time': _toInt(matched['last_message_time']),
    });
    _sessionTypeHints[sid] = type;

    _upsertSessionAndResortInMemory(model);
    return true;
  }

  Set<String> _parseIdSet(dynamic raw) {
    if (raw is! List) return const <String>{};
    final ids = <String>{};
    for (final item in raw) {
      final id = _toId(item);
      if (id.isEmpty) continue;
      ids.add(id);
    }
    return ids;
  }

  Future<void> _appendSessionMemberChangedSystemMessage(
    String sessionId, {
    required String action,
    required Map<String, dynamic> payload,
  }) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    if (!_hasSessionLocal(sid)) {
      final hydrated = await _ensureSessionInMemoryFromLocalStore(sid);
      if (!hydrated) {
        return;
      }
    }

    final content = _resolveSessionMemberChangedSystemText(action);
    if (content.isEmpty) return;

    final ts = _toInt(payload['updated_at']);
    final createdAt = (ts > 0 && ts < 10000000000)
        ? ts * 1000
        : (ts > 0 ? ts : DateTime.now().millisecondsSinceEpoch);
    final msgId = 'sys_evt_${const Uuid().v4()}';
    final dict = <String, dynamic>{
      'msg_id': msgId,
      'session_id': sid,
      'sender_id': '0',
      'msg_type': 3,
      'content': content,
      'created_at': createdAt,
    };

    await LocalDb.upsertMessage(dict);
    final msgModel = MessageModel.fromJson(dict);
    LocalDbChangeBus.instance.emitMessageChange(
      LocalMessagesInserted(
        sessionId: sid,
        msgIds: [msgId],
        maxCreatedAt: createdAt,
        rows: [dict],
      ),
    );
    await _touchSessionByMessage(
      msgModel,
      increaseUnread: !_isCurrentSession(sid),
    );
  }

  String _resolveSessionMemberChangedSystemText(String action) {
    switch (action) {
      case 'add':
        return 'chat_system_member_added'.tr;
      case 'remove':
        return 'chat_system_member_removed'.tr;
      case 'role':
        return 'chat_system_member_role_changed'.tr;
      case 'transfer_owner':
        return 'chat_system_owner_transferred'.tr;
      case 'dissolve':
        return 'chat_system_group_dissolved'.tr;
      case 'convert':
        return 'chat_system_converted_to_group'.tr;
      default:
        return '';
    }
  }

  Future<void> _probeSessionAccessAfterMemberChange(String sessionId) async {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    if (!_inflightSessionAccessProbe.add(sid)) {
      return;
    }
    try {
      final sessionService = _sessionServiceOrNull();
      if (sessionService == null) {
        return;
      }
      final detailResult = await sessionService.fetchSessionDetailResult(sid);
      if (detailResult.code == 4003 || detailResult.code == 4004) {
        _markSessionAccessRevoked(sid, reason: 'revoked');
        // 只在本地移除：这不是用户主动删除，不能向服务端提交历史清除。
        final service = this;
        await service.revokeSessionAccess(sid);
      }
    } catch (e) {
      debugPrint('Probe session access failed sid=$sid err=$e');
    } finally {
      _inflightSessionAccessProbe.remove(sid);
    }
  }

  void _markSessionAccessRevoked(
    String sessionId, {
    String reason = 'removed',
  }) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    _sessionAccessRevokedReasons[sid] = reason.trim();
    sessionAccessRevokedVersions[sid] =
        (sessionAccessRevokedVersions[sid] ?? 0) + 1;
  }

  void _applySessionReadSync(Map<String, dynamic> payload) {
    final sid = payload['session_id']?.toString().trim() ?? '';
    final readerId = payload['reader_id']?.toString().trim() ?? '';
    final lastReadMsgId = payload['last_read_msg_id']?.toString().trim() ?? '';
    if (sid.isEmpty || readerId.isEmpty || !_isValidMsgId(lastReadMsgId)) {
      return;
    }

    final sessionState = _sessionReadCursorBySession.putIfAbsent(
      sid,
      () => <String, String>{},
    );
    final existing = sessionState[readerId] ?? '';
    if (_compareMsgId(lastReadMsgId, existing) <= 0) {
      return;
    }

    sessionState[readerId] = lastReadMsgId;
    sessionReadVersions[sid] = (sessionReadVersions[sid] ?? 0) + 1;

    // Sync unread count when the server broadcasts this to the reader's
    // other devices.  UnreadCount is non-nil only for the reader herself;
    // group-chat peer broadcasts omit it.
    final unreadCountVal = payload['unread_count'];
    if (unreadCountVal == null) return;
    final myUserId = Get.find<AuthService>().userId?.trim() ?? '';
    if (myUserId.isEmpty || readerId != myUserId) return;

    final serverUnread = _toInt(unreadCountVal);
    final normalized = serverUnread < 0 ? 0 : serverUnread;
    if (normalized == 0) {
      _localUnreadOverrides.remove(sid);
      _pendingReadStatesBySession.remove(sid);
      _persistPendingReadStates();
    }

    final override = _localUnreadOverrides[sid];
    final effectiveUnread = override != null
        ? override.unreadCount
        : normalized;
    final normalizedUnread = _normalizeUnreadForSession(sid, effectiveUnread);

    LocalDb.setUnreadCount(sid, normalizedUnread);
    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx != -1 && sessions[idx].unreadCount != normalizedUnread) {
      sessions[idx] = sessions[idx].copyWith(unreadCount: normalizedUnread);
      _resortSessionsInMemory();
    }

    unawaited(syncSystemUnreadBadgeNow());
  }

  void _applyUnreadSync(Map<String, dynamic> payload) {
    final sid = payload['session_id']?.toString().trim() ?? '';
    final unreadCount = _toInt(payload['unread_count']);
    if (sid.isEmpty) return;

    final normalized = unreadCount < 0 ? 0 : unreadCount;

    // When server confirms read (normalized == 0), clear the local override
    // and pending read state — the server has acknowledged the read receipt.
    // For non-zero values, keep the override if present — the server value
    // may be stale (read receipt still in flight). The override will be
    // cleared later by _handleSessionReadAck or a subsequent unread_sync(0).
    if (normalized == 0) {
      _localUnreadOverrides.remove(sid);
      _pendingReadStatesBySession.remove(sid);
      _persistPendingReadStates();
    }

    final override = _localUnreadOverrides[sid];
    final effectiveUnread = override != null
        ? override.unreadCount
        : normalized;
    final normalizedUnread = _normalizeUnreadForSession(sid, effectiveUnread);

    LocalDb.setUnreadCount(sid, normalizedUnread);
    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx != -1 && sessions[idx].unreadCount != normalizedUnread) {
      sessions[idx] = sessions[idx].copyWith(unreadCount: normalizedUnread);
      _resortSessionsInMemory();
    }

    unawaited(syncSystemUnreadBadgeNow());
  }

  /// 从消息载荷携带的 `session_members` 解析私聊对端身份。
  ///
  /// 服务端对私聊消息附带该会话的成员（member_id/member_type），客户端挑出
  /// 「非本人」的那一个作为对端。这样任何 sender_type 的消息在落地那一刻就
  /// 带着对端身份：系统消息（sender_type=3）、以及新线程里第一条并非对端
  /// 发出的消息，都不会再留下 peer_id 为空的会话占位行——会话列表的归组键
  /// 从源头就与服务端的 `private:<peerType>:<peerId>` 一致，未读不会错位到
  /// 「底部角标有数、列表没有角标」。
  ///
  /// 旧服务端不带该字段时返回空值，调用方退回原有的「按 sender 推导」口径。
  ({String peerId, int peerType}) _peerIdentityFromMessageMembers(dynamic raw) {
    const empty = (peerId: '', peerType: 0);
    if (raw is! List || raw.isEmpty) return empty;
    final myUserId = Get.isRegistered<AuthService>()
        ? (Get.find<AuthService>().userId?.trim() ?? '')
        : '';
    // 不知道自己是谁就分不清哪一个是对端：宁可退回按 sender 推导，
    // 也不能把本人当成对端写进 peer_id——那会被后续逻辑当作已就绪，
    // 让这条会话永远归错组。
    if (myUserId.isEmpty) return empty;
    for (final member in raw) {
      if (member is! Map) continue;
      final memberId = (member['member_id'] ?? '').toString().trim();
      if (memberId.isEmpty) continue;
      final memberType = _toInt(member['member_type']);
      // 与服务端会话摘要口径一致：只有「人类成员且就是我自己」才排除，
      // 同 id 的 agent 成员仍然是合法对端。
      if (memberType == 1 && memberId == myUserId) {
        continue;
      }
      return (peerId: memberId, peerType: memberType);
    }
    return empty;
  }

  Future<void> _touchSessionByMessage(
    MessageModel msg, {
    required bool increaseUnread,
    String peerIdHint = '',
    int peerTypeHint = 0,
    _ImConnectionOwner? owner,
  }) async {
    // 类型优先用 hint（来自线包/快照的权威值）；hint 是纯内存的，冷启动后/
    // 快照未覆盖时为空，此时必须回退到内存会话的真实类型，而不是直接兜底
    // 'private'——否则群聊会被降级成私聊（type 与 peer 被写进本地库，
    // 列表名称随之变成发送者昵称）。
    bool isCurrent() => owner == null || _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return;
    final type =
        _sessionTypeHints[msg.sessionId] ??
        resolveSessionTypeById(msg.sessionId);
    final isErrorPreview = (msg.status ?? '').trim() == 'error';
    if (msg.msgType == 4 || isErrorPreview) {
      // Tool/streaming-placeholder messages and stream_error bubbles are not
      // used as session previews. They MUST still advance activity time so the
      // row floats to the top. After an error, recompute from the latest
      // previewable row so a later success (or mixed text+card) can replace it.
      final sid = msg.sessionId.trim();
      if (sid.isEmpty) return;
      final existingRow = await _guardDbOp<Map<String, dynamic>?>(
        LocalDb.getSessionRecord(sid, expectedUserId: owner?.userId),
        op: 'getSessionRecord(touchSession_tool)',
      );
      if (!isCurrent()) return;
      if (existingRow != null) {
        _clearSessionLocalDeleteMark(sid);
        await _guardDbOp(
          LocalDb.bumpSessionActivity(
            sid,
            msg.createdAt,
            expectedUserId: owner?.userId,
          ),
          op: 'bumpSessionActivity(tool)',
        );
        if (!isCurrent()) return;
        _bumpSessionActivityInMemory(sid, msg.createdAt);
        if (isErrorPreview) {
          await _refreshSessionPreviewFromLocal(sid, owner: owner);
        }
        return;
      }
      // Brand-new session with only a placeholder so far: create the record so
      // it surfaces in the list, with an empty preview and the placeholder time.
      await _touchSession(
        msg.sessionId,
        '',
        msg.createdAt,
        type: type,
        increaseUnread: false,
        peerId: type == 'private' ? peerIdHint.trim() : '',
        peerType: type == 'private' && peerIdHint.trim().isNotEmpty
            ? peerTypeHint
            : 0,
        owner: owner,
      );
      return;
    }
    // 纯卡片消息（整条都是 grix://card 链接）不适合做会话摘要。与
    // msg_type=4 口径统一：只推活跃时间戳，不覆盖摘要文本；但保留未读计数。
    final isCard = ChatMessagePreview.isStandaloneCardMessage(msg.content);
    // 在创建/更新会话记录时同步填入 peer_id/peer_type，使归组键 groupKey
    // 从源头就与服务端一致，杜绝未读角标因 peer 缺失而与会话列表对不上。
    // 载荷带了会话成员身份时优先用它（对任何 sender_type 都成立）；
    // 旧服务端没有该字段时退回「发送者非本人则 sender 即对端」的老口径。
    var peerId = '';
    var peerType = 0;
    if (type == 'private' && peerIdHint.trim().isNotEmpty) {
      peerId = peerIdHint.trim();
      peerType = peerTypeHint;
    } else if (type == 'private' &&
        (msg.senderType == 1 || msg.senderType == 2) &&
        msg.senderId.trim().isNotEmpty &&
        !_isMessageFromCurrentUser(msg.senderId)) {
      peerId = msg.senderId.trim();
      peerType = msg.senderType;
    }
    await _touchSession(
      msg.sessionId,
      isCard ? '' : msg.content,
      msg.createdAt,
      type: type,
      increaseUnread: increaseUnread,
      peerId: peerId,
      peerType: peerType,
      owner: owner,
    );
    if (!isCurrent()) return;
    if (isCard) {
      await _refreshSessionPreviewFromLocal(msg.sessionId.trim(), owner: owner);
    }
  }

  Future<void> _hydratePrivateSessionTitle({
    required String sessionId,
    required String sessionType,
    required String senderId,
    required int senderType,
  }) async {
    // Keep session title sourced from backend payload/snapshot fields only.
  }

  Future<void> _touchSession(
    String sessionId,
    String lastMessage,
    int updatedAt, {
    required String type,
    required bool increaseUnread,
    String peerId = '',
    int peerType = 0,
    _ImConnectionOwner? owner,
  }) async {
    bool isCurrent() => owner == null || _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return;
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    final shouldIncreaseUnread = increaseUnread && !_isCurrentSession(sid);
    _clearSessionLocalDeleteMark(sid);
    await LocalDb.updateSessionLastMsg(
      sid,
      lastMessage,
      updatedAt,
      type: type,
      peerId: peerId,
      peerType: peerType,
      expectedUserId: owner?.userId,
    );
    if (!isCurrent()) return;
    if (shouldIncreaseUnread) {
      await LocalDb.incrementUnread(sid, expectedUserId: owner?.userId);
      if (!isCurrent()) return;
    }
    _upsertSessionInMemory(
      sid,
      lastMessage,
      updatedAt,
      increaseUnread: shouldIncreaseUnread,
      peerIdHint: peerId,
      peerTypeHint: peerType,
    );
  }

  /// [allowClearPreview] 仅供撤回/删除路径使用：本地已无任何可预览消息时把摘要清空，
  /// 避免撤回后的内容继续留在会话列表上。其余刷新（如消息编辑）拿不到本地可预览消息
  /// 时保留已有摘要——本地只有卡片、摘要来自服务端快照就是这种情况。
  Future<void> _refreshSessionPreviewFromLocal(
    String sessionId, {
    int activityAt = 0,
    bool allowClearPreview = false,
    _ImConnectionOwner? owner,
  }) async {
    bool isCurrent() => owner == null || _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return;
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    if (_shouldSuppressDeletedSession(sid, 0)) return;

    final existingIndex = sessions.indexWhere((s) => s.sessionId == sid);
    final existing = existingIndex >= 0 ? sessions[existingIndex] : null;
    final sessionRow = await _guardDbOp<Map<String, dynamic>?>(
      LocalDb.getSessionRecord(sid, expectedUserId: owner?.userId),
      op: 'getSessionRecord(refreshSessionPreview)',
    );
    if (!isCurrent()) return;
    final latestRows =
        await _guardDbOp<List<Map<String, dynamic>>>(
          LocalDb.getLatestMessages(
            sid,
            limit: 1,
            expectedUserId: owner?.userId,
          ),
          op: 'getLatestMessages(refreshSessionPreview)',
          fallback: const <Map<String, dynamic>>[],
        ) ??
        const <Map<String, dynamic>>[];
    if (!isCurrent()) return;
    final latestRow = latestRows.isNotEmpty ? latestRows.last : null;
    // 摘要文本另取"最近一条可预览消息"：纯卡片消息只推进时间，不当摘要。
    final previewRow = await _guardDbOp<Map<String, dynamic>?>(
      LocalDb.getLatestPreviewableMessage(sid, expectedUserId: owner?.userId),
      op: 'getLatestPreviewableMessage(refreshSessionPreview)',
    );
    if (!isCurrent()) return;

    if (sessionRow == null && latestRow == null) {
      if (existingIndex >= 0) {
        sessions.removeAt(existingIndex);
        _resortSessionsInMemory();
      }
      return;
    }

    final row = <String, dynamic>{
      'session_id': sid,
      'title': existing?.title ?? '',
      'type': existing?.type ?? (_sessionTypeHints[sid] ?? 'private'),
      'peer_id': existing?.peerId ?? '',
      'peer_type': existing?.peerType ?? 0,
      'peer_nickname': existing?.peerNickname ?? '',
      'peer_username': existing?.peerUsername ?? '',
      'updated_at': existing?.updatedAt ?? 0,
      'is_pinned': existing?.isPinned ?? false,
      'is_muted': existing?.isMuted ?? false,
      'pinned_at': existing?.pinnedAt ?? 0,
      'unread_count': existing?.unreadCount ?? 0,
      'last_message': existing?.lastMessage ?? '',
      'last_message_time': existing?.lastMessageTime ?? 0,
    };
    if (sessionRow != null) {
      row.addAll(sessionRow);
    }

    row['type'] = _normalizeSessionType(
      row['type']?.toString() ?? '',
      fallback: _sessionTypeHints[sid] ?? (existing?.type ?? 'private'),
    );
    row['title'] = _normalizeStoredTitle(sid, row['title']?.toString() ?? '');
    row['unread_count'] = _normalizeUnreadForSession(
      sid,
      _toInt(row['unread_count']),
    );

    final previewText = previewRow?['content']?.toString() ?? '';
    if (latestRow != null) {
      final latestCreatedAt = _requireIntLike(
        latestRow['created_at'] ?? 0,
        fieldName: 'messages.created_at',
      );
      // 时间跟随最后一条消息（含卡片），摘要跟随最近一条可预览消息：
      // 会话最后活跃时间照常前移，摘要保持在上一条可读文本上。
      if (previewText.isNotEmpty || allowClearPreview) {
        row['last_message'] = previewText;
      }
      row['last_message_time'] = latestCreatedAt;
      final currentUpdatedAt = _requireIntLike(
        row['updated_at'] ?? 0,
        fieldName: 'sessions.updated_at',
      );
      if (latestCreatedAt > currentUpdatedAt) {
        row['updated_at'] = latestCreatedAt;
      }
    } else if (allowClearPreview) {
      row['last_message'] = '';
      row['last_message_time'] = 0;
    }

    if (activityAt > 0) {
      final curUpdatedAt = _requireIntLike(
        row['updated_at'] ?? 0,
        fieldName: 'sessions.updated_at(activityAt)',
      );
      if (activityAt > curUpdatedAt) {
        row['updated_at'] = activityAt;
      }
    }

    final nextSession = SessionModel.fromJson(row);
    await LocalDb.upsertSession(
      nextSession.toJson(),
      expectedUserId: owner?.userId,
    );
    if (!isCurrent()) return;
    if (existingIndex >= 0) {
      sessions[existingIndex] = nextSession;
    } else {
      sessions.add(nextSession);
    }
    _resortSessionsInMemory();
  }

  Future<void> _queueSessionPreviewFromEditedMessage(
    Map<String, dynamic> row, {
    required _ImConnectionOwner owner,
  }) async {
    if (!_isConnectionOwnerCurrent(owner)) return;
    final sid = row['session_id']?.toString().trim() ?? '';
    if (sid.isEmpty) return;
    _pendingEditPreviewBySessionId[sid] = Map<String, dynamic>.from(row);
    _pendingEditPreviewOwnerBySessionId[sid] = owner;
    final inFlight = _editPreviewFlushCompleter;
    if (inFlight != null) {
      await inFlight.future;
      return;
    }
    final done = Completer<void>();
    _editPreviewFlushCompleter = done;
    _editPreviewFlushTimer?.cancel();
    _editPreviewFlushTimer = Timer(Duration.zero, () {
      unawaited(() async {
        try {
          await _flushPendingEditPreviews();
          if (!done.isCompleted) done.complete();
        } catch (e, st) {
          if (!done.isCompleted) done.completeError(e, st);
        } finally {
          if (identical(_editPreviewFlushCompleter, done)) {
            _editPreviewFlushCompleter = null;
          }
        }
      }());
    });
    await done.future;
  }

  Future<void> _flushPendingEditPreviews() async {
    _editPreviewFlushTimer?.cancel();
    _editPreviewFlushTimer = null;
    if (_pendingEditPreviewBySessionId.isEmpty) return;
    final rows = Map<String, Map<String, dynamic>>.of(
      _pendingEditPreviewBySessionId,
    );
    final owners = Map<String, _ImConnectionOwner>.of(
      _pendingEditPreviewOwnerBySessionId,
    );
    _pendingEditPreviewBySessionId.clear();
    _pendingEditPreviewOwnerBySessionId.clear();
    var mutated = false;
    for (final entry in rows.entries) {
      final owner = owners[entry.key];
      if (owner == null || !_isConnectionOwnerCurrent(owner)) continue;
      final changed = await _applySessionPreviewFromEditedMessage(
        entry.value,
        resort: false,
        owner: owner,
      );
      mutated = mutated || changed;
    }
    if (mutated) {
      _resortSessionsInMemory();
    }
  }

  /// Returns true when in-memory sessions were mutated.
  Future<bool> _applySessionPreviewFromEditedMessage(
    Map<String, dynamic> row, {
    bool resort = true,
    required _ImConnectionOwner owner,
  }) async {
    bool isCurrent() => _isConnectionOwnerCurrent(owner);
    if (!isCurrent()) return false;
    final sid = row['session_id']?.toString().trim() ?? '';
    if (sid.isEmpty) return false;
    final createdAt = _toInt(row['created_at']);
    if (createdAt <= 0 || _shouldSuppressDeletedSession(sid, createdAt)) {
      return false;
    }

    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    final existing = idx >= 0 ? sessions[idx] : null;
    final existingActivity = existing == null
        ? 0
        : (existing.updatedAt >= existing.lastMessageTime
              ? existing.updatedAt
              : existing.lastMessageTime);

    final msgType = _toInt(row['msg_type']);
    final content = row['content']?.toString() ?? '';
    final previewText =
        msgType == 4 || ChatMessagePreview.isStandaloneCardMessage(content)
        ? ''
        : content;
    final sessionType = _normalizeSessionTypeFromWire(
      row['session_type'],
      fallback: _sessionTypeHints[sid] ?? existing?.type ?? 'private',
    );
    final editedMsgId = row['msg_id']?.toString().trim() ?? '';

    // Memory-first: only hit SQLite for activity when the session is unknown.
    var effectiveActivity = existingActivity;
    if (existing == null) {
      final sessionRow = await _guardDbOp<Map<String, dynamic>?>(
        LocalDb.getSessionRecord(sid, expectedUserId: owner.userId),
        op: 'getSessionRecord(push_edit_preview)',
      );
      if (!isCurrent()) return false;
      final dbActivity = sessionRow == null
          ? 0
          : (_toInt(sessionRow['updated_at']) >=
                    _toInt(sessionRow['last_message_time'])
                ? _toInt(sessionRow['updated_at'])
                : _toInt(sessionRow['last_message_time']));
      effectiveActivity = dbActivity;
    }

    if (previewText.isEmpty) {
      if (createdAt <= effectiveActivity) {
        return false;
      }
      await _guardDbOp(
        LocalDb.bumpSessionActivity(
          sid,
          createdAt,
          expectedUserId: owner.userId,
        ),
        op: 'bumpSessionActivity(push_edit_preview)',
      );
      if (!isCurrent()) return false;
      _bumpSessionActivityInMemory(sid, createdAt, resort: resort);
      return true;
    }

    // Newer than known activity: this edit becomes the list preview. Skip the
    // latest-previewable lookup that dominated CPU after the sync-cursor fix.
    if (createdAt > effectiveActivity) {
      await _guardDbOp(
        LocalDb.updateSessionLastMsg(
          sid,
          previewText,
          createdAt,
          type: sessionType,
          expectedUserId: owner.userId,
        ),
        op: 'updateSessionLastMsg(push_edit_preview)',
      );
      if (!isCurrent()) return false;
      _upsertSessionInMemory(
        sid,
        previewText,
        createdAt,
        increaseUnread: false,
        resort: resort,
      );
      return true;
    }

    // Older/equal activity: only rewrite preview text when this message is
    // still the latest previewable row.
    final latestPreview = await _guardDbOp<Map<String, dynamic>?>(
      LocalDb.getLatestPreviewableMessage(sid, expectedUserId: owner.userId),
      op: 'getLatestPreviewableMessage(push_edit_preview)',
    );
    if (!isCurrent()) return false;
    final latestPreviewMsgId =
        latestPreview?['msg_id']?.toString().trim() ?? '';
    if (latestPreview != null && latestPreviewMsgId != editedMsgId) {
      final latestCreatedAt = _toInt(latestPreview['created_at']);
      if (latestCreatedAt > createdAt ||
          (latestCreatedAt == createdAt &&
              _compareMsgId(latestPreviewMsgId, editedMsgId) > 0)) {
        return false;
      }
    }
    if (createdAt < effectiveActivity) {
      if (latestPreview != null && latestPreviewMsgId == editedMsgId) {
        if (existing != null && existing.lastMessage == previewText) {
          return false;
        }
        await _guardDbOp(
          LocalDb.upsertSession({
            'session_id': sid,
            'last_message': previewText,
          }, expectedUserId: owner.userId),
          op: 'upsertSession(push_edit_preview_text)',
        );
        if (!isCurrent()) return false;
        if (existing != null) {
          sessions[idx] = existing.copyWith(lastMessage: previewText);
          if (resort) {
            _resortSessionsInMemory();
          }
          return true;
        }
      }
      return false;
    }

    await _guardDbOp(
      LocalDb.updateSessionLastMsg(
        sid,
        previewText,
        createdAt,
        type: sessionType,
        expectedUserId: owner.userId,
      ),
      op: 'updateSessionLastMsg(push_edit_preview)',
    );
    if (!isCurrent()) return false;
    _upsertSessionInMemory(
      sid,
      previewText,
      createdAt,
      increaseUnread: false,
      resort: resort,
    );
    return true;
  }

  void _upsertSessionInMemory(
    String sessionId,
    String lastMessage,
    int updatedAt, {
    required bool increaseUnread,
    String peerIdHint = '',
    int peerTypeHint = 0,
    bool resort = true,
  }) {
    final sid = sessionId.trim();
    if (sid.isEmpty) return;
    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    int unreadCount = increaseUnread ? 1 : 0;
    String title = '';
    String type = _sessionTypeHints[sid] ?? 'private';
    String peerId = '';
    int peerType = 0;
    String peerNickname = '';
    String peerUsername = '';
    bool isPinned = false;
    bool isMuted = false;
    int pinnedAt = 0;
    if (idx >= 0) {
      final prev = sessions[idx];
      unreadCount += prev.unreadCount;
      // Keep the local override in sync when new messages increment unread
      if (increaseUnread && _localUnreadOverrides.containsKey(sid)) {
        _localUnreadOverrides[sid] = _LocalUnreadOverride(
          unreadCount: unreadCount,
          setAtMs: DateTime.now().millisecondsSinceEpoch,
        );
      }
      title = _normalizeStoredTitle(sid, prev.title);
      type = _normalizeSessionType(prev.type, fallback: type);
      // 线包/快照明确给出 group 时，立即修复历史上已被兜底 private 污染的
      // 内存行；反方向仍以既有 group 为准，不能让缺失类型的 fallback 降级。
      if (type == 'private' && _sessionTypeHints[sid] == 'group') {
        type = 'group';
      }
      peerId = prev.peerId;
      peerType = prev.peerType;
      // 现有记录对端身份缺失时，用消息携带的对端身份补齐
      if (peerId.trim().isEmpty && peerIdHint.trim().isNotEmpty) {
        peerId = peerIdHint;
        peerType = peerTypeHint;
      }
      peerNickname = prev.peerNickname;
      peerUsername = prev.peerUsername;
      isPinned = prev.isPinned;
      isMuted = prev.isMuted;
      pinnedAt = prev.pinnedAt;
      sessions[idx] = prev.copyWith(
        title: title,
        type: type,
        peerId: peerId,
        peerType: peerType,
        peerNickname: peerNickname,
        peerUsername: peerUsername,
        isVisitor: prev.isVisitor,
        updatedAt: updatedAt,
        isPinned: isPinned,
        isMuted: isMuted,
        pinnedAt: pinnedAt,
        friendIsMuted: prev.friendIsMuted || isPeerMuted(peerId),
        unreadCount: _normalizeUnreadForSession(sid, unreadCount),
        lastMessage: lastMessage.isNotEmpty ? lastMessage : prev.lastMessage,
        lastMessageTime: updatedAt,
      );
      if (resort) {
        _resortSessionsInMemory();
      }
      if (increaseUnread &&
          type == 'private' &&
          peerId.trim().isEmpty &&
          !prev.isVisitor) {
        _schedulePeerIdentityBackfillForPeerlessSession(sid);
      }
      return;
    }
    // New session from message — clear any stale override
    _localUnreadOverrides.remove(sid);
    // 新建会话时直接落入消息携带的对端身份，使 groupKey 一开始就正确
    if (peerId.trim().isEmpty && peerIdHint.trim().isNotEmpty) {
      peerId = peerIdHint;
      peerType = peerTypeHint;
    }
    unreadCount = _normalizeUnreadForSession(sid, unreadCount);
    sessions.add(
      SessionModel(
        sessionId: sid,
        title: title,
        type: type,
        peerId: peerId,
        peerType: peerType,
        peerNickname: peerNickname,
        peerUsername: peerUsername,
        isVisitor: _visitorSessionIds.contains(sid),
        updatedAt: updatedAt,
        isPinned: isPinned,
        isMuted: isMuted,
        pinnedAt: pinnedAt,
        friendIsMuted: isPeerMuted(peerId),
        unreadCount: unreadCount,
        lastMessage: lastMessage,
        lastMessageTime: updatedAt,
      ),
    );
    if (resort) {
      _resortSessionsInMemory();
    }
    if (increaseUnread &&
        type == 'private' &&
        peerId.trim().isEmpty &&
        !_visitorSessionIds.contains(sid)) {
      _schedulePeerIdentityBackfillForPeerlessSession(sid);
    }
  }

  /// 仅前移内存中会话的活跃时间（updatedAt），保留最后可见消息时间、
  /// lastMessage 文本与未读数不变。调用方是卡片、工具状态、流式占位这类
  /// 不可预览的消息：它们不该改变列表的展示时间与排序。
  /// 时间倒退或会话不在内存中时直接忽略。
  void _bumpSessionActivityInMemory(
    String sessionId,
    int updatedAt, {
    bool resort = true,
  }) {
    final sid = sessionId.trim();
    if (sid.isEmpty || updatedAt <= 0) return;
    final idx = sessions.indexWhere((s) => s.sessionId == sid);
    if (idx < 0) return;
    final prev = sessions[idx];
    if (updatedAt <= prev.updatedAt) return;
    // 这一行还不知道自己最后一条可见消息是什么时候（本地从未落过摘要时间），
    // 它的展示时间就是 updatedAt 在撑着。此时前移 updatedAt 会把「卡片/工具
    // 状态/流式占位」这种不可预览的事件时间直接显示成消息时间——几个月没说
    // 话的会话会集体显示成收到这批事件的那一刻。等真实消息时间落地后再让它
    // 参与活跃置顶。
    if (prev.lastMessageTime <= 0) return;
    sessions[idx] = prev.copyWith(updatedAt: updatedAt);
    if (resort) {
      _resortSessionsInMemory();
    }
  }

  void _resortSessionsInMemory() {
    if (sessions.length <= 1) return;
    sessions.sort(SessionModel.compareByPriority);
  }

  void _upsertSessionAndResortInMemory(SessionModel session) {
    // RxList.insert(0, ...) shifts items through operator[]=, and every shift
    // emits refresh(). Build the final snapshot off-list and publish it once.
    final next = List<SessionModel>.of(sessions);
    final idx = next.indexWhere((item) => item.sessionId == session.sessionId);
    if (idx >= 0) {
      next[idx] = session;
    } else {
      next.add(session);
    }
    next.sort(SessionModel.compareByPriority);
    sessions.value = next;
  }

  void _applyLoadedSessionsSnapshot(List<SessionModel> nextSessions) {
    // 去重：DB 层极端情况或并发 upsert 可能产生重复 sessionId，只保留首个。
    final seen = <String>{};
    final deduped = <SessionModel>[];
    for (final s in nextSessions) {
      if (seen.add(s.sessionId)) deduped.add(s);
    }
    _hydratePeerMuteStateFromSessions(deduped);
    if (listEquals(sessions, deduped)) {
      return;
    }
    sessions.value = deduped;
  }

  void _hydratePeerMuteStateFromSessions(List<SessionModel> items) {
    for (final session in items) {
      if (!session.friendIsMuted) continue;
      final peerId = session.peerId.trim();
      if (peerId.isEmpty) continue;
      _peerMuteState.putIfAbsent(peerId, () => true);
    }
  }

  Future<void> _syncSessionsFromServerIfNeeded({
    required bool force,
    Duration maxAge = Duration.zero,
    int limit = 200,
    int maxPages = 5,
    bool fullSync = true,
    _ImConnectionOwner? owner,
  }) {
    final activeOwner = owner ?? _captureConnectionOwner();
    final inflight = _sessionsAuthoritativeRefreshFuture;
    final inflightOwner = _sessionsAuthoritativeRefreshOwner;
    final sameOwner =
        inflightOwner?.epoch == activeOwner.epoch &&
        inflightOwner?.userId == activeOwner.userId;
    if (inflight != null && sameOwner) {
      if (fullSync && !_sessionsAuthoritativeRefreshIsFull) {
        return inflight.whenComplete(() {
          return _syncSessionsFromServerIfNeeded(
            force: true,
            limit: limit,
            maxPages: maxPages,
            fullSync: true,
            owner: activeOwner,
          );
        });
      }
      return inflight;
    }

    if (!force && _hasFreshAuthoritativeSessionSnapshot(maxAge)) {
      return Future<void>.value();
    }

    late final Future<void> refreshFuture;
    _sessionsAuthoritativeRefreshIsFull = fullSync;
    _sessionsAuthoritativeRefreshOwner = activeOwner;
    refreshFuture =
        _syncSessionsFromServer(
          limit: limit,
          maxPages: maxPages,
          fullSync: fullSync,
          owner: activeOwner,
        ).whenComplete(() {
          if (identical(_sessionsAuthoritativeRefreshFuture, refreshFuture)) {
            _sessionsAuthoritativeRefreshFuture = null;
            _sessionsAuthoritativeRefreshIsFull = false;
            _sessionsAuthoritativeRefreshOwner = null;
          }
        });
    _sessionsAuthoritativeRefreshFuture = refreshFuture;
    return refreshFuture;
  }

  bool _hasFreshAuthoritativeSessionSnapshot(Duration maxAge) {
    final lastAt = _lastAuthoritativeSessionRefreshAtMs;
    if (lastAt <= 0) {
      return false;
    }
    return DateTime.now().millisecondsSinceEpoch - lastAt <
        maxAge.inMilliseconds;
  }
}
