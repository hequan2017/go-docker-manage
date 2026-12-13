#!/usr/bin/env bash
# 把 SwiftPM 可执行文件打包成最小 .app。
# 目的：补上 Info.plist（ATS 例外、Bundle 标识），并让 WKWebView 以正常 App 形态运行。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
if [ -z "$CONFIG" ]; then
  CONFIG=release
fi

cd "$ROOT"

# SwiftPM 6.4 的默认 swiftbuild 后端在 CLT-only 环境下初始化会失败（SwiftPM issue #10561），
# 这里自动回退到 native 后端，保证没有 Xcode 的机器也能打包。
NATIVE_FLAG=""
if ! swift build -c "$CONFIG"; then
  echo ""
  echo "默认 swiftbuild 后端不可用，回退：swift build --build-system native"
  NATIVE_FLAG="--build-system native"
  swift build -c "$CONFIG" $NATIVE_FLAG
fi

BIN="$(swift build -c "$CONFIG" $NATIVE_FLAG --show-bin-path)/CloudGameMac"

APP="$ROOT/dist/CloudGameMac.app"
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp "$BIN" "$APP/Contents/MacOS/CloudGameMac"

cat > "$APP/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>云游戏</string>
  <key>CFBundleDisplayName</key><string>云游戏 macOS 客户端</string>
  <key>CFBundleIdentifier</key><string>com.cloudgame.client-mac</string>
  <key>CFBundleExecutable</key><string>CloudGameMac</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>1.0.0</string>
  <key>CFBundleVersion</key><string>1</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>LSApplicationCategoryType</key><string>public.app-category.games</string>
  <key>NSHighResolutionCapable</key><true/>
  <key>NSPrincipalClass</key><string>NSApplication</string>
  <key>NSAppTransportSecurity</key>
  <dict>
    <key>NSAllowsArbitraryLoads</key><true/>
    <key>NSAllowsLocalNetworking</key><true/>
  </dict>
</dict>
</plist>
PLIST

echo ""
echo "已生成 $APP"
echo "运行：open $APP"
