import 'package:flutter/foundation.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:grix/shared/utils/device_identity.dart';
import 'package:grix/shared/utils/device_identity_store.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../../data/providers/support/auth_session_browser_storage.dart';

class _MemoryBackend implements DeviceIdentityBackend {
  String? value;

  @override
  Future<String?> read() async => value;

  @override
  Future<void> write(String next) async {
    value = next;
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    SharedPreferences.setMockInitialValues({});
  });

  test('platformLabel maps target platforms deterministically', () {
    expect(
      DeviceIdentity.platformLabel(targetPlatform: TargetPlatform.android),
      'android',
    );
    expect(
      DeviceIdentity.platformLabel(targetPlatform: TargetPlatform.iOS),
      'ios',
    );
    expect(
      DeviceIdentity.platformLabel(targetPlatform: TargetPlatform.macOS),
      'macOS',
    );
    expect(
      DeviceIdentity.platformLabel(targetPlatform: TargetPlatform.windows),
      'windows',
    );
    expect(
      DeviceIdentity.platformLabel(targetPlatform: TargetPlatform.linux),
      'linux',
    );
    expect(
      DeviceIdentity.platformLabel(targetPlatform: TargetPlatform.fuchsia),
      'fuchsia',
    );
  });

  test('resolveDeviceId persists a stable per-install identity', () async {
    final first = await DeviceIdentity.resolveDeviceId();
    final second = await DeviceIdentity.resolveDeviceId();

    expect(first, isNotEmpty);
    expect(second, first);
  });

  group('secure storage migration', () {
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

    test('prefers the secure storage value', () async {
      secure.value = 'ios_secure-id';
      legacy.value = 'ios_stale-prefs-id';

      expect(await DeviceIdentity.resolveDeviceId(), 'ios_secure-id');
      // SharedPreferences 镜像跟上安全存储，降级或安全存储读失败时仍一致。
      expect(legacy.value, 'ios_secure-id');
      expect(DeviceIdentity.regeneratedSecureIdentityThisProcess, isFalse);
    });

    test('migrates the legacy SharedPreferences value', () async {
      legacy.value = 'ios_legacy-id';

      expect(await DeviceIdentity.resolveDeviceId(), 'ios_legacy-id');
      expect(secure.value, 'ios_legacy-id');
      expect(DeviceIdentity.regeneratedSecureIdentityThisProcess, isFalse);
    });

    test(
      'generates a new id and flags it when both stores are empty',
      () async {
        final generated = await DeviceIdentity.resolveDeviceId();

        expect(generated, isNotEmpty);
        expect(secure.value, generated);
        expect(legacy.value, generated);
        expect(DeviceIdentity.regeneratedSecureIdentityThisProcess, isTrue);
        expect(await DeviceIdentity.resolveDeviceId(), generated);
      },
    );

    test('platforms without secure storage keep the old behavior', () async {
      DeviceIdentityStore.debugOverride = DeviceIdentityStore(legacy: legacy);

      final generated = await DeviceIdentity.resolveDeviceId();

      expect(legacy.value, generated);
      expect(secure.value, isNull);
      expect(DeviceIdentity.regeneratedSecureIdentityThisProcess, isFalse);
    });
  });

  test(
    'web resolveDeviceId persists to localStorage with stable key',
    () async {
      if (!kIsWeb) {
        return;
      }

      await clearBrowserLocalStorage(const ['flutter.device_identity_id']);

      final first = await DeviceIdentity.resolveDeviceId();
      final second = await DeviceIdentity.resolveDeviceId();

      expect(first, isNotEmpty);
      expect(second, first);
      expect(
        await readBrowserLocalStorage('flutter.device_identity_id'),
        first,
      );
      expect(
        await readBrowserSessionStorage('flutter.device_identity_id'),
        isNull,
      );
    },
  );
}
