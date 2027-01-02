# 界面部件手册

页面怎么拼、用哪些部件、对齐按什么算。设计依据是 2027-01-01 定下的第六版原型。

## 结论

- 骨架和通用控件用 shadcn/ui（`web/src/components/ui`，尽量保持上游原样）。Alex 自己的写法在 `web/src/components/kit`，页面只用这两处。
- 与 Agent 直接相关的四种部件用 affectUI：审批卡、代理树、代理收件箱、模型选择。affectUI 的通用控件（`*-clean`）只剩代码块和左栏、底栏的按钮还在用，不再加新的。
- 用上 `kit/page` 的页面不写 HTML 标签。`web/scripts/kit.test.mjs` 在构建前检查，`tests/ux/geometry.spec.js` 量居中和对齐。

## 有哪些部件

| 要表达什么 | 用什么 | 在哪 |
| --- | --- | --- |
| 一页 | `Page`：名字、视图页签、一个最常用的动作、更多操作 | `kit/page` |
| 没有清单的正文 | `Column`，表格和图表多的加 `wide` | `kit/page` |
| 左清单右详情 | `Page pane` 加 `Split`，右边是 `Detail`，翻页用 `Pager` | `kit/page` |
| 详情里的分页 | `Tabs` | `kit/page` |
| 一段 | `Sec`：名字、一句说明、整段的动作、里面的行 | `kit/page` |
| 一行 | `Row`，放在 `Sec` 或 `Rows` 里；清单栏里直接放，配 `Group` 分组 | `kit/parts` |
| 状态 | `Mark`、`Tag` | `kit/parts` |
| 要本人定的一块 | `Panel`，一页最多一块抬起来；右上角能带一个小动作（`act`） | `kit/parts` |
| 一件事要他怎么办 | `NextBlock`。首页右栏、事项页和对话旁边都是它，不另写 | `items/Next` |
| 对话旁边的资料 | 一直开着的 `Part`，收着的 `Shut`，里面的行放在 `Beside` 里 | `kit/aside` |
| 整页要知道的事 | `Notice` | `kit/page` |
| 名称和值 | `Facts`；并排几个数用 `Stats` | `kit/parts` |
| 收着的补充 | `Fold` | `kit/parts` |
| 空着 | `Empty`，没读到用 `Unread`，正在读用 `Reading` | `kit/parts`、`components/Unread` |
| 按钮 | `Button`、`IconButton`、`Go`（去别的页）、`Jump`（字里的链接） | `kit/button` |
| 表单 | `TextField`、`AreaField`、`PickField`、`ChipsField`、`SwitchField`、`CheckField`、`Field` | `kit/form` |
| 弹窗 | `Dialog`，看图和看文件用 `size="view"`；再问一次用 `Confirm`；边上长内容用 `Drawer` | `kit/dialog` |
| 字和盒子 | `Text`、`Title`、`Stack`、`Flex`、`Grid`、`Grow` | `kit/layout` |
| 做完说一声 | `toast` | `shell/Toast` |

同一种东西只有一种写法。缺部件时加到 `kit`，不在页面里另写一份。

## 层次

- 面和面靠明暗分开：左栏、清单栏、正文、抬起的一块。不给内容套框，不在左边画彩条，不用带颜色的底。
- 颜色只给小记号和少数字：要你看的是橙点，出错是红点，在走的是蓝环，正常是绿点。
- 状态只有八种，全站同名：等你、没做完、有结果、在做、等条件、待开始、完成、已收起。

## 对齐

- 正文列宽 720，在自己那一栏里居中。宽页面的内容最宽 1216。
- 一栏只有左右两条线。标题、页签、正文、行、按钮、箭头都落在线上。没有底的按钮，让字贴线，框往外让 8px：容器加 `k-tail`（行尾）或 `k-head`（行首）。
- 清单栏的框离边 8px，字离边 16px。页头和页签各 48px、36px。
- 一组行共用一套列，同一列左右都对齐。行内动作最多露两个，其余进「更多操作」，删除类永远在里面。
- 设置行：名字贴左线，320px 宽的控件贴右线。弹窗里名字在上、控件占满。

## 按钮和切换

- 三种按钮：实心（`primary`，一块最多一个）、细边（`secondary`）、只有字（`ghost`）。行里不放实心按钮。
- 换页的用带底线的页签，页内筛选用填底的 `Chips`，两种样子不混。
- 只有一个去处时整行可点，不再单放「查看」「编辑」按钮。

## 地址

| 去哪 | 地址 |
| --- | --- |
| 总台 | `/`，看发布 `/?show=releases` |
| 对话 | `/c/:id` |
| 事项 | `/missions?view=mine\|going\|done\|all`，一件是 `/missions/:id?tab=out\|check\|run\|talk` |
| 项目 | `/projects/:id` |
| 知识库、自动化 | `/knowledge`、`/automations` |
| 设备、仓库 | `/nodes`、`/nodes?view=repo` |
| 运行 | `/health`，用量 `?view=use`，日报 `?view=day` |
| 设置 | `/settings?section=<哪一项>` |

旧地址（`/progress`、`/results`、`/repositories`、`/models`、`/telemetry` 等）都转到上面对应的一页，飞书卡片和收藏照常能打开。

## 首页右栏

- 只列要他处理的和在做的，状态、名字、处理按钮和事项页一样；其余的给一条去事项页的链接。
- 第一件自己打开。他开着一件时，新来的排在它下面，按钮不从手指底下挪走。在做的事转来问他，就换到「等你」。
- 办完的那一行先原地写明结果，收走以后把结果写在清单下面，键盘焦点也跟到那一句。
- 手机上它是底部抽屉，能按的都不低于 42px。

## 首页时间线

- 开着总台主会话时，本人说的话和跟着的回答是正文。别的事的进展、后来才到的结果和定时提醒收进「事项动态」，字小一号，带一圈细边。这是唯一给内容套框的地方。
- 两次对话之间合成一组，一件事只占一格，写最新的进展，之前的收在「之前 N 次进展」里。本人又说了话就从下面另起一组。
- 要本人定的单独放在组外，按钮就在原处，办完也留在那里。没处理的失败不点开也看得到。
- 状态按登记写，不看回答里的字：等你、没做完（那一轮断了）、没通过（上线前的检查没过）、等上线、有进展、做完了。没有登记的写「有进展」。算法在 `internal/hub/timeline_stands.go`，分组在 `web/src/components/home/sections.ts`。
- Alex 叫醒总台核对过、没有新进展的，不多一条，只在格子上写核对的时间，点开是全文。没有格子的占一行。规则见 `docs/design/front-desk.md`。
- 点开只有最后给本人的结论。等结果时说的话和跑过的命令在「过程」里。

## 颜色从哪来

默认主题是 `graphite`，四级底色和记号手工定，写在 `lib/skin.ts` 的 `house`。选了别的主题或改了颜色，同一组名字由 `palette()` 算出来。部件只用 `bg-raise`、`text-muted-foreground`、`text-dot-warn` 这类类名，不直接写颜色。

## 换一页的步骤

1. 列出这一页现有的全部功能和入口，一项不少地放进新结构。旧地址照旧能打开。
2. 用部件重写，数据和接口不动。文字包在 t`…` 里，补英文。
3. 在 1440、1920、390 三种宽度，深浅两色各看一遍真实数据。
4. 把地址加进 `tests/ux/geometry.spec.js`，改动到的用例跟着改，断言不减少。
