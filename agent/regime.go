package agent

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/multi-agents-etf-trade-strategy/datasource"
	"github.com/multi-agents-etf-trade-strategy/indicator"
	"github.com/multi-agents-etf-trade-strategy/types"
)

const (
	RegimeLegacy        = "legacy"
	RegimeAsset         = "asset_v2"
	RegimeRecovery      = "asset_recovery"
	RegimeDefensive     = "asset_defensive"
	RegimeSector        = "sector_momentum"
	TrendHS300Exempt    = "hs300_exempt" // 保留市场背景，不应用沪深300的交易限制
	DefaultRegimePolicy = RegimeDefensive
	regimeHistory       = 200
)

// RegimeAgent 默认对境内股票、港股和未知标的保留沪深300保护。弱市时，
// 指定海外指数和商品免于大盘交易限制，自身多头的黄金/国债最多持有20%。
// 分散风险是经验机制，金债同跌或假突破会失效；不能把债券当现金。
// 其他分资产方案与修复档仅供实验，作用于 bear/risk_off 并限制仓位。
// 非弱市统一采用 100% 仓位上限，动量窗口仍按市场状态和均线独立切换。
type RegimeAgent struct {
	DS         datasource.ETFDataSource
	Benchmark  string // 默认 510300
	HistoryDay int    // 默认 200，要求至少130根已完成日K
	AsOf       time.Time
	Policy     string // 默认按代码区分弱市限制，legacy 对全部标的使用沪深300
}

func NewRegimeAgent(ds datasource.ETFDataSource) *RegimeAgent {
	return &RegimeAgent{
		DS:         ds,
		Benchmark:  "510300",
		HistoryDay: regimeHistory,
		Policy:     DefaultRegimePolicy,
	}
}

func (a *RegimeAgent) Run(ctx context.Context) (*types.RegimeAnalysis, error) {
	return a.runBenchmark(ctx, a.Benchmark, "A股", "")
}

func ValidRegimePolicy(policy string) bool {
	return policy == RegimeLegacy || policy == RegimeAsset || policy == RegimeRecovery || policy == RegimeDefensive || policy == RegimeSector
}

// RegimeBenchmark 使用代码优先的资产映射；煤炭股/养殖股仍为A股，不能按行业误当商品。
// 未知资产保守回退沪深300，不根据名称猜测海外市场。
func RegimeBenchmark(etf types.ETF) (benchmark, group string) {
	switch etf.Code {
	case "518880", "518850", "161226", "501018", "159985":
		return etf.Code, "商品"
	case "159941":
		return etf.Code, "海外"
	}
	switch etf.Sector {
	case "海外", "港股", "债券", "贵金属":
		return etf.Code, etf.Sector
	}
	return "510300", "A股"
}

// RunForCandidates 对同一风险基准只取一次数据；代理须与沪深300最近完成交易日一致。
// 出错时显式 unknown，避免 nil 风控使买入意外放行。
func (a *RegimeAgent) RunForCandidates(ctx context.Context, top []types.ScoredETF) (*types.RegimeAnalysis, map[string]*types.RegimeAnalysis) {
	market := a.MarketForScreening(ctx)
	return market, a.CandidateRisks(ctx, market, top)
}

// MarketForScreening 让动量排名与标的风控共用同一份已完成的大盘日线。
func (a *RegimeAgent) MarketForScreening(ctx context.Context) *types.RegimeAnalysis {
	market, err := a.Run(ctx)
	if err != nil {
		return unknownRegime(a.Benchmark, "A股", a.Policy, err.Error())
	}
	return market
}

// hs300ExemptGroup 按跟踪资产明确列举，不按名称、行业或上市地点推断。
// 经验假设是沪深300弱势不能代表这些市场。全球同步下跌时，豁免会放大回撤。
// 仅在默认策略的 bear / risk_off 解除交易限制，行情未知时仍禁止新增。
func hs300ExemptGroup(code string) string {
	switch code {
	case "513520", "513100", "513400", "159529", "513030", "159329":
		return "海外"
	case "161226", "501018", "159985":
		return "商品"
	}
	return ""
}

// CandidateRisks 复用本轮的大盘状态，为排名中的每只 ETF 匹配资产风控，不修改排名。
func (a *RegimeAgent) CandidateRisks(ctx context.Context, market *types.RegimeAnalysis, top []types.ScoredETF) map[string]*types.RegimeAnalysis {
	cache := map[string]*types.RegimeAnalysis{a.Benchmark: market}
	byCode := make(map[string]*types.RegimeAnalysis, len(top))
	for rank, e := range top {
		if a.Policy == RegimeDefensive && (market.Trend == "bear" || market.Trend == "risk_off") {
			if group := hs300ExemptGroup(e.ETF.Code); group != "" {
				// 只改交易权限。保留市场真实评分和已完成日线，不能改动其他候选共用的 market。
				r := *market
				r.RiskGroup, r.BaseTrend, r.Trend, r.PositionCap = group, market.Trend, TrendHS300Exempt, 1
				r.Summary = fmt.Sprintf("%s 属于%s豁免名单，跳过沪深300交易限制，仓位上限100%%。沪深300仅提供市场背景和评分，两日确认及溢价检查仍生效。", e.ETF.Code, group)
				byCode[e.ETF.Code] = &r
				continue
			}
		}
		benchmark, group := RegimeBenchmark(e.ETF)
		if a.Policy == RegimeLegacy {
			benchmark, group = a.Benchmark, "全资产（旧规则）"
		}
		// 分资产旁路仅在A股弱势时启用；强势/中性沿用原市场口径，避免全局改动赢家。
		weakMarket := market.BaseTrend == "bear" || market.BaseTrend == "risk_off" || market.Trend == "unknown"
		if a.Policy != RegimeLegacy && !weakMarket {
			byCode[e.ETF.Code] = market
			continue
		}
		// 黄金和国债继续独立检查自身趋势。金债同跌或假突破时仍可能亏损，上限20%。
		if a.Policy == RegimeSector && rank < 5 && IsDomesticSector(e.ETF) && (market.Trend == "bear" || market.Trend == "risk_off") {
			byCode[e.ETF.Code] = sectorMomentumRisk(e, market, asOfOrNow(a.AsOf))
			continue
		}
		defensive := a.Policy == RegimeDefensive || a.Policy == RegimeSector
		if defensive && e.ETF.Code != "518880" && e.ETF.Code != "518850" && e.ETF.Code != "511090" {
			byCode[e.ETF.Code] = market
			continue
		}
		r, ok := cache[benchmark]
		if !ok {
			if market.Trend == "unknown" {
				r = unknownRegime(benchmark, group, a.Policy, "交易日基准缺失，暂停新增")
			} else {
				var err error
				r, err = a.runBenchmark(ctx, benchmark, group, market.AsOfDate)
				if err != nil {
					r = unknownRegime(benchmark, group, a.Policy, err.Error())
				}
			}
			cache[benchmark] = r
		}
		if a.Policy != RegimeLegacy && benchmark != a.Benchmark && r.Trend != "unknown" {
			// 首轮完全放行使长样本回撤恶化；采用固定20%弱市旁路，不把跨资产视为无风险。
			limited := *r
			limited.PositionCap = math.Min(limited.PositionCap, .2)
			limited.Summary = composeRegimeSummary(&limited) + " 沪深300处于弱势，跨资产旁路最多20%，不解除整体降仓。"
			r = &limited
		}
		if defensive && r.Trend != "bull" && r.Trend != "unknown" {
			limited := *r
			limited.Trend, limited.PositionCap = "risk_off", 0
			limited.Summary += " 防御旁路要求本ETF价格>MA20>MA60>MA120，条件未满足，暂停新增。"
			r = &limited
		}
		byCode[e.ETF.Code] = r
	}
	return byCode
}

// IsDomesticSector 仅识别现有池中有明确行业归属的境内股票ETF，排除商品、宽基及跨境资产。
func IsDomesticSector(etf types.ETF) bool {
	_, group := RegimeBenchmark(etf)
	if group != "A股" {
		return false
	}
	switch etf.Sector {
	case "军工", "汽车", "科技", "新能源", "医药", "金融", "传媒", "材料", "消费", "公用", "能源", "农产品":
		return true
	}
	return false
}

// sectorMomentumRisk 经验假设：弱市中已形成中期上升趋势的领先行业仍可延续。
// 仅在沪深300为bear或risk_off时复用原动量动作及均线，限制总风险预算；普跌和假突破时会失效。
func sectorMomentumRisk(e types.ScoredETF, market *types.RegimeAnalysis, asOf time.Time) *types.RegimeAnalysis {
	r := *market
	history := e.ETF.History
	if len(history) < 60 {
		return unknownRegime(market.Benchmark, e.ETF.Sector, market.Policy, "板块候选不足60根日K")
	}
	last := history[len(history)-1]
	completed := last
	if last.IsPartial {
		if last.Date.Format("2006-01-02") != asOf.Format("2006-01-02") || !last.Date.After(history[len(history)-2].Date) {
			return unknownRegime(market.Benchmark, e.ETF.Sector, market.Policy, "尾盘临时日K日期无效")
		}
		completed = history[len(history)-2]
	}
	if completed.Date.Format("2006-01-02") != market.AsOfDate {
		return unknownRegime(market.Benchmark, e.ETF.Sector, market.Policy, "板块候选与大盘交易日未对齐")
	}
	ready, reason := SectorMomentumStatus(e)
	r.RiskGroup = e.ETF.Sector
	if !ready {
		r.Summary += " " + reason
		return &r
	}
	r.Trend, r.PositionCap = RegimeSector, .2
	r.Summary = fmt.Sprintf("沪深300为 %s。%s。所有精选合计上限20%%。", market.Trend, reason)
	return &r
}

// SectorMomentumStatus 在报告与弱市风控中共用同一组观察条件；成交许可由最终决策给出。
func SectorMomentumStatus(e types.ScoredETF) (bool, string) {
	history := e.ETF.History
	ma20, ma60 := e.Indicators["MA20"], e.Indicators["MA60"]
	if len(history) < 60 || !(ma20 > 0 && ma60 > 0) || math.IsInf(ma20, 0) || math.IsInf(ma60, 0) {
		return false, "日K或均线数据不足"
	}
	price := history[len(history)-1].Close
	if !(price > 0) || math.IsInf(price, 0) {
		return false, "缺少有效行情"
	}
	values := fmt.Sprintf("信号价 %.3f，20日线 %.3f，60日线 %.3f", price, ma20, ma60)
	switch {
	case price <= ma20:
		return false, values + "；等待价格重新站上20日线"
	case ma20 <= ma60:
		return false, values + "；等待20日线上穿60日线"
	case e.Action != string(ActionBuy) && e.Action != string(ActionStrongBuy):
		return false, values + "；等待动量评分恢复买入信号"
	default:
		return true, values + "；趋势与动量评分均已确认"
	}
}

func (a *RegimeAgent) runBenchmark(ctx context.Context, benchmark, group, expectedDate string) (*types.RegimeAnalysis, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !ValidRegimePolicy(a.Policy) {
		return nil, fmt.Errorf("unknown regime policy %q", a.Policy)
	}
	days := a.HistoryDay
	if days < regimeHistory {
		days = regimeHistory
	}
	klines, err := a.DS.GetKLineAsOf(benchmark, days, a.AsOf)
	if err != nil {
		return nil, fmt.Errorf("regime fetch %s: %w", benchmark, err)
	}
	klines, err = completedRegimeBars(klines, a.AsOf)
	if err != nil {
		return nil, fmt.Errorf("regime %s: %w", benchmark, err)
	}
	if len(klines) < 130 {
		return nil, fmt.Errorf("regime %s completed klines insufficient: got %d need >=130", benchmark, len(klines))
	}
	lastDate := klines[len(klines)-1].Date.Format("2006-01-02")
	if expectedDate != "" && lastDate != expectedDate {
		return nil, fmt.Errorf("regime %s stale: %s, expected %s", benchmark, lastDate, expectedDate)
	}
	res := analyzeRegime(klines, benchmark, group, a.Policy)
	return res, nil
}

func completedRegimeBars(klines []types.KLine, asOf time.Time) ([]types.KLine, error) {
	if asOf.IsZero() {
		asOf = time.Now()
	}
	china, _ := time.LoadLocation("Asia/Shanghai")
	anchor := asOf.In(china)
	today := anchor.Format("2006-01-02")
	out := make([]types.KLine, 0, len(klines))
	previous := ""
	for _, k := range klines {
		date := k.Date.Format("2006-01-02")
		if k.Date.IsZero() || date <= previous || date > today {
			return nil, fmt.Errorf("invalid, unordered or future bar %s", date)
		}
		previous = date
		if k.IsPartial || (date == today && anchor.Hour() < 15) {
			continue
		}
		if k.Close <= 0 || math.IsNaN(k.Close) || math.IsInf(k.Close, 0) {
			return nil, fmt.Errorf("invalid close on %s", date)
		}
		out = append(out, k)
	}
	// 长假允许日历间隔，代理的精确新鲜度另外对齐沪深300交易日。
	if len(out) > 0 && today > out[len(out)-1].Date.AddDate(0, 0, 14).Format("2006-01-02") {
		return nil, fmt.Errorf("history older than 14 calendar days")
	}
	return out, nil
}

func analyzeRegime(klines []types.KLine, benchmark, group, policy string) *types.RegimeAnalysis {
	last := klines[len(klines)-1].Close
	ma20 := indicator.MA(klines, 20)
	ma60 := indicator.MA(klines, 60)
	ma120 := indicator.MA(klines, 120)
	dd := drawdown(klines, 60)

	res := &types.RegimeAnalysis{
		Policy: policy, RiskGroup: group, Benchmark: benchmark,
		AsOfDate:          klines[len(klines)-1].Date.Format("2006-01-02"),
		PriceVsMA20:       diffPct(last, ma20),
		PriceVsMA60:       diffPct(last, ma60),
		PriceVsMA120:      diffPct(last, ma120),
		DrawDown60:        dd,
		CurrentDrawDown60: currentDrawdown(klines, 60),
	}
	res.Trend, res.Score, res.PositionCap = classifyRegime(last, ma20, ma60, ma120, dd)
	res.BaseTrend = res.Trend
	if policy == RegimeRecovery && (res.Trend == "risk_off" || res.Trend == "bear") {
		if active, above60, confirmed := recoveryState(klines); active {
			res.Trend, res.Score, res.PositionCap, res.RecoveryDays = "recovering", 50, .2, confirmed
			if above60 >= 3 {
				res.Score, res.PositionCap = 55, .4
			}
		}
	}
	res.Summary = composeRegimeSummary(res)
	return res
}

func unknownRegime(benchmark, group, policy, reason string) *types.RegimeAnalysis {
	return &types.RegimeAnalysis{Benchmark: benchmark, RiskGroup: group, Policy: policy, Trend: "unknown", Summary: "风控数据不足：" + reason + "；仓位上限0%，暂停新增，不据此推断已有持仓必须卖出。"}
}

// recoveryState 经验阈值，独立开关验证：弱市三次收盘站上上行MA20，才允许20%试探；
// 三次站上MA60可到40%。当前距60日高点跌幅须小于12%；两次跌回MA20、
// MA20不再上行或回撤重新达到12%即退出。对V形反转会滞后，对震荡仍可能假突破。
// 以相同的200根历史重放，无磁盘状态，未完成日K不参与。
func recoveryState(klines []types.KLine) (active bool, above60, confirmed int) {
	above20, below20 := 0, 0
	for i := 119; i < len(klines); i++ {
		sub := klines[:i+1]
		ma20 := indicator.MA(sub, 20)
		rising := ma20 > indicator.MA(klines[:i-4], 20)
		if klines[i].Close > ma20 {
			above20++
			below20 = 0
		} else {
			below20++
			above20 = 0
		}
		if klines[i].Close > indicator.MA(sub, 60) {
			above60++
		} else {
			above60 = 0
		}
		if !rising || currentDrawdown(sub, 60) >= .12 || below20 >= 2 {
			active, confirmed = false, 0
		} else if above20 >= 3 {
			active, confirmed = true, above20
		}
	}
	return
}

func currentDrawdown(klines []types.KLine, n int) float64 {
	if len(klines) == 0 {
		return 0
	}
	if n > len(klines) {
		n = len(klines)
	}
	peak := klines[len(klines)-1].Close
	for _, k := range klines[len(klines)-n:] {
		if k.Close > peak {
			peak = k.Close
		}
	}
	return 1 - klines[len(klines)-1].Close/peak
}

// RegimeForCode 兼容旧报告；新报告缺少某候选的风险数据时禁止绕过闸门。
func RegimeForCode(st *types.AgentState, code string) *types.RegimeAnalysis {
	if st.CandidateRegimes != nil {
		if r := st.CandidateRegimes[code]; r != nil {
			return r
		}
		return unknownRegime(code, "未知", "", "缺少该候选的风险分析")
	}
	return st.Regime
}

// SelectRiskEligible 仅用于单日风控对照。两日策略必须直接比较两日的动量第一名。
// 持仓豁免追加位不能借风控筛选变成新目标；全部被阻止时保留原Best作为观察。
func SelectRiskEligible(scr *types.ScreenerResult, regimes map[string]*types.RegimeAnalysis, topN int) {
	if scr == nil {
		return
	}
	for i, e := range scr.Top5 {
		if topN > 0 && i >= topN {
			break
		}
		r := regimes[e.ETF.Code]
		if r != nil && r.PositionCap > 0 && (CapRecommendation("buy", r) == "buy") {
			scr.Best = e
			return
		}
	}
}

// classifyRegime 返回趋势、评分和仓位上限。两日策略回测中，非弱市统一上限
// 可减少中性与多头之间切换引发的加减仓，代价是震荡反转时可能放大回撤。
// 三档仍独立评分，新增须通过两日确认。弱势仅允许合格旧仓最多 40%，
// 风险规避时普通标的上限为零，跨市场豁免及黄金国债规则由 CandidateRisks 单独判断。
func classifyRegime(price, ma20, ma60, ma120, dd float64) (string, float64, float64) {
	// risk_off：价格跌破 MA120 且 60 日回撤 ≥ 8%
	if ma120 > 0 && price < ma120 && dd >= 0.08 {
		score := math.Max(0, 30-dd*100) // 回撤越大分越低
		return "risk_off", score, 0.0
	}
	// bear：价格跌破 MA60 且 MA60 < MA120（中期下降）
	if ma60 > 0 && ma120 > 0 && price < ma60 && ma60 < ma120 {
		return "bear", 35, 0.4
	}
	// bull：价格 > MA20 > MA60 > MA120（多头排列）
	if ma20 > 0 && ma60 > 0 && ma120 > 0 && price > ma20 && ma20 > ma60 && ma60 > ma120 {
		return "bull", 85, 1.0
	}
	// neutral_up：价格 > MA60 但未形成完整多头排列
	if ma60 > 0 && price > ma60 {
		return "neutral_up", 65, 1.0
	}
	// neutral：其他
	return "neutral", 50, 1.0
}

func composeRegimeSummary(r *types.RegimeAnalysis) string {
	label := map[string]string{
		"bull":       "强势多头",
		"neutral_up": "中性偏多",
		"neutral":    "震荡整理",
		"bear":       "弱势空头",
		"risk_off":   "系统性风险",
		"recovering": "弱市修复（限仓试探）",
	}[r.Trend]
	if label == "" {
		label = r.Trend
	}
	summary := fmt.Sprintf(
		"基准 %s：%s（评分 %.0f）。价格相对 MA20 %+.2f%%、MA60 %+.2f%%、MA120 %+.2f%%；近 60 日最大回撤 %.2f%%。建议最大仓位 %.0f%%。",
		r.Benchmark, label, r.Score,
		r.PriceVsMA20*100, r.PriceVsMA60*100, r.PriceVsMA120*100,
		r.DrawDown60*100, r.PositionCap*100,
	)
	if r.Policy != "" {
		summary += fmt.Sprintf(" 规则 %s，资产组 %s，已完成日K %s，当前距60日高点回撤 %.2f%%。", r.Policy, r.RiskGroup, r.AsOfDate, r.CurrentDrawDown60*100)
	}
	if r.Trend == "recovering" {
		summary += " 已满足连续3次收盘站上上行MA20；连续3次站上MA60前上限20%，之后上限40%；并非恢复正常仓位。"
	}
	return summary
}

func diffPct(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return (a - b) / b
}

// drawdown 计算最近 n 日 close 的最大回撤（正值）。
func drawdown(klines []types.KLine, n int) float64 {
	if len(klines) < 2 {
		return 0
	}
	if n > len(klines) {
		n = len(klines)
	}
	sub := klines[len(klines)-n:]
	peak := sub[0].Close
	maxDD := 0.0
	for _, k := range sub {
		if k.Close > peak {
			peak = k.Close
		}
		if peak > 0 {
			dd := (peak - k.Close) / peak
			if dd > maxDD {
				maxDD = dd
			}
		}
	}
	return maxDD
}

// CapRecommendation 在 risk_off 环境下，将 FinalAgent 的 recommendation 强制 cap。
// strong_buy/buy → hold（risk_off 时进一步降为 avoid）。
func CapRecommendation(reco string, regime *types.RegimeAnalysis) string {
	if regime == nil {
		return reco
	}
	switch regime.Trend {
	case "risk_off", "unknown":
		return "avoid"
	case "recovering", RegimeSector:
		if reco == "strong_buy" {
			return "buy"
		}
	case "bear":
		// bear 时降一档
		switch reco {
		case "strong_buy", "buy":
			return "hold"
		}
	}
	return reco
}

// A 股默认规则。只对经单独回测的代码放宽暂停新增线，不豁免追高提醒。
const (
	PremiumWarnThreshold      = 0.015
	PremiumDowngradeThreshold = 0.03
	NasdaqPremiumCode         = "513100"
	maxPremiumAllowance       = 0.015
)

// PremiumRuleFor 依据 513100 历史上持续正溢价的现象，在大盘中性及以上时
// 取此前 60、120 个观测日中位数的较低值。申购恢复或溢价突然收敛时历史会失效，
// 所以最多放宽 1.5 个百分点，弱市、未知、其他代码及数据过期均沿用 A 股规则。
// day 为当前溢价的观测日期。日线代理回放需传入已公布净值的所属日期，禁止纳入当日。
func PremiumRuleFor(code, trend, day string, history []datasource.PremiumSample) *types.PremiumRule {
	if code != NasdaqPremiumCode {
		return nil
	}
	r := &types.PremiumRule{Limit: PremiumDowngradeThreshold}
	if trend != "bull" && trend != "neutral_up" && trend != "neutral" {
		r.Fallback = "大盘偏弱或状态未确认"
		return r
	}
	asOf, err := time.Parse(time.DateOnly, day)
	if err != nil {
		r.Fallback = "报价日期未对齐"
		return r
	}
	// 限制样本跨度，防止长期停跑后只更新一天就重新放宽。实测报价优先于同日净值代理。
	oldest := asOf.AddDate(0, 0, -210).Format(time.DateOnly)
	byDay := make(map[string]datasource.PremiumSample)
	for _, s := range history {
		if s.Code != code || s.Date >= day || s.Date < oldest || byDay[s.Date].IOPV > 0 {
			continue
		}
		if _, err := time.Parse(time.DateOnly, s.Date); err != nil {
			continue
		}
		if _, ok := s.Premium(); ok {
			byDay[s.Date] = s
		}
	}
	if len(byDay) < 120 {
		r.Fallback = "近 210 天有效历史不足 120 日"
		return r
	}
	dates := make([]string, 0, len(byDay))
	for d := range byDay {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	r.AsOf = dates[len(dates)-1]
	if r.AsOf < asOf.AddDate(0, 0, -10).Format(time.DateOnly) {
		r.Fallback = "历史已超过 10 天未更新"
		return r
	}
	var values [120]float64
	for i := range values {
		s := byDay[dates[len(dates)-1-i]]
		values[i], _ = s.Premium()
		if s.IOPV == 0 {
			r.NAVCount++
		}
	}
	sort.Float64s(values[:60])
	r.Median60 = (values[29] + values[30]) / 2
	sort.Float64s(values[:])
	r.Median120 = (values[59] + values[60]) / 2
	r.Limit += max(0., min(maxPremiumAllowance, r.Median60, r.Median120))
	return r
}

func PremiumLimit(e types.ScoredETF) float64 {
	if r := e.PremiumRule; e.ETF.Code == NasdaqPremiumCode && e.ETF.IOPV > 0 && r != nil && r.Fallback == "" && r.AsOf != "" &&
		r.Limit >= PremiumDowngradeThreshold && r.Limit <= PremiumDowngradeThreshold+maxPremiumAllowance {
		return r.Limit
	}
	return PremiumDowngradeThreshold
}

// PremiumNote 解释当前买入限制。无法观测时保留原有跳过行为，不将缺值解释为平价。
func PremiumNote(e types.ScoredETF) string {
	if e.ETF.IOPV <= 0 {
		return "缺少有效 IOPV，未执行溢价过滤"
	}
	limit := PremiumLimit(e)
	basis := "A 股默认规则"
	if r := e.PremiumRule; e.ETF.Code == NasdaqPremiumCode && r != nil {
		if r.Fallback != "" {
			basis = r.Fallback + "，沿用" + basis
		} else {
			basis = fmt.Sprintf("截至 %s，近 60 / 120 日溢价中位数为 %+.2f%% / %+.2f%%（含 %d 日净值估算），最多放宽 1.5 个百分点", r.AsOf, r.Median60*100, r.Median120*100, r.NAVCount)
		}
	}
	return fmt.Sprintf("%s。当前溢价 %+.2f%%，达到 %.1f%% 提醒，达到 %.2f%% 暂停新增", basis, e.ETF.PremiumPct*100, PremiumWarnThreshold*100, limit*100)
}

func CapByETFPremium(reco string, e types.ScoredETF) (string, string) {
	if e.ETF.IOPV <= 0 {
		return reco, ""
	}
	return capPremium(reco, e.ETF.PremiumPct, PremiumLimit(e))
}

// CapByPremium 保留不提供标的和历史时的 A 股规则。
func CapByPremium(reco string, premiumPct float64) (string, string) {
	return capPremium(reco, premiumPct, PremiumDowngradeThreshold)
}

func capPremium(reco string, pct, limit float64) (string, string) {
	switch premiumLabel(pct, limit) {
	case "high":
		if reco == "strong_buy" || reco == "buy" {
			return "hold", fmt.Sprintf("溢价率 %+.2f%% ≥ %.2f%%，暂停新增，降为 hold", pct*100, limit*100)
		}
	case "elevated":
		if reco == "strong_buy" {
			return "buy", fmt.Sprintf("溢价率 %+.2f%% ≥ %.1f%%，追高风险偏高，由 strong_buy 降为 buy", pct*100, PremiumWarnThreshold*100)
		}
	}
	return reco, ""
}

func ETFPremiumRisk(e types.ScoredETF) string {
	if e.ETF.IOPV <= 0 {
		return "unknown"
	}
	return premiumLabel(e.ETF.PremiumPct, PremiumLimit(e))
}

func PremiumRiskLabel(premiumPct float64) string {
	return premiumLabel(premiumPct, PremiumDowngradeThreshold)
}

func premiumLabel(pct, limit float64) string {
	// 消除价格相除的浮点尾差，刚好触线时按更严格的一档处理。
	switch {
	case pct >= limit-1e-12:
		return "high"
	case pct >= PremiumWarnThreshold-1e-12:
		return "elevated"
	case pct <= -0.005:
		return "discount"
	default:
		return "normal"
	}
}
