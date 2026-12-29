import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';

import 'package:grix/app/translations/app_translations.dart';
import 'package:grix/data/providers/agent_service.dart';
import 'package:grix/data/providers/session_service.dart';
import 'package:grix/data/providers/user_settings_service.dart';
import 'package:grix/modules/profile/widget_sites_view.dart';

class _FakeSessionService extends SessionService {
  _FakeSessionService(this.site);

  final WidgetSiteModel site;
  int updateCalls = 0;

  @override
  Future<WidgetSiteListResult> fetchWidgetSites({
    int status = 0,
    int limit = 50,
    int offset = 0,
  }) async {
    return WidgetSiteListResult(items: [site], total: 1);
  }

  @override
  Future<WidgetSiteDetailResult> fetchWidgetSiteDetail(String siteId) async {
    return WidgetSiteDetailResult(
      site: site,
      loaderUrl: 'https://example.com/w.js',
      embedCode: '<script src="https://example.com/w.js"></script>',
    );
  }

  @override
  Future<WidgetSessionModerationResult> updateWidgetSite({
    required String id,
    required String siteName,
    required List<String> allowedOrigins,
    List<String> allowedApps = const <String>[],
    required int status,
    WidgetDisplayConfig? displayConfig,
    String? textAgentId,
    String? voiceAgentId,
  }) async {
    updateCalls++;
    lastUpdatedApps = allowedApps;
    return const WidgetSessionModerationResult();
  }

  List<String> lastUpdatedApps = const <String>[];
}

class _FakeAgentService extends AgentService {
  @override
  // ignore: must_call_super
  void onInit() {}

  @override
  Future<void> loadAgents({String? categoryId}) async {
    agents.value = [
      AgentModel.fromJson({'id': '11', 'agent_name': 'Text Bot', 'status': 1}),
      AgentModel.fromJson({
        'id': '12',
        'agent_name': 'Voice Bot',
        'provider_type': 4,
        'status': 1,
      }),
    ];
  }
}

class _FakeUserSettingsService extends UserSettingsService {
  @override
  // ignore: must_call_super
  void onInit() {}

  @override
  Future<void> ensureSyncedWithCurrentUser({bool force = false}) async {
    voiceAutoDelegateAgentId.value = '12';
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    Get.testMode = true;
    Get.reset();
  });

  tearDown(Get.reset);

  testWidgets('edit dialog uses Save and reports save success', (tester) async {
    const site = WidgetSiteModel(
      id: '1',
      siteKey: 'sk_demo',
      siteName: 'Demo Site',
      allowedOrigins: ['https://example.com'],
      status: 1,
      createdAt: 0,
      updatedAt: 0,
      displayConfig: WidgetDisplayConfig(),
    );
    final sessionService = _FakeSessionService(site);
    Get.put<SessionService>(sessionService);

    tester.view.physicalSize = const Size(1200, 2000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);

    await tester.pumpWidget(
      GetMaterialApp(
        translations: AppTranslations(),
        locale: const Locale('en', 'US'),
        fallbackLocale: const Locale('en', 'US'),
        home: const WidgetSitesView(),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.text('Demo Site'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Edit'));
    await tester.pumpAndSettle();

    expect(find.text('Save'), findsOneWidget);
    expect(find.text('Edit'), findsNothing);

    await tester.tap(find.text('Save'));
    await tester.pumpAndSettle();

    expect(sessionService.updateCalls, 1);
    expect(find.text('Saved'), findsOneWidget);
    expect(find.text('Created successfully'), findsNothing);
    await tester.pump(const Duration(seconds: 3));
  });

  Future<void> pumpSites(WidgetTester tester, WidgetSiteModel site) async {
    Get.put<SessionService>(_FakeSessionService(site));
    Get.put<AgentService>(_FakeAgentService());
    Get.put<UserSettingsService>(_FakeUserSettingsService());
    tester.view.physicalSize = const Size(1200, 2000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      GetMaterialApp(
        translations: AppTranslations(),
        locale: const Locale('en', 'US'),
        home: const WidgetSitesView(),
      ),
    );
    await tester.pumpAndSettle();
  }

  WidgetSiteModel siteWith({
    String text = '',
    String voice = '',
    bool textUnavailable = false,
  }) => WidgetSiteModel(
    id: '1',
    siteKey: 'sk_demo',
    siteName: 'Demo Site',
    allowedOrigins: const ['https://example.com'],
    status: 1,
    createdAt: 0,
    updatedAt: 0,
    displayConfig: const WidgetDisplayConfig(),
    textAgentId: text,
    voiceAgentId: voice,
    textAgentUnavailable: textUnavailable,
  );

  testWidgets('list and detail show the configured agents', (tester) async {
    await pumpSites(tester, siteWith(text: '11', voice: '0'));
    const text = 'Text agent: Text Bot';
    const voice = 'Voice agent: None (voice off)';
    expect(find.text(text), findsOneWidget);
    expect(find.text(voice), findsOneWidget);

    await tester.tap(find.text('Demo Site'));
    await tester.pumpAndSettle();
    expect(find.text(text), findsNWidgets(2));
    expect(find.text(voice), findsNWidgets(2));
  });

  testWidgets('detail sheet keeps its actions visible on a small phone', (
    tester,
  ) async {
    await pumpSites(tester, siteWith(text: '0', voice: '0'));
    tester.view.physicalSize = const Size(500, 600);
    await tester.pumpAndSettle();
    await tester.tap(find.text('Demo Site'));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.text('Edit').hitTestable(), findsOneWidget);
  });

  testWidgets('follow default names the account agent when known', (
    tester,
  ) async {
    await pumpSites(tester, siteWith());
    expect(find.text('Text agent: Use account default'), findsOneWidget);
    expect(
      find.text('Voice agent: Use account default · Voice Bot'),
      findsOneWidget,
    );
  });

  testWidgets('unavailable agent is called out', (tester) async {
    await pumpSites(tester, siteWith(text: '99', textUnavailable: true));
    expect(find.textContaining('Text agent: Agent 99 · '), findsOneWidget);
  });

  test('widget site save translations exist in every locale', () async {
    const locales = <String>[
      'ar',
      'de_DE',
      'en_US',
      'es_ES',
      'fr_FR',
      'hi_IN',
      'ja_JP',
      'ko_KR',
      'pt_BR',
      'ru_RU',
      'zh_CN',
    ];
    for (final locale in locales) {
      final raw = await rootBundle.loadString('assets/i18n/$locale.json');
      final data = json.decode(raw) as Map<String, dynamic>;
      expect(
        (data['common_save'] as String?)?.trim(),
        isNotEmpty,
        reason: locale,
      );
      expect(
        (data['common_save_success'] as String?)?.trim(),
        isNotEmpty,
        reason: locale,
      );
      const appIntegrationKeys = <String>[
        'settings_widget_sites_app_integration_title',
        'settings_widget_sites_app_integration_desc',
        'settings_widget_sites_copy_site_key',
        'settings_widget_sites_copy_site_key_success',
        'settings_widget_sites_apps_missing',
        'settings_widget_sites_apps_configure',
        'settings_widget_sites_agents',
        'settings_widget_sites_text_agent',
        'settings_widget_sites_voice_agent',
        'settings_widget_sites_agent_follow_default',
        'settings_widget_sites_voice_off',
        'settings_widget_sites_text_off',
        'settings_widget_sites_text_agent_hint',
        'settings_widget_sites_voice_agent_hint',
        'settings_widget_sites_agent_unavailable',
      ];
      for (final key in appIntegrationKeys) {
        expect(
          (data[key] as String?)?.trim(),
          isNotEmpty,
          reason: '$locale/$key',
        );
      }
      expect(
        data['settings_widget_sites_copy_site_key'],
        contains('Site Key'),
        reason: '$locale/copy_site_key',
      );
      expect(
        data['settings_widget_sites_copy_site_key_success'],
        contains('Site Key'),
        reason: '$locale/copy_site_key_success',
      );
    }
  });
}
