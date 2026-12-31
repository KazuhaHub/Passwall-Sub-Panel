# PSP × 3X-UI 兼容性

PSP 通过 `/panel/api/*` 对接 3X-UI 面板。本文档维护两件事：

1. **每个 PSP 版本对应的最低 / 已测试 3X-UI 版本范围**（升级前查这里）
2. **历史踩过的兼容性坑**（升级 3X-UI 之前看这里，避免重复踩）

## 当前兼容矩阵

| PSP 版本 | 最低 3X-UI | 已实测通过 | 备注 |
|---|---|---|---|
| **v4 stable（4.0.0–4.99.99）** | **3.4.2** | **3.13.5** | 当前 v4 适配器已在官方 3.13.5 / Xray 26.12.22 发布包上实测（2026-12-31）；十项必需测试全过。**3.12.0 起需要含停用读回修复的 PSP 构建**（见 2026-12-04 记录）；3.13.0 新增的保存校验错误由当前适配器直接判为不可重试（见 2026-12-26 记录） |
| **v4.0.0-beta.9+** | **3.4.2** | **3.9.0** | 历史 beta 验证记录；不将当前 v4 源码的结果套用于旧二进制 |
| **v4.0.0-beta.1–beta.8** | **3.4.2** | 3.7.0 | 历史二进制缺少 3X-UI 3.8.x 所需修复，不随远程清单误抬上限 |
| **v3.9.3+** | **3.4.2** | **3.8.5** | V3 稳定维护线；补齐 Xray 26.9.8+ REALITY ML-KEM 订阅处理，并保留 3X-UI 3.8.x 的负数 `subSortIndex` |
| **v3.9.1–v3.9.2** | **3.4.2** | 3.7.0 | 新增由所选节点执行的 REALITY 目标扫描；旧发行版没有 3.8.x 所需的两项兼容修复 |
| **v3.9.0** | **3.3.0** | 3.7.0 | 共享 client 模型历史版本；保留其原始 3.3.0 floor，不因 3.9.1 新功能反向收紧 |
| **v3.6.2 – v3.8.x** | **3.2.0** | 3.7.0 | 每节点 client(一级 `/clients/*` API),**硬切 ≥ 3.2.0**;per-node 路径是 shared 路径子集 |
| v3.6.0 – v3.6.1 | 3.1.0 | 3.1.0 | 仍走 inbound-scoped 端点;别跑在 3.2.0 上,先升 PSP 到 v3.6.2 |
| v3.5.1 – v3.5.x | 3.1.0 | 3.1.0 | `/inbounds/list` 把 settings 等改成 nested object,见下文 |
| v3.5.0 | 3.0.x | 3.0.x | 跨 3.1.0 升级会破坏 traffic poll |
| v3.4.x | 3.0.x | 3.0.x | 同上 |
| ≤ v3.3.x | 2.x – 3.0.x | 3.0.x | 历史兼容性见 CHANGELOG |

### S-UI

| PSP 版本 | 最低 S-UI | 已实测通过 | 备注 |
|---|---|---|---|
| **v3.9.2–v3.x / v4.x** | 未发布 | V3 **1.6.7**；V4 **1.7.2** | V3 维护线 1.6.7（2026-11-03 UTC）、V4 当前源码 1.7.2（2026-12-29 UTC，官方发布包，linux/amd64；1.7.0、1.7.1 于 2026-12-26 同样实测通过）分别实机验证。**1.6.12 起需要含入站重新启用修复的 PSP 构建**（见 2026-12-26 记录）。未验证历史发布二进制、已有数据库升级或完整代理流量与配额执法。没有编译期 floor。 |

> S-UI 侧没有 `min_sui`：上限验过了，但「支持到多旧」从来没有人确立过，而 `CheckSUI` 只对**显式发布过的** floor 报 too_old。

> 这张表是人看的速查；运行时按 PSP major 取文档，且**每个上游一份**：legacy 构建读 `docs/compat/v3.json`，产品构建读 `docs/compat/3x-ui-v4.json` 与 `docs/compat/sui-v4.json`。`min_xui` 和 `max_tested_xui` 两个字段**都已接入运行时**（PSP 按需拉取并据此判 too_old / untested），S-UI 用 `docs/compat/sui-v4.json` 的 `sui_entries`。
>
> 拆分之前是一份文档同时装两个面板，所以一次 3X-UI 评审要改的文件里也装着 S-UI 的上限。现在**文件名说去哪儿找，文档里的 `applies_to_psp` 说找到的那份算不算数**：名字不是证据，名字只是地址。

**规则**:
- "最低 3X-UI" = 该 PSP 版本能正常工作的最早 3X-UI 版本(低于这个会破)
- "已实测通过" = 适配器已验证的接口上限，具体构建、测试及功能边界见对应验证记录；不代表完整代理流量或已有数据库升级验证
- 任何高于"已实测通过"的 3X-UI 版本都属于**未知风险**——升级前先在一台 panel 上小流量验证
- 抬高 `max_tested_xui` / `max_tested_sui` 时，**同一个改动**里把 `.github/workflows/third-party.yml` 中 `third-party` 的 `PSP_LIVE_3XUI_IMAGE` / `PSP_LIVE_SUI_IMAGE` 默认镜像改成新上限的 `tag@sha256:digest`；CI 跑的就是评审过的上限，`deploy/test_workflow_test.mjs` 会拒绝两者不一致

## 历史兼容性事件

### 2026-12-29 UTC / S-UI 1.7.2 → V4 已测上限 1.7.2

[S-UI v1.7.2](https://github.com/alireza0/s-ui/releases/tag/v1.7.2)（tag 提交
`1db53c34`，sing-box 1.14.12）相对 1.7.1 只有 5 个提交：恢复（导入）数据库时额外去掉
Hysteria2 的文件型伪装，Clash 订阅跳过空的 `server_ports`，Hysteria2 realm 出站去掉
`hop_interval_max`，以及 sing-box 和依赖升级。`/apiv2`、Token 中间件、Client/Inbound 模型和
`service/inbounds.go`（1.6.12 起的最后一个用户离开即停用规则）都没有改动；PSP 不导入数据库、
自行渲染订阅，所以这几处都碰不到 PSP。入站自动停用仍在，仍需要 2026-12-26 记录里的重新启用修复。

用 origin/main `ecee2b41`（= v4.4.0-beta.3，S-UI 适配器自 #521 起未变）在官方 linux/amd64
发布包（`sha256 409a84d6…`，与 SHA256SUMS 一致）的全新临时面板上，`third-party-sui-live`
（`TestLive_SUISurface`、`TestLive_SUIReenablesEmptiedInbound`）通过。另用真实 PSP 和 sing-box
客户端走了完整流程：连通、删光用户后面板停用、空入站不被重新打开、加入下一个用户后恢复并连通、
管理员停用且仍有用户的入站不被打开都通过；用 v4.3.0 同款适配器（`c28a7bda`）跑同样流程，
下一个用户连不上。PSP 节点页仍显示 PSP 自己存的启用状态，而不是面板侧的停用。

官方 `ghcr.io/alireza0/s-ui:v1.7.1` 和 `v1.7.2` 镜像现已发布，所以上限从 1.7.0 直接提到 1.7.2，
CI 固定到 `ghcr.io/alireza0/s-ui:v1.7.2`（`sha256:f3a49912…`）；镜像的层在评审主机上拉不下来，
未在本地运行，由每周的 third-party 任务实跑。证据见
[s-ui-1.7.2.json](compat/evidence/s-ui-1.7.2.json)。未验证历史发布二进制、已有数据库升级、
完整代理流量或配额执法。

### 2026-12-26 UTC / S-UI 1.6.12–1.7.1 → V4 已测上限 1.7.0（需要适配器修复）

[S-UI v1.6.12](https://github.com/alireza0/s-ui/releases/tag/v1.6.12)（上游提交
`a4480f5`）起，非 managed 的 Shadowsocks 2022（aes-128/aes-256，PSP 创建的都是）以及
mixed、socks、http、snell 入站在最后一个用户被删除或移出后，面板会**停用该入站**
（`service/inbounds.go` 的 `lostLastClient` / `opensWithoutUsers`）；同一版本起
（`b4cc6e0`）编辑入站时不带 `enable` 会保留原值，所以之后再加用户也不会恢复。修复前
PSP 把每个 S-UI 入站都报告为启用、从不重新启用，于是用户全部离开后再加入的新用户会被
面板接受但连不上。

**修复**（`internal/adapters/sui/inbound_reenable.go`）：读出入站真实的 `enable`；在添加、
挂载、批量创建或更新客户端之后，如果这类入站处于停用状态，且被分配的客户端只有 PSP
这次写入的那些，就把它重新启用。仍有其他客户端的入站不动——那是管理员有意关掉的。
唯一无法区分的情形：管理员在入站**完全没有用户时**手动停用了它，之后又让 PSP 往里加
用户；数据库里两者一模一样，PSP 会把它重新启用。mixed/socks/http/snell 只有单元测试覆盖：
PSP 不创建也不导入这几类入站，PSP 的客户端写入到不了它们。

新的必需测试 `TestLive_SUIReenablesEmptiedInbound`（两种 SS-2022 加密都测）：删最后一个
用户→被停用、加新用户→恢复、移出→再次停用、挂回→恢复，再在仍有用户时手动停用并加用户
→保持停用。它在 origin/main 的适配器上对 1.7.1 失败，加修复后在 1.7.0、1.7.1 上通过；在
不会停用的 1.6.11 上也通过。`third-party-sui-live` 现在要求两项测试。

1.7.0（`0ff57e83`，sing-box 1.14.10）把路由规则、DNS 服务器与 DNS 规则移到单独的表，保存
带这些字段的 config 会被拒绝；PSP 从不保存 config 对象。1.7.1（`41263f71`，sing-box
1.14.11）只新增规则的启用开关并更新依赖。两版都用官方 linux/amd64 发布包（已核对
SHA256SUMS）在全新 SQLite 上直接运行。**上限停在 1.7.0**：官方
`ghcr.io/alireza0/s-ui:v1.7.1` 镜像尚未发布，而 CI 镜像必须与上限一致；CI 固定到
`ghcr.io/alireza0/s-ui:v1.7.0`（`sha256:4823fa3f…`），镜像发布后再把上限提到 1.7.1。证据见
[s-ui-1.7.0.json](compat/evidence/s-ui-1.7.0.json) 与 [s-ui-1.7.1.json](compat/evidence/s-ui-1.7.1.json)。

未验证：历史 PSP 二进制（不含此修复的构建不应搭配 1.6.12 及以上）、已有数据库升级（含
1.7.0 的路由表迁移）、完整代理流量与配额执法；本地未运行官方容器。

### 2026-12-31 UTC / 3X-UI 3.13.5 → v4 已测上限 3.13.5

3X-UI [v3.13.5](https://github.com/MHSanaei/3x-ui/releases/tag/v3.13.5)（tag 提交 `8557685a`，
Xray 仍为 26.12.22）相对 3.13.0 有 213 个提交，主要是 3X-UI 自己的多节点功能，另有订阅、证书和
路由的小修复。PSP 调用的每个 `/panel/api` 路由方法不变，入站与用户模型只新增 PSP 不读取的可选字段
（`below`、`instance`、`key`、`parentKey`、`trafficResetZone`）；节点 fallback 路径上的错误响应在
`obj` 里带回列表，PSP 不走这条路径。

用 origin/main `a4047e16`（3X-UI 适配器自 #521 起未变，即 v4.4.0 里的版本）在官方 linux/amd64
发布包（`sha256 580cb7ef…`，与发布的 `.sha256` 一致）的全新临时面板上，`third-party-3xui-live`
十项必需测试全过，两项 fail2ban 探测仍为 N/A；`TestLive_XUISurface` 以 `PSP_LIVE_XUI_NO_GITHUB=1`
运行。另用真实 PSP 和 sing-box 客户端在 3.13.5 上走完整流程，19 项全过；v4.3.0 的适配器十项也全过。
CI 镜像固定到 `ghcr.io/mhsanaei/3x-ui:v3.13.5`（`sha256:aff6305d…`），本地未运行。证据见
[3x-ui-3.13.5.json](compat/evidence/3x-ui-3.13.5.json)。未验证已有数据库升级或完整代理流量。

### 2026-12-26 UTC / 3X-UI 3.13.0 → v4 已测上限 3.13.0（错误分类修复）

3X-UI [v3.13.0](https://github.com/MHSanaei/3x-ui/releases/tag/v3.13.0)（tag 提交
`522ad1e4`）内置 Xray-core 26.12.22。相对 3.12.0 的 443 个提交、1499 个文件里，PSP 调用的
每条 `/panel/api` 路由与方法、Bearer 与 cookie+CSRF 认证都未变；`renewalReenables` 与 3.12.0
完全相同，停用读回仍然需要，`TestLive_XUIDisableSurvivesQuotaSweep` 通过。

**行为变化**：保存已启用的入站时严格校验 TLS 证书（PEM 解析、私钥匹配，旧入站也不豁免），
并拒绝无效的 VLESS testseed、TUN guid/autoSystemWfpBlockLeak、WireGuard clientAllowedIPs 和
不规范的 Shadowsocks+REALITY。这些报错原先不匹配任何"不可重试"标记，同步任务会重试到
次数上限。**修复**：`isPermanentPanelMsg` 按每个校验器自己的前缀匹配，12 条单元用例逐字取自
上游源码；在真实 3.13.0 面板上复现的无效 PEM 报错与其中一条完全一致。

官方 linux/amd64 发布包（已核对 `.sha256`）直接运行，十项必需测试全过、fail2ban 两项 N/A。
审阅环境连不上 api.github.com，`TestLive_XUISurface` 以 `PSP_LIVE_XUI_NO_GITHUB=1` 运行，
面板更新查询这一步未测，CI 有网络会测到。CI 镜像固定到 `ghcr.io/mhsanaei/3x-ui:v3.13.0`
（`sha256:d67f2c5e…`）。证据见 [3x-ui-3.13.0.json](compat/evidence/3x-ui-3.13.0.json)。

未验证：本地未运行官方容器、历史 PSP 二进制、已有数据库升级（含启动时对已存出站/传输
设置的改写）、完整代理流量。

### 2026-12-04 UTC / 3X-UI 3.12.0 → v4 已测上限 3.12.0（需要适配器修复）

3X-UI [v3.12.0](https://github.com/MHSanaei/3x-ui/releases/tag/v3.12.0)（tag 提交
`0ed4e035`）内置 Xray-core 26.11.9。相对 3.11.0 的 957 个文件（580 个 Go 文件）改动里，
PSP 调用的每条路由方法与认证均未变；新增路由（按 query 的 `clients/get`、`update`、
`del`，`attachCandidates`、`usageHistory`、HWID 封禁、`trafficSnapshot`、
`overviewHistory`、`networkInterfaces`、`realityWatch`，以及默认关闭的 MCP 端点）
对 PSP 都是附加项。`/clients/update` 变为部分更新（省略的键保留面板原值）：PSP 发送
完整字段不受影响，空 `flow` 保留入站已存的 flow，省略的 `comment` 保留。新增校验（email
为 `.`/`..`、重置周期上限一个世纪、保存入站时检查 `env:` 引用与 TLS 证书文件、入站不得
绑定面板 Web/订阅端口）没有命中 PSP 的载荷。模型改动均为附加项；登录成功后会话被清除
（启动器会重新取 CSRF，无影响），并新增按来源地址的登录限流；首个用户的随机播种不变。

**行为变化：停用不再生效。** 上游提交 `dbb621298`（#6987）新增
`internal/web/service/client_renewal_reenable.go` 的 `renewalReenables`，由
`client_crud.go:799` 调用：只要 `totalGB` / `expiryTime` 留有可用窗口，
`/clients/update` 就会把被配额扫描停用的客户端重新启用，**不管请求体里是不是
`enable:false`**。PSP 推送的上限（面板计数加余量；用尽时为 1 字节哨兵值）始终留有这样的
窗口，所以修复前 PSP 的停用——流量用尽的用户，或仍有余量时管理员的停用——在 3.12.0
上都被改回启用。用官方 3.12.0 镜像的探针实测两种情形都被重新启用，3.11.0 上都保持停用；
紧接着的第二次相同推送则会保持。**修复**：`UpdateClient` 在停用后读回客户端，被改回
启用时重发一次（`confirmDisabled`）。反向验证：绕过 `confirmDisabled` 时，
`TestLive_XUIDisableSurvivesQuotaSweep` 在 3.12.0 上两种情形都失败；启用后在 3.12.0 与
3.11.0 上都通过。该测试已加入 `third-party-3xui-live` 的必需测试，因此 3X-UI 适配器现为
**10 项通过、2 项 N/A（fail2ban）、0 项失败**。

官方容器 `ghcr.io/mhsanaei/3x-ui:v3.12.0`（`sha256:5c7afa41…`，linux/amd64，Go 1.27.4，
Ubuntu 26.04 主机，端口只绑 127.0.0.1）经 `third-party.sh` 启动。PSP 源码为
`origin/main` `35190371` 加分支 `fix/xui-3.12-disable-reenable` 的修复。证据见
[3x-ui-3.12.0.json](compat/evidence/3x-ui-3.12.0.json)；CI 默认镜像同步固定到该摘要。

未验证：历史 PSP 二进制（不含此修复的构建不应搭配 3.12.0）、已有数据库升级、完整代理
流量。

### 2026-12-16 UTC / S-UI 1.6.11 → V4 已测上限 1.6.11

[S-UI v1.6.11](https://github.com/alireza0/s-ui/releases/tag/v1.6.11)（tag 提交
`6c0724a2`，sing-box 1.14.9，Go 1.27.5）。`v1.6.10..v1.6.11`（29 个文件）的源码审阅中，
`database/model/`、`api/apiV2Handler.go` 与 `middleware/` 未动，PSP 使用的路由、Token 认证和
Client/Inbound 模型未变。两处改动挨着 PSP 的调用路径但碰不到它：

- `/apiv2/save` 新增 `configBase`：从过期页面保存全局 `config` 对象会被拒绝（#1374）。只对
  `config` 对象生效，且不带 `configBase` 时照常接受；PSP 只保存 `clients`、`inbounds`、`tls`。
  `load` 的返回多了一个附加的 `configStamp` 键，PSP 不读。
- `X-Forwarded-*` 只信任新设置项 `trustedProxies`，默认只有本机回环。影响登录日志、登录限流和
  Cookie 的 Secure 判断，不影响 Token 请求；反向代理不在同一主机的部署需要自己把代理地址加进去
  （已写进 1.6.11 advisory）。

其余是 S-UI 自身功能：交互式管理员重置、命令行设置证书/私钥、Hysteria2 外部链接保留
Gecko/BBR、Naive 分享链接保留 UDP over TCP。

上游 v1.6.11 源码构建（upstream `test` 构建标签、占位前端、全新 SQLite、内核 running）上，
`third-party-sui-live` 的 `TestLive_SUISurface` 通过，无需修改 S-UI 适配器。官方镜像的层下载在
审阅主机上不可达，所以没有本地执行容器；CI 默认镜像固定到
`ghcr.io/alireza0/s-ui:v1.6.11`（`sha256:471d10ce…`），由每周的 third-party 任务实跑。证据见
[s-ui-1.6.11.json](compat/evidence/s-ui-1.6.11.json)。V3 线未重测，`docs/compat/v3.json` 仍保持
1.6.7。未验证：反向代理后的 trustedProxies 行为、订阅链接改动、已有数据库升级与完整代理流量。

### 2026-12-04 UTC / S-UI 1.6.10 → V4 已测上限 1.6.10

[S-UI v1.6.10](https://github.com/alireza0/s-ui/releases/tag/v1.6.10)（tag 提交
`1a25db5f`，sing-box 1.14.7）跨过 1.6.8、1.6.9 两个版本。1.6.8 新增 Inbound 的 `enable`
字段（PSP 不发送也不读取）；1.6.9 把 sing-box 升到 1.14.6、Go 升到 1.27.4，包含依赖安全
更新、Clash ws 头、保存设置时校验 TLS 证书/私钥配对、导入数据库时 `quick_check`；1.6.10
把 sing-box 升到 1.14.7，备份恢复会清除服务器无法加载的 TLS 路径并提示面板地址，修复 IP
字面量 SNI 与带方括号的 IPv6 域名匹配，`s-ui.sh` 的 start/stop 改为等待完成。
`v1.6.7..v1.6.10`（79 个文件）的源码审阅中，PSP 使用的路由、Token 认证和 Client 模型未变。
唯一的模型变化是 1.6.8 的 `Inbound.enable`：`UnmarshalJSON` 把缺省视为启用，而 PSP 不发送
该字段，所以 PSP 保存入站时会把在 S-UI 里停用的入站重新启用（已写进 1.6.8 advisory，
适配器未改）；1.6.9、1.6.10 因升级内核而在 advisory
中标记 `affects_xray`。

官方容器 `ghcr.io/alireza0/s-ui:v1.6.10`（`sha256:f83daee6…`，linux/amd64）上，
`third-party-sui-live` 的 `TestLive_SUISurface` 通过，无需修改 S-UI 适配器。证据见
[s-ui-1.6.10.json](compat/evidence/s-ui-1.6.10.json)；CI 默认镜像同步固定。V3 线未重测，
`docs/compat/v3.json` 仍保持 1.6.7。未验证：订阅功能、备份恢复、面板自更新、入站停用、
已有数据库升级与完整代理流量。

### 2026-10-25 UTC / 3X-UI 3.11.0 → v4 已测上限更新到 3.11.0

3X-UI [v3.11.0](https://github.com/MHSanaei/3x-ui/releases/tag/v3.11.0) 发布于
2026-10-25，内置 Xray-core 升到 **26.10.21**。相对 3.10.2 的 640 个文件改动里，
PSP 用的 `/panel/api/{inbounds,clients,server,xray}/*` 路由、客户端字段和 Bearer
Token 认证**没有**任何增删改名；新增的两条路由（`clients/get/subId/:subId`、
`inbounds/amneziawgKernelReadiness`）都是附加项。新增的入站校验只覆盖 XDRIVE、
TUIC relay email 和 AmneziaWG keepalive 范围，PSP 都不会生成。

上游源码构建（tag `c621ba90`，darwin/arm64，Go 1.27.3，全新隔离 SQLite）上，面板
回报 `panelVersion=3.11.0`，**九项必需适配器测试全部通过**，两项 fail2ban 按既有
profile 记 N/A。另做了两项补充探测：3.10.0 引入的 SS-2022 校验措辞未变（chacha20
与错误长度 key 仍被永久拒绝，PSP 的 `isPermanentPanelMsg` 依旧匹配）；PSP 的客户端
更新在新版 `KeepAliveValue` 类型和新增的 `clientHostRuleIds` 列下不丢 UUID 与启停
状态——PSP 不发送这两个字段，面板按 3.11.0 的合并规则保留原值。

**本次验证有一处环境限制需要说明**：Xray 26.10.21 没有 darwin 构建，内核在本地
跑不起来（`xrayState=error`）。所有测试都不依赖内核，因此兼容结论只覆盖适配器接口
这一层；每周 CI 的 `third-party` job 用固定 digest 的 linux/amd64 镜像补上真实
内核路径。证据见 [3x-ui-3.11.0.json](compat/evidence/3x-ui-3.11.0.json)。

**升级提醒（写进 advisory）**：新建数据库的首个面板用户改为随机账号密码、只打印
一次到日志；反向代理后客户端地址改取 `X-Forwarded-For` 的代理端，客户端自带的
`X-Real-IP` 不再被信任；XDRIVE、AmneziaWG 内核态、Per-Client Hosts 与 TUIC relay
不属于 PSP 支持范围。

### 2026-11-03 UTC / S-UI 1.6.7 → V3/V4 已测上限 1.6.7

[S-UI v1.6.7](https://github.com/alireza0/s-ui/releases/tag/v1.6.7) 新增
Hysteria2 realm（NAT traversal）与 `hysteria-realm` 服务、订阅节点名移除客户端
remark 前缀的开关，以及面板内检查/执行 S-UI 自更新。安全与稳定性修复包括
`initUsers` 查询参数绑定、安全响应头与发布 URL 校验、订阅标题控制字符过滤、
安装/自更新脚本失败关闭，以及 WARP/标签反序列化的类型断言修复。内置 sing-box
仍为 1.14.4，没有内核版本升级。

PSP 使用的 `/apiv2` 路由、Token 头、Client/Inbound 模型和请求字段在
`v1.6.6..v1.6.7` 间未变。`service/client.go`、`setting.go` 与 `config.go` 的改动
只重建 S-UI 自己保存的订阅链接；`service/inbounds.go` 只是把 `initUsers` 的 id
从字符串拼接改成参数绑定。Hysteria2 realm、S-UI 自身的节点名前缀设置和面板自更新
不在 PSP 已支持范围内，本次不把它们写成新能力。

V4 源码 `36c4c7a7` 和 V3 `release/v3` 源码 `43cd70eb` 分别通过真实面板上的
`TestLive_SUISurface`；V3 另通过 `TestLive_SUIBulkSetEnabled`，验证批量禁用/启用、
UUID 保留、幂等和不存在客户端处理。两次读回版本均为 1.6.7、内核运行。
V3 适配器与 `v3.9.3` tag 一致，较早范围成员沿用未变的接口契约。
上游 `api`、`service`、`sub`、`util` 与 `cmd/migration` 测试通过，无需修改生产适配器。

环境为 Go 1.27.3、darwin/arm64、全新隔离 SQLite、上游 test 构建配置；仅网页使用
占位内容，生产 API 与内核未替换，构建不含 Naive outbound。未验证已有数据库升级、
历史 PSP 二进制、完整代理流量、配额执法、Hysteria2 realm 或 S-UI 面板自更新。
证据见 [s-ui-1.6.7.json](compat/evidence/s-ui-1.6.7.json)。CI 默认镜像同步固定到
官方 `v1.6.7` 的多架构摘要，本地未执行 Linux 容器。

### 2026-10-24 UTC / S-UI 1.6.6 → V3/V4 已测上限 1.6.6

[S-UI v1.6.6](https://github.com/alireza0/s-ui/releases/tag/v1.6.6) 升级 sing-box 到
1.14.4，把 Go 升到 1.27.3，并修复 QUIC 入站空闲会话不被回收导致的内存泄漏（#1294）。
统计写入改为先合并重试行再分批插入；外部 Clash 订阅里的 XHTTP 参数现在会保留；
OpenConnect 客户端证书密钥对生成是新增的 `tls-client` 接口。这些都在 S-UI 自己的
订阅与端点实现里——PSP 自行渲染订阅、自行轮询流量，也不支持 OpenConnect 端点。
源码层面 `v1.6.5..v1.6.6` 的 **`api/`、`model/`、`web/`、`middleware/`、`cronjob/`、
`app/`、`cmd/`、`database/` 没有任何改动**，PSP 使用的 `/apiv2` 路由、Token 头、
Client/Inbound 模型因此逐字节未变。

V4 源码 `e809f871` 和 V3 `release/v3` 源码 `43cd70eb` 分别通过真实面板上的
`TestLive_SUISurface`；V3 另通过 `TestLive_SUIBulkSetEnabled`，验证批量禁用/启用、
UUID 保留、幂等和不存在客户端处理。读回版本均为 1.6.6、内核运行。
V3 适配器与 `v3.9.3` tag 一致，较早范围成员沿用未变的接口契约。
上游 `api`、`service`、`sub`、`util` 与 `cmd/migration` 测试通过，无需修改生产适配器。

环境为 Go 1.27.3、darwin/arm64、全新隔离 SQLite、上游 test 构建配置；仅网页使用
占位内容，生产 API 与内核未替换，构建不含 Naive outbound。未验证已有数据库升级、
历史 PSP 二进制、完整代理流量或配额执法。证据见
[s-ui-1.6.6.json](compat/evidence/s-ui-1.6.6.json)。CI 默认镜像同步固定到官方
`v1.6.6` 的多架构摘要，本地未执行 Linux 容器。

### 2026-10-17 UTC / S-UI 1.6.5 → V3/V4 已测上限 1.6.5

[S-UI v1.6.5](https://github.com/alireza0/s-ui/releases/tag/v1.6.5) 升级 sing-box 到
1.14.3，新增 S-UI 订阅自定义响应头与 gzip，修复周期重置后的客户端状态通知、
Clash UDP 默认值及外部链接解析。相对 1.6.4，PSP 使用的 API 路由、Token 认证、
Client/Inbound 模型未发生破坏性变化；PSP 自行渲染订阅，未使用新增的 S-UI 订阅设置。

V4 源码 `c94259e3` 和 V3 `release/v3` 源码 `43cd70eb` 分别通过真实面板上的
`TestLive_SUISurface`；V3 另通过 `TestLive_SUIBulkSetEnabled`，验证批量禁用/启用、
UUID 保留、幂等和不存在客户端处理。两次读回版本均为 1.6.5、内核运行。
V3 适配器与 `v3.9.3` tag 一致，较早范围成员沿用未变的接口契约。
上游 API、service、sub、util 与迁移测试通过，无需修改生产适配器。

环境为 Go 1.27.2、darwin/arm64、全新隔离 SQLite、上游 test 构建配置；仅网页使用
占位内容，生产 API 与内核未替换，构建不含 Naive outbound。未验证已有数据库升级、
历史 PSP 二进制、完整代理流量或配额执法。证据见
[s-ui-1.6.5.json](compat/evidence/s-ui-1.6.5.json)。CI 默认镜像同步固定到官方
`v1.6.5` 的多架构摘要，本地未执行 Linux 容器。

同时补入此前已完成但未进入 main 的 [1.6.4 实测记录](compat/evidence/s-ui-1.6.4.json)
及升级提示，保留旧 ECH 字段清理说明；V3/V4 当前上限均更新到 1.6.5。

### 2026-10-14（洛杉矶）/ 3X-UI 3.10.2 适配器复核 → v4 已测上限更新到 3.10.2

3X-UI [v3.10.2](https://github.com/MHSanaei/3x-ui/releases/tag/v3.10.2) 发布于
2026-10-14，内置 Xray-core 仍为 **26.10.10**。在源码层面对比
`v3.10.0..v3.10.2`，PSP 使用的 API 路由、客户端字段结构以及 client/server
controller 未变化；本次涉及共享客户端字段合并、节点流量合并和 Shadowsocks 热更新。

本地使用官方 Windows/amd64 发布包，SHA-256 与 GitHub release asset 的摘要一致：
`67cf5f3a1d354f62bf5d0ff27e5a96663ba64761b7d26919b307ac6cca37419e`。
隔离 SQLite 面板仅监听回环地址，独立订阅服务关闭，使用 admin-scoped token。
面板实际回报 `panelVersion=3.10.2`、`xrayVersion=26.10.10`、`xrayState=running`。
9 项必需 live 适配器测试全部通过，两项 fail2ban 按既有 profile 记为 N/A。

另外通过真实适配器补测了两项测试及两个 AES 子场景：

- SS-2022 AES-128 / AES-256 入站和客户端增删改、禁用再启用正常，配额、到期及连接限制保留，Xray 保持 running。
- 不支持的 SS-2022 chacha20 方法和无效 server key 被面板拒绝。PSP 现在也将无效 server key 的错误识别为 `domain.ErrValidation`，避免把确定性配置错误当成临时错误重试；回归测试包含两个 AES 方法的实际返回消息。
- 配置更新保留负数 `subSortIndex=-3`、独立的入站启停及客户端 UUID、启用、配额、到期和设备上限。
- 通过面板 API 配置每周续期后，PSP `UpdateClient` 将 `clients` 和 `client_traffics` 两张表中的 `reset_weekday` 清零。

机器可读记录见 [3x-ui-3.10.2.json](compat/evidence/3x-ui-3.10.2.json)。
CI 固定到 `ghcr.io/mhsanaei/3x-ui:v3.10.2@sha256:6c7e73c5bc4b6d7d70866616f78d6c9866b4904defad3077c1e2b5c1c89c2ec1`，对应 linux/amd64 镜像会由手动完整 Test workflow 验证。

**升级提醒**：Windows 可执行文件由 `x-ui.exe` 改为 `3x-ui.exe`，相关服务、任务
和启动脚本需更新路径；跨过 3.10.0 时仍需阅读下面的内核升级及配置迁移提醒。
最低版本仍为 3.4.2，历史 v3 / v4 beta 的支持声明不变。本次验证覆盖当前源码适配器
与全新隔离面板；不代表旧数据库升级、历史 PSP 二进制、完整代理流量或现存连接连续性认证。


### 2026-10-13 / 3X-UI 3.10.0 适配器复核 → v4 已测上限 3.9.0 抬到 3.10.0

3X-UI [v3.10.0](https://github.com/MHSanaei/3x-ui/releases/tag/v3.10.0) 发布于
2026-10-12，内置 Xray-core 升级到 **26.10.10**，新增 MASQUE、XDRIVE 等协议。
源码核对了提交 `74c3cc38821cabd66ad316ea562851422d0b0063` 相对 3.9.0 的
路由、认证、入站/客户端写路径与启动迁移，并用 CI 固定的同一个容器镜像
`ghcr.io/mhsanaei/3x-ui:v3.10.0@sha256:ef90d07e…`（多架构 index 摘要，
因此 CI 的 amd64 与本次 arm64 跑的是同一份评审过的发布）在隔离 SQLite 面板上
端到端跑了适配器。面板回报 `panelVersion=3.10.0`、`xrayVersion=26.10.10`、
`xrayState=running`。

**接口面**：`/panel/api` 上 PSP 调用的路由**没有增删**；`api.go` 只把
`/inbounds/:id/subSortIndex`、`/clients/bulkResetTraffic`、`/clients/activeInbounds`
加进了 node-sync scope 白名单。`model.Client` 与 `model.ClientTraffic`
逐字节相同，client controller 与 service 逐字节相同，
`traffic_writer.go`、`server.go` 也逐字节相同。`normalizeSubSortIndex` 未变
（0 → 1，显式负数保留），所以 3.9.0 验证过的负数排序行为仍然成立。

9 项 required `TestLive_*`（接口生命周期、REALITY 扫描、连接限制、五组流量底线，
以及共享客户端、迁移、批量删除和两种并发写入）**全部通过**，
`check-go-results.mjs` 判定 `pass`；两项 fail2ban 仍按 profile 记为 **N/A**。
机器可读结果见 [3x-ui-3.10.0.json](compat/evidence/3x-ui-3.10.0.json)。

**3.10.0 新增了入站写路径的保存校验，其中一条需要 PSP 适配。** 这是本次唯一
的代码改动：

1. **SS-2022 的 chacha20-poly1305 被拒绝。** 3.10.0 起
   `validateShadowsocks2022Inbound` 无条件拒绝使用该方法创建/更新的入站
   （xray-core 的多用户身份头只支持 AES）。**这不是能力回退**：实测在 3.9.0 上
   同一个入站会**保存成功、随后让整个内核启动失败**（`only blake3-aes-*-gcm
   methods are supported`，core exit status 23，`xrayState=error`，端口不监听，
   连同这台面板上**其它所有入站**一起停摆）。3.10.0 只是把这个「静默炸内核」
   提前成保存时报错。但 PSP 的节点编辑器仍提供该 cipher，管理员选到它就会撞上；
   `isPermanentPanelMsg` 现已匹配这条文案，让写入**快速失败为 `ErrValidation`**，
   而不是把 sync task 的 ~100 次重试预算烧光、每次尝试写一条审计记录。
   **操作建议**：3X-UI 节点的 SS-2022 请选 `2022-blake3-aes-128-gcm` 或
   `2022-blake3-aes-256-gcm`。
2. **混淆（salamander）密码少于 4 字节被拒绝。** 新增 `validateFinalMaskSalamander`。
   现有 `finalmask` 子串匹配已经把它归为永久失败，无需改代码；补了测试用例钉住它。
   PSP 自己不生成 salamander 密码，只有管理员手工填过短密码才会碰到。

只更新 `docs/compat/3x-ui-v4.json` 的上限、revision、签发/到期时间与 3.10.0 advisory；
最低版本仍为 3.4.2，V3 与历史 beta 的既有认证范围不变。
每周 CI `third-party` 同步固定为
`ghcr.io/mhsanaei/3x-ui:v3.10.0@sha256:ef90d07ea00cf3b76bcd37e7c5025d73788dc188894c6a741c22776a83c2c556`。
本次在本地 Lima VM 用仓库自己的隔离启动脚本实跑了该 Linux 容器（含 24443-24450
节点端口段），验证只覆盖当前源码适配器与全新面板；未运行 PSP 历史发布二进制、
已有面板数据库升级、完整代理流量、完整 PSP traffic/reconcile 链路，或面板/内核自升级操作。
SS-2022/salamander 两处补充探测直接经适配器打 add/update，未走完整的建节点与 reconcile 推送链路。

### 2026-10-03（洛杉矶）/ 3X-UI 3.9.0 适配器复核 → v4 已测上限 3.8.5 抬到 3.9.0

[v3.9.0](https://github.com/MHSanaei/3x-ui/releases/tag/v3.9.0) 发布于 2026-10-03，
内置 Xray-core 升级到 **26.9.30**。源码核对上游提交
`3cd4bf504c3cd8ea9b1c1fdb032a9796c5c43ddb` 的路由、认证、入站、客户端写路径与启动迁移，
并使用官方 `x-ui-windows-amd64.zip` 发布包启动全新本地 SQLite 隔离面板。
发布包 SHA-256 为 `0f90b41c95ce081cc4081ab532bf6ae77e8cbaf55f66c39989d01547c84931a6`，
与 GitHub release asset 的摘要一致；PSP checkout 为 `b0b11571`，Go 1.27.1，windows/amd64。
面板实际回报 `panelVersion=3.9.0`、`xrayVersion=26.9.30`、`xrayState=running`。

**接口兼容，无需改生产适配器。** 上游普通入站更新现在保留存储的客户端集合、生命周期
和入站启用状态，避免旧快照覆盖并发操作。PSP 已通过 `/clients/*` 更新客户端，
通过 `/inbounds/setEnable/:id` 启停入站；配置更新只负责配置，符合新契约。
临时 Go test overlay 另通过真实 PSP 适配器验证：负数 `subSortIndex=-3` 保留；
修改入站备注时，其独立启用状态和客户端 UUID、启用、配额、到期不变；
预置 `resetWeekday=3` 后，PSP `UpdateClient` 将其清零，继续由 PSP 管理续期。

`go test -json -count=1 -timeout=10m ./internal/adapters/xui -run '^TestLive_'`
的 **9 项 required 测试全部通过**：接口生命周期、REALITY 扫描、连接限制、五组流量底线，
以及共享客户端、迁移、批量删除和两种并发写入检查。
`deploy/compat/check-go-results.mjs` 按 `third-party-3xui-live` profile 判定 `pass`，
无缺失、失败或未声明跳过；两项 fail2ban 测试按现有 profile 记为 **N/A**，不计覆盖。
GitHub 更新信息和 Xray 版本列表均实际返回成功，远端 REALITY 扫描返回
`CurveID=X25519MLKEM768`、TLS 1.3、H2 及有效证书。
机器可读结果与制品身份见 [3x-ui-3.9.0.json](compat/evidence/3x-ui-3.9.0.json)。

升级注意事项：

- 启动迁移会改写 XDNS finalmask 的旧字符串列表、WireGuard outbound 的 DNS 策略并新增表/字段；
  迁移失败会阻止启动。上游入站保存和 Xray 配置生成路径也会转换旧 XDNS 形状，但使用 XDNS
  的客户端内核必须支持 26.9.30 新格式。PSP 的普通生成配置不使用 XDNS；手工掩码配置需单独核对。
- REALITY 延续 26.9.8+ 的 ML-KEM 要求，仍需支持相应选项的客户端及刷新订阅。
- 请勿在 3X-UI 为 PSP 受管客户端开启每周或其他面板侧续期/重置周期。
- 新增原生 TUIC、自家节点上的 TUIC/AmneziaWG/MTProto、Telegram 与订阅控制功能不属于本次 PSP 认证。

只更新 `docs/compat/3x-ui-v4.json` 的上限、revision、签发/到期时间与 3.9.0 advisory；
最低版本仍为 3.4.2，V3 与历史 beta 的既有认证范围不变。
每周 CI `third-party` 同步固定为
`ghcr.io/mhsanaei/3x-ui:v3.9.0@sha256:93a7a68e3d0a65be1b02d2bfc1f3ca02d0e800516a403e103cea2d7c7090855d`，
摘要从 GHCR OCI index 读取。本地没有容器运行时，因此 **Linux 容器验证仍由 CI 执行**。
该 job 不在 `pull_request` 上运行；合并前手动触发候选分支的 Test workflow 验证。（现在：真实面板由 `third-party.yml` 运行，不在 Test workflow 里；合并前要验证请手动 dispatch `watch.yml`，它每周也会跑，`release.yml` 在打 tag 前也会跑。）
本次只验证当前源码适配器与全新面板；未运行 PSP 历史发布二进制、已有面板数据库升级、
完整代理流量、完整 PSP traffic/reconcile 链路，或面板/内核自升级操作。

### 2026-09-16 UTC / 3X-UI 3.8.5、S-UI 1.6.3 与 V3 稳定维护线

V3 从 `v3.9.2` 分叉到长期维护分支 `release/v3`。V3 只接受兼容性和稳定性修复，数据库模型保持不变，不包含 V4 的原生节点后端或迁移。

3X-UI [v3.8.5](https://github.com/MHSanaei/3x-ui/releases/tag/v3.8.5) 保持 Xray 26.9.9。面板 API 与 PSP 既有适配器兼容，但 Xray 26.9.9 要求 REALITY ClientHello 以 `X25519MLKEM768` key share 开头。V3.9.3 回移订阅处理：Mihomo 根据缓存的 Xray 版本，仅对 26.9.8+ 的 REALITY 节点输出 `client-fingerprint: chrome` 与 `reality-opts.support-x25519mlkem768: true`；当前 sing-box 没有等价开关，因此省略这类已知不可用节点。另将入站更新的 `subSortIndex` 保留条件从正数改为非零，覆盖 3.8.x 新允许的负排序。

本次用 **V3 分支本身**连接 tag `7ef22f94` 构建的真实 3X-UI 3.8.5 / Xray 26.9.9。完整接口、REALITY 扫描、连接限制、五组流量底线、批量启停、共享客户端迁移、批量删除和并发写入测试全部通过；共享客户端测试使用两个真实禁用入站，无跳过项。面板回报 `panelVersion=3.8.5`、`xrayVersion=26.9.9`，扫描确认 `CurveID=X25519MLKEM768`。因此只有 v3.9.3+ 的新窄范围将 `max_tested_xui` 提升到 3.8.5；v3.9.1–v3.9.2 继续保持 3.7.0。

V4 beta.9 已包含同类修复。当时用「基础清单 + schema-v3 overlay」两份文件表达「beta.9 起认证到 3.8.5、更早的 beta 停在 3.7.0」：基础清单保守，overlay 按完整 SemVer 区分 prerelease。**这套结构已随旧命名一起删除** —— 那一批 beta 不再是任何构建的身份，被它们拆开的那条范围也就没有对象可匹配。现在每个上游一份文档，一条范围。

S-UI [v1.6.3](https://github.com/alireza0/s-ui/releases/tag/v1.6.3) 将 sing-box 升级到 1.14.1，新增实时会话查询/断开和 Snell 多用户支持，并修复客户端重新启用后被流量重置逻辑再次停用的问题。同一 V3 分支在由 1.6.2 数据库升级而来的真实 1.6.3 面板上通过 `TestLive_SUISurface` 和 `TestLive_SUIBulkSetEnabled`：Token、状态、入站及客户端完整生命周期、批量启停与凭据保留均兼容。新增 API 为附加项，Client/Inbound 存储形状未变，无需修改 S-UI 适配器；v3/v4 已测上限均抬到 1.6.3。验证未覆盖完整代理流量。

### 2026-09-14 UTC / 3X-UI 3.8.0 复核 → 需要 PSP 修复，发布上限暂保持 3.7.0

[v3.8.0](https://github.com/MHSanaei/3x-ui/releases/tag/v3.8.0) 将内置 Xray
升级到 **26.9.9**，新增 TUIC sidecar，并迁移全局 `xrayTemplateConfig` 中的
outbound/DNS 旧字段。PSP 管理的是 inbound 快照，不写这些全局 outbound，
现有 REALITY `finalmask.tcp` 清理仍适用，无需增加快照迁移。

发现并修复一处入站更新回归：3.8.0 允许负数 `subSortIndex`，PSP 原来只回传
正数值，编辑上游排序为 `-3` 的入站会漏传该字段，上游将其重置为 `1`。
现在回传所有非零排序值；零值及旧面板缺失字段仍保留原处理。增加 HTTP
读写回读回归测试，覆盖正数、负数、零值与旧面板缺失字段。

当前 v4 源码已有 26.9.8+ REALITY 的 ML-KEM-first 适配：服务器一旦确认运行
Xray 26.9.8+，REALITY inbound 的期望配置会收敛为 `fingerprint: chrome`；节点编辑器
将该选择固定为 Chrome，写接口也执行同一规范化，避免 API／高级 JSON 绕过。Mihomo
订阅只追加 `support-x25519mlkem768: true`，不再在渲染阶段暗中覆盖指纹；已知不兼容的
sing-box 输出仍省略对应 REALITY 节点。每次可信版本观测确认 Xray 26.9.8+ 时，存量受管
inbound 都会幂等收敛；启动探测、面板内置升级和原生节点上报共用这一规则，失败会在后续
观测中重试。应使用支持这些选项的客户端并刷新订阅。
`minClientVer` 留空在 26.9.8+ 不设最低版本，旧 26.7.11–26.7.28 则默认为
26.3.27；PSP 保留显式 `1.0.0` 默认值，修正中英文提示。这一设置不绕过 ML-KEM 要求。

实机验证使用 PSP checkout `06073ca` 加本次修复、3X-UI tag `837addf`、
Go 1.27.1、darwin/arm64 及校验官方 SHA-256 的 Xray 26.9.9 `52a412d`，
启动全新本地 SQLite 面板。仅嵌入 SPA 首页占位文件以运行 API；面板 API 和
内核均未替换成 stub。`TestLive_XUISurface`、`TestLive_XUIConnectionLimits`
及 `TestLive_XUIRealityScan` 通过，版本读回 3.8.0/26.9.9、内核运行，
GitHub 更新信息、内核版本列表和远端 REALITY 扫描均实际返回成功。

`TestLive_XUITrafficFloorMatrix` 的五组检查全部通过：55%/90% 用量不会误停，
老客户端进入新周期仍可使用；耗尽后增加计数会被面板停用，随用量增长推送的
总上限保持稳定。该测试直接向临时 SQLite 写入累计计数，通过真实适配器推送
PSP 的 period/lifetime 换算结果，并等待真实面板停用扫描，不发送代理流量。
临时 Go test overlay 另验证 `-3` 排序在更新后保留、禁用状态创建读回正确，
并用两个禁用入站实际运行五项共享客户端/迁移/批量删除/并发写检查，无跳过项。

这次是当前源码与全新面板验证，未运行 PSP 发布二进制、已有面板数据库升级、
完整代理连接或完整 PSP traffic/reconcile 链路，也未构建或验证上游 SPA。
面板/内核升级的破坏性接口只核对源码路由，未执行。
新 TUIC sidecar、AmneziaWG outbound 和 native UDP hopping 不属于 PSP 当前
3X-UI 功能覆盖；PSP 的 S-UI TUIC 支持不代表已支持 3X-UI TUIC。

**v3/v4 运行时上限均暂保持 3.7.0，新增 3.8.0 升级警告。** 已发布 v3
缺少当前 REALITY 适配，已发布 v4 beta（包括 beta.8）仍有负数排序缺陷。
兼容清单按数字版本匹配，不能区分 `v4.0.0-beta.N` 与 `v4.0.0`；不能把当前
源码测试结果套用于这些旧二进制。包含修复的 PSP 构建与可区分的版本范围明确后，
再发布相应上限。

### 2026-09-13 UTC / S-UI 1.6.2 设置修复复核 → 已测上限 1.6.1 抬到 1.6.2

[v1.6.2](https://github.com/alireza0/s-ui/releases/tag/v1.6.2) 修复设置页保存失败
（[#1258](https://github.com/alireza0/s-ui/commit/3a0759e6e16f3b88ef1050acf6deda24afc9f05f)）：
`GetAllSetting` 返回表单前过滤未知项和迁移标记，数据库中的标记保持不变。
相对 1.6.1，生产代码仅新增这 12 行；其余是回归测试及面板/前端版本更新。
PSP 不使用该设置 API，Token、client/inbound/TLS 接口及 sing-box 1.14.0 均未改变。

使用 S-UI tag `79df629`、固定的 frontend `ab6ed514`、Go 1.26.7、上游 `test`
构建配置、darwin/arm64 启动全新本地面板，PSP checkout `993e305` 的
`TestLive_SUISurface` 和临时 overlay 的凭据、启停、到期、配额、批量生命周期、
服务端计数及维护状态检查全部通过。另验证设置读取后重新保存成功、六个迁移标记仍保留，
并运行上游两个设置回归测试。构建未含 Naive outbound；未验证完整代理流量、配额执法、
已有数据库升级或历史发布二进制。无需修改生产适配器，更新 v3/v4 上限及升级说明，
保留 1.6.0 迁移警告和 1.6.1 登录/维护说明。

### 2026-09-12 / S-UI 1.6.1 适配器复核 → 已测上限 1.6.0 抬到 1.6.1

[v1.6.1 发布说明](https://github.com/alireza0/s-ui/releases/tag/v1.6.1)与
`v1.6.0..v1.6.1` 源码审查未发现 PSP 所用接口的破坏性变化：`Token` 认证、
`/apiv2/save` 信封及 client/inbound JSON 字段保持兼容；状态响应仅增加
`sbd.maintenance`。客户端 edit/editbulk 改为保留服务端流量计数，避免旧表单覆盖新计数。
sing-box 仍为 1.14.0。

从 v1.6.1 tag（`48a67a3`）及其固定的 frontend 子模块构建本地临时面板，
使用 Go 1.26.7、上游 `test` 构建配置、darwin/arm64；该配置不含 Naive outbound，
PSP 使用的 inbound/client API 未替换成 stub。现有 `TestLive_SUISurface` 全部通过，
版本读回 1.6.1、内核运行。临时 Go test overlay 另验证了凭据、启停、到期、配额读回，
批量创建/挂载/删除、editbulk 拒绝覆盖服务端计数，以及维护模式的 stop/running 状态解析。

无需修改生产适配器；同时更新 v3、v4 清单。实测使用当前 PSP checkout，v3 根据未变的
接口契约沿用此证据；没有另运行 v3/v4 发布二进制、已有面板数据库升级或完整代理流量与
配额执法链路。新增 TLS spoofing、OpenVPN/OpenConnect endpoint TLS 不在 PSP 功能覆盖内。
维护模式需要在 S-UI 中退出才能恢复代理服务；PSP 当前仅显示内核停止。
登录失败限流及可信代理调整影响浏览器登录和来源地址识别，不影响 PSP Token 请求。

### 2026-09-10 / xray-core 26.9.8+ REALITY 要求 ML-KEM-first

xray-core 26.9.8+ 的 REALITY 服务端要求 ClientHello 先携带 `X25519MLKEM768` key share。
Mihomo 默认会移除该 key share，只有客户端 proxy 中的
`client-fingerprint: chrome` + `reality-opts.support-x25519mlkem768: true` 组合经当前版本实测可用。

PSP 不把该字段写入 Xray inbound，也不要求管理员逐节点手动开关。订阅渲染根据面板已探测的
Xray 版本自动决定：26.9.8+ 的 Mihomo REALITY 节点生成上述组合；已知不兼容的
sing-box 输出省略该节点；URI-list 不冒充能表达 Mihomo 专用开关。未知版本保留旧输出而不猜测。

详细实测矩阵、内核版本选择和发布闸门见 [ADR 0029](adr/0029-xray-reality-client-compatibility.md)。

### 2026-09-09 / S-UI 1.6.0 实机复核 → 已测上限 1.5.5 抬到 1.6.0

**这一条是被自动发现的，不是被人想起来的。** `cmd/compatwatch` 的**第一次运行**就报了
S-UI 上限落后：上游已发 v1.6.0，而 `max_tested_sui` 还停在 1.5.5。在此之前**从来没有任何东西
看过 `alireza0/s-ui`** —— PSP 只为管理页的角标去拉 3X-UI 的 latest。

**先做源码核，用来决定实机要盯什么**（`git diff v1.5.5..v1.6.0`，96 文件 / +5451）：

- `api/`、`web/`、`middleware/` **完全未改** → `/apiv2` 路由、`Token` 头认证、
  `{success,msg,obj}` 信封都没动。
- `database/model/model.go`（`Client` 和 `Inbound` 都在这里，也就是 PSP 读写的全部形状）
  **逐字节相同**；`service/inbound.go` 未改。
- 这个版本的体量来自一整套 sing-box 1.14 迁移，作用对象是**全局 `config` 设置**
  （dns / experimental / route）和 **TLS 对象**——两者 PSP 都不是作者。

**唯一落在 PSP 写入路径上的行为变化**：`service/client.go` 新增 `validateClientName`——
拒绝空名、拒绝与其它客户端**全局重名**（更新时豁免 `id != client.Id`）、保存前 trim。
PSP 三条都满足：客户端名就是 PSP 的 email，非空；
按 `uk_psp_client(panel_id, email)` 每面板唯一；不含空白（`admin_settings.go:309`
在写入边界 trim 了 `email_domain`）；而 `UpdateClient` 先读回 model 再保存，所以行自己的
id 在场，唯一性检查会豁免它。**净效果是变好**：一个与既有客户端赛跑的创建现在会报错，
而不是悄悄产生一个重复行，PSP 现有的错误路径会把它排进重试。

**实机验证**：从 v1.6.0 tag 用仓库自己的 `build.sh` 流程构建（Go + `s-ui-frontend` 子模块），
起一个 scratch 面板，用 PSP **自己的适配器**跑 `TestLive_SUISurface`——
**14 个方法、23 处断言全过**，`GetServerStatus` 报 appVersion `1.6.0`（正是兼容闸读的那个字段），
core running。新校验的空名分支也在这个面板上确认触发
（`save: client name must not be empty`），与重名分支同属一个函数。

**未验证的（适配器本来就不实现）**：`SetInboundEnable`（S-UI 没有 per-inbound 开关）、
IP / 设备上限（S-UI 的 client 模型两者都没有，通过能力 API 声明）。

同时发布了 **S-UI 的第一条 advisory**（1.6.0，warning）：sing-box 1.14 会一次性改写管理员的
全局配置，而且**有两处它不会替你改**——legacy DNS address 过滤器和 DNS 规则的 `strategy`
动作，因为迁移它们要重排规则并插入 evaluate 动作、会改变解析结果，得手工转换。

### 2026-08-26 / 3X-UI 3.7.0 实机复核 → 已测上限 3.6.0 抬到 3.7.0

**背景**: 上游 2026-08-24 发 3.7.0，delta 很大（134 commits / 835 文件 / +78310 −23261）。和上次一样从源码现搭了一台：Go 1.27.0 编译 v3.7.0 的 linux/amd64 二进制（只 stub 了 `internal/web/dist`，SPA 与 `/panel/api` 无关），配 3.7.0 `go.mod` 锁的那个 Xray-core —— commit `5ca6f4b` / v26.7.28。

**先说一条好消息**: 那个 commit 和 3.6.0 锁的是**同一个**。也就是说 **3.7.0 不动 Xray-core**，没有 3.5.0 / 3.6.0 那种「升级面板顺带升级并重启 Xray」的连带风险，advisory 里 `affects_xray` 记的是 `false`。

**复核结论（PSP 代码零改动，LIVE-VERIFIED）**: 面板报 `panelVersion 3.7.0 / xray 26.7.28 / state running`，用 PSP **自己的适配器**跑了 8 个 `TestLive_*` —— `TestLive_XUISurface`、`TestLive_XUIRealityScan`、`TestLive_XUIBulkSetEnabled`，加上原有 5 个共享 client 用例（MultiInboundClientSurface / SharedClientMigrationFlow / BulkDelPreservesSharedClient / ConcurrentSameClientNoCorruption / TwoClientsSameBackendNoCorruption）—— **8/8 全绿**。

delta 虽大但没碰 PSP 的面：PSP 调用的 inbound / client / server **controller handler 与 3.6.0 逐字节相同**，只有一个例外（`clients/update/:email`，见下）；`BulkAttachResult` / `BulkDetachResult` / `BulkCreateResult` / `BulkDeleteResult` / `BulkSetEnableResult` / `PanelUpdateInfo` 这几个 PSP 解析的结构体也逐字节相同。`model.Client` / `model.ClientRecord` / `model.Inbound` 的改动全是**新增 JSON 字段**（`limitHwid`、`resetDay`、`resetMax`、`trafficReset`、`trafficResetDay`、`forwardedPorts`、`allowedIPsByInbound`、`disableFlow`、`tunnelAllowedIPs`、`/server/status` 上的 `amneziawg` 块、reality 扫描行上的 `privateTarget` / `certChainValid`），Go 直接忽略。

`min_xui` 仍是 3.4.2 —— 3.7.0 没有删掉任何 PSP 依赖的路由。

**两个运维注意事项（都实机验证过，但都不需要改 PSP 代码）**:

1. **API token 现在有 scope 和过期时间。** 3.7.0 给 `api_tokens` 加了 `scope`（`admin` / `monitor` / `node-sync`）和 `expires_at`，并且用一个 allowlist 中间件强制 scope；更狠的是 `MatchToken` 对 scope 不在这三个值里的 token **直接判定认证失败**（不是「scope 不够」，是当作无效 token）。

   **现有 token 不受影响**：`migrateApiTokenScopeAndExpiry` 在 `InitDB` 里随启动跑，把空 scope 补成 `admin`、`expires_at` 补成 0。**这条是手工实测过的**：在跑着的面板上把 scope 列清空、重启、再用原 token 请求 —— 迁移把它改回了 `admin`，token 照常被接受（`server/status` 200，`panelVersion 3.7.0`）。

   **会坏的是新建的非 admin token**（以下 403 全是实测，不是推断）：`monitor` scope 连 `/inbounds/list` 都 403，所有 `/clients/*` 也 403；`node-sync` scope 在 `/inbounds/list/slim`、`/inbounds/get/:id`、`/inbounds/setEnable/:id`、`/clients/get/:email`、`/clients/:email/attach`、`/clients/bulkCreate`、`/clients/bulkDel`、`/clients/bulkEnable`、`/server/getXrayVersion`、`/server/getPanelUpdateInfo`、`/server/scanRealityTargets` 上都 403。PSP 的 `doJSON` 会把 403 包成 `domain.ErrValidation`，也就是**永久失败、不重试**。→ **给 PSP 用的 token 必须是 `admin` scope 且不设过期**。

2. **新的面板侧客户端字段会被 PSP 的更新清掉。** `clients/update/:email` 现在也绑定 `limitHwid`，并且无条件写 `limit_hwid` / `reset_day` / `reset_max`；`trafficReset` 更绕一点 —— `normalizeClientTrafficReset` 会把缺省的空值先变成字面量 `"never"`，于是 `applyClientRecordMerge` 那个「非空才覆盖」的守卫就形同虚设。

   实测：一个 `limitHwid=3 resetDay=15 resetMax=5 trafficReset=monthly trafficResetDay=15` 的客户端，被 PSP `UpdateClient` 更新**一次**之后变成 `0 / 0 / 0 / never / 1`。

   这是 PSP **全量替换语义**（见 `UpdateClient` 的注释）作用在 3.6.0 里根本不存在的字段上，不算回归 —— 但意味着：**不要在 3X-UI 界面上给「PSP 管理的客户端」配这些字段**，它们的配额与生命周期归 PSP 管。`xui_advisories["3.7.0"]` 里已经把这条写进升级确认弹窗。

   **两半后来都处理掉了，方向相反，各有各的道理**：续期那半边改成**显式关闭**（见下），HWID 那半边改成**由 PSP 接管**（见再下）。

   **后续（2026-08-26）：续期那半边已经在代码里处理掉了，但方向和「保留」相反。** 深挖之后发现，把 `resetDay` / `resetMax` / `trafficReset` / `trafficResetDay` **保留下来才是 bug**：面板的 `autoRenewClients`（`internal/web/service/inbound_traffic.go`）会挑出 `reset_day > 0` 且已过期的客户端，**改写它的 expiryTime 并把 up/down 清零**。到期与流量账本是 PSP 的，让面板在背后跑自己的续期周期，等于悄悄给 PSP 已经停掉的用户续命、或者抹掉 PSP 用来计费的计数器 —— 比现在的清零严重得多。

   所以 `buildClientUpdateJSON` 现在在**更新路径上显式发送** `resetDay=0 / resetMax=0 / trafficReset=never / trafficResetDay=1`。之前 PSP 是靠**巧合**拿到这组值的：它不发这些键 → 绑成 Go 零值 → 面板的 `normalizeClientTrafficReset` 把 `""`→`"never"`、`0`→`1`。问题在于上游**本来就写了保留守卫**（`applyClientRecordMerge` 里的 `if incoming.TrafficReset != ""`），只是被那个 normalizer 跑在前面给架空了——而那个守卫的注释说它存在的目的正是防止过期的节点快照抹掉已存的周期，也就是上游**意图是保留**。哪天上游把 normalizer 挪到 merge 之后，PSP 的「沉默」就会从「关闭」变成「保持现状」，PSP 管理的客户端会无声无息地被拉进面板侧自动续期。显式发送让 PSP 的意图不再依赖那个顺序。

   **后续（2026-08-27）：HWID 那半边改成由 PSP 接管，方向和续期相反。** 续期字段 PSP 要的是「永远关闭」，所以显式钉死；设备上限 PSP 要的是「我说了算」，所以**收归自己所有**。

   清零之所以曾是两害相权的选择：不发 → 上游把缺失键绑成 0 → `EnforceHwidForSubID` 在 `limit <= 0` 时一律放行，**等于静默关掉设备绑定校验**，而设备列表照常显示、界面上看不出失效；回显 → `setClientLimitHwidByEmail` 把重算的 sub 级 MAX 喂给 `trimClientHwidsForSubID`，**永久删除**超出上限、最久未使用的设备注册行，读-改-写窗口内的任何变化（管理员调高上限、一台设备刚注册）都会造成不可恢复的丢失。丢一个标量好过删数据。

   **所有权消灭了这个两难。** PSP 现在下发的是 `User.DeviceLimit` —— **自己的意图值，不是回显**，因此根本不存在读-改-写窗口，trim 做的正是设备上限该做的事。运维方改在 **PSP 的用户编辑界面**里设，和到期时间、流量上限一致。详见 [connection-limits.md](connection-limits.md)。

   **一个执行侧前提（已实测）**：同批加入的并发 IP 上限（`limitIp`）走 core 的 online-stats API（不需要访问日志），但执行被**两道闸**门控 —— `resolveEnforce` 在 Linux 上「有上限但没装 fail2ban」时直接返回 `false`，`updateInboundClientIps` 随即早退，**不封禁也不断连**；`checkFail2BanInstalled` 还额外要求环境变量 `XUI_ENABLE_FAIL2BAN` 未设或等于字面量 `"true"`——**设成 `1` 反而会关掉执行**。装上之后实际做两件事：面板经 xray API `RemoveUser`+重加**掐断该客户端全部连接**（仅 vmess/vless/trojan/shadowsocks/hysteria），fail2ban 再按固定日志格式在防火墙层封那个 IP。**这两道闸现在由 PSP 主动探测**（3.7.0 的 `GET /server/fail2banStatus`，随版本探测顺带一次；该探测挂在流量轮询上，默认 5 分钟一轮），结论落在 `xui_panels.ip_limit_enforcement` 上并显示在服务器列表和填写上限的表单里。详见 [connection-limits.md](connection-limits.md) §5.1、§5.2。

   **只发在更新路径**：创建路径本来就落在同一组值上，在那里加键只会让 PSP 不分块发送的 `/clients/bulkCreate` 请求体白白变大（面板有 10 MiB 上限）。

   **对 3.7.0 以下面板无副作用，而且是实测的不是推理的**：这些字段在 3.4.2 / 3.5.0 / 3.6.0 的 `model.Client` 上根本不存在，gin 用的是 `encoding/json` 默认的忽略未知键（面板从没开 `DisallowUnknownFields`）。为了不停在「读源码推断」，**从源码编译了一台真的 3.6.0 面板**，用 PSP 自己的适配器打过去，更新被正常接受并生效，整套 `TestLive_*` 在 3.6.0 和 3.7.0 上都是绿的。

   **`limitHwid` 有意不修，这一条要说清楚。** 它是唯一真实的损失：清成 0 等于**关掉设备绑定校验**（`EnforceHwidForSubID` 在上限 ≤ 0 时一律 `Allowed = true`），而且设备列表照常显示，界面上看不出校验已经失效。但**回写一个刚读到的值比清零更危险**：`setClientLimitHwidByEmail` 会把重算出的 sub 级 `MAX(limit_hwid)` 喂给 `trimClientHwidsForSubID`，那个函数**按 last_seen 倒序保留 limit 条、其余直接 DELETE**。只要在「读」和「写」之间管理员调高了上限、或者用户多注册了一台设备，回写旧值就会**永久删掉**用户的设备注册记录；而清零会让裁剪停在 `limit <= 0` 的早退上，一行都不删，丢的只是一个可以重新填的数字。把可恢复的标量损失换成不可恢复的行删除是笔亏本买卖，所以 PSP 保持不发。根因在上游：缺省的键被绑成 0 而不是「未设置」，改成 `*int` 就好了。

**一条对 PSP 纯粹是好事的上游改动**: `setRemoteTraffic` 的节点快照合并，以前是「一发现某 client 合并完没有任何挂载就立刻硬删」，3.7.0 换成了软标记（`sync_orphaned_at`）+ 15 分钟宽限 + 重新挂上自动撤销标记。一次误判不再是不可恢复的。

**本次验证的两处局限（如实说明）**:

- 面板是**全新安装**，所以「只在升级时才会发生」的行为是靠读源码复核的，不是观察到的。唯一例外是上面那条 api-token 迁移 —— 那条是手工把列清空后真的走了一遍升级路径。
- `/server/getPanelUpdateInfo` 和 `/server/getXrayVersion` **拿不到真实数据**，因为验证机器没有到 `api.github.com` 的路由。两条路由都确认存在且有应答（真 404 的话测试会挂），且它们的 handler、`PanelUpdateInfo` 结构体、`panel.GetUpdateInfo` 函数体与已实机验证过的 3.6.0 **逐字节相同** —— 所以这两个端点在 3.7.0 属于 **SOURCE-VERIFIED**，不是 live。

  顺带在 `client_live_surface_test.go` 里给这两处加了一个**显式开关** `PSP_LIVE_XUI_NO_GITHUB=1`：不设时行为不变（面板抓取失败照样 fatal），设了才降级成记 log。之所以不无条件放宽 —— 面板的失败信封和「真的响应结构变了」在这里长得一样，无条件容忍等于连真回归一起吞掉。路由是否存在则**两种情况下都断言**（404 永远 fatal），那正是这个 smoke 要抓的东西。

### 2026-07-30 / 3X-UI 3.6.0 实机复核 → 已测上限 3.5.0 抬到 3.6.0

**背景**: 上游当天发 3.6.0（"Trend-First Overview, xray-core v26.7.28, Subscription Correctness & Panel Hardening"，103 commits / 432 文件 / +26310 −8804）。手头没有现成的 3.6.0 面板，所以**从源码现搭了一台**：用 Go 1.26.5 编译 v3.6.0 的 darwin/arm64 二进制（只 stub 了 `internal/web/dist`，SPA 与 `/panel/api` 无关），配上官方 Xray-core **26.7.28**（commit `5ca6f4b`，正是 3.6.0 `go.mod` 锁的那个），API token 按 `crypto.HashTokenSHA256`（纯 SHA-256 hex、无盐）直接写库引导。面板报 `panelVersion 3.6.0 / xray 26.7.28 / state running`。

**复核结论（代码零改动，LIVE-VERIFIED）**: PSP 触及的端点在 3.6.0 全部仍在、形状未变。

**本次新增了 `TestLive_XUISurface` / `TestLive_XUIRealityScan`**（`internal/adapters/xui/client_live_surface_test.go`）—— 3X-UI 一直缺 S-UI 那样的全表面实机测试（`TestLive_SUISurface` 有，3X-UI 只有 5 个窄口径用例、且要求面板预先有 ≥2 个 inbound）。新测试**自带 scratch inbound（禁用态、高端口，从不真正 bind）并自清理**，可以直接指向一台全新面板。它驱动的是适配器本身而非另写脚本，因此验证的就是生产代码路径。

- **读路径**: `server/status`(3.6.0 / xray 26.7.28)、`getPanelUpdateInfo`(`{channel:stable,currentVersion:3.6.0,latestVersion:v3.6.0,updateAvailable:false}`，`channel` 是新增附加键，Go 忽略)、`getXrayVersion`(tag 数组)、`getWebCertFiles`、`/inbounds/list` + `/list/slim`、`/clients/get`。
- **写路径**: inbound `add`→`get`→`update`→`setEnable`→`del`；共享 client `add`(多 inbound)→`get`→`update-by-email`(full-replace，totalGB→2GiB、enable=false 均生效，uuid 保持不变)→`attach`/`detach`→`bulkAttach`/`bulkDetach`→`bulkCreate`(`created:1`)→`bulkDel`(`deleted:1`)→`del-by-email`；外加 per-node 时代的 `AddClient`/`UpdateClient`。
- **`scanRealityTargets`**: 实机返回完整可解析的一行（Feasible/TLS13/H2/X25519/证书/7 个 serverNames）。这条路由就是当前 `MinXUI=3.4.2` 这个 floor 的由来，必须健康。
- **破坏性端点**: `POST /updatePanel`、`POST /installXray/:version` 仅确认路由存在（`internal/web/controller/server.go:70-71`），未执行。
- **PSP 字符串匹配的两处文案未变，且实机观测到**：删后 `clients/get` 回 `{"success":false,"msg":"Obtain (record not found)"}`（`isClientNotFoundMsg` 命中）；端口冲突回 `"Something went wrong (port 18443 (tcp) already used by inbound '...' (#1) on *\n)"`（PSP 自 3.4.2 起就匹配的 `already used by inbound` 措辞，`client.go:511` / `node.go:947`）。

**发布说明里三个看着吓人、实际与 PSP 无关的改动**:
1. **"openapi.json moved behind session auth"** —— 确实从公开路由 `g.GET("/panel/api/openapi.json")` 挪进了带鉴权的 `/panel/api` 组（`api.GET(...)` + `api.Use(checkAPIAuth)`）。**PSP 从不拉它，运行时零影响**；只是以后做兼容复核时得带上 token 才能取到。
2. **"node API tokens made write-only"** —— 指的是 3X-UI **自家多节点**的凭据，不是 PSP 粘贴的那个面板 API token。Bearer token 仍然打通 `/panel/api` 全部路由，由上游自己新增的特征化测试 `internal/web/controller/api_auth_test.go` 的 `TestCheckAPIAuth_BearerSuccess` 加本次全部实机写操作共同证明；新增的 mTLS 客户端证书分支是**纯附加**，`api_authed` 照旧置位，CSRF 中间件照旧放行写操作。
3. **"legacy tgId values repaired on upgrade"**（`16b2bcf9`）—— 修的是历史遗留的**字符串** tgId；`model.Client.TgID` 类型没变（仍 `int64`，只加了 gorm 索引 `idx_clients_tg_id`）。PSP 自 3.2.0 起就一直发整数（`client.go:1227/1235`），本来就在正确的一边。

另外新增的 `ConfigEnvelopeMiddleware` 挂在 api 组上，但在没有 `Content-Encoding: zstd` / `X-Config-Sha256` 时直接 `c.Next()` 透传，PSP 两个都不发。

**路由表 diff**: `v3.5.0 → v3.6.0` 只**新增 1 条**（`GET /clients/get/tgId/:tgId`，Telegram 查询，PSP 用不上），**删除 0 条**。

**两个 upgrade-only 观察项**（全新安装的实机 smoke 结构上看不到，靠逐 commit 源码核补齐；两者都只影响**手工配置过 finalmask 的 inbound**，PSP 自己创建的节点结构上免疫）:

1. **新开机迁移 `InboundRealityFinalmaskTcpStrip` 会就地改写存量 inbound 行**（`internal/database/db.go:1174` 门控、`:1690` 主体）—— 对 `security == "reality"` 的 inbound 删掉 `finalmask.tcp`。全新安装在 `db.go:1081` 预置了 seeder 名，所以永不触发。**已升级**的面板上它会凭空制造漂移：PSP 升级前抓的配置快照仍带 `finalmask.tcp`，`inboundcfg.InSync` 比对 streamSettings（`inboundcfg.go:211`）判定不一致 → reconcile 的轴 A 反向推送默认开启（`reconcile.go:81`）→ 推上去被 `validateFinalMaskRealityCombo`（`inbound.go:1345`）**永久拒绝** → 节点「配置同步」停在 `pending`，并反复产生 `inbound_config_push_failed` 审计记录。**订阅内容不受影响**：PSP 只读 `finalmask.udp`（Hy2 salamander 混淆，`render/streams.go:32`、`protocols.go:244-245`），从不读 `finalmask.tcp`，该节点只是退回渲染时回源拉取。触发条件极窄：得是 ≤3.4.2 时代手工建的、带 `finalmask.tcp` 的 REALITY inbound，被 PSP 导入接管，然后直升 3.6.0。**3.6.0 在这件事上是净利好** —— 这个组合会让 Xray-core 在首个连接时崩溃（[XTLS/Xray-core#6453](https://github.com/XTLS/Xray-core/issues/6453)），迁移修的是一台本来就躺了的面板，而推送被拒正好挡住 PSP 把崩溃配置又还原回去。**处理办法**：在 PSP 节点编辑器里重新保存一次该节点（SPA 会重新生成 streamSettings，REALITY 节点不会带 finalmask），漂移即消。
2. **新增 `validateFinalMaskXmcProfiles`**（`inbound.go:773`，挂在 `:921` AddInbound 与 `:1348` UpdateInbound）—— Xray-core 26.7.28 把 XMC（Minecraft 伪装）掩码的 `usernames` 换成了 `profiles`（每项要 username + uuid + texturesValue + texturesSignature），并去掉了 `"Dream"` 默认值，于是旧格式掩码保存时被硬拒。**没有 DB 迁移去修存量行**，面板改为在生成运行配置时内存里丢弃该掩码（`xray.go:319`）并打告警 —— 所以面板照常启动，只是那条 inbound 失去伪装。PSP 全代码库对 `xmc` **零引用**（`.go`/`.ts`/`.tsx` 全无命中），只可能通过「接管一条别人手工建的 XMC inbound」这一条路碰到。

**结论**: `max_tested_xui` 3.5.0 → 3.6.0（`v3.json` 三条 active entry 同步）；`min_xui` / `version.MinXUI` const / drift-guard **均不动** —— 3.6.0 没有引入任何 PSP 现在开始依赖的新能力。另加一条 `3.6.0` 的 `xui_advisories`（`warning` / `affects_xray: true`），把上面两个 finalmask 观察项和 xray-core 重启提示放进升级确认框。

**关于更高效的端点（本次顺带盘的，非兼容性问题）**: 3.6.0 没有带来新的提效端点（唯一新路由是 Telegram 查询）。但盘路由表时发现**几个自 3.4.2 就存在、PSP 至今没用的批量端点**，采纳它们不需要抬 floor：`clients/bulkEnable` / `clients/bulkDisable`（PSP 目前是逐用户 `clients/update/:email` 全量替换来启停，配额超限/到期批量处理时是 N 次调用 + N 次 xray 重载）、`clients/delDepleted`、`clients/bulkResetTraffic`、以及 `GET /clients/list`（PSP 的 `ListClientInbounds` 现在是拉 `ListInbounds` 再逐个解析每条 inbound 的 settings JSON 反推出来的）。这些是**后续优化项**，需要各自单独做 TDD + 实机验证后再接，不在本次兼容复核范围内。

### 2026-07-13 / PSP 3.9.1 接入节点侧 REALITY 目标扫描 → floor 3.3.0 抬到 3.4.2

**结论**：3X-UI 的 `POST /panel/api/server/scanRealityTarget` 与 `/scanRealityTargets`、对应 `reality_scan.go` 服务实现均从 **v3.4.2** 开始存在；v3.4.1 及更早标签不存在这些文件/路由。因此 PSP 3.9.1 的最低 3X-UI 版本准确调整为 **3.4.2**。

**PSP 实现策略**：管理员在节点创建/编辑页选择 3X-UI 服务器后打开扫描器；PSP 只鉴权并代理 URL-encoded `targets`，TLS/证书/ALPN/X25519/延迟探测由该 3X-UI 节点执行。返回结果携带 `source_panel_id/source_panel_name`，界面明确展示扫描来源；点击“使用”只回填 `dest + serverNames`，不会自动保存。没有 PSP 本机扫描回退，避免中央面板与节点出口不同导致误判。

**安全与资源边界**：扫描 API 仅 admin 可用，PSP 侧按来源 IP 限制每分钟 6 次、输入文本上限 16 KiB；3X-UI 侧继续负责 SSRF 防护、最多 32 并发、CIDR 最多 256 IP、总任务最多 512。CIDR 最坏情况可能超过普通 API 的 30 秒，PSP 只为该请求单独放宽到 75 秒。

**兼容矩阵处理**：`version.MinXUI` 与 v3 compat 最新 entry 同步设为 3.4.2；另保留窄范围 `v3.9.0..v3.9.0` entry（min 3.3.0），避免篡改历史版本事实。

### 2026-07-13 / 3X-UI 3.5.0(xray-core 26.7.11)REALITY 认证回归 → minClientVer 显式设置修复

**背景**: 面板从 3.4.2(xray 26.6.27)自动升级到 3.5.0(xray 26.7.11)后,一条此前正常工作的 TCP+REALITY inbound(VLESS + xtls-rprx-vision,端口 443)所有客户端(用户的 mihomo/Clash Verge,以及排查时用官方最新 Xray-core 客户端复现)全部连接失败,同一面板上的 shadowsocks inbound 不受影响。

**排查过程(逐项排除)**:
- 网络/端口本身没问题:TCP 三次握手正常,拿一个未认证的探测者(裸 openssl s_client,SNI 打 dest 域名)去连,能正确回落到伪装网站的真实证书——说明 REALITY 监听、回落路径是健康的。
- 密钥没问题:用 `xray x25519 -i <privateKey>` 反推,确认面板存的 privateKey/publicKey 数学上配对正确。
- 不是 mihomo 专属问题:下载官方 Xray-core v26.7.11 二进制,拿面板真实的 publicKey/shortId/UUID 原样发起握手,同样失败(`uConn.Verified: false` → `REALITY: processed invalid connection`),排除客户端指纹(chrome/firefox 都试了,结果一致)和客户端版本问题。
- 不是进程该重启没重启:`restartXrayService` 重启过,现象不变。
- 用全新密钥、全新端口建一条临时 inbound(测完即删)复现,现象甚至更严重——连伪装回落都直接卡死无响应,证明问题不是这条 inbound 自己的历史包袱,是这台面板 3.5.0 + xray-core 26.7.11 组合本身的问题。

**根因**: Xray-core commit [`af7eb68`](https://github.com/XTLS/Xray-core/commit/af7eb68)(随 v26.7.11 发布)把 REALITY 服务端行为改成:`realitySettings.minClientVer` 留空(以前的含义是"不限制客户端版本")现在会被服务端默认成 `"26.3.27"`,任何自报 Xray-core 版本低于这个值的 REALITY 客户端一律被当成未授权连接、回落到伪装网站。这个改动的动机是 Chrome/uTLS 指纹新鲜度(见 [XTLS/Xray-core#6181](https://github.com/XTLS/Xray-core/pull/6181) 讨论,RPRX 提到俄罗斯 GFW 已经在针对陈旧 Chrome 指纹限流),**不是一个访问控制/安全机制**——REALITY 真正的准入门槛(privateKey 派生的 AuthKey)完全不受这个字段影响。当天社区已有两份独立报告命中同一个 bug:[XTLS/Xray-core#6482](https://github.com/XTLS/Xray-core/issues/6482)(v26.6.27→v26.7.11 回归,现象一致)、[#6477](https://github.com/XTLS/Xray-core/issues/6477)(mihomo v1.19.28 客户端,官方回复确认修复方式是显式设置 `minClientVer`)。

**修复**: 通过 `/panel/api/inbounds/update/{id}`(读-改-写,保留全部 22 个既有 client / 密钥 / shortId / dest 不动)把该 inbound 的 `minClientVer` 从 `""` 显式改成 `"1.0.0"`,拉 `/panel/api/server/getConfigJson` 确认改动已进入正在跑的 xray 进程。管理员的真实客户端随后确认恢复正常。面板与 xray-core 都保持最新版(3.5.0 / 26.7.11)不动,无需回退。

**PSP 侧结论**: 与 PSP 代码无关——PSP 从不读写 `minClientVer`、不创建 REALITY inbound,`render` 包(`streams.go` / `urilist.go`)对着这台面板实时配置核对过,pbk/sni/sid/fp/spx 全部解析正确,纯粹是 3X-UI/xray-core 服务端的上游回归。

**未解决 / 待观察项**:
1. 临时 inbound 复现时"伪装回落也卡死"这个更严重的现象没有深挖根因(为避免在生产事故现场继续制造噪音,测完即删)。以后在这台面板(或同版本组合)上新建 REALITY inbound,建议先小流量验证再批量发给用户,不要假设新建的一定能用。
2. 顺带发现 `realitySettings.dest` 在 3.5.0 里对已有(经历过迁移)的 inbound 返回时改名成了 `target`,但 `/inbounds/add` 新建的 inbound 读写时仍然认 `dest`——同一版本下字段名不统一,取决于 inbound 是老迁移的还是新建的。PSP 的 `xuiStreamSettings.RealitySettings.Dest`(streams.go:41)本身在 PSP 里全代码库零引用,不受影响,但提醒以后手工拼 inbound payload 时注意。

**给未来的建议**: 如果某条 REALITY inbound 在 3X-UI 升级后(尤其是跳到 xray-core 26.7.x 系列)突然所有客户端都连不上、且用官方最新 Xray-core 客户端从零复现也失败,先查 `minClientVer` 是不是被新版本默认收紧了,显式设一个低版本号(如 `"1.0.0"`)就是最小侵入的修复,不需要回退 xray-core 版本。

### 2026-07-01 / 3X-UI 3.4.2 实机复核 → 已测上限 3.4.1 抬到 3.4.2

**背景**: 上游发 3.4.2。拿一台真实 3.4.2 面板(`panelVersion 3.4.2`, xray `26.6.27`)用 API token 做实机复核。

**复核结论(LIVE-VERIFIED)**: PSP 触及的接口仍在,形状稳定;3.4.2 可以直接兼容 PSP 当前 v3 线。OpenAPI 中 PSP 调用的 `/inbounds/*`、`/clients/*`、`/server/*` 路由全部存在;`updatePanel` / `installXray` 仅确认路由存在,未执行。

实机 smoke 覆盖:
- server/status、getPanelUpdateInfo、getXrayVersion、getWebCertFiles
- inbounds list/listSlim/get/add/update/del/setEnable(临时禁用 inbound,测完清理)
- clients add(多 inbound)/get/update-by-email/del-by-email、attach/detach、bulkAttach/bulkDetach、bulkCreate/bulkDel

**响应形状**: `/inbounds/list` 和 `/list/slim` 仍返回 nested object,PSP `flexJSON` 可解析;`/clients/get` 返回 `{client, externalLinks, inboundIds, usedTraffic}`,其中 `externalLinks` / `usedTraffic` 对 PSP 是附加字段,Go 会忽略。`min_xui` 不变:v3.9.0+ 仍为 3.3.0,v3.6.2-v3.8.x 仍为 3.2.0。

**结论**: `max_tested_xui` 3.4.1 → 3.4.2(`v3.json` 两条 active entry 同步);无需 PSP 代码改动。

### 2026-06-26 / 3X-UI 3.4.1 源码核 → 已测上限 3.4.0 抬到 3.4.1

**背景**: 上游发 3.4.1(Rolling Dev 通道、日志查看器重做、内存优化、client 批量操作等)。3.4.0(下一条,2026-06-24 实机已核)的 patch 版,本次按完整 `v3.4.0...v3.4.1` commit 列表**源码核**(未实机)。

**复核结论(代码零改动,SOURCE/CHANGELOG-VERIFIED)**: 整个 delta **没有动到任何 PSP 调用的端点 / 响应形状 / 数据模型 struct / DB schema / 认证路径**。
- **client 改动是附加或利好**:
  - `feat(clients)` 批量启停 + 批量设 XTLS flow(#5524)—— commit 明说 **「no new endpoint, DB column, or migration」**,flow 走既有 inbound-JSON→SyncInbound 路径,是 `bulkAdjust` 的一个**可选字段**,PSP 现有调用不受影响。
  - `fix(web)` #5543「删除多 inbound client 时无视 shared email 从运行时移除」—— 正是 PSP「一个 shared client 跨多 inbound」模型,这个修复**让 `DelClientByEmail`/`BulkDelByEmail` 的运行时清理更正确**,对 PSP 是利好。
- **其余全在 PSP 不碰的子系统**:3X-UI 自家订阅引擎(`PROTOCOL/TRANSPORT/SECURITY` 变量、Incy、`{{TRAFFIC_USED}}`)、tgbot、原生多节点(node traffic history)、tunnel(`rewritePort` null)、outbound、日志查看器、dev-update 通道。
- **数据模型**:`model.Client`/`xray.ClientTraffic`/`model.Inbound` 未变,无相关 schema 迁移;无 auth/CSRF 改动。

**两个非阻塞观察项**(不影响现有部署,记录备查):
1. **新 VLESS 加密模式**(#5517):若管理员给某 VLESS inbound 配了新加密模式,PSP 渲染将来可能要补对应的 client `encryption` 字段 —— 属**后续渲染支持**,不是兼容性破坏。
2. **#5520 恢复 Vision flow + 一次性 `MigrationRestoreVisionFlow` 启动迁移**:3X-UI 现在会在 flow-eligible inbound 上自愈 client 的 Vision flow。对 PSP 良性(reconcile 会重新收敛,PSP 自己的 flow 推导本就在该补的地方补 Vision)。

**结论**: `max_tested_xui` 3.4.0 → 3.4.1(v3.json 两条 entry 同步);`min_xui` / `version.MinXUI` const / drift-guard 不动。**升级建议**:可以升 —— 若手头有一台已升 3.4.1 的面板,跑一遍 traffic poll + 加/删 client 实机确认更稳妥,我可以补做实机复核。

### 2026-06-13 / 3X-UI 3.3.1 实机复核 → 已测上限 3.3.0 抬到 3.3.1

**背景**: 上游发 3.3.1(自 3.3.0 起一次大重构 + 多节点/安全修复一批)。拿一台已升到 **3.3.1 的真实面板**(`panelVersion 3.3.1`、xray `26.6.1`)用 API token 端到端复核。

**复核结论(代码零改动,LIVE-VERIFIED)**: PSP 触及的端点在 3.3.1 全部仍在、形状未变。实机 smoke-test(临时 inbound + client,测完自清理):17 个非破坏端点全 `success:true`,2 个破坏性端点(`updatePanel`、`installXray`)在 OpenAPI 路由表里确认存在(不实打)。
- **读路径**: `/inbounds/list` + `/inbounds/list/slim` 仍把 `settings`/`streamSettings`/`sniffing` 返回为 nested object(`flexJSON` 原样吞下),`clientStats` 带齐 `id/inboundId/email/up/down/total/enable/expiryTime/reset/lastOnline`(slim 把 `settings.clients` 裁到 `{email,enable}`);`/inbounds/get`、`/clients/get/{email}` 回 `{client:{uuid,…},inboundIds,usedTraffic}`——`usedTraffic` 是新增的**附加同级键**,Go 忽略;ID 仍从 `uuid` 取、非 `id`。
- **写路径**: inbound `add`→`get`→`update`(**读-改-写**,改 remark 同时保住已有 client)→`setEnable`→`del` 全 `success:true`;client `add`→`get`→`update`(full-replace,totalGB 1GiB→2GiB 已生效)→`del`(删后 get 回 `(record not found)`,`isClientNotFoundMsg` 命中)→`bulkCreate`(`created:1`)→`bulkDel`(`deleted:1`,新增的附加 `skipped[]` 被忽略)。
- **server**: `/server/status`(panelVersion 3.3.1 + xray version)、`/server/getPanelUpdateInfo`(`{currentVersion:3.3.1,latestVersion:v3.3.1}`)、`/server/getXrayVersion`(tag 字符串数组)、`/server/getWebCertFiles`(`{webCertFile,webKeyFile}`)全正常。

**3.3.0→3.3.1 变更对 PSP 的影响 = 无**(80 commits / 425 文件,但对 PSP 纯**附加**,逐 tag 比对源码确认):大头是**源码树重构**(`web/controller/*`→`internal/web/controller/*`、`database/model/*`→`internal/database/model/*`,git rename 89-96%,HTTP 层无感);`model.Client` 与 `xray.ClientTraffic` **逐字节一致**(`tgId` 仍 int64/数字);`model.Inbound` 只**新增**字段(`SubSortIndex`/`ShareAddrStrategy`/`ShareAddr`);唯一响应形状变化是 `/clients/get` 新增附加键 `usedTraffic`;唯一新增 inbound 路由是 `POST /inbounds/pushClientTraffics`(多节点,PSP 不调);服务层「按 email 匹配 client / partial update 保 UUID」修复与 PSP 一贯按 email 驱动 update/del 的做法一致。随版带 **GHSA-jm48**(Xray 日志路径限定在面板日志目录)——升级理由之一。故 `min_xui` 维持 3.2.0、`version.MinXUI` const 与 drift-guard 不动。

**未复核项**: cookie(用户名/密码)登录这次仍没验(只有 API token)。token 模式是 PSP 验证过且推荐的路径(cookie 模式对不安全方法要 `X-CSRF-Token`,token 模式不受约束)。

### 2026-06-12 / 3X-UI 3.3.0 实机复核 → 已测上限 3.2.8 抬到 3.3.0

**背景**: 上游发 3.3.0(minor 版本,自 3.2.8 起新增多节点/客户端分组/自定义 geo/出站订阅等一批功能)。拿一台已升到 **3.3.0 的真实面板**(`panelVersion 3.3.0`、xray `26.6.1`)用 API token 端到端复核。

**复核结论(代码零改动,LIVE-VERIFIED)**: PSP 触及的端点在 3.3.0 全部仍在、形状未变。实机 smoke-test(临时 client,测完自清理,全 `success:true`):
- **读路径**: `/inbounds/list` + `/inbounds/list/slim` 仍把 `settings`/`streamSettings`/`sniffing` 返回为 nested object(`allocate` 为 `null`,`flexJSON` 原样吞下),`clientStats` 带齐 `email/up/down/total/enable/expiryTime/reset/lastOnline`(新增的 `uuid`/`subId` 及 inbound 级 `originNodeGuid`/`lastTrafficResetTime`/`trafficReset` 都被 struct 忽略)。`/clients/get/{email}` 回 `{client:{uuid,email,enable,flow,password,auth,expiryTime,totalGB,…},inboundIds}`(PSP 从 `uuid` 取 ID,非 `id`)。
- **写路径(全部按 panel 唯一 email)**: `add` → `get`(回读 uuid/email/enable/totalGB/inboundIds 全对)→ `update`(full-replace,totalGB 1GiB→2GiB 已生效)→ `del`(删后 get 回 `(record not found)`)→ `bulkCreate`(`created:1`)→ `bulkDel`(`deleted:1`)。
- **server**: `/server/status`(panelVersion 3.3.0 + xray version)、`/server/getPanelUpdateInfo`、`/server/getXrayVersion`(tag 字符串数组)、`/server/getWebCertFiles`(`{webCertFile,webKeyFile}`)全正常。

**3.2.8→3.3.0 变更对 PSP 的影响 = 无**: delta 纯**附加** —— 一批新端点(`clients/groups/*`、`clients/bulkAdjust|bulkAttach|bulkDetach|delDepleted`、`custom-geo/*`、`nodes/*`、`xray/outbound-subs/*`、`server/getNew{UUID,VlessEnc,EchCert,mldsa65,mlkem768}`)——**没有任何 PSP 调用的路由被删或改形状**,故 `min_xui` 维持 3.2.0、`version.MinXUI` const 与 drift-guard 不动。多节点注意点同 3.2.8:inbound 现在带 `originNodeGuid`,但 PSP 每个 `(panel,inbound)` 用唯一 email、一个 client 只落一个 inbound,3X-UI 自家多节点对 standalone PSP 仍是 no-op(部署仍建议对接单机 3X-UI,见下文)。

**未复核项**: cookie(用户名/密码)登录这次没在 3.3.0 上验(本次只有 API token)。token 模式是 PSP 验证过且推荐的路径(3.2.x 起 cookie 模式对不安全方法要 `X-CSRF-Token`,token 模式不受约束)。

### 2026-06-05 / 3X-UI 3.2.8 实机复核 → 已测上限 3.2.7 抬到 3.2.8

**背景**: 上游 2026-06-05 当天发 3.2.8(此前 3.2.7 是 source-verified 抬上来的)。拿一台已升到 **3.2.8 的真实面板**(`panelVersion 3.2.8`、xray `26.6.1`)端到端复核。

**复核结论(代码零改动,LIVE-VERIFIED)**: PSP 触及的端点在 3.2.8 全部仍在、形状未变。实机 smoke-test(临时 inbound + client,测完自清理,全 `success:true`):
- **inbound**: `add` → `get`(回读 `security=tls` / `certificates:[]` / `serverName` / `settings.fingerprint` 全对)→ `update`(内联证书)→ 回读字节级一致 → `del`。
- **client(全部按 panel 唯一 email)**: `add` → `get`(`obj.client.uuid` 在、`email/enable/flow/password/auth/expiryTime/totalGB` 在原位、`inboundIds` 在)→ `update`(改 enable,回读已生效)→ `del`(删后 get 回 not-found)→ `bulkCreate`(`created:2`)→ `bulkDel`(`deleted:2`)。
- **server**: `/server/status`(取到 panelVersion 3.2.8 + xray version)、`/server/getPanelUpdateInfo` 正常。

**3.2.7→3.2.8 变更对 PSP 的影响 = 无**: delta 主要是 multi-node(3X-UI 自家主从节点功能)、client 批量性能、订阅格式。唯一碰 client API 的是 **#4892「scope remote client update/delete to one inbound」**——这是 multi-node 专属;PSP 每个 `(panel,inbound)` 用唯一 email、一个 client 只落一个 inbound,所以该改动对 PSP 是 no-op,已被实机 update/del 正常生效证实。3.2.8 的 client obj 新增 `security/group/comment/createdAt/updatedAt/reverse` 字段是**附加**的,Go json 自动忽略,不影响解析。

### 2026-06-02 / 3X-UI 3.2.6 复核 → 已测上限 3.2.0 抬到 3.2.6

**背景**: 上游 3X-UI 在 3.2.0 之后又出了 3.2.5 / 3.2.6,拿到一台真实 3.2.6 面板复核 PSP 是否需要适配。

**复核结论(代码零改动)**: PSP 触及的整个 3X-UI 面 = `internal/adapters/xui/client.go` 里那 15 个端点
(`/login`、`/panel/api/inbounds/{list,get,add,update,del,setEnable}`、`/panel/api/clients/{add,update,del}`、
`/panel/api/server/{status,getPanelUpdateInfo,updatePanel,installXray,getXrayVersion}`),在 3.2.6 **全部仍在、形状未变**。
逐项实测/核对:

- **序列化**: `/inbounds/list` 仍把 `settings` / `streamSettings` / `sniffing` 返回为 nested object(`allocate` 直接省略),
  `flexJSON` 原样吞下,下游解析器无感。3.1.0 那次破坏不会重演。
- **clientStats**: 仍返回 `email/up/down/total/enable/expiryTime/reset/lastOnline/uuid/subId`,流量轮询所需字段齐全。
- **subId(3.2.5「enforced unique subId per client」)**: 对 PSP 是**非问题**。PSP 构造 `ClientSpec` 时从不设 `SubID`(`sync.go`),
  面板服务端自动生成唯一值——实测一台面板 24 个 client 的 subId 全部互不相同,且每 user 的多 client 共享同一 uuid、各自独立 subId。
- **CSRF(3.2.x 新增)**: Bearer(API token)模式不受 CSRF 约束(实测 Bearer POST = HTTP 200)。
  **注意**: cookie(用户名/密码)模式下 3.2.x 对不安全方法要求 `X-CSRF-Token`——PSP 的 username/password 回退模式**未在 3.2.x 上验证**,
  生产请优先用 API token 模式(PSP 本就 token 优先)。

  **3.7.0 上已实测为不可用(2026-09-04)**: 对着实机面板用 username/password 建 Client 并调用,
  `POST /login` 直接回 **HTTP 403、空 body**(CSP 头带 `form-action 'self'`), PSP 侧表现为
  `login: unexpected end of JSON input (raw: )` —— 登录发生在拿 CSRF token 之前, 所以回退模式在 3.7.0 上进不去。
  换成 admin scope 的 API token 后同一套调用全部通过。
  **结论: 3.7.0 面板必须用 API token**, 这一条已从「未验证」升级为「已知失效」。
- **tgId / keepTraffic**: `tgId` 早已按 int64 发(v3.6.2 修);`/clients/del?keepTraffic=0` 与文档「不传 keepTraffic=1 即清流量」一致。

**写路径已实测**: 在 3.2.6 实机上跑了 client add→get→update→del 与 bulkCreate/bulkDel 的一次性 smoke-test(临时 client,测完自清理),全部 `success:true`、删后 get 回 `(record not found)`。配合读路径(traffic poll 的 `/inbounds/list`),3.2.6 端到端验证通过。

**顺带采纳 3.2.x 更省端点(v3.6.3-beta.15)**: traffic poll 改用 `/inbounds/list/slim`(只要 clientStats,丢掉 settings.clients 大字段);按 email 取单 client 走 `/clients/get/{email}`(替代拉整 inbound 再扫);删节点/删用户走 `/clients/bulkDel`、挂节点批量加用户走 `/clients/bulkCreate`(N 次网络调用+N 次 xray 重启收成 1 次)。bulkCreate 的重复项由面板报在 `skipped`(reason 含 "already in use"),据此收养归属。

**这几个新端点对 `min_xui=3.2.0` 下限仍兼容 —— 已在真实 3.2.0 面板(panelVersion 3.2.0、xray 26.5.9)端到端实测确认(2026-06-02)**:
- `/inbounds/list/slim`:3.2.0 **HTTP 200**(存在),clientStats 字段集与 3.2.6 逐字节一致。
- `/clients/get/{email}`:存在,existing→`{client,inboundIds}`,缺失→`" (record not found)"`(与 3.2.6 同,`isClientNotFoundMsg` 命中)。
- `/clients/bulkCreate`:`[{client,inboundIds}]` → `{created,skipped:[{email,reason}]}`,重复项 reason 含 "already in use"(M5 收养命中)。
- `/clients/bulkDel`:裸数组被拒、`{emails,keepTraffic}` → `{deleted:N}`(与 3.2.6 同)。
- 单条 add→get→update→del 全通,subId 仍服务端自动生成。

故 `min_xui=3.2.0` 是诚实的:存在性 + 契约形状都在真实 3.2.0 上验过,不只是「假定一致」。slim 在 3.2.0 即 HTTP 200,故 `ListInboundsSlim` 不加版本兜底(沿用本项目硬切下限、不维护兼容 shim 的一贯做法)。

**另需留意 — 3X-UI 原生多节点(Nodes 功能)**: 3.2.x 起 3X-UI 自带「central panel + 子节点」聚合,会按 email 跨节点聚合客户端流量。
PSP 自己就做多面板聚合(Node = 单个 inbound),若把 PSP 指向一台已配子节点的 central panel,clientStats 会是跨节点聚合值 →
与 PSP 的「一 inbound 一 node」模型冲突。**部署建议**:PSP 对接的 3X-UI 保持单机,不要再套 3X-UI 自己的 node 聚合。

### 2026-05-23 / 3X-UI 3.1.0 → PSP v3.5.0 破坏

**症状**: 任何升级到 3X-UI 3.1.0 的 panel 一旦被 PSP 接入,traffic poll Phase 1 fetch 全失败,日志报
"cannot unmarshal object into Go struct field of type string"。表现为所有 user 流量数据停止更新。

**根因**: 3X-UI 3.1.0 改了 `/panel/api/inbounds/list` 响应:
- `settings` / `streamSettings` / `sniffing` 从 escaped string(`"settings": "{\"clients\":[]}"`) 改成 nested object(`"settings": {"clients":[]}`)
- `allocate` 从 escaped string 改成 `null`
- 写端仍接受 legacy escaped-string 写法,没破坏

PSP `rawInbound` 这四个字段定义为 Go `string`,`json.Unmarshal` 一个 object 进去直接报错。

**修复**: PSP v3.5.1 新增 `flexJSON` 类型(nested object/array 原样捕获,null → "")。**硬切只支持 3X-UI ≥ 3.1.0**——不再维护 3.0.x 兼容路径,因为自用项目可以控制对接版本。

**附带发现**:
- 3.1.0 `clientStats[*]` 多了 `uuid` / `subId` / `lastOnline` 字段——Go json 默认忽略未知字段,PSP 当前 `rawClientTraffic` 不受影响
- `lastOnline` 是个免费的"用户最近活跃时间"素材,未来可以做"在线徽章"
- 新增端点 `/inbounds/list/slim`、`/inbounds/options`、`/clients/list/paged`、`/clients/{add,update,attach,detach}`——PSP 当前不用,但 slim 是未来 traffic poll 优化候选

## 升级 3X-UI 时的检查清单

1. **查本文的兼容矩阵**——目标版本是否在当前 PSP 版本的"已实测通过"范围内?
2. 不在范围内的话: 先升级 PSP 到支持目标 3X-UI 版本的版本
3. 升级**单台** panel 先,观察 5-10 分钟:
   - PSP traffic poll 日志无错(看 `traffic poll panel` warn 行)
   - PSP reconcile axis A 日志无错
   - 一个 user 用真实客户端拉订阅看是否能连
4. 全部正常后再升级其它 panel
5. **不要批量升级**——3X-UI 任意小版本都可能像 3.1.0 这样改 schema

## 当 3X-UI 升级踩到新破坏怎么办

1. 立即记录到本文的"历史兼容性事件"
2. PSP 这边: 走 patch 版本(v3.5.x) 修复兼容性,**同时更新兼容矩阵的"最低 3X-UI"**
3. 更新 `reference_xui_v3_api_break` memory(项目 memory 系统),把"这次踩坑 + 修复方式"沉淀

## 维护 `docs/compat/v<MAJOR>.json` 的 SOP

每个 PSP major 一个基础 JSON 文件(v3.x 都拉 `docs/compat/v3.json`,v4.x 都拉 `v4.json`)。
这是 v3.6.0-beta.7 引入的 per-major 分文件设计,理由见 ARCHITECTURE.md。
基础文件可用 `range_overlay` 指向同源 schema-v3 范围文件；旧版本忽略该字段，新版本据此
按完整 SemVer 区分 prerelease。升级 overlay 失败时不会部分应用新范围。

### 什么时候会有人告诉你该改了（2026-09-09 起自动化）

`max_tested_xui` / `max_tested_sui` 是这个文件里**唯一一个没人动它也会过期**的事实——
它是一句关于「上游还在发版」的断言。而它过期的表现是**单向沉默的**：PSP 会拒绝一次
超出已测上限的面板升级（`version.MaxTestedXUI`），所以**管理员被挡住了，而能改这个
文件的人什么都不知道**，有时要过好几个月。

`.github/workflows/watch.yml` 的 `compat` 作业每周一跑 `cmd/compatwatch`，把两个上游的
`/releases/latest` 跟这个文件里**最新那条 entry**（`psp_max` 最大的，与
`TestMinXUIConstMatchesCompatJSON` 同一条选择规则）的上限比一次。

三种结果，**两种是红的**：

| 退出码 | 含义 | 你该做什么 |
|---|---|---|
| 0 | 两个上游都没超过上限 | 无 |
| 1 | 某个上游发版超过了上限 | 走下面的复核流程，**人工**抬上限 |
| 2 | **比不出来**（上游仓库搬家、API 变形、被限流） | 修 watcher —— 这**不是**「一切正常」 |

退出码 2 也是红的，是刻意的：一个我们**读不到发布列表**的上游，和一个**什么都没发**的
上游，在监控上长得一模一样，把两者合并就等于把一个坏掉的探测器变成一张健康证明。
（这条规则由 `TestUnknownIsNeverAnAllClear` 和 `TestCompareCeilingNeverCallsAnUnanswerableQuestionCurrent`
守着，两个都做过变异验证。）

**这个 job 永远不会自己改这个文件。** 抬上限的全部价值就在于「有人真的验过」，
一个自动 bump 数字的 job 恰好是在断言它没有检查过的那件事。它只负责让「该复核了」
这件事**可见**。

### 何时改 / 改什么

- **新 3X-UI 出 patch 版本(无 API 改动)** ── 在 `docs/compat/3x-ui-v4.json` 里把
  覆盖你 PSP 版本那条 entry 的 `max_tested_xui` 改成新版本号,顺手更新 `issued_at`
  和 `notes`。commit + push 到 main → 所有该 major 的 PSP 部署 60 秒内自动感知。
  **S-UI 改 `docs/compat/sui-v4.json`** —— 两个上游是两份文档,改一份不会碰另一份的上限。
- **PSP 发新 minor (比如 v4.0 → v4.1)** ── 在 `docs/compat/3x-ui-v4.json` 加新 entry,
  `psp_min: "4.1.0"`, `psp_max: "4.1.99"`,把新 entry 放在 `entries` 数组**最前**
  (first-match-wins 让新版优先匹配)。
- **PSP 发新 major (比如 v4 → v5)** ── 新建 `docs/compat/3x-ui-v5.json`、
  `docs/compat/sui-v5.json` 与 `docs/compat/passwall-node-v5.json`,各自的
  `applies_to_psp` 从只覆盖 v5.0 的 baseline 开始,PN 那份另需一条 v5 的
  `released_nodes`。**旧 major 的文档保持不动** —— `v3.json` 是这样,新建的 v4 三份
  也一样:仍跑那个 major 的部署继续从它们的文件名拿数据。
- **patch 级精度区间(罕见)** ── 比如 v3.6.5-v3.6.8 单独验过 3.2.0,其它 v3.6.x
  还是 3.1.0:在 entries 数组前面插入一条更窄的 entry(narrower 在前 = first-match
  生效),broader 的 baseline 在后面兜底。
- **抬高最低版本(硬切)** ── entry 的 `min_xui` **已接入运行时**(PSP 拉到后按它判
  too_old),但它和代码里的 `version.MinXUI` const **是同一个下限的两处表述,必须相等**:
  `TestMinXUIConstMatchesCompatJSON` 会读这个 JSON 断言"覆盖最新版本那条 entry 的
  `min_xui` == const",**drift 直接让 `go test` 红**——所以改下限时**两处一起改**,忘了
  哪处提交前测试就拦住你(这正是 v3.6.2 漏掉 const、3.1.0 面板没警告那个坑的防忘闸)。
  运行时 `ActiveMinXUI() = max(MinXUI, JSON min_xui)` 只是安全网:正常发版两者相等、max
  是空操作;万一某次 drift 漏过测试发了版,取较高值兜底,下限永远不会被错误降低。

### entries 数组语义

- 每个 entry 是 PSP 版本的**闭区间** `[psp_min, psp_max]`(含两端)
- schema-v2 基础文件的 `psp_min` / `psp_max` 端点只写 stable semver `vX.Y.Z`；
  schema-v3 overlay 使用完整 SemVer，可写 `v4.0.0-beta.9` 这类端点并按数字 prerelease 标识比较
- **first-match-wins** ── 数组顺序就是优先级,narrower / 更新的 entry 放前
- 重叠 OK,顺序决定胜出

### compat 范围的拉取时机(reactive)+ 拉不到的故障容错

PSP 启动时先读本地 cache(`<DataDir>/compat-cache.json`)装入上次成功 fetch 的范围,
之后**不主动周期性拉 GitHub**。compat JSON(`docs/compat/v3.json`)只在**探测到某面板版本
对不上当前缓存范围**时才拉(reactive,v3.7.0):

- 版本探测(boot / 每次流量轮询 tick,默认 5 分钟 / Servers 页 Test)算出 `CheckXUI(panelVersion) != Supported`
  时才 `RefreshRemoteCompat`(60s 节流——同一 tick 多台对不上合并成一次)再重判;
- upgrade-panel 闸门**强制**拉一次(force,跳节流),保证"是否支持"判定不吃旧缓存。

所以**全兼容的机群对 GitHub 零 compat 流量**;一台太新的面板,等维护者 bump 了 `max_tested`,
PSP 下一次 tick 会自动重拉、自动转 Supported(无需重启/翻页)。

> "有新版可升级"角标是另一条——`RefreshLatestXUI` 查 GitHub release tag,**仍主动** + 30 分钟节流,
> 因为本地没有任何信号能告诉你"上游出了新版本",天生没法 reactive。

任何一步失败(网络挂 / JSON 解析错 / major 不匹配 / 没匹配 entry)只是让 CheckXUI 返回 Unknown,
admin 仍可通过 upgrade-panel 的 `force` 按钮强制升级 — 不是 hard wall。(Unknown 本身也算"对不上",
所以下次探测会自动再尝试拉。)

## v3.6.0 路线图: PSP 自动感知 3X-UI 版本 ── 已完成

| beta | 内容 |
|---|---|
| beta.1 | xui_panels 加 panel_version / xray_version / version_checked_at 三列;adapter GetServerStatus;app.go boot probe + traffic-loop piggyback |
| beta.2 | Servers 页 Version 列 + compat banner + Test 按钮顺手刷版本 |
| beta.3 | 远程升级 3X-UI / Xray 按钮 + smoke probe + 跨大版本 migrate 政策修订 |
| beta.4 | lastOnline 集成到 admin 用户列表"最近活跃"列 |
| beta.5 | dynamic compat (GitHub raw 单文件) + admin force override |
| beta.6 | 5 个 audit 发现 bug 修复 + local compat cache 兜底 |
| beta.7 | dynamic compat schema v2: per-major 分文件 + entries 数组 + psp_min/psp_max 范围 |

这样下次类似 3.1.0 这种破坏可以在 admin UI 提前看到,而不是 traffic poll 静默失败才察觉。
