# ETF 策略项目

| 策略模块 | 决策依据 | 运行与产物 |
|---|---|---|
| [ETF 动量轮动](momentum/README.md) | 随沪深300状态切换动量评分，筛出 ETF 后结合消息面、技术面、资金面和风控生成综合建议 | 从仓库根目录运行 `go run .` 生成盘前报告，或运行 `go run . --mode close-preview` 生成尾盘报告。默认输出到 `report/` |
| [4% 定投](dca/README.md) | 根据估值分位及收盘价，对照分档买入计划 | 仓库维护[定投计划](dca/plan.json)。交易日 15:20 生成的日报和快照仅保存在运行机器上 |

动量模块的命令分发位于 [momentum/run.go](momentum/run.go)，Go 包和辅助命令沿用仓库根目录的 [go.mod](go.mod)。定投模块的生成程序由服务器托管。修改定投金额、基准价或已建档数时，更新 `dca/plan.json`。

## 服务器运行 14:55 风格切换信号

**正式候选池在 [config/etf_pool.json](config/etf_pool.json)。** 本地月度回测导出四份候选名单，由你选择。确认后在本地替换正式文件、验证并推送，再由你决定服务器何时拉取。服务器每天尾盘读取正式文件，不运行月度筛选，不自动采用回测收益最高的组。

在服务器现有仓库的 `main` 分支、项目根目录执行。构建环境需要 Go 1.21 或以上版本。

```sh
git pull --ff-only origin main
mkdir -p bin
go build -trimpath -o bin/etf-strategy .
./bin/etf-strategy --mode pool-check
```

首次部署这版程序需要重新构建。以后若仅更新 JSON，服务器拉取后用 `./bin/etf-strategy --mode pool-check` 核对组名、数量和版本摘要，下一次尾盘运行就会读到新名单。既有定时命令可保持不变，工作目录须为仓库根目录。保留服务器的 `report/pool-history/`，两日确认会读取前一交易日实际使用的名单。

### 本地复核和尾盘试验

月度任务在本机运行 `go run ./cmd/rotation-backtest --pool-review last-month`。下例在交易日尾盘用同一轮报价比较四组，仅运行量化逻辑，试验结果单独保存在 `report/pool-tests/`。将示例日期替换为本地已生成的复核目录日期，回测快照和试验结果不随 Git 发布。

```sh
TZ=Asia/Shanghai go run . --mode style-preview --style-rule weak-ma20 \
  --compare-pools report/pool-review/2026-12-18
```

选池、发布和回退详见[候选池月度复核 SOP](docs/ETF候选池月度复核SOP.md)。

### 日常尾盘命令

非弱市（强势、中性偏多、中性）的策略仓位上限统一为 100%。这三档仍各自评分，弱市保护、两日确认和分品种溢价限制继续生效。最终评审可降低仓位或不买入。更新程序需重新构建，已有 `--style-rule weak-ma20 --regime-policy asset_defensive` 参数可继续使用。

默认弱市规则中，[指定的 6 只海外指数和 3 只商品基金](momentum/README.md#沪深300交易限制的适用范围)跳过沪深300的新增和仓位限制，仓位上限为 100%。港股与 A 股仍受限，黄金和国债保留自身多头且最多 20% 的规则。消息面、技术面和资金面只能在量化许可内评审。

在交易日 14:55 生成综合日报，运行 `TZ=Asia/Shanghai ./bin/etf-strategy --mode close-preview`。盘前 `advice` 与尾盘 `close-preview` 默认使用 `weak-ma20`。两日确认先比较同一方案下前后两个交易日的动量第一名，并要求信号价高于昨收。随后才应用交易限制，首选受限时不递补买入。报告中的 `quant_signal` 保存两日动量首选、确认依据、目标和仓位上限。传入实际持仓 `--current-hold 六位代码` 后，报告也会判断续持或退出。`--style-rule single` 可固定 21 日评分，两日确认继续生效。

若要单独查看纯量化信号，可自行选择运行时刻。若按尾盘策略执行，可在交易日北京时间 14:55 运行下面的命令。预览使用运行当时的报价；休市后报价过期时，程序会提示信号不可用。若已有一只 ETF 持仓，追加 `--current-hold 六位代码`。已有定时任务时，将其命令指向构建好的二进制，并确认调度器自身使用上海时区。

```sh
TZ=Asia/Shanghai ./bin/etf-strategy --mode style-preview --style-rule weak-ma20 --report-dir report
```

该命令使用公开行情生成独立的量化信号，输出到终端和 `report/momentum-style-weak-ma20-*.json`。服务器需要能访问项目的行情源。若日报网页有自己的文件名过滤器，需将该 JSON 类型接入展示。[运行与持仓说明](momentum/README.md) · [风格切换回测](report/weak-style-20261210/README.md)

## 单独检出一个模块

完整克隆包含两个模块。若要在新目录中独立维护其中一个，可以使用 Git 稀疏检出。两个工作目录仍可对同一仓库执行 `git pull`。

**动量轮动**

```sh
git clone --branch main --no-checkout https://github.com/stevia0829/eino-multi-etf-strategy.git etf-momentum
git -C etf-momentum sparse-checkout set --no-cone '/*' '!/dca/'
git -C etf-momentum checkout main
cd etf-momentum
go test ./...
```

**4% 定投**

```sh
git clone --branch main --no-checkout https://github.com/stevia0829/eino-multi-etf-strategy.git etf-dca
git -C etf-dca sparse-checkout set --no-cone '/dca/'
git -C etf-dca checkout main
cd etf-dca
cat dca/README.md
```

定投工作目录使用 `dca/plan.json`。服务器任务在生成日报前创建 `dca/reports/`，日报与每日汇总无需提交或推送。已有部署请先查看[日报迁移说明](dca/README.md#自动更新)。
