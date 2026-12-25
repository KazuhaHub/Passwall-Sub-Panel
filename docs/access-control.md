# 访问控制：原生节点的目的地策略

> **范围。** 只对 **原生节点（Passwall Node，`kind=psp`）** 生效；3X-UI、S-UI 节点不执行任何策略。
> 已上线的能力：自定义列表、远程列表、v2fly geosite 分类、内置规则组目录、按分组 / 按节点限定范围的拦截与放行策略、
> 豁免账号、按入站的来源国家 / 来源 IP 段拒绝或仅允许、测试目的地、发布与回退、状态页；**命中记录**（A 档，§4.0、§7）；
> **白名单分组**（编译 §3.2、成员同步 §3.3、接口 §6.1，管理界面在「访问控制」页与分组编辑里）；
> **主机名与 IP 规则的按需解析**（§4.0b）；**按网站用量**（B 档，后端 §4.0c，管理界面在账号的风控抽屉里与服务器的记录设置里）。
> 策略状态有 **关闭 / 仅报告 / 开启** 三态，管理员自由选择，没有「必须先仅报告」的门槛。
> 记录只在 **Xray** 节点上做：sing-box 节点只执行、不记录（§4.0、§4.0c），所以没有 sing-box 采集。
>
> 线上协议见 Passwall-Protocol `v0.5.0`（`protocol/policy.go`、`match.go`、`sniff.go`）；字段说明见
> [psp-node-agent.md](psp-node-agent.md) §11；隐私与服务条款（含「我们收集什么」清单）见 [privacy.md](privacy.md)；
> 从 v4.1.0 升级到本功能所在版本线的步骤见 [UPGRADE-v4.md](UPGRADE-v4.md) 的「升级到 4.2.0 线」一节。

## 1. 行为一句话

管理员在 PSP 里定义「哪些目的地不许去」（以及例外）；PSP 把定义展开成一份目的地策略，放进每台原生节点的 **config**
里下发；节点把它编译成 Xray / sing-box 的路由规则。**没有任何策略时，下发给节点的 config 与升级前逐字节相同**，
config ETag 不变，core 不会因为升级面板而重启。

## 2. 概念

| 概念 | 说明 |
|---|---|
| **列表** | 一组匹配条目。`custom`：管理员粘贴的文本（沿用 Clash / Mihomo 行式写法，见 [routing-rule-dsl.md](routing-rule-dsl.md) §4.1）；`remote`：https URL；`geosite`：v2fly `domain-list-community` 的一个分类（可带属性过滤）。`side` 分 `dest`（目的地）与 `source`（来源，只能给来源规则用） |
| **策略** | 一条 `block` 或 `allow`：引用若干列表，外加自带的内置匹配（CIDR、端口、网络、协议 `bittorrent`、私有地址）。有 `state`（`off`/`report`/`on`；**放行策略只有 `off`/`on`**，对它的 `report` 请求仍是 400 `dest_policy_state_unavailable`）与 `scope`（`all`/`groups`/`panels`）。同一动作内的顺序由服务端的 `priority` 决定，只能用 `PUT /policies/order` 调整 |
| **豁免** | 让一个账号不受拦截策略约束，可带到期时间。**不豁免来源规则和全局放行之前的步骤**（见 §3） |
| **来源规则** | 按入站（节点）限制来源国家或来源 IP 段：`mode` 为 `deny`（拒绝所选来源）或 `allow`（仅允许所选来源，其余一律拒绝，见 §3.0a），只对原生节点，状态 `off`/`report`/`on`。它回答「这个入站对谁开放」，不是「用户能去哪」，所以排在最前，豁免也绕不过 |
| **规则组目录** | 随 PSP 发版的内置映射：把「BT 下载」「金融」「广告与追踪」等映射到 geosite 分类、协议、端口或私有地址。所有内置规则组都不默认启用；添加时管理员自选状态；名称、说明、状态、范围可改，**匹配内容只读**（要改就复制成自定义策略）。**没有通用的「教育」「支付」「博彩」分类**，目录里把它们列为 `unavailable` 并写明原因，不会创建任何东西 |

## 3. 匹配顺序

编译器严格照下表输出，协议校验要求规则按阶段非递减出现（Protocol `v0.3.0` 线上规格 §2、§11）：

| 阶段 | 规则 | 说明 |
|---|---|---|
| 0 | 来源规则（`s<节点号>`，`block`，状态 `on`） | 按入站与来源 CIDR。同一国家 + CIDR 集合**且模式、状态都相同**的入站合成一条，ID 取该组在本节点内的最小入站号 |
| 1 | 放行策略（`p<id>`，`allow`，按 priority） | 先于豁免：全局放行对所有人生效 |
| 2 | 豁免（`Exempt` 字段，不是规则） | 命中即放行 |
| 2.5 | 节点内置：尾随点域名拦截 | 策略里**有拦截规则带域名**时，节点自己加一条规则拦截以 `.` 结尾的主机名（Xray：`regexp:\.$` → blocked，ruleTag `psp-trailing-dot`）。PSP 不下发它 |
| 3 | 拦截策略（`p<id>`，`block`，按 priority） | |
| 4 | 白名单分组（`g<gid>x1`、`g<gid>x2`、`g<gid>`；状态 `report` / `on`） | 见 §3.2。排在拦截策略之后、仅报告之前 |
| 5 | 仅报告（`observe`，`p*` 与 `s*`；先来源规则，再策略） | 状态为 `report` 的拦截策略与来源规则。**永远不改变判定**：它排在所有开启的规则之后，只会命中「本来就会放行」的连接 |
| — | 无命中 | 放行（核心默认出站） |

要点：

- 一条规则内各字段是「与」；`Domains`、`CIDRs`、`Private` 是「或」的三选一。一条策略同时有协议（`bittorrent`）和
  域名 / CIDR / 私有地址时，拆成 `p<id>x1`（域名、CIDR、私有地址部分）和 `p<id>x2`（协议部分），端口与网络两边各带一份。
- 「测试目的地」用同一张表逐步给出结果：`hit`、`miss`、`untestable`（输入没给的字段，如来源地址）、`shadowed`、`skipped`。

### 3.0a 来源规则的「仅允许」模式

- **含义**：所选国家与 IP 段之外的**一切来源**都拒绝，包括 GeoIP 库里没有国家的地址、私有地址和 IPv6。允许集合是「国家 ∪ IP 段」。只填 IPv4 段就等于拒绝全部 IPv6。
- **两种下发形式**（按节点**本次上报**的能力选，能力计入编译缓存键）：
  - 节点声明了 `policy.source.countries.v1`：**按国家名下发**。一条规则带 `SourceCountries` + 手填的 `SourceExtraCIDRs`，仅允许模式另带 `SourceNot`（这类规则**从不**带 `SourceCIDRs`：降级后离线启动、只能读旧字段的节点会把它看成没有来源的规则而整份拒绝，不会误读成相反的意思）；
    策略里的 `Countries` 表每个国家只放一次（压缩编码），且只放本节点规则用到的国家。不求补集、不做 /56 取整，归属判断是精确的。
    只填了 IP 段的拒绝规则与旧形式逐字节相同；只填 IP 段的仅允许规则用 `SourceExtraCIDRs` + `SourceNot`。
  - 没有该能力：与以前**逐字节相同**。PSP 在编译时展开国家，仅允许模式取补集，作为普通的拒绝网段（`SourceCIDRs`）下发；GeoIP 库更新后随下一次编译自动跟进（两种形式都是）。
- **旧形式里国家的 IPv6 按 /56 判断**：一个 /56 没有整段属于所选国家时，按不属于处理（拒绝）。这只会多拒绝、不会多放行。原因是上限：中国大陆的精确补集约 6.5 万段，超过每份策略 60 000 段的上限；按 /56 约 4 万段、0.7 MB，少放行的部分不到半个 /48。IPv4 与手工填写的 IP 段始终精确。
- **上限按每台服务器各算各的**：一台节点只收到自己入站（以及它承载的隧道入口所属落地节点）的来源规则，所以发布前校验与额度条按服务器分别判定，按该节点能接收的形式计（旧形式数 `source_cidrs`；国家名形式数国家表的段数 `country_ranges` ≤ 400 000 与序列化大小）。节点离线按它最后一次上报的能力算，从未上报按旧形式算。同一服务器上相同的集合（且模式、状态相同）只算一次。超限即拒绝（`dest_policy_over_limit`，带 `server`）。节点发布后降级而已经超限的服务器走每节点超额回退（第 4.2 节第 8 条），不会挡住全机队的其他改动：只拒绝**这次改动新增或加重**的超限，以及**超限服务器上任何新增的开启规则**——某个入站将要执行一条已发布版本在它上面没有的同一定义（规则原样加到另一个入站、仅报告改开启、定义有任何改动）。超限节点只跑上一版，这样的规则根本不在其中。删除、关闭、改为仅报告、以及不改动开启来源规则的策略不受影响。超限按节点实际舍弃后的内容计（不含仅报告的来源规则）。发布、保存、新建隧道监听用同一个判断。额度条显示的是用得最多的那台服务器，超限时写明是哪一台。
- **新建或迁移隧道监听时同样检查**：监听会带着落地节点的来源规则到入口服务器，这既不是发布也不是规则保存，所以在建线时单独判断，入口服务器放不下就拒绝（同一错误码）。
- **超额回退期间**，上一版里没有来源规则的入站（例如之后新建的监听）接受任何来源；状态页与节点 issue 会点名（`over_limit.unrestricted`）。
- **来源可以被客户端指定的入站**（判定与来源门禁 `ListenerGuardable` 相同：sing-box 除纯 TCP 外的传输、Xray 的 `trustedXForwardedFor` / `acceptProxyProtocol`）以及挂 CDN 线路的入站，规则卡片与节点状态给出提示（`spoofable` / `cdn`、`source_spoofable` / `source_cdn`）；只提示，不拒绝保存。
- **算不出来时怎么办**：保存一条不是「关闭」的仅允许规则时，GeoIP 库不可用或所选内容没有任何地址都会被拒绝保存。保存之后才出现这种情况（库被移除、国家在新库里没有地址）时，**这条规则整条不执行，入站对所有来源开放**，访问控制页与状态页标「未执行」及原因。不会只按剩下的 IP 段执行，那会把所选国家的用户全部挡在外面。
- 落地节点上的规则同样覆盖它的隧道入口，与拒绝模式相同。

### 3.1 仅报告（report）

- `report` 状态的拦截策略编译成线上动作 `observe`，放在阶段 5（`psp-watch-<id>`）；来源规则同理（`s<n>` + `observe`）。命中后**放行并记录**，且不终止之后的评估，因为它之后没有开启的规则。
  如果放在拦截段，命中它的连接会就此终止匹配，排在后面的开启拦截就不再生效，等于悄悄放宽了限制；放在阶段 5，加上或去掉一条仅报告的策略，**任何连接的判定都不变**（`TestReport_NeverChangesAVerdict` 用 `MatchDestination` 逐条验证）。
- 代价：已经被前面「开启」的规则拦掉、或被「放行」放过的连接，不会出现在仅报告的统计里。这是对的：它们的结果与这条策略无关。
- `observe` 行在记录里表示「**本应拦截**」：连接被放行了。它不计入风险信号 `dest_block`（只数真正的 `block`）。
- 仅报告的策略与开启的策略一样，带域名或协议时需要入站嗅探，在嗅探不足的入站上同样按第 4.2 节第 7 条限定入站；回退到 LKG 时，状态改变了的规则（开启 ↔ 仅报告）视为不同的规则，被修剪掉（只放宽、不收紧）。

### 3.2 白名单分组（编译；数据模型、编译、成员同步、接口与管理界面均已上线）

- 状态存在分组自己的行上（`groups_` 表的可空列，见 §5），`off` / `report` / `on`，NULL 等于 `off`；没有任何分组设置时，快照字节、下发给节点的策略字节与升级前逐字节相同（`TestCompile_NoGroupsIsByteIdentical`）。
- 每个面板上，状态不是 `off` 且本面板 roster 里有组员 M 的分组，按分组号升序输出三条规则，Subjects 都是 M：`g<gid>x1`（allow：`list_ids` 里已就绪列表的域名与 CIDR）、`g<gid>x2`（allow：基础放行列表加补充列表）、`g<gid>`（catch-all：`on` 为 block，`report` 为 observe）。x1 或 x2 没有内容就不输出；M 为空整组不输出。未就绪的列表不贡献内容。
- **只给声明了 `policy.destination.groups.v1` 的节点输出**（旧的 sing-box 节点会让「全局 BT 拦截」被分组放行绕过）。能力的增减是新的策略（编译键含它）。
- `report` 永不改变判定：x1、x2 只放行本来就放行的连接，catch-all 只记录（`TestReport_GroupReportNeverChangesAVerdict`）。代价（A10）：组员的流量命中分组规则后终止，不会再落到阶段 5 的仅报告策略上，那部分的记录会偏少。
- 一个组员在三条规则里各占一个 subject，所以每台节点每个分组约 3×成员数；`MaxPolicySubjects = 50 000`，单面板白名单组员上限约 16 000，超出走 `over_limit`。每节点超额按「该面板 tags 选中的组员数 × 该组规则条数」计，不按 roster 计，否则组员因不合格被移出 roster 后会在额度内外振荡。
- 上界（发布前校验）用每组一个合成 subject 把所有分组的规则与列表算进去；超额则发布被拒（`publish_error`）。每节点的额度检查在三处都加上同一个 `groupSubjectSlack`（按 `TagMatchedMembers` 算、花名册没有的那部分）：期望策略、「限定入站之前的」对照（决定超额说明里要不要写「限定入站之后」）、限定入站之后的回退。回退那一处只算回退里**有**的分组（没在回退里的分组不在节点上）。策略预算（`GET /policies` 的 `budget.subjects`）把每个状态不为 `off` 的分组按「分组成员数 × 该组规则条数」计入，列表条目也计入。**subjects 额度是每节点的**，所以分组项按面板取最大：每个分组算在它 tags 选中的各个面板上，同一面板上的分组相加，再取面板间的最大值（不相交的两个 9000 人分组各在自己的面板上是 27 000，不是 54 000；同一面板上才是 54 000）。未接 `GroupPanels` 时退化为所有分组相加（上界）。geosite 更新的额度守卫与「使用中」集合同样把状态不为 `off` 的分组的列表（`list_ids`、基础放行、补充）算进去，事务内外各判一次。
- 仅报告的剪枝（`shedObserve` / `enforcedOnly`）把分组的规则当执行类，**永不剪掉**：只剪掉 catch-all 会留下没有 catch-all 的 member 规则，整份无效。试运行组需要的嗅探某入站不足时，该组在本节点按组整体去掉（见 §4.2 第 7 条），不再走回退。被去掉的分组记在 `dest_agent_policy.sniffing_groups_dropped`（分组号 JSON，下发给节点的那一份对应的，回退时是回退那一份的；没有就是 NULL），状态页 `nodes[].sniffing_groups_dropped` 是 `[{id,name}]`（恒为数组，不为 null）：该分组在此节点的**所有**入站上都不生效（白名单没有按入站的形式），要修的是列在 `sniffing_insufficient` 里的入站。
- 记录 LKG 时 `applied_groups` 写入 body 里出现 catch-all 的分组号；状态页 `allowlist_groups` 是 `[{id,name}]`。

### 3.3 白名单分组的成员同步（R5：不能执行的节点上不给组员开账号）

白名单只在「组员认证所在的那台原生节点、且策略已生效」时成立。3X-UI / S-UI、旧版节点、超额度、被拒或嗅探不足的节点都做不到，所以**只在订阅里隐藏不够**：组员在那些面板上的 client 还在，旧订阅照样能连。成员同步这一层必须排除它们。

- **一个判断，全仓共用**：`group.Service.Eligible(ctx, node, group)`。状态 `off`（含 NULL）等同今天的 `Matches(node, tag_filter)`，行为与升级前完全相同。状态 `report` 或 `on`（两个都适用）还要同时满足：面板是原生（`psp`）；agent 本次上报的能力同时含 `policy.destination.v1` 与 `policy.destination.groups.v1`；`dest_agent_policy.fallback_reason` 不是 `rejected` 或 `over_limit`；引擎是 Xray 时，本面板**已启用的入站**的嗅探能满足域名规则（`protocol.CheckXraySniffing`）。需求恒按「域名」判，不去读分组的列表：白名单本来就是域名白名单（基础放行里是 DoH 主机名），且这样合格性只取决于面板、不取决于名单内容。能执行但不记录的节点（sing-box）算合格。
- **嗅探直接在入站上判，不看 `fallback_reason=sniffing`**：后者依赖 roster，而把组员移出 roster 会让它消失，于是「不合格 → 移出 → 规则没了 → 预检通过 → 合格 → 加回 → 预检失败」会无限振荡。`rejected` 只在 generation 变化时重试，不会振荡，但每次重新发布可能有一轮「加回 → 被拒 → 删除」。
- **失败语义**：任何一次读失败都返回 error，绝不当作 true 或 false。`NodesFor` 原样返回（`/sub` 失败，客户端保留上次订阅）；三处「添加」方向的调用点（`node.go` 的新节点入组与重建入站、`reconcile.go` 的缺失 client 修复）出错就**跳过该分组**，只打一条带 `group_id` 的 Warn，下一轮或 heal 会补上。
- **缓存**：按面板的合格性缓存，TTL 30 秒；`NodesFor` 对 `TagFilter.All` 的捷径之后也过滤。缓存命中时 `/sub` 热路径不额外查库；未命中时每个面板读一次面板行、agent 行和策略状态行。
- **触发重新同步**（先失效缓存，再对每个状态不为 `off` 的分组调 `ResyncGroupMembersInBackground`，顺序不能反）：agent 上报的两个能力出现或消失（只看这两个，任务能力会逐次变化）；`fallback_reason` 进入或离开 `rejected` / `over_limit`；psp 面板的入站嗅探、启用状态变化，以及入站的新建、导入、删除、分离；分组保存。缓存的组员数在有人加入、离开分组或被删除时失效。没有接线时只失效缓存，由 heal 兜底。
- **因白名单被排除的面板上，删除不依赖其他面板**：`clientprov` 把退役的 client 分成「用户在该面板上已没有任何节点」与「同面板内被另一个 client 取代」。只有**面板因白名单不合格而被排除**（分组的 tags 仍选中该面板的节点，分组是白名单，面板却不能执行：`group.Service.AllowlistExcludedPanels`）时，`ResyncMembership` 才不看 provision 与生命周期是否成功就删，失败（面板离线、拒绝）并入返回的错误，由 `user_resync` 任务和 heal 重试。其余情况，包括分组的 tags 改去选别的面板，仍是先建后拆：等替代者上线才删，否则目标面板离线时用户会断网；这些删除失败只记日志，不使重同步失败，否则一行留在长期离线或已删除面板上的空 client 会让该用户每次重同步、每次 heal 都报错。面板已不在池里（已删除）或面板上已没有该 client（「not found」，只认 3X-UI 的几种固定措辞）都算完成。
- 每节点超额按 `TagMatchedMembers`（该面板 tags 选中的组员数，不论是否合格）计，由 `group.Service` 实现，见 §3.2。对**每个**状态不为 `off` 且 tags 选中该面板的分组都计，不要求 roster 里有该组的人：过额使面板不合格、组员全部离开 roster 后，额度不能因此看起来够用而把他们放回来；roster 里没有任何组员但按这个数会超额时，照样走 `over_limit`。
- **已知限制（窄）**：作用范围是分组的策略，其 Subjects 取自 roster 上的白名单组员，这部分不在上面的余量里。若一条策略的作用范围恰好是白名单分组本身，且该组在一个面板上的组员数 × 规则数贴近每节点 50 000 个 subject 的上限，组员在 roster 时超额、移出后不超额，仍可能来回振荡；要单面板约 16 000 名组员才会出现。
- **守卫**：`TestNoGroupMatchesOutsideGroupPackage` 扫描 `internal/service`、`internal/transport`、`internal/app`，`group` 包以外不得调用 `group.Matches`。

## 4. 发布、编译与回退

### 4.0 记录档位（`Policy.Collect`）

- 面板（原生服务器）有 `audit_collect`：`off` / `hits`（默认）/ `hits_and_usage`，只能通过服务器编辑接口（`PUT /servers/:id`）改，整行保存不会碰它。
- 下发给节点的有效档位是**面板档位与节点能力中较低的一个**：`hits` 需要节点声明 `audit.hits.v1`；`hits_and_usage`（B 档，§4.0c）还需要 `audit.usage.v1`，缺它按 `hits` 处理，两者都缺则关闭（用量以命中为前提）。
- **只在需要的地方编译采集**：有效档位非空，**并且**策略里至少有一条 `block` 或 `observe` 规则时才写 `Collect`（**B 档例外**，见 §4.0c：用量统计每一条连接，无论有没有可记录的规则都保留档位），让节点给这些规则挂 webhook。没有规则可记录（只有放行策略）、面板关闭记录、节点没有能力时都不写：写了会改变摘要、让 core 白白重启一次。档位变化是新策略（摘要变），不变则 ETag 不动。回退（LKG）时的档位跟随面板**当前**的选择，但**只降不升**：取 LKG 铸出时的档位与面板当前档位中较低的一个。升到比 LKG 更高的档位会铸出节点从没应用过的字节（另一个摘要）；节点若连它也拒绝，LKG 就被清空、节点停止执行。
- 实际下发的档位写进 `dest_agent_policy.collect_effective`。「**在记录**」（`collecting`）由 PSP 推导，不靠节点上报（安静的节点不发 audit，区分不了「在记录但没命中」和「没在记录」）：节点是 Xray、声明了 `audit.hits.v1`、`collect_effective` 非空，且最近一次 `PolicyStatus` 是对**当前铸出的摘要**的 `applied`。sing-box 节点只执行、不记录。 节点最近应用的那一版的档位记在 `dest_agent_policy.applied_collect`，风险信号靠它在发布与节点应用之间不抖动（见 `/policies` 一行）。

### 4.0c B 档：按网站用量（`hits_and_usage`）

B 档在命中记录之外，按**账号 × 小时 × 站点**记录**连接次数**（不是流量字节：Xray 与 sing-box 的独立二进制都拿不到按目的地的字节）。站点是主域名（eTLD+1），以 IP 直连的记为 `(ip)`，不记 IP 本身；不含 URL 路径、流量大小、来源 IP。只在 Xray 节点上做；sing-box 节点保持「只执行、不记录」。

**代价（管理员必读）：开启按网站用量后，最坏情况压测实测，繁忙节点上的 Xray 代理进程多用 +43% 的 CPU（这是最坏值，不是典型值；节点 agent 接收 webhook 的 CPU 另算，不含在内），所以它是按节点自愿开启的，不是默认行为。** 原因是每条连接要多一次 webhook 与一次本地 socket 写入；Node 保留 webhook 采集，不回退到解析访问日志（访问日志始终为 `none`，不会重开 N0 修掉的泄漏路径）。

- **采集来源**：节点的 `audit.usage.v1`（协议 v0.5.0 `NodeReport.Audit.Usage`：`{hour, subject, site, count}`，另有 `dropped_usage`）。PSP 只认这个线上格式，不关心节点内部怎么采。
- **有效档位**：`EffectiveCollect`——B 需要 `audit.hits.v1` 与 `audit.usage.v1`，缺 `usage` 降为 `hits`；**非 Xray 引擎（sing-box）一律封顶在 `hits`**（`effectiveCollectFor`），永远不会收到 B 档或「只采集」策略，下发的字节与 B 档出现之前相同。`usageTierAvailable` 常量已删除。
- **编译**：`withCollect` 在 B 档时即使没有可记录的规则也保留 `Collect`（只有放行策略也照常采集）。暂停、没有生效策略、规则被全部剔除这三种本来返回「无策略」的情形，B 档且有能力的节点得到 `{Rules: [], Collect: hits_and_usage}`（`collectOnlyPolicy`），其摘要照常铸出、可被报告为 `applied`。**这份「只采集」策略永远不会成为 LKG**：暂停期间不改写节点最近应用的记录，节点拒绝它也不会清空 LKG（`mintedPolicy`、`ObserveStatus` 都跳过它）。节点拒绝它时，拒绝按「能力集合 + 节点程序版本」记在内存里（`collectOnlyRefused`；版本由拒绝之后的那次编译补上），此后每次同步都不再下发（节点得到无策略）；能力变化、节点升级（版本变了；上报里没有版本不算变化，不会解除拒绝）或管理员点「重新下发」才再试一次（进程重启后会再下发一次、再被拒一次）。被拒期间 `/status` 的该节点带 `usage_refused: true`（面板设为 B 档、且仍记着这次拒绝时），状态页和服务器页据此说「节点拒绝了记录用量的设置」并给出重新下发按钮；规则与命中不受影响。它不含规则，所以不算「在记录命中」：`Collecting` 与 `CollectingForRisk` 都排除它，选择 B 档不会改变 `dest_block` 风险信号的判断；`collecting_usage` 则只看有效档位、能力与是否应用（不排除它）。未开 B 档的节点收到的字节与此前完全相同（`TestCollect_HitsNodesByteIdentical` 用 golden 文件钉住）。回退（LKG）路径仍只降不升。
- **「在记录用量」**（`collecting_usage`，`destpolicy.CollectingUsage`）由 PSP 推导，不靠节点上报：节点是 Xray，同时声明 `audit.hits.v1` 与 `audit.usage.v1`，`collect_effective == hits_and_usage`，且最近一次 `PolicyStatus` 是对**当前铸出摘要**的 `applied`。它**不要求「在记录命中」，也不排除「只采集」策略**：`Collecting`（`collecting`）与 `CollectingForRisk` 都排除「只采集」摘要（它没有规则，不会产生命中，见上一条），所以一台 B 档节点在没有生效策略、暂停或规则被全部剔除时，收到并应用「只采集」策略后会是 `collecting = false`、`collecting_usage = true`：在记录用量，但此刻不记录命中。因此**不能**把 `collecting_usage` 读成 `collecting` 的子集。`/status` 每个节点带这两个字段（以及上面的 `usage_refused`）；`GET /users/:id` 带 `usage_available`（该账号有 client 的节点中至少一台 `collecting_usage`）与 `usage_nodes:[{panel_id,name}]`；隐私页的 `dest_usage` 节点数用的也是 `collecting_usage`（见 [privacy.md](privacy.md) §3），`dest_hits` 的节点数用的是 `collecting`。
- **入库**（`destaudit`）：subject 映射到 user_id（账号已不存在的计数）；小时须在 [now−48h, now+1h]；每个 agent 每小时用量预算 50000 行（与命中预算分开，互不挤占）。**只有面板档位不是 B 档时才丢弃用量并计 `usage_collect_off`**（此前是无条件丢弃）。批次的命中与用量在**同一事务**写入，批次去重（`dest_audit_batches`）同时覆盖两者，重发的批次两边都不重复计数。节点上报的 `dropped_usage` 记为 `node_usage`，预算拒绝记为 `usage_over_budget`，队列满与写入失败（含部分写入）记为 `usage_queue_full`、`usage_ingest_error`（`dest_audit_drops`；只对 B 档面板计，写入时才按面板档位过滤）；它们**不计入**命中记录的 `dropped_in_range`，而是计入用量读取的 `dropped_in_range`。查询面板档位失败是一次 `ingest_error`，不是 `usage_collect_off`。命中与用量的账号查找各有自己的上限，用量不会把命中的账号挤出去。
- **保留与清理**：`dest_usage_retention_days`（默认 7，1–30，0 = 默认，永远不是永久；与命中保留期互相独立）。每小时清理按整点对齐的截止时间删除（指标 `table="usage"`），孤儿清理覆盖已删账号与已删面板的行。**关闭 B 档不立即删除已有用量**：它们保留到期后自然删除。
- **读取**：`POST /api/admin/dest/users/:id/usage {range:"24h"|"<N>d", panel_id?}`，**只有管理员**（运维员 403），只能按人查，没有全站浏览接口。返回 `{effective_days, nodes, items:[{site,count}], others:{sites,count}, total, dropped_in_range}`：最常用的前 20 个站点，其余折成一行（总数不缺）；`N` 夹到 `min(请求值, dest_usage_retention_days)`；`Cache-Control: no-store`。**用 POST 是为了让审计中间件自动为每一次读取写一条审计行**（含账号与范围），该行在 `/api/admin/dest/` 之下，所以落入 `adminOnlyAuditTargets`，运维员读不到。
- **用量不进任何风险信号。**
- **「尽力而为」**：webhook 失败不重试，节点重启丢最多一个同步周期，PSP 队列满时丢弃；仅报告与拦截的连接只计在命中里，不计入用量；入站没有嗅探时记录的是客户端请求的地址；反向代理自己的访问日志 PSP 管不到。开启后该节点会重启一次代理程序。

### 4.0b 主机名与 IP 规则（`Policy.Resolve`）

CIDR、私有地址这类**IP 规则**默认只对「以 IP 发起」的连接生效。`Resolve` 决定路由在遇到**主机名**时要不要先解析：

- 面板（原生服务器）有 `dest_resolve`：`as_is`（按原样，默认）/ `on_demand`（按需解析），只能通过服务器编辑接口（`PUT /servers/:id`）改，整行保存不会碰它。**按节点而不是按策略**：Xray 的 `domainStrategy` 是整个路由器一个值，DNS 的代价与解析器也是节点的属性。
- **`IPIfNonMatch`（不匹配时解析）不提供**：界面里置灰并写明原因，接口 400 `dest_resolve_unavailable`，线上协议里也无效。它先不带地址跑一遍全部规则、没命中才解析，会改变规则顺序：排在前面的 IP 拦截会被后面「不需要地址就命中」的仅报告规则、白名单成员的域名放行跳过，于是仅报告和试运行分组**会改变判定**，违背 §3.1。它省的 DNS 也很有限：策略默认放行，绝大多数主机名连接什么都不命中，照样要解析。
- **有效模式**（下发给节点的）：面板选了 `on_demand`，**并且**节点声明了 `policy.destination.resolve.v1`（`EffectiveResolve`）。这个门是强制的：节点会忽略不认识的字段，旧节点收到 `on_demand` 会接受策略却悄悄按 `as_is` 执行，IP 规则永远不判主机名。能力不在时状态页 `resolve_unavailable = "version"`，由节点当前声明的能力推导，不存库。
- **只在需要的地方编译**：策略里至少有一条规则带 `CIDRs` 或 `Private`（含仅报告与放行规则）才写 `Resolve`，否则不写：写了会改摘要、让 core 白白重启一次（`withResolve`）。仅报告剪枝、按入站限定之后重新推导。
- **`routeOnly:true` 的入站让整台节点保持 `as_is`。** Xray 按 `routeOnly:true` 嗅探时，嗅探出的名字只用于路由，连接仍去原来的 IP，而按需解析**优先解析域名**，于是带假 SNI 的连接会按假名字的地址被判，真正的目的 IP 反而没被检查：按需解析在这样的入站上等于给绕过开了门。所以只要某个启用的入站上有适用的 IP 规则、且它的嗅探会用嗅探出的名字替代（`protocol.CheckXraySniffing` 以 `SniffForResolvedIPs` 判为 `route_only_resolve`；`destOverride` 为空、只有 `fakedns` 或 `fakedns+others`、嗅探关闭或 `metadataOnly` 都不算），**整台节点**降为 `as_is`，策略的其他部分原样下发（这是降级，不是 §4.2 第 7 条的按入站限定，不去掉也不限定任何规则）。**是否降级只按开启（非仅报告）的规则判断**：仅报告不得干扰执行。只有仅报告的 IP 规则碰到这样的入站时，**不降级**：这些仅报告规则从该入站上去掉（缩小 `Inbounds`，没有入站可用就整条去掉），节点保持 `on_demand`，并记 `destination_policy_report_only_not_deployed`（`report_only_not_deployed = "resolve"`）。降级时记 issue `destination_policy_resolve_not_deployed`（每个相关入站一条，key 是入站键 `lst_<node_id>`，detail 以原因 `route_only` 开头、后接入站的显示名，如 `route_only: inbound <名称>`；显示名不属于问题的指纹，改名只更新 detail，不会多出第二条），状态 `resolve_unavailable = "route_only"`。嗅探配置无法解析的入站同样算（节点会拒绝），detail 以 `sniffing` 开头，状态为 `sniffing`。PSP 的检查比节点自己的规划更严：它看适用于该入站的**所有**规则和**所有**启用的入站，而节点会过滤掉主体在本节点 roster 里没人匹配的规则、且只检查它实际生成的入站，所以 PSP 可能让节点保持 `as_is` 而节点本可运行 `on_demand`，但不会让节点拒绝策略。只检查 Xray 节点；sing-box 不用嗅探出的名字改写去向。运营者把入站改成 `routeOnly:false`（或去掉）后下一次编译自动恢复。
- **回退（LKG）只降不升**：回退用的模式取 LKG 当时运行的模式与当前有效模式中较低的一个（`as_is` < `on_demand`），再按剩下的规则重新推导；升到 LKG 没应用过的模式会铸出节点从没运行过的字节。回退策略同样按入站当前的嗅探复核，`routeOnly` 入站让它降为 `as_is`。
- 面板选了 `on_demand`、没有任何东西拦着、但策略里没有一条 IP 规则（所以没写 `Resolve`）时，`resolve_unavailable = "no_ip_rules"`：不是故障，状态页如实说明，不显示「尚未下发」。
- 有效模式也在拒绝上下文里（`refusalContext`，只对 `on_demand` 写入）：被节点拒绝的 `on_demand` 策略在面板改回 `as_is`（有效模式变了）后会重试。
- 编译键含有效模式（只在 `on_demand` 时写入，所以 `as_is` 节点的键不变），能力 `r` 记进拒绝时的能力记号（`rejected_caps`）：节点获得或失去该能力是重试被拒策略的理由。
- 实际下发的模式写进 `dest_agent_policy.resolve_effective`（`"on_demand"` 或空），被 `routeOnly` 入站拦下时 `resolve_unavailable` 记 `"route_only"`。
- **「测试目的地」**（§6 `/test`）：加可选 `resolved_ips`（至多 16 个 IP 字面量，校验），用该面板有效模式（同上，含能力与 `routeOnly` 降级）求值，**永远不做 DNS**——PSP 的解析器不是节点的，查出来的结果看似权威其实不是。不给 `resolved_ips` 时，主机名遇到 IP 规则的结果是有条件的（注释 `hostname_needs_resolution`）；给空数组表示解析失败，IP 规则全部不命中（注释 `resolution_failed_engine_dependent`：Xray 放行、sing-box 连接失败）。

**切换 `dest_resolve` 可能让该节点的 core 重启一次**：只有节点实际收到的有效模式变化时（摘要变了，包括切回 `as_is`）才会。策略里没有 IP 规则、节点没有该能力、被 `routeOnly` 入站拦下时，切换不改变下发的字节，不重启。

### 4.1 发布（去抖）

- 任何定义写入（策略、列表内容变化、豁免、来源规则、节点删除带走来源规则）都在**同一个事务**里让 `generation + 1`。
- 每台节点每次同步时，`Compile` 先检查是否该发布：有未发布的改动，并且
  - 距最近一次写入已满 `dest_policy_apply_min_seconds`（默认 60，范围 30–3600）——**尾随去抖**；或
  - 距最早一次未发布的写入已满该值的 **5 倍**——**最长等待**，连续修改不至于永远不发布；或
  - 管理员点「立即下发」（`POST /dest/publish`）；或
  - 紧急开关变化（`PUT /dest/pause`），此时一并发布等待中的改动。
- 发布读快照的顺序是**先读 generation，再读全部定义**，在 PostgreSQL / MySQL 上放进同一个 `REPEATABLE READ` 只读事务；
  完成发布用比较并交换（CAS）。两次读之间提交的写入只会多引起一次无害的重复发布，不会丢。
- **发布前校验**：用快照编译一份「不含 Subjects 与 Exempt 的上界策略」，调用 `protocol.ValidateDestinationPolicy`。
  规则数、域名、正则、CIDR 对每台节点都一样；来源规则与序列化大小按服务器分别判定（见 §3.0a）。超额或无效：**不推进** `published_generation`，
  各节点继续执行当前版本，`dest_policy_state.publish_error` 写入 `{kind,used,limit}` 或 `{kind:"invalid",field}`，
  由 `/dest/status` 返回。同一 generation 不会被每次同步重复尝试，新写入或手动发布才会再试。
- 保存策略 / 来源规则的 API 在写入前用同一套额度检查（400 `dest_policy_over_limit`）。
- 成员、分组、roster 的变化**不进快照**，所以不经过去抖：新用户加入分组，下一轮同步就进入该分组策略的 Subjects。
- 到期的豁免由 `dest-list-refresh` 循环每次醒来时清理并让 generation +1；发布时已经把已过期的豁免排除在外，所以豁免最迟在
  一个循环间隔（至多 1 小时）加一个去抖窗口之后失效，行在清理前仍显示为「已过期」。

### 4.2 每台节点的编译

`Compile(panel, agent, 本次上报的能力, 期望快照, config)`，顺序是：

1. 没有 `policy.destination.v1` 能力 → 不带 Policy（nil）。用**本次上报**的能力，不用 agent 行上的旧值。
2. `paused` → nil，且不改写最近已知良好策略（LKG）。
3. 已发布的快照里没有启用的策略也没有来源规则 → nil。
4. 否则展开：`Subjects`（`scope=groups` 时是本节点 roster 里属于这些分组的账号；为空则整条规则不下发）、`panels` 范围只给列出的面板、
   `Exempt` 只保留本节点 roster 里有 client 的账号（所以给一个不在本节点的账号加豁免，本节点 config 不变，不会让全机队重启）。
5. **未就绪的列表或国家，跳过规则中对应的那部分匹配；匹配全空的规则整条跳过。** 一个例外：如果规则本来依赖列表而列表都不可用，
   端口、网络这些「收窄条件」**不会**单独顶上去（否则「某列表 + 端口 25」会变成「所有人的 25 端口」）。没有地址侧的策略（如发信端口）不受影响。
6. 所有切片排序去重，`Rules` 规范成非 nil，`ValidateDestinationPolicy` 通过后才下发。
7. **按入站限定需要嗅探的规则**（仅 Xray；`sniffrestrict.go`）：「给每台节点它能执行的部分」。用 `protocol.CheckXraySniffing` 逐个检查启用的入站，
   **按规则自己的需要**（域名规则要 `destOverride` 含 http/tls/quic、无排除项、`routeOnly` 关；BT 协议规则只要不是 `metadataOnly`）。嗅探关闭可以
   （节点会注入 `{"enabled":true,"destOverride":["http","tls","quic"],"routeOnly":false}`）；开着但配置得无法提供所需信息（`metadataOnly`、`routeOnly`、
   缺 `destOverride`、有排除项、JSON 损坏）的入站是「嗅探不足」。对这台节点：
   - 带域名或协议（含 BT）的规则，`Inbounds` 限定为（规则原有的入站，或本节点全部启用入站）∩ 能提供所需嗅探的入站；交集为空则这条规则不下发。
     仅报告规则同样处理。端口、IP 段、来源国家/网段、网络、私网等**不需要嗅探的规则不变，仍在所有入站生效**。
   - 一条规则同时含域名和地址（列表里既有域名又有 IP 段）时拆成两条：地址那一半不变，域名那一半（取同一策略下一个空闲的 `x<k>` 后缀）限定入站。
   - 组规则（`g*`）不能带 `Inbounds`：某个分组（按组 id）里只要有规则需要嗅探而某入站提供不了，就把本节点上**该分组**的全部规则去掉（该白名单不在这台节点执行，只放宽）；其他分组不动。
   - 结果会再按节点自己的逐入站检查复核一遍（断言，不过则视为面板缺陷，走「回退」）。引擎按 agent 的**期望内核**（与 Compile 用的 config 一致）判定，sing-box 不限定（它自己嗅探）。
   - **不是只放宽，有两处收紧（已知、接受）。** ① 开启的**放行**规则（阶段 1）如果带域名，也按上面限定：在嗅探不足的入站上它不生效，排在后面、不需要嗅探的拦截（端口、IP 段、私网、来源）就会拦下本来被它放行的连接（例如放行 `smtp.corp` + 拦 25 端口：嗅探够用的入站放行，嗅探不足的入站拦截）。状态里在有这样的放行规则时，对被标注的入站多显示一行说明（`sniffing_allow_exempt_lost`）。② Node 的「尾点」保护（拦截所有以 `.` 结尾的主机名，只要策略里还有带域名的拦截规则就生成）对所有入站生效，包括嗅探不足的入站。
   - **丢哪类规则取决于原因：** 只有 `metadata_only`（或嗅探 JSON 损坏）会让协议规则（BT）也不生效；`route_only`、`dest_override_missing:*`、`domains_excluded`、`ips_excluded` 只让域名规则不生效，BT 照常。状态按入站列出原因。
   - 限定会给规则加上显式 `Inbounds`，占用入站额度；若原本在额度内、限定后超出，回退并记 `destination_policy_over_limit`，detail 注明是限定所致（`… after restricting rules to the inbounds that can sniff`）。回退用的 LKG 限定后同样复核校验与额度，任一不过则发 nil。
   这**不是回退**：不查 LKG，铸出的就是限定后的期望策略，节点报告 `applied` 后照常记为 LKG。状态里仍列出嗅探不足的入站（`sniffing_insufficient`，按每个入站上适用规则的需要判定，逐入站给原因），
   并记 PSP 侧 issue `destination_policy_sniffing_insufficient`（每个入站一条），页面据此标注意；节点状态仍是 `applied`。所有入站都不足时，域名与协议规则整条去掉，其余照常下发（不再是 nil）。
8. **每节点超额**：该节点的 Subjects + Exempt 与序列化大小超限 → 回退，issue `destination_policy_over_limit`。**绝不截断**：截断一份拦截名单等于悄悄放行。
9. **仅报告不干扰执行**：仅报告（`observe`）规则不改变判定，所以也不能间接改变判定。嗅探不足的入站上，它们按第 7 条限定入站（或在没有可用入站时去掉）；若只有 `observe` 规则让额度（超额）过不了，就把这些 `observe` 规则从铸出的策略里去掉，保留开启的规则，节点照常执行。任一情形都在状态里记 issue `destination_policy_report_only_not_deployed`（`report-only rules not deployed on this node: sniffing` 或 `… : limit`），`report_only_not_deployed` 为 `"sniffing"` 或 `"limit"`。只剩 `observe` 规则且都去掉时本节点没有策略。开启的规则自己过不了额度，仍然是回退（第 8 条）。回退用的 LKG 按第 7 条同样限定，所以回退也不会因为嗅探不足而整份发 nil。

### 4.3 回退到最近已知良好策略（LKG）

- **记录**：节点上报 `PolicyStatus{state:applied}` 且 `digest == PSP 铸出的摘要` 时，把这一版写入 `dest_agent_policy.applied_*`。
  `paused` 期间不记录。
- **被拒**：节点上报 `rejected` 且摘要等于铸出的摘要时，置 `fallback_reason=rejected`、记下当时的 `published_generation` 与三个投递能力，
  并产生 issue `destination_policy_rejected`。节点自己报「嗅探不足」而拒绝时（面板的预检与节点的检查不一致），状态页显示 `sniffing` 并列出入站；面板自己判定的嗅探不足不是拒绝，见第 4.2 节第 7 条。
- **回退内容** 是修剪过的 LKG，修剪**只放宽、不收紧**：已删除、已停用、范围已不含本面板的策略的规则去掉；来源规则只保留仍有来源规则的入站，并且每个入站只保留**新旧两版都拒绝**的网段（否则规则在「拒绝」与「仅允许」之间切换后，回退版会恰好挡住现在允许的来源；原来合并成一条、现在规则不同的入站会拆成各自的规则；拆开后会超过来源网段上限时，把最大的几份合并成一条，只保留它们**都**拒绝的网段；没有共同网段的较小那份不下发，它的入站在节点接受新策略之前对所有来源开放，日志有警告）；某条规则现在算不出任何网段（例如 GeoIP 库不可用）时，回退版也不再执行它；
  按国家名下发过的规则（`SourceCountries` / `SourceExtraCIDRs` / `SourceNot`）：定义未变且节点仍有该能力的入站原样保留，并带 LKG **自己的**国家表（不用当前库重建）；节点已没有该能力时改发当前展开的网段；定义变了的入站，先用 LKG 的表还原旧版拒绝的网段（仅允许模式按 /56 放宽取补集，保证不多拒绝），再与新版取交集，作为普通 `SourceCIDRs` 下发，放不下则该规则不下发；国家表只保留剩下的规则用到的国家；
  动作已改变的策略的规则去掉；Subjects 只保留当前 roster 里的账号，对分组范围的策略再限于该分组的**当前**成员（原来对所有人的规则收窄到成员），空了的规则去掉；Exempt 取 LKG 与当前豁免的并集（都限于 roster）；分组规则只保留「节点声明了分组能力、该分组仍在生效且状态与 LKG 相同（catch-all 的线上动作相同：开启 ↔ 仅报告视为不同规则）」的，Subjects 取 LKG ∩ 当前组员 ∩ roster，空了整组删掉，所以修剪后每个分组仍满足「member 与 catch-all 的 subjects 相同」。LKG 是展开后的明文，名单条目的增删修剪不了（与策略相同）。没有 LKG 或修剪后为空 → nil。**修剪处理不了「列表条目被删」**：LKG 是展开后的明文条目，策略仍在、只是列表里去掉了几条时，回退版仍会继续拦截已被删除的条目，直到新版部署成功。读取 LKG 失败（数据库瞬时错误）时本次同步失败，不会把「无策略」当结果下发或缓存；**连续失败 3 次（或自第一次失败起满 5 分钟）后**回退为 nil（总能部署，roster 照常流动），记 issue `destination_policy_lkg_unreadable`，该结果不缓存，库恢复后下一次同步会重新读取。
- **被拒的是回退本身**（回退用的是修剪后的 LKG，其摘要不同于记录的 `applied_sha256`；或换了 core 版本、LKG 里有新核心不再接受的写法）：只要被拒摘要等于「作为回退铸出」的摘要（铸出的与期望的不同；包括超额时铸出的回退），就清空 LKG，回退目标为 nil，issue `destination_policy_lkg_rejected`，不再重铸。
  否则 PSP 会继续铸同一份被拒的 LKG，整份 config 永远部署不下去、roster 冻结。
- 回退版本也按第 4.2 节第 7 条限定需要嗅探的规则（LKG、修剪后的 LKG 都一样），而不是在嗅探不足时发 nil：嗅探不足不会让节点失去其余规则的执行。被拒的上下文还包括节点上报的 core 版本。
- **被拒记录只在被拒的正是期望策略时才建立**；回退被拒只清 LKG，不会拖住期望策略，期望策略照常下发。
- **被拒记录**独立保存（`rejected_sha256` 加 `rejected_generation`），不受超额回退、无策略、暂停的影响；`rejected_generation` 是被拒策略**被铸出时**的 generation（`minted_generation`），不是上报到达时已发布的那一个，所以在上报到达前又发布了新一版，新一版仍会被尝试。
- **何时重试新版**：被拒时的**上下文**（引擎、core 版本、各入站的嗅探配置的哈希，`rejected_ctx`）变化；`published_generation` 变化且期望摘要与被拒摘要不同（只是 generation 变化而字节相同则不重试，只推进记录的 generation）；`policy.destination.v1` / `audit.hits.v1` / `audit.usage.v1` 三项中任一项增减；
  管理员点「重新下发」（`POST /dest/agents/:id/retry`）。成员变化不触发，避免每次 roster 变动都重走一遍「被拒 → 回退」。
- **何时清除回退**：重试的新版被报告 `applied` 且摘要等于期望摘要；回到额度以内。

### 4.4 缓存与空闲开销

- Compile 的缓存键是 `(已发布 generation, 能力, 引擎, 各入站嗅探与启用状态, roster 与分组归属, 回退状态, LKG 摘要)`。命中缓存时只读一行发布状态，
  不查别的表、不重新序列化。
- 带策略的 ConfigBody 的规范字节另外缓存（键是「去掉 Policy 的 config 摘要」加策略摘要），不变的策略不会移动 ETag。
- `MintStream` 的等值路径只读 `id / desired_version / desired_etag`，不再整行读 `desired_body`（它可能是数 MiB）。

## 5. 表结构

| 表 | 作用 |
|---|---|
| `dest_lists` | 列表。`entries`（BLOB/BYTEA/LONGBLOB）是规范条目，每行一条、排序去重；`source_text` 是管理员粘贴的原文；`content_sha256` 是条目摘要（摘要不变不推进 generation） |
| `dest_policies` | 策略：`action`、`state`（`off`/`report`/`on`）、`list_ids`、`inline`（内置匹配 JSON）、`scope`、`group_ids`、`panel_ids`、`priority`、`template_key`、`counts_as_risk`（默认 false） |
| `dest_exemptions` | 豁免：`user_id` 主键、`reason`、`created_by`、`expires_at` |
| `dest_source_rules` | 每入站一行：`node_id` 主键、`mode`（`deny`/`allow`，默认 `deny`，加列之前的行都是拒绝）、`countries`、`cidrs`、`state`（`off`/`report`/`on`） |
| `dest_hits` | 命中的小时聚合。主键 `(hour_ms, panel_id, egress_panel_id, user_id, source, action, dest, port)`，`count`、`first_ms`、`last_ms`（毫秒，bigint：MySQL 的 datetime 没有毫秒，SQLite 把时间存成文本，MIN/MAX 会成字符串比较）。`source` 是 `p<策略号>`、`s<入站号>` 或 `g<分组号>`（`x<k>` 后缀已去掉）；`action` 是 `block` 或 `observe`（本应拦截）。白名单试运行行 `user_id = 0`、`port = 0`。`egress_panel_id` 是连接所经隧道的出口服务器（0 = 从本服务器直出，已有行也是 0；只在策略带 `AuditEgress` 时才会非 0，见 [transit-lines.md](transit-lines.md) §7）。索引 `(user_id, hour_ms)`、`(source, hour_ms)`、`(panel_id, hour_ms)`、`(egress_panel_id, hour_ms)`。**不存来源 IP** |
| `dest_usage_hourly` | 按网站用量（B 档）的小时聚合。主键 `(hour_ms, panel_id, user_id, site)`（`site` varchar(253)），`count`（连接次数，bigint）；索引 `(user_id, hour_ms)`、`(panel_id, hour_ms)`。三方言的 upsert 都是 `count = count + excluded`，写入前在内存里按主键归并；与命中、批次标记在同一事务里写，每条语句 200 行。**不存来源 IP、不存 URL、不存字节** |
| `dest_audit_batches` | 主键 `(agent_id, batch_id)`、`received_at`：BatchID 去重，保留 72 小时（接受的历史窗口 48 小时加 24 小时余量：标记在节点还可能重发的期间内必须在） |
| `dest_audit_drops` | 主键 `(hour_ms, panel_id, kind)`、`count`：上报了但没有变成命中行的数量（节点聚合表满、超预算、队列满、写入失败），让「这段时间有 N 条未统计」说得出口。`kind`：`node_hits`、`node_trial`、`over_budget`、`queue_full`、`ingest_error`、`egress_unknown`（出口链路不可信：链路不存在、入口不是上报的服务器、或节点没声明 `audit.hits.egress.v1`），以及用量的 `node_usage`、`usage_over_budget`、`usage_queue_full`、`usage_ingest_error`（列宽因此从 16 放宽到 24，AutoMigrate 自动处理） |
| `xui_panels.audit_collect` | `varchar(16) NOT NULL DEFAULT 'hits'`，只对 `kind=psp` 有意义；整行 `Save` 不写它（更新分支 `Omit`），只有 `UpdateNativeMetadata` 写 |
| `xui_panels.dest_resolve` | `varchar(16) NOT NULL DEFAULT 'as_is'`（`as_is` / `on_demand`），只对 `kind=psp` 有意义；与 `audit_collect` 一样整行 `Save` 不写（`Omit`），只有 `UpdateNativeMetadata` 写（§4.0b） |
| `dest_policy_state` | 单行（id 1）：`generation`、`published_generation`、`first_unpublished_at`、`last_write_at`、`paused`、`geoip_sha256`、`geosite_release`、`publish_error` |
| `dest_policy_snapshots` | 已发布快照的规范序列化，只保留最新一份 |
| `groups_`（白名单列） | `dest_allowlist_state`（varchar(16)，NULL = off）、`dest_allowlist_list_ids`（text JSON）、`dest_allowlist_base_list_id`、`dest_allowlist_extra_list_id`、`dest_allowlist_state_changed_at`、`dest_allowlist_updated_at`（都可空，升级后为 NULL，text 列无 DEFAULT）。只有 dest 一侧的写入（`DestGroupAllowlistRepo`）改这几列，分组编辑不碰；写入带 `updated_at` 前置条件，并与 generation +1 同一事务。分组删除在同一事务里带走它自带的列表（`dest_lists.owner_group_id`），并在它有白名单或自带列表时推进 generation |
| `dest_agent_policy` | 每个 agent 一行：期望 / 铸出 / 上报的摘要、`fallback_reason`、`rejected_generation`、`rejected_caps`、`over_limit`、`precheck_listeners`、`sniffing_groups_dropped`（text，可空）、LKG（`applied_sha256`、`applied_body`…）、`collect_effective`、`resolve_effective`（`varchar(16) NOT NULL DEFAULT ''`，下发的按需解析模式）、`resolve_unavailable`（同，`route_only` 或空） |

三方言（SQLite、PostgreSQL、MySQL）都有测试；大列一律 `[]byte`，JSON 小列用 `text`，没有 `text` 列带 `DEFAULT`。
节点删除时同一事务带走它的 `dest_source_rules`；账号删除时带走它的 `dest_exemptions`；原生面板删除时带走它的 `dest_agent_policy`。

命中的 upsert 三方言各有写法：PostgreSQL / MySQL 用 `LEAST` / `GREATEST`，SQLite 用两参数的 `MIN` / `MAX`（`destHitConflict`，照 `service/rollup` 的 `onConflictClause`）；
PostgreSQL 的多行 `ON CONFLICT DO UPDATE` 遇到同一语句内的重复键会整句失败，所以写入前先按最终主键在内存里归并（`p12x1` 与 `p12x2` 都映射到 `p12`）。

## 6. 接口

全部在 `adminGroup`（仅管理员）下，前缀 `/api/admin/dest`。时间一律 UTC 毫秒。400 是 `{error, code, field?, bad?}`。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET / PUT | `/settings` | `dest_policy_apply_min_seconds`、`dest_list_refresh_hours`、`dest_rules_update_mode`、`dest_hit_retention_days`、`dest_trial_retention_days`、`dest_usage_retention_days`；只提交改过的键 |
| GET | `/lists` | `{items:[…], refresh_hours, budget}`；`state` 为 `ready`/`refreshing`/`failed`/`pending` |
| POST | `/lists/preview` | 只读：解析报告与前 50 条规范条目（远程列表会真的拉取一次）。**不写库、不写审计** |
| POST / PUT / DELETE | `/lists[/:id]` | PUT 带 `updated_at`，冲突 409 `dest_list_stale`；删除被策略或白名单分组（任何状态，含 `off`）引用的列表 409 `dest_list_in_use` 带 `used_by`（项是 `{kind:"policy"|"group", id, name}`，先策略后分组）。被 `on` 的分组引用的远程列表，若这次编辑（改 URL）让它变成未就绪，409 `dest_list_not_ready`（带 `not_ready_lists`，D5；要先把分组改回仅报告）；D5 在写列表的事务里、持有状态锁时再判一次（与 `PUT` 成 `on` 并发也不会漏）；被 `on` 的分组按名引用的 custom 列表也不能被编辑成空（与 `PUT /groups` 拒绝空 custom 列表一致；分组自己的基础放行 / 补充列表可以为空）。刷新（后台或 `POST /lists/:id/refresh`）拿到空内容时同理，但那不是一次可以拒绝的编辑：刷新记为失败、保留原条目（`last_error`） |
| GET | `/lists/:id` | 统计 + 前 200 条样本；`?text=1` 另返回自定义列表的 `source_text` |
| POST | `/lists/:id/entries` | `{add:[…], remove?:[…]}`，只对自定义列表，一个事务、generation 只 +1 |
| POST | `/lists/:id/refresh` | 202；仅远程列表 |
| GET | `/geosite/status` `/geosite/categories` | 规则数据版本面板；无数据时分类 503 `dest_geosite_unavailable` |
| POST | `/geosite/update[?dry_run=1]` `/geosite/rollback[?dry_run=1]` | dry-run 返回每分类差异与判定；被拒 409 `dest_geosite_update_rejected`；忙 409 `dest_geosite_busy` |
| GET / POST | `/catalog`、`/catalog/:key/instantiate` | 目录；实例化 `{state:"off"|"on", locale?}`；不可用的组 400 `dest_template_unavailable`；已添加 409 `dest_template_exists`，名称与现有策略重复 409 `dest_name_taken` |
| GET / POST / PUT / DELETE | `/policies[/:id]`、`/policies/preview`、`/policies/order` | 额度形状 `budget:{rules,domains,regexps,cidrs,source_cidrs,countries,country_ranges,subjects,bytes}`，各为 `{used,limit}`（来源相关的项取用得最多的服务器）。`order` 的 `ids` 必须恰好等于该动作当前的全部策略，否则 409 `dest_policy_order_stale`。预览**不写库、不写审计**，并返回 `{budget, policy}`（`policy` 是按保存同样的规则校验、规范化后的假设结果）。**`counts_as_risk`**（策略 DTO 与 POST / PUT / 预览请求都带，布尔）：这条策略**被执行的拦截**计入风险信号 `dest_block`。只有 `block` 策略能设为 true，新建 `allow` 策略、或保持为 `allow` 的策略带 `true` 是 400 `dest_policy_invalid`，`field:"counts_as_risk"`；`block` 在同一请求里改成 `allow`（客户端把整个 DTO 原样传回）则静默清为 false，不报错；仅报告（`report`）的 `block` 策略可以存着它，但仅报告的行（`observe`）永远不计，它在转为 `on` 之后才开始计数。请求里省略它：POST 为 false，PUT 保持原值（所以不认识这个字段的老客户端不会无意清掉它）；只改 `counts_as_risk` 的 PUT 不推进 generation（编译器不读它，不会触发重新发布）。目录模板的默认值：`bittorrent` 与 `smtp` 为 true（命中就是这个账号在做这件事），其余（分类列表、`private` 内网匹配，节点本来就会拦这类地址）为 false；模板对象带 `counts_as_risk`，实例化出的策略取该默认值，之后可改 |
| GET / POST / PUT / DELETE | `/exemptions[/:user_id]` | 重复添加 409 `dest_exemption_exists`；响应带 `created_by_upn`、`expired` |
| GET | `/source-rules`、`/source-rules/:node_id` | 全部 / 单个（无规则返回 `state:"off"`、`mode:"deny"`）；带 `geoip_available`。规则的 `note` 说明为什么没有执行：`geoip_unavailable`、`empty`（没有任何地址）、`allows_all`（仅允许的规则覆盖了全部地址，不拒绝任何来源） |
| PUT | `/source-rules/:node_id` | `{mode?, countries, cidrs, state, updated_at?}`；`mode` 省略时保持原值（没有规则时为 `deny`），所以不认识这个字段的旧页面不会把「仅允许」悄悄变成「拒绝」；非原生节点 409 `dest_source_rule_not_native`；冲突 409 `dest_source_rule_stale`；超额 400 `dest_policy_over_limit`；`mode=allow` 且 `state ≠ off` 时，选了国家却没有 GeoIP 库是 503 `dest_geoip_unavailable`，所选内容没有任何地址是 400 `dest_source_rule_invalid`（`field:"countries"`） |
| POST | `/exceptions` | 例外：`{target, match:"site"|"host", scope:"global"|"group", group_id?}`。`global`：第一次使用时在同一事务里建「放行例外」列表和排在放行第一位的 allow 策略。`group`：加进该组的**补充列表**，与 `lists/:id/entries` 同一个写法（一次改动 generation 只 +1），返回 `{entry, created:null, group_id, list_id}`；组不存在 404 `dest_group_not_found`，组没有白名单（没有补充列表）400 `dest_policy_invalid`（`field:"group_id"`） |
| POST | `/test` | `{target, port?, network?, user_id?, panel_id?, inbound_node_id?, source_ip?, resolved_ips?}`（`resolved_ips` 至多 16 个 IP 字面量，见 §4.0b；非法 400 `dest_test_invalid`，`field: "resolved_ips"`）。**写审计**（谁替谁测试过什么）。永不做 DNS。`steps[].kind` 取 `source`、`allow`、`block`、`group`（白名单分组的 `g<gid>x1`、`g<gid>x2`、`g<gid>`，带 `group_id` 与组名 `name`，`report_only` 同上）、`exempt`、`builtin`；来源规则的 step 还带 `source_mode`（`deny`/`allow`；`allow` 的命中表示来源不在允许范围内，`entry` 是补集里的网段；节点按国家名接收时 `entry` 为 `source:not_in_set`，拒绝模式命中国家时为 `geoip:<国家>`）；每个 step 另带 `report_only: bool`：**规则处于 `report`（仅报告）状态时为 true，策略规则与来源规则都一样**，此时 `kind` 仍是规则本身的种类（`block` 或 `source`），并带 `policy_id` / `node_id` 与 `name`。命中 `report_only` 的 step 不拦截：它**会**终止求值，`verdict` 为 `observe`，`terminating_step` 是该规则的 id（界面应显示「仅记录，本应拦截」，不要显示「被拦截」）。取舍：用独立的布尔而不是新的 `kind`，是因为界面既要知道这是哪一种规则，也要知道它只是报告|
| GET | `/users/:id` | 账号的分组（`{id,name,state,state_changed_at}`，`state` 是分组的白名单状态；旧字段 `mode`（`open` 表示没有白名单、`allowlist` 表示有）与 `stage`（恒为 null）暂留给还没改读 `state` 的页面），加 `hits_available`（该账号有 client 的节点中至少一台在记录）与 `recent_hits:{days, items:[{source, source_name, action, count, top_dests(≤3), panels, last_at}]}`；另有 `usage_available` 与 `usage_nodes:[{panel_id,name}]`（§4.0c） |
| POST | `/users/:id/usage` | 一个账号的按网站用量（§4.0c）：`{range:"24h"|"<N>d", panel_id?}` → `{effective_days, nodes, items(≤20), others, total, dropped_in_range}`。非法的 `range` / `panel_id` 400 `dest_usage_invalid`；`no-store`；每次读取自动写审计行（仅管理员可读） |
| GET | `/hits` | 命中记录，分页。筛选 `user_id`、`panel_id`、`source`、`source_kind`（`policy`/`source`/`group`）、`action`（`block`/`observe`）、`since`、`until`（UTC 毫秒，间隔最长 31 天，超出 400 `dest_hits_range`）、`include_trial`、`q`（目的地关键词）、`exit_panel_id`（出口服务器；0 = 本服务器直出；不带 = 不筛选）、`group_by`（`none`/`site`/`user`/`policy`/`exit`）、`page`、`page_size`。响应另带 `summary:{block, deny, observe, users}`（时间/账号/节点选择，**带 `source` 时再收窄到这个来源**，不受 `action`、`source_kind` 筛选影响。取舍：计划 P7 只把 `action` 与 `source_kind` 列为不影响摘要的筛选，而「转为拦截」对话框（S4）要的是「这条策略涉及多少账号」，读的就是 `source=p<id>` 请求的 `summary.users`，所以按来源收窄比另设 `summary_for_source` 更贴合计划，前端也不用多发一个请求；不带 `source` 时仍是整个选择，指标卡不随 `action` 变化）、`sources:[{source, name|null}]`（`null` = 已删除）与 `dropped_in_range` |
| GET | `/policies` | 策略带 `hits_recent`（窗口内 `block` 命中数）、`last_hit_at`，**状态为 `report` 的另带 `would_block_recent`**（窗口内 `observe` 命中数，即本应拦截的次数）；`hit_window_days = min(7, 命中保留天数)`。没有任何节点在记录时 `hits_recent` / `would_block_recent` 为 null；放行策略不记录任何东西，三个字段恒为 null。`last_hit_at` 只在保留窗口内、只为列出的非放行策略读取（走 `(source, hour_ms)` 索引）。风险信号 `dest_block` 判断「节点是否在记录」用的是不随每次发布抖动的 `CollectingForRisk`（已应用过带记录级别的策略、且面板仍要求记录即算），`/status.collecting` 仍是「此刻确实在记录」的诚实答案（「0 次」对一条没人监视的策略是没有依据的说法）。仅报告的策略在 `block` 数组里，`observe` 数组恒为空；`allowlist_groups` 是状态不为 `off` 的分组 `[{group_id, name, state, state_days}]`（`state_days` 是自状态改变起的整天数），`budget.subjects` 含白名单分组的成员（§3.2） |
| GET / PUT | `/servers`、`/servers/:id`（已有） | 原生服务器的 DTO 与更新多了 `audit_collect`（省略保持原值；对非原生服务器 400；非法值 400）和 `dest_resolve`（`as_is` / `on_demand`；省略保持原值；对非原生服务器 400；非法值 400；`if_non_match` 400 且 `code: "dest_resolve_unavailable"`；DTO 对非原生服务器不带它，§4.0b） |
| GET | `/status` | 全局 `{generation, published_generation, last_write_at, next_publish_at, apply_eta_ms, paused, publish_error, geosite_release, geoip_unavailable, totals, nodes:[…]}`；每节点含 `state`、`fallback_reason`、`over_limit`、`sniffing_insufficient`、`sniffing_groups_dropped`（因嗅探不足整组没下发的分组 `[{id,name}]`）、`allowlist_groups`（`[{id,name}]`，节点已应用的分组）、`rules_data_version`、`geoip_unavailable`、`source_rules_empty`（本节点某个入站的来源规则没有任何地址，未执行）、`collect`（面板档位）、`collect_effective`（下发给节点的档位）、`collecting`（推导的「在记录」，§4.0）、`resolve`（面板选择：`as_is` / `on_demand`；非原生节点为空）、`resolve_effective`（下发给节点的模式，空 = `as_is`）、`resolve_unavailable`（面板选了 `on_demand` 却没有生效的原因：`"version"`（节点没有 `policy.destination.resolve.v1`，由当前能力推导）、`"route_only"`（某入站嗅探 `routeOnly:true` 会替换被解析的名字，整台节点保持 `as_is`）、`"sniffing"`（某入站的嗅探配置无法解析）、`"no_ip_rules"`（策略里没有 IP 规则，无需解析，不是故障），否则 null；§4.0b）、`hits_24h`（近 24 小时命中数，节点无记录能力时为 null）、`report_only_not_deployed`（`"sniffing"`、`"limit"`、`"resolve"`（仅报告的 IP 规则被从会替换被解析名字的入站上去掉）或 null：这个节点收到的策略里被去掉了仅报告规则的原因，null 表示都已下发；开启的规则不受影响；每次编译重新写入，所以嗅探修好、额度够了就变回 null，与节点 issue `destination_policy_report_only_not_deployed` 同源，但 issue 行不会自己消失，这个字段会） |
| POST / PUT | `/publish`、`/pause` | 立即发布（被校验拒绝 409 `dest_policy_over_limit` 带 `publish_error`，单台服务器的限额带 `server`）；紧急开关 `{paused}` |
| POST | `/agents/:agent_id/retry` | 清除 `rejected`，下一轮重试新版 |

节点 `state`：`none`、`paused`、`unsupported_kind`、`not_enrolled`（原生面板上还没有节点注册）、`unsupported_version`、`pending`、`applied`、`rejected`、`over_limit`、`sniffing`、`offline`
（agent 超过 3 个同步周期未上报）。`rules_data_version` 由节点上报的摘要反查得到（PSP 记录每份已下发策略对应的 geosite 发布号）；
进程重启后、或摘要对应的是重启前的旧策略时为 null。

### 6.1 白名单分组接口

都在 `adminGroup`（仅管理员）下，前缀 `/api/admin/dest`；请求写的审计行只有管理员能读（`/api/admin/dest/` 整个前缀，§7）。分组的白名单状态是 `groups_` 表上的可空列（§5），NULL 等于 `off`；没有「必须先仅报告」的门槛，任意两态之间都能直接切换。错误形如 `{error, code, field?, bad?}`。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/groups` | `{items:[…]}`，**每个分组**（没有白名单的是 `off`，`updated_at` 为 null）。项：`group_id`、`group_name`、`members`、`state`（`off`/`report`/`on`）、`state_changed_at`、`updated_at`、`list_ids`、`lists:[{id,name,entry_count,state}]`（`state` 是 `ready`/`not_ready`/`empty`）、`base_list_id`、`extra_list_id`、`base_count`、`eligible_nodes`、`total_nodes`、`ineligible:[{panel_id,name,reason}]`（`reason`：`xui` / `sui` / `capability` / `over_limit` / `rejected` / `sniffing`）、`applied_nodes`、`pending_nodes:[{panel_id,name}]`、`not_ready_lists:[{id,name}]`、`would_deny_recent:{days,sites,count}`、`denied_24h`。节点数按**面板**计（一台服务器一个），范围是分组 tags 选中的面板；`off` 的分组不受节点能力限制，所以 `ineligible` 为空；`pending_nodes` 是合格、但节点已应用的策略里还没有这个分组的面板（分组没有成员时为空）。`would_deny_recent` 是最近 `days = min(7, dest_trial_retention_days)` 天里该组仅报告行折叠后的主域名数与次数，窗口内没有任何仅报告行时为 null（不是 0）；`denied_24h` 是近 24 小时该组 `block` 命中数，`on` 的组恒为数字，其余只在有记录时给出，否则 null |
| GET | `/groups/:group_id` | 同上（平铺），另带 `readiness:{lists_ready, not_ready_lists, unapplied_nodes, base_nonempty, remaining_sites_24h, top_sites:[{site,count,added}]}`。`added` 是该站点已被组自己的基础放行或补充列表覆盖；`remaining_sites_24h` 是近 24 小时没被覆盖的主域名数 |
| PUT | `/groups/:group_id` | 请求 `{state, list_ids, base_hosts?, updated_at?}`，返回更新后的分组（同 GET 的项）。**还没有白名单**时：`state ≠ off` 必须带 `base_hosts`（可以是空数组；每项是精确主机名，URL、地址、端口、整个公共后缀都是 400 `dest_policy_invalid` `field:"base_hosts"`），服务端在**一个事务**里建好组自己的两张列表（基础放行 / 补充，`dest_lists.owner_group_id`）并写入状态，generation 只 +1；`state=off` 且还没有行是空操作，什么都不写。**已有行**时必须带 `updated_at`（缺 400，过期 409 `dest_group_stale`），带 `base_hosts` 是 400（基础放行列表已存在，改它走列表的 entries）。其他错误：404 `dest_group_not_found`；400 `dest_policy_invalid`（`field:"list_ids"`：不存在、source 侧、属于别的分组、空的 custom 列表；`state ≠ off` 时没有任何列表、基础放行与补充也没有条目）；400 `dest_list_too_broad`（`state ≠ off` 时，列表里有会放行整个公共后缀等过宽的条目，`entry`、`reason`）；400 `dest_policy_over_limit`（`{kind,used,limit}`，按保存后的整份定义量，含该组的规则与成员，§3.2）；409 `dest_list_not_ready`（**只在 `state=on`**，带 `not_ready_lists`；在写入的事务里、持有状态锁时再核对一次这些列表仍存在且就绪，所以与删除列表并发时不会存下指向已删列表的分组）。除这两条安全检查外服务端**不再拒绝**「可用节点为 0」「名单实际为空」（D3），后果由预演和确认框告诉管理员。每次写入先 `InvalidateEligibility(0)`、再触发该组成员重同步（`ResyncGroupMembersInBackground`）、再让已渲染的订阅缓存失效，顺序不能反（重同步读合格性） |
| GET | `/groups/:group_id/preview?state=&list_ids=` | 只读，不写审计。`state` 缺省 `report`，`list_ids` 逗号分隔；返回 `{members, eligible_nodes, total_nodes, ineligible, nodes_lost:[{panel_id,name,reason}], non_recording_nodes, not_ready_lists, base_hosts, base_hosts_source:"template"|"none", would_deny_recent:{days,sites,count,top:[{site,count,added}]}|null}`。`nodes_lost` 是该组**现在**能用、按这个状态保存后会失去的节点（已经是白名单的组没有损失）；`non_recording_nodes` 是保存后合格但不记录的节点（sing-box、面板 `audit_collect` 为 `off`、节点没有 `audit.hits.v1`；D2：它们仍算合格）；`base_hosts` 是建议的基础放行主机，读自**当前**默认订阅模板（mihomo 与 sing-box 的 DNS 段里经代理的 DoH 主机，管理员改过的模板算数；读不出来就是空数组加 `none`，预演的其余部分照常）。`would_deny_recent` 来自该组已记录的仅报告行，**不**按编辑后的列表重新判定 |
| GET | `/groups/:group_id/report?days=` | `{effective_days, state, since_at, items:[{site,count,last_at,added}], dropped_in_range}`。数据是该组的 `observe` 行（`user_id = 0`）按主域名折叠（跨小时、跨面板，`(ip)` 是直接用 IP 连接的），次数多的在前，最多 500 条；`days` 取请求值但不超过 `dest_trial_retention_days`（有效保留期），缺省或 0 是 `min(7, 保留期)` 天；`effective_days` 是实际用的天数，`since_at` 是当前状态开始的时间。`dropped_in_range` 是各面板的试运行溢出（`node_trial` 丢弃，A7：按面板记、不按分组记，所以是所有分组的合计）；仅报告的数据只记到主域名 |

- 新增 repo 方法：`DestHitRepo.TrialSites(ctx, source, sinceMS)`（`source = "g<gid>"`，按 `dest` 分组，三方言都是同一条标准 SQL）、`DestHitRepo.TrialDropped`、`DestGroupAllowlistRepo.List`；`DestListRepo.DeleteUnused` 在同一把状态锁里还检查分组的引用。
- 分组自带列表以「<分组名> · 基础放行」「<分组名> · 补充」命名（规划书的中文名；目录与「放行例外」是英文固定名，没有按界面语言切换的先例）。
- **相对规划书 P8 的偏离**：分组自带的列表在分组存在期间不能被 `DELETE /lists/:id` 删除（它们被分组引用，`off` 也算），只能随分组删除一起走；规划书没有这条限制。
- **分组删除**（成员为 0 时）在一个事务里删掉分组行、它自带的列表（`owner_group_id`），generation +1，`group.Service` 同时清掉合格性与成员数缓存（P8）。
- `GET /api/admin/groups`（staff 可读，运维员选分组建账号用）的每一项多一个只读的 `dest_state`（`off`/`report`/`on`）；运维员**看不到**名单、节点、报告（`/dest/groups*` 对运维员 403）。
- `/dest/hits` 的 `source_name` 对 `g<gid>` 给出分组名，分组已删除时为 null。

## 7. 存储与隐私

- **命中记录（A 档）默认开启**（面板 `audit_collect = hits`，且存在会记录的规则时）：记录**哪条规则对谁、去往哪个目的地与端口命中了几次**，按小时聚合。**不存客户端来源 IP**（协议里没有这个字段，来源规则的命中也一样），不存 URL 路径（看不到），按网站用量（B 档）是单独的、默认关闭的记录，见 §4.0c。
  目的地是客户端请求的主机名（嗅探出的域名）或 IP，已由节点规范化。原始访问日志永远不离开节点。
- **保留期**：`dest.hit_retention_days`（默认 30，1–365；0 是默认，永远不是「永久」）；白名单试运行行 `dest.trial_retention_days`（默认 7，1–30，有效值不超过命中保留期）；批次标记 72 小时。每小时一次的清理（`runAuditCleanupLoop`，`pruneRiskReviews` 之后）按**整点对齐**的截止时间删除，并清理孤儿（已删账号、已删面板的行与计数，已不存在的 agent 的投递状态）。读不到设置时跳过按时间的删除并打 Warn，孤儿清理照常。
- **「尽力而为」，不是审计级保证**：①节点把批次放在内存里，重启丢最多一个同步周期的数据；②Xray 对失败的 webhook POST **不重试**，接收器不可用的那一刻命中就丢了；③PSP 在同步应答之后才入库（有界队列：每节点 4 批、全局 256 批，满了丢弃并计 `queue_full`；PSP 重启丢队列里的批次）；④每个 agent 每小时最多入库 20000 行，超出计 `over_budget`。
  这些损失都被计数（指标与 `dest_audit_drops`），`GET /hits` 的 `dropped_in_range` 告诉你这段时间有多少行未统计；节点自己报告的丢弃（聚合表满）与无法使用的事件也在其中。**不要把「没有命中」读成「没有发生」**：账号视图的 `hits_available` 与策略的 `null` 就是为此存在。
- **隔离解码**：同步处理器把 `audit` 子树当作原始字节单独量大小（≤ 1 MiB）、解码、`ValidateAuditObservation`、检查能力（缺 `audit.hits.v1` 丢整棵，缺 `audit.usage.v1` 丢用量行）；任何失败只丢这棵子树并计数，同步照常 200，roster 与 config 不受影响。子树在 `Sync` 里与 Host 同处剥离，不进最近上报缓存，**同步应答构建完成之后**才投递入队。
- **BatchID 去重**：进程内 LRU（最近 10000 个，投递时就记）；重启后靠 `dest_audit_batches` 的 `INSERT … ON CONFLICT DO NOTHING` 与 `RowsAffected` 兜底（不靠捕获主键冲突：PostgreSQL 事务里捕获错误会让事务进入 aborted）。每个事务不超过 1000 行、每条语句 200 行。
- 读取命中记录不写审计行（它在 `/api/admin/dest/` 下，只有管理员能调；查询串不进访问日志）。
- **日志规矩**：Info 及以上只记计数和 agent_id，**任何级别都不记目的地、账号、来源 IP**；入库失败的错误文本若含批次里的目的地则被隐去（`redactErr`）。指标的标签只有封闭集合。
- 审计：`/api/admin/dest/` 下所有写操作（含 `test`）进审计日志，请求体照例记录（列表原文、豁免理由、被测目的地都在里面），
  所以这些行**只有管理员能读**（`adminOnlyAuditTargets`）。两个预览接口按精确路径豁免，不写审计。
- PSP 自己的访问日志在 `/api/admin/dest/` 下**不写查询串**，避免搜索词与账号 id 进 journald，不受任何保留设置约束。
  **反向代理自己的访问日志 PSP 管不到**，部署时请同样处理。
- 日志规矩：Info 及以上只记计数和 agent_id；Debug 也不记 email、目的地、来源 IP。PSP 侧 issue 的内容只有摘要前缀、入站键和额度数字。
- geosite 数据只在 PSP 展开：PSP 下载并用 `.sha256sum` 校验 `dlc.dat_plain.yml`，保留当前与上一份（`<DataDir>/destlists/`），
  以 v2fly 的 release tag 为「规则数据版本」。下发的是明文条目，所有节点拿到同一份。远程列表只允许 https、走 SSRF 防护的客户端、
  超过 16 MiB 报错（不截断），内容摘要不变不推进 generation。

## 8. 升级与降级

| 组合 | 结果 | 要做的事 |
|---|---|---|
| 升级 PSP，节点全是旧版 | 节点没有能力，不下发策略；config ETag 不变，core 不重启 | 无 |
| 升级节点，PSP 还没有任何策略 | 只有节点升级自己那一次重启 | 发布说明写明 |
| 第一次启用任何策略 | 所有有能力的节点在一个去抖窗口加一个同步周期内**同时**重启一次 | 页面第一次下发前确认并写出节点数 |
| **PSP 降级**到不含本功能的版本 | 旧 PSP 铸出的 ConfigBody 不带 Policy，**所有策略立即失效**，每台节点重启一次。`dest_*` 表保持原样，再次升级后恢复 | 见 [UPGRADE-v4.md](UPGRADE-v4.md) 的降级警告 |
| 节点回滚到旧版 | 能力消失 → PSP 不再下发 → 该节点重启一次、失去策略 | 无（自动） |
| 新节点 + 旧 PSP | 多出来的 `policy_status` 被旧 PSP 静默忽略 | 无 |
| 新 PSP + 旧节点 | 节点没有能力，状态显示 `unsupported_version` | 升级节点 |
| **PSP 降级**到有来源规则、但没有「仅允许」模式的版本（4.3.1-beta.1 及更早） | 旧版不认识 `mode`，会把「仅允许 CN」当作「拒绝 CN」执行，**恰好挡住原来允许的来源** | 降级前先把「仅允许」规则关闭并等它下发，或改成等价的拒绝网段 |
| 原生面板还没有节点注册 | 状态显示 `not_enrolled`，不计入执行节点，也不算需升级 | 在服务器页安装并注册节点 |
| 节点升级到带 `audit.hits.v1` 的 agent，且升级前已有拦截策略（只在运行过更早 4.2.0 测试构建的机队上出现）、`audit_collect` 为默认 `hits` | 策略里多了记录级别，摘要变化，**core 再重启一次** | 想避免：升级前把该服务器的 `audit_collect` 设为 `off`（`PUT /servers/:id`） |
| 升级 PSP（含 `dest_resolve`），所有服务器保持默认 `as_is` | 下发的字节与摘要同升级前逐字节相同（`TestResolve_AsIsEverywhereIsByteIdentical`），**没有任何节点重启** | 无 |
| 把某台节点的 `dest_resolve` 切到 `on_demand`，节点有 `policy.destination.resolve.v1` 且策略里有 CIDR / 私有地址规则 | 该节点的摘要变化，**core 重启一次**（只这一台；切回 `as_is` 同样一次）。没有 IP 规则、节点无该能力、或被 `routeOnly` 入站拦下时，下发的策略不变，不重启 | 在维护窗口里切换；先看状态页的 `resolve_unavailable` |

**每次策略变更，节点 core 重启一次**（Xray、sing-box 都没有热重载），现有连接会断开；去抖与摘要比对把次数压到最低。

## 9. 指标

在 `/api/admin/diagnostics/metrics`（见 [observability.md](observability.md) §4.7）：

| family | 含义 |
|---|---|
| `psp_dest_policy_compile_total{result}` | 每次同步的编译结果：`cache_hit`、`compiled`、`fallback_rejected`、`fallback_over_limit`、`fallback_nil`、`invalid` |
| `psp_dest_policy_compile_ms` | 缓存未命中的编译耗时 |
| `psp_dest_policy_publish_total{trigger}` | 发布次数：`debounced`、`max_wait`、`manual`、`pause` |
| `psp_dest_policy_publish_rejected_total` | 发布前校验拒绝的次数 |
| `psp_node_policy_status_dropped_total` | 整体丢弃的节点策略状态（解码失败、校验失败、缺能力） |
| `psp_dest_list_refresh_total{result}` | 列表与 geosite 刷新：`unchanged`、`updated`、`failed`、`broad` |
| `psp_node_audit_report_total{outcome}` | 每份 audit 子树的去向：`accepted`、`oversized`、`invalid`、`no_capability`、`duplicate_batch`、`queue_full`、`ingest_error` |
| `psp_dest_audit_rows_total{outcome}` | 收到的行的去向（计数器只有一个标签，种类与结果合在一起）：`usage_stored`、`usage_unknown_subject`、`usage_out_of_range`、`usage_over_budget`、`usage_collect_off`（面板不在 B 档）、`hits_stored`、`hits_unknown_subject`、`hits_out_of_range`、`hits_over_budget`、`hits_egress_unknown`（出口链路不可信） |
| `psp_dest_audit_node_dropped_total`、`psp_dest_audit_node_unmatched_total` | 节点自己报告的丢弃（命中、试运行、用量合计）与无法使用的事件 |
| `psp_dest_pruned_rows_total{table}` | 保留期清理的行数：`hits`、`trial`、`usage`、`batches`、`orphans` |

## 10. 已知限制（不是保证）

1. **看不到 URL 路径**：HTTPS 只能看到 SNI 或域名，所以叫「目的地」，不叫「网址」。ECH、DoH 之后直连 IP、客户端自带的加密隧道可以绕过。
2. **sing-box：以 IP 发起的请求配假 SNI。** sing-box 靠路由里的 `sniff` 动作把嗅探出的域名交给后面的规则匹配，Node 的 sing-box 编译器不依赖它改写连接去向。
   所以客户端对一个被拦截域名背后的 IP 直接发起连接、再带一个无关的 SNI 时，域名规则看到的是那个假域名，拦不住。
   Xray 一侧靠 `routeOnly:false` 的注入缩小了这个口子（见下一条），sing-box 一侧没有对等的手段；这是写进限制而不是承诺的原因。
3. **Xray `routeOnly:false` 会改写去向。** 节点为域名规则在没开嗅探的入站上注入 `routeOnly:false` 后，Xray 会连接**嗅探出的主机**而不是客户端请求的地址：
   对携带可识别主机的连接，去向会被改成 SNI 指向的地方。这正是「拦的就是到达的」，但对原本没开嗅探的入站是行为变化。`routeOnly:true` 的入站在 PSP 预检里判为「嗅探不足」，
   不会被改写。**在「按原样」下，被这样改写的连接可以到达那个名字解析到的任何地址，包括私有网段和 CIDR 拦截的网段**：域名规则判的是改写后的名字（正确），
   IP 规则判的却什么都不是（目的已经不是原来的 IP，名字也从没被解析）；客户端只要发一个会解析到目标地址的 Host / SNI（通配域名或自己控制的 DNS），就能绕过。Xray freedom 对部分入站类型的默认私有地址拦截只是部分后备。
   **「按需解析」（§4.0b）在 Xray 上堵上这个口子**：路由对改写后的名字解析并逐条判 IP 规则。它要求连接级 `routeOnly:false`（预检保证），所以 `routeOnly:true` 的入站会让整台节点保持「按原样」。
4. **IP/CIDR 与私有地址规则对主机名的行为取决于节点的 `dest_resolve`（§4.0b）。**
   - **按原样（默认）：** 路由不做 DNS（Xray `AsIs`，sing-box 不加 `resolve`），所以**主机名解析到被拦网段的连接不会被这些规则匹配**；「测试目的地」遇到这种情况给出 `hostname_skips_ip_rules` 注释。
   - **按需解析：** 路由走到第一条 IP 规则时解析一次主机名，**解析结果里任一地址**落在规则里即命中：拦截偏保守，**CIDR 放行偏宽松**（拨号时可能用的是另一个地址）。两个引擎的行为和代价不同：

   | | 按原样 | 按需解析，Xray | 按需解析，sing-box |
   |---|---|---|---|
   | DNS 代价 | 0 | 每个走到 IP 规则的主机名连接一次**不缓存**的系统解析（节点没有 `dns` 配置时用 localhost 客户端），外加 freedom 拨号时自己的那一次 | 一次带缓存的解析，拨号时直接用解析出的地址，放行的连接几乎没有额外代价 |
   | 解析失败 | —（不解析） | IP 规则**不命中，放行（fail-open）** | **连接失败（fail-closed）** |
   | 匹配的 IP 就是拨号的 IP | — | **否**：路由与拨号各解析一次，DNS 重绑定或轮询可以让两次结果不同 | 是 |
   | `routeOnly:true` 的入站 | 无影响 | 不支持：**整台节点按原样执行**并标注（`resolve_unavailable = "route_only"`，issue `destination_policy_resolve_not_deployed`） | 不适用 |

   - 其他事实：一条规则的条件按固定顺序检查、遇到第一个不满足即停，所以带 `user` 加 IP 的规则只在用户匹配时才触发解析；仅报告规则里的 CIDR 同样会触发解析（成本，不改变判定）。sing-box 上多出的仅报告 CIDR 规则会让解析失败的连接在 `resolve` 处而不是拨号处失败，对直连出站结果一样。
   - 「测试目的地」不做 DNS：给 `resolved_ips` 才能得到确定的结果（§4.0b）。
   - Xray 的 freedom 出站对部分入站类型有默认的私有地址拦截，只是后备，不能依赖。
5. **尾随点拦截。** Xray 不会把 `example.com.` 当作 `example.com`，所以只要有拦截规则带域名，节点就多拦所有以 `.` 结尾的主机名（客户端没有理由那样请求）；
   大小写不需要处理，Xray 在匹配前统一小写。
6. **DNS 搜索列表。** 无点的主机名（如 `intranet`）可能被节点的 DNS 搜索列表（resolv.conf 的 `search`，Docker / Kubernetes 常见）展开成别的名字，
   域名规则看到的是客户端发来的短名。
7. **中转或 CDN 在前时，来源 IP 是中转的。** 节点前面有中转、CDN 或负载均衡时，来源规则看到的是它们的地址，不是用户的真实地址。「仅允许」规则要把这些中转地址写进 IP 段，否则经中转的用户全部被拒。
8. **国家以 PSP 的 GeoIP 库为准，与 Xray 自带的 `geoip:cn` 不保证逐条一致。** 国家展开用 PSP 已配置的 GeoIP mmdb（风控中心用的同一份）遍历取 `country.iso_code`
   并合并相邻网段；mmdb 不可用时，拒绝规则只剩手工填写的 IP 段生效，「仅允许」规则整条不执行（§3.0a），状态页标 `geoip_unavailable`，绝不静默当作已编译。库更新会让 generation +1（仅当有规则用到国家）。
9. **BT 识别**只覆盖明文握手与 uTP；加密 BT（MSE/PE）、DHT 识别不到。
10. **`geoip:` 行依赖 GeoIP 库，库不可用时整张列表被跳过。** 列表里只要有一条 `GEOIP` 行（国家展开成目的地网段）而 PSP 没有可用的 GeoIP 库，**整张列表**（包括其中的域名条目）在这次编译里都不参与，状态页标 `geoip_unavailable`；不会只丢那一行。需要域名条目照常生效时，把国家行拆到另一张列表。
11. **正则很贵**：每个连接都要逐条跑，整份上限 256 条；保存时用 Go `regexp`（RE2）编译，编不过不让保存，没有字面量锚点或长于 256 字符的给警告。
12. **入站嗅探配置不足时，只有需要嗅探的规则在那个入站上不生效，其余规则照常。** 域名规则和协议规则（含 BT）只在嗅探够用的入站上执行（`Inbounds` 限定）；
    端口、IP 段、来源国家/网段、网络、私网等规则在所有入站生效。节点的状态仍是 `applied`，状态页列出嗅探不足的入站并标注意；仅报告规则同理，`report_only_not_deployed` 为 `"sniffing"`。
    有开启的域名放行规则时，被标注的入站上端口、IP 段等拦截可能拦下本应被放行的连接（放行规则在该入站不生效）；Node 的尾点保护在这些入站上同样生效。
    所有入站都不足时，节点只执行不需要嗅探的那部分（状态仍标注，`state` 可能是 `none`）。运营者把入站嗅探改好（`enabled`、`destOverride` 含 http/tls/quic、无排除项、`routeOnly` 关、非 `metadataOnly`）后自动恢复。
    组规则不能按入站限定，所以某个分组里一条需要嗅探而某入站不够时，该分组的白名单在这台节点不执行（按组，其他分组不受影响）。
13. **策略被内核拒绝时，那台节点执行上一版**（修剪后的 LKG）；在此期间，新加入作用分组的成员在这台节点上不受该分组的拦截策略约束。
14. **命中记录是尽力而为的**（见 §7）：节点重启、Xray 不重试失败的 webhook、PSP 队列满或重启都会丢数据，丢失被计数但补不回来。
15. **仅报告只反映「本来就会放行」的连接**：被前面开启的规则拦掉或放行的连接不进仅报告的统计（§3.1）。

## 11. 设置

| 键 | 默认 | 范围 | 说明 |
|---|---|---|---|
| `dest_policy_apply_min_seconds` | 60 | 30–3600 | 尾随去抖窗口；最长等待是它的 5 倍 |
| `dest_list_refresh_hours` | 24 | 6–168 | 远程列表的刷新间隔，不能关闭（过期的列表是悄悄变旧的规则） |
| `dest_hit_retention_days` | 30 | 1–365 | 命中记录的保留天数（0 = 默认，永远不是永久）；风险信号 `risk.dest_block_*` 见 [connection-limits.md](connection-limits.md) §13.12 |
| `dest_trial_retention_days` | 7 | 1–30 | 白名单试运行折叠行的保留天数，有效值不超过命中保留期 |
| `dest_usage_retention_days` | 7 | 1–30 | 按网站用量（B 档）的保留天数（0 = 默认，永远不是永久）；独立于命中保留期；保存时不立即删除；下一次整点清理按新值删除 |
| `dest_rules_update_mode` | `manual` | `manual` / `auto` | `auto`：检查到新 geosite 版本就下载、校验并应用；`manual`：只提示，管理员点更新。两种模式下，只有**正在使用的分类**内容变化时才让 generation +1。让已启用的策略超额或出现过宽条目的更新会失败并保留旧数据 |

后台循环 `dest-list-refresh` 见 [ARCHITECTURE.md](ARCHITECTURE.md) §3.3。

## 12. 相对规划书的偏离

B 档（§4.0c）相对 `node-audit-plan.md` 的偏离，都是有意的：

- **采集用 Xray webhook，不解析访问日志**（偏离 N5）。访问日志保持 `none`，拿到的是嗅探出的域名；代价是每条连接多一次 webhook，繁忙节点的 Xray 代理进程最坏多 +43% CPU（agent 接收端另算），所以按节点自愿开启。
- **度量是连接次数，不是字节**；sing-box 不做用量。
- **读取用 POST，由审计中间件自动写审计行**（偏离 R6 的「GET 加手写审计」），并落入 `adminOnlyAuditTargets`。
- **仅报告和拦截的连接不计入用量；用量不进风险信号；只能按人查，前 20 个站点加「其余」。**
- **关闭 B 档不立即删除已有用量**，保留到期自然删除；`dest_audit_drops.kind` 列宽放宽到 24 以容纳 `usage_over_budget`。
- **「只采集」策略不是 LKG**：它只让节点收集，不代表节点执行什么；暂停的 B 档节点状态仍是 `paused`；没有生效策略、或规则被全部剔除的 B 档节点因为收到了「只采集」策略，状态是 `applied` 而不是 `none`，但此时 `applied_rules` 与 `allowlist_groups` 为空（节点报告的是「只采集」摘要，视同没有策略在执行，不显示 LKG 的规则与分组）。

关于「主机名与 IP 规则」（§4.0b）相对设计稿的两处不同：能力名是线上协议里实际的 `policy.destination.resolve.v1`（设计稿写作 `policy.resolve.v1`）；`dest_agent_policy` 多一列 `resolve_unavailable`（设计稿只列 `resolve_effective`），因为「被 `routeOnly` 入站拦下」与「策略里没有 IP 规则所以没写 `Resolve`」从 `resolve_effective` 为空看不出区别，状态页需要前一种。

两处与 `node-audit-plan.md` 不同，都是有意的：

- **`counts_as_risk` 在 PUT 里省略时保持原值**（规划书 R18 说 PUT 带全字段）。原因：这个字段是后来加进 DTO 的，不认识它的客户端（旧前端、脚本）整份回写策略时，若按「省略 = false」就会悄悄关掉 BT、发信模板的风险计数，而且没有任何提示。显式写 `true` / `false` 照常生效；POST 省略为 false。
- **`GET /dest/hits` 的 `summary` 带 `source` 时收窄到该来源**（S12 的指标卡原本按整个选择计）。原因：「转为拦截」对话框（S4）要的「涉及账号」就是 `source=p<id>` 请求的 `summary.users`；另设一个 `summary_for_source` 要多一块响应和一套前端分支。不带 `source` 时仍是整个选择，`action`、`source_kind` 仍不影响它。
