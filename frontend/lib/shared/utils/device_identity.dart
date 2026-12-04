import 'package:flutter/foundation.dart';
import 'package:uuid/uuid.dart';

import 'device_identity_store.dart';

class DeviceIdentity {
  DeviceIdentity._();

  static const Uuid _uuid = Uuid();

  static String platformLabel({TargetPlatform? targetPlatform}) {
    if (kIsWeb) {
      return 'web';
    }

    switch (targetPlatform ?? defaultTargetPlatform) {
      case TargetPlatform.android:
        return 'android';
      case TargetPlatform.iOS:
        return 'ios';
      case TargetPlatform.macOS:
        return 'macOS';
      case TargetPlatform.windows:
        return 'windows';
      case TargetPlatform.linux:
        return 'linux';
      case TargetPlatform.fuchsia:
        return 'fuchsia';
    }
  }

  static bool _regeneratedSecureIdentity = false;

  /// 本进程里是否在安全存储和 SharedPreferences 都为空的情况下新生成了
  /// device_id（仅限 device_id 与 token 同存安全存储的平台）。
  ///
  /// 这时本地如果还留着登录 token，它绑定的是旧 device_id，带去鉴权只会被
  /// 服务端按设备会话拒绝，调用方应作废本地会话、回登录页。
  static bool get regeneratedSecureIdentityThisProcess =>
      _regeneratedSecureIdentity;

  @visibleForTesting
  static void debugResetRegeneratedFlag() {
    _regeneratedSecureIdentity = false;
  }

  static Future<String> resolveDeviceId() async {
    final store = await DeviceIdentityStore.create();
    final existing = (await store.getDeviceId())?.trim() ?? '';
    if (existing.isNotEmpty) {
      return existing;
    }

    final generated = '${platformLabel()}_${_uuid.v4()}';
    await store.setDeviceId(generated);
    if (store.isSecure) {
      _regeneratedSecureIdentity = true;
    }
    return generated;
  }
}
