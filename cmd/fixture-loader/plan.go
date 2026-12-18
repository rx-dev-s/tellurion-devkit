package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type opKind string

const (
	opInsert      opKind = "insert"
	opDelete      opKind = "delete"
	actionApply          = "apply"
	actionCleanup        = "cleanup"
)

// Op 是一条确定的写库语句；dry-run 只打印计划，不连接数据库。
type Op struct {
	Table string
	Kind  opKind
	SQL   string
	Args  []any
}

// Plan 是一次 apply / cleanup 的完整语句序列。
type Plan struct {
	Scenario string
	Scope    string
	Action   string
	Ops      []Op
	Exports  map[string]string
}

func BuildPlan(sc *Scenario, action string) (*Plan, error) {
	if action != actionApply && action != actionCleanup {
		return nil, fmt.Errorf("未知动作 %q（只允许 apply / cleanup）", action)
	}
	if err := sc.normalizeAndValidate(); err != nil {
		return nil, err
	}
	p := &Plan{
		Scenario: sc.Scenario,
		Scope:    sc.Scope,
		Action:   action,
		Exports:  map[string]string{},
	}
	if action == actionApply {
		p.buildApply(sc)
	} else {
		p.buildCleanup(sc)
	}
	return p, nil
}

func (p *Plan) add(table string, kind opKind, sql string, args ...any) {
	p.Ops = append(p.Ops, Op{Table: table, Kind: kind, SQL: sql, Args: args})
}

func (p *Plan) buildApply(sc *Scenario) {
	// ── market.* ─────────────────────────────────────────────────────────────
	for _, row := range sc.Market.Calendar {
		p.add("market.trading_calendar", opInsert,
			`INSERT INTO market.trading_calendar (trade_date, exchange, is_trading_day)
			 VALUES ($1::date, $2, $3)
			 ON CONFLICT (trade_date) DO NOTHING`,
			row.TradeDate, row.Exchange, *row.IsTradingDay)
	}
	if sc.Market.CalendarRange != nil {
		dates, _ := calendarDates(sc.Market.CalendarRange)
		for _, d := range dates {
			p.add("market.trading_calendar", opInsert,
				`INSERT INTO market.trading_calendar (trade_date, exchange, is_trading_day)
				 VALUES ($1::date, $2, TRUE)
				 ON CONFLICT (trade_date) DO NOTHING`,
				d, sc.Market.CalendarRange.Exchange)
		}
	}
	for _, row := range sc.Market.Stocks {
		var marketCap any
		if row.MarketCap != nil {
			marketCap = *row.MarketCap
		}
		var delist any
		if row.DelistDate != "" {
			delist = row.DelistDate
		}
		p.add("market.stocks", opInsert,
			`INSERT INTO market.stocks (symbol, name, exchange, industry, market_cap, list_date, delist_date, status)
			 VALUES ($1, $2, $3, $4, $5, $6::date, $7::date, $8)
			 ON CONFLICT (symbol) DO NOTHING`,
			row.Symbol, row.Name, row.Exchange, row.Industry, marketCap, row.ListDate, delist, row.Status)
	}
	for _, row := range sc.Market.SectorMap {
		visibleAt, _ := parseTime("visible_at", row.VisibleAt)
		p.add("market.stock_sector_map", opInsert,
			`INSERT INTO market.stock_sector_map (symbol, sector_code, sector_name, visible_at)
			 VALUES ($1, $2, $3, $4)
			 ON CONFLICT (symbol, sector_code) DO UPDATE
			 SET sector_name = EXCLUDED.sector_name, visible_at = EXCLUDED.visible_at`,
			row.Symbol, row.SectorCode, row.SectorName, visibleAt)
	}
	for _, row := range sc.Market.DailyBars {
		visibleAt, _ := parseTime("visible_at", row.VisibleAt)
		p.add("market.ohlcv_daily_qfq", opInsert,
			`INSERT INTO market.ohlcv_daily_qfq
			   (symbol, trade_date, open, high, low, close, volume, turnover, trade_days, visible_at)
			 VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, $9, $10)
			 ON CONFLICT (symbol, trade_date) DO UPDATE
			 SET open = EXCLUDED.open, high = EXCLUDED.high, low = EXCLUDED.low, close = EXCLUDED.close,
			     volume = EXCLUDED.volume, turnover = EXCLUDED.turnover, trade_days = EXCLUDED.trade_days,
			     visible_at = EXCLUDED.visible_at`,
			row.Symbol, row.TradeDate, row.Open, row.High, row.Low, row.Close, row.Volume, row.Turnover, row.TradeDays, visibleAt)
	}
	for _, row := range sc.Market.IndexDaily {
		asOf, _ := parseTime("as_of", row.AsOf)
		p.add("market.index_daily", opInsert,
			`INSERT INTO market.index_daily
			   (code, trade_date, open, high, low, close, pre_close, change, pct_chg, volume, turnover, source, as_of)
			 VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			 ON CONFLICT (code, trade_date) DO UPDATE
			 SET open = EXCLUDED.open, high = EXCLUDED.high, low = EXCLUDED.low, close = EXCLUDED.close,
			     pre_close = EXCLUDED.pre_close, change = EXCLUDED.change, pct_chg = EXCLUDED.pct_chg,
			     volume = EXCLUDED.volume, turnover = EXCLUDED.turnover, source = EXCLUDED.source, as_of = EXCLUDED.as_of`,
			row.Code, row.TradeDate, row.Open, row.High, row.Low, row.Close, row.PreClose, row.Change, row.PctChg,
			row.Volume, row.Turnover, row.Source, asOf)
	}

	// ── 账户与持仓（quant.paper_equity 的 positions 信封）─────────────────────
	for i, acct := range sc.Accounts {
		if i == 0 {
			p.Exports["PAPER_ID"] = acct.PaperID
			if acct.AccountID != "" {
				p.Exports["ACCOUNT_ID"] = acct.AccountID
			}
		}
		envelope := map[string]any{
			"positions":      acct.Positions,
			"peak_equity":    *acct.PeakEquity,
			"last_gap_days":  *acct.LastGapDays,
			"initial_equity": *acct.InitialEquity,
		}
		envJSON, _ := json.Marshal(envelope)
		updatedAt, _ := parseTime("updated_at", acct.UpdatedAt)
		p.add("quant.paper_equity", opInsert,
			`INSERT INTO quant.paper_equity (paper_id, equity, positions, last_day, updated_at)
			 VALUES ($1, $2, $3::jsonb, $4::date, $5)
			 ON CONFLICT (paper_id) DO UPDATE
			 SET equity = EXCLUDED.equity, positions = EXCLUDED.positions,
			     last_day = EXCLUDED.last_day, updated_at = EXCLUDED.updated_at`,
			acct.PaperID, acct.Equity, string(envJSON), acct.LastDay, updatedAt)
	}
	for _, tb := range sc.TurnoverBudgetDays {
		p.add("quant.turnover_budget_days", opInsert,
			`INSERT INTO quant.turnover_budget_days (account_id, trade_date, equity, daily_fraction, opened_by)
			 VALUES ($1, $2::date, $3, $4, $5)
			 ON CONFLICT (account_id, trade_date) DO NOTHING`,
			tb.AccountID, tb.TradeDate, tb.Equity, tb.DailyFraction, tb.OpenedBy)
	}

	// ── RebalanceDecision → quant.decision_ledger ─────────────────────────────
	for i, d := range sc.RebalanceDecisions {
		if i == 0 {
			p.Exports["DECISION_ID"] = d.DecisionID
			p.Exports["RUN_ID"] = d.RunID
			if d.ClientOrderID != "" {
				p.Exports["CLIENT_ORDER_ID"] = d.ClientOrderID
			}
			if len(d.Orders) > 0 {
				p.Exports["SYMBOL"] = d.Orders[0].Symbol
			}
		}
		asOf, _ := parseTime("as_of", d.AsOf)
		effective := map[string]any{
			"run_id":                d.RunID,
			"definition_hash":       d.DefinitionHash,
			"policy_hash":           d.PolicyHash,
			"dataset_snapshot_hash": d.DatasetSnapshotHash,
			"info_set_hash":         d.InfoSetHash,
			"from_portfolio_hash":   d.FromPortfolioHash,
			"target_portfolio_hash": d.TargetPortfolioHash,
			"content_hash":          d.ContentHash,
			"failure_reason":        d.FailureReason,
			"est_cost":              d.EstCost,
			"est_turnover":          d.EstTurnover,
			"order_count":           len(d.Orders),
		}
		effectiveJSON, _ := json.Marshal(effective)
		refs := []map[string]any{{
			"source":       "portfolio.snapshot",
			"key":          d.RunID,
			"as_of":        d.AsOf,
			"content_hash": d.TargetPortfolioHash,
		}}
		refsJSON, _ := json.Marshal(refs)
		rationale := fmt.Sprintf("run=%s definition_hash=%s content_hash=%s failure_reason=%q",
			d.RunID, d.DefinitionHash, d.ContentHash, d.FailureReason)
		p.add("quant.decision_ledger", opInsert,
			`INSERT INTO quant.decision_ledger
			   (decision_id, created_at, as_of, actor, dataset_snapshot_hash, factor_set_hash, info_set_hash,
			    hypothesis, rationale, param_package_id, param_package_version, effective_params, evidence_refs, state)
			 VALUES ($1, $2, $3, 'portfolio/rebalance', $4, $5, $6, $7, $8, 'portfolio/rebalance', $9, $10::jsonb, $11::jsonb, $12)
			 ON CONFLICT (decision_id) DO NOTHING`,
			d.DecisionID, asOf, asOf, d.DatasetSnapshotHash, d.FactorSetHash, d.InfoSetHash,
			d.Hypothesis, rationale, d.PolicyHash, string(effectiveJSON), string(refsJSON), d.State)
	}

	// ── WFA ──────────────────────────────────────────────────────────────────
	for i, w := range sc.WFAReports {
		if i == 0 {
			p.Exports["WF_ID"] = w.WFID
		}
		reqJSON, _ := json.Marshal(w.RequestJSON)
		winJSON, _ := json.Marshal(w.WindowConfig)
		var summary any
		if w.SummaryJSON != nil {
			b, _ := json.Marshal(w.SummaryJSON)
			summary = string(b)
		}
		createdAt := optionalTime(w.CreatedAt)
		completedAt := optionalTime(w.CompletedAt)
		p.add("run.walk_forward_reports", opInsert,
			`INSERT INTO run.walk_forward_reports
			   (wf_id, idempotency_key, request_json, window_config, status, total, completed, invalid,
			    failed_windows, report_uri, summary_json, created_at, completed_at)
			 VALUES ($1, $2, $3::jsonb, $4::jsonb, $5, $6, $7, $8, $9, $10, $11::jsonb,
			         COALESCE($12::timestamptz, now()), COALESCE($13::timestamptz, now()))
			 ON CONFLICT (wf_id) DO NOTHING`,
			w.WFID, nullableString(w.IdempotencyKey), string(reqJSON), string(winJSON), w.Status,
			w.Total, w.Completed, w.Invalid, w.FailedWindows, nullableString(w.ReportURI), summary,
			createdAt, completedAt)
	}
	for i, w := range sc.WFAParents {
		if i == 0 {
			p.Exports["PARENT_JOB_ID"] = w.ParentJobID
		}
		var summary any
		if w.SummaryJSON != nil {
			b, _ := json.Marshal(w.SummaryJSON)
			summary = string(b)
		}
		var lock any
		if w.TestWindowLock != nil {
			b, _ := json.Marshal(w.TestWindowLock)
			lock = string(b)
		}
		createdAt := optionalTime(w.CreatedAt)
		completedAt := optionalTime(w.CompletedAt)
		p.add("run.parent_jobs", opInsert,
			`INSERT INTO run.parent_jobs
			   (parent_job_id, idempotency_key, kind, plan_canonical, plan_hash, status, total, completed,
			    invalid, failed, summary_json, test_window_lock, oos_status, oos_valid, report_ref, report_hash,
			    created_at, completed_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12::jsonb, $13, $14, $15, $16,
			         COALESCE($17::timestamptz, now()), COALESCE($18::timestamptz, now()))
			 ON CONFLICT (parent_job_id) DO NOTHING`,
			w.ParentJobID, nullableString(w.IdempotencyKey), w.Kind, w.PlanCanonical, w.PlanHash,
			w.Status, w.Total, w.Completed, w.Invalid, w.Failed, summary, lock, w.OOSStatus, w.OOSValid,
			nullableString(w.ReportRef), nullableString(w.ReportHash), createdAt, completedAt)
	}

	// ── tri_state：absent / not_evaluated / unavailable ──────────────────────
	defaultTS, _ := parseTime("anchor", fixtureTimestamp(sc))
	if len(sc.TriState.Absent) > 0 {
		p.Exports["ABSENT_RUN_ID"] = sc.TriState.Absent[0].RunID
	}
	for _, a := range sc.TriState.Absent {
		p.add("run.run_evidence", opDelete, `DELETE FROM run.run_evidence WHERE run_id = $1`, a.RunID)
		p.add("run.backtest_jobs", opDelete, `DELETE FROM run.backtest_jobs WHERE id = $1`, a.RunID)
	}
	if len(sc.TriState.NotEvaluated) > 0 {
		p.Exports["NOT_EVALUATED_RUN_ID"] = sc.TriState.NotEvaluated[0].RunID
	}
	for _, n := range sc.TriState.NotEvaluated {
		p.add("run.run_evidence", opDelete, `DELETE FROM run.run_evidence WHERE run_id = $1`, n.RunID)
		createdAt := defaultOr(n.CreatedAt, defaultTS)
		completedAt := defaultOr(n.CompletedAt, defaultTS)
		p.addBacktestJob(sc.Scope, n.RunID, createdAt, completedAt, n.ErrorMessage)
	}
	if len(sc.TriState.Unavailable) > 0 {
		p.Exports["UNAVAILABLE_RUN_ID"] = sc.TriState.Unavailable[0].RunID
	}
	for _, u := range sc.TriState.Unavailable {
		createdAt := defaultOr(u.CreatedAt, defaultTS)
		p.addBacktestJob(sc.Scope, u.RunID, createdAt, createdAt, "")
		payloadJSON, _ := json.Marshal(u.PayloadJSON)
		payloadHash := sha256Hex(payloadJSON)
		var responseText, responseHash any
		if u.Response != "" {
			responseText = u.Response
			responseHash = sha256Hex([]byte(u.Response))
		}
		p.add("run.run_evidence", opInsert,
			`INSERT INTO run.run_evidence
			   (evidence_id, kind, run_id, parent_run_id, payload_json, payload_canonical, payload_hash,
			    response_text, response_hash, created_at, subject_kind, subject_id)
			 VALUES ($1, $2, $3, NULL, $4::jsonb, $5, $6, $7, $8, $9, 'run', $3)
			 ON CONFLICT (evidence_id) DO NOTHING`,
			u.EvidenceID, u.Kind, u.RunID, string(payloadJSON), string(payloadJSON), payloadHash,
			responseText, responseHash, createdAt)
	}

	// ── 晋级夹具（只追加账本）────────────────────────────────────────────────
	for i, tr := range sc.PromotionTransitions {
		if i == 0 {
			p.Exports["DEFINITION_HASH"] = tr.DefinitionHash
		}
		refsJSON, _ := json.Marshal(tr.EvidenceRefs)
		decidedAt, _ := parseTime("decided_at", tr.DecidedAt)
		createdAt := defaultOrTime(tr.CreatedAt, decidedAt)
		p.add("run.strategy_promotions", opInsert,
			`INSERT INTO run.strategy_promotions
			   (definition_hash, ladder_version, from_stage, to_stage, actor, reason,
			    evidence_id, evidence_hash, evidence_refs, transition_hash, decided_at, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, $12)
			 ON CONFLICT (transition_hash) DO NOTHING`,
			tr.DefinitionHash, tr.LadderVersion, tr.FromStage, tr.ToStage, tr.Actor, tr.Reason,
			tr.EvidenceID, tr.EvidenceHash, string(refsJSON), tr.TransitionHash, decidedAt, createdAt)
	}
	for _, rv := range sc.PromotionReviews {
		challengeJSON, _ := json.Marshal(rv.ChallengeRefs)
		decidedAt, _ := parseTime("decided_at", rv.DecidedAt)
		createdAt := defaultOrTime(rv.CreatedAt, decidedAt)
		var expiresAt any
		if rv.ExceptionExpiresAt != "" {
			t, _ := parseTime("exception_expires_at", rv.ExceptionExpiresAt)
			expiresAt = t
		}
		p.add("run.promotion_reviews", opInsert,
			`INSERT INTO run.promotion_reviews
			   (review_id, chain, definition_hash, evidence_id, reviewer, role, decision, reason,
			    report_ref, report_hash, challenge_refs, exception_reason, exception_expires_at,
			    decided_at, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13, $14, $15)
			 ON CONFLICT (review_id) DO NOTHING`,
			rv.ReviewID, rv.Chain, rv.DefinitionHash, rv.EvidenceID, rv.Reviewer, rv.Role, rv.Decision,
			nullableString(rv.Reason), nullableString(rv.ReportRef), nullableString(rv.ReportHash),
			string(challengeJSON), nullableString(rv.ExceptionReason), expiresAt, decidedAt, createdAt)
	}
}

func (p *Plan) addBacktestJob(scope, runID string, createdAt, completedAt time.Time, errorMessage string) {
	canonical := fmt.Sprintf(`{"fixture":true,"scope":%q,"run_id":%q}`, scope, runID)
	requestJSON := fmt.Sprintf(`{"fixture":true,"scope":%q,"run_id":%q}`, scope, runID)
	p.add("run.backtest_jobs", opInsert,
		`INSERT INTO run.backtest_jobs
		   (id, request_hash, request_json, request_canonical, status, result_status, error_message, created_at, completed_at)
		 VALUES ($1, $2, $3::jsonb, $4, 'completed', 'completed', $5, $6, $7)
		 ON CONFLICT (id) DO NOTHING`,
		runID, sha256Hex([]byte(canonical)), requestJSON, canonical, nullableString(errorMessage), createdAt, completedAt)
}

func (p *Plan) buildCleanup(sc *Scenario) {
	// 先删子表再删父表（run.run_evidence → run.backtest_jobs）。
	triRunIDs := make([]string, 0, len(sc.TriState.Absent)+len(sc.TriState.NotEvaluated)+len(sc.TriState.Unavailable))
	for _, a := range sc.TriState.Absent {
		triRunIDs = append(triRunIDs, a.RunID)
	}
	for _, n := range sc.TriState.NotEvaluated {
		triRunIDs = append(triRunIDs, n.RunID)
	}
	for _, u := range sc.TriState.Unavailable {
		triRunIDs = append(triRunIDs, u.RunID)
	}
	for _, id := range triRunIDs {
		p.add("run.run_evidence", opDelete, `DELETE FROM run.run_evidence WHERE run_id = $1`, id)
	}
	for _, id := range triRunIDs {
		p.add("run.backtest_jobs", opDelete, `DELETE FROM run.backtest_jobs WHERE id = $1`, id)
	}
	for _, rv := range sc.PromotionReviews {
		p.add("run.promotion_reviews", opDelete, `DELETE FROM run.promotion_reviews WHERE review_id = $1`, rv.ReviewID)
	}
	for _, tr := range sc.PromotionTransitions {
		p.add("run.strategy_promotions", opDelete, `DELETE FROM run.strategy_promotions WHERE transition_hash = $1`, tr.TransitionHash)
	}
	for _, w := range sc.WFAParents {
		p.add("run.parent_jobs", opDelete, `DELETE FROM run.parent_jobs WHERE parent_job_id = $1`, w.ParentJobID)
	}
	for _, w := range sc.WFAReports {
		p.add("run.walk_forward_reports", opDelete, `DELETE FROM run.walk_forward_reports WHERE wf_id = $1`, w.WFID)
	}
	for _, d := range sc.RebalanceDecisions {
		p.add("quant.decision_ledger", opDelete, `DELETE FROM quant.decision_ledger WHERE decision_id = $1`, d.DecisionID)
	}
	for _, tb := range sc.TurnoverBudgetDays {
		p.add("quant.turnover_budget_days", opDelete,
			`DELETE FROM quant.turnover_budget_days WHERE account_id = $1 AND trade_date = $2::date`,
			tb.AccountID, tb.TradeDate)
	}
	for _, a := range sc.Accounts {
		p.add("quant.paper_equity", opDelete, `DELETE FROM quant.paper_equity WHERE paper_id = $1`, a.PaperID)
	}
	for _, row := range sc.Market.IndexDaily {
		p.add("market.index_daily", opDelete, `DELETE FROM market.index_daily WHERE code = $1 AND trade_date = $2::date`, row.Code, row.TradeDate)
	}
	for _, row := range sc.Market.DailyBars {
		p.add("market.ohlcv_daily_qfq", opDelete,
			`DELETE FROM market.ohlcv_daily_qfq WHERE symbol = $1 AND trade_date = $2::date`, row.Symbol, row.TradeDate)
	}
	for _, row := range sc.Market.SectorMap {
		p.add("market.stock_sector_map", opDelete,
			`DELETE FROM market.stock_sector_map WHERE symbol = $1 AND sector_code = $2`, row.Symbol, row.SectorCode)
	}
	for _, row := range sc.Market.Stocks {
		p.add("market.stocks", opDelete, `DELETE FROM market.stocks WHERE symbol = $1`, row.Symbol)
	}
	seen := map[string]struct{}{}
	for _, row := range sc.Market.Calendar {
		if _, ok := seen[row.TradeDate]; ok {
			continue
		}
		seen[row.TradeDate] = struct{}{}
		p.add("market.trading_calendar", opDelete, `DELETE FROM market.trading_calendar WHERE trade_date = $1::date`, row.TradeDate)
	}
	if sc.Market.CalendarRange != nil {
		dates, _ := calendarDates(sc.Market.CalendarRange)
		for _, d := range dates {
			if _, ok := seen[d]; ok {
				continue
			}
			seen[d] = struct{}{}
			p.add("market.trading_calendar", opDelete, `DELETE FROM market.trading_calendar WHERE trade_date = $1::date`, d)
		}
	}
}

func calendarDates(r *CalendarRange) ([]string, error) {
	from, err := parseDate("calendar_range.from", r.From)
	if err != nil {
		return nil, err
	}
	to, err := parseDate("calendar_range.to", r.To)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, 64)
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if !r.IncludeWeekends && (d.Weekday() == time.Saturday || d.Weekday() == time.Sunday) {
			continue
		}
		out = append(out, d.Format("2006-01-02"))
	}
	return out, nil
}

func fixtureTimestamp(sc *Scenario) string {
	if sc.Anchor != "" {
		return sc.Anchor + "T15:00:00+08:00"
	}
	return "2026-12-17T07:00:00Z"
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func optionalTime(v string) any {
	if v == "" {
		return nil
	}
	t, err := parseTime("timestamp", v)
	if err != nil {
		return nil
	}
	return t
}

func defaultOr(v string, fallback time.Time) time.Time {
	if v == "" {
		return fallback
	}
	t, _ := parseTime("timestamp", v)
	return t
}

func defaultOrTime(v string, fallback time.Time) time.Time {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	t, _ := parseTime("timestamp", v)
	return t
}
