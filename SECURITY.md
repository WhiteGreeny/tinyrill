# 报告安全问题

如果问题可能泄露密码、访问令牌或内网资源，导致未经授权的管理操作，或使请求进入错误的客户网络，请通过私密渠道报告。

## 如何联系维护者

优先使用 GitHub 仓库 **Security** 页面中的 [Report a vulnerability](https://github.com/WhiteGreeny/tinyrill/security/advisories/new) 私下提交报告。若该入口不可用，可以在 [Issues](https://github.com/WhiteGreeny/tinyrill/issues) 中仅请求维护者提供私密联系方式。请等到取得私密渠道后再发送漏洞详情。

普通安装、配置和连接问题可以先查阅[故障排查](docs/troubleshooting.md)，再提交已脱敏的公开 Issue。

## 报告中建议包含的内容

- `tinyrill version` 的输出、操作系统、协议和运行方式。
- 触发问题的前提、预期行为、实际行为和可能影响的范围。
- 在自有或获准环境中使用虚构账户、地址及配置的最小复现步骤。
- 已知的临时规避方法，或建议检查的代码位置。

请勿发送真实密码、动态口令、Cookie、令牌、私钥、完整 `.ovpn`、`endpoint.json`、会话目录或凭据库。`resource-values.json` 和 `resource-values.xml` 会保留资源原值，`auth-debug.json` 也可能包含网络地址和证书指纹。请仅提供必要的脱敏片段。

## Reporting in English

Please use GitHub’s [private vulnerability report form](https://github.com/WhiteGreeny/tinyrill/security/advisories/new). If it is unavailable, open an issue asking only for a private contact channel. Keep the details private until you can reach the maintainers directly.

Include the affected version, platform, protocol, prerequisites, impact and a minimal reproduction using synthetic data. Omit credentials, keys, private addresses, session files, raw diagnostics and full profiles.
