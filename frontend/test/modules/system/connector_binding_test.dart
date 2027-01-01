import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:grix/modules/system/grix_connector_service.dart';

class _Script implements HttpClientAdapter {
  final requests = <RequestOptions>[];
  final replies = <(int, Object)>[];
  @override
  void close({bool force = false}) {}

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    final (status, data) = replies.removeAt(0);
    if (status == 0) {
      throw DioException(
        requestOptions: options,
        type: DioExceptionType.receiveTimeout,
      );
    }
    return ResponseBody.fromString(
      jsonEncode(data),
      status,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }
}

void main() {
  const config = {
    'name': 'local',
    'agent_id': '42',
    'client_type': 'cline',
    'api_key': 'fixture',
    'ws_url': 'ws://invalid',
  };
  late _Script adapter;
  late GrixConnectorService service;
  final deleted = <String>[];
  Future<bool> bind([Map<String, dynamic> data = config]) =>
      service.bindCreatedAgent(
        data,
        pollDelay: Duration.zero,
        rollback: (id) async {
          deleted.add(id);
          return true;
        },
      );
  setUp(() {
    deleted.clear();
    adapter = _Script();
    service = GrixConnectorService(environment: const {})
      ..httpAdapter = adapter;
  });

  test(
    'missing endpoint, offline listener and definite rejection compensate only the new row',
    () async {
      expect(await bind({...config, 'ws_url': ''}), isFalse);
      expect(adapter.requests, isEmpty);
      adapter.replies.addAll([
        (0, {}),
        (200, []),
        (422, {'code': 'ADD_REJECTED', 'error': 'version'}),
      ]);
      expect(await bind(), isFalse);
      expect(await bind(), isFalse);
      expect(deleted, ['42', '42', '42']);
      expect(service.lastError.value, 'version');
      expect(adapter.requests.where((r) => r.method == 'POST').length, 1);
    },
  );

  test(
    'retries the identical binding once after a lost acknowledgement',
    () async {
      adapter.replies.addAll([
        (200, []),
        (0, {}),
        (201, {'ok': true}),
      ]);
      expect(await bind(), isTrue);
      expect(deleted, isEmpty);
      expect(adapter.requests.skip(1).map((r) => r.data), [config, config]);
    },
  );

  test(
    'pending or contradictory admin responses never trigger success or rollback',
    () async {
      for (final reply in [
        (202, {'binding_pending': true}),
        (201, {'ok': true, 'started': false}),
        (201, {'ok': true, 'agent_id': 'other'}),
      ]) {
        adapter.replies.addAll([
          (200, []),
          reply,
          reply,
          (200, []),
          (200, []),
          (200, []),
        ]);
        expect(await bind(), isFalse);
        expect(deleted, isEmpty);
        expect(adapter.replies, isEmpty);
      }
    },
  );

  for (final id in ['42', '43']) {
    test(
      'ambiguous failure reconciles only the connected ID $id without deletion',
      () async {
        adapter.replies.addAll([
          (200, []),
          (0, {}),
          (422, {'code': 'ADD_REJECTED'}),
          (
            200,
            [
              {
                'agentId': id,
                'name': 'local',
                'clientType': 'cline',
                'wsConnected': true,
              },
            ],
          ),
        ]);
        expect(await bind(), id == '42');
        expect(deleted, isEmpty);
        expect(adapter.requests.length, id == '42' ? 4 : 6);
      },
    );
  }

  test(
    'waits for a delayed matching connection before offering retry',
    () async {
      adapter.replies.addAll([
        (200, []),
        (0, {}),
        (0, {}),
        (200, []),
        (
          200,
          [
            {
              'agentId': '42',
              'clientType': 'cline',
              'name': 'local',
              'wsConnected': true,
            },
          ],
        ),
      ]);
      expect(await bind(), isTrue);
      expect(deleted, isEmpty);
      expect(adapter.requests.length, 5);
    },
  );

  test(
    'manual replay uses the same credentials and cannot trigger compensation',
    () async {
      adapter.replies.addAll([
        (200, []),
        (0, {}),
        (0, {}),
        (200, []),
        (200, []),
        (200, []),
        (200, []),
        (422, {'code': 'ADD_REJECTED'}),
        (200, []),
        (200, []),
        (200, []),
      ]);
      expect(
        await service.bindCreatedAgent(
          config,
          pollDelay: Duration.zero,
          rollback: (id) async => fail('cannot delete after timeout'),
          offerRetry: (id) async => id == '42',
        ),
        isFalse,
      );
      expect(
        adapter.requests.where((r) => r.method == 'POST').map((r) => r.data),
        [config, config, config],
      );
    },
  );

  test(
    'reads current loopback port, blocks malformed data and stale listeners',
    () async {
      final root = Directory.systemTemp.createTempSync('binding-port-');
      addTearDown(() => root.deleteSync(recursive: true));
      final file = File('${root.path}/data/admin-port')
        ..createSync(recursive: true);
      service = GrixConnectorService(
        environment: {
          'GRIX_CONNECTOR_HOME': root.path,
          'GRIX_ADMIN_PORT': '31001',
        },
      )..httpAdapter = adapter;
      for (final value in [
        '0',
        '65536',
        '-1',
        'localhost:80',
        '1234/x',
        '0x10',
        '',
      ]) {
        file.writeAsStringSync(value);
        expect(await bind(), isFalse);
      }
      expect(adapter.requests, isEmpty);
      file.writeAsStringSync('31002\n');
      adapter.replies.addAll([
        (200, {'unrelated': true}),
        (200, []),
        (201, {'ok': true}),
        (200, []),
      ]);
      expect(await bind(), isFalse);
      expect(adapter.requests.single.data, isNull);
      expect(await bind(), isTrue);
      file.deleteSync();
      await service.listInstallable();
      expect(adapter.requests.map((r) => r.uri.port), [
        31002,
        31002,
        31002,
        31001,
      ]);
      expect(
        adapter.requests.every(
          (r) => r.uri.host == '127.0.0.1' && !r.followRedirects,
        ),
        isTrue,
      );
    },
  );

  test(
    'discovers independent health and admin listeners under the user home',
    () async {
      final root = Directory.systemTemp.createTempSync('health-port-');
      addTearDown(() => root.deleteSync(recursive: true));
      for (final entry in {
        'health-port': '31004',
        'admin-port': '31005',
      }.entries) {
        File('${root.path}/.grix/data/${entry.key}')
          ..createSync(recursive: true)
          ..writeAsStringSync(entry.value);
      }
      service = GrixConnectorService(environment: {'HOME': root.path})
        ..httpAdapter = adapter;
      adapter.replies.addAll([
        (200, {'status': 'shutting_down'}),
        (200, []),
      ]);
      await service.checkHealth();
      await service.getAgents();
      expect(adapter.requests.map((r) => r.uri.port), [31004, 31005]);
    },
  );

  test('only a detected incompatible installation opts into upgrade', () async {
    service.installedClients.add(
      InstalledClientCommand.fromJson({
        'client_type': 'cline',
        'installed': false,
        'path': '/bin/cline',
        'requirement': 'cline >= 3.0.66',
      }),
    );
    for (final id in ['cline', 'kilo']) {
      adapter.replies.add((
        200,
        {'ok': true, 'agentType': id, 'phase': 'completed'},
      ));
      expect(await service.installAgentViaApi(id), isTrue);
    }
    expect(adapter.requests.first.data, {
      'agentType': 'cline',
      'upgrade': true,
    });
    expect(adapter.requests.last.data, {'agentType': 'kilo'});
  });
}
