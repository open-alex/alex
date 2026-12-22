# 发布 Alex 3 的新版本

`scripts/release.py` 更换一台 macOS 设备上的 Hub 和本机 Node。默认只检查和试装，加 `apply` 才切换。从 Alex 2 迁移见[升级步骤](upgrade.md)。

## 准备登记文件

把 `scripts/release.example.json` 复制到仓库外，填本机的真实位置。这个文件不进 Git，凭据也不要写在里面。

| 字段 | 填什么 |
| --- | --- |
| `program` | 服务实际启动的 alex 程序，不能是链接 |
| `home` | Hub 的数据目录 |
| `url` | Hub 的回环地址 |
| `records` | 存放发布记录和旧数据的私人目录 |
| `launch_agents`、`services` | plist 所在目录和服务名，按启动顺序写，Hub 在前。文件名须是“服务名.plist” |
| `devices` | 换完必须连回来的设备。会休眠的笔记本不要写，否则它一合盖就会触发退回 |
| `wait_seconds` | 换完最少等多久。试装用时的 4 倍更长时，按试装的算 |

## 试装

先用 `ALEX_KEEP_TEST_BUILD=1 make regression` 得到证据目录，里面有候选程序。

```sh
python3 scripts/release.py --site SITE.json --evidence EVIDENCE_DIR
```

它核对回归结果、提交号和 SHA-256，并确认候选提交包含正式站现在的提交。随后用新程序备份正式库，只读，不改动它；新程序再在临时目录里打开这份副本，在随机回环端口启动一次。副本不带恢复密钥，不连飞书和设备，用完即删。

结果会写明从哪版到哪版、改不改数据库、预计停多久。启动用时、主要表行数和库版本记在 `records` 下的 `record.json`。

## 切换

```sh
python3 scripts/release.py --site SITE.json --evidence EVIDENCE_DIR apply
```

它重新试装一遍，再停服务、留下停站后的原始数据库、换程序、启动，等提交号、设备和飞书都恢复。以下情况不会切换，这次的备份和候选程序也随即删掉：

- 还有事情在跑、排队或等审批，或登记的设备不在线。
- 这次会改数据库，又有定时马上要跑。退回旧数据会让它再跑一次。
- 命令是从正式站自己的对话里发起的。停服务会把它一起停掉。

其他设备不在这次更换范围内，要各自更新。换完后打开「节点」页核对：Alex 和每台设备都写着版本和提交号，不同的会标出来。用 `make build-releases` 生成设备要装的程序，它们带提交号。没有更新的设备照常工作。只有 3.0.0 前后的旧程序听不懂扫描仓库、查找技能和连接这些后加的请求，会提示要更新。

## 坏了怎么退

新版起不来或设备没有连回来时，脚本自动退回。换完以后才发现不对，用 `rollback` 退回最近一次切换：

```sh
python3 scripts/release.py --site SITE.json rollback
```

数据库结构没变就只换回程序，期间的新内容都在。结构变了就连同停站时的原始数据库一起换回，期间写入的内容留在记录目录的 `set-aside-*`，不自动放回。所以改过库的版本要尽早决定退不退。

脚本中途被杀，或提示“退回没有完成”时，正式站可能停着。运行 `recover`，它会接着换完或退回，可以重复执行：

```sh
python3 scripts/release.py --site SITE.json recover
```

不要用 `alex hub restore` 退回版本，它会停掉全部定时。退回只涉及程序和 `alex.db`，知识文件、个人档案和设备端的执行记录不会倒回去；切换前的知识和档案在记录目录的 `before.zip` 里。

确认新版没问题后，记录目录里那一次的文件夹可以整个删除，里面有私人数据。
