import 'package:get/get.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:uuid/uuid.dart';

import '../../data/models/connector_admin_model.dart';
import '../../data/providers/agent_service.dart';
import '../../data/providers/im_service.dart';
import 'agent_client_type_meta.dart';

/// 手机端的「连接器管理」客户端。
///
/// 桌面端直接打本机 connector 的 127.0.0.1 admin API；手机端打不到，于是借一台
/// 该主机上在线的、属于自己的 agent 当通道：客户端 → 后端 → connector
/// （connector_admin local_action）。这里只做协议编解码，权限与路由都在后端。
class ConnectorAdminClient {
  ConnectorAdminClient(this.channelAgentId, {this.ownerId = ''});

  final String ownerId;
  String get _pendingPrefix => 'connector.binding.$ownerId.$channelAgentId.';

  // Persist only correlation IDs and expiry, never names, endpoints or keys.
  Future<void> _track(String requestId, bool pending) async {
    if (ownerId.isEmpty) return;
    try {
      final prefs = await SharedPreferences.getInstance();
      final key = '$_pendingPrefix$requestId';
      if (pending) {
        await prefs.setInt(
          key,
          DateTime.now().add(const Duration(hours: 24)).millisecondsSinceEpoch,
        );
      } else {
        await prefs.remove(key);
      }
    } catch (_) {
      // A local storage failure must not change the outcome of a remote write.
    }
  }

  /// Read-only recovery when reopening a host. No automatic navigation or replay.
  Future<List<ConnectorCreatedAgent>> previousBindings(
    bool Function() current, {
    void Function(String code)? onIssue,
  }) async {
    if (ownerId.isEmpty) return const [];
    final results = <ConnectorCreatedAgent>[];
    try {
      final prefs = await SharedPreferences.getInstance();
      final keys = prefs
          .getKeys()
          .where((k) => k.startsWith(_pendingPrefix))
          .toList();
      keys.sort(
        (a, b) => (prefs.getInt(b) ?? 0).compareTo(prefs.getInt(a) ?? 0),
      );
      // Rotate pages across checks. In-flight and old-server unknown IDs
      // must not permanently hide older bindings. Keep only a request ID.
      final cursorKey = 'connector.bindingCursor.$ownerId.$channelAgentId';
      final cursor = prefs.getString(cursorKey);
      final offset = cursor == null
          ? -1
          : keys.indexOf('$_pendingPrefix$cursor');
      if (offset >= 0) {
        final first = keys.sublist(0, offset);
        keys.removeRange(0, offset);
        keys.addAll(first);
      }
      var attempts = 0;
      String? next;
      for (final key in keys) {
        if ((prefs.getInt(key) ?? 0) <= DateTime.now().millisecondsSinceEpoch) {
          await prefs.remove(key);
          onIssue?.call(ConnectorAdminErrorCode.bindingUnknown);
          continue;
        }
        if (!current()) break;
        final requestId = key.substring(_pendingPrefix.length);
        if (attempts >= 5) {
          next ??= requestId;
          continue;
        }
        attempts++;
        try {
          final data = await _im.requestConnectorAdmin(
            agentId: channelAgentId,
            op: 'binding_status',
            args: {'request_id': requestId},
          );
          if (!current()) break;
          if (data is! Map || data['binding_pending'] is! bool) {
            onIssue?.call(ConnectorAdminErrorCode.bindingUnknown);
            continue;
          }
          final agent = ConnectorCreatedAgent.fromJson(
            Map<String, dynamic>.from(data),
          );
          if (agent.agentId.isEmpty || agent.agentName.isEmpty) {
            onIssue?.call(ConnectorAdminErrorCode.bindingUnknown);
            continue;
          }
          if (!agent.bindingPending) await prefs.remove(key);
          results.add(agent);
        } on ConnectorAdminException catch (e) {
          if (!current()) break;
          if (e.code == ConnectorAdminErrorCode.bindingFailed ||
              e.code == ConnectorAdminErrorCode.rollbackFailed) {
            await prefs.remove(key);
            onIssue?.call(e.code);
            continue;
          }
          onIssue?.call(ConnectorAdminErrorCode.bindingUnknown);
          if (e.code != ConnectorAdminErrorCode.bindingUnknown) break;
        }
      }
      if (current()) {
        if (next != null) {
          await prefs.setString(cursorKey, next);
        } else if (cursor != null) {
          await prefs.remove(cursorKey);
        }
      }
    } catch (_) {
      // Best effort. The normal agent list remains authoritative.
    }
    return results;
  }

  /// 当通道用的在线 agent；它决定指令落到哪台机器上。
  final String channelAgentId;

  ImService get _im => Get.find<ImService>();

  Future<ConnectorInstallableList> listInstallable() async {
    final result = await _im.requestConnectorAdmin(
      agentId: channelAgentId,
      op: 'list_installable',
      args: {'verify_profiles': true},
    );
    return ConnectorInstallableList.fromResponse(result);
  }

  /// 触发安装。连接器是异步受理：立即回 {agentType, status:"started"}，
  /// 已经在装则回 in_progress；两种都表示"已受理"，进度用 [installProgress] 轮询。
  Future<void> install(String agentType, {bool upgrade = false}) async {
    final result = await _im.requestConnectorAdmin(
      agentId: channelAgentId,
      op: 'install',
      args: {'agent_type': agentType, if (upgrade) 'upgrade': true},
    );
    if (systemAgentClientTypeMeta(agentType)?.requiresOptIn == true &&
        (result is! Map ||
            result['agentType'] != agentType ||
            !const {'started', 'in_progress'}.contains(result['status']))) {
      throw ConnectorAdminException('agent_installer_request_failed'.tr);
    }
  }

  Future<ConnectorInstallProgress> installProgress(String agentType) async {
    final result = await _im.requestConnectorAdmin(
      agentId: channelAgentId,
      op: 'install_progress',
      args: {'agent_type': agentType},
    );
    if (systemAgentClientTypeMeta(agentType)?.requiresOptIn == true &&
        (result is! Map ||
            result['agentType'] != agentType ||
            result['status'] is! String)) {
      throw ConnectorAdminException('agent_installer_request_failed'.tr);
    }
    if (result is! Map) {
      return const ConnectorInstallProgress(status: 'unknown');
    }
    return ConnectorInstallProgress.fromJson(Map<String, dynamic>.from(result));
  }

  /// 建 agent：后端一次性完成「建 Agent 行 → 下发 add_agent 给该主机的连接器」，
  /// 明确拒绝时回滚，未确认时返回 bindingPending，避免重复创建。
  Future<ConnectorCreatedAgent> createAgent({
    required String agentName,
    String? agentAlias,
    required String clientType,
    Future<AgentModel?> Function(String id)? lookup,
    Future<bool> Function(String id)? offerRetry,
    bool Function()? isCurrent,
    Duration pollDelay = const Duration(seconds: 1),
  }) async {
    final requestId = const Uuid().v4();
    await _track(requestId, true);
    try {
      final created = await _create(
        requestId,
        agentName,
        agentAlias,
        clientType,
        lookup,
        offerRetry,
        isCurrent,
        pollDelay,
      );
      if (!created.bindingPending) await _track(requestId, false);
      return created;
    } on ConnectorAdminException catch (e) {
      if (e.code != ConnectorAdminErrorCode.bindingUnknown) {
        await _track(requestId, false);
      }
      rethrow;
    }
  }

  Future<ConnectorCreatedAgent> _create(
    String requestId,
    String agentName,
    String? agentAlias,
    String clientType,
    Future<AgentModel?> Function(String id)? lookup,
    Future<bool> Function(String id)? offerRetry,
    bool Function()? isCurrent,
    Duration pollDelay,
  ) async {
    bool current() => isCurrent?.call() ?? true;
    const unknown = ConnectorAdminException(
      'Binding not confirmed',
      code: ConnectorAdminErrorCode.bindingUnknown,
    );
    bool matches(dynamic data) =>
        data is Map &&
        (data['agent_id']?.toString().trim() ?? '').isNotEmpty &&
        (data['agent_name'] == null || data['agent_name'] == agentName) &&
        (data['client_type'] == null || data['client_type'] == clientType);

    if (!current()) {
      throw const ConnectorAdminException('Cancelled', code: 'cancelled');
    }
    dynamic response;
    try {
      response = await _im.requestConnectorAdmin(
        agentId: channelAgentId,
        op: 'create_agent',
        args: {
          'agent_name': agentName,
          if (clientType == 'zeroclaw') 'agent_alias': agentAlias,
          'client_type': clientType,
          'request_id': requestId,
        },
      );
    } on ConnectorAdminException catch (e) {
      if (!const {
        ConnectorAdminErrorCode.timeout,
        ConnectorAdminErrorCode.disconnected,
        ConnectorAdminErrorCode.bindingUnknown,
      }.contains(e.code)) {
        rethrow;
      }
      // A lost create response is not permission to issue another create.
      for (var i = 0; i < 3 && current(); i++) {
        await Future<void>.delayed(pollDelay);
        if (!current()) throw unknown;
        try {
          response = await _im.requestConnectorAdmin(
            agentId: channelAgentId,
            op: 'binding_status',
            args: {'request_id': requestId},
          );
          if (matches(response) && response['binding_pending'] is bool) break;
          response = null;
        } on ConnectorAdminException catch (statusError) {
          if (statusError.code == ConnectorAdminErrorCode.bindingFailed ||
              statusError.code == ConnectorAdminErrorCode.rollbackFailed) {
            rethrow;
          }
          if (statusError.isUnsupported ||
              statusError.code == 'invalid_payload') {
            break;
          }
        }
      }
    }
    if (!matches(response) ||
        (response['binding_pending'] != true &&
            (response['agent_name'] != agentName ||
                response['client_type'] != clientType)) ||
        (response.containsKey('binding_pending') &&
            response['binding_pending'] is! bool)) {
      throw unknown;
    }
    final data = Map<String, dynamic>.from(response as Map);
    final created = ConnectorCreatedAgent.fromJson(data);
    if (!created.bindingPending || lookup == null) return created;
    final id = created.agentId;
    final key = data['api_key'];
    final url = data['api_endpoint'];
    final hint = data['api_key_hint'];
    Future<AgentModel?> check() async {
      if (!current()) return null;
      final agent = await lookup(id);
      if (agent == null ||
          agent.id != id ||
          agent.agentName != agentName ||
          agent.agentClientType != clientType ||
          agent.status != 1 ||
          (hint is String && hint.isNotEmpty && agent.apiKeyHint != hint) ||
          !current()) {
        return null;
      }
      return agent;
    }

    ConnectorCreatedAgent confirmed() => ConnectorCreatedAgent(
      agentId: id,
      agentName: agentName,
      clientType: clientType,
      sessionId: created.sessionId,
    );
    for (var round = 0; round < 2 && current(); round++) {
      for (var i = 0; i < 3 && current(); i++) {
        if (i > 0) await Future<void>.delayed(pollDelay);
        if ((await check())?.online == true) return confirmed();
      }
      if (round != 0 ||
          !current() ||
          offerRetry == null ||
          !await offerRetry(id)) {
        break;
      }
      // Revalidate after the dialog. Only the original response has credentials.
      final latest = await check();
      if (latest?.online == true) return confirmed();
      if (latest == null ||
          key is! String ||
          key.isEmpty ||
          url is! String ||
          url.isEmpty ||
          latest.apiEndpoint != url) {
        continue;
      }
      try {
        final ack = await _im.requestConnectorAdmin(
          agentId: channelAgentId,
          op: 'add_agent',
          args: {
            'agent_id': id,
            'request_id': requestId,
            'name': agentName,
            'client_type': clientType,
            if (clientType == 'zeroclaw') 'agent_alias': agentAlias,
            'api_key': key,
            'ws_url': url,
          },
        );
        if (ack is Map &&
            ack['started'] == true &&
            ack['name'] == agentName &&
            (!ack.containsKey('agent_id') ||
                ack['agent_id']?.toString() == id)) {
          return confirmed();
        }
      } on ConnectorAdminException {
        // A duplicate on older connectors may mean the first add succeeded.
      }
    }
    return created;
  }
}
