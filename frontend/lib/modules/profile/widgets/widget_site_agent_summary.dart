import 'package:flutter/material.dart';
import 'package:get/get.dart';

import '../../../data/providers/agent_service.dart';
import '../../../data/providers/session_service.dart';
import '../../../data/providers/user_settings_service.dart';

/// 站点当前的文字 / 语音接待 agent，供站点列表与详情弹窗展示。
class WidgetSiteAgentSummary extends StatelessWidget {
  const WidgetSiteAgentSummary({super.key, required this.site});

  final WidgetSiteModel site;

  @override
  Widget build(BuildContext context) {
    final agentService = Get.isRegistered<AgentService>()
        ? Get.find<AgentService>()
        : null;
    final settings = Get.isRegistered<UserSettingsService>()
        ? Get.find<UserSettingsService>()
        : null;

    Widget content() => Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        _line(
          context,
          icon: Icons.chat_bubble_outline_rounded,
          label: 'settings_widget_sites_text_agent'.tr,
          value: _describe(
            agentService,
            agentId: site.textAgentId,
            accountDefaultId: settings?.autoDelegateAgentId.value ?? '',
            offLabel: 'settings_widget_sites_text_off'.tr,
          ),
          unavailable: site.textAgentUnavailable,
        ),
        const SizedBox(height: 2),
        _line(
          context,
          icon: Icons.mic_none_rounded,
          label: 'settings_widget_sites_voice_agent'.tr,
          value: _describe(
            agentService,
            agentId: site.voiceAgentId,
            accountDefaultId: settings?.voiceAutoDelegateAgentId.value ?? '',
            offLabel: 'settings_widget_sites_voice_off'.tr,
          ),
          unavailable: site.voiceAgentUnavailable,
        ),
      ],
    );

    // agent 名称和账号默认是异步加载的，加载完成后自动刷新。
    if (agentService == null && settings == null) return content();
    return Obx(content);
  }

  static String _describe(
    AgentService? agentService, {
    required String agentId,
    required String accountDefaultId,
    required String offLabel,
  }) {
    if (agentId == WidgetSiteModel.agentOff) return offLabel;
    final agents = agentService?.allAccessibleAgents ?? const <AgentModel>[];
    String? nameOf(String id) =>
        agents.firstWhereOrNull((a) => a.id == id)?.agentName;
    if (agentId.isNotEmpty) return nameOf(agentId) ?? 'Agent $agentId';
    final follow = 'settings_widget_sites_agent_follow_default'.tr;
    final defaultName = nameOf(accountDefaultId.trim());
    return defaultName == null ? follow : '$follow · $defaultName';
  }

  Widget _line(
    BuildContext context, {
    required IconData icon,
    required String label,
    required String value,
    required bool unavailable,
  }) {
    final scheme = Theme.of(context).colorScheme;
    final color = unavailable ? scheme.error : scheme.onSurfaceVariant;
    return Row(
      children: [
        Icon(icon, size: 14, color: color),
        const SizedBox(width: 6),
        Expanded(
          child: Text(
            unavailable
                ? '$label: $value · ${'settings_widget_sites_agent_unavailable'.tr}'
                : '$label: $value',
            maxLines: unavailable ? 2 : 1,
            overflow: TextOverflow.ellipsis,
            style: Theme.of(
              context,
            ).textTheme.bodyMedium?.copyWith(color: color),
          ),
        ),
      ],
    );
  }
}
