import 'package:flutter/material.dart';
import 'package:flutter_svg/flutter_svg.dart';

import 'agent_client_type_meta.dart';

/// Client identity is independent of install support or deployment settings.
class AgentClientLogo extends StatelessWidget {
  const AgentClientLogo(this.clientType, {super.key, this.size = 24});

  final String clientType;
  final double size;

  @override
  Widget build(BuildContext context) {
    final meta = systemAgentClientTypeMeta(clientType);
    if (meta == null) return Icon(Icons.terminal_rounded, size: size);

    final asset = meta.logoAsset;
    // flutter_svg skips <text>. Use the bundled raster for legacy monograms.
    const monograms = {'pi', 'dim', 'omp', 'grok', 'qwenpaw', 'zeroclaw'};
    if (!asset.endsWith('.svg') || monograms.contains(meta.clientType)) {
      return Image.asset(
        asset.replaceFirst(RegExp(r'\.svg$'), '.png'),
        width: size,
        height: size,
        fit: BoxFit.contain,
      );
    }

    // Render at 96 px before scaling to avoid small SVG artifacts on macOS Impeller.
    return SizedBox.square(
      dimension: size,
      child: FittedBox(
        child: SvgPicture.asset(
          asset,
          width: 96,
          height: 96,
          colorFilter: meta.monochrome
              ? ColorFilter.mode(
                  Theme.of(context).colorScheme.onSurface,
                  BlendMode.srcIn,
                )
              : null,
        ),
      ),
    );
  }
}
