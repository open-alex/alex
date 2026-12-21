# Alex 3

[English](README.md) · [升级和回滚](docs/upgrade.md) · [备份与恢复](docs/backup.md) · [开发说明](CONTRIBUTING.md)

Alex 是自托管的个人工作中枢。Hub 保存对话、项目、事项和交付记录，已配对的 Node 在各自的工作目录运行工具。你可以在一台电脑交代任务，在另一台设备检查结果。

Alex 尚未选定开源许可。能查看源码不代表拥有再分发权。第三方素材的说明见 [NOTICE](NOTICE)。

## 本机体验

准备 Go 1.27.4、Node.js 24 或更新版本、npm、Git、Make 和 Bash。在仓库根目录执行下列命令，用临时目录和模拟执行器体验，不调用真实模型。

```sh
npm --prefix web ci
make build
./bin/alex version
export ALEX_HOME="$(mktemp -d)"
./bin/alex hub init
./bin/alex hub serve --addr 127.0.0.1:19740 --local-harnesses fake
```

打开[本机示例](http://127.0.0.1:19740/)。常规使用的默认数据目录是 `~/.alex/v3`，默认端口是 `9740`。可用 `ALEX_HOME` 指定目录，用 `ALEX_HUB` 设置命令行访问的地址。

| 需要做的事 | 入口 |
| --- | --- |
| 了解谁在做、谁在等 | 总台或进度。只需本人决定的工作进入「等你」，可自动推进的工作继续运行 |
| 看过程或追查原话 | 对话。支持流式文字、按公开说明分组的工具调用、时间线和目录筛选 |
| 核对是否交付 | 事项。目标修订、验收标准、最近回复与独立交付证据分开显示 |
| 接入设备 | 节点。用一次性配对码登记，在设备上控制运行工具和目录的范围 |
| 从对话生成画像 | 设置 → 个人档案 → 从会话生成。可选择自动提取新消息里的称呼、背景和偏好。核对来源、勾选、编辑并保存后才生效，共用范围单独设置 |
| 导入本地仓库 | 项目 → 扫描仓库。在节点授权范围内选择目录，可勾选导入或打开每小时自动导入新仓库 |
| 设置飞书 | 渠道。按应用配置机器人 |

对外提供服务前先读 [SECURITY.md](SECURITY.md)。正式入口需要 HTTPS 和本人认证。允许旁观的演练站会开放读取，仅用于受控的私有网络。

完整回归用 `make regression`。验收口径见[回归说明](tests/scenarios/README.md)和[执行计划](docs/design/execution-plan.md)。
