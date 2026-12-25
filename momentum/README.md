# ETF 动量轮动策略

当前日常入口为交易日尾盘 `TZ=Asia/Shanghai go run . --mode close-preview`。正式名单读取 [config/etf_pool.json](../config/etf_pool.json)，可用 `go run . --mode pool-check` 离线核对。新名单由本地回测导出，用户选择后才替换和推送，服务器由用户更新。详见[本地选池与尾盘验证](../docs/ETF候选池月度复核SOP.md)。

A 股 ETF 开盘前多 Agent 分析系统。基于 [eino](https://github.com/cloudwego/eino) multi-agent 编排思想构建：以"21 日加权动量轮动"作为核心打分器，叠加技术面、消息面、宏观、资金面、跨境联动 5 路 Agent，并通过 MemoryAgent 注入长期记忆；最后由 FinalAgent 模拟一场"投资委员会"加权融合，输出**次日开盘前的交易决策**（标的 / 入场价 / 止损 / 止盈 / 仓位上限），并从 Top5 中精选 1~2 支推荐买入。

LLM 统一走 **OpenAI 兼容协议**，默认用 **DeepSeek (deepseek-chat)**，但**模型可任意替换**——内置 DeepSeek / Moonshot / 豆包 / 通义 / OpenAI 及 `custom`（任意自建网关）6 类 provider，无需改代码，一个环境变量即可切换主模型与备链；并具备**主备模型 + 静态 JSON 兜底**的三级降级能力，离线 / 网络故障也能跑出规则版决策。

---

## 项目最终效果（截图识别 · Cron 调度 · 长期记忆 · 微信闭环）

下图是把"用户 → 微信 → OpenClaw 服务器 → eino Multi-Agent → 历史报告 Web 站"串起来的完整架构与数据流：

![ETF Multi-Agent 整体架构](../docs/images/architecture-overview.png)

整套链路按"**T-1 晚上喂持仓 → T 日 08:30 出 advice → T 日 09:22 集合竞价复核 → 推送回微信 + 沉淀长期记忆**"运转，已落地的关键能力：

- **A · 用户交互层（WeChat 闭环）**：T-1 收盘后我用微信把券商持仓截图发给个人号机器人；T 日 08:30 收到 Markdown 摘要 + 关键指标；09:20 集合竞价收到复核；任意时刻可在浏览器访问公网历史报告页全文检索回看。
- **B · OpenClaw 服务器（托管 Skill + 项目）**：
  - **截图识别 Skill**：Vision LLM 解析持仓截图 → `{code, name, qty, cost, mkt_value}` → 校验 / 纠错 → 写入 `current_holds.json`（增量覆盖），全程不要求用户手动录入；
  - **Cron 调度器**：T 日 `08:30 → advice`、`09:22 → preopen` 复核两条定时任务，自动把 `current_holds.json` 注入为 `--current-hold a,b,c` 参数；
  - **历史报告 Web 站**：Nginx + 静态页 + 简易 Flask 列表与全文检索，承载 `report/etf-report-*.md` 与 `*.json` sidecar。
- **C · Multi Agents ETF Trade Strategy（本仓库）**：ScreenerAgent（21 日加权动量 + R² + Regime 闸门 + 持仓豁免位）→ News / Global / Tech / Regime / MoneyFlow / Memory 6 路 fan-out → FinalAgent 投委会 5 视角融合（板块自适应权重 + Recommendation 阈值 + 回撤冷却闸门 + 盈亏比闸门 + HoldReviews 持仓评审）→ Report Writer 落地 Markdown + JSON sidecar；09:20 由 PreOpenAgent 用 `gap_pct / premium` 校准 `chase / on_target / wait_pullback`。
- **C-mem · 三层记忆管理**：
  - 短期 = `types.AgentState`（fan-out 上下文）
  - 中期 = `current_holds.json`（OpenClaw 写、advice / preopen 读）
  - 长期 = `report/*.md`（MemoryAgent 读最近 5 份摘要为 patterns / warnings）
- **D · 数据源 & LLM 基础设施**：腾讯财经 K 线主源（qfq）+ 东方财富备源 / 资金流，LLM 走 OpenAI 兼容协议（默认 DeepSeek，**可经环境变量一键替换为 Moonshot / 豆包 / 通义 / OpenAI / 任意自建网关**），并由 `llm/resilient.go` 完成"重试 / 降级链 / 静态 fallback"——保证在网络抖动 / 模型限流时也能离线跑出规则版决策。

> 配套 Cron 表达式参考（OpenClaw 上托管，自动注入持仓参数）：
>
> ```cron
> # T 日 08:30 → 出当日 advice 报告，附 T-1 晚上识别得到的持仓
> 30 8 * * 1-5  cd /opt/eino-muti-etf-strategy && go run . --current-hold "$(jq -r '.codes|join(",")' current_holds.json)" >> logs/advice.log 2>&1
>
> # T 日 09:22 → 集合竞价复核，区分「加仓 / 新开仓」两条路径
> 22 9 * * 1-5  cd /opt/eino-muti-etf-strategy && go run ./cmd/preopen --current-hold "$(jq -r '.codes|join(",")' current_holds.json)" >> logs/preopen.log 2>&1
> ```

整套闭环的设计前提与 [AGENTS.md](../AGENTS.md) 第 2 条对齐：**advice 模式只在每天开盘前给一次信号，不做日内动态调整**——Cron 只承担"定时触发 + 持仓注入 + 推送回微信"，所有决策仍由 Multi-Agent 流水线一次性算清。

---

## 一、快速开始

以下命令均在含有 `go.mod` 的仓库根目录执行。

### 1. 准备环境

- Go 1.21+
- 一个 LLM API Key（**模型可替换**，不局限于 DeepSeek）。

所有 Agent 都通过统一 `llm.Client` 接口走 OpenAI 兼容协议，内置 6 类 provider 可直接切换，**无需改代码**。默认主模型 DeepSeek，其余作备链；填好哪个 provider 的 Key，就启用哪个：

| Provider | 默认 baseURL | 默认模型 | API Key 来源 |
|---|---|---|---|
| `deepseek`（默认） | `https://api.deepseek.com/v1` | `deepseek-chat` | `DEEPSEEK_API_KEY` |
| `moonshot`（Kimi） | `https://api.moonshot.cn/v1` | `moonshot-v1-8k` | `MOONSHOT_API_KEY` |
| `doubao`（豆包） | `https://ark.cn-beijing.volces.com/api/v3` | `doubao-1-5-pro-32k` | `DOUBAO_API_KEY` |
| `qwen`（通义） | `https://dashscope.aliyuncs.com/compatible-mode/v1` | `qwen-plus` | `QWEN_API_KEY` |
| `openai` | `https://api.openai.com/v1` | `gpt-4o-mini` | `OPENAI_API_KEY` |
| `custom` | — | — | `CUSTOM_API_KEY` |

> `custom` 通道可接入**任意 OpenAI Chat Completions 兼容的厂商 / 自建网关**，需额外设置 `CUSTOM_BASE_URL` 与 `CUSTOM_MODEL`。

**① 配 Key（两种方式任选其一）：**

环境变量（最快）：

```bash
export DEEPSEEK_API_KEY=sk-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
```

或写进 `config/secrets.json`（已 gitignore 不入库，模板见 `config/secrets.example.json`）；字段留空会自动回落到同名 OS 环境变量。

**② 切换主模型 / 备链（零代码改动）：**

```bash
# 主模型换成 Kimi，备链 deepseek → 豆包 → 通义
export LLM_PRIMARY=moonshot
export LLM_FALLBACKS=deepseek,doubao,qwen

# 接入自建网关当主模型
export CUSTOM_BASE_URL=https://your-gateway/v1
export CUSTOM_MODEL=your-model-name
export CUSTOM_API_KEY=sk-xxxx
export LLM_PRIMARY=custom LLM_FALLBACKS=deepseek
```

也可用 `<PROVIDER>_MODEL` / `<PROVIDER>_BASE_URL` 单独覆盖某个 provider 的模型名或端点（例如把 DeepSeek 换成 `deepseek-reasoner`）。primary 缺 Key 时会自动把第一个配好 Key 的备模型提升为主模型，所以"只配了备模型 Key"也能直接跑。

### 2. 一键出今日报告（默认 advice 模式）

```bash
go run .
```

输出：终端打印 + 自动生成同名 HTML、Markdown、JSON 三份报告。终端返回 HTML 阅读入口：

```text
report/etf-report-YYYYMMDD-HHMMSS.html  浏览器阅读，支持手机与打印
report/etf-report-YYYYMMDD-HHMMSS.md    历史记忆及原有推送兼容
report/etf-report-YYYYMMDD-HHMMSS.json  集合竞价复核及结构化读取
```

HTML 为独立文件，不加载外部脚本或字体，可直接打开或通过现有报告目录静态服务访问。若服务端历史列表只筛选 `.md`，需在该列表服务中增加 `.html` 链接；列表服务不在本仓库中。Markdown 头部也保留同名 HTML 链接。

报告首页的“板块动量观察”列出主 Top5 中的境内行业 ETF、信号价、20/60 日均线，以及下次运行需要复核的条件。该栏在空仓日同样显示。可选策略 `sector_momentum` 在沪深300为 bear 或 risk_off 时，为满足价格 > MA20 > MA60 且已有动量买入信号的行业 ETF 开放总计20%的试仓额度。沪深300评分仍计入综合分，溢价过滤继续生效，主目标回撤冷却仍作提示，未知大盘状态暂停新增。尾盘用当天临时日K判断板块强弱，沪深300背景用最近完成日K。2024–2026 日线对照中，该选项增加换手、降低 Sharpe，默认继续使用防御策略。运行时间由服务器调度器设定。

报告将“标的加权分 / 基础建议”与“风险过滤后的执行建议”分开展示。综合分及阈值由代码统一计算，模型负责解释证据。沪深300 为 `bull`、`neutral_up` 或 `neutral` 时仍分别评分，策略资金的总仓位上限统一为 100%。跌破 20 日线切到多周期评分时，只要仍在这三档，上限也为 100%。未满足两日确认、溢价过高或综合评审收紧时，最终建议可能低于该上限或不买入。

### 沪深300交易限制的适用范围

日报、尾盘预览与两日回测先按同一动量窗口计算相邻两日的原始第一名，分别使用当日生效的名单。两日第一名相同且信号价高于昨收，`quant_signal.EntryConfirmed` 才为真。随后对目标应用交易限制。前日受限不会抹掉前日排名，今日受限也不会递补买入第二名。等待确认期间，仍在主排名内且合格的原持仓可以续持。实际买入还须查看最终建议、溢价和仓位上限。

默认 `asset_defensive` 在沪深300处于 `bear` 或 `risk_off` 时按代码执行下表。未列入豁免名单的基金不会因名称或板块标签而自动放行。

| 标的 | 弱市交易限制 |
|---|---|
| 日经 513520、纳指 513100、道指 513400、标普消费 159529、德国 513030、沙特 159329 | 豁免沪深300交易限制，上限 100% |
| 白银 161226、原油 501018、豆粕 159985 | 豁免沪深300交易限制，上限 100% |
| 黄金 518880、518850 和国债 511090 | 自身满足 `价格 > MA20 > MA60 > MA120` 时合计最多 20% |
| A 股、港股和其余代码 | 暂停新增。弱势时符合续持条件的原首选最多 40%，风险规避时上限为零 |

豁免时 `candidate_regimes` 中对应代码的 `trend` 为 `hs300_exempt`，`base_trend` 记录沪深300真实状态。沪深300仍用于交易日历、动量切换、宏观评分和原有的分品种溢价规则。弱市 513100 仍按 3% 暂停新增。黄金、国债及沪深300所需风控日线缺失、过期或不足 130 根时暂停对应新增，未完成日线不作收盘确认。各单只上限不能相加。

核对新版时，在中性或中性偏多的报告 JSON 中查看 `market_regime.position_cap`，应为 `1`。尾盘 `close-preview` 用当日临时报价排名、前一交易日收盘判定市场。盘前 `advice` 在仅有上一交易日完整数据时，排名和风控使用同一交易日。两种时点的[日线对照](../report/hs300-impact-20261224/README.md)均假设次日开盘成交。

### 宏观风控开关与长样本验证

```bash
go run . --regime-policy asset_defensive  # 默认按代码豁免，弱市金债最多 20%
go run . --regime-policy legacy           # 全资产按沪深300保护，两日确认顺序不变
# 以下两种Sharpe低于旧版，仅保留为实验，不默认启用：
go run . --regime-policy asset_v2
go run . --regime-policy asset_recovery
# 北京时间 14:55 由现有调度器启动，每个交易日一次
go run . --mode close-preview --regime-policy sector_momentum

go run ./cmd/rotation-backtest --regime-compare --start 2024-01-01 --end 2026-11-05 --min-history 60 --history-cache /tmp/etf-regime-history.json --report-dir report/regime
```

对照复用 `both_p1` 指标、分桶和交易明细模板：同一真实历史快照、相同21日排名，买卖均T+1开盘，按实际成交额扣单边0.0008，每日现金+份额盯市，仅目标或仓位档位改变时成交。停牌/缺开盘不成交，缺收盘仅沿用最近估值并记录。日K无法识别临停和排队，且当前62只池存在幸存者偏差；不包含历史新闻、LLM或实时溢价，不能视为完整advice实盘收益。

2024-01-02至2026-11-05共687个交易日：旧版Sharpe **1.551**、最大回撤40.22%；默认候选 **1.568**、40.32%。单边成本加倍至0.0016，Sharpe为1.306→1.320。提升很小，2026年单独Sharpe为0.789→0.786，不能称为每年都改善。普通分资产/修复方案Sharpe为1.533/1.512，未默认启用。所有Sharpe按扣费后日收益年化、无风险利率0计算，具体对照见变更日志。

### 独立诊断与回测命令

```bash
go run ./cmd/check-smallcap       # 中证1000/2000日线与动量诊断
go run ./cmd/momentum-scan        # 全池动量扫描
go run ./cmd/rotation-backtest --help
go run ./cmd/global-index-check   # 只读检查六个海外指数、时间戳及失败原因
```

这些命令与每日 advice 独立运行，不会修改线上参数。裸动量回测不包含模型新闻分析和人工执行判断，不能当成完整线上 advice 的历史复现。

海外指数主源为东方财富公开行情接口，一次查询标普500、纳斯达克100、道指、日经225、KOSPI及恒生；失败项再尝试腾讯（美股三大指数、恒生/上证）和Yahoo。直接使用Go标准库，不需要安装AKShare或配置付费Key。接口为公开行情服务，并非可用性保证；来源、真实报价时间、交易日和降级错误会保留。

代码映射特别注意：东方财富`100.NDX100` / Yahoo`^NDX`才是纳斯达克100，不能用`100.NDX` / `^IXIC`的综合指数代替；韩国KOSPI为`100.KS11` / `^KS11`。涨跌幅按前一交易日收盘计算，不使用开盘价或多日窗口起点。美股仅使用已结束的交易时段；历史查询不允许用当日下午收盘回填早盘，亚太休市时明确标为最近交易日数据。

服务器可独立复现网络问题，不调用模型：

```bash
go run ./cmd/global-index-check --json
go run ./cmd/global-index-check --source eastmoney --json
go run ./cmd/global-index-check --source tencent --symbols SPX,NDX,DJI --json
go run ./cmd/global-index-check --as-of '2026-11-02T08:50:00+08:00'
```

`--source`固定数据源而不自动降级，适合定位服务器网络限制。腾讯不覆盖这里的日经/KOSPI，不能通过换成其他指数来凑齐数据；这两项仍由东方财富/Yahoo负责。腾讯`usINX/usNDX/usDJI`的返回代码必须分别为`.INX/.NDX/.DJI`，美股时间按纽约时区解析（包括夏令时）。命令输出可用数量，缺失任一请求指数时返回非零退出码。

如果本地检查正常但服务器日报仍长期缺失，先在**定时任务实际运行目录**执行以上命令，并核对`git log -1 --oneline`及启动命令是否调用旧二进制。新版报告JSON应有`global.snapshots`六项行情，以及每项的`source/trading_date/as_of/status`；仅有`us_prev/jp_today/kr_today`、没有这些元数据的报告，不是这版生成链路。免费接口可用不等于部署完成，必须以服务器新生成的报告验证。

`--as-of`用于校验来源数据是否在查询时刻已可用，不是历史分钟行情接口。美股提前收市日按标准16:00保守确认；尚未引入完整交易所休市日历。主源来自[AKShare全球指数实现](https://github.com/akfamily/akshare/blob/master/akshare/index/index_global_em.py)所用公开接口，纳指100映射另以东方财富证券搜索接口核实。

### 3. 命令行参数

```bash
go run . [flags]
```

| Flag | 默认值 | 说明 |
|---|---|---|
| `--mode` | `advice` | 运行模式：`advice`（开盘前） / `close-preview`（实时综合决策，可自行安排运行时刻） / `backtest` / `intraday` |
| `--style-rule` | 综合日报 `weak-ma20`，纯量化预览 `weak` | 综合日报在沪深300跌破20日线或处于弱市时用 10/21/40 日评分，其余用 21 日。传 `single` 使用原 21 日评分。 |
| `--date` | 当天 | 基准日期 `YYYY-MM-DD`，可用于复盘 / 跑指定交易日 |
| `--current-hold` | 空 | 可选：当前持仓 ETF 代码，**支持逗号分隔多持仓**（如 `159915,512660`）；用于报告"持仓对照"、Screener 持仓豁免位、FinalAgent 持仓评审、PreOpen 加仓 / 新开仓区分；**留空即跳过，系统不做任何本地持久化** |
| `--report-dir` | `report` | 报告输出目录（同时也是 MemoryAgent 读取历史报告的目录） |
| `--skip-report` | `false` | 仅打印结果，不落地 Markdown |
| `--bt-start` | 一年前 | 回测起始日（仅 backtest 模式） |
| `--bt-end` | `--date` 或今天 | 回测结束日 |
| `--bt-step` | `5` | 采样间隔（**状态化模式下已忽略**，保留兼容） |
| `--bt-hold` | `5` | 持有期（**状态化模式下已忽略**，由信号反转决定） |
| `--bt-max` | `60` | 最大样本数；`0` = 不限。**状态化模式下表示截尾交易日数** |
| `--bt-next-open` | `true` | 默认按 T+1 开盘成交，避免使用 T 日收盘数据后又按同一收盘价成交；`false` 仅用于旧口径复现 |
| `--bt-variant` | `both` | 回测变体：`v3`（多 Agent 主流程） / `v3v2`（叠加 V2 4 闸门） / `both`（A/B 对比） / `joinquant`（裸聚宽对照） |

### 4. 常用命令示例

```bash
# 出今天的开盘前决策
go run .

# 14:55 使用当时实时价生成当天的尾盘决策，报告列出最早报价时间
go run . --mode close-preview

# 出明早 (5/26) 开盘前决策（K 线自动 clamp 到最近收盘日）
go run . --date 2026-05-26

# 复盘上周一
go run . --date 2026-05-18

# 报告输出到自定义目录（同时影响 MemoryAgent 读取的历史窗口）
go run . --date 2026-05-26 --report-dir ./tmp_report

# 给出"我手上是创业板 ETF"的持仓对照建议
go run . --current-hold 159915

# 多持仓场景：同时持有创业板 ETF 与军工 ETF，逐只给出对照与持仓评审
go run . --current-hold 159915,512660

# 历史回测：最近 60 个采样点，每个采样点持有 5 个交易日
go run . --mode backtest --bt-start 2025-12-01 --bt-end 2026-05-25 --bt-step 5 --bt-hold 5

# 仅打印不落地报告（CI / 调试场景）
go run . --skip-report
```

### 5. 测试 / 构建

```bash
go build ./...        # 编译全部包
go vet ./...          # 静态检查
go test ./...         # 单元测试（含 momentum_score / rotation / writer / resilient）
```

---

## 二、整体架构

### 2.1 编排流程图

```
                    ┌─────────────────┐
   start ─────▶     │  ScreenerAgent  │  21 日加权动量 + 60 日 K 线 + 归一化
                    └────────┬────────┘
                             │ Top5 + Best
                             ▼
                    ┌─────────────────┐
                    │   fan-out (6)   │
                    └─┬──┬──┬──┬──┬─┬─┘
        ┌─────────┐ ┌──────┐ ┌──────┐ ┌─────────┐ ┌──────────┐ ┌─────────┐
        │  News   │ │Global│ │ Tech │ │ Regime  │ │MoneyFlow │ │ Memory  │
        │ Top5    │ │(LLM) │ │ Top5 │ │ (规则)  │ │ (规则)   │ │ (LLM)   │
        │ (LLM)   │ │      │ │(LLM) │ │         │ │          │ │ 读5份报告│
        └─────────┘ └──────┘ └──────┘ └─────────┘ └──────────┘ └─────────┘
              │          │      │         │            │           │
              └──────────┴──┬───┴─────────┴────────────┴───────────┘
                            ▼
                    ┌─────────────────┐
                    │  FinalAgent     │  投委会 5 视角 + 6 路加权
                    │  (LLM + 规则)   │  入场/止损/止盈 + Picks 1~2 支
                    └────────┬────────┘
                             ▼
                          end + Markdown 报告
```

入口实现：[orchestrator/pipeline.go](../orchestrator/pipeline.go) 的 `Pipeline.Run`，使用 `sync.WaitGroup` 实现 fan-out / fan-in，所有 Agent 共享 `*types.AgentState`。

### 2.2 各 Agent 职责

| Agent | 类型 | 输入 | 输出 | 数据来源 |
|---|---|---|---|---|
| **ScreenerAgent** | 规则 | 全部 ETF | Top5 + Best（含 60 日技术指标） | K 线（腾讯/东财） |
| **NewsAgent** | LLM | Top5 板块 + 真实新闻 | 每只 ETF 的情绪/评分/要点 | 东方财富搜索 + DeepSeek |
| **GlobalMarketAgent** | LLM | — | 美股前夜 + 日韩盘中传导 | DeepSeek |
| **TechnicalAgent** | LLM | Top5 60 日 K 线 + 指标 | 每只 ETF 的趋势/支撑压力/区间 | DeepSeek |
| **RegimeAgent** | 规则 | 510300 K 线 | 宏观趋势 / 仓位上限 | K 线（腾讯/东财） |
| **MoneyFlowAgent** | 规则 | Best 标的 K 线 | 北向 / 申赎 / 主力代理估算 | K 线（腾讯/东财） |
| **MemoryAgent** | LLM | report 目录最近 5 份报告 | 长期记忆备忘（pattern + warnings） | 本地 markdown 报告 |
| **FinalAgent** | LLM + 规则 | 上述全部 | 综合决策 + Picks 1~2 支 | DeepSeek |

> 子 Agent 角色定位均融入了知名交易员视角，FinalAgent 模拟一场内部投委会：
> - **NewsAgent**：彼得·林奇（实地调研）+ 查理·芒格（反向思考）
> - **TechnicalAgent**：杰西·利弗莫尔（趋势）+ 威廉·欧奈尔（CANSLIM 量价）
> - **GlobalMarketAgent**：斯坦利·德鲁肯米勒（宏观仓位）+ 瑞·达利欧（全天候）
> - **RegimeAgent**：达利欧 + 霍华德·马克斯（周期 / 风险定价）
> - **MoneyFlowAgent**：保罗·都铎·琼斯 + 马蒂·施瓦茨（资金流向 / 顺势）
> - **FinalAgent**（CIO）：巴菲特 + 索罗斯 + 利弗莫尔 + 达利欧 + 西蒙斯 五位委员

### 2.3 板块自适应权重

不同板块对应不同的因子相关性 profile，FinalAgent 严格按系统下发的权重做加权综合（不允许自行调整）。详见 [agent/factor_weights.go](../agent/factor_weights.go)：

| 板块 | Quant | Tech | News | Global | Regime | Flow |
|---|---|---|---|---|---|---|
| 海外（纳指/日经/德国30） | 0.30 | 0.30 | 0.05 | 0.25 | 0.05 | 0.05 |
| 港股 | 0.30 | 0.25 | 0.10 | 0.15 | 0.10 | 0.10 |
| A 股科技/新能源 | 0.30 | 0.25 | 0.10 | 0.05 | 0.15 | 0.15 |
| 顺周期/宽基 | 0.30 | 0.25 | 0.05 | 0.05 | 0.20 | 0.15 |
| 贵金属/债券 | 0.25 | 0.20 | 0.05 | 0.20 | 0.20 | 0.10 |

**Recommendation 映射**（综合分阈值，已对齐聚宽口径，见 `agent/final.go:ruleRecommend`）：
- ≥ 70 → `strong_buy`
- ≥ 40 → `buy`     （归一化分数对应底层动量分 score > 0）
- ≥ 25 → `hold`
- < 25 → `avoid`

> 旧阈值 80/65/50 会让"动量弱正向 + 多因子中性"的标的被映射成 hold，在状态化每日回测里 = 平仓 → 频繁空仓。新阈值让动量正向标的稳定进 buy，对齐聚宽"rank[0] 直接持有"语义。

**反向约束**：
- `regime.trend == "risk_off"` → 强制 `avoid`（达利欧派一票否决，硬约束保留）
- `regime.trend == "bear"` → 降一档（`strong_buy / buy → hold`）
- 实时综合日报达到 1.5% 溢价将 `strong_buy` 降为 `buy`。达到该基金的暂停新增线后，`strong_buy` 和 `buy` 均降为 `hold`，不触发卖出。
- `position_cap` 必须 ≤ regime 给的上限（详见 [docs/CHANGELOG-strategy.md](../docs/CHANGELOG-strategy.md) 中"P0 ④ Regime PositionCap"）

#### 分品种溢价规则

盘前 `advice` 与尾盘 `close-preview` 默认使用 `--premium-policy=fund`。所有未单独验证的代码使用 A 股 3% 暂停新增线。只有 513100 在沪深300处于 `bull`、`neutral_up` 或 `neutral` 时，取报价日前 60 日和 120 日溢价中位数的较低值，在 3% 上增加 0 至 1.5 个百分点。其他状态、报价与日线日期不符、最近 210 个自然日内不足 120 个有效观测日或最后样本超过 10 天，均回到 3%。传 `--premium-policy=fixed` 可恢复原规则。

实时溢价按同一笔市价和 IOPV 计算。IOPV 缺失时提示未过滤，不能视为平价。初始历史使用截至 2026-12-18 的 120 个收盘价与同日净值样本。正式报告成功落盘后，复用尾盘或上次收盘的报价，按日期写入报告目录的 `premium-history.json`。盘前未取得 513100 报价时会从既有行情源补取一次。试验池、指定历史日期、固定规则和 `--skip-report` 都不写入正式历史。集合竞价另有 2% 复核线，纯量化 `style-preview` 不做溢价过滤。

[三年对照与局限](../report/premium-by-fund-20261224/README.md) · [逐只查询 61 只基金](../report/premium-by-fund-20261224/index.html)

### 2.4 长期记忆（MemoryAgent）

**目标**：让今日 CIO 看到过去几天的"投委会会议纪要"，发现连续追高 / 连续踏空 / 板块切换 / 评分中枢漂移 / 同标重复推荐等跨日 pattern。

**工作流**：
1. 默认扫描 `--report-dir`（默认 `report/`）下文件名匹配 `etf-report-*.md` 的历史报告；
2. 文件名内嵌 `YYYYMMDD-HHmmss`，字典序倒序后取最新 5 份；
3. 用正则提取每份报告的「日期 / 目标 ETF / 综合评分 / 建议 / 综合论证」并压缩 reasoning 到 ~120 字；
4. 用 LLM 综合输出 `MemorySummary{summary, patterns[], warnings[], memos[]}`；
5. 注入 `AgentState.Memory`，由 FinalAgent 的 system prompt 直接消费；
6. LLM 不可达时走规则兜底（连续看多 / 板块切换 / 3 日均值 / 重复推荐）。

实现：[agent/memory.go](../agent/memory.go)。

### 2.5 投委会精选（Picks）

NewsAgent 与 TechnicalAgent 已扩展为对 Top5 进行批量分析，FinalAgent 在 system prompt 中收到完整的 `news_list` / `tech_list`，并被要求输出 1~2 支 `picks`：

- **Pick #1**：默认就是 Top1（best），但必须给出"它在 Top5 中胜出的具体理由"；
- **Pick #2**（可选）：板块或风格应与 Pick #1 不同，避免双倍下注同一风险因子；
- 当 Top5 除 best 外没有任何标的同时满足 `trend != down` 且 `sentiment != negative` 时，仅返回 1 支；
- LLM 未返回 picks 时由规则兜底（板块分散优先、剔除 negative 消息面 + down 趋势）。

输出渲染至 `FinalDecision.Picks`，可用于报告"投委会精选"小节。

### 2.6 多持仓感知 & 持仓评审（HoldReviews）

advice 模式下 `--current-hold` 现已支持**逗号分隔多持仓**（如 `159915,512660`）。整套流程对持仓的处理遵循"**只增加可见性，不抬分、不绕过过滤**"的原则：

- **Pipeline / 状态层**：[orchestrator/pipeline.go](../orchestrator/pipeline.go) `Pipeline.CurrentHolds` → [types/types.go](../types/types.go) `AgentState.CurrentHolds`，单值 `CurrentHold` 字段保留为 `CurrentHolds[0]` 的兼容快照。
- **Screener 持仓豁免位**：[agent/screener.go](../agent/screener.go) `ScreenerAgent.CurrentHolds` 与 [agent/rotation.go](../agent/rotation.go) `RotationParams.MustIncludeCodes` 联动 —— 持仓若**已通过 MinScore / 过热 / Regime 闸门**但被截到 TopN 之外，会按其客观分数追加在结果末尾；分数被剔除则不出现，不插队不抬分。`DedupBySector=true` 时也会单独保留命中持仓，避免被同板块更高分标的吃掉。新增 `ScoredETF.IsCurrentHold` 标记，CLI / 报告里以 `🟦持仓` 高亮。
- **多持仓对照**：[agent/rotation.go](../agent/rotation.go) `BuildHoldAdvices` 为每只持仓单独生成 `HoldAdvice`，渲染至 `AgentState.HoldAdvices`；旧字段 `HoldAdvice` 仍写入第一只持仓，老报告 / 老 sidecar 兼容。
- **HoldReviews 持仓评审**：[types/types.go](../types/types.go) 新增 `FinalDecision.HoldReviews []HoldReview`，由 FinalAgent / 规则兜底输出"keep / trim / rotate"三档客观建议，**不参与 Recommendation / Picks 计算**，避免持仓主观偏差污染主决策。CLI 终端会单独打印一段 `--- 持仓评审 (HoldReviews) ---`。

> 设计前提：advice 模式只在每天开盘前给一次信号，持仓信号的取舍由用户自己决定 → 系统给客观可解释的"是否还在 Top / 板块比较 / 消息面 + 技术面" 评审，不替用户决定换仓。

### 2.7 风险层：回撤冷却 & 盈亏比闸门

均集中在 [agent/final.go](../agent/final.go)，遵守 AGENTS.md 第 7 条：**短线回撤不强制降档主信号**，避免 advice 模式频繁换手吃费率，只在"新开仓 / 集合竞价追入 / 加仓"路径上拦截。

| 闸门 | 函数 | 触发条件 | 主信号行为 | PreOpen 行为 |
|---|---|---|---|---|
| 回撤冷却 | `CapByPullbackCooldownForState` | 近 5 日高点回撤 ≥ 5% **且** 未收复 MA5 / 最近阴线半分位 | 持仓 / 未提供持仓 → 不降档，仅注入"【回撤冷却】"提示文案；候选中目标非持仓 → 提示"换仓目标短线未修复" | — |
| 回撤冷却（备选 Pick） | `CapByPullbackCooldown` | 同上 | 备选 Pick（`buildAltPick`）直接 `buy → hold`，避免分散下注同时追高 | — |
| 盈亏比闸门 | `CapByRiskReward` | `(take-entry) / (entry-stop) < 1.4` 或 entry/stop/take 结构无效 | 主信号注入"【盈亏比提示】"，**不降档** | `applyVerdictRule` 命中 → `chase / on_target` 自动降为 `wait_pullback`，`adj_entry=0`（硬拦截） |

> 失效场景：单边强趋势中 5 日 -5% 回撤 + MA5 失守可能是正常调整，AGENTS.md 第 1 条要求长样本回测后再加任何降档；当前实现已选择"提示而不降档"作为 trade-off。

### 2.8 集合竞价复核（PreOpen Agent）

`cmd/preopen/main.go` 的 8:50 复核流程已经接入持仓维度，用来区分"加仓"与"新开仓"两条路径：

- 新增 `--current-hold a,b,c` 入参；持仓集合通过 [types/types.go](../types/types.go) `PreOpenAnalysis.CurrentHolds` 透传给规则与 LLM。
- 规则版判定（[agent/preopen.go](../agent/preopen.go) `applyVerdictRule`）：
  - **持仓 + 低开 ≥ 1%** → `wait_pullback`，`adj_entry=0`（不加仓）；
  - **空仓 + 低开 ≥ 1%** → 仅当大盘 `gap_pct ≥ -0.3%`、`premium_pct ≤ +0.5%`、`gap_pct > -0.8%` 时才允许 `chase` 折价介入，否则视为弱势延续 `wait_pullback`；
  - 大盘 `gap_pct ≤ -0.8%` → `chase / on_target` 一并降级为 `wait_pullback`，持仓侧 `adj_entry=0`；
  - 盈亏比硬拦截：`CapByRiskReward(buy, adj_entry, adj_stop, adj_take)` 命中 → `wait_pullback`，note 区分"已持仓不加仓 / 空仓暂不追"。
- LLM 路径在 system prompt 中显式接收 `current_holds`，与规则版口径一致。
- 报告生成器 [report/preopen_writer.go](../report/preopen_writer.go) 在头部追加"当前持仓"一行，保留可追溯性。

### 2.9 NewsAgent 关键词精确化

历史教训：**「煤炭 ETF」用板块词「能源」搜新闻，会把新能源 / 个股处罚 / 油气消息混进结果**，使 NewsAgent 情绪打分被噪声主导。

- [agent/news.go](../agent/news.go) `buildNewsKeywords` 重写为「ETF 自身（代码 / 全名 / 去基金后缀）→ ETF 级精确词 → 板块同义词」三层；
- 新增 `etfNewsKeywordOverrides`（约 70 只 ETF 的精确词典）：黄金 → `黄金/COMEX黄金`，煤炭 → `动力煤/焦煤/秦皇岛港煤价/迎峰度夏`，恒生科技 → `恒生科技/南向资金` 等；
- `skipBroadSectorKeyword` 当 sector 属于「能源 / 科技 / 消费 / 材料 / 宽基」等过宽板块且已有精确词时，**主动剥离板块同义词**（板块词的副作用大于覆盖收益）；
- 单元测试 [agent/news_final_test.go](../agent/news_final_test.go) 覆盖煤炭 ETF 用例，确保不再混入"能源"泛词。

---

## 三、动量打分器

### 3.1 核心动量公式

```
1. y = log(close[-21:])
2. x = arange(21);  weights = linspace(1, 2, 21)     # 越近权重越高
3. slope, intercept = polyfit(x, y, 1, w=weights)    # 加权线性回归
4. annualized = exp(slope × 250) - 1                 # 年化收益率
5. R² = 1 - Σw·(y-ŷ)² / Σw·(y-ȳ)²                    # 加权 R²
6. score = annualized × R²                           # 最终动量得分
```

实现：[indicator/momentum_score.go](../indicator/momentum_score.go)。

### 3.2 过滤参数（已对齐聚宽口径）

| 参数 | 值 | 含义 |
|---|---|---|
| `m_days` | 21 | 动量参考天数 |
| `max_score` | 6 | 过热阈值，超过需要日间 1.1× 加速门槛 |
| `min_score` | **0** | 下限。**已从 -1 调整为 0**，对齐聚宽 `g.min_score=0`，剔除负分动量 |
| `score_threshold_multiplier` | 1.1 | 过热标的的日间增长门槛 |
| `dedup_by_sector` | **false** | **板块去重默认关闭**，对齐聚宽（不去重）；可显式 `Screener.DedupBySector=true` 开启 |

### 3.3 Action 五态语义

由 [`RotationCandidate.Action()`](../agent/rotation.go) 给出，**完全无状态**（不依赖本地持仓）：

| Action | 含义 | 触发条件 |
|---|---|---|
| 🚀 `strong_buy` | 强烈买入（动量加速） | `score_T ≥ score_{T-1} × 1.1` |
| ✅ `buy` | 买入（动量向上 / 反转） | `score_T > score_{T-1}` 或 `prev≤0 且 score>0` |
| ⏸ `hold_only` | 观望（动量减速） | `score_T ≤ score_{T-1}` |
| ❌ `avoid` | 回避（趋势失效） | `score < 0` 或 `R² < 0.3` |

---

## 四、数据源

详细见 [datasource/eastmoney.go](../datasource/eastmoney.go)。**三级降级**保证可用性：

```
1. 腾讯财经 web.ifzq.gtimg.cn  ← 主源（前复权 qfq，本机环境最稳定）
       ↓ 失败
2. 东方财富 push2his.eastmoney.com  ← 备源（fqt=1 前复权）
       ↓ 失败
3. mockKLinesAsOf  ← 离线兜底（含 code seed，避免回测退化）
```

主源 URL 范例：

```
https://web.ifzq.gtimg.cn/appstock/app/fqkline/get?param=sh518880,day,,2026-05-25,22,qfq
```

ETF 池查询走东方财富 `push2.eastmoney.com/api/qt/clist/get`；失败时回退到内置 ETF 池。

---

## 五、目录结构

```
eino-muti-etf-strategy/
├── main.go                         # 从仓库根目录启动动量策略
├── momentum/run.go                 # advice / close-preview / intraday / backtest 命令分发
├── orchestrator/
│   └── pipeline.go                 # 多 Agent 编排（fan-out/fan-in）
├── agent/
│   ├── screener.go                 # 量化筛选（轮动 + 技术指标 + 归一化 + 持仓豁免位）
│   ├── rotation.go                 # 21 日加权动量 + Action 语义 + MustIncludeCodes / BuildHoldAdvices
│   ├── technical.go                # 技术面 LLM Agent（Top5 批量）
│   ├── news.go                     # 消息面 LLM Agent（Top5 批量 + ETF 级精确关键词）
│   ├── global.go                   # 跨境联动 LLM Agent
│   ├── regime.go                   # 宏观环境 (510300 趋势/仓位上限)
│   ├── moneyflow.go                # 资金面代理估算
│   ├── memory.go                   # 长期记忆 Agent（读 report/ 最近 5 份）
│   ├── final.go                    # 投委会决策融合 + 回撤冷却 / 盈亏比闸门 / HoldReviews
│   ├── preopen.go                  # 8:50 集合竞价复核（持仓 vs 新开仓 verdict）
│   ├── factor_weights.go           # 板块自适应权重 + 因子相关性提示
│   └── common.go                   # 共享：callLLMJSON / weightedScore / Cap
├── cmd/
│   └── preopen/main.go             # 集合竞价复核 CLI（--current-hold 支持多持仓）
├── indicator/
│   ├── momentum_score.go           # 21 日加权动量得分
│   └── indicator.go                # MA / RSI / MACD / Volatility 等
├── datasource/
│   └── eastmoney.go                # K 线 + ETF 池 (腾讯/东财/mock)
├── llm/
│   ├── client.go                   # LLM 客户端接口
│   ├── deepseek.go                 # OpenAI 兼容通用客户端（6 类 provider 复用）
│   ├── factory.go                  # 多 provider 配置 → 主备 Resilient Client
│   └── resilient.go                # 主备 + 静态 fallback
├── backtest/
│   └── engine.go                   # 历史胜率回测 (规则版决策)
├── report/
│   ├── writer.go                   # Markdown 报告生成器
│   └── etf-report-*.md             # 已生成的报告（同时是 MemoryAgent 的输入）
├── config/
│   └── config.go                   # 配置 (LLM 主备 / API Key / 模型名)
├── types/
│   └── types.go                    # 共享类型 (AgentState / KLine / ETF / FinalPick / MemorySummary ...)
├── go.mod
└── README.md
```

---

## 六、典型输出示例

### 6.1 Advice 模式（终端）

```
=== A 股 ETF 开盘前多 Agent 分析 ===
基准日期: 2026-05-25 (回测/复盘模式)
[pipeline] step1: screener running…
[pipeline] step1 done. best=卫星产业ETF(159218) score=95.23
[pipeline] step2: news / global / technical / regime / moneyflow / memory fan-out…
[pipeline] step2 done.
[pipeline] step3: final agent aggregating…
[pipeline] step3 done. recommendation=buy score=68.00

--- Top5 候选 ---
1) 卫星产业ETF(159218) sector=军工 score=95.23 action=buy ...
2) 德国30ETF(513030) sector=海外 score=87.89 action=strong_buy ...
...

=== 最终交易决策 ===
综合评分: 68.00
建议: buy
入场: 6.240  止损: 6.100  止盈: 6.500
理由: ① 整体逻辑 ... ② 关键风险 ... ③ 操作要点 ...

📄 Markdown 报告已生成: report/etf-report-20260525-195335.md
```

### 6.2 Backtest 模式

回测引擎已升级为**状态化每日回测**：每个交易日跑一次信号，与昨日持仓一致 → 持有；否则换仓（扣双边费率）；区间末强制平仓。提供 4 个 variant：

```bash
# v3：本项目主流程多 Agent 决策
go run . --mode=backtest --bt-start=2026-01-01 --bt-end=2026-06-09 --bt-variant=v3 --bt-max=0

# joinquant：裸聚宽对照模式（旁路所有外围装饰，纯动量满仓）
go run . --mode=backtest --bt-start=2026-01-01 --bt-end=2026-06-09 --bt-variant=joinquant --bt-max=0

# both：v3 vs v3v2（叠加 V2 4 道闸门）A/B 对比
go run . --mode=backtest --bt-start=2026-01-01 --bt-end=2026-06-09 --bt-variant=both --bt-max=0
```

如需绕过根目录诊断脚本、直接验证当前主池的聚宽原版21日轮动，可使用独立工具：

```bash
# 复现旧机械轮动，不额外要求 60 根日线
go run ./cmd/rotation-backtest --start=2024-01-01 --end=2026-07-15 --min-history=0

# 长样本可信性对照：至少60根日K后才允许进入排名
go run ./cmd/rotation-backtest --start=2024-01-01 --end=2026-07-15 --min-history=60
```

机械轮动对照固定使用原始 62 只 `Strategy3Pool`，使用单 21 日聚宽权重公式、激进过热过滤和机械 Top1 满仓轮动，同时输出 Markdown 与 JSON。默认按 T 日收盘信号、T+1 开盘成交。`--next-open=false` 仅用于复现旧收盘口径。正式候选池变更不会改变这条基线。

输出 Markdown 报告含 12+ 个风险/基准/费率指标：胜率、Sharpe、Sortino、Calmar、Profit Factor、最大回撤、年化收益、Alpha vs 510300 等。完整指标定义见 [docs/CHANGELOG-strategy.md#p0-3-回测引擎补齐风险基准费率指标](../docs/CHANGELOG-strategy.md)。

```
样本=39 实际建仓=39 胜率=41.03% 平均加权收益=+0.79% Sharpe=0.96
📄 回测报告已生成: report/backtest-v3-20260609-170937.md
```

验证现行两日确认规则时，使用 `go run ./cmd/rotation-backtest --style-compare --pool a-share`，读取结果中的 `weak-ma20`。默认以当日收盘做风控，追加 `--style-prev-regime` 可复核上次报告的前一日风控口径。候选池默认 `base`（62 只），可单独测试 `broad`（68 只）、`industry`（72 只）、`a-share`（78 只）或 `watch80`（旧观察池）。`star50` 和 `a-share-star50` 用于单独核验重复科创 50 指数的影响。首轮扩池结果见[策略改动记录](../docs/CHANGELOG-strategy.md)。

每月从项目根目录运行 `go run ./cmd/rotation-backtest --pool-review last-month`，按上月末近三年行情对照原池、同指数去重、补方向和季度动态四组。结果与名单写入 `report/pool-review/YYYY-MM-DD/`。所有扩池实验均不改动日报。详见[候选池月度复核 SOP](../docs/ETF候选池月度复核SOP.md)和[策略改动记录](../docs/CHANGELOG-strategy.md)。

以 `--mode style-preview --style-rule weak-ma20 --compare-pools report/pool-review/2026-12-18` 在同一轮报价上试验四组。也可在 `style-preview` 或 `close-preview` 下指定 `--pool-file report/pool-review/2026-12-18/pool-B.json` 试验一组。只读名单，试验结果与正式报告隔离。仅纯量化入口不调用大模型。自定义固定名单回测可用 `go run ./cmd/rotation-backtest --style-compare --style-prev-regime --pool-file config/etf_pool.json --start 2023-12-18 --end 2026-12-18`，不把固定名单结果当成过去的动态调仓业绩。

---

## 七、策略演进路线（P0~P5）

详细的改动追溯、文件 diff、实测对比、学术依据见 **[docs/CHANGELOG-strategy.md](../docs/CHANGELOG-strategy.md)**。当前进度：

| 阶段 | 改造 | 难度 | 预期 Alpha 增量 | 状态 |
|---|---|---|---|---|
| **P0** | 应用必改 4 项对齐聚宽口径（dedupBySector / MinScore=0 / ruleRecommend 阈值 / PositionCap 仓位档位） | 低 | +20%（已验证）| ✅ 已实施 |
| **P1** | 加 252 日绝对动量过滤（双动量 Antonacci 2014） | 低 | +5% ~ +10%，回撤改善 | ⏳ 待实施 |
| **P2** | `score / σ_21` 凸性调整（防动量崩溃，Daniel & Moskowitz 2016） | 中 | Sharpe +0.2 ~ +0.3 | ⏳ 待实施 |
| **P3** | 波动率目标定仓替换 PositionCap（Harvey et al. 2018） | 中 | MDD 减半 | ⏳ 待实施 |
| **P4** | 残差动量（剥离 510300 β，Blitz et al. 2011） | 中 | 横截面排名更准 | ⏳ 待实施 |
| **P5** | ML 多因子 + IPCA（Gu, Kelly, Xiu 2020 / Kelly, Pruitt, Su 2019） | 高 | 长周期 Sharpe +0.5 | 💭 思考中 |

---

## 八、扩展与注意事项

1. **K 线无缓存**：单次 advice 约 65~70 个 HTTP 请求，回测约几千个。如需密集回测，建议在 `datasource` 层加文件缓存（按 `code+date` 落 JSON）。

2. **News / Global 是 LLM 推断**：跑"未来日期"模式时，News / Global Agent 给出的是 LLM 基于训练数据 + 真实新闻搜索的合理推断，**不是真实未来行情**。Screener / Tech / Regime / MoneyFlow 仍基于真实 K 线，可信度高。

3. **持仓信息无状态**：`--current-hold` 只在本次会话使用，**不写入任何文件 / 不持久化**，符合"用户不存持仓"的设计前提。

4. **长期记忆窗口可调**：MemoryAgent 默认读 `--report-dir` 下最近 5 份历史报告；窗口大小可在代码里调整 `MemoryAgent.MemoryWindow`，目录可调整 `MemoryAgent.MemoryDir`。回测期间若不希望被历史报告影响，可临时把 `--report-dir` 指向一个空目录。

5. **eino 框架接入**：当前 `orchestrator/pipeline.go` 用 `sync.WaitGroup` 模拟 `compose.Graph` 的 fan-out/fan-in 行为；如需切换到真正的 eino，按其 graph DSL 重写 `Pipeline.Run` 即可，Agent 接口已经收敛成 `Run(ctx) (*Result, error)` 形式。

---

## 九、免责声明

本项目仅用于研究 / 学习多 Agent 编排与量化策略组合，**报告内容不构成投资建议**，请勿用于实盘决策。

### 尾盘量化风格切换

`TZ=Asia/Shanghai go run . --mode style-preview --style-rule weak-ma20` 可按需启动，使用当时的有效实时报价。尾盘策略可自行安排在交易日 14:55 运行。若已有持仓，追加 `--current-hold 实际ETF代码`（单只）。风格判断使用沪深300 ETF 最近完整收盘，若低于 MA20 或市场为 bear / risk_off，选 10/21/40 日综合动量；其余选 21 日动量。两种风格都要求新目标连续两日获选且当日信号价高于昨收。输出包含判断依据和目标仓位，可在 `--report-dir` 查看 JSON。行情缺失的标的会列出。该独立入口只生成信号。

可选规则 `single`、`multi` 分别固定方案 1、2，`weak` 仅按 bear / risk_off 切换。[回测口径、历史结果和复现命令](../report/weak-style-20261210/README.md)

综合日报默认使用同一套 `weak-ma20` 量化规则。候选至少有 60 根日 K；新开仓或换入须同时满足两日首选确认和信号价高于昨收。综合建议只可选择已确认的目标，并受量化及资产风控上限约束。评审可以暂缓或放弃交易。等待确认时，原持仓若仍合格可续持。传入多只实际持仓时，优先保留当前首选，其次保留主排名中靠前且仍合格的一只；任一持仓的当日数据不完整则维持现状、暂停新增。排名追加的持仓评审位只用于观察。集合竞价和盘中复核读取新版综合报告的量化权限。
