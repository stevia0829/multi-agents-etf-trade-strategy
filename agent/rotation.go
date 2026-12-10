package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/multi-agents-etf-trade-strategy/datasource"
	"github.com/multi-agents-etf-trade-strategy/indicator"
	"github.com/multi-agents-etf-trade-strategy/types"
)

// Strategy3Pool 来源于 strategy.py 中 g.etf_pool_3，覆盖
// 黄金/白银/原油/海外指数/恒生/科技/新能源/军工/消费/医药等 60+ 标的。
// Code 使用东财风格的 6 位代码（去掉 .XSHE/.XSHG 后缀）。
var Strategy3Pool = []struct {
	Code, Name, Sector string
}{
	{"518880", "黄金ETF华安", "贵金属"},
	{"161226", "国投白银LOF", "贵金属"},
	{"501018", "南方原油LOF", "能源"},
	{"159985", "豆粕ETF华夏", "农产品"},
	{"513520", "日经ETF华夏", "海外"},
	{"513100", "纳指ETF国泰", "海外"},
	{"513300", "纳斯达克ETF华夏", "海外"},
	{"513400", "道琼斯ETF鹏华", "海外"},
	{"159529", "标普消费ETF景顺", "海外"},
	{"513030", "德国ETF华安", "海外"},
	{"159329", "沙特ETF南方", "海外"},
	{"513130", "恒生科技ETF华泰柏瑞", "港股"},
	{"513090", "香港证券ETF易方达", "港股"},
	{"513120", "港股创新药ETF广发", "港股"},
	{"159206", "卫星ETF永赢", "军工"},
	{"159218", "卫星ETF招商", "军工"},
	{"159227", "航空航天ETF华夏", "军工"},
	{"159565", "汽车零部件ETF易方达", "汽车"},
	{"562500", "机器人ETF华夏", "科技"},
	{"159819", "人工智能ETF易方达", "科技"},
	{"159363", "创业板人工智能ETF华宝", "科技"},
	{"512480", "半导体ETF国联安", "科技"},
	{"512760", "芯片ETF国泰", "科技"},
	{"515880", "通信ETF国泰", "科技"},
	{"515230", "软件ETF国泰", "科技"},
	{"515050", "通信ETF华夏", "科技"},
	{"159786", "VRETF银华", "科技"},
	{"159890", "云计算ETF招商", "科技"},
	{"516160", "新能源ETF南方", "新能源"},
	{"515790", "光伏ETF华泰柏瑞", "新能源"},
	{"159755", "电池ETF广发", "新能源"},
	{"512660", "军工ETF国泰", "军工"},
	{"159732", "消费电子ETF华夏", "科技"},
	{"159992", "创新药ETF银华", "医药"},
	{"159852", "软件ETF嘉实", "科技"},
	{"159851", "金融科技ETF华宝", "金融"},
	{"159869", "游戏ETF华夏", "传媒"},
	{"516780", "稀土ETF华泰柏瑞", "材料"},
	{"159928", "消费ETF汇添富", "消费"},
	{"512690", "酒ETF鹏华", "消费"},
	{"515170", "食品饮料ETF华夏", "消费"},
	{"512010", "医药ETF易方达", "医药"},
	{"512980", "传媒ETF广发", "传媒"},
	{"159378", "通用航空ETF永赢", "军工"},
	{"159611", "电力ETF广发", "公用"},
	{"159766", "旅游ETF富国", "消费"},
	{"515220", "煤炭ETF国泰", "能源"},
	{"159865", "养殖ETF国泰", "农产品"},
	{"562800", "稀有金属ETF嘉实", "材料"},
	{"560860", "工业有色ETF万家", "材料"},
	{"510050", "上证50ETF华夏", "宽基"},
	{"510300", "沪深300ETF华泰柏瑞", "宽基"},
	{"159922", "中证500ETF嘉实", "宽基"},
	{"159531", "中证2000ETF南方", "宽基"},
	{"159915", "创业板ETF易方达", "宽基"},
	{"588080", "科创50ETF易方达", "宽基"},
	{"588380", "科创创业ETF富国", "宽基"},
	{"160211", "国泰小盘LOF", "宽基"},
	{"512000", "券商ETF华宝", "金融"},
	{"512800", "银行ETF华宝", "金融"},
	{"510880", "红利ETF华泰柏瑞", "宽基"},
	{"511090", "30年国债ETF鹏扬", "债券"},

	// === 观察池（2026-07-16 暂停参与排名）===
	// 2024-01~2026-07 聚宽同口径 A/B：62只原池累计收益/Sharpe/MDD 均优于扩充80只。
	// 激进过热过滤下，新增标的可能触发全局过热分支并挤出正常候选；在完成上市成熟期、
	// 流动性、同指数去重和逐组增量回测前，先保留代码但不加入 Strategy3Pool。
	// {"588000", "科创50ETF华夏", "宽基"},
	// {"159949", "创业板50ETF华安", "宽基"},
	// {"560610", "A500ETF招商", "宽基"},
	// {"159338", "中证A500ETF国泰", "宽基"},
	// {"512170", "医疗ETF华宝", "医药"},
	// {"159770", "机器人ETF天弘", "科技"},
	// {"159892", "恒生医药ETF华夏", "港股"},
	// {"513880", "日经225ETF华安", "海外"},
	// {"159509", "纳指科技ETF景顺", "海外"},
	// {"515000", "科技ETF华宝", "科技"},
	// {"515650", "消费50ETF富国", "消费"},
	// {"159996", "家电ETF国泰", "消费"},
	// {"515260", "电子ETF华宝", "科技"},
	// {"515700", "新能源车ETF平安", "新能源"},
	// {"515030", "新能源车ETF华夏", "新能源"},
	// {"159792", "港股通互联网ETF富国", "港股"},
	// {"588200", "科创芯片ETF嘉实", "科技"},
	// {"588160", "科创新材料ETF南方", "材料"},
}

// RotationParams 对应 strategy.py 中的策略 3 参数。
type RotationParams struct {
	MDays int // 动量参考天数 (g.m_days, default 21)
	// MinHistoryBars 是标的进入排名前必须具备的最少日 K 数。
	// 机理：新上市 ETF 的短历史容易被上市初期高波动放大；回测设为 60 可降低事后选池偏差。
	// 实时 advice 默认 0（不改变现有候选行为），由回测引擎显式启用。
	MinHistoryBars           int
	MaxScore                 float64 // 动量过滤上限 (g.max_score, default 6)
	MinScore                 float64 // 动量过滤下限 (g.min_score, default 0)
	ScoreThresholdMultiplier float64 // 高分情形下日间增长阈值 (g.score_threshold_multiplier, default 1.1)
	TopN                     int     // 返回前 N 名

	// ── P1 学术增强（可选；默认全关，保持 P0 行为不变） ──────────────
	// EnableDualMomentum 启用双周期动量（Antonacci 2014）：要求 LongLookback 日年化 >= LongMinAnnualized。
	EnableDualMomentum bool
	LongLookback       int     // 默认 252（约 1 年）
	LongMinAnnualized  float64 // 默认 0.0（即"跑赢无风险≈0%"的简化版）

	// EnableConvexity 启用凸性调整（Daniel & Moskowitz 2016）：score := score / max(σ_n, floor)。
	EnableConvexity     bool
	ConvexityLookback   int     // 默认 21
	ConvexitySigmaFloor float64 // 防 0 除/小波动放大，默认 0.05（年化 5%）

	// ── P1 风控旁路（Regime-aware） ──────────────────────────────────
	// RegimeAwareP1 启用后，仅在 RegimeTrend ∈ {bear, risk_off} 时
	// 真正生效 P1-1 双动量过滤 + P1-2 凸性调整；
	// bull/neutral_up/neutral 时跳过，让趋势市的高 σ 赢家裸奔。
	// 设计依据：P1-2 在温和单边市与"动量加速"机制冲突（短样本 -19 pp），
	// 但其论文设计目的是防"动量崩盘"，弱市才是它该工作的场景。
	RegimeAwareP1 bool
	// RegimeTrend 由调用方（回测引擎 / 实盘 pipeline）在 Rank 之前注入，
	// 取值与 classifyRegime 一致：bull / neutral_up / neutral / bear / risk_off。
	// 空字符串视为"未知"，按"启用 P1"保守处理（避免漏过崩盘期）。
	RegimeTrend string

	// MultiWindowWindows 多窗口动量融合的窗口列表；非空时启用多窗口融合替代单一 MDays。
	// 推荐值: []int{10, 21, 40}。留空表示使用传统单一 MDays 窗口。
	// 多窗口融合按各自 R² 加权：高 R²（强线性趋势）的窗口获得更大权重，
	// 低 R²（震荡）的窗口被降权或排除，从而在不同行情节奏下都能命中有效信号。
	MultiWindowWindows []int

	// MustIncludeCodes 强制保留进结果列表的 ETF 代码（典型用法：当前持仓）。
	// 它不会改变评分逻辑、不会插队、不会让标的"绕过"MinScore / 过热过滤，
	// 仅在 TopN 截断时给这些标的一个豁免位：若分数本就在 TopN 内则不影响，
	// 若分数被截断到 TopN 外，则按客观分数追加在结果末尾。
	// 设计目的：advice 模式下让用户能在同一份候选里直接看到持仓的客观动量分，
	// 自行判断"主信号没推荐我，但持仓动量是不是确实差到要切"。
	// 仅对 advice 生效；回测引擎不传该字段，回测行为完全不变。
	MustIncludeCodes []string
}

// setMomentumStyle 仅切换今昨两次评分的回看窗口。弱市领涨轮换时兼顾短中期趋势，
// 震荡反弹时可能滞后。切回单周期时清除上次排名使用的窗口。
func (p *RotationParams) setMomentumStyle(style string) {
	p.MultiWindowWindows = nil
	if style == "multi" {
		p.MultiWindowWindows = []int{10, 21, 40}
	}
}

func DefaultRotationParams() RotationParams {
	return RotationParams{
		MDays:                    21,
		MaxScore:                 6,
		MinScore:                 0, // 对齐聚宽 g.min_score=0：负分动量直接出局
		ScoreThresholdMultiplier: 1.1,
		TopN:                     5,

		// P1 默认全关：保持 P0 主流程行为，由调用方/回测变体显式启用
		EnableDualMomentum:  false,
		LongLookback:        252,
		LongMinAnnualized:   0.0,
		EnableConvexity:     false,
		ConvexityLookback:   21,
		ConvexitySigmaFloor: 0.05,

		// 默认开启 Regime-aware：P1 仅在 bear/risk_off 时生效；
		// 调用方若关闭此开关，则恢复"全局启用 P1"的旧行为（与首版 v3p1 相同）。
		RegimeAwareP1: true,
		RegimeTrend:   "",
	}
}

// RotationCandidate 记录单个 ETF 的轮动评分快照。
type RotationCandidate struct {
	ETF        types.ETF
	Score      float64 // strategy_3 score (= annualized * R²)
	Annualized float64 // 年化收益率
	R2         float64 // 加权 R²
	PrevScore  float64 // T-1 日的 score（用于阈值过滤）
	HasPrev    bool    // 是否真的拿到了 T-1 score；区分"PrevScore 为负"与"无数据"
	Klines     []types.KLine
}

// RotationAction 把策略 3 中"是否继续持仓 / 是否轮动"的语义抽象成
// 与本地持仓状态无关的纯函数信号，由用户拿着这个信号去和自己的实盘比对：
//
//	StrongBuy  - 动量加速向上：score_T ≥ score_{T-1} × 1.1，鼓励新建仓
//	Buy        - 动量温和向上：score_T > score_{T-1}，可建仓 / 持有
//	HoldOnly   - 动量减速：score_T ≤ score_{T-1}，已持仓可继续，但不建议新建仓
//	Avoid      - 趋势失效：score < 0 或 R² 极低，建议清仓 / 不入场
type RotationAction string

const (
	ActionStrongBuy RotationAction = "strong_buy"
	ActionBuy       RotationAction = "buy"
	ActionHoldOnly  RotationAction = "hold_only"
	ActionAvoid     RotationAction = "avoid"
)

// Action 返回该候选标的对应的"持仓动作语义"。
// 该函数完全无状态：不依赖任何本地持仓信息，
// 仅基于 T 日 / T-1 日的策略 3 score 与 R² 判断。
func (c RotationCandidate) Action() RotationAction {
	if c.Score < 0 || c.R2 < 0.3 {
		return ActionAvoid
	}
	if c.HasPrev {
		// 负分反转：T-1 ≤ 0、T 由负转正，视为新出现的买入信号
		if c.PrevScore <= 0 && c.Score > 0 {
			return ActionBuy
		}
		if c.PrevScore > 0 {
			if c.Score >= c.PrevScore*1.1 {
				return ActionStrongBuy
			}
			if c.Score > c.PrevScore {
				return ActionBuy
			}
			return ActionHoldOnly
		}
	}
	// 没有 T-1 数据时，视分数高低给保守判断
	if c.Score >= 0.3 {
		return ActionBuy
	}
	return ActionHoldOnly
}

// ActionLabel 返回中文人类可读标签，便于 markdown / CLI 展示。
func (a RotationAction) Label() string {
	switch a {
	case ActionStrongBuy:
		return "强烈买入（动量加速）"
	case ActionBuy:
		return "买入（动量向上）"
	case ActionHoldOnly:
		return "观望（动量减速，已持仓可继续）"
	case ActionAvoid:
		return "回避（趋势失效）"
	}
	return string(a)
}

// BuildHoldAdvice 把"用户当前持仓"与本次合并后的候选列表（已含持仓豁免位）做对照，返回持仓建议。
// 当 currentHold 为空字符串时返回 nil，调用方据此跳过对应章节。
// 完全无状态：currentHold 仅本次会话内使用，不做任何持久化。
func BuildHoldAdvice(currentHold string, top []types.ScoredETF, final ...*types.FinalDecision) *types.HoldAdvice {
	if currentHold == "" || len(top) == 0 {
		return nil
	}
	best := top[0]
	if len(final) > 0 && final[0] != nil && final[0].TargetETF.ETF.Code != "" {
		best = final[0].TargetETF
	}
	advice := &types.HoldAdvice{
		CurrentHold: currentHold,
		BestCode:    best.ETF.Code,
		BestName:    best.ETF.Name,
	}
	for i, e := range top {
		if e.ETF.Code == currentHold {
			// HitTop 维持原语义：是否进入"原 Top5 主名次"内（含豁免追加位也算 hit）。
			advice.HitTop = true
			advice.Rank = i + 1
			advice.HitName = e.ETF.Name
			advice.Action = e.Action
			advice.ActionDesc = e.ActionDesc
			break
		}
	}
	advice.Suggestion = composeHoldSuggestion(advice, best)
	if len(final) > 0 {
		*advice = GuardHoldAdvice(*advice, final[0])
	}
	return advice
}

// BuildHoldAdvices 在 advice 模式下为多只持仓批量生成持仓对照建议。
// 返回顺序与 currentHolds 一致；空持仓 / 无候选时返回 nil。
func BuildHoldAdvices(currentHolds []string, top []types.ScoredETF, final ...*types.FinalDecision) []types.HoldAdvice {
	if len(currentHolds) == 0 || len(top) == 0 {
		return nil
	}
	out := make([]types.HoldAdvice, 0, len(currentHolds))
	for _, code := range currentHolds {
		code = strings.TrimSpace(code)
		if code == "" {
			continue
		}
		if a := BuildHoldAdvice(code, top, final...); a != nil {
			out = append(out, *a)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// GuardHoldAdvice 保留动量排名事实，但执行建议必须服从最终风险过滤。
// 缺少最终决策时仅保留原动量对照，不推断宏观状态。
func GuardHoldAdvice(a types.HoldAdvice, final *types.FinalDecision, quant ...*types.StyleSignal) types.HoldAdvice {
	if len(quant) > 0 && quant[0] != nil && final != nil {
		q := quant[0]
		a.BestCode, a.BestName = q.Target, q.Name
		for _, r := range final.HoldReviews {
			if r.ETFCode == a.CurrentHold {
				a.Action, a.ActionDesc, a.Suggestion = r.Action, r.ActionDesc, r.ActionDesc+"。"+r.Rationale
				return a
			}
		}
		a.Action, a.ActionDesc, a.Suggestion = "observe", "观察", q.Reason+"。持仓评审缺失，暂停加仓。"
		return a
	}
	if final == nil {
		return a
	}
	switch final.Recommendation {
	case "buy", "strong_buy":
		if final.PositionCap > 0 && final.PositionCap < 1 && a.HitTop && a.Action == string(ActionStrongBuy) {
			a.Suggestion = fmt.Sprintf("当前持仓命中第%d名，动量加速，可继续持有。加仓须由该标的自身风控和最终精选确认，全部精选合计上限%.0f%%。", a.Rank, final.PositionCap*100)
		}
	case "avoid":
		a.Suggestion = "最终风险过滤为 avoid：暂停新开仓和轮动买入。当前持仓需结合自身趋势、数据完整性及仓位规则复核，不能仅凭未进Top5决定卖出。"
	case "hold":
		a.Suggestion = "最终建议为 hold：持有观察，不加仓，也不执行向目标标的的轮动买入；持仓是否退出需结合独立趋势证据。"
	}
	return a
}

func composeHoldSuggestion(a *types.HoldAdvice, best types.ScoredETF) string {
	if !a.HitTop {
		return fmt.Sprintf("当前持仓 %s 未进入 Top5，建议轮动至 %s(%s)。",
			a.CurrentHold, best.ETF.Name, best.ETF.Code)
	}
	switch RotationAction(a.Action) {
	case ActionStrongBuy:
		return fmt.Sprintf("当前持仓命中 Top%d 且动量加速，建议继续持有，可适度加仓。", a.Rank)
	case ActionBuy:
		return fmt.Sprintf("当前持仓命中 Top%d 且动量向上，建议继续持有。", a.Rank)
	case ActionHoldOnly:
		return fmt.Sprintf("当前持仓命中 Top%d 但动量已减速，建议持有观察，不再加仓。", a.Rank)
	case ActionAvoid:
		return fmt.Sprintf("当前持仓命中 Top%d 但趋势失效，建议轮动至 %s(%s)。",
			a.Rank, best.ETF.Name, best.ETF.Code)
	}
	return fmt.Sprintf("当前持仓命中 Top%d，参考动作：%s。", a.Rank, a.ActionDesc)
}

// RotationAgent 实现 strategy.py 中 get_etf_rank 的核心算法。
type RotationAgent struct {
	DS     datasource.ETFDataSource
	Params RotationParams
	// AsOf 指定基准日期；为零值时取当天最新行情。
	AsOf time.Time
}

func NewRotationAgent(ds datasource.ETFDataSource) *RotationAgent {
	return &RotationAgent{DS: ds, Params: DefaultRotationParams()}
}

// Rank 拉取 etf_pool_3 中每只标的最近 m_days+1 天 K 线，
// 计算 T 日 + T-1 日 score，按 strategy_3 规则过滤后排序返回。
//
// 过滤规则（严格复刻聚宽原版 strategy.py）：
//   - 无 score > max_score 时：保留 min_score <= score <= max_score；
//   - 存在 score > max_score 时：若有过热标的满足
//     score_T >= score_{T-1} * score_threshold_multiplier，则只在这些过热加速标的中排名；
//   - 若没有过热标的通过加速闸门，则回退到正常分数区间。
func (a *RotationAgent) Rank(ctx context.Context) ([]RotationCandidate, error) {
	p := a.Params
	if p.MDays <= 1 {
		p = DefaultRotationParams()
	}

	candidates := make([]RotationCandidate, 0, len(Strategy3Pool))
	hasOverMax := false

	// ── P1 Regime-aware 闸门 ────────────────────────────────────────
	// 只有在 RegimeAwareP1=true 且当前 trend ∈ {bear, risk_off, ""(未知)} 时，
	// 才真正应用 P1-1 双动量过滤 + P1-2 凸性调整；
	// trend 已知是 bull/neutral_up/neutral 时跳过，让趋势市的高 σ 赢家裸奔。
	p1Active := !p.RegimeAwareP1 // 关闭闸门时恢复"全局启用"
	if p.RegimeAwareP1 {
		switch p.RegimeTrend {
		case "bear", "risk_off", "":
			p1Active = true
		default:
			p1Active = false
		}
	}
	useDualMomentum := p.EnableDualMomentum && p1Active
	useConvexity := p.EnableConvexity && p1Active

	// 过热门槛 MaxScore 与 useConvexity 联动：
	//   - useConvexity=true 时 score 量纲被 σ 放大约 5~20 倍，必须放宽 MaxScore（否则全员"过热"卡死）；
	//   - useConvexity=false 时回到原 P0 量纲（典型 score ∈ [0, 8]），保留 MaxScore=6 的过热判定。
	// 这样 v3p1 在 bull/neutral 时与 v3 完全等价，避免 v3p1 短样本被无差别放宽 MaxScore 拖累。
	maxScore := p.MaxScore
	if useConvexity && maxScore < 30 {
		maxScore = 30
	}

	// 数据需求：默认 m+1；若开启双动量需要 LongLookback+1
	need := p.MDays + 1
	if p.MinHistoryBars > need {
		need = p.MinHistoryBars
	}
	if useDualMomentum && p.LongLookback+1 > need {
		need = p.LongLookback + 1
	}
	if useConvexity && p.ConvexityLookback+2 > need {
		need = p.ConvexityLookback + 2
	}
	// 多窗口融合：数据需求取 max(windows)+1
	minWindow := p.MDays
	for _, w := range p.MultiWindowWindows {
		if w+1 > need {
			need = w + 1
		}
		if w > minWindow {
			minWindow = w
		}
	}

	for _, e := range Strategy3Pool {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		klines, err := a.DS.GetKLineAsOf(e.Code, need, a.AsOf)
		if err != nil || len(klines) < minWindow || (p.MinHistoryBars > 0 && len(klines) < p.MinHistoryBars) {
			continue
		}

		// T 日 score = 用最后 mDays 根 K 线（或多窗口融合）
		var score, ann, r2 float64
		if len(p.MultiWindowWindows) > 0 {
			score, ann, r2 = indicator.MultiWindowMomentumScore(klines, p.MultiWindowWindows)
		} else {
			score, ann, r2 = indicator.MomentumScore(klines, p.MDays)
		}

		// T-1 日 score = 去掉最后一根
		var prev float64
		hasPrev := false
		if len(klines) > minWindow {
			if len(p.MultiWindowWindows) > 0 {
				prev, _, _ = indicator.MultiWindowMomentumScore(klines[:len(klines)-1], p.MultiWindowWindows)
			} else {
				prev, _, _ = indicator.MomentumScore(klines[:len(klines)-1], p.MDays)
			}
			hasPrev = true
		}

		// ── P1-1 双周期动量过滤（Antonacci 2014）─────────────────────
		// 252 日年化 < 阈值 → 视为长期下跌趋势，直接出局
		if useDualMomentum {
			lb := p.LongLookback
			if lb <= 0 {
				lb = 252
			}
			if len(klines) >= lb {
				longAnn := indicator.AnnualizedReturnN(klines, lb)
				if longAnn < p.LongMinAnnualized {
					continue
				}
			}
		}

		// ── P1-2 凸性调整（Daniel & Moskowitz 2016）──────────────────
		// score := score / max(σ_n, floor)；T 与 T-1 都做，保证 1.1 倍门槛口径一致
		if useConvexity {
			lb := p.ConvexityLookback
			if lb <= 0 {
				lb = 21
			}
			floor := p.ConvexitySigmaFloor
			if floor <= 0 {
				floor = 0.05
			}
			sig := indicator.VolatilityN(klines, lb)
			if sig < floor {
				sig = floor
			}
			score /= sig
			if hasPrev && len(klines) > 1 {
				sigPrev := indicator.VolatilityN(klines[:len(klines)-1], lb)
				if sigPrev < floor {
					sigPrev = floor
				}
				prev /= sigPrev
			}
		}

		etf := types.ETF{
			Code: e.Code, Name: e.Name, Sector: e.Sector,
			Price:   klines[len(klines)-1].Close,
			History: klines,
		}

		c := RotationCandidate{
			ETF:        etf,
			Score:      score,
			Annualized: ann,
			R2:         r2,
			PrevScore:  prev,
			HasPrev:    hasPrev,
			Klines:     klines,
		}
		if score > maxScore {
			hasOverMax = true
		}
		candidates = append(candidates, c)
	}

	filtered := filterRotationCandidates(candidates, p.MinScore, maxScore, p.ScoreThresholdMultiplier, hasOverMax)

	// 3) 按 score 降序
	sort.SliceStable(filtered, func(i, j int) bool {
		return filtered[i].Score > filtered[j].Score
	})

	// 4) TopN 截断 + 持仓豁免：
	//    - 默认行为：截到前 TopN 名；
	//    - 若 MustIncludeCodes 非空（advice 持仓注入），先记录每只持仓在 filtered 中的命中位置；
	//    - 若持仓本就在 TopN 内：不额外处理；
	//    - 若持仓在 TopN 外但通过了 MinScore + 过热闸门：按客观分数追加在结果末尾，
	//      不插队、不抬分、不绕过过滤；
	//    - 持仓未通过过滤（已被剔除）则忽略，避免污染候选。
	if p.TopN > 0 && len(filtered) > p.TopN {
		head := filtered[:p.TopN]
		tail := filtered[p.TopN:]
		if len(p.MustIncludeCodes) > 0 {
			must := make(map[string]struct{}, len(p.MustIncludeCodes))
			for _, c := range p.MustIncludeCodes {
				if c = strings.TrimSpace(c); c != "" {
					must[c] = struct{}{}
				}
			}
			// 已在 head 中的持仓不重复追加
			for _, c := range head {
				delete(must, c.ETF.Code)
			}
			// 在 tail 里按原始客观分数顺序挑出持仓追加
			for _, c := range tail {
				if _, ok := must[c.ETF.Code]; ok {
					head = append(head, c)
					delete(must, c.ETF.Code)
				}
			}
		}
		filtered = head
	}
	return filtered, nil
}

// filterRotationCandidates 严格复刻聚宽原版的激进过热过滤。
// 一旦有 score>maxScore 且通过日间加速闸门的标的，就只保留这些过热赢家；
// 正常分数候选仅在没有过热赢家通过时作为回退，因而会提高趋势行情的集中度与回撤风险。
func filterRotationCandidates(candidates []RotationCandidate, minScore, maxScore, multiplier float64, hasOverMax bool) []RotationCandidate {
	normal := make([]RotationCandidate, 0, len(candidates))
	for _, c := range candidates {
		if c.Score >= minScore && c.Score <= maxScore {
			normal = append(normal, c)
		}
	}
	if !hasOverMax || multiplier <= 0 {
		return normal
	}

	hot := make([]RotationCandidate, 0, len(candidates))
	for _, c := range candidates {
		if c.Score <= maxScore {
			continue
		}
		// 聚宽原版在拿不到 T-1 分数时直接放行；有 T-1 时只比较 1.1 倍，
		// 不额外要求 PrevScore>0。
		if !c.HasPrev || c.Score >= c.PrevScore*multiplier {
			hot = append(hot, c)
		}
	}
	if len(hot) > 0 {
		return hot
	}
	return normal
}

// BuildReason 返回轮动入选的人话理由，用于 ScoredETF.Reason 展示。
func (c RotationCandidate) BuildReason() string {
	parts := []string{}
	if c.Annualized > 0 {
		parts = append(parts, "年化动量正向")
	} else {
		parts = append(parts, "动量为负但满足过滤区间")
	}
	if c.R2 >= 0.7 {
		parts = append(parts, "趋势线性强（R²≥0.7）")
	} else if c.R2 >= 0.4 {
		parts = append(parts, "趋势线性中等")
	} else {
		parts = append(parts, "趋势线性弱")
	}
	if c.PrevScore > 0 && c.Score > c.PrevScore {
		parts = append(parts, "动量较前日继续走强")
	}
	return strings.Join(parts, "；")
}
