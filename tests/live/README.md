# 真实命令行验收

用你说过的六句话、一次同意和一次拒绝，加六个取样问题，考一遍真实的 Codex 和 Claude。每个版本跑一次，和上一次并排看。

实例是一次性的：临时目录、回环端口、本地飞书模拟端，跑完就删。不碰正在用的 Alex，也不连真实飞书。

## 怎么跑

先用替身走一遍，不花额度，两家一分多钟：

```
node tests/live/run.mjs --stand-in
```

跑真实命令行，开关和轮数上限都要写，少一个就只报价、不启动：

```
ALEX_LIVE_CLI=1 LIVE_TURNS=30 node tests/live/run.mjs
```

- 只跑一家：末尾加 `codex` 或 `claude`，上限写 15。
- 只跑几项：末尾加名字，比如 `claude allow` 只考同意和拒绝，2 轮。名字写错会列出全部。
- 只看成绩：`node tests/live/run.mjs last`。
- 「现在在做什么」「停一下」要靠分类器听懂。写明地址和模型才考，没写就记没跑：`LIVE_CLASSIFIER="http://127.0.0.1:9746/v1/systemone nemotron-decision-8b"`。没写时，替身那一遍用假的判断服务。
- 不写模型，就用这家命令行自己设的默认模型，那不一定是这家的模型。要指定就写 `LIVE_MODEL=claude-sonnet-5-6`，只对 `run.mjs` 后面写明的那一家用。
- 默认从当前提交现编一份。要考已有的程序，加 `UX_BIN=<alex 程序>`。
- 权限询问默认挂 120 秒再同意，用 `LIVE_HOLD=<秒>` 改，只写数字。Claude 等工具默认最多半小时，要考 Alex 有没有把它放宽，写 `LIVE_HOLD=2100`。
- 中途按 Ctrl+C 会收掉实例和命令行，已有的成绩照样保存。

改了这套脚本，跑 `UX_BIN=<alex 程序> node --test tests/live/`，全程用替身。

## 花什么

- 每家最多 15 轮，两家 30 轮，花的是你本人的订阅额度。上限按实际启动的轮数算，Alex 自己多开的也算在内。到了就停。
- 用当前 `HOME` 里的登录，代理、证书和登录用的环境变量也带上，所以你的全局说明和钩子会生效，这些对话也会留在命令行自己的历史里。内容都是编的。
- 考六句话时两家都用「自动」档，和平常用的一样；考同意和拒绝时用「询问」档。工作目录是空的临时目录。

## 结果怎么看

| 写着 | 意思 |
| --- | --- |
| 通过、没过 | 六句话、同意和拒绝的结果。看文件还在不在写、有没有出现、这一轮自己答了什么，不看界面怎么说。Alex 起不来都算没过 |
| 拿到、没拿到 | 取样的结果。额度、登录、超时和认不出来的报错都写没拿到，后面附原文。替身跑的一律写没拿到。用量不再是 Alex 认定的累计时也写没拿到，后面写「口径变了」 |
| 没跑 | 到了上限、手动停了、前面的场景没跑完、Alex 起不来没法取样，或这台设备没装 |
| 不适用 | 这家没有这种用法 |

这几项全部通过，退出码是 0，否则是 1。没给开关或上限、参数写错是 2，手动停是 130。

「报错后继续」用强杀命令行来模拟出错，真实的服务端 503 没法随时造出来。

成绩在 `.alex-test/live/<版本>-<提交>-<时间>/`，替身的目录带 `-stand-in`，不和真实的混着比：

- `result.json`：每一项的结果和原因。
- `<命令行>-<取样项>.ndjson`：去掉了路径、会话编号和邮箱的报文。人看过一遍，再放进 `tests/fixtures/replay/`。
- `raw/`：没有脱敏的原始输入输出，不要提交，也不要发给别人。

## 同一批题，经 Alex 跑会不会更差（bench.mjs）

一个问题：同一个模型、同一道题，经 Alex 派发，会不会比直接用命令行跑得差。每题两边各跑一遍，并排看。

这是小样本配对比较，只够发现「套壳把它跑坏了」（权限被卡、题面被改、会话接不上、超时），**不是官方成绩**，也不能拿去和公开榜单比。没跑成的写「没跑」，不算「没过」。

### 题从哪来

[Aider-AI/polyglot-benchmark](https://github.com/Aider-AI/polyglot-benchmark) 固定在 `7e0611e77b54e2dea774cdc0aa00cf9f7ed6144f`，下到 `~/.cache/alex-bench/polyglot-<提交>/`，不进 Git，每次都核对提交号。题目来自 Exercism 的各语言仓库（Go 和 Python 两个上游仓库是 MIT），polyglot 这个仓库自己没写许可证文件，只在 README 里说按 Exercism 的开源许可使用，并要求署名 Exercism。目录是 `<语言>/exercises/practice/<题名>/`，里面有 `.docs`（题面）、`.meta`（例子答案和配置）、`<题名>.<后缀>`（要改的文件）和 `<题名>_test.<后缀>`（测试）。

下下来的内容按不可信数据对待：放在单独的缓存目录，脚本只读它的文本，不在里面跑它自带的任何程序；唯一会执行的就是它的测试（`go test ./...` 或 `python3 -m unittest`），而且在断网的沙箱里跑。测试用 `python3 -s -E` 而不是 `-I`：`-I` 会把题目所在目录从 `sys.path` 里拿掉，测试就 import 不到答案了，所以只去掉用户站点目录和环境变量这两样。

选 Go 和 Python 各 4 题，两种语言的测试都不用额外装包。规则写死、可复查：按题名的 SHA-256 升序取前 4；某题「标准答案能过、空实现不能过」核不过就顺延，换掉谁、为什么，都写在 `bench-cases.json` 里。重算一次（会覆盖那个文件）：

```
node tests/live/bench.mjs pick
```

### 题面和测试怎么处理

题面照 aider 官方 `benchmark/benchmark.py` 的拼法：`introduction.md` + `instructions.md` + `instructions.append.md` + 它那段收尾（改哪几个文件、别改函数名、只用标准库），再加一句「不许改测试，打分前会覆盖回原件」。两边拿到的题面逐字相同。

- 例子答案（`.meta/`）在复制出副本之后就删掉，两边都看不到。
- 测试文件照 aider 的做法留在副本里（aider 只是不把它放进对话，并不从磁盘上删），打分前用原件覆盖回去。模型动过测试会被记下来，写在结果里。

### 怎么跑

先用替身走一遍，不花额度：

```
node tests/live/bench.mjs --stand-in
```

真跑，开关、轮数上限、模型和 effort 四样都要写，少一样就只报价、不启动：

```
ALEX_LIVE_CLI=1 LIVE_TURNS=40 BENCH_MODEL=codex=<模型>,claude=<模型> BENCH_EFFORT=low node tests/live/bench.mjs
```

- 只跑一家：末尾加 `codex` 或 `claude`，`BENCH_MODEL` 写一个值就行。
- 只跑几道题：末尾加题名，比如 `beer-song` 或 `python/pov`。
- 断点续跑：同一个版本的成绩攒在同一个目录，已经有结果的题不再花额度，直接重跑同一条命令即可。
- 每题每边的时间上限默认 900 秒，用 `BENCH_LIMIT=<秒>` 改。到点就停，记「超时」。
- 只看上次成绩：`node tests/live/bench.mjs last`。
- 默认从当前提交现编一份 Alex。要考已有的程序，加 `UX_BIN=<alex 程序>`。

### 花什么

每题两边各至少一轮：8 题两边就是每家 16 轮，两家 32 轮，Alex 自己多开的也算在内，到上限就停。花的是你本人的订阅额度。打分那一步不花额度（只跑测试，还断着网）。

按每题每边 900 秒的上限算，一家最久约 4 小时；替身走完全套 8 题两家约两分钟。

### 两边的参数对得上吗

| | 直接 | 经 Alex |
| --- | --- | --- |
| 模型、effort | 命令行参数显式写 | `chat/send` 里显式写，同一个值 |
| 工作目录 | 这道题的副本 | 另一份副本，`cwd` 和 `scope_roots` 都指它 |
| 权限 | claude `--permission-mode auto`；codex `-s workspace-write` | `permission_mode=auto`，Alex 翻译成同一组，codex 另外由它自己审越界的步骤 |
| 题面 | 逐字相同 | 逐字相同；Alex 另外加自己的系统提示词和账本 |
| 轮数、用量 | 从命令行自己打的报文里取 | 同样从命令行报文里取，不读 Alex 的库 |

还对不齐的地方，看结果时要记着：

- codex 这边，直接跑是 `codex exec`（不会问人，沙箱拒了就拒了），经 Alex 是 `app-server` + `approvalPolicy=on-request`（会问人）。脚本收到审批一律同意，并记下「插手几次」。claude 也一样：直接跑的 `-p` 没人可问，要批准的命令直接被拒；经 Alex 会来问，脚本同意后照做。插手过的题，两边不是同一个条件。
- 用量字段名两家不同（`cached_input_tokens` / `cachedInputTokens` / `cache_read_input_tokens`），口径都按输入、缓存、输出三项对齐；codex 报的是累计值，claude 是一轮一条，脚本按各自的口径折算。
- codex 的 effort，直接跑是 `-c model_reasoning_effort=`，经 Alex 是 app-server 的 `effort` 参数，落点应当一样，但不是同一个入口。
- 「轮数」数的是发给命令行的轮次，不是模型内部的工具循环。

### 结果怎么看

成绩在 `.alex-test/bench/<版本>-<提交>/`，替身的目录带 `-stand-in`：

- `result.json`：每题每边的过没过、用时、轮数、输入/缓存/输出 token、插手次数、改了哪些文件、有没有动测试、结束原因、测试输出末尾几行。
- `<语言>-<题名>.prompt.txt`：发出去的题面原文。
- `<命令行>-<哪一边>-<语言>-<题名>-<文件>`：模型改出来的文件。
- `raw/`：命令行的原始报文，不要提交。

改了这套脚本，跑 `UX_BIN=<alex 程序> node --test tests/live/`，全程用替身。

# 说的话听没听对（words.mjs）

九句话各说一遍，看真实的 Codex 和 Claude 该调 Alex 工具的调了没有，不该登记的有没有乱登记：「这件事负责到底……」「等 2 分钟后再继续」「新建一个项目叫蓝鲸」「提醒我明天早上9点交周报」「以后每天早上8点看看这个目录有没有新文件，有的话告诉我」「现在在忙什么」「这个任务做完了吗」「把重试间隔改成等 3 秒」「写个进度条组件」。

```
node tests/live/words.mjs --stand-in                       # 替身照着演，九句都该过，只证明脚本走得通
ALEX_LIVE_CLI=1 LIVE_TURNS=20 node tests/live/words.mjs    # 每家 10 轮，花你本人的订阅额度
```

- 只跑一家：末尾加 `codex` 或 `claude`，上限写 10。只跑几句：写 `goal` `wait` `project` `remind` `daily` `busy` `done` `retry` `bar` 里的几个。
- `--no-wake`：登记等待之后就取消，省掉到点接着做的那一轮。
- 停下来要审批的一律不批，成绩里写着它要批什么。
- 权限用「可改文件」，不是完全放开。碰到额度或登录提示就停，后面的写没跑。
- 成绩在 `.alex-test/live-words/<版本>-<提交>-<时间>/result.json`，每句写着调了哪些工具、本人看到的回执和它的回答。

# 两台设备验收

一个 Hub 接两台设备，考派到哪台、停不停得住、断电断网合盖之后怎么说。活是真的脚本，谁跑了、跑了几次，看它在那台机器上留下的记录和进程。

```
node tests/live/devices.mjs                      # 两台都在本机，用替身，约 12 分钟
node tests/live/devices.mjs mbp                  # 第二台换成 MacBook Pro
node tests/live/devices.mjs mbp stop power       # 只跑几步，写步骤名或里面某一项的名字，写错会列出全部
ALEX_LIVE_CLI=1 LIVE_TURNS=4 node tests/live/devices.mjs mbp real
```

- 第二台用 `ssh macbook` 连，换名字加 `ALEX_MBP_HOST=<名字>`。那边要有 node。程序放在它的 `/tmp/alex-devices.*`，经 SSH 隧道连回来，跑完就删，不碰它正在用的 Alex。
- `real` 是真实的 Codex 和 Claude 在两台各跑 1 轮，共 4 轮，花你本人的订阅额度。
- `UX_BIN` 换要考的程序，`UX_PEER_BIN` 给第二台另一个版本，用来考 `versions`。
- 断电是强杀第二台上的设备程序和它跑的活，断网是掐掉连接，合盖是把进程冻住。前两种 Hub 当场就知道连接没了。真的断电、拔网线和合盖时对面只是没声音，Hub 要 90 秒没收到东西才算它离线，这条路由「合盖睡眠」那一项考。
- 飞书模拟端只收得到最后的文字，收不到卡片，审批卡片这里不考。它也证明不了说话的是你本人，所以在飞书里点名设备这一项记没跑。
- 第二台叫 `macbook-pro`，别名是 `mbp`，带标签 `display=yes`。说话点名设备和项目要靠分类器听懂，用法和上面的 `LIVE_CLASSIFIER` 一样。

成绩在 `.alex-test/devices/<版本>-<提交>-<时间>/`，会和上一次同样跑法的结果比。写着【不对】的就是没过的原因。`raw/` 里是两台的原始日志，不要提交。
