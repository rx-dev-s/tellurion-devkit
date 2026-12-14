package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"
)

func main() {
	cfg, err := LoadConfig()
	if err != nil {
		log.Fatalf("qa-ops 拒绝启动：%v", err)
	}
	ctx := context.Background()

	db, err := NewPgAdmin(ctx, cfg.AdminDSN)
	if err != nil {
		log.Fatalf("连接 QA PG 失败：%v", err)
	}
	if err := db.EnsureSchema(ctx); err != nil {
		log.Fatalf("初始化 ops schema 失败：%v", err)
	}

	gw := &Gateway{
		Cfg:    cfg,
		Policy: Policy{MinReplicas: cfg.MinReplicas, MaxReplicas: cfg.MaxReplicas, MaxTTL: cfg.MaxTTL},
		Audit: MultiAuditor{
			Required: PgAuditor{DB: db},
			Optional: LokiAuditor{URL: cfg.LokiURL, Doer: http.DefaultClient},
			Logf:     log.Printf,
		},
		Cmd:  OSRunner{},
		Doer: &http.Client{Timeout: 60 * time.Second},
		DB:   db,
	}

	go reapLoop(ctx, gw, cfg.ReapInterval)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           NewHandler(gw, cfg.Token),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      5 * time.Minute,
	}
	log.Printf("qa-ops 监听 %s（写面白名单 8 动词；审计账本 = ops.audit）", cfg.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("服务退出：%v", err)
	}
}

// reapLoop 回收过期临时环境：删库 + 清 lease + 留审计。
// 失败不重试爆炸：下一轮再试，审计里能看到失败次数。
func reapLoop(ctx context.Context, gw *Gateway, every time.Duration) {
	if every <= 0 {
		every = 5 * time.Minute
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for range ticker.C {
		leases, err := gw.DB.ExpiredLeases(ctx, gw.now())
		if err != nil {
			_ = gw.Audit.Append(ctx, Record{
				AuditID: gw.newID(), At: gw.now().UTC().Format(time.RFC3339Nano),
				Verb: VerbCreateEnv, Actor: "ttl-reaper", Reason: "TTL 到期自动回收",
				Target: "lease-list", Status: "failed", Detail: err.Error(),
			})
			continue
		}
		for _, lease := range leases {
			rec := Record{
				AuditID: gw.newID(), At: gw.now().UTC().Format(time.RFC3339Nano),
				Verb: VerbCreateEnv, Actor: "ttl-reaper", Reason: "TTL 到期自动回收",
				Target: lease.Env, Status: "reaped",
			}
			if err := gw.DB.DropDatabase(ctx, lease.Database); err != nil {
				rec.Status = "failed"
				rec.Detail = err.Error()
			} else if err := gw.DB.ClearLease(ctx, lease.Env); err != nil {
				rec.Status = "failed"
				rec.Detail = err.Error()
			}
			if err := gw.Audit.Append(ctx, rec); err != nil {
				log.Printf("reaper 审计写入失败（env=%s）：%v", lease.Env, err)
			}
		}
	}
}
