import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';

import 'package:grix/app/translations/app_translations.dart';
import 'package:grix/data/providers/agent_service.dart';
import 'package:grix/data/providers/session_service.dart';
import 'package:grix/data/providers/user_settings_service.dart';
import 'package:grix/modules/profile/widgets/widget_site_form_dialog.dart';

class _FakeAgentService extends AgentService {
  @override
  // ignore: must_call_super
  void onInit() {}

  @override
  Future<void> loadAgents({String? categoryId}) async {
    agents.value = [
      AgentModel.fromJson({
        'id': '11',
        'agent_name': 'Text Bot',
        'provider_type': 3,
        'status': 1,
      }),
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
  Future<void> ensureSyncedWithCurrentUser({bool force = false}) async {}
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    Get.testMode = true;
    Get.reset();
  });

  tearDown(() {
    Get.reset();
  });

  Future<WidgetSiteFormResult?> pumpDialogAndRun(
    WidgetTester tester, {
    WidgetSiteModel? initial,
    required Future<void> Function(WidgetTester tester) interact,
  }) async {
    WidgetSiteFormResult? result;
    tester.view.physicalSize = const Size(1200, 2000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      GetMaterialApp(
        translations: AppTranslations(),
        locale: const Locale('zh', 'CN'),
        fallbackLocale: const Locale('en', 'US'),
        home: Builder(
          builder: (context) => Scaffold(
            body: Center(
              child: ElevatedButton(
                onPressed: () async {
                  result = await showDialog<WidgetSiteFormResult>(
                    context: context,
                    builder: (_) => WidgetSiteFormDialog(
                      initial: initial,
                      confirmLabel: 'OK',
                    ),
                  );
                },
                child: const Text('open'),
              ),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    await interact(tester);
    return result;
  }

  Future<void> fillRequiredAndConfirm(WidgetTester tester) async {
    await tester.enterText(find.byType(TextField).at(0), 'My Site');
    await tester.enterText(find.byType(TextField).at(1), 'https://example.com');
    await tester.tap(find.text('OK'));
    await tester.pumpAndSettle();
  }

  WidgetSiteModel siteWith(String themeColor) => WidgetSiteModel(
    id: '1',
    siteKey: 'sk',
    siteName: 'Site',
    allowedOrigins: const ['https://example.com'],
    status: 1,
    createdAt: 0,
    updatedAt: 0,
    displayConfig: WidgetDisplayConfig(themeColor: themeColor),
  );

  testWidgets('主题色不再提供文本输入，展示预设色板且默认选中默认主题色', (tester) async {
    final result = await pumpDialogAndRun(
      tester,
      interact: fillRequiredAndConfirm,
    );

    expect(result, isNotNull);
    // 未选择时提交默认主题色，而不是空字符串
    expect(result!.displayConfig.themeColor, '#0f766e');
  });

  testWidgets('点选色板中的其他颜色后提交对应色值', (tester) async {
    final result = await pumpDialogAndRun(
      tester,
      interact: (tester) async {
        await tester.ensureVisible(
          find.byKey(const ValueKey('theme_color_#e11d48')),
        );
        await tester.tap(find.byKey(const ValueKey('theme_color_#e11d48')));
        await tester.pump();
        await fillRequiredAndConfirm(tester);
      },
    );

    expect(result, isNotNull);
    expect(result!.displayConfig.themeColor, '#e11d48');
  });

  testWidgets('编辑态：历史自定义色不在预设中时追加为可选项且不丢失', (tester) async {
    final result = await pumpDialogAndRun(
      tester,
      initial: siteWith('#123456'),
      interact: (tester) async {
        // 自定义色作为额外色块出现且保持选中
        expect(
          find.byKey(const ValueKey('theme_color_#123456')),
          findsOneWidget,
        );
        await tester.tap(find.text('OK'));
        await tester.pumpAndSettle();
      },
    );

    expect(result, isNotNull);
    expect(result!.displayConfig.themeColor, '#123456');
  });

  testWidgets('编辑态：历史三位缩写 hex 归一化为六位并保持选中', (tester) async {
    final result = await pumpDialogAndRun(
      tester,
      initial: siteWith('abc'),
      interact: (tester) async {
        expect(
          find.byKey(const ValueKey('theme_color_#aabbcc')),
          findsOneWidget,
        );
        await tester.tap(find.text('OK'));
        await tester.pumpAndSettle();
      },
    );

    expect(result, isNotNull);
    expect(result!.displayConfig.themeColor, '#aabbcc');
  });

  testWidgets('编辑态：历史非法色值回落为默认主题色', (tester) async {
    final result = await pumpDialogAndRun(
      tester,
      initial: siteWith('not-a-color'),
      interact: (tester) async {
        await tester.tap(find.text('OK'));
        await tester.pumpAndSettle();
      },
    );

    expect(result, isNotNull);
    expect(result!.displayConfig.themeColor, '#0f766e');
  });

  testWidgets('支持填写 allowed_apps 并允许仅填 App 包名不填网页域名', (tester) async {
    final result = await pumpDialogAndRun(
      tester,
      interact: (tester) async {
        await tester.enterText(find.byType(TextField).at(0), 'App Only Site');
        await tester.enterText(
          find.byType(TextField).at(2),
          'com.example.ios\ncom.example.android\n',
        );
        await tester.tap(find.text('OK'));
        await tester.pumpAndSettle();
      },
    );

    expect(result, isNotNull);
    expect(result!.siteName, 'App Only Site');
    expect(result.allowedOrigins, isEmpty);
    expect(result.allowedApps, ['com.example.ios', 'com.example.android']);
  });

  WidgetSiteModel siteWithAgents({bool textUnavailable = false}) =>
      WidgetSiteModel.fromJson({
        'id': '1',
        'site_key': 'sk',
        'site_name': 'Site',
        'allowed_origins': ['https://example.com'],
        'status': 1,
        'text_agent_id': textUnavailable ? '99' : '11',
        'voice_agent_id': '12',
        'text_agent_unavailable': textUnavailable,
      });

  Future<void> pick(
    WidgetTester tester,
    String field,
    String option, {
    bool exclusive = true,
  }) async {
    await tester.ensureVisible(find.byKey(ValueKey(field)));
    await tester.tap(find.byKey(ValueKey(field)));
    await tester.pumpAndSettle();
    // 文字/语音列表互不混入
    if (exclusive) {
      expect(
        find.text(option == 'Text Bot' ? 'Voice Bot' : 'Text Bot'),
        findsNothing,
      );
    }
    await tester.tap(find.text(option).last);
    await tester.pumpAndSettle();
  }

  testWidgets('接待 agent 默认跟随账号', (tester) async {
    Get.put<AgentService>(_FakeAgentService());
    final result = await pumpDialogAndRun(
      tester,
      interact: (tester) async {
        expect(find.text('跟随账号默认'), findsNWidgets(2));
        await fillRequiredAndConfirm(tester);
      },
    );
    expect(result!.textAgentId, '');
    expect(result.voiceAgentId, '');
  });

  testWidgets('选择文字 agent 后提交对应 id', (tester) async {
    Get.put<AgentService>(_FakeAgentService());
    final result = await pumpDialogAndRun(
      tester,
      interact: (tester) async {
        await pick(tester, 'widget_site_text_agent', 'Text Bot');
        await fillRequiredAndConfirm(tester);
      },
    );
    expect(result!.textAgentId, '11');
    expect(result.voiceAgentId, '');
  });

  testWidgets('选择语音 agent 后提交对应 id', (tester) async {
    Get.put<AgentService>(_FakeAgentService());
    final result = await pumpDialogAndRun(
      tester,
      interact: (tester) async {
        await pick(tester, 'widget_site_voice_agent', 'Voice Bot');
        await fillRequiredAndConfirm(tester);
      },
    );
    expect(result!.voiceAgentId, '12');
  });

  testWidgets('编辑态回显已选 agent 且原样提交', (tester) async {
    Get.put<AgentService>(_FakeAgentService());
    final result = await pumpDialogAndRun(
      tester,
      initial: siteWithAgents(),
      interact: (tester) async {
        expect(find.text('Text Bot'), findsOneWidget);
        expect(find.text('Voice Bot'), findsOneWidget);
        await tester.tap(find.text('OK'));
        await tester.pumpAndSettle();
      },
    );
    expect(result!.textAgentId, '11');
    expect(result.voiceAgentId, '12');
  });

  testWidgets('已失效的 agent 标出提示，且不会被静默清掉', (tester) async {
    Get.put<AgentService>(_FakeAgentService());
    final result = await pumpDialogAndRun(
      tester,
      initial: siteWithAgents(textUnavailable: true),
      interact: (tester) async {
        expect(find.text('所选 Agent 已失效，请重新选择'), findsOneWidget);
        await tester.tap(find.text('OK'));
        await tester.pumpAndSettle();
      },
    );
    expect(result!.textAgentId, '99');
  });

  testWidgets('语音可选不设置，文字没有该选项', (tester) async {
    Get.put<AgentService>(_FakeAgentService());
    final result = await pumpDialogAndRun(
      tester,
      interact: (tester) async {
        const off = '不设置（关闭语音客服）';
        await tester.ensureVisible(
          find.byKey(const ValueKey('widget_site_text_agent')),
        );
        await tester.tap(find.byKey(const ValueKey('widget_site_text_agent')));
        await tester.pumpAndSettle();
        expect(find.text('Text Bot'), findsWidgets);
        expect(find.text(off), findsNothing);
        await tester.tap(find.text('Text Bot').last);
        await tester.pumpAndSettle();
        await pick(tester, 'widget_site_voice_agent', off, exclusive: false);
        await fillRequiredAndConfirm(tester);
      },
    );
    expect(result!.textAgentId, '11');
    expect(result.voiceAgentId, WidgetSiteModel.voiceOff);
  });

  testWidgets('账号没有默认文字 agent 时必须为站点选择', (tester) async {
    Get.put<AgentService>(_FakeAgentService());
    Get.put<UserSettingsService>(_FakeUserSettingsService());
    final result = await pumpDialogAndRun(
      tester,
      interact: (tester) async {
        await fillRequiredAndConfirm(tester);
        expect(find.byType(WidgetSiteFormDialog), findsOneWidget);
        await tester.pump(const Duration(seconds: 4));
        await pick(tester, 'widget_site_text_agent', 'Text Bot');
        await tester.tap(find.text('OK'));
        await tester.pumpAndSettle();
      },
    );
    expect(result!.textAgentId, '11');
  });
}
