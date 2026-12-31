import 'dart:convert';
import 'package:flutter_test/flutter_test.dart';
import 'package:grix/modules/ai/models/agent_install_task.dart';

void main() {
  test('escapes JSON values and treats placeholder-like names as data', () {
    const name = 'A "quoted" \\\n{{api_key}}';
    final task = resolveAgentInstallTask(
      template: '{"name":"{{agent_name}}","api_key":"{{api_key}}"}',
      agentName: name,
      agentId: '9',
      apiKey: 'secret',
      apiEndpoint: 'wss://example.test',
    );
    expect(jsonDecode(task), {'name': name, 'api_key': 'secret'});
  });
  test('missing required values disable copying', () {
    expect(
      resolveAgentInstallTask(
        template: '"{{api_key}}"',
        agentName: 'Test',
        agentId: '9',
        apiKey: ' ',
        apiEndpoint: 'wss://example.test',
      ),
      '',
    );
  });
}
