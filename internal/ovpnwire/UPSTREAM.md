# OpenVPN 协议代码来源

本目录的 13 个原始 Go 源文件来自 [MetaCubeX/mihomo v1.19.34 的 transport/openvpn](https://github.com/MetaCubeX/mihomo/tree/v1.19.34/transport/openvpn)，对应提交 `0455d0d28c4526937380505153e65a843d8612e8`。原 GPL-3.0 许可证保存在本目录 `LICENSE`。

2026-12-09 为 tinyrill 的旧 OpenVPN 服务端适配保留本地副本，改动如下：

- `client.go` 的 TLS 导入改为 `internal/compat/legacytls`。
- `ClientConfig` 增加 `TLSConfig` 和 `OnTLSHandshake`，由适配层提供每客户的证书策略及握手诊断。
- 每次初始握手、OpenVPN 换钥都克隆 TLS 配置，并在 TLS 握手成功后通知观察函数。

控制报文、数据加解密、重传、密钥更新及服务器配置解析保持该版本的实现。`common/contextutils` 和 `common/pool` 仍引用固定版本的 mihomo 模块。

更新上游时须比较本目录与上述版本，保留这三项接入改动，并重新验证控制通道、数据转发和重连。测试源代码在 `client/openvpn`、`internal/instance/openvpn_integration_test.go` 和 `scripts/openvpn-lab`。
