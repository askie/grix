import 'dart:convert';

/// Resolves a backend-authored install task template into a copyable task.
///
/// The template carries `{{agent_name}} / {{agent_id}} / {{api_key}} /
/// {{api_endpoint}}` placeholders. Returns an empty string when any referenced
/// placeholder has no value — never a half-filled task that still carries a
/// literal `{{api_key}}`.
String resolveAgentInstallTask({
  required String template,
  required String agentName,
  required String agentId,
  required String apiKey,
  required String apiEndpoint,
}) {
  final resolved = template.trim();
  if (resolved.isEmpty) {
    return '';
  }
  final values = <String, String>{
    'agent_name': agentName.trim(),
    'agent_id': agentId.trim(),
    'api_key': apiKey.trim(),
    'api_endpoint': apiEndpoint.trim(),
  };
  // Never scan an inserted value again: names may contain "{{api_key}}".
  var missing = false;
  final result = resolved.replaceAllMapped(
    RegExp(r'("?)\{\{(agent_name|agent_id|api_key|api_endpoint)\}\}\1'),
    (match) {
      final value = values[match[2]]!;
      if (value.isEmpty) missing = true;
      return match[1] == '"' ? jsonEncode(value) : value;
    },
  );
  return missing ? '' : result;
}
