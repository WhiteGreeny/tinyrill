<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="internal/management/web/logo-light.svg">
    <img src="internal/management/web/logo.svg" width="96" height="96" alt="tinyrill">
  </picture>
</p>

<h1 align="center">tinyrill</h1>

<p align="center">Connect to multiple VPNs and route each request by domain, IP range or port.</p>

<p align="center">
  <a href="README.md">简体中文</a> · <strong>English</strong>
</p>

<p align="center">
  <a href="https://github.com/WhiteGreeny/tinyrill/releases"><img alt="GitHub Releases" src="https://img.shields.io/badge/GitHub-Releases-202124?logo=github"></a>
  <a href="LICENSE"><img alt="AGPL-3.0" src="https://img.shields.io/badge/License-AGPL--3.0-357767"></a>
  <a href="https://github.com/WhiteGreeny/tinyrill/actions/workflows/build.yml"><img alt="Build and tests" src="https://github.com/WhiteGreeny/tinyrill/actions/workflows/build.yml/badge.svg"></a>
</p>

<p align="center">
  <a href="https://github.com/WhiteGreeny/tinyrill/releases">Downloads</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#guides">Guides</a> ·
  <a href="CHANGELOG.md">Changelog</a>
</p>

tinyrill is a lightweight client for **EasyConnect (EC), aTrust and OpenVPN**. Point your browser and development tools at one local proxy to reach several private networks at once. Each VPN has its own authentication, session state and DNS resolution.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/connections-dark.png">
  <img src="assets/screenshots/connections-light.png" alt="Five example VPN connections in the local manager, with three ready, one awaiting authentication and one stopped" width="100%">
</picture>

*The screenshots show the actual Chinese interface with simulated data.*

## Features

- Use the **local manager** to start, stop and reconnect VPNs individually and complete authentication in your browser. Windows also has a tray menu.
- Define **connection groups** with stable HTTP and SOCKS5 endpoints and ordered rules. A connection can belong to multiple groups.
- Password saving is off by default. You can opt into the **system credential store** or use an encrypted file.
- Run a single connection **in the foreground, as a user service or in rootless Podman**. The manager can start at login on Windows and Linux.

## Quick start

Download the runtime archive for your operating system and CPU from [Releases](https://github.com/WhiteGreeny/tinyrill/releases) and extract it to a new directory. The `-verification` archive is optional. To build from source, use the Go version in [.go-version](.go-version) and run `go build -trimpath -o tinyrill .` from the repository root. Use `tinyrill.exe` on Windows and enable CGO on macOS for Keychain support.

### 1. Prepare a profile

Create a `profiles/` directory and copy one of the files below to `profiles/customer.yaml`. Relative paths in YAML resolve from the directory containing the file. On Windows PowerShell, replace `./tinyrill` with `.\tinyrill.exe` in the commands below.

| Protocol | Example | What to change |
|---|---|---|
| EasyConnect | [customer-a-ec.yaml](examples/customer-a-ec.yaml) | Set `server` and `auth.username`. If the gateway requires TLS 1.1/RC4 for its data channel, review the risks before opting in with `easyconnect.allow_legacy_tls`. |
| aTrust | [customer-c-atrust.yaml](examples/customer-c-atrust.yaml) | Set the gateway and username. Run `./tinyrill auth-info --config profiles/customer.yaml`, then set `auth.method` and `auth.domain` to match the gateway. |
| OpenVPN | [customer-openvpn.yaml](examples/customer-openvpn.yaml) | Set `ovpn_file` to your client profile. Paths inside it are relative to the `.ovpn` file. Set `auth.username` if `auth-user-pass` has no filename. |

For EC and aTrust, enter the gateway as `vpn.example:443` without a URL scheme or path. For aTrust password login, use `auth.method: password` and copy the `domain` value from the `auth/psw` result into `auth.domain`.

Enter your password when prompted. Plaintext `password` fields in YAML are rejected. Give each additional profile a unique `id` and state directory. Changing the ID does not update an explicit `session.state_dir` path.

### 2. Open the local manager

1. Double-click `tinyrill.exe` on Windows or run `./tinyrill` in a terminal.
2. Select **登记连接** (Register connection), enter the full path to the YAML file and join the `default` group. Leaving automatic connection enabled starts the connection immediately.
3. If the status is **已停止** (Stopped), select **启动** (Start). At **等待认证** (Waiting for authentication), select **认证** (Authenticate) and follow the prompts.
4. Once the connection is **已就绪** (Ready), configure your application to use SOCKS5 at `127.0.0.1:1080` or HTTP at `127.0.0.1:1081`. These are the initial endpoints of the default group.

Closing the browser leaves connections running. **停止后台** (Stop manager) or exiting from the Windows tray disconnects all managed VPNs.

### Run one connection in the terminal

Use this option if you prefer to run a single profile in the foreground. Stop any managed instance of the same profile first. Each state directory can have only one active process.

```sh
./tinyrill config-check --config profiles/customer.yaml
./tinyrill run --config profiles/customer.yaml
```

Configure your application with the addresses printed in the terminal. The EC example uses port `21080` for SOCKS5 and `21081` for HTTP. Press Ctrl+C to disconnect.

## Connection groups and routing

Suppose your office portal, development services and cloud database are on separate networks. Register all three connections and point your application at the `default` group. Under **连接组** (Groups) → **编辑** (Edit), set **默认出口连接** (Default target) to **拒绝（REJECT）** and add the three rules shown on the left.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/groups-dark.png">
  <img src="assets/screenshots/groups-light.png" alt="The default and development groups with their proxy addresses, members and ordered routing rules" width="100%">
</picture>

| Destination | Connection | Protocol |
|---|---|---|
| `alpha.example` and its subdomains | `alpha-office` | EasyConnect |
| `beta.example` and its subdomains | `beta-dev` | aTrust |
| IP addresses within `10.30.0.0/16` | `gamma-cloud` | OpenVPN |
| All other destinations | `REJECT` | — |

The first matching rule wins. The selected VPN resolves hostnames. IP range rules apply only when the application supplies an IP address. If two networks share an address range, give them separate group ports. Adapt the IDs in the [group example](examples/group-default.yaml) to your registered profiles.

## Guides

The detailed guides are in Chinese.

| Task | Guide |
|---|---|
| Configure authentication, credentials, certificates and DNS | [YAML reference](docs/configuration.md) · [OpenVPN](docs/openvpn.md) |
| Manage connections, rules and logs | [Local manager](docs/manager.md) · [mihomo integration](docs/mihomo.md) |
| Deploy a service or container | [Background services](docs/service.md) · [Rootless Podman](docs/docker.md) |
| Diagnose login, networking or proxy failures | [Troubleshooting](docs/troubleshooting.md) |
| Compile the client or inspect release files | [Build and release guide](docs/releasing.md) |

## Scope and limitations

- Applications can reach IPv4 destinations via HTTP, HTTPS CONNECT or SOCKS5 TCP CONNECT. Use `socks5h` to pass a hostname to the proxy. The proxy endpoints do not require authentication. Keep them on loopback.
- tinyrill does not create a system TUN interface or change host routes or DNS. Use an external tool for system-wide or per-application routing. SOCKS5 UDP and BIND are unsupported.
- EC and aTrust enforce gateway resource permissions. OpenVPN supports a subset of `.ovpn` directives. A request fails if the selected VPN is unavailable. Direct access requires an explicit `DIRECT` target.

## Contributing

[Report an issue](https://github.com/WhiteGreeny/tinyrill/issues) or read the [contribution guide](CONTRIBUTING.md). Remove private network details and credentials before sharing diagnostics. Please report vulnerabilities privately using the [security guide](SECURITY.md).

## Credits and license

tinyrill is a fork of [zju-connect](https://github.com/Mythologyli/zju-connect) and incorporates contributions from EasierConnect, mihomo and other projects. It is distributed under the [AGPL-3.0](LICENSE). See [third-party notices](THIRD_PARTY.md) for upstream revisions and attribution.
