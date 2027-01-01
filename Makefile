.PHONY: build build-web build-releases test lint e2e e2e-replay e2e-live soak-quick eval eval-compare clean

BIN := ./bin/alex

build-web:
	npm --prefix web run build

build: build-web
	@mkdir -p bin
	flags=$$(sh scripts/ldflags.sh) && go build -ldflags "$$flags" -o $(BIN) ./cmd/alex

build-releases: build-web
	node web/squeeze.mjs
	@mkdir -p bin/releases
	@flags=$$(sh scripts/ldflags.sh) || exit 1; \
	for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64; do \
		os=$${target%/*}; arch=$${target#*/}; \
		echo "Building bin/releases/alex-$$os-$$arch ..."; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -ldflags "$$flags" -o bin/releases/alex-$$os-$$arch ./cmd/alex || exit 1; \
	done

test:
	while IFS= read -r key; do unset "$$key"; done < tests/ux/offline-vars.txt && go test -race ./...

lint:
	golangci-lint run ./...

e2e:
	bash tests/ux/run.sh e2e

e2e-replay:
	go test -race -v ./internal/adapter/... -run TestReplay

soak-quick:
	go test -race -v ./internal/hub/... -run TestAcceleratedSoak72hSimulated

e2e-live:
	bash tests/ux/run.sh live

eval: build
	$(BIN) eval run --suite evals/suite_v1.yaml --out evals/results/candidate.json

eval-compare: eval
	$(BIN) eval compare evals/results/baseline_v0.1.json evals/results/candidate.json

clean:
	rm -rf bin .alex-test

.PHONY: regression regression-ui regression-feishu regression-mbp
regression:
	bash tests/ux/run.sh all

regression-ui:
	bash tests/ux/run.sh ui

regression-feishu:
	bash tests/ux/run.sh feishu

regression-mbp:
	bash tests/ux/run.sh mbp

.PHONY: regression-watch
regression-watch:
	node tests/ux/watch.js $(if $(filter 1,$(FULL)),--full)

.PHONY: litestream-check
litestream-check:
	go test -tags litestream -count=1 -v ./internal/hub -run '^TestLitestreamRestoreWAL$$'

# GitHub 在 Linux 上跑的检查，推送前在本机的 Linux 容器里跑一遍。regression 会顺带跑。
.PHONY: linux
linux:
	bash tests/linux.sh "$(CURDIR)/.alex-test/linux-$(shell date +%Y%m%d-%H%M%S)"

# 推送后运行，等 GitHub 上的检查跑完，没过就列出哪里没过。
.PHONY: ci-result
ci-result:
	@python3 scripts/ci_result.py

# CI 编排的本地检查。只测脚本和门禁，不能生成发布回执。
.PHONY: ci-check
ci-check:
	@echo "CI 专项检查，不作发布证据"
	@set -u; result=0; \
	while IFS= read -r key; do unset "$$key"; done < tests/ux/offline-vars.txt; \
	if command -v actionlint >/dev/null 2>&1; then \
	  actionlint .github/workflows/ci.yml || result=1; \
	else echo "未安装 actionlint，未做额外的工作流静态检查"; fi; \
	node --test tests/ux/gate-audit.mjs || result=1; \
	go test -count=1 -race ./tests/checks || result=1; \
	exit "$$result"

# 未提交的改动，工作树干净时看最近一次提交。只作定位，不替代完整回归。
.PHONY: regression-fast
regression-fast:
	python3 tests/ux/fast.py $(if $(REUSE_FROM),--reuse-from "$(REUSE_FROM)")

# 开发分支快速上线：定向检查，通过就试装并切换。完整回归和 GitHub 检查在合入 main 时跑。
# PAGES_LATER="本人点名的原话" 让页面测试上线后补，什么时候能用见 docs/release.md。原话经环境变量传，回显的命令里只有变量名。
SITE ?= $(HOME)/.config/alex/release-site.json
.PHONY: ship
ship:
	python3 -u scripts/ship.py --site "$(SITE)" $(if $(filter undefined,$(origin PAGES_LATER)),,--pages-later "$$PAGES_LATER")

# 补充 WebKit 验收。和 Chromium、双机验收分开记录。
.PHONY: regression-webkit
regression-webkit:
	python3 -B tests/ux/webkit.py $(if $(REUSE_FROM),--reuse-from "$(REUSE_FROM)")

# 快速定位上一轮未通过的场景。结果写入新的定向目录。
.PHONY: regression-failed
regression-failed:
	@test -n "$(FROM)" || { echo "请指定 FROM=.alex-test/regression-…"; exit 2; }
	python3 tests/ux/fast.py --failed-from "$(FROM)" $(if $(REUSE_FROM),--reuse-from "$(REUSE_FROM)") $(if $(filter 1,$(RETRY_FILES)),--retry-files)

.PHONY: regression-failed-mbp
regression-failed-mbp:
	@test -n "$$FROM" || { echo "请指定原双机回归目录 FROM=.alex-test/regression-…"; exit 2; }
	python3 -B tests/ux/mbp_retry.py "$$FROM" $${REUSE_FROM:+--reuse-from "$$REUSE_FROM"}

# 只复验原 Linux 失败的 Go 用例，保留整轮结果。
.PHONY: regression-failed-linux
regression-failed-linux:
	@test -n "$$FROM" || { echo "请指定 FROM=.alex-test/regression-…"; exit 2; }
	python3 -B tests/ux/linux-retry.py "$$FROM"
