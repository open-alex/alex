# 本机交接验收

基线 `5bfad2508a31`，保留原 G1 及 Codex 累计用量修复。当前工作树未提交。两项外部依赖仍未满足，以下结果不代表已部署。

## 第 18 轮预检记录（下方追加复核更新了口径）

```sh
bin/alex upgrade --local-only --handoff
```

本轮用工作树构建的 CLI 实测返回非零和 `blocked`。该入口在读取部署配置之前分流，输出 JSON，另将诊断写入工作树的 `bin/local-delivery-<Fingerprint>.json`。指纹覆盖完整 HEAD、已跟踪和非忽略的未跟踪文件名、权限位、内容及缺失项。修改文档也会改变指纹，故完整值只保留在对应回执，避免自引用。此文件只供核查，不作为授权、验收证明或可执行计划读取。

当前没有受信的独立证明来源，十项检查显示 missing，表示未取得独立证明。下表的本轮专项结果不替代这些证明。检查记录支持 failed、missing、stale 和 passed，缺失、跳过、指纹不一致或任一失败均会阻断。提交前需要针对当前改动完成全量门禁，安装前还须对干净、不可变的目标版本重新绑定验收与产物。

| 历史失败 | 调用边界 | 复验条件 |
| --- | --- | --- |
| `TestOSSandboxBlocksSecretsAndReadOnlyWrites` | `internal/driver/confine_test.go:56` 在外层执行约束中直接调用 sandbox-exec，允许写工作区的正向断言失败。前面读敏感文件的命令失败不能单独证明策略生效。 | 独立、受控的 macOS 原生测试环境可合法应用测试策略，正向写入和负向拒绝均须成立。 |
| `TestOSSandboxAllowsWorktreeGitCommit` | 同文件第 216 行经 NewOSExecWrapper 再启动 sandbox-exec，未证明可在隔离工作树提交。 | 同一源码指纹的两项非跳过通过记录和完整 race 结果。 |

原记录为 `exit status 71`、`sandbox_apply: Operation not permitted`，见 `goal-workspace-verification.md`。未重试，未将历史错误冒充当前版本新测结果。重连日志只负责 Run 对账，现有普通 Node 任务仍经过执行隔离。调度另一个相同 Run、只跑子集或单凭可执行文件存在均无法独立验证该边界。

## 升级与恢复边界

```text
普通受管 Run → 交接预检 → 缺可信证明或执行者 → 阻塞回执
独立执行者 → 原 Run 已结束 + 精确审批 + 完整验收 + 受保护产物
            → planned → 重验 → attempted 落盘并同步目录
            → 原子替换 → Hub / Node 服务重启请求
            → 只读对账 → verified 或 unknown
```

- 人工升级继续使用原构建、签名、替换和重启流程。新受管子进程的环境标记只能触发拒绝，不能授予权限。自主交接不在更高权限下编译或运行工作树代码。只接受独立执行者保护的、已验收的预置产物，复用原命令的同目录替换和服务重启函数。
- 受信执行端必须提供已结束的可写原 Run、明确的一次性所有者 Gate、精确服务及目标、来源证明和既有鉴权客户端。普通 CLI 不具备该依赖，不能通过参数、环境变量或工作树文件启用。独立执行端使用 Hub 根目录的 runtime 锁和按 Gate 标识的原子记录，重复接续只读取已有尝试，不自动回滚、再次切换或重启。意图已落盘但进程中断时，即使还未发送服务命令也按不确定处理。
- 保持公开 healthz 不变。认证后的 system 信息及在线节点握手增加进程标识、完整 VCS 提交和启动时取得的二进制 SHA-256（原路径读法已撤销，见追加复核）。只对指定回环端点读取，禁跟随重定向。Hub 和 Node 均须更换进程、版本及摘要完全匹配，节点 ID 精确、在线、未吊销，心跳晚于尝试且足够新。缺失信息、同名节点、旧进程仍健康或节点未恢复均不能报成功。
- 旧安装首次启用尚缺能独立于 Hub 和 Node 存活的受控 Alex 执行者、原生验收证明通道、精确 Gate 与已核验产物交接，以及支持上述身份回读的运行版本。当前没有为此安装执行器、开放新权限或提供绕过旧版校验的开关。首次启用不能靠当前 Run 重启自己完成。

## 隔离测试

```sh
go test -race -count=1 ./cmd/alex -run 'Test(LocalDelivery|Delivery|ManagedRunRefusesManualUpgrade|RunUpgrade|UpgradeLocalOnly|ResolveUpgrade|DetectLocalServices|WaitForHealthz)'
go test -race -count=1 ./internal/server -run 'Test(DeliveryIdentity|NodeReconnectWaits|GoalHandoffColdContinuation|CodexCumulativeAccounting|GoalRoutedReload)'
go test -race -count=1 ./internal/engine -run 'Test(FrontDeskMountedSessionCache|StaleParkedSession|GoalRetryKeepsOriginalSource)'
go test -race -count=1 ./internal/domain ./internal/store/fsroot ./internal/store/sqlite ./internal/node ./internal/reactor
```

- 交接矩阵 20 项通过。覆盖缺检查、非原生、失败、跳过、源码变化、授权不符或过期、执行者缺失、原 Run 活跃、产物变化、并发、旧进程、错误版本、同名节点、离线、心跳过期、中断和重复对账。模拟崩溃时取首次重启命令前磁盘上的 attempted 原文，恢复该快照并重新打开目录。未杀进程。恢复后命令次数不增加。
- 隔离目录中真实执行文件摘要校验、锁、原子替换、重新打开和 JSON 解码。文件是无害测试内容。Gate、证明来源、服务管理器及升级 HTTP 响应为测试替身。另用临时 SQLite 和正式 System handler 核验本测试进程身份，模拟节点连接，确认仅数据库在线或 reconciling 不算实时证据。
- 上述回归、驱动协议专项、Web 脚本、TypeScript、Vite、Go 构建、格式、vet、lint、契约再生成哈希核对均通过。`go fix -diff` 仍涉及 26 个既有文件。未执行全仓 race，未提交、推送、部署、操作真实服务或迁入真实数据。

## 追加复核 · 生产可达性与进程身份

核对基线 `5bfad2508a31`。上一轮的 `defaultUpgradeDeps` 没有提供独立执行者。现有源码中没有生产注册路径，已安装版也没有已知可用入口。本轮未访问安装目录或运行服务，无法对已安装版作新实测。以下命令是源码构建后的入口，未部署。

| 入口 | 实际调用与边界 |
| --- | --- |
| `alex upgrade --local-only --handoff` | `newUpgradeCmd → requestLocalDelivery → sourceSnapshot / inspectLocalArtifact → diagnosticChecks`。在配置解析前读取源码指纹和工作树 bin/alex 的 Go 构建信息、目标平台、架构、VCS 版本与 SHA-256。只生成非权威诊断回执。普通构建可检查不等于独立构建验收通过。 |
| `alex upgrade --local-only --observe-node <节点ID>` | `newUpgradeCmd → observeLocalDelivery → observe → compareLive`。可加 `--repo` 指定源码根，重复执行不保存文件、不执行产物、不读取交接授权或部署配置。仅使用既有 ALEX_HUB_TOKEN 身份，固定默认回环 Hub，不接受地址覆盖，不走代理或重定向。无身份不发请求。有身份只 GET healthz、system、nodes，按 ID 核对。 |
| 普通人工升级 | 保留原入口，不通过观察结果授予切换权限。 |
| `localDelivery.resume` | 仍限受控依赖注入的隔离演练。没有生产执行者接收交接。此前的中断恢复、锁、服务重启和验证状态测试不代表正式 CLI 可以自动升级。 |

工作区和产物检查是本机观测。独立门禁单独显示 missing、failed、stale、passed 或 unsupported。missing 表示没有对应证据，不能认定测试已失败或通过。未接入独立验收、Gate 或执行者时始终拒绝切换。只读命令的 observation_only / observed_match 只说明此刻版本和可验证摘要相符，无法证明某次授权操作发生、前一进程已经退出或特定交接完成。中断后可再次查看当下状态，不消费审批或恢复执行。

平台由本机运行时确定，受控路径另核对目标、执行端和验证端一致。macOS 保留两项原生 Seatbelt 要求。Linux 要求 bwrap 参数检查和独立原生验证，后者尚无生产证明来源。其他系统显式 unsupported。Linux 证明不替代 macOS。

第 19 轮结论（macOS 路径见复核 06 更新）。旧实现第一次按可替换路径打开文件，不能证明它属于正在执行的映像。现仅在 Linux 通过内核 /proc/self/exe 取得文件描述符后计算摘要。macOS 暂无可靠映像句柄，摘要留空，进程标识和编译期提交仍可报告。Hub 与 Node 必须分别明确提供 image_bound，旧版缺标识的路径摘要不参与判定。缺强证明时不能进入受控切换或声称已验证。

### 本轮最小复验

- 临时根内编译 CLI，清空身份环境，在没有仓库的临时目录两次执行只读观察。均返回非零、observation_only、identity_unavailable 和 source_unavailable，正确识别 darwin/arm64，产物摘要与独立 SHA-256 相同，目录没有新增回执。未查询真实 Hub。
- 受控 HTTP 传输替身覆盖两次读取、缺身份、无效产物、缺映像证明和匹配对照。临时文件替换实验验证已打开的句柄读取原文件。平台矩阵覆盖 Linux 证据不能代替 Mac 和不支持的平台。未实测 Linux 内核或原生沙箱。
- 增量 race、相关包 vet / lint、TypeScript、契约重新生成哈希和差异检查通过。没有重试受限测试，全量门禁仍未通过。没有提交、推送、安装、部署或服务重启。

```sh
go test -race -count=1 ./cmd/alex ./internal/{hostinfo,server,node} -run 'Test(LocalDelivery|LocalPlatform|LocalObserver|ImageDigest|Delivery|ManagedRunRefuses|RunUpgradeLocal|UpgradeLocalOnly|NodeReconnectWaits|JournalPersistence)'
```

## 主线复核 05 · B01-1 Go 现代化门禁

基线 `5bfad2508a31`，本机 Go 1.27.4 darwin/arm64。仅处理 §6.2 的现代化差异。P09-3 的浏览器验证和 B01 的原生沙箱验证未重试。

### 修前与修后

| 检查 | 修前 | 修后 |
| --- | --- | --- |
| `go fix -diff ./...` | 26 个文件，51 个差异块 | 退出 0，标准输出及错误输出均为空 |
| 文件来源 | 23 个生产文件，3 个测试或基准文件，0 个生成物 | 仅处理这 26 个文件，未改依赖、公开契约或规则 |
| 原工作树 | 20 个文件等同 HEAD，另 6 个已有 G1 修改 | 在内存撤销本轮差异，26 个文件均与修前 SHA-256 一致 |

按目录统计，engine 10、node 4、server 4、driver 2，domain、reactor、store/fsroot、cmd/alex、bridges/feishu、pkg/plugin 各 1。6 个重叠文件为 cmd/alex/main.go、driver 下 acp.go 和 agy.go、engine 下 frontdesk.go 和 threads.go、node 下 agent.go。核对原写法均存在于 HEAD，没有以整文件覆盖工作树。

- 逐块检查分隔符、前后缀、迭代顺序和覆盖次序。使用 Cut 系列 13 处、SplitSeq 3 处、Backward 10 处、Contains 1 处、maps.Copy 6 处、errors.AsType 5 处。保留匹配优先级、错误类型及原分支。
- 5 处 WaitGroup.Go 保留原 goroutine 的所属组、等待位置、取消和清理逻辑。验证正常并发及竞态路径，未注入进程级 panic。调度基准仅替换时间指针构造并删除已无引用的测试助手，一次迭代冒烟通过，不据此判断性能。
- 两处 time.Time 去掉无效的 omitempty，未改成会省略零值的 omitzero。用实际结构和 encoding/json/v2 对缺字段、null、零时间、带时区及小数秒四组无凭据样本做修前后往返。两字段均保留，编码合并摘要相同（`01e30e5c2ab4bec35e110b44edd19b89145d5f93be77c38f2f8571103acf045d`）。未访问真实 Vault。

### 复验与边界

`gofmt -s -l .`、`go vet ./...`、`golangci-lint run ./...`、`git diff --check` 通过。在临时输出目录复用 Makefile 的 gen-proto、gen-openapi 和 web 的 gen:api 同款 openapi-typescript 命令。与修前工作树的 Protobuf Go、OpenAPI Go、TS 完整 SHA-256 逐项相等（前缀 55abe4e7d213、443744eae5bd、b57e32ff5f8b）。未手改生成物。目标和总台脚本、Hooks、TypeScript、Vite、Go 构建通过，构建版本为基线加 dirty。

```sh
go test -race -count=1 ./bridges/feishu ./pkg/plugin ./internal/{domain,engine,node,server,reactor,store/fsroot,store/sqlite} ./cmd/alex
go test -race -count=1 ./internal/driver -run '^Test(AGYDriver.*|ParseAGY.*|ACP.*|.*WireGoldenFixtures?|CacheWirePresenceAndScope|CodexProtocolProbe|ClaudeCacheTokensAndCostEstimation|CodexCachedInputTokenDiscount|DriversPassModelAndReasoningEffort|ValidateModelAndEffort)$'
go test -race -run '^$' -bench '^BenchmarkSchedulerPickNode$' -benchtime=1x ./internal/engine
```

10 个整包共 222 个顶层测试通过，另有 driver 专项 16 个通过。覆盖仓库并发、受控测试替身权限转发、累计计量、历史迁入、跨页回读、有限接续、断流正文与状态、交接演练。未发起真实模型压测或线上验收。

**B01-1 在本工作树可解除，B01 整体仍阻塞。** 两项 TestOSSandboxBlocksSecretsAndReadOnlyWrites、TestOSSandboxAllowsWorktreeGitCommit 仍需同一源码指纹下合法独立的原生 macOS 验证和完整 `go test -race -count=1 ./...`。本轮没有执行全仓 race，没有提交、推送、部署。B02、B03 和 P09-3 维持原状态。

## 主线复核 06 · B02-1 macOS 自身映像

**结论。** 基线 `5bfad2508a31` 的原工作树，本机 darwin/arm64、Go 1.27.4、cgo 开启。在这个构建组合下，自身进程可给出绑定到已加载主映像的完整文件 SHA-256。B02-1 的源码与临时样本验证通过。运行实例没有更新，不宣称已取得其证明或已完成升级。

**依据与限制。** 系统 SDK 的 libproc.h 明示接口私有，未使用。仅使用 mach-o/ldsyms.h 的主程序头、mach_task_self、mach_vm_region_recurse 及只读 mmap。路径只用于打开候选句柄。主映像头与该句柄映射须同时具备完整 V2 信息、正确保护属性、文件支持、零偏移及相同的非零 object_id_full。该值只在本进程内用于比对，不存储、不作为散列。随后从同一描述符读取整个文件，检查读长和前后文件元数据，进程内只计算一次。不同切片偏移、接口缺失、绑定失败、不可读及 Darwin 无 cgo 均返回未知。Linux 保持 /proc/self/exe 路径，未借其他平台证明 Mac。

Hub system 与 Node 握手沿用 image_bound。受控交接和只读观察共用读取校验，缺少绑定、缩短的摘要、同版本不同摘要均不得通过。观察只比较当前可见事实，交接仍须有独立可信预置产物、完整验收和明确授权。此机制针对可信进程及原子替换，不能证明遭篡改的进程诚实，也不替代产物来源验证。

### 临时样本对照

临时根中编译只调用 hostinfo.Process 的小程序，两份同版本构建只改变内部标记，分别独立计算文件 SHA-256。启动两个旧样本，一个立即取证，另一个等到同目录原子替换后才首次取证。替换后再启动新样本。每个进程读取两次并在进程内比较。断言使用完整 64 位十六进制值，表中仅列前缀。

| 情况 | 实测 |
| --- | --- |
| 替换前已取证的旧进程 | 两次均为旧摘要 e040d5d78714 |
| 替换后首次取证的旧进程 | 两次均未知，未误报新文件 |
| 替换后启动的新进程 | 新实例标识，两次均为新摘要 693d9c764b06 |
| 同字节不同文件对象 | 独立副本未通过对象绑定 |
| Darwin 无 cgo | 可构建，两次均未知 |

### 复验与遗留

```sh
go test -race -count=1 -v ./internal/hostinfo ./cmd/alex ./internal/server -run 'Test(DarwinImageBinding|ImageDigestDoesNotReopenReplacedPath|LocalDelivery|LocalObserverReadOnly|LocalPlatformEvidence|DeliveryIdentityUsesLiveSession)'
CGO_ENABLED=0 go test -count=1 ./internal/hostinfo
go fix -diff ./...
```

本机正例明确输出 matched kernel object and independent SHA-256。交接与只读观察用临时根、模拟响应和服务管理器验证。节点重连、日志、路由重载、累计计量、挂载续接及 P08 已授权后继专项通过。Darwin cgo 开关两种构建及 Linux/arm64 无 cgo 交叉构建通过，未在 Linux 运行。交叉构建时 Go 报告下载基线已有间接依赖 procfs v0.22.0，go.mod、go.sum 未变。格式、vet、lint 通过，go fix 退出 0 且双流为空，B01-1 保持。

未调用签名或安装命令，未访问真实安装目录和部署配置，未重试受拒测试。B01 全量门禁、B02 独立执行者和首次受控交接、B03 正式迁入仍未关闭。后续须在合法交付条件满足后，用可信产物核对真实 Hub 和 Node，缺少证明继续停止。
