import 'dart:io' show Platform;

import 'package:flutter/foundation.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../../app/profile/desktop_runtime.dart';
import 'device_identity_backend.dart';

const String _deviceIdKey = 'device_identity_id';

Future<DeviceIdentityBackend> createLegacyDeviceIdentityBackend() async {
  final prefs = await SharedPreferences.getInstance();
  return _PrefsDeviceIdentityBackend(prefs);
}

/// 与登录 token 用同一套系统安全存储（见 `AuthSessionStoreImpl`）：
/// 只有移动端（iOS Keychain / Android Keystore）有；桌面端和测试环境
/// 保持原来的 SharedPreferences 行为，返回 null。
DeviceIdentityBackend? createSecureDeviceIdentityBackend() {
  if (isDesktopRuntime) return null;
  if (Platform.environment.containsKey('FLUTTER_TEST')) return null;
  return _SecureDeviceIdentityBackend(const FlutterSecureStorage());
}

class _PrefsDeviceIdentityBackend implements DeviceIdentityBackend {
  _PrefsDeviceIdentityBackend(this._prefs);

  final SharedPreferences _prefs;

  @override
  Future<String?> read() async => _prefs.getString(_deviceIdKey);

  @override
  Future<void> write(String value) async {
    await _prefs.setString(_deviceIdKey, value);
  }
}

class _SecureDeviceIdentityBackend implements DeviceIdentityBackend {
  _SecureDeviceIdentityBackend(this._secure);

  final FlutterSecureStorage _secure;

  // 与 AuthSessionStoreImpl 一致：安全存储读写失败只降级，不抛给调用方。
  @override
  Future<String?> read() async {
    try {
      return await _secure.read(key: _deviceIdKey);
    } catch (e) {
      debugPrint('⚠️ Secure device identity read failed: $e');
      return null;
    }
  }

  @override
  Future<void> write(String value) async {
    try {
      await _secure.write(key: _deviceIdKey, value: value);
    } catch (e) {
      debugPrint('⚠️ Secure device identity write failed: $e');
    }
  }
}
