# 云游戏 CI

流水线定义在 `.github/workflows/cloudgame.yml`，只覆盖 `cloudgame/**`、`app/signaling/**`、`pkg/streamtoken/**` 以及工作流文件自身的改动。

## 触发与并发

- `push` / `pull_request`：`paths` 命中上述目录时运行；也可在 Actions 页手动 `workflow_dispatch`。
- `concurrency`：同一 workflow + ref 只保留最新一次运行，`cancel-in-progress: true` 取消旧任务。
- 权限：`contents: read`，不写入仓库、不发布制品；失败日志仅作为 Actions artifact 保留 7 天。
- 工作流不引用任何 repository secret：Go 端到端所需密钥在 job 内用 `openssl rand -hex 32` 临时生成，`control` 与 `signaling` 共享同一组 `CG_*` 环境变量。

## Job 一览

| Job | Runner | 覆盖范围 | 主要入口 |
|---|---|---|---|
| `go` | `ubuntu-latest` | Go 编译/静态检查/单测；启动 control + signaling 跑端到端 | `cloudgame/control`、`app/signaling`、`cloudgame/tools/e2e` |
| `admin` | `ubuntu-latest` | Node 22 安装依赖并构建管理后台 | `cloudgame/admin-web` |
| `macos` | `macos-latest` | SwiftPM 构建 macOS 登录端 | `cloudgame/client-mac` |
| `windows` | `windows-latest` | vcpkg 装 FFmpeg/Opus；构建 agent、player（UDP）与 client-win | `cloudgame/agent`、`cloudgame/player`、`cloudgame/client-win` |

## 各 job 覆盖什么

### go

1. `go build ./...`：单一根 `go.mod` 下全部 Go 包可编译。
2. `go vet ./cloudgame/... ./app/signaling/... ./pkg/streamtoken/...`：云游戏相关包静态检查。
3. `go test ./...`：仓库全部 Go 单元测试（含控制面、信令、串流令牌）。
4. 启动两个服务并等待健康检查：
   - 配置复制到 `$RUNNER_TEMP/cg-ci/`，用 `sed` 把监听端口改成 `18090`（control）与 `18443`（signaling），SQLite 指向临时目录，control 下发的 `Signaling.BaseURL` 同步为 `ws://127.0.0.1:18443/ws`；
   - 等待 control `GET /api/health` 与 signaling `GET /healthz` 返回成功（最多 60 秒），失败时打印对应日志；
   - 后台进程用 `nohup` + 重定向启动，供后续步骤复用。
5. 运行 `cloudgame/tools/e2e`：管理员/demo 登录、游戏列表、创建会话、签发 agent 令牌、agent/player 入房、offer/ICE/22 字节输入帧透传、心跳计费、停止结算。
6. 失败时上传 `$RUNNER_TEMP/cg-ci/*.log`（`go-service-logs`）。

### admin

- Node 22，`actions/setup-node` 按 `cloudgame/admin-web/package-lock.json` 启用 npm 缓存。
- 有 lock 时 `npm ci`，无 lock 时回退 `npm install`。
- `npm run build`（Vite 生产构建）。

### macos

- `swift build --build-system native` 构建 `Package.swift`（SwiftUI/WebKit/URLSession 系统框架，无第三方依赖）。

### windows

1. 定位 runner 自带 vcpkg（`VCPKG_INSTALLATION_ROOT`，缺失回退 `C:/vcpkg`），必要时先 `bootstrap-vcpkg.bat`；读取 vcpkg revision 作为缓存 key 的一部分。
2. 开启 vcpkg 二进制缓存：`VCPKG_BINARY_SOURCES=clear;files,<workspace>/vcpkg-cache,readwrite`，并用 `actions/cache` 缓存该目录；命中缓存后 FFmpeg 不再重复源码编译。
3. 安装 `ffmpeg:x64-windows opus:x64-windows`（`--clean-after-build` 释放 buildtrees）。
4. agent：`cmake -S cloudgame/agent -B build-agent -DCG_ENABLE_WEBRTC=OFF -DCMAKE_TOOLCHAIN_FILE=<vcpkg>/scripts/buildsystems/vcpkg.cmake`，再 `cmake --build build-agent --config Release`。
5. player：同样传 `-DCG_ENABLE_WEBRTC=OFF`，走裸 UDP 回退（`CG_TRANSPORT` 最终为 `udp`）。
6. client-win：只依赖 Win32 / Direct2D / DirectWrite / WinHTTP，单独 CMake 配置构建，不经过 vcpkg。
7. 所有 configure/build 输出用 `Tee-Object` 落到 `logs/*.log`；任一步失败时上传 `logs/*.log` 与 `build-*/CMakeFiles/*.log`（含 `CMakeOutput.log`/`CMakeError.log`），artifact 名 `windows-cmake-logs`。

Windows job 的结论是“UDP 传输 + Win32 依赖可编译”，不是完整的 WebRTC 运行时验证。

## 为什么 CI 不构建 libwebrtc

- libwebrtc 没有官方 Windows 预编译包，需要用 depot_tools + GN 自行构建：checkout 约 20 GB 以上，构建常超过 1 小时，还要求与目标工程一致的 MSVC/CRT 配置。GitHub 托管 runner 的磁盘、时长和缓存都不适合每次 CI 重建。
- 仓库不携带 libwebrtc。`cloudgame/agent` 与 `cloudgame/player` 的 CMake 在 `CG_WEBRTC_ROOT` 找不到库时会 WARNING 并自动降级为 UDP；CI 显式传 `-DCG_ENABLE_WEBRTC=OFF`，让行为确定、不依赖隐式降级。
- 因此以下文件不在 CI 编译范围内：`agent/src/transport/webrtc_transport.cpp`、`webrtc_encoder.cpp`、`d3d11_video_frame_buffer.cpp`、`player/src/transport/webrtc_receiver.cpp`。这些代码需要自建 libwebrtc 的 runner 或本地验证（参考 `cloudgame/docs/vrtc-design.md`、`cloudgame/agent/README.md`）。
- NVENC 运行时同样不在 CI 验证：vcpkg 的 FFmpeg 默认不带 `h264_nvenc`，CI 只能保证 `nvenc_core.cpp` 与 `libavcodec` 头文件/库编译链接通过；实机编码需要 Windows + NVIDIA GPU（参考 `cloudgame/docs/host-setup.md`）。

## 本地复现

以下命令默认在仓库根目录执行；Go 版本用 1.26，Node 用 22。

### 校验工作流 YAML

需要 PyYAML（`pip install pyyaml`）：

```bash
python3 -c "import yaml, pathlib; yaml.safe_load(pathlib.Path('.github/workflows/cloudgame.yml').read_text(encoding='utf-8')); print('YAML_OK')"
```

### Go job

```bash
go build ./...
go vet ./cloudgame/... ./app/signaling/... ./pkg/streamtoken/...
go test ./...

work="$(mktemp -d)"
sed -e 's#0.0.0.0:8090#127.0.0.1:18090#' -e "s#data/control.db#$work/control.db#" -e 's#ws://127.0.0.1:8443/ws#ws://127.0.0.1:18443/ws#' cloudgame/control/etc/control.yaml > "$work/control.yaml"
sed 's#0.0.0.0:8443#127.0.0.1:18443#' app/signaling/etc/signaling.yaml > "$work/signaling.yaml"

go build -o "$work/control" ./cloudgame/control
go build -o "$work/signaling" ./app/signaling

export CG_JWT_SECRET="$(openssl rand -hex 32)"
export CG_STREAM_SECRET="$(openssl rand -hex 32)"
export CG_CONTROL_KEY="$(openssl rand -hex 32)"
"$work/control" -f "$work/control.yaml" > "$work/control.log" 2>&1 &
"$work/signaling" -f "$work/signaling.yaml" > "$work/signaling.log" 2>&1 &

until curl -fsS http://127.0.0.1:18090/api/health >/dev/null; do sleep 1; done
until curl -fsS http://127.0.0.1:18443/healthz >/dev/null; do sleep 1; done

go run ./cloudgame/tools/e2e -control http://127.0.0.1:18090 -signaling ws://127.0.0.1:18443/ws
# 结束后可用 jobs -p | xargs kill 清理后台进程
```

### admin job

```bash
cd cloudgame/admin-web
npm ci   # 没有 package-lock.json 时用 npm install
npm run build
```

### macOS job

```bash
cd cloudgame/client-mac
swift build --build-system native
```

### Windows job（PowerShell，仓库根目录）

```powershell
$vcpkg = $env:VCPKG_INSTALLATION_ROOT
if (-not $vcpkg) { $vcpkg = 'C:/vcpkg' }
$cache = Join-Path (Get-Location) 'vcpkg-cache'
New-Item -ItemType Directory -Force -Path $cache | Out-Null
$env:VCPKG_BINARY_SOURCES = "clear;files,$cache,readwrite"
& (Join-Path $vcpkg 'vcpkg.exe') install ffmpeg:x64-windows opus:x64-windows --clean-after-build

cmake -S cloudgame/agent -B build-agent -DCG_ENABLE_WEBRTC=OFF -DCMAKE_TOOLCHAIN_FILE="$vcpkg/scripts/buildsystems/vcpkg.cmake"
cmake --build build-agent --config Release

cmake -S cloudgame/player -B build-player -DCG_ENABLE_WEBRTC=OFF -DCMAKE_TOOLCHAIN_FILE="$vcpkg/scripts/buildsystems/vcpkg.cmake"
cmake --build build-player --config Release

cmake -S cloudgame/client-win -B build-client-win
cmake --build build-client-win --config Release
```

产物位于 `build-agent/Release/cg-agent.exe`、`build-player/Release/cg-player.exe`、`build-client-win/Release/cg-client.exe`。本地如果 vcpkg 不在 `VCPKG_INSTALLATION_ROOT`，把 `$vcpkg` 改成自己的安装目录即可。

## 维护提示

- Windows job 首次运行（或 vcpkg revision 变化后）仍要从源码编译 FFmpeg，耗时明显长于其他 job；缓存命中后主要是安装与编译 C++。
- `cloudgame/**` 包含文档与脚本，因此改 `cloudgame/docs/**` 也会触发四个 job；如果后续希望只对代码改动跑 Windows 构建，可在 `paths` 中排除 `cloudgame/docs/**`、`cloudgame/guest/**` 等纯文档/脚本目录。
- `admin` job 的 `npm ci` 要求 `package-lock.json` 与 `package.json` 同步；升级依赖时记得提交 lock。
- 端到端依赖 control 的演示种子（`admin/admin123`、`demo/demo123`、演示游戏与余额），只使用 CI 临时数据库，不影响其他环境。
- 修改工作流后先跑上面的 `yaml.safe_load` 校验；action 固定使用稳定大版本（`checkout@v4`、`setup-go@v5`、`setup-node@v4`、`cache@v4`、`upload-artifact@v4`）。
