# OpenVPN TLS 兼容代码来源

本目录的 29 个原始 Go 源文件来自 [MetaCubeX/tls v0.1.9](https://github.com/MetaCubeX/tls/tree/v0.1.9)，该库由 Go `crypto/tls` 派生。原版权声明和 BSD-3-Clause 许可证保留在源码及本目录 `LICENSE`。未复制上游测试数据或证书生成程序。

2026-12-09 的 tinyrill 修改：

- 增加仅限 TLS 1.2 客户端的 `TLS_DHE_RSA_WITH_AES_128_GCM_SHA256` 和 `TLS_DHE_RSA_WITH_AES_256_GCM_SHA384`，两者默认关闭。
- `key_agreement_dhe.go` 按 RFC 5246 / RFC 5288 处理 DHE 参数和 RSA 签名。参数限于 1024–4096 位安全素数，先校验签名，再校验素数、生成元和对端公钥。每次握手生成新私有指数，通过 `filippo.io/bigmod v0.1.0` 完成常数时间的私有指数运算。`math/big` 仅用于公开参数检查。
- `ConnectionState.DHEBits` 记录协商使用的有限域参数位数；换钥时重新记录。
- `Config.InsecureAllowSHA1Signatures` 与 `Certificate.InsecureAllowSHA1Signatures` 为 TLS 1.2 的握手签名提供显式兼容选项。默认关闭，TLS 1.3 仍禁止 SHA1 握手签名；配置克隆保留选项。
- `cipher_suites.go` 注册上述 DHE 套件，同时加入默认禁用列表。

本包仅被 OpenVPN 代码引用。证书链校验位于 `client/openvpn/tls.go`，使用标准 Go 校验器；明确配置 `tls-cert-profile insecure` 且证书链包含 SHA1 签名时，允许使用固定版本 `github.com/google/certificate-transparency-go/x509 v1.3.3` 的完整链校验。禁止关闭信任、有效期、用途、关键扩展及 CA 约束校验。

后续升级应将该版本与上游更新逐文件比较，并重新验证默认 TLS 行为和兼容路径。新用例位于 `key_agreement_dhe_test.go`、`client/openvpn/tls_test.go` 及 OpenVPN 互通测试脚本。
