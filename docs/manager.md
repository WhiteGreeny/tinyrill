# 连接组与后台管理

每条连接使用一份 YAML 配置，独立运行和认证。连接组提供应用使用的 HTTP 和 SOCKS5 代理地址，再按规则把请求交给组内的连接。一条连接可以同时加入多个组。

需要让未设置代理的应用也使用连接组时，参见 [TUN 与系统分流](tun.md)。系统接管默认关闭。仅处理系统流量的组可以关闭两个代理端口。

本页截图均来自 tinyrill 管理页面。连接、路径、地址和日志使用模拟数据。

## 从第一条连接开始

1. 按[配置指南](configuration.md)准备客户 YAML。为每条连接设置不同的 `id` 和状态目录。需要在页面输入密码或验证码时，保留 `auth.interactive: auto`。
2. 在 Windows 双击 `tinyrill.exe`，或执行 `tinyrill manager ui`。直接运行 `tinyrill` 也会打开管理页面。管理器已启动时会复用当前进程。
3. 在“连接”页面点击“登记连接”，输入 YAML 的完整路径，加入 `default` 组。勾选“管理端启动时自动连接”会在登记后立即连接。取消勾选时需要手动点击“启动”。
4. 出现“等待认证”时，点击该行的“认证”。连接就绪后，到“连接组”页面复制代理地址，填入应用的代理设置。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/screenshots/connections-dark.png">
  <img src="../assets/screenshots/connections-light.png" alt="五条模拟连接中有三条就绪，delta-office 正在等待认证，lab-network 已停止" width="100%">
</picture>

上图中，`3/5` 表示五条连接中有三条已就绪。`beta-dev` 同时属于 `default` 和 `development` 两个组。配置文件路径和底部的代理地址都可以点击复制。

### 查看授权资源与修改运行设置

在“连接”页面点击对应客户的“授权资源”。EC 和 aTrust 默认展示全部资源，可按名称、描述、域名或 IP 搜索，按协议、端口筛选，点击目标地址即可复制。摘要模式只在前 20 条中筛选。连接恢复后列表自动更新，断开后管理器清除列表。管理日志记录更新时间和条目数量，不写入整份列表。

点击“运行设置”查看当前生效的选项及客户 YAML 中的设置。展开“本地诊断文件”可查看报告路径和最后修改时间，重新打开窗口可刷新文件信息。原始数据可能包含鉴权信息，排查结束后请关闭保存选项。

- “保存”更新已登记的客户 YAML，下次启动时生效。保存时会保留字段顺序和注释，缩进等格式可能调整。配置文件所在目录需要允许写入。
- “保存并重新连接”只重启当前连接。连接已停止时，可以选择“保存并启动”。
- 只想在本次运行中调整设置时，使用下面的命令。自动恢复沿用本次指定的参数，手动重新启动时重新读取 YAML。已运行的连接请使用 `restart`。

```sh
tinyrill connection start --id customer-a --resources summary
tinyrill connection restart --id customer-a --auth-debug --resources none
tinyrill connection restart --id customer-a --auth-debug=false --resource-debug
```

参见[运行选项与默认值](configuration.md#连接状态与授权资源)。

### 完成认证

管理页面支持输入密码、短信验证码、TOTP 动态口令、图片验证码和点选验证码。需要外部登录时，按提示打开认证页面并回填响应。认证请求有有效期，页面关闭后可以在截止时间前重新打开继续操作。

![delta-office 的模拟密码认证窗口，密码框为空](../assets/screenshots/authentication.png)

提交后，继续处理网关要求的下一步认证，直到连接就绪。如果配置了 `auth.interactive: never`，遇到人工认证时连接进程会退出。请修改配置后重新连接。

### 停止或重新连接

| 操作 | 影响 |
|---|---|
| 关闭页面 | 管理器与连接继续运行 |
| 停止一条连接 | 该连接上的业务中断，引用它的所有组都会受到影响。其他连接继续工作 |
| 重连 | 重新读取该连接的 YAML，原有 TCP 连接需要应用重新建立 |
| 停用组 | 关闭这个组的代理端口和已有 TCP 连接。成员连接和其他组继续工作 |
| 移除登记 | 停止该连接，移除组内成员引用和指向它的规则，指向它的默认动作改为拒绝 |
| 点击“停止后台”、从 Windows 托盘退出或运行 `tinyrill manager stop` | 关闭组入口，断开所有托管连接并退出管理器 |

手动停止会暂停该连接的自动启动，管理器重启后仍保持停止。手动启动、重连或重新启用自动连接可解除暂停。

## 默认组与代理地址

首次启动时，管理器创建 `default` 组。首次向没有成员和规则、默认拒绝的组登记连接时，该连接通常会成为默认出口。正在接管或设为随管理器启动的 TUN 所引用的组会保留原来的默认动作。继续添加成员不会自动改变出口，请根据需要设置规则。

| 应用选择的代理类型 | 默认地址 |
|---|---|
| SOCKS5 TCP CONNECT | `127.0.0.1:1080` |
| HTTP 或 HTTPS CONNECT | `127.0.0.1:1081` |

组端口可以在成员连接认证或重连期间保持监听。如果请求选中的连接尚未就绪，请求会失败，其余连接可以继续使用。代理没有用户名和密码认证，建议仅监听回环地址。

托管模式下，代理端口由组持有，客户 YAML 中的 `listen.socks5` 和 `listen.http` 可以都设为 `""`。前台 `run` 使用客户配置中的端口，至少保留一个地址。`config-check`、`auth-info`、凭据和会话命令都接受关闭两个端口的托管配置。

## 组规则

在“连接组”页面选择“新建连接组”或“编辑”。可以分别设置两个代理地址、成员、默认出口和有序规则。默认组可以编辑和停止，不能删除。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/screenshots/groups-dark.png">
  <img src="../assets/screenshots/groups-light.png" alt="default 组根据域名和网段进行分流，development 组使用另一组端口" width="100%">
</picture>

### 按照示例设置分流

以图中的 `default` 组为例，先登记三份配置，分别将 `id` 设为 `alpha-office`、`beta-dev` 和 `gamma-cloud`。勾选这三个成员，将“默认出口连接”设置为“拒绝（REJECT）”。

![编辑 default 组的成员、默认出口和三个匹配条件](../assets/screenshots/group-edit.png)

在下方输入框依次添加 `*.alpha.example`、`*.beta.example` 和 `10.30.0.0/16`，分别选择对应的连接。点击已有规则可展开编辑规则名称、匹配条件和顺序。还可以输入单个域名或用逗号分隔的端口。取消某个成员后，页面会将指向它的规则和默认动作改为 `REJECT`，保存前请检查提示。

| 应用发出的请求 | 匹配规则 | 结果 |
|---|---|---|
| `oa.alpha.example:443` | `alpha` | 通过 `alpha-office` 访问 |
| `api.beta.example:443` | `beta` | 通过 `beta-dev` 访问 |
| `10.30.8.12:5432` | `cloud` | 通过 `gamma-cloud` 访问 |
| `other.example:80` | 默认动作 | 拒绝请求 |

新请求使用保存后的规则。只改变成员和规则时，组端口和已有 TCP 连接保持不变。修改监听地址、停止组或删除组时，该组已有连接会关闭。

### 使用 YAML 管理组

[组配置示例](../examples/group-default.yaml)与上图的 `default` 组一致。将文件复制为 `profiles/group.yaml`，根据现有登记项修改成员 ID 和目标。`group put` 会替换同名组的完整配置，应用前请先核对现有设置。

```sh
tinyrill group list
tinyrill group put --file profiles/group.yaml
```

| 字段 | 含义 |
|---|---|
| `id` | 组标识。连接和组均不能使用保留名称 `DIRECT`、`REJECT`、`all` |
| `listen.socks5`、`listen.http` | 明确的 IP 和端口。组文件中留空或省略某个地址会关闭对应入口 |
| `members` | 已登记的连接 ID 列表 |
| `rules` | 按顺序选择第一个匹配项 |
| `rules[].domain` | 精确域名，忽略大小写和末尾点 |
| `rules[].domain_suffix` | 域名自身及其子域名。YAML 中写 `alpha.example`，页面显示 `*.alpha.example` |
| `rules[].cidr` | IPv4 网段，只匹配请求本身携带的 IP |
| `rules[].ports` | 端口整数列表，省略或空列表表示不限。可单独使用，也可以与一个地址条件同时匹配 |
| `rules[].protocol` | `tcp` 或 `udp`。省略时不限，HTTP 和 SOCKS5 入口只接收 TCP |
| `rules[].target`、`default` | 组内连接 ID、`DIRECT` 或 `REJECT`。省略默认动作时拒绝请求 |
| `disabled` | `true` 表示停用组并保留成员连接。先解除运行中或随管理器启动的 TUN 对该组的引用 |

管理器最多登记 64 条连接和 64 个组。每组最多 256 条规则，每条规则最多填写 64 个端口，端口范围为 1–65535。

一条规则至少需要一个匹配条件，至多选择 `domain`、`domain_suffix`、`cidr` 中的一项。域名请求先选择连接，再由该连接解析。管理器不会为了匹配网段而提前查询系统 DNS。EC 和 aTrust 继续检查网关授权，OpenVPN 的实际可达范围由隧道与服务端决定。

只有 `DIRECT` 明确选择系统网络。选中的 VPN 不可用或拒绝目标时，不会自动切换连接或直连。VPN 请求使用连接的 `session.dial_timeout`，`DIRECT` 请求的超时为 30 秒。如果两个客户使用相同地址，可给它们分配不同的组端口，详见 [mihomo 示例](mihomo.md)。

## 迁移已有前台配置

如果希望继续使用应用中配置的旧代理端口，先停止对应的前台进程，在登记时勾选“迁移并接管，保留原代理端口”，或者使用以下命令。示例假定客户 ID 为 `alpha-office`。

```sh
tinyrill manager import --config profiles/alpha-office.yaml
tinyrill connection start --id alpha-office
tinyrill connection auth --id alpha-office
```

首次迁移可复用尚未配置成员和规则的默认组，后续迁移通常建立 `legacy-客户ID` 单连接组。原有 HTTP 和 SOCKS5 地址会保留，包括关闭的入口。原文件、相对路径基准、状态目录和凭据标识保持不变。

如果应用可以改用现有组端口，使用普通登记或 `connection add` 即可。已经登记的连接无需重复登记。

## 命令行管理

下列示例假设 `tinyrill` 可从 PATH 运行。在解压目录中，Windows PowerShell 使用 `.\tinyrill.exe`，Linux 和 macOS 使用 `./tinyrill`。

### 登记和启动

```sh
tinyrill manager start
tinyrill connection add --config profiles/alpha-office.yaml
tinyrill connection start --id alpha-office
tinyrill connection auth --id alpha-office
```

`connection add` 默认加入 `default`，可以用 `--group development` 指定已有组。命令行登记时加 `--auto-connect` 可自动启动。`connection auth` 处理当前连接的认证请求。使用 `tinyrill manager help` 查看全部命令。

### 常用操作

| 需求 | 命令 |
|---|---|
| 查看管理器状态或打开页面 | `tinyrill manager status` 或 `tinyrill manager ui` |
| 查看连接和组 | `tinyrill connection list` 或 `tinyrill group list` |
| 重新连接 | `tinyrill connection restart --id alpha-office` |
| 停止一条或全部连接 | `tinyrill connection stop --id alpha-office` 或 `tinyrill connection stop --id all` |
| 启动全部连接 | `tinyrill connection start --id all` |
| 修改自动连接选项 | `tinyrill connection auto-connect --id alpha-office --enabled true`，关闭时改为 `false` |
| 移除登记 | `tinyrill connection remove --id alpha-office` |
| 启动或停止组 | `tinyrill group start --id default` 或 `tinyrill group stop --id default` |
| 删除自定义组 | `tinyrill group remove --id development` |
| 停止管理器 | `tinyrill manager stop` |

连接列表和状态使用 JSON 输出。连接进程先按 `session.reconnect_attempts` 恢复会话。已就绪的进程因连接失败异常退出后，管理器按登记项 `restart_attempts` 尝试重启，默认最多 2 次。首次连接失败、认证被拒绝或明确要求人工处理时，管理器不会反复启动连接。

## Windows 托盘与登录启动

Windows 管理器启动后会显示托盘图标。托盘菜单提供各组地址、成员状态、启动和停止连接、重连、认证和登录启动设置。点击认证通知可打开管理页面。“停止全部连接（保留组入口）”保留管理器和组端口，“退出 tinyrill（断开全部连接）”会一并关闭它们。

托盘图标和页面右上角的状态点按下表从上到下判断。将鼠标停在图标上可以查看说明。

| 颜色 | 当前状态 |
|---|---|
| 玫红色 | 连接失败或组端口监听失败 |
| 琥珀色 | 等待认证，或正在启动、连接、认证、重连或停止 |
| 绿色 | 至少一条连接就绪，其余连接没有失败或正在处理的操作 |
| 灰色 | 尚无活动连接或无法读取状态。只有组端口在监听时也显示灰色 |

托盘图标会根据 Windows 任务栏的主题切换颜色。程序图标、页面 Logo 和浏览器标签页使用不带状态圆点的版本。旧的 `tray start` 命令仍可打开已有管理页面。若旧版托盘菜单中有“退出托盘（保持后台连接）”，升级前先退出旧托盘，再用 `tinyrill manager stop` 停止旧管理器。

使用 `tinyrill autostart enable`、`tinyrill autostart status` 和 `tinyrill autostart disable` 分别启用、查询或取消登录启动。Windows 使用当前用户的 `Run` 注册表项，Linux 使用用户级 `tinyrill-manager.service`。普通启动不会注册登录启动项，取消登录启动也不会停止当前连接。Linux 用户服务和无人值守运行见[后台服务指南](service.md)。

## 日志与文件位置

在“日志”页面按连接和组筛选，最新记录显示在前。下图中，`default / cloud` 表示请求命中了默认组的 `cloud` 规则，`other.example:80` 则被默认动作拒绝。

![状态与分流日志，包含正常连接、待认证状态和被规则拒绝的请求](../assets/screenshots/logs-dark.png)

“仅异常”按消息中的错误、失败和超时等文字筛选。**“复制全部”会复制管理器最近最多 500 条日志，包含当前筛选条件以外的记录。** 分享前请检查客户名称和目标地址。也可以使用 `tinyrill logs --connection alpha-office --follow` 或 `tinyrill logs --group default`。

管理目录位于系统用户配置目录下的 `tinyrill/manager`。Windows 通常从 `%AppData%` 开始，Linux 使用 `$XDG_CONFIG_HOME` 或 `~/.config`。管理命令均可加 `--manager-dir PATH` 指定目录。

| 文件 | 用途 |
|---|---|
| `manager.yaml` | 连接登记、自动连接、重启次数、组规则及日志保留设置 |
| `endpoint.json` | 管理器本机地址与访问令牌，请勿分享 |
| `stopped.json` | 手动停止的连接记录 |
| `logs/events.jsonl` 及编号归档 | 连接状态、诊断和分流记录 |
| `manager-start.log` | 最近一次后台启动输出，包括 Windows 托盘初始化错误 |

`manager.yaml` 中的 `logs` 支持 `max_size_mb`（1–64，默认 4）、`files`（1–10，默认 3）和 `keep_days`（1–365，默认 7）。日志按大小或跨日轮转。

一般通过页面或 `group put` 更新规则。手动编辑 `manager.yaml` 前请先停止管理器，编辑后执行 `tinyrill manager config-check`，确认配置正确再运行 `tinyrill manager start`。若页面失去连接，可从托盘或 `manager ui` 重新打开。更多问题见[故障排查](troubleshooting.md)。
