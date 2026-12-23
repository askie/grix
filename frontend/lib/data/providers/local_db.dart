import 'dart:async';
import 'dart:collection';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:path/path.dart';
import 'package:sqflite/sqflite.dart';

import '../../shared/models/session_avatar_member.dart';
import '../../shared/utils/strict_int_parser.dart';
import '../models/local_search_result.dart';
import 'local_db_factory_initializer.dart';

part 'local_db_lifecycle.dart';
part 'local_db_message_repository.dart';
part 'local_db_search_repository.dart';
part 'local_db_session_repository.dart';
part 'local_db_sync_repository.dart';
part 'local_db_markdown_render_cache_repository.dart';

class LocalDb {
  static Database? _db;
  static DatabaseFactory? _databaseFactory;
  static String? _activeUserId;
  static final Queue<_PendingDbOp> _priorityDbOps = Queue<_PendingDbOp>();
  static final Queue<_PendingDbOp> _normalDbOps = Queue<_PendingDbOp>();
  static bool _dbQueueDraining = false;
  static bool _databaseFactoryInitialized = false;
  static bool _markdownRenderCacheSchemaEnsured = false;
  static const String _markdownRenderCacheTable = 'markdown_render_cache';

  /// 仅测试环境置 true（见 test/flutter_test_config.dart）：打开 DB 时关闭
  /// fsync 落盘（synchronous=OFF + journal_mode=MEMORY），消除每事务磁盘提交开销。
  /// 自建/慢盘（如 WSL2）上真实 fsync 会让 DB 密集型用例慢到超时；生产保持默认持久化。
  static bool useTestFastPragmas = false;

  static String? get activeUserId => _activeUserId;
  static bool get hasActiveUser => _activeUserId != null;

  @visibleForTesting
  static Future<void> blockQueueForTest(Future<void> blocker) {
    return _runSerialized(() => blocker);
  }

  /// Serializes every DB op through one drain loop so lifecycle work
  /// (`setActiveUser` closes and reopens the handle) never interleaves with
  /// in-flight ops. Ops still run strictly one at a time; [priority] only
  /// lets an op skip ahead of *pending* normal ops, never past a running one.
  ///
  /// Priority exists for first-paint reads (the chat window's initial rows):
  /// background sync bursts can enqueue thousands of tiny writes, and a strict
  /// FIFO turned that backlog into multi-second blank chat screens. Jumping
  /// ahead of queued writes is safe for those reads because the message
  /// window self-heals through LocalDbChangeBus once the writes land.
  static Future<T> _runSerialized<T>(
    Future<T> Function() action, {
    bool priority = false,
    String? debugLabel,
    void Function(int waitMs, int runMs)? onTiming,
  }) {
    final completer = Completer<T>();
    late final _PendingDbOp op;
    op = _PendingDbOp(
      queuedAtMs: DateTime.now().millisecondsSinceEpoch,
      debugLabel: debugLabel,
      run: () async {
        try {
          completer.complete(await action());
        } catch (error, stackTrace) {
          completer.completeError(error, stackTrace);
        } finally {
          // Runs synchronously before the caller's completer listeners, so
          // onTiming captures (e.g. the initial-load breadcrumb) are visible
          // to the caller right after its await.
          _reportOpTiming(op, onTiming);
        }
      },
    );
    (priority ? _priorityDbOps : _normalDbOps).add(op);
    if (!_dbQueueDraining) {
      _dbQueueDraining = true;
      // Defer the drain start by one microtask: the old promise chain parked
      // every op on `await previous`, and callers rely on an op never running
      // synchronously inside the call stack that enqueued it (guards like
      // isCancelled are flipped synchronously right after enqueueing).
      scheduleMicrotask(() => unawaited(_drainDbQueue()));
    }
    return completer.future;
  }

  static void _reportOpTiming(
    _PendingDbOp op,
    void Function(int waitMs, int runMs)? onTiming,
  ) {
    final finishedAtMs = DateTime.now().millisecondsSinceEpoch;
    final runStartedAtMs = op.runStartedAtMs ?? op.queuedAtMs;
    final waitMs = runStartedAtMs - op.queuedAtMs;
    final runMs = finishedAtMs - runStartedAtMs;
    if (waitMs >= 1500 || runMs >= 1500) {
      debugPrint(
        '⚠️ LocalDb slow queue wait=${waitMs}ms run=${runMs}ms'
        '${op.debugLabel == null ? '' : ' op=${op.debugLabel}'}',
      );
    }
    onTiming?.call(waitMs, runMs);
  }

  static Future<void> _drainDbQueue() async {
    // Anti-starvation: after this many consecutive priority picks, take one
    // normal op (if any waits) so sustained priority traffic cannot postpone
    // normal ops indefinitely.
    const maxConsecutivePriority = 8;
    var consecutivePriority = 0;
    try {
      while (true) {
        _PendingDbOp? op;
        if (_priorityDbOps.isNotEmpty &&
            (consecutivePriority < maxConsecutivePriority ||
                _normalDbOps.isEmpty)) {
          op = _priorityDbOps.removeFirst();
          consecutivePriority++;
        } else if (_normalDbOps.isNotEmpty) {
          op = _normalDbOps.removeFirst();
          consecutivePriority = 0;
        }
        if (op == null) break;
        op.runStartedAtMs = DateTime.now().millisecondsSinceEpoch;
        try {
          await op.run();
        } catch (_) {
          // Op errors reach the caller through its own completer; this guard
          // only keeps the drain loop alive.
        }
      }
    } finally {
      _dbQueueDraining = false;
    }
  }

  /// [isCancelled] 在排队到轮到自己执行时（drain loop 取出该 op 后）检查一次：
  /// 已经过期就直接返回 null，不再跑 [action]。用于连打场景下
  /// 跳过已经被后一次搜索取代、还没轮到执行的过期查询。
  static Future<T?> _withDatabase<T>(
    Future<T> Function(Database db) action, {
    String? expectedUserId,
    bool Function()? isCancelled,
    bool priority = false,
    String? debugLabel,
    void Function(int waitMs, int runMs)? onTiming,
  }) {
    return _runSerialized(() async {
      if (isCancelled?.call() ?? false) {
        return null;
      }
      if (expectedUserId != null && _activeUserId != expectedUserId) {
        return null;
      }
      final db = await _databaseOrNull();
      if (db == null) {
        return null;
      }
      if (expectedUserId != null && _activeUserId != expectedUserId) {
        return null;
      }
      return action(db);
    }, priority: priority, debugLabel: debugLabel, onTiming: onTiming);
  }

  static Future<T> _withDatabaseOr<T>(
    T fallback,
    Future<T> Function(Database db) action, {
    String? expectedUserId,
    bool Function()? isCancelled,
    bool priority = false,
    String? debugLabel,
    void Function(int waitMs, int runMs)? onTiming,
  }) async {
    final result = await _withDatabase(
      action,
      expectedUserId: expectedUserId,
      isCancelled: isCancelled,
      priority: priority,
      debugLabel: debugLabel,
      onTiming: onTiming,
    );
    return result ?? fallback;
  }

  static Future<Database?> _databaseOrNull() async {
    if (_activeUserId == null) {
      return null;
    }
    return database;
  }

  static Future<void> _closeCurrentDb() async {
    if (_db != null) {
      await _db!.close();
      _db = null;
    }
    _markdownRenderCacheSchemaEnsured = false;
  }

  static Future<void> initDatabaseFactory() =>
      LocalDbLifecycle.initDatabaseFactory();

  static DatabaseFactory get databaseFactory {
    final factory = _databaseFactory;
    if (factory == null) {
      throw StateError('LocalDb database factory is not initialized.');
    }
    return factory;
  }

  static Future<void> setActiveUser(String? userId) =>
      LocalDbLifecycle.setActiveUser(userId);

  static Future<Database> get database => LocalDbLifecycle.database;

  static Future<LocalStorageSummary> getStorageSummary({
    String? expectedUserId,
  }) => LocalDbLifecycle.getStorageSummary(expectedUserId: expectedUserId);

  static Future<void> clearActiveUserData() =>
      LocalDbLifecycle.clearActiveUserData();

  /// v1 会话同步游标在 SharedPreferences 的 `session_sync_cursor_<uid>` 里，
  /// 不在 SQLite；v21 迁移写这个标记，让它在升级后的首次启动失效。
  static const String sessionSyncCursorPrefsResetKey = 'session_sync_cursor';

  static Future<bool> hasPendingPrefsReset(String resetKey) =>
      LocalDbLifecycle.hasPendingPrefsReset(resetKey);

  static Future<void> completePrefsReset(String resetKey) =>
      LocalDbLifecycle.completePrefsReset(resetKey);

  static Future<LocalSyncState> getSyncState({
    String streamName = 'chat',
    String? expectedUserId,
  }) => LocalDbSyncRepository.getSyncState(
    streamName: streamName,
    expectedUserId: expectedUserId,
  );

  static Future<void> prepareSyncGeneration(
    String generation, {
    String streamName = 'chat',
    String? expectedUserId,
  }) => LocalDbSyncRepository.prepareGeneration(
    generation,
    streamName: streamName,
    expectedUserId: expectedUserId,
  );

  static Future<void> markSyncBootstrapComplete(
    int bootstrapCursor, {
    required int committedCursor,
    String streamName = 'chat',
    String? expectedUserId,
  }) => LocalDbSyncRepository.markBootstrapComplete(
    bootstrapCursor,
    committedCursor: committedCursor,
    streamName: streamName,
    expectedUserId: expectedUserId,
  );

  static Future<void> recordSyncBootstrapPage({
    required Iterable<String> sessionIds,
    required String nextCursor,
    required int headCursor,
    required int snapshotCursor,
    required bool reset,
    String streamName = 'chat',
    String? expectedUserId,
  }) => LocalDbSyncRepository.recordBootstrapPage(
    sessionIds: sessionIds,
    nextCursor: nextCursor,
    headCursor: headCursor,
    snapshotCursor: snapshotCursor,
    reset: reset,
    streamName: streamName,
    expectedUserId: expectedUserId,
  );

  static Future<Set<String>> getSyncBootstrapSessionIDs({
    String streamName = 'chat',
    String? expectedUserId,
  }) => LocalDbSyncRepository.getBootstrapSessionIDs(
    streamName: streamName,
    expectedUserId: expectedUserId,
  );

  static Future<LocalSyncApplyResult> applySyncBatch(
    Map<String, dynamic> batch, {
    String? expectedUserId,
  }) => LocalDbSyncRepository.applyBatch(batch, expectedUserId: expectedUserId);

  static Future<LocalArchiveApplyResult> applyArchiveMessages(
    List<Map<String, dynamic>> messages, {
    String? expectedUserId,
  }) => LocalDbSyncRepository.applyArchiveMessages(
    messages,
    expectedUserId: expectedUserId,
  );

  static Future<bool> applySessionSnapshot({
    required Map<String, dynamic> session,
    required int sessionStateVersion,
    required int memberStateVersion,
    String? expectedUserId,
  }) => LocalDbSyncRepository.applySessionSnapshot(
    session: session,
    sessionStateVersion: sessionStateVersion,
    memberStateVersion: memberStateVersion,
    expectedUserId: expectedUserId,
  );

  static Future<void> enqueueOutboxCommand({
    required String commandId,
    required String commandKind,
    required Map<String, dynamic> payload,
  }) => LocalDbSyncRepository.enqueueOutboxCommand(
    commandId: commandId,
    commandKind: commandKind,
    payload: payload,
  );

  static Future<void> applySessionCommandWithOutbox({
    required String sessionId,
    required Map<String, dynamic> sessionValues,
    required String commandId,
    required String commandKind,
    required Map<String, dynamic> payload,
  }) => LocalDbSyncRepository.applySessionCommandWithOutbox(
    sessionId: sessionId,
    sessionValues: sessionValues,
    commandId: commandId,
    commandKind: commandKind,
    payload: payload,
  );

  static Future<void> applyPeerCommandWithOutbox({
    required List<String> sessionIds,
    required Map<String, dynamic> sessionValues,
    required String commandId,
    required String commandKind,
    required Map<String, dynamic> payload,
  }) => LocalDbSyncRepository.applyPeerCommandWithOutbox(
    sessionIds: sessionIds,
    sessionValues: sessionValues,
    commandId: commandId,
    commandKind: commandKind,
    payload: payload,
  );

  static Future<bool> insertLocalStubWithOutbox({
    required Map<String, dynamic> message,
    required String commandId,
    required String commandKind,
    required Map<String, dynamic> payload,
    String? expectedUserId,
  }) => LocalDbSyncRepository.insertLocalStubWithOutbox(
    message: message,
    commandId: commandId,
    commandKind: commandKind,
    payload: payload,
    expectedUserId: expectedUserId,
  );

  static Future<bool> replaceLocalStubWithOutbox({
    required String oldClientMsgId,
    required Map<String, dynamic> message,
    required String commandId,
    required Map<String, dynamic> payload,
    bool requireExistingCommand = true,
    String? expectedUserId,
  }) => LocalDbSyncRepository.replaceLocalStubWithOutbox(
    oldClientMsgId: oldClientMsgId,
    message: message,
    commandId: commandId,
    payload: payload,
    requireExistingCommand: requireExistingCommand,
    expectedUserId: expectedUserId,
  );

  static Future<List<LocalOutboxCommand>> getPendingOutboxCommands({
    int limit = 100,
    String? expectedUserId,
  }) => LocalDbSyncRepository.getPendingOutboxCommands(
    limit: limit,
    expectedUserId: expectedUserId,
  );

  static Future<int> backfillPendingMessageOutbox({String? expectedUserId}) =>
      LocalDbSyncRepository.backfillPendingMessageOutbox(
        expectedUserId: expectedUserId,
      );

  static Future<LocalSendAckSettlementResult?> completeOutboxSendAck(
    String commandId,
    String msgId,
    int inboxSeq, {
    int? createdAt,
    String? expectedUserId,
  }) => LocalDbSyncRepository.completeSendAck(
    commandId,
    msgId,
    inboxSeq,
    createdAt: createdAt,
    expectedUserId: expectedUserId,
  );

  static Future<bool> tryAcquireSyncWriterLease({
    required String ownerId,
    Duration ttl = const Duration(seconds: 15),
    int? nowMs,
  }) => LocalDbSyncRepository.tryAcquireWriterLease(
    ownerId: ownerId,
    ttl: ttl,
    nowMs: nowMs,
  );

  static Future<bool> renewSyncWriterLease({
    required String ownerId,
    Duration ttl = const Duration(seconds: 15),
    int? nowMs,
  }) => LocalDbSyncRepository.renewWriterLease(
    ownerId: ownerId,
    ttl: ttl,
    nowMs: nowMs,
  );

  static Future<void> releaseSyncWriterLease({required String ownerId}) =>
      LocalDbSyncRepository.releaseWriterLease(ownerId: ownerId);

  static Future<void> markOutboxAttempt(
    String commandId, {
    required int nextAttemptAt,
    String? expectedUserId,
  }) => LocalDbSyncRepository.markOutboxAttempt(
    commandId,
    nextAttemptAt: nextAttemptAt,
    expectedUserId: expectedUserId,
  );

  static Future<void> acknowledgeOutboxCommand(
    String commandId, {
    String? expectedUserId,
  }) => LocalDbSyncRepository.acknowledgeOutboxCommand(
    commandId,
    expectedUserId: expectedUserId,
  );

  static Future<bool> rejectOutboxCommand(
    LocalOutboxCommand command, {
    String? expectedUserId,
  }) => LocalDbSyncRepository.rejectOutboxCommand(
    command,
    expectedUserId: expectedUserId,
  );

  static Future<Map<String, String>> getSessionHistoryResetCommandStates({
    String? expectedUserId,
  }) => LocalDbSyncRepository.getSessionHistoryResetCommandStates(
    expectedUserId: expectedUserId,
  );

  static Future<List<LocalOutboxCommand>> getPendingSessionHistoryResetCommands(
    String sessionId,
  ) => LocalDbSyncRepository.getPendingSessionHistoryResetCommands(sessionId);

  static Future<Map<String, int>> getAccountCounters() =>
      LocalDbSyncRepository.getAccountCounters();

  static Future<void> batchInsertMessages(List<Map<String, dynamic>> msgs) =>
      LocalDbMessageRepository.batchInsertMessages(msgs);

  static Future<LocalMessageWriteResult> batchInsertMessagesWithResult(
    List<Map<String, dynamic>> msgs, {
    String? expectedUserId,
  }) => LocalDbMessageRepository.batchInsertMessagesWithResult(
    msgs,
    expectedUserId: expectedUserId,
  );

  static Future<void> batchUpsertMessages(List<Map<String, dynamic>> msgs) =>
      LocalDbMessageRepository.batchUpsertMessages(msgs);

  static Future<LocalMessageWriteResult> batchUpsertMessagesWithResult(
    List<Map<String, dynamic>> msgs, {
    String? expectedUserId,
  }) => LocalDbMessageRepository.batchUpsertMessagesWithResult(
    msgs,
    expectedUserId: expectedUserId,
  );

  static Future<void> upsertMessage(
    Map<String, dynamic> msg, {
    String? expectedUserId,
  }) => LocalDbMessageRepository.upsertMessage(
    msg,
    expectedUserId: expectedUserId,
  );

  static Future<int> getMaxInboxSeq({String? expectedUserId}) =>
      LocalDbMessageRepository.getMaxInboxSeq(expectedUserId: expectedUserId);

  static Future<void> insertLocalStub(Map<String, dynamic> msg) =>
      LocalDbMessageRepository.insertLocalStub(msg);

  static Future<void> deleteMessageByLocalSeq(String localSeq) =>
      LocalDbMessageRepository.deleteMessageByLocalSeq(localSeq);

  static Future<List<Map<String, dynamic>>> getSessions({
    String? expectedUserId,
  }) => LocalDbSessionRepository.getSessions(expectedUserId: expectedUserId);

  static Future<Map<String, dynamic>?> getSessionRecord(
    String sessionId, {
    String? expectedUserId,
  }) => LocalDbSessionRepository.getSessionRecord(
    sessionId,
    expectedUserId: expectedUserId,
  );

  static Future<List<Map<String, dynamic>>> getLatestMessages(
    String sessionId, {
    int limit = 60,
    String? expectedUserId,
    bool priority = false,
    void Function(int waitMs, int runMs)? onTiming,
  }) => LocalDbMessageRepository.getLatestMessages(
    sessionId,
    limit: limit,
    expectedUserId: expectedUserId,
    priority: priority,
    onTiming: onTiming,
  );

  static Future<Map<String, dynamic>?> getLatestPreviewableMessage(
    String sessionId, {
    String? expectedUserId,
  }) => LocalDbMessageRepository.getLatestPreviewableMessage(
    sessionId,
    expectedUserId: expectedUserId,
  );

  static Future<List<Map<String, dynamic>>> getMessagesBefore(
    String sessionId, {
    required int beforeCreatedAt,
    required String beforeMsgId,
    int limit = 20,
    bool priority = false,
  }) => LocalDbMessageRepository.getMessagesBefore(
    sessionId,
    beforeCreatedAt: beforeCreatedAt,
    beforeMsgId: beforeMsgId,
    limit: limit,
    priority: priority,
  );

  static Future<List<Map<String, dynamic>>> getMessagesAfter(
    String sessionId, {
    required int afterCreatedAt,
    required String afterMsgId,
    int limit = 20,
    bool priority = false,
  }) => LocalDbMessageRepository.getMessagesAfter(
    sessionId,
    afterCreatedAt: afterCreatedAt,
    afterMsgId: afterMsgId,
    limit: limit,
    priority: priority,
  );

  static Future<List<Map<String, dynamic>>> getRecentMessagesForSession(
    String sessionId, {
    int limit = 30,
  }) => LocalDbMessageRepository.getRecentMessagesForSession(
    sessionId,
    limit: limit,
  );

  static Future<String> getLatestServerMessageId(String sessionId) =>
      LocalDbMessageRepository.getLatestServerMessageId(sessionId);

  static Future<String> getFirstMessageContentBySession(String sessionId) =>
      LocalDbMessageRepository.getFirstMessageContentBySession(sessionId);

  static Future<List<MarkdownRenderCacheRecord>> getMarkdownRenderCachesByKeys(
    List<String> cacheKeys,
  ) => LocalDbMarkdownRenderCacheRepository.getMarkdownRenderCachesByKeys(
    cacheKeys,
  );

  static Future<void> upsertMarkdownRenderCaches(
    List<MarkdownRenderCacheRecord> records, {
    int maxEntries = 1024,
  }) => LocalDbMarkdownRenderCacheRepository.upsertMarkdownRenderCaches(
    records,
    maxEntries: maxEntries,
  );

  static Future<void> upsertSession(
    Map<String, dynamic> session, {
    String? expectedUserId,
  }) => LocalDbSessionRepository.upsertSession(
    session,
    expectedUserId: expectedUserId,
  );

  static Future<void> upsertSessionGroupAvatarMembers(
    String sessionId,
    List<SessionAvatarMember> members,
  ) => LocalDbSessionRepository.upsertSessionGroupAvatarMembers(
    sessionId,
    members,
  );

  static Future<void> upsertSessionPeerAvatarUrl(
    String sessionId,
    String avatarUrl,
  ) =>
      LocalDbSessionRepository.upsertSessionPeerAvatarUrl(sessionId, avatarUrl);

  static Future<void> deleteSessionRecord(
    String sessionId, {
    String? expectedUserId,
  }) => LocalDbSessionRepository.deleteSessionRecord(
    sessionId,
    expectedUserId: expectedUserId,
  );

  static Future<void> deleteConversation(
    String sessionId, {
    String? expectedUserId,
  }) => LocalDbSessionRepository.deleteConversation(
    sessionId,
    expectedUserId: expectedUserId,
  );

  static Future<void> deleteMessage(String msgId, {String? expectedUserId}) =>
      LocalDbMessageRepository.deleteMessage(
        msgId,
        expectedUserId: expectedUserId,
      );

  static Future<void> updateSessionLastMsg(
    String sessionId,
    String lastMsg,
    int updatedAt, {
    String type = 'private',
    String peerId = '',
    int peerType = 0,
    String? expectedUserId,
  }) => LocalDbSessionRepository.updateSessionLastMsg(
    sessionId,
    lastMsg,
    updatedAt,
    type: type,
    peerId: peerId,
    peerType: peerType,
    expectedUserId: expectedUserId,
  );

  static Future<void> bumpSessionActivity(
    String sessionId,
    int updatedAt, {
    String? expectedUserId,
  }) => LocalDbSessionRepository.bumpSessionActivity(
    sessionId,
    updatedAt,
    expectedUserId: expectedUserId,
  );

  static Future<void> updateSessionPeerIdentity(
    String sessionId, {
    required String peerId,
    required int peerType,
    String peerNickname = '',
    String? expectedUserId,
  }) => LocalDbSessionRepository.updateSessionPeerIdentity(
    sessionId,
    peerId: peerId,
    peerType: peerType,
    peerNickname: peerNickname,
    expectedUserId: expectedUserId,
  );

  static Future<void> incrementUnread(
    String sessionId, {
    String? expectedUserId,
  }) => LocalDbSessionRepository.incrementUnread(
    sessionId,
    expectedUserId: expectedUserId,
  );

  static Future<void> incrementUnreadBy(String sessionId, int delta) =>
      LocalDbSessionRepository.incrementUnreadBy(sessionId, delta);

  static Future<void> batchApplySessionDeltas(
    Map<String, Map<String, dynamic>> deltas,
    Map<String, String> typeHints, {
    String? expectedUserId,
  }) => LocalDbSessionRepository.batchApplySessionDeltas(
    deltas,
    typeHints,
    expectedUserId: expectedUserId,
  );

  static Future<void> replaceUnreadCounts(
    Map<String, int> snapshot, {
    String? expectedUserId,
  }) => LocalDbSessionRepository.replaceUnreadCounts(
    snapshot,
    expectedUserId: expectedUserId,
  );

  static Future<void> clearUnread(String sessionId, {String? expectedUserId}) =>
      LocalDbSessionRepository.clearUnread(
        sessionId,
        expectedUserId: expectedUserId,
      );

  static Future<void> setUnreadCount(
    String sessionId,
    int unreadCount, {
    String? expectedUserId,
  }) => LocalDbSessionRepository.setUnreadCount(
    sessionId,
    unreadCount,
    expectedUserId: expectedUserId,
  );

  static Future<void> setUnreadCounts(Map<String, int> unreadBySession) =>
      LocalDbSessionRepository.setUnreadCounts(unreadBySession);

  static Future<void> setSessionPinned(
    String sessionId, {
    required bool isPinned,
    required int pinnedAt,
  }) => LocalDbSessionRepository.setSessionPinned(
    sessionId,
    isPinned: isPinned,
    pinnedAt: pinnedAt,
  );

  static Future<void> setFriendPinned(
    String sessionId, {
    required bool isPinned,
    required int pinnedAt,
  }) => LocalDbSessionRepository.setFriendPinned(
    sessionId,
    isPinned: isPinned,
    pinnedAt: pinnedAt,
  );

  static Future<void> setFriendMuted(
    String sessionId, {
    required bool isMuted,
  }) => LocalDbSessionRepository.setFriendMuted(sessionId, isMuted: isMuted);

  static Future<void> setSessionMuted(
    String sessionId, {
    required bool isMuted,
  }) => LocalDbSessionRepository.setSessionMuted(sessionId, isMuted: isMuted);

  static Future<Map<String, Map<String, dynamic>>> getLastMessages({
    String? expectedUserId,
  }) =>
      LocalDbSessionRepository.getLastMessages(expectedUserId: expectedUserId);

  static Future<void> upsertSessionTitle(
    String sessionId,
    String title, {
    String type = 'private',
  }) =>
      LocalDbSessionRepository.upsertSessionTitle(sessionId, title, type: type);

  static Future<void> upsertSessionTypes(Map<String, String> typeMap) =>
      LocalDbSessionRepository.upsertSessionTypes(typeMap);

  static Future<Map<String, String>> getLatestPeerSenderIds({
    required String myUserId,
  }) => LocalDbMessageRepository.getLatestPeerSenderIds(myUserId: myUserId);

  static Future<Set<String>> getSessionsWithUnreadMentions(
    Map<String, int> unreadCountBySession, {
    required String userId,
  }) => LocalDbMessageRepository.getSessionsWithUnreadMentions(
    unreadCountBySession,
    userId: userId,
  );

  static Future<void> updateAckMsg(
    String localSeq,
    String msgId,
    int inboxSeq, {
    int? createdAt,
  }) => LocalDbMessageRepository.updateAckMsg(
    localSeq,
    msgId,
    inboxSeq,
    createdAt: createdAt,
  );

  static Future<void> updateMessageStatusByLocalSeq(
    String localSeq,
    String status, {
    String? expectedUserId,
  }) => LocalDbMessageRepository.updateMessageStatusByLocalSeq(
    localSeq,
    status,
    expectedUserId: expectedUserId,
  );

  static Future<void> updateAgentDeliveryStatusByMsgId(
    String msgId,
    String agentDeliveryStatus,
  ) => LocalDbMessageRepository.updateAgentDeliveryStatusByMsgId(
    msgId,
    agentDeliveryStatus,
  );

  static Future<void> updateAgentDeliveryStatusBatch(
    List<MapEntry<String, String>> entries,
  ) => LocalDbMessageRepository.updateAgentDeliveryStatusBatch(entries);

  static Future<Map<String, dynamic>?> getMessageByMsgId(String msgId) =>
      LocalDbMessageRepository.getMessageByMsgId(msgId);

  static Future<Map<String, dynamic>?> getMessageByLocalSeq(
    String localSeq, {
    String? expectedUserId,
  }) => LocalDbMessageRepository.getMessageByLocalSeq(
    localSeq,
    expectedUserId: expectedUserId,
  );

  static Future<List<Map<String, dynamic>>> getPendingOutboundMessages({
    int limit = 200,
    String? expectedUserId,
  }) => LocalDbMessageRepository.getPendingOutboundMessages(
    limit: limit,
    expectedUserId: expectedUserId,
  );

  // --- Search ---

  static Future<List<MatchedSession>> searchSessions(
    List<String> keywords, {
    int limit = LocalDbSearchRepository.defaultSessionLimit,
    LocalSearchScope? scope,
  }) => LocalDbSearchRepository.searchSessions(
    keywords,
    limit: limit,
    scope: scope,
  );

  static Future<List<Map<String, dynamic>>> searchSessionRecords(
    List<String> keywords, {
    int limit = LocalDbSearchRepository.defaultSessionLimit,
    LocalSearchScope? scope,
    bool Function()? isCancelled,
    void Function(int waitMs, int runMs)? onTiming,
  }) => LocalDbSearchRepository.searchSessionRecords(
    keywords,
    limit: limit,
    scope: scope,
    isCancelled: isCancelled,
    onTiming: onTiming,
  );

  static Future<List<MatchedMessage>> searchMessages(
    List<String> keywords, {
    int limit = LocalDbSearchRepository.defaultMessageLimit,
    LocalSearchScope? scope,
    bool Function()? isCancelled,
    void Function(int waitMs, int runMs)? onTiming,
  }) => LocalDbSearchRepository.searchMessages(
    keywords,
    limit: limit,
    scope: scope,
    isCancelled: isCancelled,
    onTiming: onTiming,
  );

  static Future<LocalSearchResult> search(
    List<String> keywords, {
    int sessionLimit = LocalDbSearchRepository.defaultSessionLimit,
    int messageLimit = LocalDbSearchRepository.defaultMessageLimit,
    LocalSearchScope? scope,
  }) => LocalDbSearchRepository.search(
    keywords,
    sessionLimit: sessionLimit,
    messageLimit: messageLimit,
    scope: scope,
  );
}

class _PendingDbOp {
  _PendingDbOp({
    required this.run,
    required this.queuedAtMs,
    this.debugLabel,
  });

  final Future<void> Function() run;
  final int queuedAtMs;
  final String? debugLabel;
  int? runStartedAtMs;
}
