# 云游戏平台常用命令（在仓库根目录执行 make -C cloudgame ...）

GO ?= go

.PHONY: build build-go test run-control run-signaling run-node build-admin build-agent build-player e2e fmt vet

build: build-go build-admin

build-go:
	$(GO) build ./...

test:
	$(GO) test ./cloudgame/node-agent/... -count=1

fmt:
	gofmt -w cloudgame/control cloudgame/node-agent cloudgame/tools app/signaling pkg/streamtoken

vet:
	$(GO) vet ./cloudgame/... ./app/signaling/... ./pkg/streamtoken/...

run-control:
	$(GO) run ./cloudgame/control -f cloudgame/control/etc/control.yaml

run-signaling:
	cd app/signaling && $(GO) run . -f etc/signaling.yaml

run-node:
	$(GO) run ./cloudgame/node-agent -f cloudgame/node-agent/etc/node-agent.yaml

build-admin:
	cd cloudgame/admin-web && npm run build

# 以下两个目标只能在 Windows + FFmpeg/Opus（+ libwebrtc）环境执行。
build-agent:
	cmake -S cloudgame/agent -B build/agent -DCMAKE_BUILD_TYPE=Release
	cmake --build build/agent --config Release

build-player:
	cmake -S cloudgame/player -B build/player -DCMAKE_BUILD_TYPE=Release
	cmake --build build/player --config Release

e2e:
	$(GO) run ./cloudgame/tools/e2e
