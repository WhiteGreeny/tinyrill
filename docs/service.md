# 后台服务与登录启动

| 使用场景 | 建议方式 |
|---|---|
| 登录桌面后启动多个 VPN，需要输入密码或验证码 | 使用内置管理器，启用登录启动和每条连接的自动连接 |
| 单个客户需要长期无人值守运行 | 由用户级服务管理器运行 `tinyrill run --config ...` |
| 每个客户独立部署到容器 | 参考 [rootless Podman](docker.md) |

## 启用管理器登录启动

先通过[管理页面](manager.md)登记配置并完成一次连接。为需要随管理器启动的连接打开“自动连接”。管理器登录启动与单条连接的自动连接可以独立设置。

```sh
tinyrill autostart enable
tinyrill autostart status
```

- **Windows** 在当前用户的 `Run` 注册表项登记 `manager start`。下次登录后管理器显示托盘图标，点击通知可完成认证。
- **Linux** 使用用户级 `tinyrill-manager.service`，依赖 `systemctl --user`。服务会在后续用户会话中启动，退出登录后能否继续运行由系统的用户服务策略决定。

要立即打开管理页面，使用 `tinyrill manager ui`。`tinyrill autostart disable` 取消后续登录启动。要停止当前管理器和全部托管连接，使用 `tinyrill manager stop`。

## 单条连接无人值守运行

先在前台确认实际业务可达，停止前台进程后再启动服务。每条连接使用独立的客户 YAML、状态目录和代理端口。不要同时在管理器中启动同一条连接。

为无人值守进程设置 `auth.interactive: never`。使用受限的只读密码文件 `auth.secret_file`，或当前用户已解锁的系统凭据库。`age-file` 需要单独输入解锁口令。涉及短信、验证码或外部登录的流程可能仍需人工处理。

### Linux 用户级 systemd 服务

将以下内容保存到 `~/.config/systemd/user/tinyrill-alpha.service`，将程序和配置路径替换为实际绝对路径。

```ini
[Unit]
Description=tinyrill alpha-office
After=network-online.target

[Service]
Type=simple
ExecStart=/absolute/path/tinyrill run --config /absolute/path/profiles/alpha-office.yaml
Restart=no
TimeoutStopSec=20
UMask=0077
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=default.target
```

```sh
systemctl --user daemon-reload
systemctl --user enable --now tinyrill-alpha.service
systemctl --user status tinyrill-alpha.service
```

使用 `systemctl --user disable --now tinyrill-alpha.service` 停止服务并取消启动。服务用户需要能读取配置和引用文件，并能写入状态目录。使用 Secret Service 时还需保留对本地 D-Bus 的访问。

### Windows 与 macOS

Windows 可使用当前用户的任务计划，macOS 可使用当前用户的 LaunchAgent。程序参数填写 `run --config <配置文件绝对路径>`，不要在命令行传递密码。确认启动环境可以访问所需的凭据库和文件。

## 处理断线和人工认证

`run` 的标准输出是 JSON 状态事件，标准错误包含诊断。`ready` 表示初始化完成，业务可用性还需通过目标服务确认。断线恢复后，应用需要重新建立 TCP 连接。

若遇到[退出码 3 或 4](troubleshooting.md#前台进程退出码)，先停止自动重启。使用同一用户、配置和状态目录在前台处理登录，人工操作前将 `auth.interactive` 改为 `auto`。处理完成后停止前台进程，再恢复无人值守配置并启动服务。
