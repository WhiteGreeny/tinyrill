# 来源与依赖

tinyrill 基于 zju-connect 的 Git 提交 `8576e7a16076c4175d6dbe276573a353cf7260be`；原仓库是 <https://github.com/Mythologyli/zju-connect>。本分支保留上游 Git 历史、源码版权声明以及根目录的 AGPL-3.0 许可证。EasierConnect 等协议实现的来源声明仍在相应源文件中。

模块路径暂时沿用 `github.com/mythologyli/zju-connect`，只为保持内部导入及上游补丁可比性。发布项目与二进制名称为 tinyrill，发布仓库为 <https://github.com/WhiteGreeny/tinyrill>。

OpenVPN 后端的协议代码来自 [MetaCubeX/mihomo](https://github.com/MetaCubeX/mihomo/tree/v1.19.34/transport/openvpn) 的 `transport/openvpn`，固定为 `v1.19.34`（提交 `0455d0d28c4526937380505153e65a843d8612e8`，GPL-3.0）。为接入每客户的 TLS 兼容策略和握手诊断，源码保留在 `internal/ovpnwire`，修改范围见该目录 `UPSTREAM.md`；部分辅助包继续引用固定版本的 mihomo 模块。运行时无需启动外部 mihomo 进程。

OpenVPN 的 TLS 代码保留 [MetaCubeX/tls v0.1.9](https://github.com/MetaCubeX/tls/tree/v0.1.9) 的本地副本于 `internal/compat/legacytls`，保留 Go Authors 的 BSD-3-Clause 声明，增加显式启用的 DHE-GCM 客户端和 TLS 1.2 SHA1 握手签名支持。DHE 私有指数运算使用 [filippo.io/bigmod v0.1.0](https://github.com/FiloSottile/bigmod/tree/v0.1.0)（BSD-3-Clause）。SHA1 证书兼容校验使用 [google/certificate-transparency-go v1.3.3](https://github.com/google/certificate-transparency-go/tree/v1.3.3/x509) 的 x509 包，保留该模块 Apache-2.0 及 Go 派生代码的 BSD 声明；对应许可由模块许可收集流程保留。

OpenVPN 的 LZO 收发直接使用已存在于依赖树中的 [rasky/go-lzo](https://github.com/rasky/go-lzo/tree/96a758eda86e)，固定版本 `v0.0.0-20200203143853-96a758eda86e`。该模块的 README 声明 GPLv2，原许可全文为模块内 `LICENSE.gpl`，随依赖许可收集流程保留。

Windows 系统接管使用 `golang.zx2c4.com/wintun` 和 `golang.zx2c4.com/wireguard/windows/tunnel/winipcfg` 操作虚拟网卡及其网络设置。Go 模块版本记录在 `go.mod` 中。仓库未随附 `wintun.dll`。安装 Windows TUN 服务时，程序从本地或 [Wintun 官网](https://www.wintun.net/) 获取 `wintun-0.14.1.zip`，检查 SHA-256 是否为 `07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`，将对应架构的 DLL 及原始许可证 `WINTUN-LICENSE.txt` 一并安装到服务目录。

仓库内保留的 TCP 线路探测代码还带有 `internal/ping/LICENSE`（MIT，Copyright (c) 2017 Cloverstd）。发布脚本将该声明、`internal/ovpnwire` 和 `internal/compat/legacytls` 的 `LICENSE` / `UPSTREAM.md` 收录到验证包的 `licenses/embedded/`，同时合并进运行包与镜像的许可声明。

`go.mod` / `go.sum` 固定依赖与校验值，其中 netaddr 显式替换到其维护仓库。发布脚本生成含依赖版本和许可证检测证据的 `sbom.cdx.json`、实际二进制的 `build-info.txt`，放入同平台验证包；对应源码独立为 `tinyrill-<version>-source.tar.gz`。验证包的 `licenses/` 提供 Go 及模块原始许可证/NOTICE，`index.json` 记录模块、实际来源及版本；运行包逐字节合并这些声明为 `THIRD_PARTY_NOTICES.txt`。三类产物由 `provenance.json` 中的提交与 SHA256 关联。许可证自动检测结果可能不完整；对外分发前应检查 SBOM 中未识别项目并保留所需声明。

运行镜像采用固定 digest 的 Google Distroless static-debian13 nonroot，包含根证书等运行材料，未引入协议或认证的第二套实现。镜像来源和许可证材料参见 <https://github.com/GoogleContainerTools/distroless>。二进制 SBOM 不覆盖基础镜像的所有系统文件；镜像应另外按其 digest 扫描。
