# 接一个消息来源

「消息」页、整理、提醒和加密存档都只有一套，和消息从哪个应用来没有关系。接一个新的应用，只要写一个**来源**：一个在你设备上运行的程序，登录那个应用，把收到的消息按下面的格式交给 Alex。不用改 Alex，也不用写页面。

能直接跑的最小例子是 [`plugins/messages-example/source.py`](../plugins/messages-example/source.py)，只用 Python 标准库，从一个文件里逐行读消息。飞书的来源是 [`plugins/larkagentx/source.py`](../plugins/larkagentx/source.py)。

## 登记

在运行 Node 的设备上，往节点目录（权限 `0700`，与 `connectors.json` 同级）的 `feishu-sources.json` 里加一项。文件名是早先起的，各个应用的来源都登记在这里。

```json
[{"Name":"team","Provider":"messages","Socket":"team.sock","Chats":[],"Exclude":[]}]
```

- `Chats` 为空表示全部会话，`Exclude` 优先。来源要照这个范围过滤，Alex 会再查一遍，超出的整批不收。
- 来源在同一目录创建 `Socket` 写的 Unix 套接字，权限 `0600`。

然后在「设置 → 飞书 → 你的飞书账号」点「加一个来源」，核对账号和范围后确认。确认之前来源不会被要求交出任何消息。

## 怎么说话

Alex 每次新开一条连接，一行一个 JSON。先问身份，再问一件事，然后断开。

**1. 身份**

```json
→ {"Op":"manifest","Protocol":"alex.messages.v1"}
← {"Protocol":"alex.messages.v1","Name":"team","Tenant":"acme","Account":"me","Chats":[],"Exclude":[],
   "App":{"ID":"slack","Name":"Slack","Open":"https://example.com/c/{chat}","Marks":["to_me","private"]}}
```

| 字段 | 说明 |
|---|---|
| `Tenant`、`Account` | 登录的是谁。确认以后变了，Alex 就停止接收 |
| `App.ID`、`App.Name` | 应用的标识（小写字母开头，可含数字、`-`、`_`）和页面上显示的名字 |
| `App.Open` | 可以不写。打开一个会话的网址，必须是 `https`，`{chat}` 处填会话编号，只能写一次，不能写在域名里 |
| `App.Marks` | 能标出哪些：`to_me` 是点名 @ 到本人，`private` 是只发给本人。**标不出的就别写**，页面上不会给出那一项，也不会让模型去猜 |

`App` 不在本人确认的范围里，改名字或网址不用重新确认。

**2. 新消息**

```json
→ {"Op":"events_next","Cursor":""}
← {"Epoch":"b41f","Start":0,"Head":0,"Items":[],"Gap":false}
→ {"Op":"events_next","Cursor":"b41f.0"}
← {"Epoch":"b41f","Start":0,"Head":1,"Gap":false,"Items":[{"ID":"1","Chat":"c1","Sender":"u1","SenderType":"user","At":1767400000000,
   "Text":"在吗","Thread":"","Parent":"","App":"","ToMe":true,"Private":false}]}
```

- `Epoch` 是这次运行的编号，不含 `.`。进度是 `Epoch.序号`，由 Alex 保存。空进度表示刚确认，从这时开始，`Items` 必须为空。
- 一次最多 32 条，`Text` 最多 32 KB。同一个进度再问，要给同样的答案。
- 来源重新启动后换一个 `Epoch`，从 0 开始。Alex 会记下可能漏了一段，然后接着收。自己知道漏了，就把 `Gap` 写成 `true`。
- `SenderType`：真人写 `user`，认不出或是机器人写 `unknown`，本人写 `self`。`ToMe` 不含 @所有人。`Parent` 是它引用的那条的 `ID`，本人引用着回了，那件事就会自动消失。

**3. 名字**

```json
→ {"Op":"names","Chats":["c1"],"People":["u1"]}
← {"Chats":{"c1":{"Name":"发布群","Open":"C024","Direct":false}},"People":{"u1":"小周"},"Kinds":{"u1":"user"},"Mail":{},"Apps":{}}
```

只回问到的。`Open` 是填进 `App.Open` 的会话编号。`Kinds` 可写 `user`、`bot`、`agent`、`other`，私聊里 `bot` 和 `agent` 发的不整理。

## 边界

- 来源只读。Alex 不会让它发消息、标已读或执行任何动作。
- 凭据留在设备上，不要写进登记文件、日志或回答里。
- 每个来源单独加密、单独授权、单独设置关注什么。一个断开或暂停，不影响别的。
- 现在只适合聊天类应用。邮件没有群和 @，不要硬套。
