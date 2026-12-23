import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:grix/data/providers/session_service.dart';

class _Adapter implements HttpClientAdapter {
  _Adapter(this.status, this.body, this.contentType);

  final int status;
  final String body;
  final String contentType;

  @override
  void close({bool force = false}) {}

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async => ResponseBody.fromString(
    body,
    status,
    headers: {
      Headers.contentTypeHeader: [contentType],
    },
  );
}

Future<SessionDetailResult> _fetch(
  int status,
  String body,
  String contentType,
) async {
  final dio = Dio(BaseOptions(baseUrl: 'https://example.com/v1'))
    ..httpClientAdapter = _Adapter(status, body, contentType);
  return SessionService.forTest(dio).fetchSessionDetailResult('s-1');
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  for (final status in [403, 404]) {
    test('gateway HTML $status is not an access-lost result', () async {
      final result = await _fetch(
        status,
        '<html><body><h1>$status</h1><hr>nginx</body></html>',
        'text/html',
      );
      expect(result.code, 50001);
      expect(result.httpStatus, status);
    });
  }

  test('business codes in the body still report access loss', () async {
    final denied = await _fetch(
      403,
      jsonEncode({'code': 4003, 'msg': 'permission denied'}),
      Headers.jsonContentType,
    );
    expect(denied.code, 4003);

    final missing = await _fetch(
      404,
      jsonEncode({'code': 4004, 'msg': 'session not found'}),
      Headers.jsonContentType,
    );
    expect(missing.code, 4004);
  });
}
