<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="internal/management/web/logo-light.svg">
    <img src="internal/management/web/logo.svg" width="96" height="96" alt="tinyrill">
  </picture>
</p>

<h1 align="center">tinyrill</h1>

<p align="center">同时连接多个 VPN，按域名、网段或端口选择连接。</p>

<p align="center">
  <strong>简体中文</strong> · <a href="README_en.md">English</a>
</p>

<p align="center">
  <a href="https://github.com/WhiteGreeny/tinyrill/releases"><img alt="GitHub Releases" src="https://img.shields.io/badge/GitHub-Releases-202124?logo=github"></a>
  <a href="LICENSE"><img alt="AGPL-3.0" src="https://img.shields.io/badge/License-AGPL--3.0-357767"></a>
  <a href="https://github.com/WhiteGreeny/tinyrill/actions/workflows/build.yml"><img alt="构建与测试" src="https://github.com/WhiteGreeny/tinyrill/actions/workflows/build.yml/badge.svg"></a>
</p>

<p align="center">
  <a href="https://github.com/WhiteGreeny/tinyrill/releases">下载发行版</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#使用文档">使用文档</a> ·
  <a href="CHANGELOG.md">更新日志</a>
</p>

tinyrill 是一个支持 **EasyConnect（EC）、aTrust 和 OpenVPN** 的轻量级客户端。你可以让浏览器和开发工具共用一个本地代理，同时访问不同客户的内网。每条连接独立认证、保存会话和解析域名，切换工作时无需反复修改应用的代理设置。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/connections-dark.png">
  <img src="assets/screenshots/connections-light.png" alt="客户连接页面显示五条模拟连接，其中三条已就绪，一条等待认证，一条已停止" width="100%">
</picture>

*截图使用真实管理页面和模拟数据。*

## 功能特性

- 在**本地管理页面**分别启动、停止和重连各个 VPN，完成密码或验证码认证。Windows 用户还可以通过托盘操作。
- 用**连接组**为应用提供固定的 HTTP 和 SOCKS5 代理地址。每组按顺序匹配分流规则，同一条连接可以加入多个组。
- 默认不保存密码。需要**记住密码**时，可以使用系统凭据库或加密文件。
- 支持**命令行、用户级服务和 rootless Podman**。Windows 和 Linux 用户可以设置登录后自动启动管理器。

## 快速开始

在 [Releases](https://github.com/WhiteGreeny/tinyrill/releases) 选择与你的操作系统和架构匹配的运行包，解压到独立目录。日常使用无需下载 `-verification` 附件。如果没有适用的运行包，可以[从源码构建](docs/releasing.md)。

### 1. 准备连接配置

先创建 `profiles/` 目录，再从 `examples/` 复制一份示例到 `profiles/customer.yaml`，按下表修改。相对路径以配置文件所在目录为准。Windows PowerShell 中将 `./tinyrill` 替换为 `.\tinyrill.exe`。

| 协议 | 配置示例 | 首次使用时需要填写 |
|---|---|---|
| EasyConnect | [customer-a-ec.yaml](examples/customer-a-ec.yaml) | 网关 `server` 和 `auth.username`。旧数据通道的要求见 [EC 兼容设置](docs/configuration.md#协议专用参数与调试) |
| aTrust | [customer-c-atrust.yaml](examples/customer-c-atrust.yaml) | 填写网关和账户，用 `./tinyrill auth-info --config profiles/customer.yaml` 查询[认证方式和认证域](docs/configuration.md#选择认证方式) |
| OpenVPN | [customer-openvpn.yaml](examples/customer-openvpn.yaml) | 设置 `ovpn_file`。若 `auth-user-pass` 后面没有文件名，还需填写 `auth.username`。参阅 [OpenVPN 配置范围](docs/openvpn.md) |

EC 和 aTrust 的 `server` 格式为 `vpn.example:443`。密码在认证时输入，请勿写入 YAML。新增连接时使用不同的 `id` 和状态目录。若示例中显式指定了 `session.state_dir`，修改 `id` 后也要修改这个路径。

### 2. 打开管理页面

1. 在 Windows 双击 `tinyrill.exe`，或在终端运行 `./tinyrill`。
2. 点击 **登记连接**，填写 YAML 的完整路径，加入 `default` 组。保留“管理端启动时自动连接”会立即发起连接。
3. 如果状态为“已停止”，点击 **启动**。出现“等待认证”时点击 **认证**，按提示完成登录。
4. 连接显示“已就绪”后，在应用中配置 SOCKS5 代理 `127.0.0.1:1080` 或 HTTP 代理 `127.0.0.1:1081`。这是首次启动时默认组的地址。

关闭浏览器页面后，连接继续运行。点击 **停止后台** 或从 Windows 托盘退出会断开所有托管连接。更多操作见[管理指南](docs/manager.md)。

### 也可以从命令行运行单条连接

如果想在终端运行单条连接，先停止管理器中对应的连接。同一状态目录只能由一个进程使用。

```sh
./tinyrill config-check --config profiles/customer.yaml
./tinyrill run --config profiles/customer.yaml
```

在应用中填写终端显示的代理地址。例如，EC 示例的 SOCKS5 端口为 `21080`，HTTP 端口为 `21081`。停止前台连接时按 Ctrl+C。

## 连接组与分流

假设办公系统、开发服务和云端数据库分别位于三个网络。登记三条连接后，打开 **连接组**，点击 `default` 组的 **编辑**，将默认出口设为 **拒绝（REJECT）**。添加下图左侧的三条规则，应用就可以用一个代理地址访问这三个网络。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/groups-dark.png">
  <img src="assets/screenshots/groups-light.png" alt="default 和 development 两个连接组的代理地址、成员与分流规则" width="100%">
</picture>

| 请求目标 | 使用的连接 | 协议 |
|---|---|---|
| `alpha.example` 及其子域名 | `alpha-office` | EasyConnect |
| `beta.example` 及其子域名 | `beta-dev` | aTrust |
| `10.30.0.0/16` 网段内的 IP 地址 | `gamma-cloud` | OpenVPN |
| 其他目标 | `REJECT`，拒绝请求 | — |

组内第一条匹配的规则生效。域名请求由选中的连接解析，网段规则只匹配应用直接提交的 IP 地址。若不同客户使用相同的内网地址，可以给各自的连接组分配不同端口。详见[分流规则](docs/manager.md#组规则)和[组配置示例](examples/group-default.yaml)。

## 使用文档

| 我想了解 | 参考文档 |
|---|---|
| 配置认证、凭据、证书与 DNS | [YAML 配置参考](docs/configuration.md) · [OpenVPN](docs/openvpn.md) |
| 管理多个连接、配置规则与查看日志 | [后台管理](docs/manager.md) · [配合 mihomo 使用](docs/mihomo.md) |
| 部署到服务器或容器 | [后台服务](docs/service.md) · [rootless Podman](docs/docker.md) |
| 定位认证、连接或代理问题 | [常见问题与故障排查](docs/troubleshooting.md) |
| 自行编译或核对发布文件 | [构建与发布](docs/releasing.md) |

## 支持范围与限制

- 应用通过 HTTP、HTTPS CONNECT 或 SOCKS5 TCP CONNECT 访问 IPv4 目标。SOCKS5 客户端可使用 `socks5h` 传递域名。代理端口不要求密码，建议仅监听本机回环地址。
- tinyrill 不创建系统 TUN，也不更改主机路由或 DNS。按应用分流或接管系统流量需要配合外部工具。当前不支持 SOCKS5 UDP 或 BIND。
- EC 和 aTrust 的访问范围受网关授权限制。OpenVPN 支持部分 `.ovpn` 指令。选中的 VPN 不可用时请求失败，只有显式选择 `DIRECT` 才会直连。

## 参与贡献

欢迎[反馈问题](https://github.com/WhiteGreeny/tinyrill/issues)或[参与开发](CONTRIBUTING.md)。请先移除客户信息和凭据。涉及安全漏洞时，请按[安全问题报告指南](SECURITY.md)私下联系维护者。

## 来源与许可证

tinyrill 基于 [zju-connect](https://github.com/Mythologyli/zju-connect) 开发，感谢 EasierConnect、mihomo 等项目的贡献。项目采用 [AGPL-3.0](LICENSE)，上游版本和第三方许可详见[来源与依赖](THIRD_PARTY.md)。
