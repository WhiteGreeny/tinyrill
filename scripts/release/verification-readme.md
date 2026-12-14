# tinyrill 文档与验证附件

运行客户端只需下载对应平台的运行包。将此附件解压到独立目录，即可离线查看配置参考、示例、截图、依赖和构建记录。

## 使用指南

| 需求 | 文档 |
|---|---|
| 选择协议和填写参数 | [YAML 配置参考](../../docs/configuration.md) · [OpenVPN](../../docs/openvpn.md) |
| 管理连接和分流 | [管理页面与命令行](../../docs/manager.md) · [mihomo](../../docs/mihomo.md) |
| 部署 | [后台服务](../../docs/service.md) · [rootless Podman](../../docs/docker.md) |
| 故障排查 | [常见问题](../../docs/troubleshooting.md) · [安全问题报告](../../SECURITY.md) |
| 查阅构建方式与变更 | [构建与发布](../../docs/releasing.md) · [更新日志](../../CHANGELOG.md) |

## 核对运行包与源码

1. 打开 `provenance.json`，确认版本、操作系统、架构和 `source_commit`。
2. 按 `runtime_archive` 与 `source_archive` 找到对应归档，对照 `runtime_sha256`、`source_sha256` 以及可执行文件的 `binary_sha256`。
3. 在本附件根目录对照 `SHA256SUMS` 核对附件中的文件。构建记录未签名，请从可信的发布渠道取得校验值。

| 文件 | 用途 |
|---|---|
| `build-info.txt` | 可执行文件中的 Go 构建信息 |
| `sbom.cdx.json` | 当前平台的软件物料清单，含依赖版本和许可信息 |
| `vulnerabilities-*.json` 和 `*.txt` | govulncheck 对目标平台源码和可执行文件分别生成的报告 |
| `licenses/`、[来源与依赖](../../THIRD_PARTY.md)、[项目许可证](../../LICENSE) | 依赖的许可原文、来源索引和项目声明 |
| `examples/`、`docker-compose.yml` | 连接、分流规则和容器配置示例 |

源码归档包含完整的构建脚本。镜像及其扫描报告单独提供，Go 依赖清单不包含基础镜像中的全部系统组件。

如需持续检查现有代理的业务可达性，可将 `examples/acceptance-targets.json` 复制到私有目录，仅填写获准访问的只读检查地址，再执行 `pwsh scripts/soak.ps1 -TargetsFile /path/to/targets.json`。请勿将含真实地址的目标文件或运行结果公开。
