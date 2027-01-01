import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:grix/data/models/connector_admin_model.dart';
import 'package:grix/data/providers/agent_service.dart';
import 'package:grix/data/providers/im_service.dart';
import 'package:grix/modules/system/connector_admin_client.dart';
import 'package:grix/modules/system/agent_client_type_meta.dart';

/// 记录调用并回放预设结果的 ImService；连接器管理只走 requestConnectorAdmin，
/// 这里替掉它就能在不起 WS 的情况下钉住线上契约的解析。
class _FakeImService extends ImService {
  final calls = <Map<String, dynamic>>[];
  Object? nextResult;
  Object? nextError;
  Object? Function(String)? respond;

  @override
  Future<dynamic> requestConnectorAdmin({
    required String agentId,
    required String op,
    Map<String, dynamic>? args,
  }) async {
    calls.add({'agent_id': agentId, 'op': op, 'args': args});
    if (respond != null) return respond!(op);
    if (nextError != null) throw nextError!;
    return nextResult;
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _FakeImService im;
  late ConnectorAdminClient client;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    im = _FakeImService();
    Get.put<ImService>(im);
    client = ConnectorAdminClient('agent-channel');
  });

  tearDown(Get.reset);

  // 契约守卫：list_installable 回的是对象 {platform, agents:[...]}（与连接器
  // GET /api/install 一致），不是裸数组。按数组解析会得到空列表，用户看到"没有
  // 可安装的类型"，这里钉住对象形态。
  test('listInstallable parses the {platform, agents} envelope', () async {
    im.nextResult = {
      'platform': 'darwin',
      'agents': [
        {'agentType': 'claude', 'label': 'Claude', 'installed': true},
        {'agent_type': 'codex', 'label': 'Codex'},
        {'label': 'no type, must be dropped'},
      ],
    };

    final list = await client.listInstallable();

    expect(list.platform, 'darwin');
    expect(list.agents.map((a) => a.agentType), ['claude', 'codex']);
    expect(list.agents.first.installed, isTrue);
    expect(list.agents[1].installed, isFalse);
    expect(im.calls.single['op'], 'list_installable');
    expect(im.calls.single['args'], {'verify_profiles': true});
    expect(im.calls.single['agent_id'], 'agent-channel');
  });

  test('verified catalog distinguishes upgrade, manual and ready', () async {
    im.nextResult = {
      'agents': [
        {
          'agentType': 'cline',
          'installedPath': '/bin/cline',
          'requirement': 'cline >= 3.0.66',
          'supported': true,
        },
        {
          'agentType': 'droid',
          'installedPath': '/bin/droid',
          'requirement': 'droid >= 0.236.0',
          'supported': false,
        },
        {'agentType': 'kilo', 'installed': true},
      ],
    };
    final items = (await client.listInstallable()).agents;
    expect(items.first.needsUpgrade, isTrue);
    expect(items[1].canInstall(optIn: true), isFalse);
    expect(items.last.needsUpgrade, isFalse);
    im.nextResult = {'agentType': 'cline', 'status': 'started'};
    await client.install('cline', upgrade: true);
    expect(im.calls.last['args'], {'agent_type': 'cline', 'upgrade': true});
    im.nextResult = {'agent_id': '123', 'binding_pending': true};
    expect(
      (await client.createAgent(
        agentName: 'c',
        clientType: 'cline',
      )).bindingPending,
      isTrue,
    );
  });

  test('install sends the agent_type arg', () async {
    im.nextResult = {'agentType': 'codex', 'status': 'started'};

    await client.install('codex');

    expect(im.calls.single['op'], 'install');
    expect(im.calls.single['args'], {'agent_type': 'codex'});
  });

  test(
    'opt-in installs require an acknowledgement and matching progress',
    () async {
      final rejected = throwsA(isA<ConnectorAdminException>());
      for (final reply in [
        null,
        {'agentType': 'cline', 'status': 'started'},
        {'agentType': 'kilo', 'status': 'failed'},
      ]) {
        im.nextResult = reply;
        await expectLater(client.install('kilo'), rejected);
      }
      for (final status in ['started', 'in_progress']) {
        im.nextResult = {'agentType': 'kilo', 'status': status};
        await client.install('kilo');
      }
      im.nextResult = {'agentType': 'cline', 'status': 'done'};
      await expectLater(client.installProgress('kilo'), rejected);
      im.nextResult = {'agentType': 'kilo', 'status': 'unknown'};
      expect((await client.installProgress('kilo')).isUnknown, isTrue);
    },
  );

  test(
    'legacy install catalog keeps stable types and requires opt-in support',
    () async {
      im.nextResult = [
        {'agent_type': 'codex'},
        {'agentType': 'kilo'},
      ];
      final list = await client.listInstallable();
      expect(list.agents.first.canInstall(optIn: false), isTrue);
      expect(list.agents.last.canInstall(optIn: true), isFalse);
    },
  );

  test('installProgress falls back to unknown on a malformed result', () async {
    im.nextResult = 'nonsense';

    final progress = await client.installProgress('codex');

    expect(progress.status, 'unknown');
    expect(progress.isDone, isFalse);
    expect(progress.isError, isFalse);
  });

  test('installProgress surfaces the connector error status', () async {
    im.nextResult = {'status': 'error', 'error': 'npm exited 1'};

    final progress = await client.installProgress('codex');

    expect(progress.isError, isTrue);
    expect(progress.error, 'npm exited 1');
  });

  test(
    'all CLI profiles are private and stable chat types retain group support',
    () {
      for (final meta in kOptInAgentClientTypes) {
        final agent = AgentModel(
          id: '1',
          agentName: 'a',
          agentClientType: meta.clientType,
        );
        expect(agent.ownerChatOnly, isTrue);
        expect(agent.canJoinGroup, isFalse);
      }
      expect(
        AgentModel(
          id: '1',
          agentName: 'a',
          agentClientType: 'claude',
        ).canJoinGroup,
        isTrue,
      );
      expect(
        AgentModel(
          id: '1',
          agentName: 'a',
          mediaCapability: 'voice',
        ).canJoinGroup,
        isFalse,
      );
    },
  );

  test('ZeroClaw retries the same alias with the original binding', () async {
    im.respond = (op) => op == 'create_agent'
        ? {
            'agent_id': '42',
            'agent_name': 'c',
            'client_type': 'zeroclaw',
            'binding_pending': true,
            'api_key': 'fixture',
            'api_endpoint': 'ws://invalid',
          }
        : {'name': 'c', 'started': true};
    final created = await client.createAgent(
      agentName: 'c',
      clientType: 'zeroclaw',
      agentAlias: 'team_1',
      pollDelay: Duration.zero,
      offerRetry: (_) async => true,
      lookup: (id) async => AgentModel(
        id: id,
        agentName: 'c',
        agentClientType: 'zeroclaw',
        online: false,
        apiEndpoint: 'ws://invalid',
      ),
    );
    expect(created.bindingPending, isFalse);
    expect(im.calls.map((e) => e['op']), ['create_agent', 'add_agent']);
    for (final call in im.calls) {
      expect(call['args']['agent_alias'], 'team_1');
      expect(call['args']['request_id'], im.calls.first['args']['request_id']);
    }
    expect(im.calls.last['args']['agent_id'], '42');
  });

  const pending = {
    'agent_id': '42',
    'agent_name': 'c',
    'client_type': 'cline',
    'binding_pending': true,
    'api_key': 'fixture',
    'api_endpoint': 'ws://invalid',
  };
  AgentModel agent(String id, bool online) => AgentModel(
    id: id,
    agentName: 'c',
    agentClientType: 'cline',
    online: online,
    apiEndpoint: 'ws://invalid',
  );
  test(
    'lost create uses a read-only lookup by original request and verifies late connection',
    () async {
      im.respond = (op) {
        if (op == 'create_agent') {
          throw const ConnectorAdminException('lost', code: 'timeout');
        }
        return {
          'agent_id': '42',
          'binding_pending': true,
          'client_type': 'cline',
          'agent_name': 'c',
        };
      };
      var reads = 0;
      final created = await client.createAgent(
        agentName: 'c',
        clientType: 'cline',
        pollDelay: Duration.zero,
        lookup: (id) async => agent(id, ++reads == 2),
      );
      expect(created.bindingPending, isFalse);
      expect(im.calls.map((e) => e['op']), ['create_agent', 'binding_status']);
      expect(im.calls.last['args'], {
        'request_id': im.calls.first['args']['request_id'],
      });
    },
  );
  test(
    'retries only original pending binding after owner confirmation',
    () async {
      im.respond = (op) =>
          op == 'create_agent' ? pending : {'name': 'c', 'started': true};
      final created = await client.createAgent(
        agentName: 'c',
        clientType: 'cline',
        pollDelay: Duration.zero,
        lookup: (id) async => agent(id, false),
        offerRetry: (id) async => id == '42',
      );
      expect(created.bindingPending, isFalse);
      expect(im.calls.map((e) => e['op']), ['create_agent', 'add_agent']);
      expect(im.calls.last['agent_id'], 'agent-channel');
      expect(im.calls.last['args'], {
        'name': 'c',
        'request_id': im.calls.first['args']['request_id'],
        'agent_id': '42',
        'api_key': 'fixture',
        'ws_url': 'ws://invalid',
        'client_type': 'cline',
      });
    },
  );
  test(
    'different online ID and stale scope never trigger replay or success',
    () async {
      im.nextResult = pending;
      await expectLater(
        client.createAgent(
          agentName: 'c',
          clientType: 'cline',
          isCurrent: () => false,
        ),
        throwsA(
          isA<ConnectorAdminException>().having(
            (e) => e.code,
            'code',
            'cancelled',
          ),
        ),
      );
      expect(im.calls, isEmpty);
      for (final closeAfterSend in [true, false]) {
        final created = await client.createAgent(
          agentName: 'c',
          clientType: 'cline',
          isCurrent: () => !closeAfterSend || im.calls.isEmpty,
          pollDelay: Duration.zero,
          lookup: (id) async => agent('43', true),
          offerRetry: (id) async => true,
        );
        expect(created.bindingPending, isTrue);
      }
      expect(im.calls.map((e) => e['op']), ['create_agent', 'create_agent']);
    },
  );

  test(
    'reopened host checks saved IDs only for the original owner and clears confirmed state',
    () async {
      SharedPreferences.setMockInitialValues({});
      final scoped = ConnectorAdminClient('a', ownerId: 'owner');
      im.nextResult = pending;
      await scoped.createAgent(agentName: 'c', clientType: 'cline');
      final prefs = await SharedPreferences.getInstance();
      expect(
        prefs.getKeys().single,
        'connector.binding.owner.a.${im.calls.single['args']['request_id']}',
      );
      expect(prefs.get(prefs.getKeys().single), isA<int>());
      expect(
        await ConnectorAdminClient(
          'a',
          ownerId: 'other',
        ).previousBindings(() => true),
        isEmpty,
      );
      expect(
        await ConnectorAdminClient(
          'b',
          ownerId: 'owner',
        ).previousBindings(() => true),
        isEmpty,
      );
      expect(
        (await scoped.previousBindings(() => true)).single.bindingPending,
        isTrue,
      );
      im.nextResult = {
        'binding_pending': false,
        'agent_id': '42',
        'agent_name': 'c',
      };
      expect((await scoped.previousBindings(() => true)).single.agentId, '42');
      expect(prefs.getKeys(), isEmpty);
      expect(im.calls.map((c) => c['op']), [
        'create_agent',
        'binding_status',
        'binding_status',
      ]);
    },
  );
  test(
    'recheck rotates past unconfirmed IDs, reports expiry and removes rejected requests',
    () async {
      final expires = DateTime.now()
          .add(const Duration(hours: 1))
          .millisecondsSinceEpoch;
      const prefix = 'connector.binding.owner.a.';
      SharedPreferences.setMockInitialValues({
        for (var i = 0; i < 7; i++) '$prefix$i': expires + i,
        '${prefix}expired': 1,
      });
      final scoped = ConnectorAdminClient('a', ownerId: 'owner');
      final issues = <String>[];
      im.respond = (_) {
        final id = im.calls.last['args']['request_id'];
        if (id == '0') return pending;
        if (id == '1') {
          throw const ConnectorAdminException(
            'rejected',
            code: 'binding_failed',
          );
        }
        throw const ConnectorAdminException(
          'unconfirmed',
          code: 'binding_unknown',
        );
      };
      expect(
        await scoped.previousBindings(() => true, onIssue: issues.add),
        isEmpty,
      );
      expect(im.calls, hasLength(5));
      expect(issues, hasLength(6));
      expect(
        (await scoped.previousBindings(
          () => true,
          onIssue: issues.add,
        )).single.agentId,
        '42',
      );
      expect(issues, contains('binding_failed'));
      final prefs = await SharedPreferences.getInstance();
      expect(prefs.containsKey('${prefix}expired'), isFalse);
      expect(prefs.containsKey('${prefix}1'), isFalse);
      expect(prefs.containsKey('${prefix}0'), isTrue);
    },
  );

  test(
    'lost response followed by explicit rejection clears tracking',
    () async {
      SharedPreferences.setMockInitialValues({});
      final scoped = ConnectorAdminClient('a', ownerId: 'owner');
      im.respond = (op) => throw ConnectorAdminException(
        'fixture',
        code: op == 'create_agent' ? 'timeout' : 'binding_failed',
      );
      await expectLater(
        scoped.createAgent(
          agentName: 'c',
          clientType: 'cline',
          pollDelay: Duration.zero,
        ),
        throwsA(
          isA<ConnectorAdminException>().having(
            (e) => e.code,
            'code',
            'binding_failed',
          ),
        ),
      );
      expect((await SharedPreferences.getInstance()).getKeys(), isEmpty);
      expect(im.calls, hasLength(2));
    },
  );

  test('manual retry rejects a mismatched connector agent ID', () async {
    im.respond = (op) => op == 'create_agent'
        ? pending
        : {'name': 'c', 'agent_id': '43', 'started': true};
    final created = await client.createAgent(
      agentName: 'c',
      clientType: 'cline',
      pollDelay: Duration.zero,
      lookup: (id) async => agent(id, false),
      offerRetry: (_) async => true,
    );
    expect(created.bindingPending, isTrue);
  });

  test('missing creation identity is an unknown binding outcome', () async {
    im.nextResult = {'agent_name': 'lost'};
    await expectLater(
      client.createAgent(agentName: 'lost', clientType: 'cline'),
      throwsA(
        isA<ConnectorAdminException>().having(
          (e) => e.code,
          'code',
          ConnectorAdminErrorCode.bindingUnknown,
        ),
      ),
    );
  });

  test('createAgent returns the fields the backend echoes back', () async {
    im.nextResult = {
      'agent_id': '123',
      'agent_name': 'claude-1',
      'client_type': 'claude',
      'session_id': 'sess-1',
    };

    final created = await client.createAgent(
      agentName: 'claude-1',
      clientType: 'claude',
    );

    expect(created.agentId, '123');
    expect(created.sessionId, 'sess-1');
    expect(im.calls.single['op'], 'create_agent');
    expect(im.calls.single['args'], {
      'agent_name': 'claude-1',
      'client_type': 'claude',
      'request_id': isNotEmpty,
    });
  });

  // 升级提示守卫：连接器太老时后端回 unsupported、连接器自己不认识 op 时回
  // unsupported_op，两者都必须被认成"要升级连接器"，否则用户只会看到一句
  // 看不懂的错误并反复重试。
  test('unsupported error codes both mean "upgrade the connector"', () {
    expect(
      const ConnectorAdminException('x', code: 'unsupported').isUnsupported,
      isTrue,
    );
    expect(
      const ConnectorAdminException('x', code: 'unsupported_op').isUnsupported,
      isTrue,
    );
    expect(
      const ConnectorAdminException('x', code: 'internal_error').isUnsupported,
      isFalse,
    );
    expect(
      const ConnectorAdminException('x', code: 'offline').isOffline,
      isTrue,
    );
  });

  // host_name 是后端新加的显式字段；老后端只有 config.host_meta.hostname，
  // 两条路都要能归到同一台机器上，否则升级期间分组会碎掉。
  test('AgentModel reads host name from host_name or config fallback', () {
    final withField = AgentModel.fromJson({
      'id': '1',
      'agent_name': 'a',
      'host_name': 'gcf-mac',
      'supports_connector_admin': true,
      'config': {
        'host_meta': {'hostname': 'stale-name'},
      },
    });
    expect(withField.hostname, 'gcf-mac');
    expect(withField.supportsConnectorAdmin, isTrue);

    final legacy = AgentModel.fromJson({
      'id': '2',
      'agent_name': 'b',
      'config': {
        'host_meta': {'hostname': 'gcf-mac'},
      },
    });
    expect(legacy.hostname, 'gcf-mac');
    expect(legacy.supportsConnectorAdmin, isFalse);
  });
}
