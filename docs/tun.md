# TUN 与系统分流

TUN 默认关闭。启用后，tinyrill 创建一张名为 `tinyrill0` 的临时网卡，用独立的 gVisor 网络栈接收 IPv4 TCP 和 UDP 流量。应用可以继续使用 HTTP 或 SOCKS5，也可以让系统路由把请求送给 TUN。

**开启前请核对默认组、各组默认出口和 VPN 网关路径。** 如果默认组拒绝请求，没有命中规则的应用就无法通过 TUN 访问网络。如果默认组指向某条 VPN，普通网站和该 VPN 的网关也可能选中它。

## 运行条件

| 平台 | 运行条件 |
| --- | --- |
| Windows | 用普通用户权限启动 tinyrill。首次开启 TUN 时，根据 Windows 提示授权安装系统服务。之后同一 Windows 账户可直接启停 TUN |
| Linux | 管理器需要访问 `/dev/net/tun`、管理网卡和路由的权限及 iproute2 的 `ip` 命令。DNS 接管依赖 `resolvectl` 和实际使用 systemd-resolved 的系统解析环境 |
| 其他平台 | 可以继续使用组代理，启动 TUN 时会提示平台不支持 |

Linux 上由管理器直接配置网络，连接子进程会继承管理器的运行权限。

## Windows 系统服务

如果只使用 HTTP 或 SOCKS5 代理，保持 TUN 关闭即可，无需安装服务。首次启用 TUN 时，管理器检查配置和路由，然后按以下步骤安装和启动服务。

1. 先在 `tinyrill.exe` 所在目录查找 `wintun-0.14.1.zip`。没有找到时，管理器会从 [Wintun 官网](https://www.wintun.net/) 下载。离线安装请提前放好官方原始压缩包，无需解压。压缩包的 SHA-256 校验失败时安装会中止。
2. Windows 弹出用户账户控制（UAC）提示。授权后，安装程序再次校验压缩包，将服务程序、匹配架构的 `wintun.dll` 和许可证写入 Program Files 下的 `tinyrill TUN` 目录，注册按需启动的 `TinyrillTUN` 服务。
3. 服务以 LocalSystem 身份运行，负责创建 Wintun 网卡、配置路由和网卡 DNS，并通过本机命名管道与管理器交换 IPv4 数据包。管理器负责 FakeIP、分流规则和 VPN 连接。管理器、托盘和连接子进程保留原有权限，日常使用请直接打开程序，避免选择“以管理员身份运行”。

停止 TUN 或管理器断开管道后，服务释放临时网卡并退出，保留服务注册和安装文件。安装时发起请求的 Windows 账户可以查询和启动服务。该服务由整台电脑共用，同一时间只能由一个管理器使用。

在“系统接管”中可查看、安装或卸载服务，也可以通过命令行操作。提前安装服务不会开启接管。

```sh
tinyrill tun install
tinyrill tun status
```

卸载前请先关闭“随管理器启动系统接管”并保存设置，再执行以下命令。卸载需要管理员授权，移除服务注册和上述安装文件，保留客户配置以及其他程序可能使用的 Wintun 驱动。

```sh
tinyrill tun stop
tinyrill tun uninstall
```

替换便携版程序时，已安装的服务副本不会自动更新。要更新服务，请先卸载，再用新版程序执行 `tinyrill tun install`。

## 示例：客户域名和内网通过 VPN，其余流量直连

假设已登记并启动连接 `alpha-office`，网关为 `vpn.alpha.example`。先在“连接组”中新建下面两个组。使用命令行时，分别保存两个 YAML 文件，执行 `tinyrill group put --file 文件路径`。同名组的完整配置会被替换。

第一组 `internet` 负责普通网站和 VPN 网关。

```yaml
id: internet
listen: {http: "", socks5: ""}
default: DIRECT
```

第二组 `office` 负责客户业务。两个组都不占用代理端口，原有 `default` 组保持不变。

```yaml
id: office
listen: {http: "", socks5: ""}
members: [alpha-office]
rules:
  - name: alpha
    domain_suffix: alpha.example
    target: alpha-office
  - name: intranet
    cidr: 10.30.0.0/16
    target: alpha-office
default: REJECT
```

然后在“系统接管”中编辑设置，或载入 [示例文件](../examples/tun.yaml)。`tun put` 使用文件顶层的设置，直接编辑已停止的管理器的 `manager.yaml` 时，请把这些字段放在 `tun` 下。

```sh
tinyrill tun put --file examples/tun.yaml
tinyrill tun status
tinyrill tun start
```

示例先让网关匹配 `internet`，再把其余 `alpha.example` 域名和 `10.30.0.0/16` 交给 `office`。访问 `git.alpha.example:443` 时，应用先得到虚拟地址。管理器在收到业务连接时恢复域名，再将原始域名和端口交给 `alpha-office`。该连接使用自己的静态映射、网关映射和内部 DNS，继续执行资源授权。解析失败、未就绪或授权失败都会终止本次请求。

## 匹配规则

- 系统规则按顺序选择第一个匹配的 `group`，未命中使用 `default_group`，省略时为 `default`。组内使用[组规则](manager.md#组规则)选择成员、`DIRECT` 或 `REJECT`。HTTP 和 SOCKS5 由监听端口确定组。
- 同一条规则的条件必须全部满足。地址条件可选择 `domain`、`domain_suffix` 或 `cidr`，可同时设置 `ports: [443, 8443]` 和 `protocol: tcp` 或 `udp`。CIDR 只匹配原始 IP 请求，不会预先解析域名来匹配网段。
- Windows 系统规则还可使用 `process_name` 和 `process_path`。例如，使用 `process_name: idea64.exe` 和 `group: office` 可以让该程序优先选择办公组。进程不可识别或 UDP 端口归属不明确时跳过依赖该信息的规则。Linux 暂未实现进程识别。
- 网关、认证和节点连接同样受系统路由影响。要通过 A 连接 B 的网关，请把 B 的网关交给选择 A 的组，并明确 A 的网关如何直连。管理器根据能够识别的连接进程和会话代次检查循环。预览只推算已读取的网关配置，无法预测认证后分配的节点、实际路由和所有 DNS 结果。
- `DIRECT` 通过原默认出口网卡访问目的地和该网卡的 DNS。管理器每 10 秒重新检查出口和两条接管路由。TUN 请求建立连接的最长等待时间为 30 秒，客户设置的更短超时仍然有效。修改规则只影响新请求，已有连接和 UDP 会话保持原路径。
- OpenVPN、aTrust 和 EC 三层隧道使用 gVisor 转发 UDP，授权与可达范围取决于客户网络。EC 仅 TCP 隧道拒绝 UDP。TUN 同时最多处理 2048 条连接或会话，普通 UDP 会话空闲两分钟后释放。SOCKS5 仅支持 TCP CONNECT。

## DNS 模式与接管范围

| `dns.mode` | 行为 |
| --- | --- |
| `off` | 默认值。保留系统 DNS 设置。进入 TUN 的 DNS 连接和其他 IP 请求一样按规则转发 |
| `fake-ip` | A 查询返回 `198.19.128.0/17` 内的虚拟地址。真实解析推迟到连接选定出口之后，适用于不同客户使用相同内网地址的情况 |
| `redir-host` | A 查询按域名选择解析出口并返回一个真实 IPv4 地址。查询阶段没有应用、业务端口和协议信息，相应条件不匹配。业务请求再按已知条件选组。多个域名对应同一地址时，映射有效期内拒绝按该地址猜测域名 |

使用 `redir-host` 时，请为客户域名设置不依赖应用、端口和协议的解析规则。如果仅在特定应用或端口下才能确定客户，请优先使用 `fake-ip`，避免查询阶段命中默认直连出口。仅能返回 VPN 内部虚拟地址的客户域名无法使用真实 IP 模式。

开启 DNS 接管时，临时网卡使用 `198.19.0.1/30`，DNS 地址为 `198.19.0.2`。管理器处理进入 TUN 的 UDP 和 TCP 53 端口请求，当前仅提供 IPv4 A 记录，其他记录类型返回空答案。FakeIP 的 DNS TTL 为 30 秒，映射保留五分钟，活动连接占用的地址不会分配给其他域名。管理器目录中的 `tun-leases.json` 记录地址段的保留截止时间，以减少重启后缓存的地址被错误复用的风险。应用长期缓存旧地址时，请清除该应用的 DNS 缓存或重新启动应用。

接管路由为 `0.0.0.0/1` 和 `128.0.0.0/1`。更具体的局域网、其他 VPN 和主机路由可能绕过 TUN。系统选择其他网卡的 DNS、应用自带加密 DNS 或使用已有缓存时，可能无法恢复域名。IPv6 和完整 ICMP 转发不在本次实现范围内。

## 启停、诊断和恢复

```sh
tinyrill tun status
tinyrill logs --follow
tinyrill tun stop
tinyrill tun recover
```

- `enabled` 只控制管理器启动时是否自动开启 TUN。手动启停不改写这个选项。若自动接管失败，本次启动会暂停自动连接，请查看系统接管的错误详情。管理器仍可用于调整设置。
- 在“系统接管”查看运行状态、直连网卡、各组默认出口、网关预览和恢复结果。Windows 托盘也提供启停操作。更改 DNS 模式前先停止接管。删除组前先解除系统规则和默认组对它的引用。
- 停止接管会关闭经过 TUN 的会话并释放临时网卡。系统路由和 DNS 设置附着在该网卡上。原有组代理继续监听，经过 TUN 建立的 VPN 网关连接可能需要重连。
- `tun recover` 会先停止当前管理器持有的 TUN，再检查临时网卡是否已消失。管理器异常退出后也可以执行此检查。若同名网卡仍然存在，程序会报告冲突，不会根据名称删除无法确认归属的网卡。
- 分流日志包含请求目标、进程名、传输协议、系统规则、组规则及出口。分享前请检查是否包含内部域名、地址和客户标识。
