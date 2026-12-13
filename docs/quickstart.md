# 在一台电脑上体验 Alex

只想确认网页能打开，做完第 2 步即可。第 3 步用内置模拟驱动体验运行，第 4 步单独识别本机工具。全程无需购买模型订阅。

## 1. 构建和冒烟

在 macOS 或 Linux 的完整源码仓库根目录操作。准备 Bash、Make、Go 1.27、Node.js 22、pnpm 10、curl 和 sed。首次构建需要联网下载依赖。Node.js 用来构建网页，Alex Node 是稍后启动的执行进程。

```bash
pnpm --dir web install --frozen-lockfile &&
make build &&
bash scripts/smoke-local.sh
```

脚本先核对本次构建的版本和内嵌网页。也可以单独运行 `./bin/alex doctor --preflight`，加上 `--json` 输出结构化结果。它只查找本地工具，不执行第三方命令，也不创建数据目录。缺少内嵌网页时命令会失败，提示重新构建。Git、沙箱和 AI 工具按用途分别报告，找到命令并不代表登录或沙箱执行已验证。普通 `doctor` 会打开并可能初始化 Hub 目录和数据库。

看到 `PASS  GET /healthz (ok)  GET / (HTML)` 即通过。脚本用独立临时目录运行刚构建的 `bin/alex`，让系统为 `127.0.0.1:0` 分配端口，从本次启动日志中读取实际地址。它只匿名读取这两个入口，不登录、不签发访问或配对令牌、不启动 Node、不创建任务。Hub 自身会初始化临时数据库和 Vault 主密钥。正常结束、报错或收到 Ctrl+C 时，脚本停止自己的 Hub 并清理临时目录。浏览器渲染需要下一步确认。

## 2. 手动打开网页

打开两个 Bash 终端，都进入仓库根目录。以下交互体验会创建凭证，仅在可信的个人电脑上操作。

**终端 A** 启动全新的 Hub，保持前台运行。

```bash
(
  set -e
  export ALEX_HOME
  ALEX_HOME=$(mktemp -d /tmp/alex-demo.XXXXXXXX)
  unset ALEX_VAULT_USE_KEYCHAIN ALEX_VAULT_MASTER_KEY
  printf 'Hub 数据目录 %s\n' "$ALEX_HOME"
  exec ./bin/alex hub --listen 127.0.0.1:19740 --bootstrap-token
)
```

等到出现 `alex hub listening`。如果进程退出，先处理报错，别访问端口上已有的服务。输出中的 `ALEX_BOOTSTRAP_TOKEN` 是拥有完整权限的长期令牌，每次带该参数都会新签发一个。不要分享截图或把它交给 Node。

**终端 B** 检查健康状态。

```bash
hub=http://127.0.0.1:19740
curl -q --noproxy '*' -fsS "$hub/healthz"
```

预期 HTTP 200，JSON 包含 `"status":"ok"` 和 `"hub_id":"default"`。用浏览器的新隐私窗口打开 [Alex 首页](http://127.0.0.1:19740/)，在登录页粘贴终端 A 中等号右侧的值。能看到工作区即完成网页体验。登录对应 `POST /api/v1/auth/login`。

登录后，先在总台问「你还在跑吗？现在有什么需要我处理？」。这是工作状态查询，即使还没有设备，也可以先核对执行和待处理数量。页面入口和常见状态见[工作台使用指南](workspace.md)。

## 3. 从网页配对只运行 mock 的 Node

在「能力 → Hub 与节点」点击「配对新节点」，生成一次性配对令牌。若页面给出启动命令，只取 `--pair-token` 对应的值。网页负责签发令牌，仍需在本机启动 Node。

回到终端 B，复制下面整段。它为 Node 新建独立目录，只声明内置的 `mock`。出现提示后粘贴配对令牌并回车，输入不会回显。CLI 通过参数接收令牌，本机有权限的进程可能看见它。

```bash
start_demo_node() {
  local pair
  read -r -s -p '一次性配对令牌 > ' pair || return 1
  printf '\n'
  [[ -n $pair ]] || return 1
  ./bin/alex node --node-id "$1" --hub-url "$hub" --pair-token "$pair"
}

prepare_demo_node() {
  ALEX_HOME=$(mktemp -d /tmp/alex-node.XXXXXXXX) || return 1
  export ALEX_HOME
  printf 'Node 数据目录 %s\n' "$ALEX_HOME"
  mkdir -p "$ALEX_HOME/nodes/demo" || return 1
  printf '%s\n' '[[harnesses]]' 'id = "mock"' 'kind = "mock"' > "$ALEX_HOME/nodes/demo/node.toml"
}
prepare_demo_node && start_demo_node demo
```

刷新节点列表，按 ID 找到 `demo`，等待状态为 `online`。查看节点详情中的执行工具（Harness）。若页面没有展示完整列表，可在浏览器开发者工具的网络面板查看 `GET /api/v1/nodes` 响应里的 `harness_instances` 和 `harness_descriptors`。

```text
网页生成一次性令牌 → POST /api/v1/nodes/pair/tokens
本机 Node 换取并保存独立凭证 → POST /api/v1/nodes/pair/exchange
Node 连接 Hub → /ws/node → 网页显示在线
```

**仅当新 Hub 只有一个在线节点且它只上报了 `mock`**，才在新对话发一条「测试」。若需要选择工具，选 `mock`。预期运行开始、默认每 500 毫秒模拟一步、共四步，最终为 `succeeded`。模拟驱动不回答问题，不调用模型，事件中的 token 和美元数值也是模拟数据。若界面要求配置真实模型，停在节点检查即可。

## 4. 单独识别本机已安装的工具

等模拟运行结束，在终端 B 按 Ctrl+C 停止 `demo`。在网页生成新的配对令牌，在同一个 Bash 会话执行以下命令，按提示粘贴。新 ID 没有自定义配置，会使用默认探测列表。

```bash
start_demo_node tools
```

查看 `tools` 的节点详情或上述节点响应。Node 启动时查找可执行文件并运行版本探测，只上报通过探测的工具，另有内置 `mock`。

| 本机命令 | 预期实例 ID |
| --- | --- |
| `claude --version` | `claude-code` |
| `codex --version` | `codex` |
| `agy --version` | `agy` |

**检查到这里就停止，不再发送对话或任务。** 普通对话可能重新调度，应使用仅配置模拟驱动的隔离环境进行演示。发现 CLI 只说明版本探测通过。登录、模型权限、订阅额度和 API 计费由供应商与本机 CLI 配置决定，Alex 不附送额度，订阅也不保证覆盖 API 用量。

## 停止与排错

先在终端 B 按 Ctrl+C 停 Node，在网页退出登录，再在终端 A 按 Ctrl+C 停 Hub。手动体验的目录会保留，含敏感数据。确认不再需要后，仅清理终端打印的本次演示目录。不要清理默认的 `~/.alex`。

| 现象 | 检查方法 |
| --- | --- |
| 找不到 `bin/alex` 或无法执行 | 确认在仓库根目录。如果同名文件来源不明，先保留副本并移开，避免直接赋予执行权限。运行 `make build` 后再检查 `./bin/alex version --json`。不要用全局旧版本替代当前构建。 |
| 预检返回 `web_ui: false` | 使用 `make build` 先构建网页再打包 Go 程序。单独编译 Go 可能只带占位文件。 |
| 冒烟找不到监听端口 | 确认已用当前源码重新构建，Hub 启动日志需包含系统分配的回环地址。 |
| 端口已占用 | 换空闲端口，同步更新终端 A、B 和浏览器地址，等新 Hub 成功监听。 |
| 健康正常但首页 503 | 单独编译 Go 可能只嵌入占位文件。重新执行第 1 步，再启动新二进制。 |
| 登录或配对失败 | 核对 Hub 地址和令牌类型。已使用或过期的配对令牌需重新生成。若已成功交换，在原终端 B 执行 `./bin/alex node --node-id demo --hub-url "$hub"` 重连，工具节点改用 `tools`。 |
| 只看到 mock | 对 `demo` 属于预期。对 `tools`，在启动 Node 的终端检查对应的版本命令，重连时可加 `--extra-path /实际的工具目录`。 |

## 迁移与恢复

默认归档不包含附件、交付文件和原始执行记录。换机前请核对[备份内容和离线恢复步骤](backup.md)。归档文件本身未加密，保管时请按密钥材料处理。

## 在总台安排独立核验

Web 总台启用自动分诊时，可以在消息开头写明标题和指令。下面是一个示例。

> 独立事项「升级边界核验」。只读检查当前仓库的升级参数，列出不会修改远端节点的操作和相关测试。

以 `独立事项「标题」。` 开头并附上具体指令，Alex 会直接创建关联事项，保留标题并将进展回报到总台。仅提及一个事项或询问它的进度，仍走通常的分诊流程。`@` 指定会话和自定义路由规则优先。这个快捷入口默认只读，需要写入时请显式选择可读写的仓库。确认所选设备和仓库可用后再发送，实际调用可能消耗订阅额度。
