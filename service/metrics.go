package service

import (
	"github.com/oekit/metrics"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/yi-nology/git-ferry-core/model"
)

// ===== oekit/metrics 指标 =====
//
// 宿主用 metrics.Init + Prometheus handler 暴露;core 只注册指标并埋点,
// 不绑定任何 HTTP 框架。指标基数受控:标签只放 status / trigger 这类有界枚举。
var (
	syncRunsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "gitferry_sync_runs_total",
		Help: "完成的同步运行数,按状态与触发源。",
	}, []string{"status", "trigger"})

	syncRunDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "gitferry_sync_run_duration_seconds",
		Help:    "同步运行耗时(秒)。",
		Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600, 7200, 14400},
	}, []string{"status"})

	executionQueuePending = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gitferry_execution_queue_pending",
		Help: "持久化执行队列中待认领作业数。",
	})

	// consumer 级投递确认观测(#55):pending 未终态 / exhausted 超预算
	// 人工可见。停滞(stalled)由 DeliveryHealth 提供给 OpsTodo。
	eventDeliveriesPending = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gitferry_event_deliveries_pending",
		Help: "outbox 事件 consumer 级投递中未到终态的确认行数。",
	})
	eventDeliveriesExhausted = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gitferry_event_deliveries_exhausted",
		Help: "outbox 事件 consumer 级投递超预算(人工可见终态)的确认行数。",
	})

	// provider 缓存(SDK runtime.Manager,64 条 LRU/30min TTL)。
	// 累计计数器用 Gauge 暴露当前快照:值只增不减,抓取方按 counter 用法读即可。
	providerCacheHits = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gitferry_provider_cache_hits_total",
		Help: "provider 缓存命中累计数。",
	})
	providerCacheMisses = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gitferry_provider_cache_misses_total",
		Help: "provider 缓存未命中累计数。",
	})
	providerCacheEvictions = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gitferry_provider_cache_evictions_total",
		Help: "provider 缓存淘汰累计数。",
	})
	providerCacheSize = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gitferry_provider_cache_size",
		Help: "provider 缓存当前条目数。",
	})

	// dbClockSkewSeconds DB 服务器时钟 - 本机时钟(TD-11)。lease_until /
	// next_fire_at / 重试 not-before 全以 DB 时钟为唯一基准;偏差 >5s 告警。
	dbClockSkewSeconds = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gitferry_db_clock_skew_seconds",
		Help: "DB 服务器时钟减本机时钟的偏差(秒;正=DB 快)。",
	})

	// ===== 执行队列可观测(TD-8 观察面) =====
	// 等待时长分布 + 退避/接管/毒丸/完成计数:用来判断派发公平性是否需要
	// 引入优先级(长尾等待、defer 比例、毒丸率),而不是凭感觉改调度。
	executionJobWaitSeconds = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "gitferry_execution_job_wait_seconds",
		Help:    "作业从入队到被认领的等待时长(秒)。",
		Buckets: []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60, 120, 300, 600, 1800, 3600},
	})
	executionJobsDeferredTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "gitferry_execution_jobs_deferred_total",
		Help: "执行权被占而退避重排的次数(不烧毒丸预算)。",
	})
	executionJobsRequeuedTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "gitferry_execution_jobs_requeued_total",
		Help: "租约过期被 reaper 放回队列的次数(崩溃/驱逐接管)。",
	})
	executionJobsPoisonedTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "gitferry_execution_jobs_poisoned_total",
		Help: "接管次数超预算被判毒丸的作业数。",
	})
	executionJobsCompletedTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "gitferry_execution_jobs_completed_total",
		Help: "作业执行完成数,按结果(succeeded/failed)。",
	}, []string{"status"})
)

func init() {
	metrics.RegisterReuse(metrics.Registry, syncRunsTotal)
	metrics.RegisterReuse(metrics.Registry, syncRunDuration)
	metrics.RegisterReuse(metrics.Registry, executionQueuePending)
	metrics.RegisterReuse(metrics.Registry, eventDeliveriesPending)
	metrics.RegisterReuse(metrics.Registry, eventDeliveriesExhausted)
	metrics.RegisterReuse(metrics.Registry, providerCacheHits)
	metrics.RegisterReuse(metrics.Registry, providerCacheMisses)
	metrics.RegisterReuse(metrics.Registry, providerCacheEvictions)
	metrics.RegisterReuse(metrics.Registry, providerCacheSize)
	metrics.RegisterReuse(metrics.Registry, dbClockSkewSeconds)
	metrics.RegisterReuse(metrics.Registry, executionJobWaitSeconds)
	metrics.RegisterReuse(metrics.Registry, executionJobsDeferredTotal)
	metrics.RegisterReuse(metrics.Registry, executionJobsRequeuedTotal)
	metrics.RegisterReuse(metrics.Registry, executionJobsPoisonedTotal)
	metrics.RegisterReuse(metrics.Registry, executionJobsCompletedTotal)
}

// refreshDeliveryMetrics 刷新投递确认观测指标(publishDueOutbox 每轮调用,
// 查询失败不传播 —— 观测面不得反向影响派发)。
func (s *Service) refreshDeliveryMetrics() {
	pending, exhausted, _, err := s.DeliveryHealth()
	if err != nil {
		return
	}
	eventDeliveriesPending.Set(float64(pending))
	eventDeliveriesExhausted.Set(float64(exhausted))
}

// observeRunMetrics 记录一次完成的同步运行。
func observeRunMetrics(run *model.SyncRun) {
	if run == nil {
		return
	}
	syncRunsTotal.WithLabelValues(run.Status, run.TriggerSource).Inc()
	if run.EndTime != nil && !run.StartTime.IsZero() {
		syncRunDuration.WithLabelValues(run.Status).
			Observe(run.EndTime.Sub(run.StartTime).Seconds())
	}
}
