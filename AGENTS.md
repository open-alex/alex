# Alex 回归

- 只改 CI 编排、报告器或测试夹具时，先跑 `make ci-check`，再定向验证受影响的用例。修单个失败用 `make regression-failed FROM=原证据目录`。迭代中不为每次脚本修改重复启动全量。进 `main` 的提交须自己通过一次完整的 GitHub CI，不能拼接定向结果。分层说明见 `docs/design/e2e-testing.md`。
- 修改用户可见行为时，用用户操作复现问题，补充对应断言。完成后由执行改动的 Agent 用 `make ship` 做定向检查并快速上线，报告失败场景和本次证据目录。`main` 不用人合：已上线的提交推到 `main-next` 跑 GitHub CI，通过就快进 `main`，没过就当缺陷修。完整的 `make regression` 每晚补跑，不拦 `main`。不要直接推 `main`。并行编辑时只提交自己的文件。
- `make ship PAGES_LATER=…` 只有本人点名某个改动先上才能用，Agent 不得自己决定；页面测试由队列补跑，没补完不能再用。
- 调试可先跑 `make regression-ui` 或 `make regression-feishu`。需要本机与 MBP 同构建复验时用 `make regression-mbp`。命令会创建独立快照，不改在用的服务、数据库和 `internal/webui/dist`。
- 动效检查要看过程帧和终态。浏览器报告在本次目录的 `local/report/index.html` 和 `mbp/report/index.html`。飞书模拟端收到的卡片时间线和 GIF 在 `feishu/`。明确区分协议检查和真实客户端验收。
- 常规回归使用 fake 执行器和本地飞书模拟端。不要为跑回归读取生产密钥、连接生产实例或向真实会话发消息。
- 页面验收先从用户要完成的任务列出应有入口，再核对路由、桌面和移动导航。用例要能在入口缺失时失败。个人设置验收包含从界面保存、刷新和重启后回读、执行器实际收到的输入、关闭共用与跨来源隔离，见 `tests/ux/settings.spec.js` 和 `tests/ux/restart.spec.js`。
- 还没修的问题先写成用例，断言外面套 `knownGap("包号", …)`，见 `tests/ux/known.js`。回归会列出这份名单，汇报时一起念。
- 说一个包做完之前，它名下的 `knownGap` 必须清零，断言留下。
- 用户看得见的改动，至少一条断言走域名入口，即 `test.use({ entry: "domain" })` 或 `playwright.config.js` 的“域名”项目。
- 完整回归同时运行 golangci-lint、Go 竞态测试与 eval 基线对比。逐项回读 lint.log、go.log、eval.log 和 candidate.json。build.log 和 mbp.log 记录构建提交与二进制 SHA-256，双机验收应一致。Pi 协议回放始终运行，本机安装 Pi 时另用临时 HOME 与回环模拟服务核验原生进程续聊，不连接真实模型。
- 换机演练仅用临时目录。默认 hub backup 生成含数据库、个人档案、知识 Markdown 和附件的私密 ZIP，不含恢复密钥和缓存。--db-only 保留旧 SQLite 路径。恢复验证需覆盖空包、旧库、损坏输入与目标已有数据。

- 仓库不保存真实访问凭据、私人验收日志、内部主机名或部署环境的绝对路径。
