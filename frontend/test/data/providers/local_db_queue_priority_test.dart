import 'dart:async';

import 'package:flutter_test/flutter_test.dart';
import 'package:grix/data/providers/local_db.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  // 首屏读（priority）必须能插队到排队中的普通写之前，而普通 op 之间保持
  // FIFO。后台同步洪峰（成千上万条小写入）不再把聊天首屏的初始读压在队尾。
  test('priority read enqueued later runs before pending normal ops', () async {
    final userId = 'queue-priority-${DateTime.now().microsecondsSinceEpoch}';
    await LocalDb.initDatabaseFactory();
    await LocalDb.setActiveUser(userId);
    try {
      await LocalDb.batchInsertMessages([
        {
          'msg_id': '9001',
          'session_id': 's-priority',
          'sender_id': 'u1',
          'sender_type': 1,
          'msg_type': 1,
          'content': '已落库消息',
          'created_at': 1000,
        },
      ]);

      final gate = Completer<void>();
      final blocked = LocalDb.blockQueueForTest(gate.future);

      final order = <String>[];
      List<Map<String, dynamic>>? priorityRows;
      var priorityTimingReported = false;

      // 排队中的普通写：先于 priority 读入队，但应后于它执行。
      final normalWrite = LocalDb.insertLocalStub({
        'msg_id': '9002',
        'session_id': 's-priority',
        'sender_id': 'u1',
        'sender_type': 1,
        'msg_type': 1,
        'content': '排队中的写入',
        'created_at': 2000,
      }).then((_) => order.add('normal_write'));

      final priorityRead = LocalDb.getLatestMessages(
        's-priority',
        limit: 10,
        priority: true,
        onTiming: (_, __) => priorityTimingReported = true,
      ).then((rows) {
        order.add('priority_read');
        priorityRows = rows;
        // onTiming 必须先于调用方恢复执行（首屏 breadcrumb 依赖该时序）。
        expect(priorityTimingReported, isTrue);
      });

      final normalRead = LocalDb.getLatestMessages(
        's-priority',
        limit: 10,
      ).then((_) => order.add('normal_read'));

      gate.complete();
      await blocked;
      await Future.wait([normalWrite, priorityRead, normalRead]);

      expect(order, ['priority_read', 'normal_write', 'normal_read']);
      // priority 读插队成功：它看不到排在其后执行的写入。
      expect(
        priorityRows!.map((row) => row['msg_id']),
        isNot(contains('9002')),
      );
      expect(priorityRows!.map((row) => row['msg_id']), contains('9001'));

      // 普通 FIFO 读能看到之前排队的写入。
      final afterAll = await LocalDb.getLatestMessages(
        's-priority',
        limit: 10,
      );
      expect(afterAll.map((row) => row['msg_id']), contains('9002'));
    } finally {
      await LocalDb.setActiveUser(null);
    }
  });
}
