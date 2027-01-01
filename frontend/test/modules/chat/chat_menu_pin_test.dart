import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:grix/app/translations/app_translations.dart';
import 'package:grix/data/models/session_model.dart';
import 'package:grix/data/providers/agent_service.dart';
import 'package:grix/data/providers/auth_service.dart';
import 'package:grix/data/providers/im_service.dart';
import 'package:grix/data/providers/local_db.dart';
import 'package:grix/data/providers/oss_service.dart';
import 'package:grix/data/providers/session_service.dart';
import 'package:grix/modules/chat/chat_view.dart';
import 'package:grix/modules/chat/controllers/chat_controller.dart';
import 'package:grix/modules/home/controllers/conversations_controller.dart';
import 'package:grix/modules/home/services/friend_qr_flow_service.dart';
import 'package:grix/shared/utils/sheet_guard.dart';
import 'package:grix/shared/utils/user_image_cache_manager.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _FakeAuthService extends AuthService {
  @override
  bool get isLoggedIn => true;

  @override
  String? get userId => '1001';

  @override
  String? get token => 'test_access_token';
}

class _FakeAgentService extends AgentService {
  @override
  Future<void> loadAgents({String? categoryId}) async {}
}

class _FakeSessionService extends SessionService {
  @override
  bool get isInitialized => true;

  @override
  Future<SessionMessageHistoryResult> fetchMessageHistoryResult({
    required String sessionId,
    String? beforeMsgId,
    int limit = 20,
  }) async {
    return const SessionMessageHistoryResult(
      code: 0,
      messages: [],
      hasMore: false,
    );
  }

  @override
  Future<Map<String, dynamic>?> fetchSessionDetail(String sessionId) async {
    return const {'session_type': 1, 'member_count': 2, 'members': []};
  }

  @override
  Future<SessionDetailResult> fetchSessionDetailResult(String sessionId) async {
    return const SessionDetailResult(
      data: {'session_type': 1, 'member_count': 2, 'members': []},
    );
  }
}

class _FakeOssService extends OssService {}

class _FakeImService extends ImService {
  final peerPinCalls = <Map<String, Object>>[];
  final sessionPinCalls = <Map<String, Object>>[];

  @override
  bool get isConnected => true;

  @override
  Future<bool> setPeerPinned({
    required String peerId,
    required List<String> sessionIds,
    required bool isPinned,
  }) async {
    peerPinCalls.add({
      'peerId': peerId,
      'sessionIds': List<String>.from(sessionIds),
      'isPinned': isPinned,
    });
    return true;
  }

  @override
  Future<bool> setSessionPinned(
    String sessionId, {
    required bool isPinned,
  }) async {
    sessionPinCalls.add({'sessionId': sessionId, 'isPinned': isPinned});
    return true;
  }
}

SessionModel _session({
  required String id,
  required String type,
  String peerId = '',
  int peerType = 1,
  bool pinned = false,
  bool friendPinned = false,
  int activity = 1000,
}) {
  return SessionModel(
    sessionId: id,
    title: id,
    type: type,
    peerId: peerId,
    peerType: peerType,
    updatedAt: activity,
    lastMessageTime: activity,
    isPinned: pinned,
    pinnedAt: pinned ? activity : 0,
    friendIsPinned: friendPinned,
    friendPinnedAt: friendPinned ? activity : 0,
  );
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _FakeImService imService;
  late String userId;

  setUp(() async {
    Get.testMode = true;
    Get.reset();
    SheetGuard.reset();
    UserImageCacheManager.setDisabledForTest(true);
    SharedPreferences.setMockInitialValues({});
    userId = 'chat-menu-pin-${DateTime.now().microsecondsSinceEpoch}';
    Get.put<AuthService>(_FakeAuthService());
    Get.put<AgentService>(_FakeAgentService());
    Get.put<SessionService>(_FakeSessionService());
    Get.put<OssService>(_FakeOssService());
    await LocalDb.setActiveUser(userId);
    imService = _FakeImService();
    Get.put<ImService>(imService);
    Get.put<FriendQrFlowService>(FriendQrFlowService());
  });

  tearDown(() async {
    imService.onClose();
    await LocalDb.setActiveUser(null);
    UserImageCacheManager.setDisabledForTest(false);
    Get.reset();
  });

  Future<void> pumpUntil(
    WidgetTester tester,
    bool Function() cond, {
    int maxRounds = 200,
    String? description,
  }) async {
    for (var round = 0; round < maxRounds && !cond(); round++) {
      await Future<void>.delayed(const Duration(milliseconds: 10));
      // 显式推进 fake clock：BottomSheet 进场动画只在 pump(duration) 时前进。
      await tester.pump(const Duration(milliseconds: 50));
    }
    if (!cond()) {
      fail('Timed out waiting for: ${description ?? 'condition'}');
    }
  }

  ChatController buildChatController({
    required String sessionId,
    required String type,
  }) {
    final controller = Get.put(ChatController());
    controller.sessionId = sessionId;
    controller.chatTitle = sessionId;
    controller.chatType = type;
    return controller;
  }

  Future<void> tapMenuTile(WidgetTester tester, String title) async {
    final tile = find.text(title);
    await tester.ensureVisible(tile);
    await tester.pump();
    await tester.tap(tile);
  }

  Future<void> openChatMenu(
    WidgetTester tester,
    ChatController controller,
  ) async {
    tester.view.physicalSize = const Size(800, 1600);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      GetMaterialApp(
        translations: AppTranslations(),
        locale: const Locale('en', 'US'),
        home: Builder(
          builder: (context) => Scaffold(
            body: Center(
              child: TextButton(
                onPressed: () {
                  showChatMenu(controller, context, fontScale: 1.0);
                },
                child: const Text('open'),
              ),
            ),
          ),
        ),
      ),
    );
    await tester.pump();
    await tester.tap(find.text('open'));
    // 先把 BottomSheet 推入并播完进场动画：listIds 是真异步（需要真实事件
    // 循环的 delay），动画又只在 pump(duration) 推进 fake clock，两者交替。
    for (var i = 0; i < 20; i++) {
      await Future<void>.delayed(const Duration(milliseconds: 10));
      await tester.pump(const Duration(milliseconds: 100));
    }
    await pumpUntil(
      tester,
      () =>
          find.text('Pin to top').evaluate().isNotEmpty ||
          find.text('Unpin').evaluate().isNotEmpty,
      description: 'chat menu pin tile rendered',
    );
  }

  testWidgets(
    'owner-only chat cannot be converted even by a direct controller call',
    (tester) async {
      await tester.runAsync(() async {
        imService.sessions.assignAll([
          _session(id: 'a1', type: 'private', peerId: '42', peerType: 2),
        ]);
        final agents = Get.find<AgentService>().agents;
        agents.assignAll([
          AgentModel(id: '42', agentName: 'bot', agentClientType: 'kilo'),
        ]);
        final chat = ChatController()
          ..sessionId = 'a1'
          ..chatType = 'private';
        expect(chat.canConvertToGroup, isFalse);
        expect(await chat.convertToGroup(), isFalse);
        agents.assignAll([
          AgentModel(id: '42', agentName: 'bot', agentClientType: 'claude'),
        ]);
        expect(chat.canConvertToGroup, isTrue);
      });
    },
  );

  testWidgets('对端已在首页置顶、当前私聊会话未置顶：菜单显示 Pin to top，点击走会话级接口', (
    WidgetTester tester,
  ) async {
    await tester.runAsync(() async {
      // 同一对端 alice 的两条私聊线程：a2 带对端级置顶标记
      // （friendIsPinned，首页对端分组因此置顶），a1 自身未置顶。
      imService.sessions.assignAll([
        _session(id: 'a1', type: 'private', peerId: 'alice'),
        _session(id: 'a2', type: 'private', peerId: 'alice', friendPinned: true),
      ]);
      final conversations = Get.put(ConversationsController());
      final chat = buildChatController(sessionId: 'a1', type: 'private');

      // 前置条件：首页分组视角下该对端确实处于置顶状态。
      expect(
        conversations.findConversationItemBySession('a1')?.isPinned,
        isTrue,
        reason: '对端分组在首页必须是置顶状态，才能复现原 bug 场景',
      );

      await openChatMenu(tester, chat);

      // 菜单只反映当前会话自身的会话级置顶状态。
      expect(find.text('Pin to top'), findsOneWidget);
      expect(find.text('Unpin'), findsNothing);

      await tapMenuTile(tester, 'Pin to top');
      await pumpUntil(
        tester,
        () => imService.sessionPinCalls.isNotEmpty,
        description: 'session-level pin call issued',
      );

      expect(imService.sessionPinCalls.single, {
        'sessionId': 'a1',
        'isPinned': true,
      });
      expect(imService.peerPinCalls, isEmpty, reason: '不得触碰对端级置顶');
      // 对端在首页的置顶状态（由 a2 的 friendIsPinned 承载）不受影响。
      expect(imService.findSessionById('a2')?.friendIsPinned, isTrue);
      expect(imService.findSessionById('a2')?.isPinned, isFalse);
    });
  });

  testWidgets('当前会话已置顶：菜单显示 Unpin，点击走会话级取消置顶', (
    WidgetTester tester,
  ) async {
    await tester.runAsync(() async {
      imService.sessions.assignAll([
        _session(id: 'a1', type: 'private', peerId: 'alice', pinned: true),
      ]);
      Get.put(ConversationsController());
      final chat = buildChatController(sessionId: 'a1', type: 'private');

      await openChatMenu(tester, chat);

      expect(find.text('Unpin'), findsOneWidget);
      expect(find.text('Pin to top'), findsNothing);

      await tapMenuTile(tester, 'Unpin');
      await pumpUntil(
        tester,
        () => imService.sessionPinCalls.isNotEmpty,
        description: 'session-level unpin call issued',
      );

      expect(imService.sessionPinCalls.single, {
        'sessionId': 'a1',
        'isPinned': false,
      });
      expect(imService.peerPinCalls, isEmpty);
    });
  });

  testWidgets('群聊：分组键为 session:<id>，菜单置顶仍走会话级接口', (
    WidgetTester tester,
  ) async {
    await tester.runAsync(() async {
      imService.sessions.assignAll([_session(id: 'g1', type: 'group')]);
      final conversations = Get.put(ConversationsController());
      final chat = buildChatController(sessionId: 'g1', type: 'group');

      expect(
        conversations.findConversationItemBySession('g1')?.groupKey,
        'session:g1',
      );

      await openChatMenu(tester, chat);

      expect(find.text('Pin to top'), findsOneWidget);
      await tapMenuTile(tester, 'Pin to top');
      await pumpUntil(
        tester,
        () => imService.sessionPinCalls.isNotEmpty,
        description: 'group session-level pin call issued',
      );

      expect(imService.sessionPinCalls.single, {
        'sessionId': 'g1',
        'isPinned': true,
      });
      expect(imService.peerPinCalls, isEmpty);
    });
  });
}
