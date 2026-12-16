# YAML 配置参考

连接配置使用 `schema_version: 1`。前台进程和后台管理器读取同一份客户 YAML。后台管理器另外保存组成员、代理地址和[分流规则](manager.md#组规则)。

## 初次配置

1. 在程序所在目录创建 `profiles/`。选择 [EasyConnect](../examples/customer-a-ec.yaml)、[aTrust](../examples/customer-c-atrust.yaml) 或 [OpenVPN](../examples/customer-openvpn.yaml) 示例，复制为 `profiles/customer.yaml`。容器部署使用[容器示例](../examples/customer-container.yaml)和 [Podman 指南](docker.md)。
2. EC 和 aTrust 填写 `server` 和登录账号。aTrust 可用 `tinyrill auth-info --config profiles/customer.yaml` 查询认证域。OpenVPN 填写 `mode: openvpn` 和 `ovpn_file`，再按[客户端配置说明](openvpn.md)确定是否需要用户名。
3. 每条连接使用独立的 `id` 和状态目录。修改 ID 后，请同步修改示例中显式指定的 `session.state_dir`。前台运行时还需避免端口冲突。
4. 运行配置检查。Windows PowerShell 使用 `.\tinyrill.exe`，Linux 和 macOS 在解压目录中使用 `./tinyrill`。

```sh
./tinyrill config-check --config profiles/customer.yaml
```

`config-check` 在本机检查 YAML、必填字段和 TLS 参数。对于 OpenVPN，还会读取 `.ovpn` 及其引用的文件。配置检查不连接网关，也不校验登录密码、端口占用或业务可达性。

检查后，可以[在管理页面登记连接](manager.md)，或在终端执行 `./tinyrill run --config profiles/customer.yaml`。需要交互时保留 `auth.interactive: auto`。修改配置后重新连接生效。

## 常用设置

| 你的需求 | 应配置什么 | 没有这个需求时 |
|---|---|---|
| 用户名和密码登录 | `auth.method: password`、`auth.username`，密码在运行时输入 | 示例已选此方式，不要添加 `password` 字段 |
| aTrust 有认证域或多种登录方式 | 先运行 `auth-info --config ...`，按结果填写 `auth.domain` 和 `auth.method` | 只有网关对应方式的域确实为空时才保留 `domain: ""` |
| 记住密码 | `auth.remember_password: true` | 默认 `false`，不会自动读写已保存密码 |
| 多个客户同时使用 | 使用不同的 ID 和状态目录。前台运行时另分配独立端口 | 单客户可使用示例端口，同时启动前检查冲突 |
| 固定某个业务域名的地址 | `dns.hosts` | 省略，由网关映射/VPN DNS 处理 |
| 网关没有合适的 DNS，需要指定内部解析器 | `dns.servers`，填写经该 VPN 可达的 IPv4 地址 | 省略或 `[]` 时使用网关下发的 DNS |
| 网关使用私有证书 | `tls.mode: verify` 和管理员提供的 `tls.ca_file` | 默认校验证书，不要用 `insecure` 作为通用修复 |
| EC 数据通道提示需要 TLS 1.1/RC4 | 确认该客户接受旧协议后设 `easyconnect.allow_legacy_tls: true` | 默认 `false`，此开关不关闭服务器身份校验 |
| 后台/容器注入密码 | `auth.secret_file`，无人值守时同时设 `auth.interactive: never` | 前台登录无需密码文件，有人工挑战的流程仍需人工完成 |
| 查看更多连接诊断 | 临时设 `debug: true` | 默认 `false`，普通失败日志和资源列表已经可用 |

单条 EC 连接使用密码登录时，可以从以下最小配置开始。前台代理地址默认为 `127.0.0.1:1080` 和 `127.0.0.1:1081`，默认状态目录为 `state/customer-a`。请根据网关要求配置证书和 EC 兼容选项。

```yaml
schema_version: 1
id: customer-a
protocol: easyconnect
server: "vpn.customer-a.example:443"
auth:
  username: "replace-me"
```

## 如何填写 YAML

- **省略字段**使用下表默认值。显式写 `""`、`false`、`[]`、`{}` 可能具有不同含义。例如监听地址省略会启用默认端口，写 `""` 才关闭该入口。不要写空的 `dns:`、`hosts:` 或 `null`，直接省略不用的项。
- 所有相对文件/目录路径都相对于 **YAML 所在目录**，不相对于执行命令的目录。默认状态目录也在 YAML 目录下。示例显式使用 `../state/...`，因此复制 YAML 到其他目录会改变路径位置。
- Windows 路径可以用 `C:/vpn/ca.pem` 或单引号 `'C:\vpn\ca.pem'`，避免双引号中的反斜杠转义。用户名、手机号和域建议加引号，避免纯数字被识别为数字。
- 布尔值使用 `true`/`false`，整数不加引号。时间使用带单位的字符串，如 `15s`、`5m`、`1h`。时间字段统一允许 `1s` 到 `24h`，`0` 不表示禁用。
- 同一节只写一次。下面的场景片段应合并进已有 `auth`、`dns` 等节，不要在文件末尾重复添加同名节。
- 文件必须为 `.yaml`/`.yml`，一个文档、最多 64 KiB。拒绝未知/重复键、类型转换、YAML 锚点/别名、显式标签和明文 `password` 字段。不支持环境变量覆盖或 `${VAR}` 展开。

## 逐项参考

表中“无”表示省略时为空/不配置，“默认路径”按上述相对路径规则解释。EC/aTrust 共用未标明专用的字段。OpenVPN 共用代理、DNS、超时和密码存储设置。网关与证书参数来自 `.ovpn`，不使用 YAML `server` / `tls` 或 EC/aTrust 的认证扩展。

### 客户身份与网关

| 参数 | 类型、默认值与允许值 | 何时填写、作用与限制 |
|---|---|---|
| `schema_version` | 整数，无默认，只允许 `1` | 必填，保留示例值，不是客户端或网关版本号 |
| `id` | 字符串，无默认，1–64 个 ASCII 字母、数字、点、下划线或连字符，首字符为字母/数字 | 必填，客户的固定标识，用于状态及凭据隔离，同一客户日常使用保持稳定 |
| `protocol` | 字符串，无默认，`easyconnect` / `atrust` / `openvpn` | 与 `mode` 至少填一个，选择协议，EC 7.6.3/7.6.7 都填 `easyconnect` |
| `mode` | 字符串，无默认，同 `protocol` | `protocol` 的别名，同时填写必须相同，旧配置不用修改 |
| `ovpn_file` | 路径字符串，默认无 | 仅 OpenVPN 必填，指向 `.ovpn`，文件内部的相对路径以 `.ovpn` 所在目录为基准 |
| `openvpn.insecure` | 布尔，默认省略，`true` / `false` | 仅 OpenVPN 使用。`true` 启用旧 TLS 兼容，`false` 使用默认 TLS 策略，显式填写时优先于 `.ovpn`，省略时沿用文件设置。保留 CA 链、有效期和服务端用途校验，见 [兼容配置](openvpn.md#旧服务端的-tls-兼容) |
| `server` | 字符串，无默认，主机名或 IP，可带 `:端口`，省略端口为 `443` | EC/aTrust 必填，OpenVPN 不填写，使用 `.ovpn` 的 `remote`。不带 `https://`、路径、账号或查询参数，端口 1–65535 |

### 登录方式与交互

| 参数 | 类型、默认值与允许值 | 何时填写、作用与限制 |
|---|---|---|
| `auth.method` | 字符串，默认 `password`。EC 支持 `password` 和 `certificate`。aTrust 支持 `password`、`sms`、`cas`、`oauth2` | 选择主认证方式，登录后的短信、TOTP、图片/点选验证码由网关挑战触发，无需把主认证改成验证码类型 |
| `auth.username` | 字符串，默认无 | EC 和 aTrust 使用密码登录时必填。OpenVPN 只有在 `auth-user-pass` 没有文件名时才需要此字段 |
| `auth.phone` | 字符串，默认无 | 仅 aTrust `sms` 主认证必填，例如 `"13800000000"`，不要写成 YAML 数字 |
| `auth.domain` | 字符串，默认 `""` | aTrust 登录域，必须与网关的认证方式/域组合对应，用 `auth-info` 查到的 `domain` 原样填写，不是业务 DNS 后缀，EC 不使用 |
| `auth.remember_password` | 布尔，默认 `false` | 只适用于密码登录。设为 `true` 后自动读取已存凭据，认证成功后保存密码。设为 `false` 会保留旧条目 |
| `auth.secret_file` | 路径字符串，默认无 | 用密码文件替代交互输入，主要用于后台/容器，读取优先于记住的密码，读取失败不会改用其他来源，若同时开启记住密码，认证成功仍会保存该密码 |
| `auth.totp_secret_file` | 路径字符串，默认无 | 需要程序生成 TOTP 时填写保存种子的文件路径，省略时遇到 TOTP 按提示输入 |
| `auth.certificate_file` | 路径字符串，默认无 | EC `certificate` 主认证必填，PKCS#12（`.p12`/`.pfx`）客户端证书，最多 4 MiB，与网关 CA 文件用途不同 |
| `auth.certificate_password_file` | 路径字符串，默认无 | EC 客户端证书的口令文件，省略会隐藏询问口令，无口令证书交互时留空，文件本身不能是空行 |
| `auth.interactive` | 字符串，默认 `auto`，`auto` / `never` | `auto` 允许在前台终端或管理页面交互，`never` 禁止人工输入。前台运行需要人工输入但无法交互时退出码为 3 |
| `auth.timeout` | 时长，默认 `5m`，`1s`–`24h` | 单次密码/认证交互的等待时间，也受当前初始化截止时间约束，通常保留默认 |
| `auth.captcha_mode` | 字符串，默认 `auto`，`auto` / `ansi` / `file` | `auto` 自动选择普通图片终端显示方式，`ansi` 使用 ANSI，这两种模式的点选验证码使用临时本机网页。`file` 使用原图和文字/坐标输入，必须显式设置 `captcha_file` |
| `auth.captcha_file` | 路径字符串，默认在状态目录下生成 `captcha.png` | 改变验证码原图保存位置，`file` 模式必须填写，即使其他模式可自动选默认路径，设置路径本身不会禁用点选网页 |
| `auth.callback_listen` | 地址字符串，默认 `127.0.0.1:0` | 点选验证码网页监听地址，必须为 IP:端口，`0` 为临时端口，原生一般不改。非回环监听必须指定固定端口和 `callback_url` |
| `auth.callback_url` | URL 字符串，默认按网页实际监听地址生成 | 容器端口映射时填用户浏览器可访问的回环 HTTP 地址，如 `http://127.0.0.1:21999`，只接受回环 IP 和 1–65535 端口，不带账号、查询、片段或业务路径，不是 CAS/OAuth2 的认证回调参数 |

密码、TOTP 种子和证书口令文件均为一个非空文本行，内容最多 4096 字节。保留首尾空格，仅移除末尾换行，不能含内嵌换行或 NUL。按需配置引用，文件内容不要写进 YAML 或命令行。

### 密码保存后端

| 参数 | 类型、默认值与允许值 | 何时填写、作用与限制 |
|---|---|---|
| `credentials.backend` | 字符串，默认 `auto`，`auto` / `age-file` | `auto` 使用当前系统凭据库，没有可用系统凭据库且需要加密文件时选 `age-file`，同时填写 `vault_file`，运行时需独立解锁口令。选择后端本身不启用记住密码 |
| `credentials.ref` | 字符串，省略/空字符串时使用 `id`，最多 128 字节 | 仅需要自定义密码条目标识时填写，它不是密码，也不覆盖客户、网关、账户的身份绑定，通常省略 |
| `credentials.vault_file` | 路径字符串，默认无 | 仅 `age-file` 使用且必填，例如 `secrets/customer-a.age`，每客户单独文件，不要让多个进程共享可写 vault，`auto` 不读取该文件 |

### 代理监听

| 参数 | 类型、默认值与允许值 | 何时填写、作用与限制 |
|---|---|---|
| `listen.socks5` | 地址字符串，默认 `127.0.0.1:1080`，`""` 禁用 | SOCKS5 TCP 入口，客户端用 `socks5h` 传递域名。不支持 UDP/BIND，多客户需不同端口 |
| `listen.http` | 地址字符串，默认 `127.0.0.1:1081`，`""` 禁用 | HTTP/HTTPS CONNECT 代理入口，多客户需不同端口 |

监听地址必须是明确 IP:端口，端口 1–65535，不能写 `localhost` 或 `0`。HTTP 与 SOCKS5 使用不同地址。前台 `run` 至少保留一个入口。后台管理器按组监听，托管客户的这两个地址可以同时关闭，也不会分别绑定客户配置中的端口。`manager import` 用这些地址建立组，以保留旧配置的入口。本机运行通常用 `127.0.0.1`。容器内监听 `0.0.0.0`，主机只发布回环端口。这两个入口没有代理用户名/密码认证，不要随意对局域网开放。

### 客户内部 DNS

| 参数 | 类型、默认值与允许值 | 何时填写、作用与限制 |
|---|---|---|
| `dns.mode` | 字符串，默认 `vpn`，只允许 `vpn` | 通常省略或保持默认，没有 `system`、`direct`、`auto` 等模式 |
| `dns.servers` | 字符串列表，默认 `[]`，最多两个 IPv4 地址 | 省略/空列表时采用网关 DNS，显式列表替代网关下发的 DNS，按主/备用使用，查询仍经 VPN，填 IP，不填端口、域名或 DoH URL |
| `dns.ttl` | 整数秒，默认 `300`，1–86400 | 动态解析缓存时间，不是时长字符串，不能写 `5m`，静态 hosts 不受此 TTL 影响 |
| `dns.hosts` | 字符串到字符串的映射，默认无，最多 256 条 | 将业务域名映射到固定 IPv4 地址，精确名称或 `+.` 后缀，精确优先、最长后缀次之，不增加资源权限，详见后文 |

### 会话与超时

| 参数 | 类型、默认值与允许值 | 何时填写、作用与限制 |
|---|---|---|
| `session.state_dir` | 路径字符串，省略/空字符串时为 YAML 目录下 `state/<id>` | 保存会话、状态及默认验证码/诊断文件，每实例独占。示例显式写 `../state/...`，改 ID 时须同步修改显式路径 |
| `session.setup_timeout` | 时长，默认 `10m`，`1s`–`24h` | 每次会话认证/初始化的截止时间，也用于 `auth-info` 查询，认证较慢时调整，不是总在线时长 |
| `session.dial_timeout` | 时长，默认 `15s`，`1s`–`24h` | 业务连接建立及网络栈启动的截止时间，不是已连接业务的空闲断开时间 |
| `session.reconnect_attempts` | 整数，默认 `3`，范围 0–10 | 每个进程的恢复次数上限，`0` 关闭自动恢复。EC 启动时从旧会话改用保存的密码也计一次。一次断线恢复可先复用会话，再尝试一次密码登录。成功恢复后继续使用剩余次数 |

### 网关 TLS 身份校验

以下 YAML TLS 字段适用于 EC/aTrust。OpenVPN 从 `.ovpn` 读取 CA 和证书，不接受这些字段的非默认覆盖，详见 [OpenVPN 身份校验范围](openvpn.md)。

旧 OpenVPN 服务端使用 YAML `openvpn.insecure: true` 启用兼容，无需修改 `.ovpn`。显式填写 `true` 或 `false` 优先于文件。省略时沿用 `.ovpn` 中的 `tls-cert-profile insecure`，文件也未设置时使用默认 TLS 策略。兼容模式启用 SHA1 证书/握手签名、DHE-GCM 和 RSA-AES 旧套件，保留 CA 链和服务端用途校验，TLS 最低版本保持 1.2。该设置独立于下面的 EC/aTrust `tls.mode`。

| 参数 | 类型、默认值与允许值 | 何时填写、作用与限制 |
|---|---|---|
| `tls.mode` | 字符串，默认 `verify`，`verify` / `pin` / `insecure` | `verify` 校验证书链和主机名，`pin` 用独立取得的公钥指纹替代常规链/主机名校验，`insecure` 跳过身份校验，仅用于明确接受的客户例外 |
| `tls.ca_file` | 路径字符串，默认无 | `verify` 模式下，私有 CA 的 PEM 文件，最多 1 MiB，提供后使用文件中的 CA 集合替代系统根集合，文件需包含该配置涉及的受信任 CA，`pin`/`insecure` 不靠它校验身份 |
| `tls.server_name` | 字符串，默认按实际连接的网关/节点主机名确定 | 仅管理员指定固定的证书身份名/SNI 时填写，例如按 IP 连接而证书签给特定域名，此覆盖会用于该客户的连接，不是业务资源域名 |
| `tls.pins` | 字符串列表，默认 `[]`，最多 8 条 | 仅 `pin` 模式使用，且该模式至少一条，格式 `sha256/` 加 Base64 编码的 SHA-256 SPKI 公钥摘要。指纹从可信渠道取得，其他模式不能填写非空列表 |

### 协议专用参数与调试

| 参数 | 类型、默认值与允许值 | 何时填写、作用与限制 |
|---|---|---|
| `easyconnect.multi_line` | 布尔，默认 `false`，仅 EC | 明确需要探测网关提供的多条线路时开启，选中其他线路可能重新建立一次会话，通常保留默认 |
| `easyconnect.allow_legacy_tls` | 布尔，默认 `false`，仅 EC | 仅在 EC TCPP/L3 数据通道要求 TLS 1.1/RC4 时按需启用。服务器身份仍按 `tls.mode` 校验 |
| `atrust.mac_addresses` | 字符串列表，默认无，每项为合法 MAC 地址，仅 aTrust | 通常省略，使用会话内保存的标识或首次生成的标识，只有客户要求固定标识时填写。已有会话的 MAC 优先，修改配置不会直接覆盖旧会话标识，不修改主机网卡 |
| `atrust.session_refresh` | 时长，默认 `30m`，`1s`–`24h`，仅 aTrust | 会话刷新间隔，通常保持默认，`0` 不受支持 |
| `atrust.nodes_refresh` | 时长，默认 `5m`，`1s`–`24h`，仅 aTrust | 最佳节点刷新间隔，通常保持默认，`0` 不受支持 |
| `debug` | 布尔，默认 `false` | 排障时临时开启目标、DNS 来源和拨号详情，普通失败和资源列表不需要此开关，资源原值导出使用另一个命令行开关 |

## 选择认证方式

aTrust 先执行 `tinyrill auth-info --config profiles/customer.yaml` 查询。该命令不登录。输出的 `auth_type` 与 YAML 的 `auth.method` 对应如下，`domain` 应使用同一项的值，不能把显示名称 `name` 当成域。

| 协议/查询结果 | `auth.method` | 需要补充的配置 |
|---|---|---|
| EC 用户名密码 | `password` | `auth.username`，其他挑战按运行提示完成 |
| EC 客户端证书 | `certificate` | `auth.certificate_file`，口令可交互输入或通过 `certificate_password_file` 提供 |
| aTrust `auth/psw` | `password` | `auth.username`、对应 `auth.domain` |
| aTrust `auth/smsCheckCode` | `sms` | `auth.phone`、对应 `auth.domain`，短信验证码运行时输入 |
| aTrust `auth/cas` | `cas` | 对应 `auth.domain`，按提示打开认证链接并回填响应 |
| aTrust `auth/httpsOauth2` | `oauth2` | 对应 `auth.domain`，按提示打开认证链接并回填响应 |

非密码主认证保持 `remember_password: false`。EC 的 `auth-info` 仅列出客户端支持的方式，不会向网关查询。若 aTrust 返回表格以外的定制认证方式，请先向网关管理员确认是否有兼容的登录方式。后台配置见 [服务运行](service.md)，容器回调和 secret 注入见 [Podman 说明](docker.md)。

## DNS 与连接诊断

`dns.mode` 目前只接受 `vpn`，省略时也使用该值。`dns.servers` 中的查询通过客户 VPN 发送。不启用系统或公共 DNS 回退。

如果某个域名需要固定解析到指定 IPv4 地址，可以在对应的客户配置中添加静态映射。

```yaml
dns:
  mode: vpn
  hosts:
    "portal.apps.internal": "10.0.0.20"
    "+.apps.internal": "10.0.0.10"
```

精确名称优先于后缀。多个后缀命中时选择最长后缀。上例的 `portal.apps.internal` 使用 `10.0.0.20`，`apps.internal`、`dev.apps.internal`、`a.b.apps.internal` 使用 `10.0.0.10`，`notapps.internal` 不匹配。比较忽略大小写及一个结尾的点。规范化后重复的规则拒绝加载。只接受 ASCII 主机名和 IPv4 值，不接受 `*.`、正则、URL、端口、IPv6 或另一个域名作为值。

显式映射优先于本实例的缓存、网关资源映射和 VPN DNS，不发起 DNS 查询。未命中时继续原有解析流程。配置只影响所属客户，修改后重新连接生效。主机 hosts、系统 DNS 和其他代理配置保持不变。HTTP Host 和 TLS 使用的目标域名仍由应用保留。映射不新增资源权限，目标仍需满足网关下发的域名或 IP/协议/端口授权。

启动时 stderr 显示 `DNS ready`，列出静态映射数、网关映射数和可用 VPN DNS 服务器数。这表示解析能力已配置，不表示已探测业务可达性。普通日志会显示代理失败阶段。`stage=dns` 为解析失败，`stage=authorization` 为资源授权拒绝，`stage=dial` 为建立 VPN 业务连接失败，`stage=session` 为会话不可用，`stage=http` 为 HTTP 转发失败。同一实例、阶段、目标和错误在 30 秒内限频，下一次输出的 `suppressed` 记录期间省略次数。仅静默期间不会补发汇总。

`debug: true` 额外输出代理收到的目标、DNS 命中的来源/地址、VPN DNS 服务器和拨号成功信息，并关闭上述失败限频。正常取消不作为普通错误。日志不包含认证正文或数据包，但目标域名/IP 属于客户网络信息，分享前自行筛选。`stdout` 继续仅输出 JSON 状态事件。与 mihomo 联用的排障步骤见 [多客户与 mihomo](mihomo.md)。

## 凭据与会话

Windows 使用当前用户的 Credential Manager，macOS 使用 Keychain（需启用 CGO 编译），Linux 使用已解锁的 Secret Service 并通过本地 Unix D-Bus 连接。服务不可用时会报错。选择 `age-file` 时，每个客户使用单独的 `vault_file` 和独立解锁口令。

执行这些命令前请先停止对应连接。前三条命令分别查询密码的保存状态、设置密码和删除已存密码，不会显示密码原文。最后一条命令清除本地会话。

凭据命令用于密码认证。若 OpenVPN 通过 `auth-user-pass 文件名` 读取账号和密码，请直接管理该文件。

```sh
tinyrill credentials status --config profiles/customer.yaml
tinyrill credentials set --config profiles/customer.yaml
tinyrill credentials delete --config profiles/customer.yaml
tinyrill session clear --config profiles/customer.yaml
```

认证成功但凭据保存失败时仍可运行，会明确提示未保存。`remember_password: false` 不删除已有条目，`credentials delete` 才删除。`session clear` 单独清除会话复用数据。状态目录和 age 文件由应用收紧为 Unix 0700/0600 或 Windows 当前用户专属 DACL。部署方注入的只读 secret 文件由部署方管理权限，程序只检查类型和大小。

EC 会优先复用会话。若网关明确要求重新认证，或复用旧会话时资源接口返回 HTTP 200 但缺少 `Resource` 根元素，开启 `auth.remember_password: true` 且有恢复次数时，会从配置的网关发起一次新的密码登录。状态流显示 `reconnecting` 和原因 `saved_session_unusable`。网络中断按退避策略恢复，网关拒绝密码时退出 4，短信和验证码仍按 `auth.interactive` 处理。旧会话和新登录都缺少 `Resource` 时保留解析错误，退出 5。

### 验证码与外部登录

普通图片验证码在终端展示并保存受保护原图。点选验证码使用一次性回环网页，支持清除、刷新及取消。file 模式通过原图和坐标 JSON（如 `[[12,34],[56,78]]`）交互。坐标按原图像素，最多 16 点。前台 `run` 在 `auth.interactive: never` 或没有可用终端时，遇到人工认证会返回退出码 3。托管连接可通过管理页面或 `connection auth` 完成认证。CAS/OAuth2 链接由用户在浏览器打开，回填受支持流程的响应，终端不会自动执行网关程序。

## 连接状态与授权资源

前台运行时，标准输出（`stdout`）提供 JSON 状态事件，标准错误（`stderr`）用于诊断和交互。`status.json` 记录客户 ID、会话代次、连接状态、进程 ID 和时间。请勿公开认证链接和验证码图片。断线恢复后会重建解析缓存和网络栈，应用需要重新建立 TCP 连接。

EC 和 aTrust 连接就绪或恢复后默认展示全部授权资源。前台运行时查看 stderr，后台运行时在管理页面点击对应连接的“授权资源”。已有配置省略下列字段时也使用这些默认值。

```yaml
resources: full
debug: false
diagnostics:
  auth: false
  resource: false
  resource_values: false
```

| 客户 YAML 字段 | 本次启动的命令行选项 | 作用 |
|---|---|---|
| `resources` | `--resources full` | `full` 展示全部，`summary` 最多展示 20 条去重记录，`none` 关闭展示 |
| `debug` | `--debug` | 记录详细代理和 DNS 日志 |
| `diagnostics.auth` | `--auth-debug` | 生成认证和连接诊断报告 |
| `diagnostics.resource` | `--resource-debug` | 记录资源字段名和类型 |
| `diagnostics.resource_values` | `--resource-debug-values` | 保存可能含鉴权信息的资源原始数据，同时生成字段结构报告 |

`run`、`connection start` 和 `connection restart` 都接受这些选项。明确指定的选项优先于 YAML，例如 `--auth-debug=false` 临时关闭认证诊断。资源展示不影响授权、路由或诊断文件生成。若要停止保存原始数据，需关闭 `resource_values`。已生成的文件会保留。

列表包含域名、IPv4 地址或范围、协议、端口和资源说明。前台的 `permitted` 表示规则允许 TCP，UDP/ICMP 标为 `unsupported`。网关授权情况无法确认实际可达性。资源信息属于客户网络信息，保存 stderr 日志时按内部资料管理。

`RESOURCE` 列分别显示以下非空字段。续行与第一行对齐。

| 协议 | 网关字段 | 展示标签 |
|---|---|---|
| aTrust | `data.appList.data.appInfo[].name` | `Group name` |
| aTrust | `data.appList.data.appInfo[].description` | `Group description` |
| aTrust | `data.appList.data.appInfo[].apps[].name` | `Name` |
| aTrust | `data.appList.data.appInfo[].apps[].description` | `Description` |
| EC | `Resource/Rcs/Rc/@name` | `Name` |
| EC | `Resource/Rcs/Rc/@note` | `Note` |

名称为空时，非空描述或备注会直接显示。名称和描述同时有值时两者都显示，即使文字相同也不互相覆盖。所有说明字段都为空时显示 `-`，地址仍保留。同一资源展开出的域名、单个 IP、IP 范围、CIDR 或网关 DNS 对应的 IP 继承其说明。相同目标/协议/端口但任一说明字段不同的条目分别展示，去重仅影响显示。

上述文本不参与授权匹配或隧道选择。资源模型保留完整文本，展示时修剪首尾空白、过滤终端控制字符，每个字段最多显示前 256 个字符，超长追加 `...`。EC XML 实体正常解码，不额外猜测 URL 编码。正常展示无需开启 debug，原值诊断仍可用于查看完整文本。

如需了解资源名称缺失、登录失败或断线的原因，请阅读[故障排查](troubleshooting.md)。其中包括各类诊断开关、报告保存位置和退出码。
