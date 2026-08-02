# IPv6 Flow Transfer

这是一个透明的 IPv6 TCP/UDP 端口转发器，默认规则为：

```text
[IPv6]:8890  ->  127.0.0.1:7890
[IPv6]:8891  ->  127.0.0.1:7891
```

每条规则同时监听 IPv4 和 IPv6 的 TCP/UDP 端口，因此局域网 IPv4、局域网 IPv6 和公网 IPv6 入站连接都可以使用；数据会在入站连接（或 UDP 会话）和本机目标之间转发。它不会解析或改写应用层协议。

UDP 是原始 UDP 端口映射。如果本机目标是 SOCKS5 端口，SOCKS5 UDP Associate 仍需要客户端先完成 SOCKS5 UDP 协商；该程序不会自动把原始 UDP 数据包装成 SOCKS5 UDP 包。

## 运行

先确保本机的 `127.0.0.1:7890` 和 `127.0.0.1:7891` 已有服务监听，然后执行：

```bash
go run .
```

或构建后运行：

```bash
go build -o ipv6-flow-transfer .
./ipv6-flow-transfer
```

自定义地址：

```bash
./ipv6-flow-transfer \\
  -listen-0 '[::]:8890' -target-0 127.0.0.1:7890 \\
  -listen-1 '[::]:8891' -target-1 127.0.0.1:7891
```

按 `Ctrl-C` 或发送 `SIGTERM` 可优雅退出。若需要从公网 IPv6 访问，还需要在操作系统防火墙和云主机安全组中放行 TCP 8890、8891。由于这两个端口没有认证，请只在可信网络开放，或通过防火墙限制来源 IPv6 地址。

## 验证

```bash
go test ./...
go vet ./...
```

## macOS 开机自动启动

项目包含用户级 LaunchAgent 配置：

```text
launchd/com.kemi.ipv6-flow-transfer.plist
```

也可以使用一键脚本：

```bash
cd /Users/kemi/Documents/ipv6-flow-transfer-go
./install-launchagent.sh
```

卸载服务并取消自动启动：

```bash
cd /Users/kemi/Documents/ipv6-flow-transfer-go
./uninstall-launchagent.sh
```

两个脚本都必须以 `kemi` 用户运行，不要使用 `sudo`。安装脚本会自动完成测试、编译、安装 plist、停止旧版本、注册并启动服务；卸载脚本只停止服务并删除用户目录下已安装的 plist，不会删除项目源码或日志。

下面是完整的注册过程。当前配置按用户 `kemi` 的工作目录编写。

### 1. 编译可执行文件

在项目目录执行：

```bash
cd /Users/kemi/Documents/ipv6-flow-transfer-go
go test ./...
go build -o /Users/kemi/Documents/ipv6-flow-transfer-go/ipv6-flow-transfer .
chmod 755 /Users/kemi/Documents/ipv6-flow-transfer-go/ipv6-flow-transfer
```

LaunchAgent 直接运行编译后的二进制，不使用 `go run`，这样服务启动不依赖终端窗口和 Go 命令。

### 2. 准备 LaunchAgent 和日志目录

```bash
mkdir -p /Users/kemi/Library/LaunchAgents
mkdir -p /Users/kemi/Library/Logs/ipv6-flow-transfer
cp \
  /Users/kemi/Documents/ipv6-flow-transfer-go/launchd/com.kemi.ipv6-flow-transfer.plist \
  /Users/kemi/Library/LaunchAgents/com.kemi.ipv6-flow-transfer.plist
plutil -lint /Users/kemi/Library/LaunchAgents/com.kemi.ipv6-flow-transfer.plist
```

`plutil -lint` 输出 `OK` 后，说明 plist 的 XML 格式正确。

### 3. 注册并启动服务

先卸载旧版本（第一次执行时提示 `No such process` 可以忽略）：

```bash
launchctl bootout gui/$(id -u)/com.kemi.ipv6-flow-transfer 2>/dev/null || true
```

注册当前用户的 LaunchAgent：

```bash
launchctl bootstrap \
  gui/$(id -u) \
  /Users/kemi/Library/LaunchAgents/com.kemi.ipv6-flow-transfer.plist
```

查看服务状态：

```bash
launchctl print gui/$(id -u)/com.kemi.ipv6-flow-transfer
```

看到以下内容表示服务已运行：

```text
state = running
```

注册成功后，服务会监听：

```text
IPv4/IPv6 TCP/UDP 8890 -> 127.0.0.1:7890
IPv4/IPv6 TCP/UDP 8891 -> 127.0.0.1:7891
```

可以用以下命令确认端口：

```bash
lsof -nP -iTCP:8890 -iTCP:8891 -iUDP:8890 -iUDP:8891
```

### 4. 查看日志

服务标准输出和错误输出分别写入：

```text
/Users/kemi/Library/Logs/ipv6-flow-transfer/stdout.log
/Users/kemi/Library/Logs/ipv6-flow-transfer/stderr.log
```

实时查看日志：

```bash
tail -f /Users/kemi/Library/Logs/ipv6-flow-transfer/stdout.log
tail -f /Users/kemi/Library/Logs/ipv6-flow-transfer/stderr.log
```

### 5. 更新服务

修改 Go 代码后，需要重新编译并重新加载 plist：

```bash
cd /Users/kemi/Documents/ipv6-flow-transfer-go
go test ./...
go build -o /Users/kemi/Documents/ipv6-flow-transfer-go/ipv6-flow-transfer .
launchctl bootout gui/$(id -u)/com.kemi.ipv6-flow-transfer 2>/dev/null || true
launchctl bootstrap \
  gui/$(id -u) \
  /Users/kemi/Library/LaunchAgents/com.kemi.ipv6-flow-transfer.plist
```

### 6. 停止或取消自动启动

临时停止并取消当前注册：

```bash
launchctl bootout gui/$(id -u)/com.kemi.ipv6-flow-transfer
```

之后如果再次登录，服务不会自动启动，除非重新执行 `launchctl bootstrap`。

### 7. 配置说明

plist 中的关键配置如下：

- `RunAtLoad`：用户登录后自动启动。
- `KeepAlive`：程序异常退出后自动重启。
- `ThrottleInterval`：限制快速崩溃重启的频率。
- `WorkingDirectory`：程序的工作目录。
- `StandardOutPath` 和 `StandardErrorPath`：日志文件位置。

这是用户级 `LaunchAgent`，因此服务会在 macOS 启动并登录 `kemi` 用户后运行，不需要 root 权限。若需要在登录前、系统启动阶段运行，则需要改成系统级 `LaunchDaemon`，并放置到 `/Library/LaunchDaemons`，这属于另一套配置流程。
