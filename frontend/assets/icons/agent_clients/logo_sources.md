# Agent Client Logo Sources

- `openai.svg`, `anthropic.svg`, `googlegemini.svg`, `qwen.svg`, `cursor.svg`: [Simple Icons CDN](https://simpleicons.org/). (`openai.svg` is used for the `codex` client type; `cursor.svg` is the official Cursor mark.)
- `openclaw.svg`, `opencode.svg`, `github-copilot.svg`: [Dashboard Icons](https://github.com/homarr-labs/dashboard-icons).
- `kiro.svg`: [kiro.dev](https://kiro.dev/).
- `hermes.svg`, `reasonix.svg`, `codewhale.svg`, `openhuman.svg`: local fallback marks for products without a stable public static logo URL at implementation time.
- `pi.svg`: local fallback mark for [Pi](https://github.com/earendil-works/pi) (`@earendil-works/pi-coding-agent` on npm). No public brand logo available at implementation time.
- `agy.svg`: official [Antigravity](https://antigravity.google/) mark, via [Lobe Icons](https://github.com/lobehub/lobe-icons) (verified against `antigravity.google`'s favicon).
- `kimi.svg`: official [Kimi](https://www.kimi.com/) mark (Moonshot AI), via [Lobe Icons](https://github.com/lobehub/lobe-icons) (verified against `kimi.com`'s favicon).
- `deepseek.svg`: [Simple Icons CDN](https://simpleicons.org/) (official DeepSeek mark, brand color `#5786FE`).
- `qoder.svg`: official [Qoder](https://qoder.com/) mark, via [Lobe Icons](https://github.com/lobehub/lobe-icons) (`icons-static-svg` package, `qoder.svg`). Shared by both `qodercli` and `qoderclicn` client types — Qoder CLI CN is Alibaba's CN-region distribution of the same product, no separate CN mark found.
- `minimax.svg`: [Simple Icons CDN](https://simpleicons.org/) (official MiniMax mark, brand color `#E73562`). Used for the `mcode` client type (MiniMax Code CLI).
- `dim.svg`: **local text placeholder**, not an official mark — no public logo found for DimAgent/dimcode at implementation time (checked Simple Icons and Lobe Icons, both 404). Same style as the existing `pi.svg` fallback (colored rounded-square plate + monogram text). Replace with the official mark if/when one becomes available.
- `trae.svg`: [Simple Icons CDN](https://simpleicons.org/) (official TRAE mark, brand color `#32F08C`). Used for the `traecli` client type — the official TraeCode CLI (docs.trae.cn/cli), a standalone product sharing ByteDance's TRAE brand mark; not the TRAE IDE app icon.
- `codebuddy.svg`: [Simple Icons CDN](https://simpleicons.org/) (official CodeBuddy mark, brand color `#6C4DFF`). Used for the `codebuddy` client type (Tencent CodeBuddy Code CLI).
- `omp.svg`: **local text placeholder**, not an official mark — no public logo found for Oh-My-Pi/omp at implementation time (checked Simple Icons and Lobe Icons, both 404). Same style as the existing `pi.svg`/`dim.svg` fallback (colored rounded-square plate + monogram text) — deliberately a different color/glyph from `pi.svg` so the two don't look identical in the client type picker despite omp reusing the pi adapter. Replace with the official mark if/when one becomes available.
- `grok.svg`, `qwenpaw.svg`, `zeroclaw.svg`: local fallback marks (monogram on a rounded-rect plate, same style as `pi.svg`/`reasonix.svg`) — no stable public static logo URL found at implementation time (`cdn.simpleicons.org/grok` 404s; QwenPaw and ZeroClaw are not in Simple Icons or Dashboard Icons). **待官方素材替换 / pending replacement with an official mark** if/when one becomes available.
- `deveco.svg` / `deveco.png`: local fallback mark for Huawei [DevEco Code](https://www.npmjs.com/package/@deveco/deveco-code). No verified public brand logo sourced at implementation time — uses a neutral color scheme, not Huawei's brand colors, to avoid implying an unverified official mark. `deveco.png` (round5) is `rsvg-convert -w 240 -h 240` of the SVG, matching every other entry's PNG size.

## Opt-in CLI clients

Each client ID below names a bundled SVG and a 240 × 240 PNG rendered with `rsvg-convert`. Preserve the aspect ratio and center non-square artwork. The app uses the same assets on desktop and mobile. See [upstream notices](agent_logo_notices.txt).

| Client ID | Source | Asset notes |
| --- | --- | --- |
| `aider` | [Aider](https://github.com/Aider-AI/aider/blob/5dc9490bb35f9729ef2c95d00a19ccd30c26339c/aider/website/assets/icons/safari-pinned-tab.svg) | Pinned tab mark without the DTD or metadata |
| `amp` | [Lobe Icons · amp-color](https://unpkg.com/@lobehub/icons-static-svg@1.107.0/icons/amp-color.svg) | Removed web-only sizing and styles |
| `ante` | [Ante · Antigma](https://github.com/AntigmaLabs/ante/blob/b7d174485c22043ba4d647df14d57ff970d6ebc8/docs-site/static/assets/antigma-logo.svg) | Project documentation mark |
| `auggie` | [ACP Registry · auggie](https://github.com/agentclientprotocol/registry/blob/c955149b58f7bcf230e76ea4e8c2291c135e50d9/auggie/icon.svg) | Theme-aware monochrome mark |
| `autohand` | [ACP Registry · autohand](https://github.com/agentclientprotocol/registry/blob/c955149b58f7bcf230e76ea4e8c2291c135e50d9/autohand/icon.svg) | Theme-aware monochrome mark |
| `cline` | [ACP Registry · cline](https://github.com/agentclientprotocol/registry/blob/c955149b58f7bcf230e76ea4e8c2291c135e50d9/cline/icon.svg) | Theme-aware monochrome mark |
| `command-code` | [Lobe Icons · commandcode](https://unpkg.com/@lobehub/icons-static-svg@1.107.0/icons/commandcode.svg) | Removed web-only sizing and styles |
| `continue` | [Continue](https://github.com/continuedev/continue/blob/5522c6f44ca0ac3528b37244818fbfa39b5af470/extensions/intellij/src/main/resources/META-INF/pluginIcon.svg) | IDE plugin icon |
| `devin` | [Lobe Icons · devin-color](https://unpkg.com/@lobehub/icons-static-svg@1.107.0/icons/devin-color.svg) | Removed web-only sizing and styles |
| `droid` | [ACP Registry · factory-droid](https://github.com/agentclientprotocol/registry/blob/c955149b58f7bcf230e76ea4e8c2291c135e50d9/factory-droid/icon.svg) | Theme-aware monochrome mark |
| `goose` | [ACP Registry · goose](https://github.com/agentclientprotocol/registry/blob/c955149b58f7bcf230e76ea4e8c2291c135e50d9/goose/icon.svg) | Theme-aware monochrome mark |
| `jcode` | [Jcode](https://github.com/1jehuang/jcode/blob/8c262f13079dc917da3200840b76494e670abe79/assets/brand/jcode-mark.svg) | Halftone mark |
| `kilo` | [ACP Registry · kilo](https://github.com/agentclientprotocol/registry/blob/c955149b58f7bcf230e76ea4e8c2291c135e50d9/kilo/icon.svg) | Theme-aware monochrome mark |
| `mimo` | [Lobe Icons · xiaomimimo](https://unpkg.com/@lobehub/icons-static-svg@1.107.0/icons/xiaomimimo.svg) | Removed web-only sizing and styles |
| `muse` | [ACP Registry · muse-code](https://github.com/agentclientprotocol/registry/blob/c955149b58f7bcf230e76ea4e8c2291c135e50d9/muse-code/icon.svg) | Theme-aware monochrome mark |
| `openclaude` | [OpenClaude](https://github.com/Twigpine/openclaude/blob/b28881667578ddc688efb910fc04c5075ea23a68/web/public/openclaude-logo.svg) | Ember Block O from the project site |
| `prime-agent` | [Prime Intellect](https://www.primeintellect.ai/backgrounds/refactor/logo.svg) | Symbol from the wordmark, centered and tinted for each theme |
| `rovodev` | [Atlassian · Rovo Dev](https://unpkg.com/@atlaskit/logo@23.4.1/dist/esm/artifacts/logo-components/rovo-dev/icon.js) | Embedded SVG with the default tile and foreground colors |
| `vibe` | [Lobe Icons · mistral-color](https://unpkg.com/@lobehub/icons-static-svg@1.107.0/icons/mistral-color.svg) | Removed web-only sizing and styles |
| `zcode` | [ZCode · Z.ai](https://github.com/zai-org/ZCode/blob/82a618d43999f50b22115cfba5d602ec2c6b9e8b/packages/ui/src/assets/provider-icons/logo-zai-square.svg) | Inlined fills and stroke from the stylesheet |
