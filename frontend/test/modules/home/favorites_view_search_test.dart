import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';

import 'package:grix/app/translations/app_translations.dart';
import 'package:grix/data/providers/user_session_favorite_service.dart';
import 'package:grix/modules/home/controllers/favorites_controller.dart';
import 'package:grix/modules/home/favorites_view.dart';

class _FakeFavoriteService extends UserSessionFavoriteService {
  @override
  Future<List<FavoriteSessionItem>> list({
    int limit = 0,
    int offset = 0,
  }) async => const [];
}

void main() {
  setUp(() {
    Get.testMode = true;
    Get.reset();
  });
  tearDown(Get.reset);

  testWidgets('favorites search applies only when submitted', (tester) async {
    final controller = Get.put(
      FavoritesController(service: _FakeFavoriteService()),
    );
    await tester.pumpWidget(
      GetMaterialApp(
        translations: AppTranslations(),
        locale: const Locale('en', 'US'),
        home: const FavoritesView(),
      ),
    );
    await tester.pumpAndSettle();

    await tester.enterText(find.byType(TextField), 'beta');
    await tester.pumpAndSettle();
    expect(controller.searchQuery.value, isEmpty);

    await tester.testTextInput.receiveAction(TextInputAction.search);
    await tester.pumpAndSettle();
    expect(controller.searchQuery.value, 'beta');

    await tester.tap(find.byIcon(Icons.close_rounded));
    await tester.pumpAndSettle();
    expect(controller.searchQuery.value, isEmpty);
  });
}
