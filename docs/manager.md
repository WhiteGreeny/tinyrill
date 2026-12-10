# 连接组与后台管理

后台管理器负责组入口、连接进程、认证交互和日志。每条 EasyConnect、aTrust、OpenVPN 连接仍在独立进程中运行，使用自己的客户配置、凭据和状态目录。组提供 HTTP/SOCKS5 端口，再按规则选择成员连接。系统流量接管继续由外部工具处理。

## 开始使用

先按[客户配置指南](configuration.md)准备 YAML，填写实际网关和账户，确认每个客户有独立的 `id` 和 `session.state_dir`。托管连接需要人工认证时，保留 `auth.interactive: auto`。

以下示例假定客户 YAML 中的 ID 是 `customer-a`，文件保存在当前目录。Windows 将 `tinyrill` 替换为 `./tinyrill.exe`，Linux 使用 `./tinyrill` 或 PATH 中的命令。

```sh
tinyrill manager start
tinyrill connection add --config ./customer-a.yaml
tinyrill connection start --id customer-a
tinyrill connection auth --id customer-a
```

也可以打开管理页面，登记客户文件、启动连接，并完成密码、验证码等操作：

```sh
tinyrill manager ui
```

Windows 可通过托盘使用这些功能：

```powershell
./tinyrill.exe tray start
```

也可以在 Windows 资源管理器中直接双击 `tinyrill.exe` 启动托盘。在已有终端中不带参数运行时，仍显示命令帮助。

托盘显示各组代理地址、成员与连接状态，提供启停、重新连接、认证和登录自动启动设置。需要认证时会显示通知；具体交互在本地管理页面完成。重复执行 `tray start` 会打开已有托盘对应的管理页面。

关闭终端、管理页面或退出托盘后，后台连接继续运行。菜单中的“停止全部连接”保留组入口；“停止后台管理”关闭所有连接与组入口。托盘退出与连接停止是独立操作。

## 默认组与代理地址

首次启动管理器会建立 `default` 组，默认监听：

| 入口 | 地址 |
|---|---|
| SOCKS5 TCP CONNECT | `127.0.0.1:1080` |
| HTTP / HTTPS CONNECT | `127.0.0.1:1081` |

`connection add` 没有指定 `--group` 时加入默认组。向空组登记第一条连接时，会把它设为默认目标；继续添加成员会保留原来的默认目标。也可以通过 `--group GROUP` 加入已有自定义组。

组入口在成员连接认证、等待人工操作或重新连接时保持监听。请求选中的连接尚未就绪时返回失败，其余成员继续使用。HTTP/SOCKS5 入口没有代理密码认证，通常应保持回环监听。

托管连接不使用客户 YAML 中的 `listen` 开放用户代理端口，可以将两个地址都设为 `""`。组和连接进程之间使用带认证的内部数据通道。前台 `run --config` 仍使用客户文件中的监听配置，并要求至少一个代理入口。

`config-check`、`auth-info`、凭据和会话命令可以使用关闭全部客户代理入口的 YAML。代理请求的拨号超时沿用所选连接的 `session.dial_timeout`；显式 `DIRECT` 请求使用 30 秒超时。

## 迁移已有前台配置

先停止该客户原有的前台进程，再登记配置：

```sh
tinyrill manager import --config ./customer-a.yaml
tinyrill connection start --id customer-a
tinyrill connection auth --id customer-a
```

`manager import` 保留客户文件中的代理地址和流量目标。首次迁移可复用尚未配置成员和规则的默认组；后续迁移建立 `legacy-客户ID` 单连接组。原 HTTP/SOCKS5 地址分别保留，包括关闭的入口。客户文件、状态目录、凭据标识和相对路径基准不改变。

迁移会检查重复 ID、配置文件、状态目录与组端口冲突。运行时被其他程序占用的端口会在组状态中显示 `listener_error`。旧进程仍在运行时，可能同时遇到端口冲突和状态目录独占锁，需要先停止旧进程。

`connection add` 用于加入已有组；`manager import` 用于保留旧端口。这两种登记方式都不会重写客户 YAML。

## 组规则

在管理页面编辑组，或准备组 YAML 后应用：

```yaml
id: default
listen:
  socks5: "127.0.0.1:1080"
  http: ""                         # 关闭 HTTP 入口
members: [customer-a, customer-b]
rules:
  - name: customer-a-domains
    domain_suffix: a.internal
    target: customer-a
  - name: customer-b-network
    cidr: 10.20.0.0/16
    ports: [80, 443]
    target: customer-b
default: REJECT
disabled: false
```

```sh
tinyrill group put --file ./group.yaml
tinyrill group list
```

| 字段 | 行为 |
|---|---|
| `id` | 组标识。`default` 组可编辑或停止，不能删除。 |
| `listen.socks5` / `listen.http` | 明确的 IP:端口；空字符串关闭对应入口。组文件中省略地址时也不监听该入口。 |
| `members` | 已登记连接的 ID 列表，多个组可以引用同一连接。 |
| `rules` | 按顺序选择第一个匹配项。 |
| `rules[].domain` | 精确域名，忽略大小写和末尾点。 |
| `rules[].domain_suffix` | 匹配域名自身及其子域名，例如 `a.internal` 匹配 `a.internal` 和 `app.a.internal`。 |
| `rules[].cidr` | IPv4 网段，只匹配请求本身携带的 IP。 |
| `rules[].ports` | 端口整数列表；省略或空列表表示不限。可与一个地址条件组合，各条件同时满足才匹配。 |
| `rules[].target` / `default` | 组成员连接 ID、`DIRECT` 或 `REJECT`。默认动作省略时为 `REJECT`。 |
| `disabled` | `true` 停止组入口，不停止成员连接。 |

同一条规则的 `domain`、`domain_suffix`、`cidr` 三者至多选择一个，也可以只匹配端口。`DIRECT`、`REJECT`、`all` 是保留标识，不能作为托管连接或组的 ID。

域名请求先选择连接，再由该连接解析。组不会为匹配网段规则提前调用系统 DNS，也不会混合不同客户的解析缓存。EC/aTrust 的资源授权仍由对应连接检查，OpenVPN 保留其隧道访问方式。

`DIRECT` 显式使用系统网络访问目标，其路径仍受系统路由和外部分流规则影响。选中的 VPN 不可用或拒绝目标时返回失败，不自动改选其他连接或直连。

只修改成员和规则时，组端口及已建立的 TCP 连接保持不变；新请求使用新规则。修改监听地址、停止组或删除组会关闭该组已有连接。移除连接登记会停止该连接、移除它在各组中的成员引用和规则，并把指向它的默认动作改为拒绝。

管理器无需配置连接之间的依赖关系。VPN 进程访问网关时使用系统网络，访问路径由主机路由和外部代理规则决定。

## 命令与认证

```sh
tinyrill connection list
tinyrill connection start --id customer-a
tinyrill connection stop --id customer-a
tinyrill connection restart --id customer-a
tinyrill connection start --id all
tinyrill connection stop --id all
tinyrill connection auth --id customer-a
tinyrill connection auto-connect --id customer-a --enabled true
tinyrill connection remove --id customer-a

tinyrill group list
tinyrill group start --id default
tinyrill group stop --id default
tinyrill group remove --id custom-group

tinyrill logs --connection customer-a --follow
tinyrill logs --group default
tinyrill manager status
tinyrill manager stop
```

连接列表和状态使用 JSON 输出。组入口状态与成员状态分别记录；代理端口可以正在监听，而某个成员仍处于 `waiting_auth` 或 `failed`。

命令行的 `connection auth` 和管理页面都可处理密码、短信、TOTP、图片及点选验证码、受支持的外部登录流程。密码保留原有隐藏输入与记住密码逻辑；管理页面中的外部登录链接由用户打开，并回填协议要求的响应。认证请求绑定客户、会话代次、一次性请求 ID 和截止时间，过期或重复响应会被拒绝。

`auth.interactive: never` 继续禁止人工交互；遇到需要输入的步骤时，连接会结束并显示需要认证，用户调整客户配置后重新连接。连接处于可处理的等待状态时，可以关闭页面，稍后在截止时间内重新打开。

连接进程内沿用客户文件的 `session.reconnect_attempts`。已就绪的连接进程异常退出后，管理器可按登记项的 `restart_attempts` 有限重启，默认 2 次；首次连接失败、认证被拒绝或明确要求人工处理时不会通过管理器反复启动。重建会话后原 TCP 流关闭，由应用重新建立业务连接。

手动停止的连接会记录暂停自动启动状态，管理器重启后仍保持停止。手动启动、重新连接或重新启用自动连接可解除该暂停。`auto_connect` 决定正常情况下是否随管理器启动。

## 登录自动启动

```sh
tinyrill autostart enable
tinyrill autostart status
tinyrill autostart disable
```

Windows 在当前用户的 `Run` 注册表项登记托盘启动命令，由托盘启动管理器；连接进程与后台管理器使用隐藏窗口启动。Linux 写入用户级 `tinyrill-manager.service`，并调用 `systemctl --user daemon-reload` 和 `enable`。这些命令在用户执行时才修改启动配置，普通 `manager start` 不注册自动启动。Windows 使用方式依据[用户登录启动项](https://learn.microsoft.com/en-us/windows/win32/setupapi/run-and-runonce-registry-keys)。

启用自动启动后，已经运行的管理器继续工作；Linux 的服务在后续用户会话启动时接管启动。`autostart disable` 取消之后的自动启动，不关闭当前连接。Linux 退出用户会话后是否继续运行，由用户级服务管理策略决定。

## 文件、日志与排查

默认管理目录是系统用户配置目录下的 `tinyrill/manager`，Windows 通常位于 `%AppData%`，Linux 使用 `$XDG_CONFIG_HOME` 或 `~/.config`。所有管理命令都支持 `--manager-dir PATH`；前台客户 YAML 的路径规则不变。

| 文件 | 用途 |
|---|---|
| `manager.yaml` | 连接文件登记、自动连接和进程重启次数、组配置、日志保留设置。 |
| `endpoint.json` | 当前管理器的本机地址与访问令牌，限制为当前用户读取。 |
| `stopped.json` | 手动停止的连接记录。 |
| `logs/events.jsonl` 及编号归档 | 状态、连接诊断与组分流记录。默认单文件 4 MiB、最多 3 个归档、过期归档清理期限 7 天。 |
| `manager-start.log` / `tray-start.log` | 最近一次后台启动的错误输出。 |

`manager.yaml` 的 `logs` 支持 `max_size_mb`（1–64）、`files`（1–10）和 `keep_days`（1–365）。日志按大小或跨日轮转，管理页面和 `logs` 命令返回最近最多 500 条匹配记录。认证响应、密码、内部通道令牌和验证码图像不写入管理日志。

客户配置修改后重新连接对应客户生效；组规则通过管理页面或 `group put` 在线更新。需要手工编辑 `manager.yaml` 时，先停止管理器，再编辑、检查和启动，避免与管理操作互相覆盖：

```sh
tinyrill manager stop
# 编辑管理目录中的 manager.yaml
tinyrill manager config-check
tinyrill manager start
```

遇到 `listener_error` 检查组端口；遇到状态目录被占用，检查同一客户是否还在前台运行。认证失败查看该连接日志和客户配置。管理页面失去连接后，从托盘或 `manager ui` 重新打开，取得当前管理器的访问入口。
