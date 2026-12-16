# 常见问题与故障排查

先确认连接的运行方式。管理页面中的连接使用组端口，前台 `run` 使用客户配置中的端口，容器使用发布到主机的端口。下文命令假设 `tinyrill` 位于 PATH 中。在解压目录中，Windows PowerShell 使用 `.\tinyrill.exe`，Linux 和 macOS 使用 `./tinyrill`。

## 页面打不开或连接无法启动

| 现象 | 处理方法 |
|---|---|
| 页面提示无法连接后台或没有访问权限 | 从 Windows 托盘重新打开，或运行 `tinyrill manager ui`。不要复制其他会话的管理链接 |
| 更新程序后界面仍然是旧版 | 在方便断开连接时执行 `tinyrill manager stop`，再用新程序打开管理页面。管理器运行期间会继续使用原进程内嵌的页面 |
| 组显示 `listener_error` | 检查 HTTP 和 SOCKS5 地址是否相同、端口是否被其他组或前台进程占用。修改组地址后更新应用的代理设置 |
| 状态目录已被占用 | 停止同一客户的其他实例，检查不同 YAML 是否指定了相同的 `session.state_dir`。不要通过删除锁文件强行启动 |
| 连接已登记但没有启动 | 检查自动连接开关。手动停止会暂停自动连接，点击“启动”可恢复 |
| 组显示“正在监听”，应用却无法访问 | 在“日志”中确认实际命中的规则和目标连接，再检查该连接是否已就绪。组监听期间，成员仍可能在等待认证 |

检查单条配置时运行 `tinyrill config-check --config profiles/customer.yaml`。检查管理器的登记项和组配置时使用 `tinyrill manager config-check`。详见[管理目录与日志](manager.md#日志与文件位置)。

## 登录失败或等待认证

- **aTrust 认证域不匹配**。先执行 `tinyrill auth-info --config profiles/customer.yaml`，从同一个返回项中选择认证方式和 `domain`。具体对应关系见[认证方式](configuration.md#选择认证方式)。
- **需要输入密码或验证码**。托管连接使用“认证”按钮或 `tinyrill connection auth --id alpha-office`。前台运行需要可交互的终端。配置了 `auth.interactive: never` 时，先改为 `auto` 再重连。
- **密码已修改或会话已过期**。停止相应连接后，按需要清除本地会话或删除旧密码。[凭据命令](configuration.md#凭据与会话)分别管理这两类数据。若账号要求修改密码，请通过网关提供的方式处理。
- **证书不受信任**。EC 和 aTrust 请核对网关主机名、系统时间及 `tls.ca_file` 指向的 CA。OpenVPN 请检查 `.ovpn` 中的 CA、证书与私钥。旧算法兼容选项及其限制见 [OpenVPN 指南](openvpn.md#旧服务端的-tls-兼容)。

### 记录登录和握手过程

后台运行时可执行 `tinyrill connection restart --id customer-a --auth-debug --resources none`，将 `customer-a` 换成实际连接 ID。也可以在管理页面的“运行设置”中勾选“认证诊断报告”，保存并重新连接，排查结束后关闭该选项。

如需前台运行，先停止使用同一状态目录的托管连接。如果托管配置将两个 `listen` 地址都关闭了，先为前台运行安排一个空闲的回环端口。

```sh
tinyrill run --config profiles/customer.yaml --auth-debug --resources none
```

`--auth-debug` 临时开启本次运行的诊断，无需打开 YAML 中的 `debug`。终端或管理页面的“运行设置”会显示 `session.state_dir` 下的 `auth-debug.json` 路径。初次登录失败时也会保留已采集的事件。如果复用了有效会话，可能没有新的密码认证记录。

1. 发生问题后先保存报告。再次开启认证诊断会覆盖上一次报告。关闭诊断时已有报告仍会保留。
2. 核对 `started_at`、`updated_at`、版本和提交号，确认报告属于本次运行。出现保存失败提示时，检查目录权限与磁盘空间。
3. 查看相应协议的字段。`truncated` 表示记录达到采集上限，`dropped_events` 记录被移除的旧事件数量。

| 协议 | 重点查看 |
|---|---|
| EC、aTrust | 最近 64 个事件。检查请求阶段、HTTP 状态、返回码、`nextService` 和响应字段结构。`text_signals` 是关键词提示，是否需要改密还应结合网关提示确认 |
| OpenVPN | 最近 128 个事件。先看 `failure` 和 `first_transport_failure`，再看传输统计、证书校验与握手阶段。详见[握手日志](openvpn.md#连接与握手日志) |

### EC 运行一段时间后断开

在 Windows PowerShell 中可以保留各次连接的状态和时间，同时在终端完成交互。

```powershell
.\tinyrill.exe run --config .\profiles\customer.yaml --auth-debug --resources none | Tee-Object -FilePath .\ec-status.jsonl
```

对照状态流末尾的 `generation`、`state` 和 `reason`，检查诊断中的 `/por/update_session.csp` 保活记录与 `/por/rclist.csp` 资源响应。`missing_resource` 表示响应缺少 `Resource` 根元素，`format` 可帮助区分 XML 和 HTML。开启记住密码且仍有恢复次数时，`saved_session_unusable` 表示客户端正在尝试用已保存的密码重新登录。

## 已就绪但业务无法访问

“已就绪”表示当前连接完成初始化。先确认应用确实使用预期的代理地址，再按日志中的失败阶段排查。

| 日志字段 | 建议检查 |
|---|---|
| `stage=dns` | 应用提交的是域名还是 IP，所选 VPN 内的 DNS 是否可用，`dns.hosts` 是否匹配 |
| `stage=authorization` | EC 或 aTrust 授权的域名、地址范围、协议和端口是否包含目标 |
| `stage=dial` | 当前 VPN 到目标的网络路径、目标服务监听端口和拨号超时 |
| `stage=session` | 连接是否断开、正在重连或等待认证 |
| `stage=http` | HTTP 代理转发阶段的错误及目标服务响应 |
| `request rejected by group rules` | 检查规则顺序和默认动作，确认请求有没有匹配 `REJECT` |

临时开启 YAML 的 `debug: true` 并重新连接，可以查看代理收到的目标和 DNS 来源。排查后恢复默认设置。若 IP 可用但域名失败，参阅 [mihomo 与域名解析](mihomo.md#ip-可用但域名访问失败)。

## 授权资源缺少名称或描述

EC 和 aTrust 连接就绪后默认显示全部资源。使用 `--resources summary` 最多显示 20 条，使用 `--resources none` 关闭展示。后台可在“授权资源”中查看列表，在“运行设置”中修改展示方式。名称、分组、描述和备注用于显示，访问权限以网关下发的目标与协议为准。

需要定位字段时，优先使用仅记录结构的命令。

```sh
tinyrill run --config profiles/customer.yaml --resource-debug
```

`resource-fields.json` 保存字段路径、类型和采样状态，省略字段原值。EC 检查 `Resource/Rcs`，aTrust 检查 `data.appList.data.appInfo`。`scope_found: false` 表示未取得对应分支，`filtered_names` 表示有字段名被过滤。检查 `captured_at` 和终端保存提示，以免误读旧文件。

**完整原值仅供本地检查。** `--resource-debug-values` 会同时生成结构报告和原值文件。aTrust 写入 `resource-values.json`，EC 写入 `resource-values.xml`。原值可能包含内网地址、业务名称、鉴权或单点登录信息。请勿上传这些文件。普通 `debug` 和 `--resource-debug` 都不会开启原值导出。

## 前台进程退出码

| 退出码 | 含义 | 下一步 |
|---|---|---|
| 0 | 命令成功或正常停止 | 无需处理 |
| 2 | 配置无效或监听冲突 | 检查 YAML、路径和端口 |
| 3 | 需要人工认证 | 在可交互环境中重新连接 |
| 4 | 认证被拒绝 | 核对账号、认证域和凭据 |
| 5 | 连接失败或恢复次数用尽 | 查看上方的日志阶段和网关状态 |
| 6 | 状态目录或凭据存储错误 | 检查目录权限、独占锁和系统凭据服务 |

遇到 3 或 4 时请停止自动重启，避免反复请求验证码或尝试无效密码。

## 提交反馈前

提供 `tinyrill version` 输出、运行方式、协议、出错阶段、复现步骤和必要的脱敏日志片段。将域名、IP、账户、连接 ID 和路径替换为一致的虚构值。管理页面的“复制全部”会包含当前筛选条件以外的日志。

不要公开原始配置、会话目录、管理链接、凭据、验证码、证书私钥、资源原值或完整抓包。OpenVPN 诊断可能包含本机、服务器和隧道网络地址。若发现安全漏洞，请按[安全问题报告指南](../SECURITY.md)私下反馈。
