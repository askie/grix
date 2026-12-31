import 'package:flutter/material.dart';

@immutable
class AgentClientTypeMeta {
  const AgentClientTypeMeta({
    required this.clientType,
    required this.label,
    required this.logoAsset,
    required this.command,
    required this.sortOrder,
    this.monochrome = false,
    this.selfContained = false,
  }) : requiresOptIn = false;

  const AgentClientTypeMeta.optIn(
    this.clientType,
    this.label,
    this.command,
    this.sortOrder, {
    this.monochrome = true,
    this.selfContained = false,
  }) : logoAsset = 'assets/icons/agent_clients/$clientType.svg',
       requiresOptIn = true;

  bool get startsOnDemand => const {
    'amp',
    'command-code',
    'openclaude',
    'continue',
    'aider',
    'rovodev',
  }.contains(clientType);

  final bool requiresOptIn;
  final String clientType;
  final String label;
  final String logoAsset;
  final String command;
  final int sortOrder;

  /// Whether this logo is a single-color SVG without explicit fills.
  /// When true, a theme-aware color filter is applied for visibility.
  final bool monochrome;

  /// Whether this logo already ships its own filled background plate.
  /// When true, it is rendered edge to edge instead of being inset on the
  /// shared circular plate, which would otherwise show two stacked plates.
  final bool selfContained;
}

const kSystemAgentClientTypes = <AgentClientTypeMeta>[
  AgentClientTypeMeta(
    clientType: 'openclaw',
    label: 'OpenClaw',
    logoAsset: 'assets/icons/agent_clients/openclaw.svg',
    command: 'openclaw',
    sortOrder: 0,
  ),
  AgentClientTypeMeta(
    clientType: 'claude',
    label: 'Claude',
    logoAsset: 'assets/icons/agent_clients/anthropic.svg',
    command: 'claude',
    sortOrder: 1,
    selfContained: true,
  ),
  AgentClientTypeMeta(
    clientType: 'codex',
    label: 'Codex',
    logoAsset: 'assets/icons/agent_clients/openai.svg',
    command: 'codex',
    sortOrder: 2,
    monochrome: true,
  ),
  AgentClientTypeMeta(
    clientType: 'gemini',
    label: 'Gemini',
    logoAsset: 'assets/icons/agent_clients/googlegemini.svg',
    command: 'gemini',
    sortOrder: 3,
    monochrome: true,
  ),
  AgentClientTypeMeta(
    clientType: 'qwen',
    label: 'Qwen',
    logoAsset: 'assets/icons/agent_clients/qwen.svg',
    command: 'qwen',
    sortOrder: 4,
    monochrome: true,
  ),
  AgentClientTypeMeta(
    clientType: 'pi',
    label: 'Pi',
    logoAsset: 'assets/icons/agent_clients/pi.svg',
    command: 'pi',
    sortOrder: 5,
    selfContained: true,
  ),
  AgentClientTypeMeta(
    clientType: 'hermes',
    label: 'Hermes',
    logoAsset: 'assets/icons/agent_clients/hermes.svg',
    command: 'hermes',
    sortOrder: 6,
  ),
  AgentClientTypeMeta(
    clientType: 'reasonix',
    label: 'Reasonix',
    logoAsset: 'assets/icons/agent_clients/reasonix.svg',
    command: 'reasonix',
    sortOrder: 7,
  ),
  AgentClientTypeMeta(
    clientType: 'codewhale',
    label: 'CodeWhale',
    logoAsset: 'assets/icons/agent_clients/codewhale.svg',
    command: 'codewhale',
    sortOrder: 8,
  ),
  AgentClientTypeMeta(
    clientType: 'opencode',
    label: 'OpenCode',
    logoAsset: 'assets/icons/agent_clients/opencode.svg',
    command: 'opencode',
    sortOrder: 9,
  ),
  AgentClientTypeMeta(
    clientType: 'kiro',
    label: 'Kiro',
    logoAsset: 'assets/icons/agent_clients/kiro.svg',
    command: 'kiro-cli',
    sortOrder: 10,
  ),
  AgentClientTypeMeta(
    clientType: 'copilot',
    label: 'GitHub Copilot',
    logoAsset: 'assets/icons/agent_clients/github-copilot.svg',
    command: 'gh',
    sortOrder: 11,
    monochrome: true,
  ),
  AgentClientTypeMeta(
    clientType: 'agy',
    label: 'Antigravity',
    logoAsset: 'assets/icons/agent_clients/agy.svg',
    command: 'agy',
    sortOrder: 12,
    monochrome: true,
  ),
  AgentClientTypeMeta(
    clientType: 'kimi',
    label: 'Kimi',
    logoAsset: 'assets/icons/agent_clients/kimi.svg',
    command: 'kimi',
    sortOrder: 13,
    monochrome: true,
  ),
  AgentClientTypeMeta(
    clientType: 'deepseek',
    label: 'DeepSeek',
    logoAsset: 'assets/icons/agent_clients/deepseek.svg',
    command: 'dsh',
    sortOrder: 14,
  ),
  AgentClientTypeMeta(
    clientType: 'qodercli',
    label: 'Qoder CLI',
    logoAsset: 'assets/icons/agent_clients/qoder.svg',
    command: 'qodercli',
    sortOrder: 15,
    monochrome: true,
  ),
  AgentClientTypeMeta(
    clientType: 'qoderclicn',
    label: 'Qoder CLI CN',
    logoAsset: 'assets/icons/agent_clients/qoder.svg',
    command: 'qoderclicn',
    sortOrder: 16,
    monochrome: true,
  ),
  AgentClientTypeMeta(
    clientType: 'mcode',
    label: 'MiniMax Code',
    logoAsset: 'assets/icons/agent_clients/minimax.svg',
    command: 'mcode',
    sortOrder: 17,
  ),
  AgentClientTypeMeta(
    clientType: 'dim',
    label: 'DimAgent',
    logoAsset: 'assets/icons/agent_clients/dim.svg',
    command: 'dim',
    sortOrder: 18,
    selfContained: true,
  ),
  AgentClientTypeMeta(
    clientType: 'traecli',
    label: 'TraeCLI',
    logoAsset: 'assets/icons/agent_clients/trae.svg',
    command: 'traecli',
    sortOrder: 19,
  ),
  AgentClientTypeMeta(
    clientType: 'omp',
    label: 'Oh-My-Pi',
    logoAsset: 'assets/icons/agent_clients/omp.svg',
    command: 'omp',
    sortOrder: 20,
    selfContained: true,
  ),
  AgentClientTypeMeta(
    clientType: 'codebuddy',
    label: 'CodeBuddy Code',
    logoAsset: 'assets/icons/agent_clients/codebuddy.svg',
    command: 'codebuddy',
    sortOrder: 21,
  ),
  AgentClientTypeMeta(
    clientType: 'grok',
    label: 'Grok',
    logoAsset: 'assets/icons/agent_clients/grok.svg',
    command: 'grok',
    sortOrder: 22,
    // Local fallback mark is a full-bleed rounded-rect plate (own background
    // fill), same as pi/reasonix — rendering it inset on the shared circular
    // plate would show two stacked plates.
    selfContained: true,
  ),
  AgentClientTypeMeta(
    clientType: 'qwenpaw',
    label: 'QwenPaw',
    logoAsset: 'assets/icons/agent_clients/qwenpaw.svg',
    command: 'qwenpaw',
    sortOrder: 23,
    selfContained: true,
  ),
  AgentClientTypeMeta(
    clientType: 'zeroclaw',
    label: 'ZeroClaw',
    logoAsset: 'assets/icons/agent_clients/zeroclaw.svg',
    command: 'zeroclaw',
    sortOrder: 24,
    selfContained: true,
  ),
  AgentClientTypeMeta(
    clientType: 'deveco',
    label: 'DevEco Code',
    logoAsset: 'assets/icons/agent_clients/deveco.svg',
    command: 'deveco',
    sortOrder: 25,
    selfContained: true,
  ),
];

// Opt-in CLIs require an explicit server allowlist, even when offline.
const kOptInAgentClientTypes = <AgentClientTypeMeta>[
  AgentClientTypeMeta.optIn('kilo', 'Kilo Code', 'kilo', 26),
  AgentClientTypeMeta.optIn('mimo', 'Xiaomi MiMo Code', 'mimo', 27),
  AgentClientTypeMeta.optIn('autohand', 'Autohand Code', 'autohand', 28),
  AgentClientTypeMeta.optIn(
    'vibe',
    'Mistral Vibe',
    'vibe-acp',
    29,
    monochrome: false,
  ),
  AgentClientTypeMeta.optIn('goose', 'Goose', 'goose', 30),
  AgentClientTypeMeta.optIn('auggie', 'Augment Auggie', 'auggie', 31),
  AgentClientTypeMeta.optIn('cline', 'Cline CLI', 'cline', 32),
  AgentClientTypeMeta.optIn(
    'devin',
    'Devin CLI',
    'devin',
    33,
    monochrome: false,
  ),
  AgentClientTypeMeta.optIn('droid', 'Factory Droid', 'droid', 34),
  AgentClientTypeMeta.optIn('prime-agent', 'Prime Agent', 'prime-agent', 35),
  AgentClientTypeMeta.optIn('jcode', 'Jcode', 'jcode', 36),
  AgentClientTypeMeta.optIn('ante', 'Ante', 'ante', 37, monochrome: false),
  AgentClientTypeMeta.optIn('muse', 'Meta Muse', 'muse', 38),
  AgentClientTypeMeta.optIn(
    'zcode',
    'Z.ai ZCode',
    'zcode',
    39,
    monochrome: false,
    selfContained: true,
  ),
  AgentClientTypeMeta.optIn('amp', 'Amp', 'amp', 40, monochrome: false),
  AgentClientTypeMeta.optIn('command-code', 'Command Code', 'command-code', 41),
  AgentClientTypeMeta.optIn(
    'openclaude',
    'OpenClaude',
    'openclaude',
    42,
    monochrome: false,
    selfContained: true,
  ),
  AgentClientTypeMeta.optIn(
    'continue',
    'Continue CLI',
    'cn',
    43,
    monochrome: false,
    selfContained: true,
  ),
  AgentClientTypeMeta.optIn('aider', 'Aider', 'aider', 44),
  AgentClientTypeMeta.optIn(
    'rovodev',
    'Atlassian Rovo Dev',
    'acli',
    45,
    monochrome: false,
    selfContained: true,
  ),
];

final Map<String, AgentClientTypeMeta> kSystemAgentClientTypeMetaByType = {
  for (final meta in kSystemAgentClientTypes) meta.clientType: meta,
  for (final meta in kOptInAgentClientTypes) meta.clientType: meta,
};

AgentClientTypeMeta? systemAgentClientTypeMeta(String rawClientType) {
  final normalized = rawClientType.trim().toLowerCase();
  if (normalized.isEmpty) return null;
  return kSystemAgentClientTypeMetaByType[normalized];
}

bool isSupportedSystemAgentClientType(String rawClientType) {
  return systemAgentClientTypeMeta(rawClientType) != null;
}
