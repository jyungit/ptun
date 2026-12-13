# ptun

Windows x64 点对点 TCP 隧道。两端用 FRP STCP 交换连接地址，多个本地 TCP 端口共享一组 QUIC 连接。参见 [使用说明](docs/README.md)、[主界面](docs/ptun-preview.png) 和 [设置](docs/ptun-settings.png)。

## 目录

| 路径 | 内容 |
| --- | --- |
| `app/` | Go 程序、原生窗口与托盘、隧道和 Go 测试 |
| `app/web/` | 编译到程序中的 HTML、CSS、JavaScript、图标与应用清单 |
| `docs/` | 打包用的说明、FRP 许可证和界面预览 |
| `tests/ui/` | 使用示例数据的界面交互测试 |
| `.tools/` | 本机 Go 工具链和 FRP 0.71.0 可执行文件，已忽略 |
| `dist/` | 构建和测试输出，已忽略 |

## 构建

在项目根目录用 PowerShell 7 执行以下命令。

```powershell
.\build.ps1
```

输出程序为 `dist\ptun\ptun.exe`，分发包为 `dist\ptun-win64.zip`。构建脚本优先使用 `.tools\go\bin\go.exe`，也支持系统 PATH 中的 Go 1.26.12。图标资源工具 rsrc 的版本已固定在 Go 模块中。默认使用 `.tools\frp\frpc.exe`，也可以传入 `-Frpc` 指定 FRP 0.71.0 客户端。

## 验证

本机可以直接使用项目内的 Go 工具链。

```powershell
$go = '.\.tools\go\bin\go.exe'
& $go vet ./...
& $go test ./...
```

完整联调还需要 WebView2、Windows 桌面会话和 `.tools\frp` 下的 frpc.exe 与 frps.exe。先构建一次以生成 Windows 图标资源。以下命令使用本地回环地址和临时测试配置。

```powershell
& $go test -c -o .tools/frp/ptun.test.exe ./app
$env:FAST_PROXY_FRP_TEST = '1'
$env:PTUN_WEBVIEW_TEST = '1'
$env:PTUN_TEST_HOST = ''
.\.tools\frp\ptun.test.exe -test.v -test.timeout=145s
```

如需使用授权的 FRP 服务器验证地址交换，可在当前终端临时设置 `PTUN_TEST_HOST` 和 `PTUN_TEST_TOKEN`，再单独运行 `.\.tools\frp\ptun.test.exe -test.run=^TestDesktopTunnel$`。该测试使用服务器的 7001 端口，业务数据在本机回环传输。

界面交互测试使用 Node.js 和本机 Chrome，截图写入 `dist/ui-tests/`。

```powershell
npm ci --prefix tests/ui
node tests/ui/view.cjs
```
