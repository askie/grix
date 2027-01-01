import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:grix/data/providers/agent_service.dart';
import 'package:grix/data/providers/friend_service.dart';
import 'package:grix/modules/ai/widgets/agent_share_sheet.dart';

class _Agents extends AgentService {
  bool revoked = false;
  @override
  Future<List<String>> listAgentShares(String agentId) async =>
      revoked ? [] : ['42'];
  @override
  Future<bool> revokeAgentShare(String agentId, String sharedToUserId) async {
    revoked = agentId == '1' && sharedToUserId == '42';
    return revoked;
  }
}

class _Friends extends FriendService {
  @override
  Future<void> ensureUserProfiles(List<String> userIds) async {}
}

void main() {
  tearDown(Get.reset);
  for (final type in ['kilo', 'claude']) {
    testWidgets('owner can revoke an old grant for $type', (tester) async {
      Get.testMode = true;
      final agents = _Agents();
      Get.put<AgentService>(agents);
      Get.put<FriendService>(_Friends());
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Builder(
              builder: (context) => TextButton(
                onPressed: () => showAgentShareSheet(
                  context,
                  AgentModel(id: '1', agentName: 'bot', agentClientType: type),
                ),
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );
      await tester.tap(find.text('open'));
      await tester.pumpAndSettle();
      expect(
        find.byIcon(Icons.person_add_alt_1),
        type == 'kilo' ? findsNothing : findsOneWidget,
      );
      await tester.tap(find.byIcon(Icons.remove_circle_outline));
      await tester.pumpAndSettle();
      expect(agents.revoked, isTrue);
      expect(find.byIcon(Icons.remove_circle_outline), findsNothing);
    });
  }
}
