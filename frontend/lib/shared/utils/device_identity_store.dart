import 'package:flutter/foundation.dart';

import 'device_identity_backend.dart';
import 'device_identity_store_impl_stub.dart'
    if (dart.library.js_interop) 'device_identity_store_impl_web.dart'
    as impl;

export 'device_identity_backend.dart';

/// device_id 的持久化。
///
/// 移动端 device_id 和登录 token 放同一套系统安全存储：两者生命周期一致，
/// 不会出现「重装后 SharedPreferences 里的 device_id 没了、Keychain 里的
/// token 还在」这种不一致（服务端会按设备会话拒绝那枚 token）。
/// SharedPreferences 里的老值作为迁移来源，并继续镜像写入，便于降级和兜底。
/// Web / 桌面端没有 [secure]，行为与之前一致。
class DeviceIdentityStore {
  DeviceIdentityStore({
    required DeviceIdentityBackend legacy,
    DeviceIdentityBackend? secure,
  }) : _legacy = legacy,
       _secure = secure;

  final DeviceIdentityBackend _legacy;
  final DeviceIdentityBackend? _secure;

  @visibleForTesting
  static DeviceIdentityStore? debugOverride;

  static Future<DeviceIdentityStore> create() async {
    final override = debugOverride;
    if (override != null) return override;
    return DeviceIdentityStore(
      legacy: await impl.createLegacyDeviceIdentityBackend(),
      secure: impl.createSecureDeviceIdentityBackend(),
    );
  }

  /// device_id 是否与登录 token 存在同一套安全存储里。
  bool get isSecure => _secure != null;

  /// 读取顺序：安全存储 → SharedPreferences 老值（顺手迁进安全存储）。
  Future<String?> getDeviceId() async {
    final secure = _secure;
    final legacyValue = _normalize(await _legacy.read());
    if (secure == null) return legacyValue;

    final secureValue = _normalize(await secure.read());
    if (secureValue != null) {
      if (legacyValue != secureValue) {
        await _legacy.write(secureValue);
      }
      return secureValue;
    }
    if (legacyValue != null) {
      await secure.write(legacyValue);
    }
    return legacyValue;
  }

  Future<void> setDeviceId(String value) async {
    await _secure?.write(value);
    await _legacy.write(value);
  }

  static String? _normalize(String? value) {
    final trimmed = value?.trim() ?? '';
    return trimmed.isEmpty ? null : trimmed;
  }
}
