import 'dart:ui' as ui;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_svg/flutter_svg.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:grix/modules/system/agent_client_logo.dart';
import 'package:grix/modules/system/agent_client_type_meta.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test(
    'each opt-in CLI bundles a distinct drawable SVG and 240px PNG',
    () async {
      final marks = <String>{};
      for (final meta in kOptInAgentClientTypes) {
        final path = 'assets/icons/agent_clients/${meta.clientType}';
        expect(meta.logoAsset, '$path.svg');
        expect(
          marks.add(await rootBundle.loadString(meta.logoAsset)),
          isTrue,
          reason: path,
        );

        final svg = await vg.loadPicture(SvgAssetLoader(meta.logoAsset), null);
        final recorder = ui.PictureRecorder();
        final scale = 32 / svg.size.longestSide;
        ui.Canvas(recorder)
          ..scale(scale)
          ..drawPicture(svg.picture);
        final picture = recorder.endRecording();
        final image = await picture.toImage(32, 32);
        final bytes = await image.toByteData(
          format: ui.ImageByteFormat.rawRgba,
        );
        final colors = <int>{
          for (var i = 0; i < bytes!.lengthInBytes; i += 4) bytes.getUint32(i),
        };
        image.dispose();
        picture.dispose();
        svg.picture.dispose();
        expect(colors.length, greaterThan(1), reason: path);

        final data = await rootBundle.load('$path.png');
        final codec = await ui.instantiateImageCodec(
          Uint8List.sublistView(data),
        );
        final png = (await codec.getNextFrame()).image;
        expect([png.width, png.height], [240, 240], reason: path);
        png.dispose();
        codec.dispose();
      }
    },
  );

  testWidgets('light and dark themes tint only monochrome marks', (
    tester,
  ) async {
    for (final theme in [ThemeData.light(), ThemeData.dark()]) {
      await tester.pumpWidget(
        MaterialApp(
          theme: theme,
          home: const Row(
            children: [
              AgentClientLogo(' KILO '),
              AgentClientLogo('vibe'),
              AgentClientLogo('unregistered'),
            ],
          ),
        ),
      );
      await tester.pumpAndSettle();
      final logos = tester
          .widgetList<SvgPicture>(find.byType(SvgPicture))
          .toList();
      expect(logos, hasLength(2));
      expect(
        logos.first.colorFilter,
        ColorFilter.mode(theme.colorScheme.onSurface, BlendMode.srcIn),
      );
      expect(logos.last.colorFilter, isNull);
      expect(find.byIcon(Icons.terminal_rounded), findsOneWidget);
    }
  });
}
