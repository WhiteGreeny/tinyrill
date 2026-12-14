# 从源码构建与发布

## 编译客户端

在仓库根目录使用 `.go-version` 指定的 Go 版本。当前为 Go 1.27.4。Windows 和 Linux 的发布包关闭 CGO。macOS 需要在本机启用 CGO 并安装系统编译工具，才能使用 Keychain。

Linux 和 macOS 使用以下命令。

```sh
go build -trimpath -o tinyrill .
```

Windows PowerShell 使用以下命令。

```powershell
go build -trimpath -o tinyrill.exe .
```

运行 `tinyrill version` 可以查看版本、提交号、平台和 Go 版本。普通构建使用开发版标识，发布脚本写入指定版本及 Git 提交号。

管理页面从 `internal/management/web/` 嵌入可执行文件，无需另外安装前端依赖。修改页面后，需重新构建、停止旧管理器并启动新程序。停止管理器会断开所有托管连接。

## 打包

发布脚本需要 Git、PowerShell 7.3 或更高版本和干净的工作目录。在准备发布的提交上运行以下命令。示例用 `local` 表示本地版本名，正式发布时换为对应版本。

```powershell
pwsh scripts/release.ps1 -TargetOS windows -TargetArch amd64 -Version local
pwsh scripts/release.ps1 -TargetOS linux -TargetArch amd64 -Version local
```

Windows 和 Linux 支持 amd64 和 arm64 交叉构建。在 macOS 本机运行 `pwsh scripts/release.ps1 -Version local` 时，默认使用主机系统和架构。不同平台的同一版本须来自同一个提交。脚本会核对已有源码包的提交和校验值，并拒绝覆盖同名输出。

输出位于 `dist/<version>/`。Windows 运行包和验证附件使用 ZIP，Linux 和 macOS 使用 tar.gz。

| 归档 | 内容 |
|---|---|
| `tinyrill-<version>-<os>-<arch>` | 客户端、三份连接示例、快速开始说明、许可证、第三方声明和校验清单 |
| `tinyrill-<version>-<os>-<arch>-verification` | 使用文档、配套截图、公开示例、检查脚本、依赖清单、扫描结果、构建记录和逐项许可文件 |
| `tinyrill-<version>-source.tar.gz` | 通过 `git archive HEAD` 生成的完整提交内容，包括构建脚本。各平台共用一份 |

运行包与验证附件的说明模板位于 `scripts/release/`。如需增加离线文档、图片或示例，请同时更新 `scripts/release.ps1` 中的 `$publicFiles`，保留相对路径。源码包按提交内容归档，提交前应检查新增文件，个人配置、日志和证书应放在版本库之外或受忽略规则保护的目录内。

## 核对构建结果

- 每个归档旁有独立的 SHA256 文件。解压运行包或验证附件后，可以使用 `sha256sum -c SHA256SUMS`，macOS 使用 `shasum -a 256 -c SHA256SUMS`。Windows 可以使用 `Get-FileHash -Algorithm SHA256 <文件路径>` 对照相应条目。
- 验证附件的 `provenance.json` 关联平台、工具链、提交和各文件校验值。记录未签名。`build-info.txt` 保存可执行文件中的 Go 构建信息。
- `sbom.cdx.json` 由 cyclonedx-gomod 生成。`licenses/` 包含 Go、依赖和仓库内保留代码的许可材料。运行包使用合并后的 `THIRD_PARTY_NOTICES.txt`，来源见[第三方说明](../THIRD_PARTY.md)。
- govulncheck 分别扫描目标平台源码和实际可执行文件。请分别阅读 `vulnerabilities-source.txt` 和 `vulnerabilities-binary.txt`。镜像需要单独检查基础系统和应用依赖。

## 容器镜像

Dockerfile 使用同版本的 Linux 程序。构建和运行方法见 [rootless Podman](docker.md)。在 Linux amd64 上，可在生成对应运行包后用下列脚本构建并检查镜像，再导出镜像归档和 Trivy 扫描报告。

```sh
bash scripts/container-smoke.sh local
bash scripts/scan-image.sh local
```

GitHub Actions 生成构建附件，不会自动公开发布或推送镜像。发布时请核对版本标签与源码提交，并提供对应源码、校验值、[更新日志](../CHANGELOG.md)、许可证和验证附件。发布镜像时一并提供镜像的扫描报告。

## 更新应用图标

普通构建直接使用仓库中的 Windows `.syso` 和页面图标。只有修改 `assets/tinyrill-logo-dark.svg` 时才需要重新生成图标。

在 Visual Studio 开发者命令提示符中运行 `node scripts/generate-icons.cjs`。脚本使用 Node.js 模块 `sharp` 0.35.5 和 `xml-js` 1.6.11、Windows SDK 的 `rc.exe`、Visual Studio 的 `cvtres.exe` 和 LLVM 的 `llvm-objcopy`。可通过 `TINYRILL_OBJCOPY` 指定工具路径。

请同步提交 `assets/icons/`、两个架构的 `.syso` 以及 `internal/management/web/` 下的图标。中英文 README 复用管理页面的浅色和深色 Logo。
