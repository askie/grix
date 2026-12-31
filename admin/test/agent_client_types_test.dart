import 'package:flutter_test/flutter_test.dart';
import 'package:grix_admin/modules/settings/agent_client_types/agent_client_types_controller.dart';
import 'package:grix_admin/modules/settings/agent_client_types/agent_client_types_models.dart';

void main() {
  test('bulk changes only affect explicitly stable types', () {
    final controller = AgentClientTypesSettingsController();
    controller.items.addAll(
      AgentClientTypesSettings.fromJson({
        'items': [
          {'type': 'claude', 'opt_in': false},
          {'type': 'kilo', 'opt_in': true},
          {'type': 'cline', 'opt_in': true, 'enabled': true},
          {'type': 'unknown'},
        ],
      }).items,
    );
    controller.selectAll(true);
    expect(controller.items.map((e) => e.enabled), [true, false, true, false]);
    controller.selectAll(false);
    expect(controller.items.map((e) => e.enabled), [false, false, true, false]);
    controller.toggle(1, true);
    expect(controller.items[1].enabled, isTrue);
  });
}
