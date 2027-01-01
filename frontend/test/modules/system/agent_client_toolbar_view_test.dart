import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:grix/app/translations/app_translations.dart';
import 'package:grix/data/models/connector_admin_model.dart';
import 'package:grix/data/providers/agent_service.dart';
import 'package:grix/modules/system/agent_client_logo.dart';
import 'package:grix/modules/system/agent_client_toolbar_view.dart';
import 'package:grix/modules/system/grix_connector_service.dart';

class _CatalogService extends AgentService {
  @override
  Future<AgentApiInstallGuideCatalog?> getAgentApiInstallGuides() async =>
      const AgentApiInstallGuideCatalog(enabledClientTypes: ['kilo', 'aider']);
}

class _LocalConnector extends GrixConnectorService {
  @override
  Future<List<ConnectorInstallableAgent>> listInstallable() async =>
      ConnectorInstallableList.fromResponse({
        'platform': 'macos',
        'agents': [
          {'agentType': 'kilo', 'supported': true},
          {'agentType': 'aider', 'supported': false},
        ],
      }).agents;
}

void main() {
  testWidgets(
    'shows install only for supported opt-in CLI and waits to offer create',
    (tester) async {
      Get.testMode = true;
      Get.put<AgentService>(_CatalogService());
      final service = _LocalConnector()
        ..isRunning.value = true
        ..installedClients.assignAll(const [
          InstalledClientCommand(clientType: 'kilo', installed: false),
          InstalledClientCommand(clientType: 'aider', installed: false),
        ]);
      await tester.pumpWidget(
        GetMaterialApp(
          translations: AppTranslations(),
          locale: const Locale('zh', 'CN'),
          home: Scaffold(body: AgentClientToolbarView(service: service)),
        ),
      );
      await tester.pumpAndSettle();
      expect(
        tester
            .widgetList<AgentClientLogo>(find.byType(AgentClientLogo))
            .map((logo) => logo.clientType),
        containsAll(['kilo', 'aider']),
      );
      await tester.tap(find.text('Kilo Code'));
      await tester.pumpAndSettle();
      expect(find.byIcon(Icons.download_rounded), findsOneWidget);
      expect(find.text('新增'), findsNothing);
      await tester.tap(find.text('关闭'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Aider'));
      await tester.pumpAndSettle();
      expect(find.byIcon(Icons.download_rounded), findsNothing);
      expect(find.text('新增'), findsNothing);
    },
  );

  tearDown(Get.reset);

  testWidgets('renders detected type and opens name-only add dialog', (
    tester,
  ) async {
    final service = GrixConnectorService()
      ..isRunning.value = true
      ..probeResults.assignAll(const [
        AgentProbeResult(
          agentName: 'openclaw-1',
          clientType: 'openclaw',
          adapterType: 'openclaw',
          status: 'healthy',
        ),
      ])
      ..installedClients.assignAll(const [
        InstalledClientCommand(clientType: 'claude', installed: true),
      ]);

    await tester.pumpWidget(
      GetMaterialApp(
        translations: AppTranslations(),
        locale: const Locale('zh', 'CN'),
        fallbackLocale: const Locale('zh', 'CN'),
        home: Scaffold(body: AgentClientToolbarView(service: service)),
      ),
    );

    expect(find.text('Agent 工具栏'), findsOneWidget);
    expect(find.text('OpenClaw'), findsOneWidget);
    expect(find.text('已部署 0 · 探测 1'), findsOneWidget);
    expect(find.text('Claude'), findsOneWidget);
    expect(find.text('命令已安装 · Agent 0'), findsOneWidget);

    await tester.tap(find.text('OpenClaw'));
    await tester.pumpAndSettle();

    expect(find.text('OpenClaw 插件接入指南'), findsOneWidget);
    expect(find.text('新增'), findsNothing);
    await tester.tapAt(const Offset(5, 5));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Claude'));
    await tester.pumpAndSettle();
    expect(find.text('新增'), findsOneWidget);

    await tester.tap(find.text('新增'));
    await tester.pumpAndSettle();

    expect(find.text('新增 Claude agent'), findsOneWidget);
    expect(find.byType(TextField), findsOneWidget);
    expect(find.text('名称'), findsOneWidget);
    expect(find.text('类型'), findsNothing);
    expect(find.text('大模型提供商'), findsNothing);
  });
}
