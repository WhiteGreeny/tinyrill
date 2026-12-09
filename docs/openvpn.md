# OpenVPN 模式

tinyrill 将 OpenVPN 作为一种连接后端，对外继续提供 HTTP/HTTPS CONNECT 和 SOCKS5 TCP CONNECT。系统流量接管、进程选择和分流规则由 mihomo、Clash 或 Proxifier 处理。

```text
应用 → mihomo/Proxifier → tinyrill HTTP/SOCKS5
     → gVisor 用户态 TCP/IP → OpenVPN 加密通道 → VPN 服务端 → 目标
```

gVisor 的网卡和路由只存在于进程内存中；tinyrill 不打开系统 TUN，不安装驱动，不修改主机路由、DNS 或 hosts。`.ovpn` 的 `dev tun` 表示传输 IP 包，不代表创建系统网卡。OpenVPN 模式没有应用资源列表，也不进行 EC/aTrust 的资源 ACL 检查；请求直接进入当前隧道，服务端决定实际可达范围。EC/aTrust 仍保留原授权行为。

## 配置与启动

已有包含客户端证书或 `auth-user-pass 文件名` 的配置，只需：

```yaml
schema_version: 1
id: customer-openvpn
mode: openvpn
ovpn_file: ./customer.ovpn
```

`mode` 是 `protocol` 的别名，旧配置继续有效；同时填写时必须相同。`ovpn_file` 相对于 YAML 所在目录，里面引用的证书、密钥和账号文件相对于 `.ovpn` 所在目录。多个 `remote` 使用第一条，其余警告后忽略，暂不做服务器之间的自动切换。默认代理端口为 `127.0.0.1:1080/1081`；多客户示例 [customer-openvpn.yaml](../examples/customer-openvpn.yaml) 使用 `51080/51081`。

```sh
tinyrill config-check --config customer.yaml
tinyrill auth-info --config customer.yaml
tinyrill run --config customer.yaml
```

`config-check` 离线读取 `.ovpn`、引用文件和 PEM 证书/密钥，检查格式、匹配关系和支持范围；不连接网关，不验证密码是否正确或业务是否可达。`auth-info` 只显示配置的认证方式及是否有客户端证书，不查询服务器。被忽略的选项在 `config-check`、`auth-info` 和 `run` 中都会向标准错误输出警告，无需开启 debug；标准输出的 JSON 格式保持不变。

若 `.ovpn` 使用不带文件名的 `auth-user-pass`，补充：

```yaml
auth:
  username: your-account
  # secret_file: ./password.txt
  # remember_password: true
```

密码使用现有隐藏交互、单行 secret 文件或凭据库。`.ovpn` 的 `auth-user-pass 文件名` 则使用两行文件（账号、密码），不与 `secret_file` 或 `remember_password` 混用。纯证书认证无需 `auth` 节；证书与账号密码组合也支持。无需填写 YAML `server`、`auth.method` 或 `tls`，连接身份与证书参数来自 `.ovpn`。

断线后按 `session.reconnect_attempts` 重新握手；交互取得的密码只在本进程内复用，是否保存到磁盘仍由 `remember_password` 决定。账号文件在每次握手前重新读取；用户名变化要求重载配置。OpenVPN 不保存 EC/aTrust 风格的会话快照。初次登录失败、密码被拒绝不会反复尝试登录。

## 旧服务端的 TLS 兼容

如果官方客户端需要启用 Insecure，且日志显示 SHA1 签名的证书或 `DHE-RSA-AES256-GCM-SHA384`，在这个客户的 YAML 中增加：

```yaml
openvpn:
  insecure: true
```

无需修改 `.ovpn`。`openvpn.insecure` 只作用于当前客户的 OpenVPN 连接；显式开启后，配置检查和启动时会显示兼容提示。它允许 SHA1 签名的证书和 TLS 1.2 握手签名，增加 DHE-RSA 的 AES-128/256-GCM 套件及 RSA 密钥交换的 AES 套件。服务端 CA、有效期、服务端用途、证书签名与 CA 约束仍需通过验证。

| YAML `openvpn.insecure` | 实际策略 |
|---|---|
| `true` | 启用旧 TLS 兼容，`.ovpn` 无需增加选项。 |
| `false` | 使用默认 TLS 策略；文件中的 `tls-cert-profile insecure` 会被忽略并给出说明。 |
| 省略 | 沿用 `.ovpn` 的 `tls-cert-profile insecure`；文件也未设置时使用默认 TLS 策略。 |

填写布尔值 `true` 或 `false`，不要填写字符串或 `null`。EC/aTrust 的 `tls.mode: insecure` 表示跳过服务器身份校验；OpenVPN 的这个开关用于旧 TLS 兼容，证书仍按 `.ovpn` 中的 CA 验证。

兼容范围针对旧 OpenVPN 服务端，TLS 最低版本保持 1.2，DHE 参数支持 1024–4096 位安全素数；不启用 RC4、3DES、MD5 证书或 TLS 1.0/1.1。其他 `tls-cert-profile` 值暂不支持。`auth SHA1` 是 OpenVPN 报文认证设置，与证书签名算法分别处理。

修改后，用包含此改动的程序运行：

```powershell
.\tinyrill.exe config-check --config .\customer.yaml
.\tinyrill.exe run --config .\customer.yaml --auth-debug
```

`configuration.tls_cert_profile` 记录最终生效的策略；`tls_handshake_completed` 会记录实际 TLS 套件、`dhe_bits` 和证书签名算法。后续 `tunnel_ready` / `ready` 用于确认 OpenVPN 认证、隧道与代理启动完成。

## 连接与握手日志

在启动命令后添加 `--auth-debug`：

```powershell
.\tinyrill.exe run --config .\customer.yaml --auth-debug
```

终端实时显示 `[OpenVPN]` 日志，并将相同的诊断事件保存到客户状态目录的 `auth-debug.json`。程序启动时会提示实际路径；默认放在 YAML 所在目录下的 `state/<客户 id>/auth-debug.json`。无需设置 YAML `debug: true`，`.ovpn` 中的 `verb` 也不控制这些日志。

| 字段 | 内容 |
|---|---|
| `generation`、`stage`、`event`、`elapsed_ms`、`stage_elapsed_ms` | 连接代次、当前步骤、事件、总耗时和当前阶段耗时 |
| `setup_remaining_ms` | 本次连接建立的剩余时间；输入密码也会占用 `session.setup_timeout` |
| `network`、`remote`、`local` | UDP/TCP、目标地址和本地套接字地址；初始事件记录配置目标，打开传输后记录实际连接地址 |
| `configuration` | TLS 证书策略及最低版本、是否使用密码/客户端证书、tls-auth/tls-crypt 类型、key-direction、候选 cipher、auth 摘要、压缩策略与 MTU |
| `tls` | 实际 TLS 版本/套件、握手及证书校验结果、SHA1 兼容使用情况、DHE 参数位数；证书链各层的签名算法、公钥类型/位数、SHA256 指纹和有效期 |
| `packet`、`traffic` | 传输报文类型、方向、长度、key ID、收发数量和字节数、初始 hard reset 的重发次数、读写错误计数 |
| `failure` | 失败步骤、固定错误分类、TLS 告警、系统网络错误码、错误类型和协议库报告的操作步骤 |
| `first_transport_failure` | 本次连接第一次底层读写错误，便于追查后续只返回连接已关闭的情况 |
| `tunnel` | 握手成功后取得的 IPv4 地址、隧道内 DNS、协商的数据 cipher、压缩格式、心跳及失联超时 |

正常顺序为 `setup_started` → 获取凭据 → `connecting` → `transport_opened` → `handshake_started` → `tls_peer_certificate` → `tls_certificate_verified` → `tls_handshake_completed` → `handshake_completed` → `tunnel_ready`。证书失败会记录 `tls_certificate_rejected`；TLS 重协商也记录证书与套件信息。失败时通过具体错误定位到 `server_reset`、`tls`、`certificate`、`authentication`、`key_exchange` 或 `server_push` 等步骤。`tunnel_ready` 表示 OpenVPN 隧道已经建立；实例状态流中的 `ready` 表示代理和用户态网络栈也已启动。

等待超过 10、20、30 秒会输出进度，之后每 30 秒输出一次。`received_packets=0` 表示尚未收到任何底层返回报文；收到报文后仍需由协议库完成校验。UDP 的 `transport_opened` 表示本地套接字已经打开，服务端响应会体现在接收计数中。

控制报文只记录开头几次、稀疏的 hard reset 重发、soft reset 和数据 key ID 变化；不会逐包输出业务流量。首次心跳、隧道故障、正常关闭也有记录，重连使用新的 `generation`。换钥或控制通道失败会保留协议库的原始错误分类，避免被后续的连接关闭错误覆盖。

例如，收到 Windows 网络错误时，最终错误会包含 `operation=read`、`os_code=10054` 等信息；证书不受信任时会显示 `certificate_unknown_authority`；服务端明确返回 `AUTH_FAILED` 时显示 `authentication_rejected`。报文 HMAC 校验失败与账号认证失败分别记录。不认识的错误保留阶段、错误类型和收发统计，不复制服务端任意错误文本。

诊断文件最多保留最近 **128 个 OpenVPN 事件**，每次启用诊断重新启动会覆盖上次报告。故障出现后先复制报告，再重新运行。文件包含网络地址，分享前可按需要脱敏；密码、用户名、证书与私钥正文、auth-token、完整 PUSH_REPLY 和业务包正文均不写入。标准输出仍为原有 JSON 状态流，详细日志写入标准错误。更多说明见 [认证阶段诊断](auth-diagnostics.md)。

## 支持的 `.ovpn` 子集

| 配置 | 支持范围 |
|---|---|
| `client` / `tls-client` | TLS 客户端，服务端下发 IPv4 隧道地址 |
| `dev` / `dev-type` | 只接受 `tun`，纯用户态处理 |
| `remote`、`port` / `rport`、`proto` | 使用第一条 `remote`，后续条目警告后忽略；默认 UDP/1194；UDP 或 TCP 客户端，含 `udp4/udp6/tcp4-client/tcp6-client` |
| `ca`、`cert`、`key` | PEM 文件、内嵌块及 `[inline]` 声明；客户端私钥不加密 |
| `auth-user-pass` | 账号文件或已有 YAML 用户名与密码输入机制；可和客户端证书组合 |
| `tls-auth`、`key-direction` | 静态控制通道认证；方向 `0/1` |
| `tls-crypt`、`tls-crypt-v2` | 文件或内嵌的控制通道密钥；三种保护方式互斥 |
| `remote-cert-tls server` | 校验 CA 链和服务端证书用途；即使省略也校验 |
| `tls-cert-profile insecure` | 按客户显式启用 SHA1 证书/握手签名、DHE-GCM 及 RSA-AES 旧套件兼容；仍校验证书链，TLS 最低 1.2；YAML `openvpn.insecure` 显式填写时优先 |
| `cipher`、`data-ciphers`、`data-ciphers-fallback` | AES-128/192/256-GCM、AES-128/192/256-CBC、CHACHA20-POLY1305；默认协商 AES-256-GCM、AES-128-GCM、CHACHA20-POLY1305；只有 `cipher` 的旧配置会将其加入协商列表并作为回退；显式 `data-ciphers` 列表不会被扩大；旧名 `ncp-ciphers` 等同于 `data-ciphers` |
| `auth` | SHA1、SHA256、SHA384、SHA512、MD5（兼容）；AEAD 数据通道自身提供完整性认证 |
| `ping`、`ping-restart`、`keepalive` | 心跳与失联检测；服务端推送值优先；默认 10/120 秒 |
| `tran-window` | 重协商期间旧密钥过渡窗口；支持服务端发起的密钥更新 |
| `reneg-sec 0`、`reneg-bytes 0`、`reneg-pkts 0` | 不由客户端主动触发重协商；服务端发起的重协商仍正常处理 |
| `tun-mtu` | 576–1500，默认 1400，只影响用户态栈 |
| `dhcp-option DNS` | IPv4 解析器，仅供代理内域名解析；本地配置优先于服务端推送，最多使用两个 |
| `comp-lzo` / `comp-lzo yes` / `comp-lzo adaptive` | 支持双向 LZO 压缩及未压缩帧；无参数等同于 `adaptive`；本地配置和服务端推送均可启用 |
| `comp-lzo no` | 不压缩发送数据，保留旧式帧头；仍能解压对端数据，除非配置 `allow-compression no` |
| `allow-compression no/asym/yes` | 分别禁止压缩及解压、仅解压接收数据、允许双向压缩；服务端推送不能放宽本地限制 |

全局 `dns.servers` 可覆盖 `.ovpn` 和推送 DNS。请求目标已经是 IP 时不需要 DNS；域名可以使用已有 `dns.hosts` 或通过当前隧道查询 VPN DNS。没有配置解析器时域名查询明确失败，不使用公共 DNS 回退。这些行为不涉及系统 DNS 接管。

下列选项可出现在文件里，会警告后跳过对应的系统操作：`route`、`route-ipv6`、`route-gateway`、`route-metric`、`route-delay`、`route-nopull`、`route-noexec`、`redirect-gateway`、`redirect-private`、`block-outside-dns`、`register-dns`、其他 `dhcp-option`。服务端推送的路由也不写入主机。

`pull`、`nobind`、`persist-key`、`persist-tun`、`auth-nocache`、`resolv-retry`、`verb`、`mute`、`mute-replay-warnings`、`explicit-exit-notify`、`topology` 会警告说明未应用；连接维护、日志和重试由 tinyrill 管理。`up`、`down`、`route-up` 等脚本选项同样警告后跳过，不执行脚本。

`mssfix` 当前也会警告后忽略，未实现其针对 OpenVPN 封装长度的 MSS 调整；用户态栈继续使用 `tun-mtu`（默认 1400）。

普通未识别选项和非关键内嵌块默认警告后忽略，继续处理支持的部分。内嵌块按整体跳过，里面的文本不会被当成连接配置。警告只显示行号、选项名和处理原因，不输出参数或块内容；同名项合并提示，最多显示 64 项并在超出时提示省略。

以下情况仍会停止加载，因为继续执行会改变明确的连接要求，或无法正确收发数据：

| 情况 | 例子及原因 |
|---|---|
| 必需信息缺失或格式错误 | 缺少 `remote` / CA、证书与私钥不匹配、错误参数、未闭合内嵌块；无法建立有效连接 |
| 未实现的认证和身份限制 | `verify-x509-name`、`tls-verify`、`peer-fingerprint`、`crl-verify`、TLS 版本/套件限制、PKCS#12/PKCS#11、插件和认证挑战；忽略会取消配置要求的认证条件 |
| 未实现的数据格式或加密方式 | TAP、`secret` 静态密钥模式、不支持的 cipher、`fragment`、`compress` 系列格式（含 LZ4）；不能用默认格式替代 |
| 未实现的连接定义 | `<connection>`、`config` 包含文件、`http-proxy` / `socks-proxy`、静态 `ifconfig`；不跳过后直接换成另一种连接方式 |
| 未实现的客户端重协商限制 | 非零 `reneg-sec` / `reneg-bytes` / `reneg-pkts`；不能承诺执行尚未实现的密钥轮换上限 |

`setenv opt ...` 内的选项同样按上述规则处理，支持的参数会正常应用。遇到身份限制未实现时应保留该要求并评估后续适配；例如 [OpenVPN 手册对 verify-x509-name 的定义](https://openvpn.net/community-docs/community-articles/openvpn-2-6-manual/) 是额外限制可接受的证书身份，不能把跳过该限制算作已经执行。

当前业务仍为 IPv4，SOCKS5 只支持 TCP CONNECT；OpenVPN 底层选用 UDP 不等于增加 SOCKS5 UDP 能力。

`comp-lzo` 使用旧式帧头：`0xfa` 表示未压缩，`0x66` 表示 LZO 数据。tinyrill 按包尝试压缩，只有结果更小时才发送压缩帧；`adaptive` 未复刻官方实现的定时采样优化，但数据格式兼容。心跳也按协商的帧格式封装，不会交给业务栈。帧处理与压缩策略在适配层完成，协议库的同类开关保持关闭以避免重复处理；`allow-compression no` 时只声明 `IV_LZO_STUB`，其他情况声明 `IV_LZO`。无效或超出 1500 字节的解压结果不会交给业务栈。

## 与上层代理配合

上层使用现有的 HTTP 或 SOCKS5 出站连接 tinyrill，无需改变其 VPN 协议支持。参考 [mihomo 配置指引](mihomo.md)。OpenVPN 服务器的域名/IP 应在上层流量接管中排除，避免连接回到自己的代理入口。tinyrill 不替上层安装这条规则。

## 实现与验证

协议层源码来自 `github.com/metacubex/mihomo/transport/openvpn v1.19.34`，提交 `0455d0d28c4526937380505153e65a843d8612e8`，保留于 `internal/ovpnwire`。TLS 使用 `internal/compat/legacytls` 中的固定版本源码及兼容扩展；本地修改分别记录在两目录的 `UPSTREAM.md`。LZO 使用已锁定的 `github.com/rasky/go-lzo` 模块。运行时无需启动 mihomo 或 `openvpn` 外部进程。

普通单元/回归测试使用 `go test -count=1 -timeout=120s ./...`。真实服务端互通使用 Linux + rootless Podman：

当前新增的定向单元测试命令为 `go test -count=1 -timeout=120s ./client/openvpn ./internal/compat/legacytls ./internal/instance`。测试脚本新增 `legacytls` 场景，固定 TCP、RSA/SHA1 证书、TLS 1.2 / DHE-RSA-AES256-GCM-SHA384、tls-auth、证书与密码认证、CBC 和 LZO，并检查 HTTP/SOCKS5 转发、TLS 日志、换钥及断线重连。只执行新增场景可使用 `OPENVPN_LAB_TEST_FILTER='TestOpenVPNInterop/(legacytls|reconnect-legacytls)$' bash scripts/test-openvpn.sh`。

```sh
bash scripts/test-openvpn.sh
```

脚本创建临时容器及短期测试证书，在容器网络空间创建服务端 TUN，结束时删除该容器。客户端仍以普通用户运行，检查主机网卡、路由和 DNS 在测试前后不变。包含 UDP/TCP、证书与密码认证、tls-auth/tls-crypt/tls-crypt-v2、GCM/CBC/ChaCha20、两个代理入口的大数据往返、VPN DNS、连续重协商、断线重连、错误密码和错误 CA，并启用 Go race 检查。`comp-lzo no` 另覆盖本地配置、服务端推送、TCP/UDP、GCM/CBC、空闲心跳、换钥和重连。旧配置组合另覆盖 UDP + tls-auth 1 + 证书/密码 + 仅 cipher AES-256-CBC + 无参数 comp-lzo，通过服务端日志确认两个方向确实发生了 LZO 压缩/解压。此用例使用仍支持发送压缩数据的 OpenVPN 2.6；2.7 已取消发送压缩。测试数据与日志保留在忽略的 `_build/openvpn-lab.*`。
