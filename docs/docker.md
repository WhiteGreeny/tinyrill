# 使用 rootless Podman 运行

本指南使用 Linux 上的 rootless Podman，每个容器以前台 `run` 方式运行一条连接。镜像直接使用同版本 Linux 可执行文件。主机无需向容器提供 TUN 设备或网络管理权限。

仓库中的 `docker-compose.yml` 使用 Podman 的 `keep-id` 用户映射和 `:U` 卷选项。以下命令面向 Podman，使用 Docker Compose 时需要另外处理用户映射和卷权限。

## 准备镜像

如果发行版提供镜像归档，使用 `podman load -i <镜像归档路径>` 导入，然后将后文的 `localhost/tinyrill:local` 换成实际镜像名和标签。

从源码构建时，先在干净的 Git 工作目录中[生成 Linux 运行包](releasing.md)。以下命令以 Linux amd64 和本地版本名 `local` 为例。

```sh
pwsh scripts/release.ps1 -TargetOS linux -TargetArch amd64 -Version local
podman build --no-cache --build-arg TARGETARCH=amd64 \
  --build-arg VERSION=local --build-arg COMMIT="$(git rev-parse HEAD)" \
  -t localhost/tinyrill:local .
```

Dockerfile 从 `dist/local/tinyrill-local-linux-amd64/` 读取程序和许可文件。版本名、架构及源码提交应与运行包一致。在 arm64 主机上构建时，将两条命令里的 `amd64` 均替换为 `arm64`。

## 配置并启动

在当前目录建立 `local/`，把[容器配置示例](../examples/customer-container.yaml)复制为 `local/customer-a-container.yaml`。修改网关、账户和连接 ID。容器内的程序只能访问已挂载的文件，引用私有 CA 或证书时请额外只读挂载，并在 YAML 中使用容器内路径。

```sh
podman volume create customer-a-state
podman run --rm -it --name tinyrill-a \
  --userns=keep-id:uid=65532,gid=65532 \
  --read-only --cap-drop=all --security-opt=no-new-privileges \
  --pids-limit=128 --tmpfs /tmp:rw,noexec,nosuid,nodev,size=16m,mode=1777 \
  -p 127.0.0.1:21080:1080 -p 127.0.0.1:21081:1081 \
  -p 127.0.0.1:21999:10999 \
  -v "$PWD/local/customer-a-container.yaml:/run/tinyrill/customer.yaml:ro,Z" \
  -v customer-a-state:/state:U \
  localhost/tinyrill:local
```

按终端提示登录。连接就绪后，在主机上的应用中使用下列地址。

| 用途 | 主机地址 | 容器端口 |
|---|---|---|
| SOCKS5 | `127.0.0.1:21080` | 1080 |
| HTTP | `127.0.0.1:21081` | 1081 |
| 点选验证码网页 | `127.0.0.1:21999` | 10999 |

容器内监听 `0.0.0.0`，主机只发布回环端口。点选验证码的 `auth.callback_url` 须与主机回环端口一致。若使用文件模式处理验证码，可省略回调端口。多客户同时运行时请分别设置容器名称、主机端口、连接 ID 和状态卷。

镜像以 UID 65532 运行。`keep-id` 映射当前用户，`:U` 会调整卷所有者，示例仅对专用命名卷使用该选项。`:Z` 用于启用 SELinux 的主机。用 `podman stop tinyrill-a` 停止容器，状态卷会保留。请勿上传或跨客户共享状态卷。

## 使用 Podman Compose

使用仓库提供的 `docker-compose.yml` 时，先将 `services.tinyrill.image` 设为实际镜像名，并准备相同的 `local/customer-a-container.yaml`。需要交互式认证时请在前台运行。

```sh
podman compose run --rm --service-ports tinyrill
```

不要同时运行使用相同主机端口或状态卷的两个实例。

## 无人值守运行

示例不挂载宿主机凭据库。可以从受保护的单行密码文件创建 [Podman secret](https://docs.podman.io/en/latest/markdown/podman-secret-create.1.html)。

```sh
podman secret create customer-a-password /private/path/customer-a-password.txt
```

在 `podman run` 的镜像名前加入下列参数。

```text
--secret customer-a-password,target=customer-password,uid=65532,gid=65532,mode=0400
```

将 `auth.secret_file` 设为 `/run/secrets/customer-password`，保留 `auth.remember_password: false`。无人值守时将 `auth.interactive` 设为 `never`，移除 `-it`。若网关要求人工输入，程序会返回退出码 3。请先处理认证，再重新启动，避免反复请求短信或尝试无效密码。

配置项参见 [YAML 配置参考](configuration.md)，挂载参数参见 [Podman run 文档](https://docs.podman.io/en/latest/markdown/podman-run.1.html)。
