package report

import (
	htmlstd "html"
	"strings"
	"testing"
	"time"

	"github.com/multi-agents-etf-trade-strategy/agent"
	"github.com/multi-agents-etf-trade-strategy/types"
)

func TestHTMLReportEscapesExternalTextAndDisclosesPartialData(t *testing.T) {
	st := mkState()
	st.RunMode = "close-preview"
	st.Final.Recommendation = "avoid"
	st.Final.BaseRecommendation = "strong_buy"
	st.Final.DecisionNotes = []string{"风险否决 <script>alert(1)</script>"}
	st.Final.Reasoning = "<img src=x onerror=alert(1)>"
	st.Final.HoldReviews = []types.HoldReview{{ETFCode: "999999", Action: "observe", ActionDesc: "数据不足，暂不判定", Rationale: "需要补数据"}}
	st.HoldAdvices = []types.HoldAdvice{{CurrentHold: "999999", Suggestion: "建议轮动至危险标的"}}
	got, err := BuildHTML(st, time.Date(2026, 11, 2, 14, 50, 0, 0, time.FixedZone("CST", 8*3600)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<!doctype html>", "当天日K尚未收盘", "当前不执行买入", "回避 · 暂停新增", "&lt;script&gt;", "&lt;img", "数据不足，暂不判定", "etf-report-20261102-145000.json"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"<script>alert(1)</script>", "<img src=x", "建议轮动至危险标的", "ZgotmplZ", "+7750.0%"} {
		if strings.Contains(got, bad) {
			t.Errorf("unsafe or inconsistent output %q", bad)
		}
	}
}

func TestReportsExplainUnconfirmedExemptLeader(t *testing.T) {
	st := mkState()
	st.RunMode = "close-preview"
	st.Final = &types.FinalDecision{Recommendation: "avoid"}
	st.Screener.Top5[0].ETF = types.ETF{Code: "513030", Name: "德国ETF", Sector: "海外"}
	st.Screener.Best = st.Screener.Top5[0]
	st.Quant = &types.StyleSignal{SignalDate: "2026-12-25", PreviousLeader: "513100", Leader: "513030", Reason: "连续两日确认未满足。目标为空仓"}
	st.MarketRegime = &types.RegimeAnalysis{Benchmark: "510300", Trend: "risk_off"}
	st.Regime = &types.RegimeAnalysis{Benchmark: "510300", Trend: agent.TrendHS300Exempt, PositionCap: 1, Summary: "513030 豁免沪深300交易限制"}
	st.CandidateRegimes = map[string]*types.RegimeAnalysis{"513030": st.Regime}
	html, err := BuildHTML(st, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range []string{html, BuildMarkdown(st, time.Now())} {
		for _, want := range []string{"前日动量首选 513100", "本日动量首选 513030", "连续两日确认未满足", "目标为空仓", "豁免沪深300交易限制"} {
			if !strings.Contains(page, want) {
				t.Errorf("缺少 %q", want)
			}
		}
		if strings.Contains(page, "最佳目标选择排名最高且风控允许新增") {
			t.Fatal("报告仍然描述旧版递补规则")
		}
	}
}

func TestMarkdownAdjustmentAndHoldAdviceDoNotMislead(t *testing.T) {
	st := mkState()
	st.Final.Recommendation = "avoid"
	st.Final.ScoreBreakdown["news_adj"] = 1.1
	st.HoldAdvices = []types.HoldAdvice{{CurrentHold: "999999", Suggestion: "建议轮动至危险标的"}}
	got := BuildMarkdown(st, time.Now())
	if strings.Contains(got, "+7750.0%") || strings.Contains(got, "+6400.0%") || strings.Contains(got, "建议轮动至危险标的") {
		t.Fatal("misleading adjustment or rotation advice")
	}
	if !strings.Contains(got, "+10.0%") || !strings.Contains(got, "暂停新开仓与轮动买入") {
		t.Fatal("real adjustment or risk disclosure missing")
	}
}

func TestHTMLReportHandlesMissingAnalysis(t *testing.T) {
	got, err := BuildHTML(nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "数据尚不完整") {
		t.Fatal("missing-data state not disclosed")
	}
}

func TestReportsShowIndexDatesSourcesAndMissingValues(t *testing.T) {
	st := mkState()
	st.Global.Snapshots = []types.MarketSnapshot{
		{Index: "NDX", Last: 110, PrevClose: 100, ChangePc: 10, TradingDate: "2026-10-30", AsOf: "2026-10-31T04:00:00+08:00", Source: "eastmoney", Status: "previous_session"},
		{Index: "KOSPI", Source: "unavailable", Status: "unavailable", Note: "HTTP 503"},
	}
	html, err := BuildHTML(st, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	md := BuildMarkdown(st, time.Now())
	html = htmlstd.UnescapeString(html)
	for _, want := range []string{"NDX", "KOSPI", "2026-10-30", "eastmoney", "2026-10-31T04:00:00+08:00"} {
		if !strings.Contains(html, want) || !strings.Contains(md, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if !strings.Contains(html, "最近交易日") || !strings.Contains(md, "KOSPI | — | —") {
		t.Fatal("missing data shown as flat market")
	}
}

func TestSectorWatchVisibleDuringAvoid(t *testing.T) {
	st := mkState()
	e := st.Screener.Best
	e.ETF.Code, e.ETF.Sector, e.ETF.Name, e.Action = "512690", "消费", "酒ETF", "strong_buy"
	e.ETF.History = make([]types.KLine, 60)
	e.ETF.History[59].Close = .456
	st.Screener.Top5 = append(st.Screener.Top5, e)
	st.Final.Recommendation = "avoid"
	html, err := BuildHTML(st, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range []string{html, BuildMarkdown(st, time.Now())} {
		for _, want := range []string{"板块动量观察", "第2名 · 消费 · 酒ETF（512690）", "趋势与动量评分均已确认", "暂停新"} {
			if !strings.Contains(page, want) {
				t.Errorf("missing %q", want)
			}
		}
	}
}
