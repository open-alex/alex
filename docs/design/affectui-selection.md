# Alex 的 affectUI Pro 选型

> 2027-01-01 起，通用控件改用 shadcn/ui，见 [界面部件手册](ui-kit.md)。affectUI 只保留审批卡、代理树、代理收件箱、模型选择四种。下面是原先的选型记录。

先解决三件每天都能遇到的事。用户要知道任务卡在哪，临时补充的一句送到了哪里，以及最后能不能从结论回到依据。优先利用现有总台、会话和分工图，保留这些页面之间已经建立的导航关系。

## 已经接入的分工图

[Agent Tree](https://www.affectui.com/components/agent-tree) 提供节点、展开和折叠。[Agent Branches](https://www.affectui.com/components/agent-branches) 的分支汇合作为参考。Alex 在树上增加同一主对话的汇总节点。只保留一个阅读方向。

```mermaid
flowchart TD
  Q["主问题 · 是否按计划采购"] --> A["到货时间"]
  Q --> B["含税报价"]
  A --> S["主助理汇总 · 建议与依据"]
  B --> S
```

- 主助理通过 `alex_owner_request` 的 `parallel` 动作提出 2 至 4 项独立只读核查。每个分支有自己的对话和执行回执。收到所有终态后，至少一项有结果才在原会话汇总。停止、撤回及没有有效结果时按服务端终态展示。
- 结果必须指向同一次分工的真实回复。没有回复时不能把原问题写成结论。隐私访谈保留单独的授权和成稿流程，图里不展开个人历史原文。
- 在对话正文展开“分工与汇总”，点每个分支的“查看子会话”。点子会话标题可以核对执行器、设备、会话编号和当前有权访问的其他分支。只有能确认本条消息对应当前执行会话时才显示该会话的元数据。回到汇总定位到同一轮实际回复，尚未汇总时可回到原问题。已有的流程图弹窗用于放大查看和停止分工。
- 入口和数据分别见 [FlowDialog](../../web/src/components/chat/FlowDialog.tsx)、[Agent Tree](../../web/src/components/affect/agent-tree.tsx)、[Hub 分工与汇总](../../internal/hub/parallel.go)。[端到端检查](../../tests/ux/work-flow.spec.js)覆盖等待、汇总中、部分完成、停止、回看和重启。

## 已经接入的审批卡

[Approval Card](https://www.affectui.com/components/approval-card) 用在总台右栏、总台正在做的那一行、事项页和会话里，四处是同一个 [ApprovalRequest](../../web/src/components/approvals/ApprovalRequest.tsx)，外观在 [approval-card.tsx](../../web/src/components/affect/approval-card.tsx)。

- 去掉了原组件的倒计时、到时自动拒绝、Esc 和 ⌘↵ 快捷键、“始终允许”、编辑按钮和风险等级。Hub 没有给这些数据，或者会替本人作决定。标签只写 Hub 给出的步骤类型和要留意的地方。
- 卡只有一层框，没有灰色托盘。设备和等了多久写在标题下面，按钮在卡内底部。右栏里它只出内容和按钮，标题写在收件卡上。右栏和事项页的清单里卡不画框，几件之间用一条线隔开。
- 有效期只写到几点。到点以后批准按钮关掉，作废仍由 Hub 处理。
- 请求没读到、内容没收全、已过期、正在处理、已经处理过，都不能批准。折着的内容是完整的，可以直接批准。
- 同一请求在一处按下，同一页面的另一处也锁上。在别的设备上处理过的，清单重读后收走。没办成就把按钮还回来，原因写在清单上面。
- 原组件办完会收成一行。这里保留原来的高度，结果写在按钮的位置，避免下一条顶到手指下面。批准在左、拒绝在右，和以前一样。
- 覆盖见 [owner-rows](../../tests/ux/owner-rows.spec.js)、[claude-approval](../../tests/ux/claude-approval.spec.js) 和 [approval-card](../../tests/ux/approval-card.spec.js)。

## 已经接入的模型选择

[Model Picker](https://www.affectui.com/components/model-picker) 用在首页和对话的输入区，见 [model-picker.tsx](../../web/src/components/affect/model-picker.tsx)，由 [Composer](../../web/src/components/chat/Composer.tsx) 提供清单和当前选择。

- 桌面点输入框右下的档位或型号按钮，手机点加号里的“模型和思考强度”。型号和强度在同一张单子里，选型号后收起，选强度不收起。桌面的档位从这张单子里进，手机仍是单独一行。
- 只列当前执行器在所选设备上可用的型号，沿用模型页的移除清单和自定义 ID 校验。换设备后换成那台的清单，重启后不变。强度只列该型号支持的几档。
- 没有设备上报过速度、质量、成本和首字时间，原组件的评分条、价格和时间都去掉。联网搜索和扩展思考开关没有对应的设置，也去掉。型号说明来自执行器目录，没有就不显示。
- 弹层、手机抽屉和焦点归还沿用 Alex 的选单。[用例](../../tests/ux/model-picker.spec.js)覆盖键盘、换设备、重启、减少动态效果和英文。

## 其余候选

下面是选型建议。Alex 已有部分对应能力，表中列的是值得借鉴的具体交互。除审批卡、模型选择和收件箱已接入，其余 Pro 组件尚未安装。

| 用户要解决的问题 | 参考 | 放在哪里 | 怎么验 |
| --- | --- | --- | --- |
| 哪件事等我决定 | [Agent Inbox](https://www.affectui.com/components/agent-inbox) | 已接入。总台右栏，按需展开一条记录，首行给出原因和下一步；只有一件时直接摊开 | 从手机和桌面都可直接处理；另一端处理后旧按钮失效 |
| 为什么没开始 | [Agent Queue](https://www.affectui.com/components/agent-queue) | 点开排队状态看设备、槽位和排在前面的工作 | 离线、已满和额度不足显示不同原因；没有可靠时间不预测 |
| 刚补充的要求有没有听到 | [Agent Steering](https://www.affectui.com/components/agent-steering) | 就在补充的原话下方显示送达、本轮采纳或下一轮处理 | 在慢回执、断线和停止时不能把未送达写成已生效 |
| 回答断了一次还能读吗 | [Response Stream](https://www.affectui.com/components/response-stream) | 会话正文保留原位置，底部承接重试、继续和结束状态 | 旧事件不能清掉新一轮；上一段不能重复出现 |
| 哪个分支失败、凭什么这么说 | [Run Inspector](https://www.affectui.com/blocks/run-inspector) | 点分支就地看失败步骤和一条依据，保留跳转原回复 | 查看详情后回到同一条汇总，不另设横向图或日志页 |
| 这一次具体要批准什么 | [Approval Card](https://www.affectui.com/components/approval-card) | 已接入。总台和会话复用同一请求，只在确实需要本人决定时出现 | 已完整接收后可折叠批准；内容未收全或过期时不可批准 |
| 现在能用哪个模型 | [Model Picker](https://www.affectui.com/components/model-picker) | 已接入。输入区按可用执行器选型号，再展示它支持的思考强度 | 移除、切换设备和重启后仍按同一清单校验，未知成本留空 |
| 新画像和原来有什么不同 | [Inline Diff](https://www.affectui.com/components/inline-diff) | 整篇画像保留可编辑正文，主动点“对比”才看句内增删 | “不保存”可回看且不进入后续模型输入 |

## 何时用别的组件

- **计划与实际**。有执行前保存的时长基准时，用 [Plan vs Actual](https://www.affectui.com/components/plan-vs-actual) 比较预计和实耗。只有实际开始结束时间时，优先用 [Workflow Run Timeline](https://www.affectui.com/components/workflow-run-timeline)。并行任务的总耗时取实际起止跨度，不能把各分支相加。
- **为什么换了执行器**。[Fallback Chain](https://www.affectui.com/components/fallback-chain) 解释候补选择，[Agent Handoff](https://www.affectui.com/components/agent-handoff) 解释已完成的工作和未转交的上下文。两者只在接力记录里展示。
- **多主任务和详细日志**。[Agent Fleet](https://www.affectui.com/components/agent-fleet) 适合同时比较多个独立主任务。[Agent Activity Log](https://www.affectui.com/components/agent-activity-log) 适合按时间排障。用户查看单个任务时，分工图和可展开的步骤已经足够。
- **任务看板**。[Task Board](https://www.affectui.com/blocks/task-board) 适合项目计划。手动拖动可以调整优先级，实际完成状态和验收仍由回执决定。

## 接入约束

使用[官方目录](https://www.affectui.com/llms.txt)和[组件文档](https://www.affectui.com/llms-full.txt)核对接口、主题及键盘行为。按需引入选中的组件。私有访问凭据不得进入应用包、日志或版本库。以 Alex 的回执、权限、语言和主题为准，隐藏不具备数据支撑的演示字段。每次引入都要检查 390px、桌面、暗色、高字号、键盘操作与减少动态效果。
