import 'dart:async';

import 'package:flutter/material.dart';
import 'package:get/get.dart';

import '../../../data/providers/agent_service.dart';
import '../../../data/providers/session_service.dart';
import '../../../data/providers/user_settings_service.dart';
import '../../../shared/utils/toast_util.dart';
import '../../../shared/widgets/multi_locale_text_field.dart';

/// Result returned by [WidgetSiteFormDialog] when the user confirms.
class WidgetSiteFormResult {
  const WidgetSiteFormResult({
    required this.siteName,
    required this.allowedOrigins,
    this.allowedApps = const <String>[],
    required this.displayConfig,
    this.textAgentId = '',
    this.voiceAgentId = '',
  });

  final String siteName;
  final List<String> allowedOrigins;
  final List<String> allowedApps;
  final WidgetDisplayConfig displayConfig;

  /// 空串表示跟随账号默认。
  final String textAgentId;

  /// 空串表示跟随账号默认，[WidgetSiteModel.voiceOff] 表示不设置语音。
  final String voiceAgentId;
}

/// Shared create/edit form for a widget site, including display config.
///
/// Returns a [WidgetSiteFormResult] on confirm, or null on cancel.
class WidgetSiteFormDialog extends StatefulWidget {
  const WidgetSiteFormDialog({
    super.key,
    this.initial,
    required this.confirmLabel,
  });

  /// When non-null, the dialog is in edit mode and fields are pre-filled.
  final WidgetSiteModel? initial;
  final String confirmLabel;

  @override
  State<WidgetSiteFormDialog> createState() => _WidgetSiteFormDialogState();
}

class _WidgetSiteFormDialogState extends State<WidgetSiteFormDialog> {
  /// 预设主题色板，首个为 Widget 默认主题色。
  static const List<String> _presetThemeColors = [
    '#0f766e',
    '#2563eb',
    '#4f46e5',
    '#7c3aed',
    '#e11d48',
    '#ea580c',
    '#16a34a',
    '#475569',
  ];

  late final TextEditingController _nameCtrl;
  late final TextEditingController _originsCtrl;
  late final TextEditingController _appsCtrl;
  late final TextEditingController _titleCtrl;
  late final TextEditingController _buttonLabelCtrl;
  late String _themeColor;
  late String _position;
  late bool _autoExpand;
  late Map<String, String> _welcome;
  late String _textAgentId;
  late String _voiceAgentId;
  final AgentService? _agentService = Get.isRegistered<AgentService>()
      ? Get.find<AgentService>()
      : null;

  @override
  void initState() {
    super.initState();
    final site = widget.initial;
    final cfg = site?.displayConfig ?? const WidgetDisplayConfig();
    _nameCtrl = TextEditingController(text: site?.siteName ?? '');
    _originsCtrl = TextEditingController(
      text: site?.allowedOrigins.join('\n') ?? '',
    );
    _appsCtrl = TextEditingController(
      text: site?.allowedApps.join('\n') ?? '',
    );
    _themeColor =
        _normalizeHexColor(cfg.themeColor) ?? _presetThemeColors.first;
    _titleCtrl = TextEditingController(text: cfg.title);
    _buttonLabelCtrl = TextEditingController(text: cfg.buttonLabel);
    _welcome = Map.of(cfg.welcome);
    _position = cfg.position.isNotEmpty ? cfg.position : 'right';
    _autoExpand = cfg.autoExpand;
    _textAgentId = site?.textAgentId ?? '';
    _voiceAgentId = site?.voiceAgentId ?? '';
    _refreshAgents();
  }

  Future<void> _refreshAgents() async {
    if (Get.isRegistered<UserSettingsService>()) {
      unawaited(Get.find<UserSettingsService>().ensureSyncedWithCurrentUser());
    }
    await _agentService?.loadAgents();
    if (mounted) setState(() {});
  }

  /// 仅在设置已加载完成时判定缺失；加载中交由后端校验。
  bool get _accountTextAgentMissing {
    if (!Get.isRegistered<UserSettingsService>()) return false;
    final settings = Get.find<UserSettingsService>();
    return !settings.isLoading.value &&
        settings.autoDelegateAgentId.value.trim().isEmpty;
  }

  Widget _buildAgentField({
    required String fieldKey,
    required String label,
    String? helper,
    required bool voice,
    required String value,
    required bool initialUnavailable,
    required String initialValue,
    required ValueChanged<String> onChanged,
  }) {
    final agents = (_agentService?.allAccessibleAgents ?? const <AgentModel>[])
        .where((a) => a.status == 1 && (a.providerType == 4) == voice)
        .toList(growable: false);
    final unavailable =
        value.isNotEmpty && value == initialValue && initialUnavailable;
    final known = agents.any((a) => a.id == value);
    return DropdownButtonFormField<String>(
      // 选项异步加载后重建，保证当前值始终在选项里。
      key: ValueKey(fieldKey),
      initialValue: value,
      isExpanded: true,
      decoration: InputDecoration(
        labelText: label,
        helperText: helper,
        helperMaxLines: 3,
        errorText: unavailable
            ? 'settings_widget_sites_agent_unavailable'.tr
            : null,
        errorMaxLines: 3,
      ),
      items: [
        DropdownMenuItem(
          value: '',
          child: Text(
            'settings_widget_sites_agent_follow_default'.tr,
            overflow: TextOverflow.ellipsis,
          ),
        ),
        if (voice)
          DropdownMenuItem(
            value: WidgetSiteModel.voiceOff,
            child: Text(
              'settings_widget_sites_voice_off'.tr,
              overflow: TextOverflow.ellipsis,
            ),
          ),
        // 已失效或列表未加载到的已选 agent 仍保留为选项，避免编辑时丢失配置。
        if (value.isNotEmpty &&
            !known &&
            !(voice && value == WidgetSiteModel.voiceOff))
          DropdownMenuItem(
            value: value,
            child: Text('Agent $value', overflow: TextOverflow.ellipsis),
          ),
        for (final agent in agents)
          DropdownMenuItem(
            value: agent.id,
            child: Text(agent.agentName, overflow: TextOverflow.ellipsis),
          ),
      ],
      onChanged: (v) => setState(() => onChanged(v ?? '')),
    );
  }

  @override
  void dispose() {
    _nameCtrl.dispose();
    _originsCtrl.dispose();
    _appsCtrl.dispose();
    _titleCtrl.dispose();
    _buttonLabelCtrl.dispose();
    super.dispose();
  }

  /// 归一化为 6 位小写 hex（含 #）；非法或空值返回 null。
  static String? _normalizeHexColor(String value) {
    final m = RegExp(
      r'^#?([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$',
    ).firstMatch(value.trim());
    if (m == null) return null;
    var h = m.group(1)!.toLowerCase();
    if (h.length == 3) {
      h = h.split('').map((c) => '$c$c').join();
    }
    return '#$h';
  }

  static Color _hexToColor(String hex) =>
      Color(0xFF000000 | int.parse(hex.substring(1), radix: 16));

  /// 可选色板：历史数据里的自定义色不在预设中时，追加为首个可选项，避免编辑丢色。
  List<String> get _themeColorOptions {
    if (_presetThemeColors.contains(_themeColor)) return _presetThemeColors;
    return [_themeColor, ..._presetThemeColors];
  }

  void _onConfirm() {
    final name = _nameCtrl.text.trim();
    final origins = _originsCtrl.text
        .split('\n')
        .map((e) => e.trim())
        .where((e) => e.isNotEmpty)
        .toList(growable: false);
    final apps = _appsCtrl.text
        .split('\n')
        .map((e) => e.trim())
        .where((e) => e.isNotEmpty)
        .toList(growable: false);
    if (name.isEmpty || (origins.isEmpty && apps.isEmpty)) {
      CustomToast.show('settings_widget_sites_validate'.tr);
      return;
    }
    // 文字接待不允许落空：跟随默认时账号必须已设置默认文字 agent。
    if (_textAgentId.isEmpty && _accountTextAgentMissing) {
      CustomToast.show('settings_widget_sites_text_agent_required'.tr);
      return;
    }
    final cfg = WidgetDisplayConfig(
      themeColor: _themeColor,
      buttonLabel: _buttonLabelCtrl.text.trim(),
      welcome: _welcome,
      position: _position,
      autoExpand: _autoExpand,
      title: _titleCtrl.text.trim(),
    );
    Navigator.of(context).pop(
      WidgetSiteFormResult(
        siteName: name,
        allowedOrigins: origins,
        allowedApps: apps,
        displayConfig: cfg,
        textAgentId: _textAgentId,
        voiceAgentId: _voiceAgentId,
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final isEdit = widget.initial != null;
    final screen = MediaQuery.of(context).size;
    return AlertDialog(
      insetPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 24),
      title: Text(
        isEdit
            ? 'settings_widget_sites_edit_title'.tr
            : 'settings_widget_sites_create_title'.tr,
      ),
      content: SizedBox(
        width: screen.width,
        height: screen.height * 0.75,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              TextField(
                controller: _nameCtrl,
                decoration: InputDecoration(
                  labelText: 'settings_widget_sites_name_label'.tr,
                ),
              ),
              const SizedBox(height: 10),
              TextField(
                controller: _originsCtrl,
                decoration: InputDecoration(
                  labelText: 'settings_widget_sites_origins_label'.tr,
                  hintText: 'https://example.com',
                ),
                minLines: 2,
                maxLines: 4,
              ),
              const SizedBox(height: 10),
              TextField(
                controller: _appsCtrl,
                decoration: InputDecoration(
                  labelText: 'settings_widget_sites_apps_label'.tr,
                  hintText: 'com.example.app',
                ),
                minLines: 2,
                maxLines: 4,
              ),
              const SizedBox(height: 16),
              Text(
                'settings_widget_sites_agents'.tr,
                style: Theme.of(context).textTheme.titleSmall,
              ),
              const SizedBox(height: 8),
              _buildAgentField(
                fieldKey: 'widget_site_text_agent',
                label: 'settings_widget_sites_text_agent'.tr,
                helper: 'settings_widget_sites_text_agent_hint'.tr,
                voice: false,
                value: _textAgentId,
                initialValue: widget.initial?.textAgentId ?? '',
                initialUnavailable:
                    widget.initial?.textAgentUnavailable ?? false,
                onChanged: (v) => _textAgentId = v,
              ),
              const SizedBox(height: 10),
              _buildAgentField(
                fieldKey: 'widget_site_voice_agent',
                label: 'settings_widget_sites_voice_agent'.tr,
                helper: 'settings_widget_sites_voice_agent_hint'.tr,
                voice: true,
                value: _voiceAgentId,
                initialValue: widget.initial?.voiceAgentId ?? '',
                initialUnavailable:
                    widget.initial?.voiceAgentUnavailable ?? false,
                onChanged: (v) => _voiceAgentId = v,
              ),
              const SizedBox(height: 16),
              Text(
                'settings_widget_sites_appearance'.tr,
                style: Theme.of(context).textTheme.titleSmall,
              ),
              const SizedBox(height: 8),
              TextField(
                controller: _titleCtrl,
                decoration: InputDecoration(
                  labelText: 'settings_widget_sites_title_label'.tr,
                  hintText: 'settings_widget_sites_title_hint'.tr,
                ),
              ),
              const SizedBox(height: 14),
              Text(
                'settings_widget_sites_theme_color_label'.tr,
                style: Theme.of(context).textTheme.bodyMedium?.copyWith(
                  color: Theme.of(context).colorScheme.onSurfaceVariant,
                ),
              ),
              const SizedBox(height: 8),
              Wrap(
                spacing: 10,
                runSpacing: 10,
                children: [
                  for (final hex in _themeColorOptions)
                    _ThemeColorSwatch(
                      key: ValueKey('theme_color_$hex'),
                      color: _hexToColor(hex),
                      selected: _themeColor == hex,
                      onTap: () => setState(() => _themeColor = hex),
                    ),
                ],
              ),
              const SizedBox(height: 14),
              TextField(
                controller: _buttonLabelCtrl,
                decoration: InputDecoration(
                  labelText: 'settings_widget_sites_button_label'.tr,
                  hintText: 'settings_widget_sites_button_hint'.tr,
                ),
              ),
              const SizedBox(height: 10),
              Text(
                'settings_widget_sites_welcome_label'.tr,
                style: Theme.of(context).textTheme.bodyMedium?.copyWith(
                  color: Theme.of(context).colorScheme.onSurfaceVariant,
                ),
              ),
              const SizedBox(height: 6),
              MultiLocaleTextField(
                initial: _welcome,
                minLines: 1,
                maxLines: 3,
                onChanged: (v) => _welcome = v,
              ),
              const SizedBox(height: 10),
              Row(
                children: [
                  Text('settings_widget_sites_position_label'.tr),
                  const SizedBox(width: 12),
                  DropdownButton<String>(
                    value: _position,
                    items: [
                      DropdownMenuItem(
                        value: 'right',
                        child: Text('settings_widget_sites_position_right'.tr),
                      ),
                      DropdownMenuItem(
                        value: 'left',
                        child: Text('settings_widget_sites_position_left'.tr),
                      ),
                    ],
                    onChanged: (v) => setState(() => _position = v ?? 'right'),
                  ),
                ],
              ),
              Material(type: MaterialType.transparency, child: SwitchListTile(
                contentPadding: EdgeInsets.zero,
                title: Text('settings_widget_sites_auto_expand_label'.tr),
                value: _autoExpand,
                onChanged: (v) => setState(() => _autoExpand = v),
              )),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: Text('settings_widget_sites_cancel'.tr),
        ),
        ElevatedButton(onPressed: _onConfirm, child: Text(widget.confirmLabel)),
      ],
    );
  }
}

/// 单个主题色色块：圆形色板，选中时显示对勾与描边。
class _ThemeColorSwatch extends StatelessWidget {
  const _ThemeColorSwatch({
    super.key,
    required this.color,
    required this.selected,
    required this.onTap,
  });

  final Color color;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onTap: onTap,
      behavior: HitTestBehavior.opaque,
      child: Container(
        width: 34,
        height: 34,
        decoration: BoxDecoration(
          color: color,
          shape: BoxShape.circle,
          border: selected
              ? Border.all(
                  color: Theme.of(context).colorScheme.surface,
                  width: 2.5,
                )
              : null,
          boxShadow: selected
              ? [
                  BoxShadow(
                    color: color.withValues(alpha: 0.9),
                    spreadRadius: 2,
                  ),
                ]
              : null,
        ),
        child: selected
            ? const Icon(Icons.check, size: 18, color: Colors.white)
            : null,
      ),
    );
  }
}
