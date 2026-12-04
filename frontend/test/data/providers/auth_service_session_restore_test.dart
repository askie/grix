import 'package:flutter_test/flutter_test.dart';
import 'package:grix/data/providers/auth_service.dart';
import 'package:grix/shared/utils/device_identity.dart';
import 'package:grix/shared/utils/device_identity_store.dart';
import 'package:get/get.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _MemoryBackend implements DeviceIdentityBackend {
  String? value;

  @override
  Future<String?> read() async => value;

  @override
  Future<void> write(String next) async {
    value = next;
  }
}

class _FakeAuthService extends AuthService {
  TokenRefreshStatus refreshStatus = TokenRefreshStatus.ready;
  int unauthorizedCalls = 0;

  @override
  Future<TokenRefreshStatus> ensureTokenFreshStatus({
    bool force = false,
    Duration threshold = const Duration(minutes: 5),
  }) async {
    return refreshStatus;
  }

  @override
  void handleUnauthorized({String? expectedAccessToken}) {
    unauthorizedCalls++;
    logout(notifyServer: false);
  }
}

void main() {
  late _FakeAuthService service;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    SharedPreferences.setMockInitialValues({
      'access_token': 'stored_access',
      'refresh_token': 'stored_refresh',
      'access_expires_at_ms': 1,
      'user_id': '1001',
      'username': 'tester',
      'nickname': 'Tester',
    });
    service = _FakeAuthService();
  });

  tearDown(() {
    Get.reset();
  });

  test('init clears stored auth when refresh session is invalid', () async {
    service.refreshStatus = TokenRefreshStatus.invalidSession;

    await service.init();

    final prefs = await SharedPreferences.getInstance();
    expect(service.isLoggedIn, isFalse);
    expect(service.token, isNull);
    expect(prefs.getString('access_token'), isNull);
    expect(prefs.getString('user_id'), isNull);
  });

  test('init keeps stored auth when refresh fails temporarily', () async {
    service.refreshStatus = TokenRefreshStatus.temporaryFailure;

    await service.init();

    final prefs = await SharedPreferences.getInstance();
    expect(service.isLoggedIn, isTrue);
    expect(service.token, 'stored_access');
    expect(prefs.getString('access_token'), 'stored_access');
    expect(prefs.getString('user_id'), '1001');
  });

  group('device identity stored with the session', () {
    late _MemoryBackend legacy;
    late _MemoryBackend secure;

    setUp(() {
      legacy = _MemoryBackend();
      secure = _MemoryBackend();
      DeviceIdentityStore.debugOverride = DeviceIdentityStore(
        legacy: legacy,
        secure: secure,
      );
      DeviceIdentity.debugResetRegeneratedFlag();
    });

    tearDown(() {
      DeviceIdentityStore.debugOverride = null;
      DeviceIdentity.debugResetRegeneratedFlag();
    });

    test(
      'init clears stored auth when the device id had to be regenerated',
      () async {
        // 重装后 SharedPreferences 和安全存储里都没有 device_id，但 token 还在：
        // 这枚 token 绑定的是旧设备，带着它去连只会被服务端按设备会话拒绝。
        service.refreshStatus = TokenRefreshStatus.ready;

        await service.init();

        final prefs = await SharedPreferences.getInstance();
        expect(service.isLoggedIn, isFalse);
        expect(service.token, isNull);
        expect(prefs.getString('access_token'), isNull);
        expect(secure.value, isNotNull, reason: '新 device_id 已落进安全存储');
      },
    );

    test(
      'init keeps stored auth when the device id survives in secure storage',
      () async {
        secure.value = 'ios_kept-device';
        service.refreshStatus = TokenRefreshStatus.ready;

        await service.init();

        expect(service.isLoggedIn, isTrue);
        expect(service.token, 'stored_access');
        expect(legacy.value, 'ios_kept-device');
      },
    );

    test('init migrates a legacy device id and keeps stored auth', () async {
      legacy.value = 'ios_legacy-device';
      service.refreshStatus = TokenRefreshStatus.ready;

      await service.init();

      expect(service.isLoggedIn, isTrue);
      expect(secure.value, 'ios_legacy-device');
    });
  });

  test('scheduled refresh only clears auth for invalid session', () async {
    service.refreshStatus = TokenRefreshStatus.temporaryFailure;
    await service.init();

    await service.runScheduledRefreshAttemptForTest();
    await Future<void>.delayed(Duration.zero);
    expect(service.unauthorizedCalls, 0);
    expect(service.isLoggedIn, isTrue);

    service.refreshStatus = TokenRefreshStatus.invalidSession;
    await service.runScheduledRefreshAttemptForTest();
    await Future<void>.delayed(Duration.zero);
    expect(service.unauthorizedCalls, 1);
  });
}
