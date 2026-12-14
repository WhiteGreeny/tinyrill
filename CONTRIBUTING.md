# 参与 tinyrill 开发

欢迎提交问题、改进配置示例、补充文档和贡献代码。涉及凭据泄露、越权或其他安全问题时，请先阅读[安全问题报告指南](SECURITY.md)。

## 反馈问题

先查看[故障排查](docs/troubleshooting.md)和[现有 Issues](https://github.com/WhiteGreeny/tinyrill/issues)。提交问题时，请说明客户端版本、系统与架构、协议、运行方式和复现步骤。若问题与分流有关，附上使用虚构域名和连接 ID 的最小规则，以及预期选择和实际选择的连接。

请勿在 Issue、附件或提交记录中放入客户配置、真实网关、访问凭据、证书私钥、会话文件或未经处理的日志。复现时可从 [examples](examples/) 复制示例到 `profiles/` 或 `local/`，这两个目录默认由 Git 忽略。

## 开发环境

使用 `.go-version` 中指定的 Go 工具链，从仓库根目录构建。macOS 的系统凭据支持需要 CGO。编译、管理页面资源和图标说明见[构建与发布](docs/releasing.md)。

代码仍沿用上游 Go 模块路径。修改继承的协议代码时，请保留版权和许可声明，并更新对应目录的 `UPSTREAM.md` 及[第三方说明](THIRD_PARTY.md)。

## 提交修改

1. 用一个分支处理一个明确的问题。描述受影响的协议、使用场景和预期行为。
2. 修改 Go 代码时，用 `gofmt` 格式化改动文件，为相关行为补充回归用例。常规检查命令如下。

   ```sh
   go mod verify
   go vet ./...
   go test -count=1 -timeout=120s ./...
   ```

   Linux 和 macOS 还可运行 `go test -race -count=1 -timeout=180s ./...`。系统凭据集成测试需要显式开启 `TINYRILL_TEST_NATIVE_CREDENTIALS=1`，会在当前用户凭据库创建、更新和删除临时测试条目。请在合适的环境中使用。
3. 用户可见的改动请同步更新[中文 README](README.md)、[英文 README](README_en.md)、相关指南和[更新日志](CHANGELOG.md)。截图应使用实际管理页面和虚构数据。离线附件需要的新文件请加入发布脚本的 `$publicFiles`。
4. 提交 Pull Request 时写明解决的问题、对已有配置的影响、完成的检查和未覆盖的场景。界面改动可附脱敏截图，协议改动可附不含真实凭据的配置片段。
