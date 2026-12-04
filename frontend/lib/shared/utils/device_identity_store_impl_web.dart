import 'package:web/web.dart' as web;

import 'device_identity_backend.dart';

// Keep the same key shape as SharedPreferences on web so existing installs
// keep a stable device identity after we bypass the plugin for auth-critical
// reads.
const String _deviceIdKey = 'flutter.device_identity_id';

Future<DeviceIdentityBackend> createLegacyDeviceIdentityBackend() async {
  return _LocalStorageDeviceIdentityBackend(web.window.localStorage);
}

/// Web has no secure storage; keep the localStorage-only behavior.
DeviceIdentityBackend? createSecureDeviceIdentityBackend() => null;

class _LocalStorageDeviceIdentityBackend implements DeviceIdentityBackend {
  _LocalStorageDeviceIdentityBackend(this._storage);

  final web.Storage _storage;

  @override
  Future<String?> read() async => _storage.getItem(_deviceIdKey);

  @override
  Future<void> write(String value) async {
    _storage.setItem(_deviceIdKey, value);
  }
}
