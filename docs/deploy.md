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

在网页「设备」获取一次性配对指令，拿到这台设备自己的凭据后启动：

```sh
./bin/alex node up --name workstation --hub-url https://alex.example.org
```

不要把明文凭据放入脚本、进程参数或 Git。

以后换新版本见[发布](release.md)，换电脑见[备份与换机](backup.md)。
