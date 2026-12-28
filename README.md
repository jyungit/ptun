# ptun

适用于 Windows x64 和 Ubuntu 24.04+ x86_64 的点对点 TCP 隧道。两端用 FRP STCP 交换连接地址，多个本地 TCP 端口共享一组 QUIC 连接。参见 [使用说明](docs/README.md)、[主界面](docs/ptun-preview.png)、[添加映射端口](docs/ptun-services.png) 和 [设置](docs/ptun-settings.png)。

两端使用 v0.2.0 或更高版本，直连后在 A 端点击 **直连测速**，可以按线路数比较下载和上传速度，无需配置 TCP 服务或映射。详见[测速口径](docs/README.md#直连测速)。

Ubuntu 解压后在终端执行 `./ptun`，打开打印的本机地址。无桌面环境可使用 [SSH 本地转发](docs/README.md#ubuntu-启动)。

Windows 双击 **ptun.exe** 会在默认浏览器打开管理页。关闭标签页后隧道继续运行，单击托盘图标或再次运行程序即可重新打开。右键托盘图标可退出程序。

Windows B 端开始共享后，如果一直显示「正在直连」，点击 **检查防火墙**。确认程序、网卡、网络类型和 UDP 端口后，可以在管理页申请放行。详见[检查 Windows 防火墙](docs/README.md#检查-windows-防火墙)。

在 A 端填好 FRP 配置并粘贴配对码后，打开 **添加映射端口** 即可选择 B 端已启用的服务。弹窗每次打开时获取一次列表。选择服务会自动填入名称和端口，本地端口可以调整。隧道运行期间也能添加新映射。

A 端的映射默认仅本机可用。需要其他设备访问时，为对应映射打开 **允许局域网访问**（命令行使用 `-allow-lan`）。这会监听所有 IPv4 网卡，请用防火墙将该 TCP 端口限制在可信网段。

管理页显示每路 QUIC 的延迟和健康状态，平均延迟只统计健康连接。A 端为新会话并行检查可用线路，跳过超时或忙碌的线路。连续三次心跳超时后，ptun 会自动重建失效连接。

点击端口旁的 **N 个会话**，可查看当前 TCP 连接的来源、本机进程、建立耗时、收发速度和所用 QUIC 线路。详情每秒刷新，支持排序与单条断开。参见[会话详情](docs/README.md#会话详情)。

## 为什么做 ptun

最初，我想从家里的电脑访问工作室的服务。两边都没有公网 IPv4，家里也没有 IPv6。通过 [frp](https://github.com/fatedier/frp) 中继可以连通，但传输速度受限于中继服务器的带宽。我试过官方的 XTCP，在这两条宽带之间始终没能建立直连。

于是我尝试把地址交换和数据传输分开。ptun 调用原版 `frpc`，通过 STCP 交换直连地址。共享端尝试向路由器申请 NAT-PMP 端口映射，再用同一个 UDP 套接字通过 STUN 获取外部地址。访问端拿到地址后，直接向共享端建立 QUIC 连接，业务数据不经过中继服务器。

这套方式在我家和工作室之间成功连通了。后来，我把它做成了一个通用的多端口 TCP 隧道。能否直连仍取决于两端的 NAT 类型、路由器和防火墙配置，ptun 不会在直连失败时自动回退到中继。

## 直连是如何实现的

核心思路是把「找到对端」和「承载数据」拆成两条通道：前者走一条必定连通但较慢的信令通道，后者走直连。

1. **B 固定一个 UDP 入口**（默认 45173）。先向路由器网关申请 NAT-PMP 端口映射（120 秒租约，自动续租），再从同一个 UDP 套接字向多个公共 STUN 服务器查询，读取公网映射地址。映射、探测和 QUIC 监听共用这一个套接字，因此 STUN 探出的公网地址就是 QUIC 数据的入口，端口固定可预期。
2. **frp 只做信令。** STCP 的代理名和密钥都从配对码派生，两端只需向外连接，这条通道必定连通。B 把探测到的公网地址经它推送给 A；通道内再套一层用配对码证书做的双向 TLS，frps 只转发密文。
3. **A 用 QUIC 直连 B。** A 拿到地址后向 B 的公网地址建立 QUIC 连接（默认 4 路，可配 1–8，断线自动重连），各端口映射以 QUIC 流的形式共享这组连接。QUIC 握手同样校验 A 端的证书，B 在承载数据前即可确认对端身份。

直连只需要 B 一端可被触达：A 始终单向外拨，不做 STUN 也不打洞。XTCP 依赖双向打洞，任一端为多出口、endpoint-dependent 的 NAT 即失败；ptun 则不受 A 端出口 IP 漂移的影响，可达性难题只剩 B 一端，由 NAT-PMP 固定端口、多路 STUN 候选轮换和持续重试兜底。业务数据全程不经过 frps，速度不再受中继带宽限制。

## 目录

| 路径 | 内容 |
| --- | --- |
| `app/` | Go 程序、本机管理服务与托盘、隧道和 Go 测试 |
| `app/web/` | 内嵌的 HTML、CSS、原生 JavaScript、图标与应用清单 |
| `docs/` | 打包用的说明、FRP 许可证和界面预览 |
| `tests/ui/` | Chrome 交互及本机服务联调测试 |
| `.tools/` | 本机 Go 工具链和 FRP 0.71.0 可执行文件，已忽略 |
| `dist/` | 构建和测试输出，已忽略 |

## 构建

在项目根目录用 PowerShell 7 执行以下命令。Go 会直接嵌入管理页面，构建和运行都不需要 Node.js。

```powershell
.\build.ps1
```

在 Windows PowerShell 7.4+ 下运行 `.\build.ps1 -WithLinux` 可同时生成 `dist/ptun-v<版本号>-linux-amd64.tar.gz`，含可执行的 ptun 和 frpc。首次构建自动下载并核验官方 FRP 0.71.0 Linux amd64 包，也可事先将压缩包放在 `.tools/frp-linux.tar.gz`。在 Ubuntu 本机开发可用 Go 1.26.12 运行 `go test ./...`、`go build -o ptun ./app`，运行时将对应平台的 frpc 放到 ptun 旁。

Windows 输出程序为 `dist\ptun\ptun.exe`，版本号由 `app/VERSION` 统一管理。构建脚本生成 `dist\ptun-v<版本号>-win64.zip` 并保留 `dist\ptun-win64.zip`。构建脚本优先使用 `.tools\go\bin\go.exe`，也支持系统 PATH 中的 Go 1.26.12。图标资源工具 rsrc 的版本已固定在 Go 模块中。默认使用 `.tools\frp\frpc.exe`，也可以传入 `-Frpc` 指定 FRP 0.71.0 客户端。

## 验证

修改 `app/web/` 后重新编译 Go 程序即可。

```powershell
$go = '.\.tools\go\bin\go.exe'
& $go vet ./...
& $go test ./...
```

完整联调还需要 Node.js、Chrome、Windows 桌面会话和 `.tools\frp` 下的 frpc.exe 与 frps.exe。先构建一次以生成 Windows 图标资源。以下命令使用临时配置。局域网测试会短暂在所有 IPv4 网卡上开放随机 TCP 端口，使用本机私网地址验证转发，其余测试连接使用本地回环地址。

```powershell
& $go test -c -o .tools/frp/ptun.test.exe ./app
$env:FAST_PROXY_FRP_TEST = '1'
npm ci --prefix tests/ui
$env:PTUN_TRAY_TEST = '1'
$env:PTUN_BROWSER_TEST = '1'
$env:PTUN_TEST_HOST = ''
.\.tools\frp\ptun.test.exe '-test.v' '-test.timeout=145s'
```

如需使用授权的 FRP 服务器验证地址交换，可在当前终端临时设置 `PTUN_TEST_HOST` 和 `PTUN_TEST_TOKEN`，再单独运行 `.\.tools\frp\ptun.test.exe '-test.run=^TestDesktopTunnel$'`。该测试使用服务器的 7001 端口，业务数据在本机回环传输。

单独测试界面时使用模拟数据、Node.js 和本机 Chrome，截图写入 `dist/ui-tests/`。

```powershell
npm ci --prefix tests/ui
node tests/ui/view.cjs
```
