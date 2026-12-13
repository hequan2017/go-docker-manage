# 按键闪屏时延测试（latency-flash）

第 2/3 步验收用：在 agent 所在的 Windows 会话里全屏运行，按 F 闪白 50ms；
用 240fps 手机慢动作拍“按键瞬间 → 屏幕变白”，数帧数算端到端时延。

## 构建

```powershell
cmake -S cloudgame/tools/latency-flash -B build-flash
cmake --build build-flash --config Release
```

## 使用

1. 在采集端运行 `cg-latency-flash.exe --csv d:\flash.csv --auto`。
2. 手机固定 240fps、手动对焦/曝光、快门 1/1000，拍屏幕与键盘。
3. 数“键帽下沉”到“屏幕变白”的帧数 n，时延 ≈ n / 240 × 1000 ms。
4. 重复 20 次，取 P50/P95；与 agent/player 内部打点对照。

注意：闪白由 GDI 绘制，可能比游戏画面多 1 帧；只用于端到端相对比较。
