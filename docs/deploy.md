# 部署 Alex

## 初始化

数据默认放在 `~/.alex`，可用 `ALEX_HOME` 指定别的目录。先从回环端口访问，确认 `/healthz`、页面版本、总台和对话正常。

```sh
./bin/alex hub init
./bin/alex hub serve --local-node=false
```

## 用域名访问

私有站点在受控反向代理后终止 TLS，示例地址使用保留的文档地址。代理须保留 Host，覆盖来源协议为 HTTPS，允许 WebSocket 升级，并停用事件流缓冲。

```sh
./bin/alex hub serve --addr 127.0.0.1:9740,192.0.2.20:9740 --local-node=false \
  --owner-origin https://alex.example.org --trusted-proxy 192.0.2.10/32
```

## 接入设备

在网页「设备」点「配对设备」，把给出的命令拿到那台设备上运行。它换到这台设备自己的凭据，装成后台服务，确认连上总台以后才报成功：

```sh
ALEX_PAIR_TOKEN='alex_pair_…' alex node install --node-id workstation --name workstation \
  --hub-url https://alex.example.org --allow-update
```

| 那台设备 | 用什么 | 关掉终端 | 退出登录 | 重启机器 |
| --- | --- | --- | --- | --- |
| Linux，有 systemd | 用户单元 `alex-node-….service` | 照常 | 开了 linger 才照常 | 开了 linger 就自动起来 |
| macOS | LaunchAgent `io.github.open-alex.node.…` | 照常 | 停 | 登录桌面后自动起来 |
| 容器、部分 WSL 等没有服务管理器的 | Alex 自带的守护进程，日志在设备目录的 `node.log` | 照常 | 一般照常 | **不会自己起来**，要再运行一次 `alex node install` |

- **linger。** 命令会试着为当前用户打开，打不开就写明要你自己运行的那一条 `sudo loginctl enable-linger …`。它不会自己 sudo，也不会问密码。
- **凭据。** 配对令牌只从环境变量 `ALEX_PAIR_TOKEN` 读，写成参数会被拒绝。服务文件、日志和进程参数里都没有令牌，服务用设备目录里保存的凭据启动。终端里的 `ANTHROPIC_API_KEY` 这类变量也不写进服务文件，命令会列出名字，执行器要用就写进它自己的设置。
- **重复运行。** 已经装好并连着的不会动它。参数、`PATH` 或程序换了，就按新的重启服务。没带 `--allow-update`、`--harnesses`、`--labels` 时沿用上次的，第一次装不带 `--allow-update` 就是关。
- **原来在终端里跑的。** 在那台设备上运行 `alex node install`，它停下前台那个进程，用同一份凭据接管，不用重新配对。有任务在跑时先不动，加 `--now` 才打断。已经由你自己写的服务管着的，只说明是哪个服务，不去改它。
- **看情况和卸载。** `alex node status` 写明在不在跑、连没连上、由什么管着、日志在哪。`alex node uninstall` 停下并删掉服务，留着凭据和记录。

只想临时跑一下，用 `alex node up` 前台运行，关掉终端就断开。同一台设备同时只能跑一个。

`--allow-update` 允许你在网页上确认后，由总台把这台设备上的 `alex` 换成总台的那一版，见[发布](release.md)。只在信任这个总台时打开。

不要把明文凭据放入脚本、进程参数或 Git。

### 从网页重启节点

在「设备」点「重启节点」，只有本人的网页能点。节点干净退出后在原进程号上换一个新进程，配对、设置和参数不变。

- **忙的时候** 和忙时升级同一套：先列清会打断哪几件、哪几件重启后自动接着做，确认后才打断。等批准的不会变成同意，不能保证还会再问的先挡住。项目检查和提交、撤回改动、替别人回答时设备会拒绝。
- **离线的时候** 总台够不着它，页面给出要在那台设备上运行的命令。
- **旧程序** 不认重启指令，页面写明要先升级。

以后换新版本见[发布](release.md)，换电脑见[备份与换机](backup.md)。
