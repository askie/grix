/// 一处持久化 device_id 的存储位置（SharedPreferences、系统安全存储等）。
abstract class DeviceIdentityBackend {
  Future<String?> read();

  Future<void> write(String value);
}
