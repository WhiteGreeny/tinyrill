# tinyrill @VERSION@

适用平台为 `@PLATFORM@`，对应源码提交为 `@COMMIT@`。

## 准备配置

在解压目录下新建 `profiles/`，复制一份示例到 `profiles/customer.yaml`。保留 `schema_version: 1`，为每条连接选择独立的 `id`。用文本编辑器修改以下内容。

| 协议 | 示例文件 | 填写内容 |
|---|---|---|
| EasyConnect | `examples/customer-a-ec.yaml` | 填写 `server` 和 `auth.username`。仅在网关要求旧数据通道且你接受 TLS 1.1/RC4 风险时，开启 `easyconnect.allow_legacy_tls` |
| aTrust | `examples/customer-c-atrust.yaml` | 填写网关和账户，用 `./tinyrill auth-info --config profiles/customer.yaml` 查询认证方式和对应的 `auth.domain` |
| OpenVPN | `examples/customer-openvpn.yaml` | 填写 `ovpn_file`。若 `auth-user-pass` 后面没有文件名，取消 `auth.username` 对应的注释并填写账户 |

EC 和 aTrust 的网关写成 `vpn.example:443`，省略 `https://` 和路径。私有 CA 证书可通过 `tls.ca_file` 指定。OpenVPN 的网关和 CA 来自 `.ovpn`。YAML 中的相对路径以 YAML 所在目录为准，`.ovpn` 里的路径以 `.ovpn` 所在目录为准。

密码在运行时输入，不能直接写入 YAML。需要保存密码时，将 `auth.remember_password` 设为 `true`，默认使用当前用户的系统凭据库。无人值守时可以通过 `auth.secret_file` 引用仅当前用户可读的单行密码文件。

## 打开管理页面

Windows 可以双击 `tinyrill.exe`。在终端运行 `./tinyrill` 也能打开页面。下方命令在 Windows PowerShell 中使用 `.\tinyrill.exe` 替代 `./tinyrill`。

1. 选择“登记连接”，输入配置文件的完整路径，加入 `default` 组。
2. 保留“管理端启动时自动连接”会立即连接。已停止的连接可以点击“启动”，出现“等待认证”时点击“认证”。
3. 就绪后，从“连接组”复制代理地址。首次启动的默认组提供 SOCKS5 `127.0.0.1:1080` 和 HTTP `127.0.0.1:1081`。支持 `socks5h` 的应用可以直接向代理传递域名。
4. 登记更多连接时，分别设置 `id` 和 `session.state_dir`。编辑组规则可按域名、IPv4 网段和端口选择连接。未添加规则时，请检查默认出口是否符合预期。

关闭页面后连接继续运行。要断开所有托管连接并退出管理器，点击“停止后台”、从 Windows 托盘退出或执行 `./tinyrill manager stop`。

## 在终端单独运行

如果已经在管理器中启动了同一连接，先停止它。检查并启动单条连接时执行以下命令。

```sh
./tinyrill config-check --config profiles/customer.yaml
./tinyrill run --config profiles/customer.yaml
```

前台使用配置文件 `listen` 中的地址。EC 示例的 SOCKS5 和 HTTP 端口分别是 `21080` 和 `21081`，其他示例请查看终端输出。按 Ctrl+C 停止。代理仅支持 TCP，端口没有密码认证，建议保留回环监听。

## 发生问题时

- **状态目录被占用**。确认同一个配置没有在前台和管理器中同时运行。复制配置文件后，显式填写的状态路径需要单独修改。
- **需要重新登录**。停止该连接后，执行 `./tinyrill session clear --config profiles/customer.yaml`。清除会话会保留已保存的密码。要删除密码，使用 `./tinyrill credentials delete --config profiles/customer.yaml`。
- **登录或握手失败**。查看“日志”，或在前台 `run` 命令后加 `--auth-debug`。报告会写入状态目录的 `auth-debug.json`，下一次带此选项运行会覆盖旧报告。请勿公开配置、认证材料、真实内网地址或完整日志。

## 更新与校验

更新前停止旧程序，保留配置、证书以及状态目录。将新包解压至独立目录，检查相对路径和管理器登记的配置路径。

`SHA256SUMS` 列出包内文件的校验值。使用 `sha256sum -c SHA256SUMS` 或 macOS 的 `shasum -a 256 -c SHA256SUMS` 检查。Windows 可以用 `Get-FileHash -Algorithm SHA256 .\tinyrill.exe` 对照相应条目。项目和依赖的许可文件分别为 `LICENSE` 和 `THIRD_PARTY_NOTICES.txt`。

完整配置参考、管理指南、故障排查和构建记录位于同平台的 `@VERIFICATION_ARCHIVE@`。对应源码为 `@SOURCE_ARCHIVE@`。

[中文说明](https://github.com/WhiteGreeny/tinyrill/blob/@COMMIT@/README.md) · [English quick start](https://github.com/WhiteGreeny/tinyrill/blob/@COMMIT@/README_en.md)
