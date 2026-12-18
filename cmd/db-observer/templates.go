package main

import "fmt"

type Filters struct {
	RunID          string
	ProtocolHash   string
	TrialID        string
	DefinitionHash string
	Limit          int
}

type TemplateDef struct {
	Name        string
	Description string
	SQL         string
	Args        func(Filters) []any
}

var templates = []TemplateDef{
	{
		Name:        "reference_runs",
		Description: "quant.reference_runs：reference 产物坐标账本（可按 --run-id 过滤）",
		SQL: `SELECT run_id, engine, authority_phase, definition_hash, signals_hash,
		       identity_json, metrics_json, created_at
		  FROM quant.reference_runs
		 WHERE ($1 = '' OR run_id = $1)
		 ORDER BY created_at DESC, run_id ASC
		 LIMIT $2`,
		Args: func(f Filters) []any { return []any{f.RunID, f.Limit} },
	},
	{
		Name:        "run_provenance",
		Description: "quant.run_provenance：权威 run 的输入身份与协议坐标（可按 --run-id 过滤）",
		SQL: `SELECT run_id, run_spec_hash, dataset_snapshot_hash, artifact_hash, version_hash,
		       strategy_ref_input, params_json, params_hash, seed, kernel, engine_version,
		       fill_timing, risk_rules_hash, definition_hash, definition_binding,
		       protocol_hash, protocol_binding, universe_ref, label_ref, created_at
		  FROM quant.run_provenance
		 WHERE ($1 = '' OR run_id = $1)
		 ORDER BY created_at DESC, run_id ASC
		 LIMIT $2`,
		Args: func(f Filters) []any { return []any{f.RunID, f.Limit} },
	},
	{
		Name:        "explore_runs",
		Description: "ai.explore_runs：探索运行账本（可按 --run-id 过滤）",
		SQL: `SELECT run_id, description, status, max_tries, attempts, admitted,
		       failure_class, error_message, result, started_at, finished_at, updated_at
		  FROM ai.explore_runs
		 WHERE ($1 = '' OR run_id = $1)
		 ORDER BY started_at DESC, run_id ASC
		 LIMIT $2`,
		Args: func(f Filters) []any { return []any{f.RunID, f.Limit} },
	},
	{
		Name:        "research_attempts",
		Description: "run.research_trials：research attempt 明细（可按 --protocol-hash / --trial-id 过滤）",
		SQL: `SELECT protocol_hash, protocol_id, protocol_version, trial_id, attempt,
		       parent_job_id, run_id, agent_run_id, status, reason, idempotency_key, created_at
		  FROM run.research_trials
		 WHERE ($1 = '' OR protocol_hash = $1)
		   AND ($2 = '' OR trial_id = $2)
		 ORDER BY protocol_hash ASC, created_at ASC, trial_id ASC, attempt ASC
		 LIMIT $3`,
		Args: func(f Filters) []any { return []any{f.ProtocolHash, f.TrialID, f.Limit} },
	},
	{
		Name:        "decision_ledger",
		Description: "quant.decision_ledger：调仓决策账本（可按 --run-id 过滤 effective_params.run_id）",
		SQL: `SELECT decision_id, effective_params->>'run_id' AS run_id, actor, state,
		       hypothesis, as_of, created_at
		  FROM quant.decision_ledger
		 WHERE ($1 = '' OR effective_params->>'run_id' = $1)
		 ORDER BY as_of DESC, decision_id ASC
		 LIMIT $2`,
		Args: func(f Filters) []any { return []any{f.RunID, f.Limit} },
	},
	{
		Name:        "run_evidence",
		Description: "run.run_evidence：证据账本（可按 --run-id 过滤；用于三态/晋级夹具断言）",
		SQL: `SELECT evidence_id, kind, subject_kind, subject_id, run_id,
		       payload_hash, created_at
		  FROM run.run_evidence
		 WHERE ($1 = '' OR run_id = $1)
		 ORDER BY created_at ASC, evidence_id ASC
		 LIMIT $2`,
		Args: func(f Filters) []any { return []any{f.RunID, f.Limit} },
	},
	{
		Name:        "promotion_transitions",
		Description: "run.strategy_promotions：晋级迁移账本（可按 --definition-hash 过滤）",
		SQL: `SELECT definition_hash, ladder_version, from_stage, to_stage, actor, reason,
		       evidence_id, evidence_hash, transition_hash, decided_at, created_at
		  FROM run.strategy_promotions
		 WHERE ($1 = '' OR definition_hash = $1)
		 ORDER BY id ASC
		 LIMIT $2`,
		Args: func(f Filters) []any { return []any{f.DefinitionHash, f.Limit} },
	},
	{
		Name:        "promotion_reviews",
		Description: "run.promotion_reviews：复核声明账本（可按 --definition-hash 过滤）",
		SQL: `SELECT review_id, chain, definition_hash, evidence_id, reviewer, role, decision,
		       reason, report_ref, report_hash, decided_at, created_at
		  FROM run.promotion_reviews
		 WHERE ($1 = '' OR definition_hash = $1)
		 ORDER BY id ASC
		 LIMIT $2`,
		Args: func(f Filters) []any { return []any{f.DefinitionHash, f.Limit} },
	},
}

func findTemplate(name string) (TemplateDef, bool) {
	for _, t := range templates {
		if t.Name == name {
			return t, true
		}
	}
	return TemplateDef{}, false
}

func templateNames() string {
	out := ""
	for i, t := range templates {
		if i > 0 {
			out += ", "
		}
		out += t.Name
	}
	return fmt.Sprintf("%s", out)
}

type TemplateInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	SQL         string `json:"sql"`
}
