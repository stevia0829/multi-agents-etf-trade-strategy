package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/multi-agents-etf-trade-strategy/agent"
	"github.com/multi-agents-etf-trade-strategy/backtest"
	"github.com/multi-agents-etf-trade-strategy/config"
	"github.com/multi-agents-etf-trade-strategy/datasource"
)

// 月度复核单独冻结价格和实际成交额，避免将最新规模、流动性倒填进历史。
type reviewSnapshot struct {
	historySnapshot
	Amounts map[string]map[string]float64 `json:"amounts"`
}

func reviewCutoff(raw string, now time.Time) (time.Time, error) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.Time{}, err
	}
	now = now.In(zone)
	if raw == "last-month" {
		return time.Date(now.Year(), now.Month(), 0, 0, 0, 0, 0, zone), nil
	}
	t, err := time.ParseInLocation(time.DateOnly, raw, zone)
	if err != nil || t.Add(16*time.Hour).After(now) {
		return time.Time{}, fmt.Errorf("需指定已结束的日期或 last-month")
	}
	return t, nil
}

func loadReview(ctx context.Context, path string, cutoff time.Time, all agent.RotationPool, workers int) (*reviewSnapshot, error) {
	var snap reviewSnapshot
	if buf, err := os.ReadFile(path); err == nil {
		if strings.HasSuffix(path, ".gz") {
			zr, err := gzip.NewReader(bytes.NewReader(buf))
			if err != nil {
				return nil, err
			}
			defer zr.Close()
			buf, err = io.ReadAll(zr)
			if err != nil {
				return nil, err
			}
		}
		if err := json.Unmarshal(buf, &snap); err != nil {
			return nil, err
		}
		return &snap, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if workers < 1 {
		return nil, fmt.Errorf("并发数须大于零")
	}
	const days = 1060
	codes := make([]string, len(all))
	for i, f := range all {
		codes[i] = f.Code
	}
	src := datasource.NewEastMoneyDataSource()
	ds, _, _ := preloadHistory(src, codes, days, cutoff, min(workers, 4))
	snap.historySnapshot = historySnapshot{End: cutoff.Format(time.DateOnly), Days: days, Data: ds.data}
	snap.Amounts = make(map[string]map[string]float64)
	for _, code := range codes {
		var issue error
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(time.Duration(attempt*attempt) * time.Second):
				}
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if len(snap.Data[code]) == 0 {
				snap.Data[code], issue = fetchHistoryChunks(src, code, days, cutoff)
				if issue != nil {
					continue
				}
			}
			snap.Amounts[code] = src.DailyAmounts(code, days+40, cutoff)
			issue = snap.checkSeries(code)
			if issue == nil {
				break
			}
			if len(snap.Data[code]) < days && len(snap.Amounts[code]) > len(snap.Data[code]) {
				snap.Data[code] = nil
			}
		}
		if issue != nil {
			return nil, fmt.Errorf("%s 重试后仍缺数据，停止复核：%w", code, issue)
		}
	}
	return &snap, nil
}

func (snap *reviewSnapshot) checkSeries(code string) error {
	rows, amounts := snap.Data[code], snap.Amounts[code]
	if len(rows) == 0 || len(amounts) == 0 {
		return fmt.Errorf("%s 价格或实际成交额为空", code)
	}
	if len(rows) < snap.Days && len(amounts) > len(rows) {
		return fmt.Errorf("%s 价格记录少于成交额记录，请检查历史是否截断", code)
	}
	first := rawDate(rows[0].Date)
	inWindow := 0
	for day := range amounts {
		if day > snap.End {
			return fmt.Errorf("%s 成交额日期 %s 晚于截止日", code, day)
		}
		if day >= first {
			inWindow++
		}
	}
	if inWindow != len(rows) {
		return fmt.Errorf("%s 自 %s 起价格 %d 根、成交额 %d 根，日期未对齐", code, first, len(rows), inWindow)
	}
	for i, bar := range rows {
		day := rawDate(bar.Date)
		v, ok := amounts[day]
		if !ok || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) || bar.Open <= 0 || bar.Close <= 0 || bar.IsPartial || day > snap.End || (i > 0 && !bar.Date.After(rows[i-1].Date)) {
			return fmt.Errorf("%s %s 价格、日期或成交额异常", code, day)
		}
	}
	return nil
}

func (snap *reviewSnapshot) validate(all agent.RotationPool, cutoff time.Time) (time.Time, error) {
	if snap.End != rawDate(cutoff) {
		return time.Time{}, fmt.Errorf("快照截止日 %s 与要求的 %s 不符", snap.End, rawDate(cutoff))
	}
	cal := snap.Data["510300"]
	if len(cal) < 960 || len(cal) != snap.Days {
		return time.Time{}, fmt.Errorf("沪深300历史不足三年及季度预热期")
	}
	end := cal[len(cal)-1].Date
	if end.Before(cutoff.AddDate(0, 0, -14)) {
		return time.Time{}, fmt.Errorf("基准末日过早 %s", end.Format(time.DateOnly))
	}
	for _, f := range all {
		if err := snap.checkSeries(f.Code); err != nil {
			return time.Time{}, err
		}
		rows := snap.Data[f.Code]
		if !rows[len(rows)-1].Date.Equal(end) {
			return time.Time{}, fmt.Errorf("%s 末日未与基准对齐", f.Code)
		}
	}
	return end, nil
}

// 跟踪相同指数才共用一个席位。不同指数即使走势接近也只在报告中提示。
func indexKey(code string) string {
	switch code {
	case "513300":
		return "513100"
	case "588000":
		return "588080"
	}
	return code
}

func uniqueIndex(pool agent.RotationPool) agent.RotationPool {
	seen := make(map[string]bool)
	var out agent.RotationPool
	for _, f := range pool {
		key := indexKey(f.Code)
		if !seen[key] {
			out = append(out, f)
			seen[key] = true
		}
	}
	return out
}

type reviewCandidate struct {
	bars   int
	median float64
	reason string
}

// 截止日的末 60 根真实日线取成交额中位数，同指数保留中位数较大者，平手按原顺序。
func (snap *reviewSnapshot) selectPool(all agent.RotationPool, anchor time.Time) (agent.RotationPool, map[string]reviewCandidate) {
	facts := make(map[string]reviewCandidate)
	chosen := make(map[string]string)
	for _, f := range all {
		rows := snap.Data[f.Code]
		n := sort.Search(len(rows), func(i int) bool { return rows[i].Date.After(anchor) })
		fact := reviewCandidate{bars: n}
		if n >= 60 {
			var vs [60]float64
			for i, b := range rows[n-60 : n] {
				vs[i] = snap.Amounts[f.Code][b.Date.Format(time.DateOnly)]
			}
			slices.Sort(vs[:])
			fact.median = (vs[29] + vs[30]) / 2
		}
		key := indexKey(f.Code)
		switch {
		case n < 120:
			fact.reason = "未满120根"
		case !rows[n-1].Date.Equal(anchor):
			fact.reason = "截止日无报价"
		case fact.median < 30_000_000:
			fact.reason = "中位成交额不足3000万元"
		default:
			if old := chosen[key]; old == "" || facts[old].median < fact.median {
				chosen[key] = f.Code
			}
		}
		facts[f.Code] = fact
	}
	var pool agent.RotationPool
	for _, f := range all {
		fact := facts[f.Code]
		if fact.reason != "" {
			continue
		}
		if best := chosen[indexKey(f.Code)]; best == f.Code {
			pool = append(pool, f)
			fact.reason = "通过流动性筛选"
		} else {
			fact.reason = "同指数保留 " + best
		}
		facts[f.Code] = fact
	}
	return pool, facts
}

func quarter(t time.Time) string { return fmt.Sprintf("%dQ%d", t.Year(), (int(t.Month())-1)/3+1) }

func (snap *reviewSnapshot) quarterlyPools(all agent.RotationPool, start time.Time) (map[string]agent.RotationPool, [][]string, error) {
	using := map[string]agent.RotationPool{}
	table := [][]string{{"quarter", "data_through", "first_signal_date", "size", "codes"}}
	cal := snap.Data["510300"]
	for i := 1; i < len(cal); i++ {
		q := quarter(cal[i].Date)
		if q == quarter(cal[i-1].Date) || q < quarter(start) {
			continue
		}
		anchor := cal[i-1].Date
		pool, _ := snap.selectPool(all, anchor)
		if i < 120 || len(pool) == 0 {
			return nil, nil, fmt.Errorf("%s 季度名单或预热行情不足", q)
		}
		using[q] = pool
		var codes []string
		for _, f := range pool {
			codes = append(codes, f.Code)
		}
		table = append(table, []string{q, anchor.Format(time.DateOnly), cal[i].Date.Format(time.DateOnly), fmt.Sprint(len(pool)), strings.Join(codes, " ")})
	}
	if len(using[quarter(start)]) == 0 {
		return nil, nil, fmt.Errorf("缺少初始季度锚点")
	}
	return using, table, nil
}

func reviewCSV(rows [][]string) ([]byte, error) {
	var b bytes.Buffer
	err := csv.NewWriter(&b).WriteAll(rows)
	return b.Bytes(), err
}

func writeReviewJSON(path string, value any) error {
	var buf bytes.Buffer
	if strings.HasSuffix(path, ".gz") {
		w := gzip.NewWriter(&buf)
		if err := json.NewEncoder(w).Encode(value); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
	} else if err := json.NewEncoder(&buf).Encode(value); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0644)
}

// 只用相邻的市场交易日计算日收益，缺价不跨日拼接。相关性仅用于人工复核。
func (snap *reviewSnapshot) overlap(pool agent.RotationPool) [][]string {
	dates := snap.Data["510300"]
	dates = dates[len(dates)-251:]
	series := make([][]float64, len(pool))
	for i, f := range pool {
		px := map[time.Time]float64{}
		for _, v := range snap.Data[f.Code] {
			px[v.Date] = v.Close
		}
		for j := 1; j < len(dates); j++ {
			a, b := px[dates[j-1].Date], px[dates[j].Date]
			r := math.NaN()
			if a > 0 && b > 0 {
				r = b/a - 1
			}
			series[i] = append(series[i], r)
		}
	}
	rows := [][]string{{"code1", "name1", "code2", "name2", "corr120", "corr250"}}
	for i, f := range pool {
		for j := 0; j < i; j++ {
			a, b := series[i], series[j]
			short, long := correlation(a[130:], b[130:]), correlation(a, b)
			if short > .95 && long > .95 {
				rows = append(rows, []string{f.Code, f.Name, pool[j].Code, pool[j].Name, fmt.Sprintf("%.4f", short), fmt.Sprintf("%.4f", long)})
			}
		}
	}
	return rows
}

func correlation(x, y []float64) float64 {
	var sx, sy, sxx, syy, sxy float64
	for i, a := range x {
		b := y[i]
		sx += a
		sy += b
		sxx += a * a
		syy += b * b
		sxy += a * b
	}
	n := float64(len(x))
	if n*sxx <= sx*sx || n*syy <= sy*sy {
		return math.NaN()
	}
	return (n*sxy - sx*sy) / math.Sqrt((n*sxx-sx*sx)*(n*syy-sy*sy))
}

func runPoolReview(ctx context.Context, raw, root, cache string, workers int) error {
	cutoff, err := reviewCutoff(raw, time.Now())
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "pool-review", cutoff.Format(time.DateOnly))
	if cache == "" {
		cache = filepath.Join(dir, "history.json.gz")
	}
	all, err := stylePool("a-share-star50")
	if err != nil {
		return err
	}
	current, err := config.LoadETFPool(config.DefaultPoolFile)
	if err != nil {
		return err
	}
	snap, err := loadReview(ctx, cache, cutoff, all, workers)
	if err != nil {
		return err
	}
	end, err := snap.validate(all, cutoff)
	if err != nil {
		return err
	}
	if _, err = os.Stat(cache); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(cache), 0755); err != nil {
			return err
		}
		if err = writeReviewJSON(cache, snap); err != nil {
			return err
		}
	}
	start := end.AddDate(-3, 0, 0)
	poolB, poolC := uniqueIndex(agent.Strategy3Pool), uniqueIndex(all)
	schedule, quarters, err := snap.quarterlyPools(all, start)
	if err != nil {
		return err
	}
	active := schedule[quarter(end)]
	preview, facts := snap.selectPool(all, end)
	if len(preview) == 0 {
		return fmt.Errorf("最新候选池为空，请先复核数据")
	}
	overlap := snap.overlap(poolC)
	var add, drop, changes []string
	candidates := [][]string{{"code", "name", "sector", "A", "B", "C", "D_active", "D_preview", "available_bars", "median_amount_60_CNY", "reason"}}
	latest := [][]string{{"code", "name", "sector", "median_amount_60_CNY"}}
	for _, f := range all {
		v := facts[f.Code]
		a, b, c, d, p := slices.Contains(agent.Strategy3Pool, f), slices.Contains(poolB, f), slices.Contains(poolC, f), slices.Contains(active, f), slices.Contains(preview, f)
		amount := fmt.Sprintf("%.2f", v.median)
		if v.bars < 60 {
			amount = ""
		}
		candidates = append(candidates, []string{f.Code, f.Name, f.Sector, fmt.Sprint(a), fmt.Sprint(b), fmt.Sprint(c), fmt.Sprint(d), fmt.Sprint(p), fmt.Sprint(v.bars), amount, v.reason})
		if p {
			latest = append(latest, []string{f.Code, f.Name, f.Sector, amount})
		}
		if p && !a {
			add = append(add, f.Code+" "+f.Name)
		}
		if !p && a {
			drop = append(drop, f.Code+" "+f.Name+"（"+v.reason+"）")
		}
		if p != d {
			if p {
				changes = append(changes, "+"+f.Code)
			} else {
				changes = append(changes, "−"+f.Code)
			}
		}
	}
	monthly, err := comparePriorMonth(dir, cutoff, candidates)
	if err != nil {
		return err
	}
	var md strings.Builder
	fmt.Fprintf(&md, "# ETF 候选池复核 · %s\n\n", end.Format(time.DateOnly))
	fmt.Fprintf(&md, "数据截止 %s，按 %s 归档。原池 %d 只，去重 %d 只，补齐 %d 只。本季 D 组 %d 只，按最新收盘数据筛出的备选名单有 **%d 只**。本次只做研究，未调整日报。\n\n", end.Format(time.DateOnly), rawDate(cutoff), len(agent.Strategy3Pool), len(poolB), len(poolC), len(active), len(preview))
	fmt.Fprintf(&md, "- %s\n- 相对本季 D 的变动为 %s。\n- 备选名单相对 A 新增 %s。\n- 相对 A 排除 %s。\n\n", monthly, joinReview(changes), joinReview(add), joinReview(drop))
	fmt.Fprintf(&md, "[最新备选名单](latest.csv) · [逐只筛选理由](candidates.csv) · [季度生效名单](quarters.csv) · [高相关复核 %d 对](overlap.csv)\n\n", len(overlap)-1)
	results, err := snap.comparePools(ctx, &md, start, end, poolB, poolC, schedule, current)
	if err != nil {
		return err
	}
	fmt.Fprint(&md, "[逐日信号、净值、交易与缺报价记录](results.json.gz) · [月度复核 SOP](../../../docs/ETF候选池月度复核SOP.md)\n\n")
	fmt.Fprint(&md, "固定研究范围存在幸存者偏差。成交额按实际日线计算，基金规模、跟踪误差、买卖价差尚需另核。当前回放不含实时溢价、新闻或人工否决，不能据此推算实盘收益。最新备选名单供下一轮复核，不回填历史。\n")
	if err = os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	for name, rows := range map[string][][]string{"candidates.csv": candidates, "latest.csv": latest, "quarters.csv": quarters, "overlap.csv": overlap} {
		data, err := reviewCSV(rows)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
			return err
		}
	}
	if err := writeReviewJSON(filepath.Join(dir, "results.json.gz"), results); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// 仅写入本期研究目录，正式文件由用户选定后另行替换。
	fmt.Fprint(&md, "\n## 可供选择的尾盘名单\n\n")
	for i, pool := range []agent.RotationPool{agent.Strategy3Pool, poolB, poolC, preview} {
		group := string("ABCD"[i])
		plan := config.ETFPool{Group: group, AsOf: rawDate(end), ETFs: pool}
		file := "pool-" + group + ".json"
		if err := plan.Save(filepath.Join(dir, file)); err != nil {
			return err
		}
		fmt.Fprintf(&md, "- [%s](%s)\n", plan.Label(), file)
	}
	fmt.Fprint(&md, "\nD 文件为截止日预筛名单。D 的历史业绩按各季度当时的名单计算。四份文件仅供本地比较，选定后单独更新正式文件。\n")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(md.String()), 0644); err != nil {
		return err
	}
	fmt.Println("月度复核完成", dir)
	return nil
}

func (snap *reviewSnapshot) comparePools(ctx context.Context, md *strings.Builder, start, end time.Time, poolB, poolC agent.RotationPool, schedule map[string]agent.RotationPool, current config.ETFPool) (map[string]*backtest.Result, error) {
	fmt.Fprint(md, "## 两日确认近三年对照\n\n采用 weak-ma20，收盘排名，次日开盘执行。买入含加仓，胜率按减仓和平仓段计算。恢复列依次为最大回撤从前高到收复、最长已恢复回撤和期末未恢复的交易日数。D 按上一季末数据逐季选代表，账户跨季连续。\n\n")
	type experiment struct {
		name string
		pool agent.RotationPool
	}
	groups := []experiment{{"A", agent.Strategy3Pool}, {"B", poolB}, {"C", poolC}, {"D", nil}}
	fmt.Fprintf(md, "本地正式文件为 %s。", current.Label())
	match := slices.IndexFunc(groups, func(g experiment) bool { return slices.Equal(current.ETFs, g.pool) })
	if match >= 0 {
		fmt.Fprintf(md, "固定名单与 %s 相同。\n\n", groups[match].name)
	} else {
		for _, f := range current.ETFs {
			rows := snap.Data[f.Code]
			if len(rows) == 0 || !rows[len(rows)-1].Date.Equal(end) {
				return nil, fmt.Errorf("本期快照缺少正式池标的 %s", f.Code)
			}
		}
		groups = append(groups, experiment{"正式固定", current.ETFs})
		fmt.Fprint(md, "另列正式名单固定三年的敏感性对照，存在事后选池偏差，不能作为当时实际运行的业绩。\n\n")
	}
	results := map[string]*backtest.Result{}
	ds := &historicalDataSource{data: snap.Data}
	for _, prev := range []bool{true, false} {
		timing := "收盘风控"
		if prev {
			timing = "前一日风控"
		}
		for _, cost := range []float64{.0008, .0016} {
			label := fmt.Sprintf("%s · 单边 %.2f%%", timing, cost*100)
			fmt.Fprintf(md, "### %s\n\n", label)
			var base *backtest.Result
			for _, group := range groups {
				eng := backtest.NewEngine(ds)
				eng.CostPerSide = cost
				eng.Screener.Rotation.Pool = group.pool
				if group.name == "D" {
					eng.StylePoolAt = func(day time.Time) agent.RotationPool { return schedule[quarter(day)] }
				}
				r, err := eng.RunStyleReplay(ctx, start, end, "weak-ma20", prev)
				if err != nil {
					return nil, fmt.Errorf("%s %s %w", label, group.name, err)
				}
				if base == nil {
					base = r
					fmt.Fprintf(md, "%s 至 %s，%d 个交易日。同期 510300 扣费收益 %+.2f%%。\n\n", rawDate(r.StartDate), rawDate(r.EndDate), len(r.EquityCurve), 100*r.BenchmarkReturn)
					fmt.Fprint(md, "| 组 | 累计净收益 | 年化 | 最大回撤 | 恢复 | Sharpe | Calmar | 开仓 / 买入 | 胜率 | 空仓日 |\n|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
				} else if !r.StartDate.Equal(base.StartDate) || !r.EndDate.Equal(base.EndDate) || len(r.EquityCurve) != len(base.EquityCurve) {
					return nil, fmt.Errorf("%s %s 回测区间与 A 不一致", label, group.name)
				}
				opens := map[string]bool{}
				for _, t := range r.Trades {
					opens[t.BestCode+rawDate(t.EntryDate)] = true
				}
				fmt.Fprintf(md, "| %s | %+.2f%% | %.2f%% | %.2f%% | %s / %d / %d | %.3f | %.3f | %d / %d | %.2f%% | %d |\n", group.name, 100*r.TotalReturn, 100*r.AnnualReturn, 100*r.MaxDrawdown, drawdownRecovery(r), r.MaxRecoveryDays, r.UnderwaterDays, r.Sharpe, r.Calmar, len(opens), r.Entries, r.WinRate*100, r.CashDays)
				results[label+" "+group.name] = r
			}
			fmt.Fprintln(md)
		}
	}
	return results, nil
}

func drawdownRecovery(r *backtest.Result) string {
	if r.MaxDrawdown == 0 {
		return "0"
	}
	peak := 0
	for i, pt := range r.EquityCurve {
		if pt.Equity >= r.EquityCurve[peak].Equity {
			if pt.Date.After(r.MaxDrawdownDate) {
				return fmt.Sprint(i - peak)
			}
			peak = i
		}
	}
	return "未恢复"
}

func rawDate(d time.Time) string { return d.Format(time.DateOnly) }
func joinReview(items []string) string {
	if len(items) == 0 {
		return "无"
	}
	return strings.Join(items, "、")
}

// 比较同一批代码在两个实际归档中的入选状态，避免用本期数据倒推上期决策。
func comparePriorMonth(dir string, cutoff time.Time, current [][]string) (string, error) {
	prior := time.Date(cutoff.Year(), cutoff.Month(), 0, 0, 0, 0, 0, cutoff.Location())
	path := filepath.Join(filepath.Dir(dir), rawDate(prior), "candidates.csv")
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return "缺少上月末归档，需在复核结论中注明比较基线。", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) < 2 || len(rows) != len(current) || !slices.Equal(rows[0], current[0]) {
		return "上期表格格式或研究范围有变化，需人工核对。", nil
	}
	header := rows[0]
	flag := slices.Index(header, "D_preview")
	amount := slices.Index(header, "median_amount_60_CNY")
	reason := slices.Index(header, "reason")
	if min(flag, amount, reason) < 0 {
		return "", fmt.Errorf("缺少备选状态、成交额或筛选理由")
	}
	var changes []string
	for i, r := range current[1:] {
		old := rows[i+1]
		if old[0] != r[0] {
			return "上期基金清单或顺序有变化，需人工核对。", nil
		}
		if old[flag] != r[flag] {
			action := "移出"
			if r[flag] == "true" {
				action = "新增"
			}
			changes = append(changes, fmt.Sprintf("%s %s（%s → %s，成交额中位数 %s → %s 元）", action, r[0], old[reason], r[reason], old[amount], r[amount]))
		}
	}
	link := fmt.Sprintf("[%s 备选名单](../%s/latest.csv)", rawDate(prior), rawDate(prior))
	if len(changes) == 0 {
		return "与" + link + "相比，成分未变。", nil
	}
	return "相对" + link + "，" + joinReview(changes) + "。", nil
}
