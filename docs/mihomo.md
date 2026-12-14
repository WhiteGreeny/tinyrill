# 配合 mihomo 使用

如果应用已经支持指定 HTTP 或 SOCKS5 代理，直接填写 tinyrill 的地址即可。需要让多个应用按不同规则使用代理时，可以将 tinyrill 配置为 mihomo 的出站代理。

## 让 tinyrill 选择连接

使用[后台管理器](manager.md)时，先从“连接组”复制组的 SOCKS5 地址。下面的片段把两个域名后缀和一个网段的请求发往默认组，由组内规则选择对应 VPN。

```yaml
proxies:
  - name: tinyrill-default
    type: socks5
    server: 127.0.0.1
    port: 1080
    udp: false
rules:
  - DOMAIN-SUFFIX,alpha.example,tinyrill-default
  - DOMAIN-SUFFIX,beta.example,tinyrill-default
  - IP-CIDR,10.30.0.0/16,tinyrill-default,no-resolve
```

请把代理条目和规则合并到已有配置中。网关和认证地址的规则应放在可能覆盖它们的业务规则之前，业务规则应放在最终规则之前。对应的组配置见 [group-default.yaml](../examples/group-default.yaml)。

假设应用请求 `oa.alpha.example`。mihomo 将域名交给 `127.0.0.1:1080`，tinyrill 的 `alpha` 规则选择 `alpha-office`，再通过这条连接解析和访问目标。组内路由仅处理进入该组的请求。

## 让 mihomo 选择独立端口

前台运行多条连接，或者通过 `manager import` 保留原端口时，可以在 mihomo 中分别配置每条连接。[mihomo.yaml](../examples/mihomo.yaml) 提供三条 SOCKS5 出站、一组手动选择规则和域名示例。请将相应条目合并到现有配置，保留原来的其他规则。

| 客户配置 | SOCKS5 端口 | HTTP 端口 |
|---|---|---|
| [客户 A，EasyConnect](../examples/customer-a-ec.yaml) | 21080 | 21081 |
| [客户 B，EasyConnect](../examples/customer-b-ec.yaml) | 31080 | 31081 |
| [客户 C，aTrust](../examples/customer-c-atrust.yaml) | 41080 | 41081 |
| [OpenVPN](../examples/customer-openvpn.yaml) | 51080 | 51081 |

如果两个客户都使用 `10.0.0.10`，单凭目标地址无法判断应该访问哪一方。可以让不同应用使用不同的端口，或用 `select` 手动选择客户。切换后让应用重新建立连接，以免继续使用旧会话。自动故障切换可能把请求发送给另一个客户。

## 网关和认证地址

接管系统流量时，请单独确认 VPN 网关以及 CAS、OAuth2 等认证地址的访问路径。能从本机直接访问的地址可选择 `DIRECT`。若 B 的网关只有通过 A 才能访问，先连接 A，再将 B 的网关请求交给 A 的代理。避免把建立 B 所需的流量送回 B 本身。

tinyrill 的代理支持 TCP CONNECT。即使 OpenVPN 到服务器使用 UDP，应用也不能通过 tinyrill 的 SOCKS5 入口转发 UDP。上层代理的 UDP 选项应设为 `false`。

## IP 可用但域名访问失败

1. 查看 tinyrill 的连接日志，确认收到的目标和命中的规则。上层代理的 DNS 缓存或 fake-IP 可能使实际传入的域名与应用显示的 IP 不同。
2. 使用 tinyrill 的端口分别请求 IP 和域名，再改用 mihomo 端口重复同样的请求。下面是 Windows PowerShell 示例，请替换为你有权访问的目标和实际端口。

   ```powershell
   curl.exe -q --proxy socks5h://127.0.0.1:21080 --noproxy localhost --connect-timeout 10 --max-time 20 -v -o NUL http://10.0.0.10:8080/
   curl.exe -q --proxy socks5h://127.0.0.1:21080 --noproxy localhost --connect-timeout 10 --max-time 20 -v -o NUL http://portal.alpha.example:8080/
   ```

3. `socks5h` 将域名交给代理解析。若日志显示 `stage=dns`，检查该 VPN 的网关映射和内部解析器。若显示 `stage=authorization` 或 `stage=dial`，按[失败阶段](troubleshooting.md#已就绪但业务无法访问)继续排查。
4. 只有确认域名应固定指向某个 IP 时，才在对应客户的 YAML 中合并以下配置，重新连接使其生效。

```yaml
dns:
  hosts:
    "portal.alpha.example": "10.0.0.10"
```

也可以使用 `+.alpha.example` 匹配域名自身及其子域名。精确映射优先。此设置只影响当前客户，无法增加网关授权。若把映射放在 mihomo 顶层的 `hosts` 下，就会影响共用该配置的所有客户。多个客户使用相同内部域名时，建议保留各自的 DNS 设置。

相关参考包括 [tinyrill DNS 配置](configuration.md#客户内部-dns)、[mihomo SOCKS 出站](https://wiki.metacubex.one/config/proxies/socks/)和 [mihomo 规则](https://wiki.metacubex.one/config/rules/)。
