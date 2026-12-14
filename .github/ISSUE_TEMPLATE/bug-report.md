---
name: Bug report
about: 报告连接、认证、代理、分流或管理页面的问题
title: ''
labels: bug
assignees: ''
---

请先阅读[故障排查](https://github.com/WhiteGreeny/tinyrill/blob/main/docs/troubleshooting.md)并查找已有 Issues。安全漏洞请按[安全问题报告指南](https://github.com/WhiteGreeny/tinyrill/blob/main/SECURITY.md)私下反馈。

请勿附上真实客户配置、网关地址、令牌、密码、验证码、证书、私钥、完整日志或未经处理的抓包。请用一致的虚构值替换客户名称、域名、IP 和本地路径。

### 版本与环境

- 请提供 `tinyrill version` 输出、操作系统及架构。
- 请说明使用前台命令、后台管理器、Windows 托盘、系统服务或 rootless Podman。若涉及管理页面，请附浏览器版本。
- 请说明使用 EasyConnect、aTrust 或 OpenVPN，以及相关的认证方式和已知网关版本。

### 复现步骤

1. 如何启动或登记连接？
2. 在哪一步出现问题？是否可以重复出现？
3. 如果涉及分流，请说明代理类型、组规则顺序、目标是域名还是 IP，以及预期和实际选中的连接。

### 预期行为与实际结果

请描述预期结果，以及页面提示、连接状态、失败阶段或退出码。

### 必要的脱敏信息

只提供与问题相关的 YAML 字段和少量日志。OpenVPN 可列出相关指令名称，请勿粘贴完整配置。分享截图前检查路径、业务地址和其他连接。管理页面的“复制全部”会包含当前筛选范围之外的记录。
