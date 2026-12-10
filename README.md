# tinyrill

面向多客户场景的 EC / aTrust / OpenVPN 精简客户端，fork 自 [zju-connect](https://github.com/Mythologyli/zju-connect)。支持前台单连接和后台多连接管理，每个连接进程服务一个客户，通过 HTTP 代理和 SOCKS5 TCP CONNECT 提供访问；应用选择和系统流量接管交给上层代理软件。

[连接组与后台管理](docs/manager.md)支持按组提供代理地址、组内分流、后台认证、Windows 托盘和登录后自动启动。

使用 [OpenVPN 模式](docs/openvpn.md)时，配置 `mode: openvpn` 和 `ovpn_file`。该模式支持部分 `.ovpn` 指令，使用用户态网络栈，不创建系统 TUN，也不修改主机路由或 DNS。OpenVPN 模式不检查应用资源 ACL。

## 运行

第一次使用先看 [配置选择指南与全部参数](docs/configuration.md)：示例用中文标记必须修改、按需配置和保持默认的项；运行包自己的 README 也包含日常配置、特殊认证和多客户指引，无需下载验证附件才能完成基本配置。

复制并修改 [客户 A / EC](examples/customer-a-ec.yaml)、[客户 B / EC](examples/customer-b-ec.yaml)、[客户 C / aTrust](examples/customer-c-atrust.yaml) 或 [OpenVPN](examples/customer-openvpn.yaml)。配置中的服务器和用户名都是占位符。

```sh
tinyrill config-check --config customer.yaml
tinyrill auth-info --config customer.yaml
tinyrill run --config customer.yaml
```

`run` 前台运行，Ctrl+C 关闭当前客户连接。相对路径以 YAML 文件所在目录为基准。未知字段、重复键、类型不匹配、YAML 标签/别名和明文 password 字段都会被拒绝。旧 TOML、密码命令行参数和环境变量覆盖已删除。

后台管理模式使用 `tinyrill manager ui` 打开本地管理页面；Windows 可执行 `./tinyrill.exe tray start`，也可以直接双击程序打开托盘。登记已有客户 YAML 后，按组设置代理入口，并分别启动和认证连接。迁移旧端口、组规则及登录启动设置见[后台管理说明](docs/manager.md)。

aTrust 的 `auth-info` 查询网关支持的认证域和方式，不执行登录。EC 的该命令只列出本实现的主认证方式，并明确标记未进行网关发现。用户名/密码以外还保留短信、TOTP、图片/点选验证码、CAS/OAuth2 和 EC 客户端证书的协议路径；客户定制认证需实测。

前台模式默认监听回环地址，每个客户使用独立端口；托管模式由组持有端口。两种模式都保留独立的客户状态目录和凭据标识，同一状态目录的第二个进程会被拒绝。前台标准输出为 JSON 状态事件，诊断和交互显示在标准错误。`ready` 表示连接初始化完成；托管模式另行记录组入口状态。实际业务权限仍由网关资源决定。

连接就绪后默认展示最多 20 条授权资源及代理监听地址。添加 `--resources full` 查看完整列表，或 `--resources none` 关闭展示。`RESOURCE` 列分别显示 aTrust 的应用名称/描述、分组名称/描述，或 EC 的名称/备注；名称为空时仍显示非空描述或备注，所有说明字段都为空才显示 `-`。各字段独立保留，不参与授权匹配。列表说明授权范围，未探测业务可达性；UDP/ICMP 条目不能通过当前 TCP 代理访问。

遇到密码过期或未知认证步骤时，可添加 `--auth-debug`，将有限认证元数据写入私有 `auth-debug.json`，登录失败也会保留；见 [认证阶段诊断](docs/auth-diagnostics.md)。该开关不实现密码过期判定或改密。

需要排查资源字段时，可使用 `--resource-debug` 导出省略字段值的结构样本。使用方法见[配置指南](docs/configuration.md)。

使用 `--resource-debug-values` 会将完整资源分支写入状态目录。aTrust 保存为 `resource-values.json`，EC 保存为 `resource-values.xml`。普通 debug 和结构诊断不会启用原值导出。请勿公开包含客户资源信息的文件。

## 认证与密码

密码通过终端隐藏输入；无人值守时可设置 `auth.secret_file`，由部署方提供只读文件。文件包含一行密码，末尾换行会移除，密码本身的空格会保留。TOTP 种子和证书口令分别用 `totp_secret_file`、`certificate_password_file` 引用。

`auth.remember_password` 默认关闭，关闭时不读取或写入保存的密码。显式开启后，原生 `credentials.backend: auto` 使用当前用户的系统凭据库，不可用时明确报错。也可显式选择 `age-file` 并设置 `vault_file`；该方式需要单独的隐藏解锁口令，不用于无人值守。

```sh
tinyrill credentials status --config customer.yaml
tinyrill credentials set --config customer.yaml
tinyrill credentials delete --config customer.yaml
tinyrill session clear --config customer.yaml
```

凭据命令不会输出密码。忘记密码与清除会话是两个独立操作。保存记录绑定客户、协议、服务器、域和账户，换服务器或账户不会自动复用旧密码。自动保存发生在认证完成之后。

普通图片验证码支持 ANSI 彩色显示及 iTerm 内联图片，同时写入受保护的原图。点选验证码通过终端提供的一次性本机链接操作，也可配置 `captcha_mode: file` 和 `captcha_file` 使用原图加离线坐标 JSON。EC 开启 `auth.remember_password` 并保留重连次数时，若网关结束会话，或复用旧会话时资源响应缺少 `Resource`，会用保存的密码重新登录一次。密码被拒绝时退出，后台遇到人工挑战返回 `waiting_auth`。断线日志采集见[认证阶段诊断](docs/auth-diagnostics.md)。

## 网络和 TLS

前台单连接模式的业务请求经当前客户的 VPN；托管模式由组规则选择成员连接或显式配置的 `DIRECT`/`REJECT`。选中 VPN 后，未授权资源、不支持的 IPv6、DNS 失败或会话断开都会返回错误，无本地直连或公共 DNS 兜底。业务域名使用所选连接的网关资源及 VPN 内 DNS；可用 `dns.servers` 指定通过该 VPN 访问的解析器。`dns.mode` 目前只接受 `vpn`。可通过每客户的 `dns.hosts` 配置精确域名或 `+.` 后缀到 IPv4 的静态映射，精确优先、最长后缀次之；映射不新增资源权限。网关控制连接通过系统网络访问，实际路径受系统路由和外部分流规则影响，也可以经另一个 VPN 到达服务端。配置与日志见 [参考](docs/configuration.md)，路径配置及 IP/域名结果不同的排障见 [mihomo 指引](docs/mihomo.md)。

SOCKS5 客户端应使用 `socks5h` 传递域名。仅支持 TCP CONNECT；没有 SOCKS5 UDP/BIND、系统 TUN、Shadowsocks、主机路由/DNS 修改或通用端口转发。保留 VPN L3 所需的 gVisor 用户态栈和内部 UDP/DNS。

EC/aTrust 默认验证 TLS 证书链与主机名。私有网关可配置 `tls.ca_file`，或使用从可信渠道取得的 `sha256/<base64 SPKI digest>` 配置 `tls.mode: pin` 与 `tls.pins`。不自动信任服务器从未验证连接下发的证书。OpenVPN 从 `.ovpn` 读取 CA，验证证书链和服务端用途；支持范围及额外身份限制见 [OpenVPN 说明](docs/openvpn.md)。

需要旧 OpenVPN TLS 兼容时，可在该客户 YAML 中设置 `openvpn.insecure: true`，启用 SHA1 证书/握手签名及 DHE-GCM 等旧套件，仍保留 CA 校验。YAML 显式填写 `true` 或 `false` 时优先；省略时沿用 `.ovpn` 中的 `tls-cert-profile insecure` 设置。配置示例、适用范围见 [旧服务端的 TLS 兼容](docs/openvpn.md#旧服务端的-tls-兼容)。

继承的 EC TCPP/L3 数据通道需要 TLS 1.1/RC4。只有明确设置 `easyconnect.allow_legacy_tls: true` 才会尝试，仍执行所选身份校验。`tls.mode: insecure` 是另一项显式例外，两者不互相隐含；这些例外不应成为所有客户的默认配置。

## 构建与验证

构建工具链固定为 Go 1.27.4。Windows / Linux 使用普通 Go 构建；macOS 系统凭据后端需要启用 CGO 并链接系统 Security Framework，不通过携带密码的子进程命令调用 Keychain。

```sh
go test -count=1 -timeout=120s ./...
go build -trimpath -o tinyrill .
```

Windows 输出文件名使用 `tinyrill.exe`。系统凭据集成测试默认跳过；设置 `TINYRILL_TEST_NATIVE_CREDENTIALS=1` 后只创建、更新和清理随机命名的虚构测试条目。该开关不包含秘密。

退出码：0 正常停止或成功；2 配置或监听冲突；3 需要人工认证；4 网关拒绝认证；5 连接失败；6 状态或凭据存储失败。进程管理器应对 3/4 停止自动重启，避免造成认证循环。

配置详解见 [YAML 与认证](docs/configuration.md)；容器见 [rootless Podman](docs/docker.md)；多客户分流见 [mihomo 示例](docs/mihomo.md)。[构建与候选发布](docs/releasing.md) 将精简运行包、同平台验证附件和对应源码分别归档；SBOM、扫描报告、完整文档与验收脚本在验证附件中，运行时无需加载。

## 来源与许可证

基于 zju-connect 提交 `8576e7a16076c4175d6dbe276573a353cf7260be`，保留其 Git 历史及 [AGPL-3.0 许可证](LICENSE)。协议代码还继承 EasierConnect 等上游贡献，保留相应源码中的版权声明。发布和分发时须一并提供对应源码、修改记录和许可证材料。
