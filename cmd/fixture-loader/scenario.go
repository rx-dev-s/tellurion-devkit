package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Scenario 是声明式场景文件（JSON）的根结构。
//
// 约定：字段拼写错误直接报错（DisallowUnknownFields），避免「写错键但静默不生效」。
type Scenario struct {
	SchemaVersion        int                          `json:"schema_version"`
	Scenario             string                       `json:"scenario"`
	Scope                string                       `json:"scope"`
	Anchor               string                       `json:"anchor,omitempty"`
	Market               MarketFixture                `json:"market"`
	Accounts             []AccountFixture             `json:"accounts,omitempty"`
	TurnoverBudgetDays   []TurnoverBudgetFixture      `json:"turnover_budget_days,omitempty"`
	RebalanceDecisions   []RebalanceDecisionFixture   `json:"rebalance_decisions,omitempty"`
	WFAReports           []WFAReportFixture           `json:"wfa_reports,omitempty"`
	WFAParents           []WFAParentFixture           `json:"wfa_parents,omitempty"`
	PromotionTransitions []PromotionTransitionFixture `json:"promotion_transitions,omitempty"`
	PromotionReviews     []PromotionReviewFixture     `json:"promotion_reviews,omitempty"`
	TriState             TriStateFixture              `json:"tri_state,omitempty"`
}

type MarketFixture struct {
	Calendar      []CalendarRow   `json:"calendar,omitempty"`
	CalendarRange *CalendarRange  `json:"calendar_range,omitempty"`
	Stocks        []StockRow      `json:"stocks,omitempty"`
	SectorMap     []SectorMapRow  `json:"sector_map,omitempty"`
	DailyBars     []DailyBarRow   `json:"daily_bars,omitempty"`
	IndexDaily    []IndexDailyRow `json:"index_daily,omitempty"`
}

type CalendarRow struct {
	TradeDate    string `json:"trade_date"`
	Exchange     string `json:"exchange"`
	IsTradingDay *bool  `json:"is_trading_day,omitempty"`
}

type CalendarRange struct {
	From            string `json:"from"`
	To              string `json:"to"`
	Exchange        string `json:"exchange,omitempty"`
	IncludeWeekends bool   `json:"include_weekends,omitempty"`
}

type StockRow struct {
	Symbol     string   `json:"symbol"`
	Name       string   `json:"name"`
	Exchange   string   `json:"exchange"`
	Industry   string   `json:"industry,omitempty"`
	MarketCap  *float64 `json:"market_cap,omitempty"`
	ListDate   string   `json:"list_date"`
	DelistDate string   `json:"delist_date,omitempty"`
	Status     string   `json:"status,omitempty"`
}

type SectorMapRow struct {
	Symbol     string `json:"symbol"`
	SectorCode string `json:"sector_code"`
	SectorName string `json:"sector_name"`
	VisibleAt  string `json:"visible_at"`
}

type DailyBarRow struct {
	Symbol    string  `json:"symbol"`
	TradeDate string  `json:"trade_date"`
	Open      float64 `json:"open"`
	High      float64 `json:"high"`
	Low       float64 `json:"low"`
	Close     float64 `json:"close"`
	Volume    float64 `json:"volume"`
	Turnover  float64 `json:"turnover"`
	TradeDays int     `json:"trade_days"`
	VisibleAt string  `json:"visible_at,omitempty"`
}

type IndexDailyRow struct {
	Code      string  `json:"code"`
	TradeDate string  `json:"trade_date"`
	Open      float64 `json:"open"`
	High      float64 `json:"high"`
	Low       float64 `json:"low"`
	Close     float64 `json:"close"`
	PreClose  float64 `json:"pre_close"`
	Change    float64 `json:"change"`
	PctChg    float64 `json:"pct_chg"`
	Volume    float64 `json:"volume"`
	Turnover  float64 `json:"turnover"`
	Source    string  `json:"source,omitempty"`
	AsOf      string  `json:"as_of"`
}

type AccountFixture struct {
	PaperID       string             `json:"paper_id"`
	AccountID     string             `json:"account_id,omitempty"`
	Equity        float64            `json:"equity"`
	Positions     map[string]float64 `json:"positions,omitempty"`
	PeakEquity    *float64           `json:"peak_equity,omitempty"`
	InitialEquity *float64           `json:"initial_equity,omitempty"`
	LastGapDays   *int               `json:"last_gap_days,omitempty"`
	LastDay       string             `json:"last_day"`
	UpdatedAt     string             `json:"updated_at,omitempty"`
}

type TurnoverBudgetFixture struct {
	AccountID     string  `json:"account_id"`
	TradeDate     string  `json:"trade_date"`
	Equity        float64 `json:"equity"`
	DailyFraction float64 `json:"daily_fraction"`
	OpenedBy      string  `json:"opened_by,omitempty"`
}

type OrderLegFixture struct {
	Symbol      string  `json:"symbol"`
	Side        string  `json:"side"`
	DeltaWeight float64 `json:"delta_weight"`
	ToWeight    float64 `json:"to_weight"`
}

type LegReasonFixture struct {
	Symbol string `json:"symbol"`
	Reason string `json:"reason"`
}

type RiskRejectionFixture struct {
	LegIndex int    `json:"leg_index"`
	Gate     string `json:"gate"`
	Reason   string `json:"reason"`
}

type RebalanceDecisionFixture struct {
	DecisionID          string                 `json:"decision_id,omitempty"`
	RunID               string                 `json:"run_id"`
	DefinitionHash      string                 `json:"definition_hash"`
	PolicyHash          string                 `json:"policy_hash"`
	DatasetSnapshotHash string                 `json:"dataset_snapshot_hash"`
	InfoSetHash         string                 `json:"info_set_hash"`
	FactorSetHash       string                 `json:"factor_set_hash,omitempty"`
	AsOf                string                 `json:"as_of"`
	FromPortfolioHash   string                 `json:"from_portfolio_hash"`
	TargetPortfolioHash string                 `json:"target_portfolio_hash"`
	ContentHash         string                 `json:"content_hash,omitempty"`
	Orders              []OrderLegFixture      `json:"orders,omitempty"`
	Reasons             []LegReasonFixture     `json:"reasons,omitempty"`
	Rejected            []RiskRejectionFixture `json:"rejected,omitempty"`
	EstCost             float64                `json:"est_cost"`
	EstTurnover         float64                `json:"est_turnover"`
	FailureReason       string                 `json:"failure_reason,omitempty"`
	Hypothesis          string                 `json:"hypothesis,omitempty"`
	State               string                 `json:"state,omitempty"`
	ClientOrderID       string                 `json:"client_order_id,omitempty"`
}

type WFAReportFixture struct {
	WFID           string         `json:"wf_id"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	RequestJSON    map[string]any `json:"request_json"`
	WindowConfig   map[string]any `json:"window_config"`
	Status         string         `json:"status"`
	Total          int            `json:"total"`
	Completed      int            `json:"completed"`
	Invalid        int            `json:"invalid"`
	FailedWindows  int            `json:"failed_windows"`
	ReportURI      string         `json:"report_uri,omitempty"`
	SummaryJSON    map[string]any `json:"summary_json,omitempty"`
	CreatedAt      string         `json:"created_at,omitempty"`
	CompletedAt    string         `json:"completed_at,omitempty"`
}

type WFAParentFixture struct {
	ParentJobID    string         `json:"parent_job_id"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	Kind           string         `json:"kind,omitempty"`
	PlanCanonical  string         `json:"plan_canonical"`
	PlanHash       string         `json:"plan_hash,omitempty"`
	Status         string         `json:"status"`
	Total          int            `json:"total"`
	Completed      int            `json:"completed"`
	Invalid        int            `json:"invalid"`
	Failed         int            `json:"failed"`
	SummaryJSON    map[string]any `json:"summary_json,omitempty"`
	TestWindowLock map[string]any `json:"test_window_lock,omitempty"`
	OOSStatus      string         `json:"oos_status,omitempty"`
	OOSValid       bool           `json:"oos_valid,omitempty"`
	ReportRef      string         `json:"report_ref,omitempty"`
	ReportHash     string         `json:"report_hash,omitempty"`
	CreatedAt      string         `json:"created_at,omitempty"`
	CompletedAt    string         `json:"completed_at,omitempty"`
}

type PromotionTransitionFixture struct {
	DefinitionHash string           `json:"definition_hash"`
	LadderVersion  string           `json:"ladder_version,omitempty"`
	FromStage      string           `json:"from_stage"`
	ToStage        string           `json:"to_stage"`
	Actor          string           `json:"actor"`
	Reason         string           `json:"reason"`
	EvidenceID     string           `json:"evidence_id,omitempty"`
	EvidenceHash   string           `json:"evidence_hash,omitempty"`
	EvidenceRefs   []map[string]any `json:"evidence_refs,omitempty"`
	TransitionHash string           `json:"transition_hash,omitempty"`
	DecidedAt      string           `json:"decided_at"`
	CreatedAt      string           `json:"created_at,omitempty"`
}

type PromotionReviewFixture struct {
	ReviewID           string           `json:"review_id,omitempty"`
	Chain              string           `json:"chain"`
	DefinitionHash     string           `json:"definition_hash"`
	EvidenceID         string           `json:"evidence_id,omitempty"`
	Reviewer           string           `json:"reviewer"`
	Role               string           `json:"role"`
	Decision           string           `json:"decision"`
	Reason             string           `json:"reason,omitempty"`
	ReportRef          string           `json:"report_ref,omitempty"`
	ReportHash         string           `json:"report_hash,omitempty"`
	ChallengeRefs      []map[string]any `json:"challenge_refs,omitempty"`
	ExceptionReason    string           `json:"exception_reason,omitempty"`
	ExceptionExpiresAt string           `json:"exception_expires_at,omitempty"`
	DecidedAt          string           `json:"decided_at"`
	CreatedAt          string           `json:"created_at,omitempty"`
}

type TriStateFixture struct {
	Absent       []TriStateAbsent       `json:"absent,omitempty"`
	NotEvaluated []TriStateNotEvaluated `json:"not_evaluated,omitempty"`
	Unavailable  []TriStateUnavailable  `json:"unavailable,omitempty"`
}

type TriStateAbsent struct {
	RunID string `json:"run_id"`
}

type TriStateNotEvaluated struct {
	RunID        string `json:"run_id"`
	CreatedAt    string `json:"created_at,omitempty"`
	CompletedAt  string `json:"completed_at,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

type TriStateUnavailable struct {
	RunID       string         `json:"run_id"`
	Kind        string         `json:"kind,omitempty"`
	EvidenceID  string         `json:"evidence_id,omitempty"`
	PayloadJSON map[string]any `json:"payload_json,omitempty"`
	Response    string         `json:"response_text,omitempty"`
	CreatedAt   string         `json:"created_at,omitempty"`
}

var (
	scopePattern   = regexp.MustCompile(`^[a-z0-9_]{3,40}$`)
	hex32Pattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hex64Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	allowedExch    = map[string]struct{}{"SSE": {}, "SZSE": {}, "BSE": {}}
	allowedStatus  = map[string]struct{}{"active": {}, "suspended": {}, "st": {}, "delisted": {}}
	allowedWFAStat = map[string]struct{}{"pending": {}, "running": {}, "cancelling": {}, "completed": {}, "failed": {}, "cancelled": {}}
	allowedStages  = map[string]struct{}{
		"draft": {}, "research_ready": {}, "event_validated": {}, "independently_challenged": {},
		"shadow": {}, "forward_paper": {}, "champion_candidate": {}, "frozen_champion": {},
	}
	allowedReviewRoles     = map[string]struct{}{"reviewer": {}, "approver": {}}
	allowedReviewDecisions = map[string]struct{}{"approved": {}, "rejected": {}, "challenged": {}, "incomplete": {}}
	allowedEvidenceKinds   = map[string]struct{}{
		"replay": {}, "correlation": {}, "reuse": {}, "reuse_conflict": {}, "shadow": {},
		"shadow_comparison": {}, "shadow_spec": {}, "oos": {}, "skill": {}, "batch_event_diff": {},
		"investment_validation": {}, "technical_validation": {}, "dual_run_diff": {},
		"actual_vs_expected": {}, "revalidation_trigger": {}, "model_evaluation": {}, "premarket_job": {},
	}
	allowedDecisionStates = map[string]struct{}{
		"proposed": {}, "approved": {}, "executed": {}, "rejected": {}, "abandoned": {},
	}
	allowedFailureReasons = map[string]struct{}{
		"": {}, "missing_policy": {}, "missing_definition": {}, "empty_target": {},
		"weight_sum_exceeds_one": {}, "no_price": {}, "turnover_exceeded": {}, "universe_empty": {},
	}
	allowedLegSides   = map[string]struct{}{"buy": {}, "sell": {}}
	allowedLegReasons = map[string]struct{}{
		"open": {}, "increase": {}, "reduce": {}, "close": {},
		"hold_in_band": {}, "excluded_not_in_universe": {}, "excluded_no_price": {}, "excluded_rank": {},
	}
)

func loadScenario(path string) (*Scenario, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("缺少 --file（声明式场景 JSON 文件）")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("无法读取场景文件 %q：%w", path, err)
	}
	if info.Size() > 16<<20 {
		return nil, fmt.Errorf("场景文件 %q 超过 16 MiB 上限", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("无法打开场景文件 %q：%w", path, err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var sc Scenario
	if err := dec.Decode(&sc); err != nil {
		return nil, fmt.Errorf("解析场景文件 %q 失败：%w", path, err)
	}
	if err := ensureNoTrailingJSON(dec); err != nil {
		return nil, fmt.Errorf("解析场景文件 %q 失败：%w", path, err)
	}
	return &sc, nil
}

func ensureNoTrailingJSON(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return fmt.Errorf("JSON 文件包含多余内容（只能有一个根对象）")
	}
	return nil
}

func (s *Scenario) normalizeAndValidate() error {
	if s.SchemaVersion != 1 {
		return fmt.Errorf("schema_version 必须是 1（当前 %d）", s.SchemaVersion)
	}
	s.Scenario = strings.TrimSpace(s.Scenario)
	if s.Scenario == "" {
		return fmt.Errorf("scenario 必填（场景名，用于审计与输出）")
	}
	s.Scope = strings.ToLower(strings.TrimSpace(s.Scope))
	if s.Scope == "" {
		s.Scope = defaultScope(s.Scenario)
	}
	if !scopePattern.MatchString(s.Scope) {
		return fmt.Errorf("scope %q 非法：必须是 3..40 位小写字母/数字/下划线", s.Scope)
	}
	if s.Anchor != "" {
		if _, err := parseDate("anchor", s.Anchor); err != nil {
			return err
		}
	}
	if err := s.Market.normalizeAndValidate(); err != nil {
		return fmt.Errorf("market: %w", err)
	}
	for i := range s.Accounts {
		if err := s.Accounts[i].normalizeAndValidate(); err != nil {
			return fmt.Errorf("accounts[%d]: %w", i, err)
		}
	}
	for i := range s.TurnoverBudgetDays {
		if err := s.TurnoverBudgetDays[i].normalizeAndValidate(); err != nil {
			return fmt.Errorf("turnover_budget_days[%d]: %w", i, err)
		}
	}
	for i := range s.RebalanceDecisions {
		if err := s.RebalanceDecisions[i].normalizeAndValidate(s.Scope, i); err != nil {
			return fmt.Errorf("rebalance_decisions[%d]: %w", i, err)
		}
	}
	for i := range s.WFAReports {
		if err := s.WFAReports[i].normalizeAndValidate(); err != nil {
			return fmt.Errorf("wfa_reports[%d]: %w", i, err)
		}
	}
	for i := range s.WFAParents {
		if err := s.WFAParents[i].normalizeAndValidate(s.Scope, i); err != nil {
			return fmt.Errorf("wfa_parents[%d]: %w", i, err)
		}
	}
	for i := range s.PromotionTransitions {
		if err := s.PromotionTransitions[i].normalizeAndValidate(s.Scope, i); err != nil {
			return fmt.Errorf("promotion_transitions[%d]: %w", i, err)
		}
	}
	for i := range s.PromotionReviews {
		if err := s.PromotionReviews[i].normalizeAndValidate(s.Scope, i); err != nil {
			return fmt.Errorf("promotion_reviews[%d]: %w", i, err)
		}
	}
	if err := s.TriState.normalizeAndValidate(s.Scope); err != nil {
		return fmt.Errorf("tri_state: %w", err)
	}
	return nil
}

func defaultScope(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	base := strings.Trim(b.String(), "_")
	if base == "" {
		base = "scenario"
	}
	if len(base) > 28 {
		base = base[:28]
	}
	return "v3e2e_" + base
}

func (m *MarketFixture) normalizeAndValidate() error {
	seenCalendar := make(map[string]struct{})
	seenBars := make(map[string]struct{})
	seenSector := make(map[string]struct{})
	seenIndex := make(map[string]struct{})
	seenStocks := make(map[string]struct{})

	for i := range m.Calendar {
		row := m.Calendar[i]
		if _, err := parseDate(fmt.Sprintf("calendar[%d].trade_date", i), row.TradeDate); err != nil {
			return err
		}
		if row.IsTradingDay == nil {
			v := true
			m.Calendar[i].IsTradingDay = &v
		}
		m.Calendar[i].TradeDate = normDate(row.TradeDate)
		if err := validateExchange(fmt.Sprintf("calendar[%d].exchange", i), row.Exchange, false); err != nil {
			return err
		}
		m.Calendar[i].Exchange = strings.ToUpper(strings.TrimSpace(row.Exchange))
		if _, dup := seenCalendar[m.Calendar[i].TradeDate]; dup {
			return fmt.Errorf("calendar 重复日期 %s", row.TradeDate)
		}
		seenCalendar[m.Calendar[i].TradeDate] = struct{}{}
	}
	if m.CalendarRange != nil {
		if err := m.CalendarRange.normalizeAndValidate(seenCalendar); err != nil {
			return err
		}
	}
	for i := range m.Stocks {
		row := m.Stocks[i]
		row.Symbol = strings.TrimSpace(row.Symbol)
		if row.Symbol == "" {
			return fmt.Errorf("stocks[%d].symbol 必填", i)
		}
		if _, dup := seenStocks[row.Symbol]; dup {
			return fmt.Errorf("stocks 重复 symbol %s", row.Symbol)
		}
		seenStocks[row.Symbol] = struct{}{}
		row.Name = strings.TrimSpace(row.Name)
		if row.Name == "" {
			return fmt.Errorf("stocks[%d].name 必填", i)
		}
		if err := validateExchange(fmt.Sprintf("stocks[%d].exchange", i), row.Exchange, false); err != nil {
			return err
		}
		row.Exchange = strings.ToUpper(strings.TrimSpace(row.Exchange))
		if row.MarketCap != nil && *row.MarketCap < 0 {
			return fmt.Errorf("stocks[%d].market_cap 不能为负", i)
		}
		if _, err := parseDate(fmt.Sprintf("stocks[%d].list_date", i), row.ListDate); err != nil {
			return err
		}
		row.ListDate = normDate(row.ListDate)
		if row.DelistDate != "" {
			if _, err := parseDate(fmt.Sprintf("stocks[%d].delist_date", i), row.DelistDate); err != nil {
				return err
			}
			row.DelistDate = normDate(row.DelistDate)
		}
		if row.Status == "" {
			row.Status = "active"
		}
		if _, ok := allowedStatus[row.Status]; !ok {
			return fmt.Errorf("stocks[%d].status=%q 非法（active/suspended/st/delisted）", i, row.Status)
		}
		m.Stocks[i] = row
	}
	for i := range m.SectorMap {
		row := m.SectorMap[i]
		row.Symbol, row.SectorCode, row.SectorName = strings.TrimSpace(row.Symbol), strings.TrimSpace(row.SectorCode), strings.TrimSpace(row.SectorName)
		if row.Symbol == "" || row.SectorCode == "" || row.SectorName == "" {
			return fmt.Errorf("sector_map[%d] 的 symbol/sector_code/sector_name 均必填", i)
		}
		key := row.Symbol + "|" + row.SectorCode
		if _, dup := seenSector[key]; dup {
			return fmt.Errorf("sector_map 重复键 %s", key)
		}
		seenSector[key] = struct{}{}
		if _, err := parseTime(fmt.Sprintf("sector_map[%d].visible_at", i), row.VisibleAt); err != nil {
			return fmt.Errorf("%w（PIT 列 visible_at 必填）", err)
		}
		m.SectorMap[i] = row
	}
	for i := range m.DailyBars {
		row := m.DailyBars[i]
		row.Symbol = strings.TrimSpace(row.Symbol)
		if row.Symbol == "" {
			return fmt.Errorf("daily_bars[%d].symbol 必填", i)
		}
		if _, err := parseDate(fmt.Sprintf("daily_bars[%d].trade_date", i), row.TradeDate); err != nil {
			return err
		}
		row.TradeDate = normDate(row.TradeDate)
		key := row.Symbol + "|" + row.TradeDate
		if _, dup := seenBars[key]; dup {
			return fmt.Errorf("daily_bars 重复键 %s", key)
		}
		seenBars[key] = struct{}{}
		if err := validateOHLC("daily_bars", i, row.Open, row.High, row.Low, row.Close, row.Volume, row.Turnover, row.TradeDays); err != nil {
			return err
		}
		if row.VisibleAt == "" {
			row.VisibleAt = defaultVisibleAt(row.TradeDate)
		}
		if _, err := parseTime(fmt.Sprintf("daily_bars[%d].visible_at", i), row.VisibleAt); err != nil {
			return err
		}
		m.DailyBars[i] = row
	}
	for i := range m.IndexDaily {
		row := m.IndexDaily[i]
		row.Code = strings.TrimSpace(row.Code)
		if row.Code == "" {
			return fmt.Errorf("index_daily[%d].code 必填", i)
		}
		if _, err := parseDate(fmt.Sprintf("index_daily[%d].trade_date", i), row.TradeDate); err != nil {
			return err
		}
		row.TradeDate = normDate(row.TradeDate)
		key := row.Code + "|" + row.TradeDate
		if _, dup := seenIndex[key]; dup {
			return fmt.Errorf("index_daily 重复键 %s", key)
		}
		seenIndex[key] = struct{}{}
		if err := validateOHLC("index_daily", i, row.Open, row.High, row.Low, row.Close, row.Volume, row.Turnover, 0); err != nil {
			return err
		}
		if row.Source == "" {
			row.Source = "v3e2e-fixture"
		}
		if _, err := parseTime(fmt.Sprintf("index_daily[%d].as_of", i), row.AsOf); err != nil {
			return fmt.Errorf("%w（PIT 列 as_of 必填）", err)
		}
		m.IndexDaily[i] = row
	}
	return nil
}

func (r *CalendarRange) normalizeAndValidate(seen map[string]struct{}) error {
	from, err := parseDate("calendar_range.from", r.From)
	if err != nil {
		return err
	}
	to, err := parseDate("calendar_range.to", r.To)
	if err != nil {
		return err
	}
	if to.Before(from) {
		return fmt.Errorf("calendar_range.to 早于 from")
	}
	if int(to.Sub(from).Hours()/24)+1 > 3700 {
		return fmt.Errorf("calendar_range 超过 10 年上限")
	}
	if r.Exchange == "" {
		r.Exchange = "SSE"
	}
	if err := validateExchange("calendar_range.exchange", r.Exchange, false); err != nil {
		return err
	}
	r.Exchange = strings.ToUpper(strings.TrimSpace(r.Exchange))
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if !r.IncludeWeekends && (d.Weekday() == time.Saturday || d.Weekday() == time.Sunday) {
			continue
		}
		ds := d.Format("2006-01-02")
		if _, dup := seen[ds]; dup {
			return fmt.Errorf("calendar_range 与 calendar 重复日期 %s", ds)
		}
		seen[ds] = struct{}{}
	}
	return nil
}

func (a *AccountFixture) normalizeAndValidate() error {
	a.PaperID = strings.TrimSpace(a.PaperID)
	if a.PaperID == "" {
		return fmt.Errorf("paper_id 必填（quant.paper_equity 主键）")
	}
	if a.Equity <= 0 {
		return fmt.Errorf("equity 必须 > 0（当前 %v）", a.Equity)
	}
	if a.Positions == nil {
		a.Positions = map[string]float64{}
	}
	if a.PeakEquity == nil {
		v := a.Equity
		a.PeakEquity = &v
	}
	if a.InitialEquity == nil {
		v := a.Equity
		a.InitialEquity = &v
	}
	if a.LastGapDays == nil {
		v := 0
		a.LastGapDays = &v
	}
	if _, err := parseDate("last_day", a.LastDay); err != nil {
		return err
	}
	a.LastDay = normDate(a.LastDay)
	if a.UpdatedAt == "" {
		a.UpdatedAt = defaultVisibleAt(a.LastDay)
	}
	if _, err := parseTime("updated_at", a.UpdatedAt); err != nil {
		return err
	}
	return nil
}

func (t *TurnoverBudgetFixture) normalizeAndValidate() error {
	t.AccountID = strings.TrimSpace(t.AccountID)
	if t.AccountID == "" {
		return fmt.Errorf("account_id 必填")
	}
	if _, err := parseDate("trade_date", t.TradeDate); err != nil {
		return err
	}
	t.TradeDate = normDate(t.TradeDate)
	if t.Equity < 0 {
		return fmt.Errorf("equity 不能为负")
	}
	if t.DailyFraction <= 0 || t.DailyFraction > 1 {
		return fmt.Errorf("daily_fraction 必须在 (0,1]（当前 %v）", t.DailyFraction)
	}
	if t.OpenedBy == "" {
		t.OpenedBy = "fixture-loader"
	}
	return nil
}

func (d *RebalanceDecisionFixture) normalizeAndValidate(scope string, index int) error {
	d.RunID = strings.TrimSpace(d.RunID)
	if d.RunID == "" {
		return fmt.Errorf("run_id 必填")
	}
	d.FailureReason = strings.TrimSpace(d.FailureReason)
	if _, ok := allowedFailureReasons[d.FailureReason]; !ok {
		return fmt.Errorf("failure_reason=%q 不在冻结词表", d.FailureReason)
	}
	if d.DecisionID == "" {
		d.DecisionID = deriveHex(scope, "decision", index, 32)
	}
	if !hex32Pattern.MatchString(d.DecisionID) {
		return fmt.Errorf("decision_id=%q 不是 32 位小写 hex", d.DecisionID)
	}
	if d.PolicyHash == "" {
		return fmt.Errorf("policy_hash 必填（64 位小写 hex；账本以它作为参数包版本）")
	}
	if !hex64Pattern.MatchString(d.PolicyHash) {
		return fmt.Errorf("policy_hash=%q 不是 64 位小写 hex", d.PolicyHash)
	}
	for _, h := range []struct{ name, val string }{
		{"dataset_snapshot_hash", d.DatasetSnapshotHash},
		{"info_set_hash", d.InfoSetHash},
		{"from_portfolio_hash", d.FromPortfolioHash},
		{"target_portfolio_hash", d.TargetPortfolioHash},
	} {
		if !hex64Pattern.MatchString(h.val) {
			return fmt.Errorf("%s=%q 不是 64 位小写 hex", h.name, h.val)
		}
	}
	if d.DefinitionHash != "" && !hex64Pattern.MatchString(d.DefinitionHash) {
		return fmt.Errorf("definition_hash=%q 不是 64 位小写 hex", d.DefinitionHash)
	}
	if d.FactorSetHash != "" && !hex64Pattern.MatchString(d.FactorSetHash) {
		return fmt.Errorf("factor_set_hash=%q 不是 64 位小写 hex", d.FactorSetHash)
	}
	if d.ContentHash != "" && !hex64Pattern.MatchString(d.ContentHash) {
		return fmt.Errorf("content_hash=%q 不是 64 位小写 hex", d.ContentHash)
	}
	asOf, err := parseTime("as_of", d.AsOf)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(d.AsOf, "Z") {
		return fmt.Errorf("as_of=%q 必须是 RFC3339 UTC（Z 结尾）", d.AsOf)
	}
	d.AsOf = asOf.UTC().Format(time.RFC3339)
	if d.FailureReason != "missing_definition" && !hex64Pattern.MatchString(d.DefinitionHash) {
		return fmt.Errorf("definition_hash 必填（64 位小写 hex；仅 failure_reason=missing_definition 可空）")
	}
	if d.FailureReason != "" && len(d.Orders) > 0 {
		return fmt.Errorf("failure_reason=%q 时 orders 必须为空（失败决策不得带可执行腿）", d.FailureReason)
	}
	if d.FailureReason == "" && len(d.Orders) == 0 {
		return fmt.Errorf("failure_reason 为空时 orders 不得为空")
	}
	for i, leg := range d.Orders {
		if strings.TrimSpace(leg.Symbol) == "" {
			return fmt.Errorf("orders[%d].symbol 必填", i)
		}
		if i > 0 && leg.Symbol <= d.Orders[i-1].Symbol {
			return fmt.Errorf("orders 必须按 symbol 升序且无重复（%q 不大于 %q）", leg.Symbol, d.Orders[i-1].Symbol)
		}
		if _, ok := allowedLegSides[leg.Side]; !ok {
			return fmt.Errorf("orders[%d].side=%q 非法（buy/sell）", i, leg.Side)
		}
		if leg.DeltaWeight < -1 || leg.DeltaWeight > 1 {
			return fmt.Errorf("orders[%d].delta_weight 必须在 [-1,1]", i)
		}
		if leg.ToWeight < 0 || leg.ToWeight > 1 {
			return fmt.Errorf("orders[%d].to_weight 必须在 [0,1]", i)
		}
	}
	seenReasons := map[string]struct{}{}
	for i, r := range d.Reasons {
		if strings.TrimSpace(r.Symbol) == "" {
			return fmt.Errorf("reasons[%d].symbol 必填", i)
		}
		if _, dup := seenReasons[r.Symbol]; dup {
			return fmt.Errorf("reasons 重复 symbol=%q", r.Symbol)
		}
		seenReasons[r.Symbol] = struct{}{}
		if _, ok := allowedLegReasons[r.Reason]; !ok {
			return fmt.Errorf("reasons[%d].reason=%q 不在冻结词表", i, r.Reason)
		}
	}
	for i, r := range d.Rejected {
		if r.LegIndex < 0 || r.LegIndex >= len(d.Orders) {
			return fmt.Errorf("rejected[%d].leg_index=%d 超出 orders 下标", i, r.LegIndex)
		}
		if i > 0 && r.LegIndex < d.Rejected[i-1].LegIndex {
			return fmt.Errorf("rejected 必须按 leg_index 升序")
		}
		if strings.TrimSpace(r.Gate) == "" || strings.TrimSpace(r.Reason) == "" {
			return fmt.Errorf("rejected[%d] 的 gate/reason 必填", i)
		}
	}
	if d.EstCost < 0 || d.EstTurnover < 0 {
		return fmt.Errorf("est_cost / est_turnover 不能为负")
	}
	if d.Hypothesis == "" {
		d.Hypothesis = "fixture rebalance decision for " + scope
	}
	if d.State == "" {
		d.State = "proposed"
	}
	if _, ok := allowedDecisionStates[d.State]; !ok {
		return fmt.Errorf("state=%q 非法（proposed/approved/executed/rejected/abandoned）", d.State)
	}
	return nil
}

func (w *WFAReportFixture) normalizeAndValidate() error {
	w.WFID = strings.TrimSpace(w.WFID)
	if w.WFID == "" {
		return fmt.Errorf("wf_id 必填")
	}
	if w.RequestJSON == nil {
		return fmt.Errorf("request_json 必填（JSON 对象）")
	}
	if w.WindowConfig == nil {
		return fmt.Errorf("window_config 必填（JSON 对象）")
	}
	if _, ok := allowedWFAStat[w.Status]; !ok {
		return fmt.Errorf("status=%q 非法", w.Status)
	}
	if w.Total < 0 || w.Completed < 0 || w.Invalid < 0 || w.FailedWindows < 0 {
		return fmt.Errorf("计数不能为负")
	}
	if w.CreatedAt != "" {
		if _, err := parseTime("created_at", w.CreatedAt); err != nil {
			return err
		}
	}
	if w.CompletedAt != "" {
		if _, err := parseTime("completed_at", w.CompletedAt); err != nil {
			return err
		}
	}
	return nil
}

func (w *WFAParentFixture) normalizeAndValidate(scope string, index int) error {
	w.ParentJobID = strings.TrimSpace(w.ParentJobID)
	if w.ParentJobID == "" {
		return fmt.Errorf("parent_job_id 必填")
	}
	if w.Kind == "" {
		w.Kind = "walkforward"
	}
	if w.Kind != "batch" && w.Kind != "walkforward" {
		return fmt.Errorf("kind=%q 非法（batch/walkforward）", w.Kind)
	}
	if strings.TrimSpace(w.PlanCanonical) == "" {
		return fmt.Errorf("plan_canonical 必填")
	}
	if w.PlanHash == "" {
		sum := sha256.Sum256([]byte(w.PlanCanonical))
		w.PlanHash = hex.EncodeToString(sum[:])
	} else if !hex64Pattern.MatchString(w.PlanHash) {
		return fmt.Errorf("plan_hash=%q 不是 64 位小写 hex", w.PlanHash)
	}
	if _, ok := allowedWFAStat[w.Status]; !ok {
		return fmt.Errorf("status=%q 非法", w.Status)
	}
	if w.Total < 0 || w.Completed < 0 || w.Invalid < 0 || w.Failed < 0 {
		return fmt.Errorf("计数不能为负")
	}
	if w.OOSStatus == "" {
		w.OOSStatus = "unlocked"
	}
	if w.OOSStatus != "locked" && w.OOSStatus != "unlocked" {
		return fmt.Errorf("oos_status=%q 非法（locked/unlocked）", w.OOSStatus)
	}
	if w.OOSStatus == "locked" && w.TestWindowLock == nil {
		return fmt.Errorf("oos_status=locked 时必须提供 test_window_lock")
	}
	if w.OOSValid && w.OOSStatus != "locked" {
		return fmt.Errorf("oos_valid=true 要求 oos_status=locked")
	}
	if (w.ReportRef == "") != (w.ReportHash == "") {
		return fmt.Errorf("report_ref 与 report_hash 必须成对提供")
	}
	if w.ReportHash != "" && !hex64Pattern.MatchString(w.ReportHash) {
		return fmt.Errorf("report_hash=%q 不是 64 位小写 hex", w.ReportHash)
	}
	for _, field := range []struct{ name, val string }{{"created_at", w.CreatedAt}, {"completed_at", w.CompletedAt}} {
		if field.val != "" {
			if _, err := parseTime(field.name, field.val); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *PromotionTransitionFixture) normalizeAndValidate(scope string, index int) error {
	if !hex64Pattern.MatchString(p.DefinitionHash) {
		return fmt.Errorf("definition_hash=%q 不是 64 位小写 hex", p.DefinitionHash)
	}
	if p.LadderVersion == "" {
		p.LadderVersion = "promotion-ladder/v1"
	}
	if _, ok := allowedStages[p.FromStage]; !ok {
		return fmt.Errorf("from_stage=%q 非法", p.FromStage)
	}
	if _, ok := allowedStages[p.ToStage]; !ok {
		return fmt.Errorf("to_stage=%q 非法", p.ToStage)
	}
	if p.FromStage == p.ToStage {
		return fmt.Errorf("from_stage 与 to_stage 不得相同")
	}
	if strings.TrimSpace(p.Actor) == "" || strings.TrimSpace(p.Reason) == "" {
		return fmt.Errorf("actor / reason 必填")
	}
	if p.EvidenceID == "" {
		p.EvidenceID = deriveHex(scope, "promotion_transition_evidence", index, 32)
	}
	if !hex32Pattern.MatchString(p.EvidenceID) {
		return fmt.Errorf("evidence_id=%q 不是 32 位小写 hex", p.EvidenceID)
	}
	if p.EvidenceHash == "" {
		p.EvidenceHash = deriveHex(scope, "promotion_transition_evidence_hash", index, 64)
	}
	if !hex64Pattern.MatchString(p.EvidenceHash) {
		return fmt.Errorf("evidence_hash=%q 不是 64 位小写 hex", p.EvidenceHash)
	}
	if p.TransitionHash == "" {
		p.TransitionHash = deriveHex(scope, fmt.Sprintf("transition:%s:%s:%s", p.DefinitionHash, p.FromStage, p.ToStage), index, 64)
	}
	if !hex64Pattern.MatchString(p.TransitionHash) {
		return fmt.Errorf("transition_hash=%q 不是 64 位小写 hex", p.TransitionHash)
	}
	if _, err := parseTime("decided_at", p.DecidedAt); err != nil {
		return err
	}
	if p.CreatedAt != "" {
		if _, err := parseTime("created_at", p.CreatedAt); err != nil {
			return err
		}
	}
	if p.EvidenceRefs == nil {
		p.EvidenceRefs = []map[string]any{}
	}
	return nil
}

func (p *PromotionReviewFixture) normalizeAndValidate(scope string, index int) error {
	if p.Chain != "investment" && p.Chain != "technical" {
		return fmt.Errorf("chain=%q 非法（investment/technical）", p.Chain)
	}
	if !hex64Pattern.MatchString(p.DefinitionHash) {
		return fmt.Errorf("definition_hash=%q 不是 64 位小写 hex", p.DefinitionHash)
	}
	if p.EvidenceID == "" {
		p.EvidenceID = deriveHex(scope, "promotion_review_evidence", index, 32)
	}
	if !hex32Pattern.MatchString(p.EvidenceID) {
		return fmt.Errorf("evidence_id=%q 不是 32 位小写 hex", p.EvidenceID)
	}
	if strings.TrimSpace(p.Reviewer) == "" {
		return fmt.Errorf("reviewer 必填")
	}
	if _, ok := allowedReviewRoles[p.Role]; !ok {
		return fmt.Errorf("role=%q 非法（reviewer/approver）", p.Role)
	}
	if _, ok := allowedReviewDecisions[p.Decision]; !ok {
		return fmt.Errorf("decision=%q 非法", p.Decision)
	}
	if (p.ReportRef == "") != (p.ReportHash == "") {
		return fmt.Errorf("report_ref 与 report_hash 必须成对提供")
	}
	if p.ReportHash != "" && !hex64Pattern.MatchString(p.ReportHash) {
		return fmt.Errorf("report_hash=%q 不是 64 位小写 hex", p.ReportHash)
	}
	if p.ReviewID == "" {
		p.ReviewID = deriveHex(scope, fmt.Sprintf("review:%s:%s:%s", p.DefinitionHash, p.Chain, p.Role), index, 32)
	}
	if !hex32Pattern.MatchString(p.ReviewID) {
		return fmt.Errorf("review_id=%q 不是 32 位小写 hex", p.ReviewID)
	}
	if _, err := parseTime("decided_at", p.DecidedAt); err != nil {
		return err
	}
	if p.CreatedAt != "" {
		if _, err := parseTime("created_at", p.CreatedAt); err != nil {
			return err
		}
	}
	if p.ExceptionExpiresAt != "" {
		if _, err := parseTime("exception_expires_at", p.ExceptionExpiresAt); err != nil {
			return err
		}
		if strings.TrimSpace(p.ExceptionReason) == "" {
			return fmt.Errorf("exception_expires_at 要求同时提供 exception_reason")
		}
	}
	if p.ChallengeRefs == nil {
		p.ChallengeRefs = []map[string]any{}
	}
	return nil
}

func (t *TriStateFixture) normalizeAndValidate(scope string) error {
	seen := map[string]string{}
	register := func(runID, state string) error {
		runID = strings.TrimSpace(runID)
		if runID == "" {
			return fmt.Errorf("%s 项的 run_id 必填", state)
		}
		if prev, dup := seen[runID]; dup {
			return fmt.Errorf("run_id=%q 同时出现在 %s 与 %s", runID, prev, state)
		}
		seen[runID] = state
		return nil
	}
	for i := range t.Absent {
		t.Absent[i].RunID = strings.TrimSpace(t.Absent[i].RunID)
		if err := register(t.Absent[i].RunID, "absent"); err != nil {
			return err
		}
	}
	for i := range t.NotEvaluated {
		t.NotEvaluated[i].RunID = strings.TrimSpace(t.NotEvaluated[i].RunID)
		if err := register(t.NotEvaluated[i].RunID, "not_evaluated"); err != nil {
			return err
		}
		for _, f := range []struct{ n, v string }{{"created_at", t.NotEvaluated[i].CreatedAt}, {"completed_at", t.NotEvaluated[i].CompletedAt}} {
			if f.v != "" {
				if _, err := parseTime(f.n, f.v); err != nil {
					return err
				}
			}
		}
	}
	for i := range t.Unavailable {
		u := &t.Unavailable[i]
		u.RunID = strings.TrimSpace(u.RunID)
		if err := register(u.RunID, "unavailable"); err != nil {
			return err
		}
		if u.Kind == "" {
			u.Kind = "shadow_comparison"
		}
		if _, ok := allowedEvidenceKinds[u.Kind]; !ok {
			return fmt.Errorf("unavailable[%d].kind=%q 不在 run.run_evidence 词表", i, u.Kind)
		}
		if u.EvidenceID == "" {
			u.EvidenceID = deriveHex(scope, "tri_state_evidence:"+u.RunID+":"+u.Kind, i, 32)
		}
		if !hex32Pattern.MatchString(u.EvidenceID) {
			return fmt.Errorf("unavailable[%d].evidence_id=%q 不是 32 位小写 hex", i, u.EvidenceID)
		}
		if u.PayloadJSON == nil {
			u.PayloadJSON = map[string]any{"fixture_state": "unavailable"}
		}
		if u.CreatedAt != "" {
			if _, err := parseTime("created_at", u.CreatedAt); err != nil {
				return err
			}
		}
	}
	return nil
}

func deriveHex(scope, kind string, index, n int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("tellurion-devkit.v3fixture/v1\n%s\n%s\n%d", scope, kind, index)))
	return hex.EncodeToString(sum[:])[:n]
}

func parseDate(field, value string) (time.Time, error) {
	v := strings.TrimSpace(value)
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s=%q 不是 YYYY-MM-DD 日期", field, value)
	}
	return t, nil
}

func parseTime(field, value string) (time.Time, error) {
	v := strings.TrimSpace(value)
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s=%q 不是 RFC3339 时间戳", field, value)
	}
	return t, nil
}

func normDate(value string) string { return strings.TrimSpace(value) }

func defaultVisibleAt(date string) string {
	return date + "T15:00:00+08:00"
}

func validateExchange(field, value string, allowEmpty bool) error {
	v := strings.ToUpper(strings.TrimSpace(value))
	if v == "" && allowEmpty {
		return nil
	}
	if _, ok := allowedExch[v]; !ok {
		return fmt.Errorf("%s=%q 非法（SSE/SZSE/BSE）", field, value)
	}
	return nil
}

func validateOHLC(kind string, i int, open, high, low, close, volume, turnover float64, tradeDays int) error {
	for name, v := range map[string]float64{"open": open, "high": high, "low": low, "close": close, "volume": volume, "turnover": turnover} {
		if v < 0 {
			return fmt.Errorf("%s[%d].%s 不能为负", kind, i, name)
		}
	}
	if high < low {
		return fmt.Errorf("%s[%d] high < low", kind, i)
	}
	if tradeDays < 0 {
		return fmt.Errorf("%s[%d].trade_days 不能为负", kind, i)
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
