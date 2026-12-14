package obs

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds all 6-boundary Prometheus collectors on an isolated Registry.
type Metrics struct {
	Registry *prometheus.Registry

	// 1. FSM & Engine
	FSMTransitions *prometheus.CounterVec
	FSMConflicts   *prometheus.CounterVec

	// 2. Reactor & Outbox
	OutboxLagSeconds  prometheus.Gauge
	OutboxDeadLetters prometheus.Counter
	TimerDeadLetters  prometheus.Counter
	TimerDriftSeconds prometheus.Histogram
	LoopCapHits       *prometheus.CounterVec
	AlertDedupMerged  prometheus.Counter

	// 3. Scheduler & Node
	NodeOnline           *prometheus.GaugeVec
	NodeSlotsUsed        *prometheus.GaugeVec
	NodeSlotsCapacity    *prometheus.GaugeVec
	NodeReconcileSeconds prometheus.Histogram
	WSReconnects         *prometheus.CounterVec
	RunOutcomeUnknown    prometheus.Counter

	// 4. Harness & Cost
	HarnessTurnSeconds *prometheus.HistogramVec
	HarnessHandoffs    *prometheus.CounterVec
	TokensTotal        *prometheus.CounterVec
	CostUSDTotal       *prometheus.CounterVec

	// 5. MCP & Security
	MCPToolCalls    *prometheus.CounterVec
	MCPToolDuration *prometheus.HistogramVec
	SecurityDenials *prometheus.CounterVec

	// 6. Store & HTTP
	DBTxSeconds      *prometheus.HistogramVec
	SQLiteBusy       prometheus.Counter
	HTTPDuration     *prometheus.HistogramVec
	SSEClients       prometheus.Gauge
	SSEDroppedEvents prometheus.Counter
}

// NewMetrics constructs and registers all Alex metrics on a fresh Prometheus Registry.
func NewMetrics() *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		Registry: reg,
		FSMTransitions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alex_fsm_transitions_total",
			Help: "Total finite state machine transitions by entity, from, to, and result.",
		}, []string{"entity", "from", "to", "result"}),
		FSMConflicts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alex_fsm_conflicts_total",
			Help: "Total invalid or concurrent-conflict FSM transition attempts.",
		}, []string{"entity"}),

		OutboxLagSeconds: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "alex_outbox_lag_seconds",
			Help: "Age in seconds of the oldest due outbox item.",
		}),
		OutboxDeadLetters: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "alex_outbox_dead_letters_total",
			Help: "Total outbox tasks moved to dead_letter.",
		}),
		TimerDeadLetters: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "alex_timer_dead_letters_total",
			Help: "Total persistent timers moved to dead_letter after exhausting retries.",
		}),
		TimerDriftSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "alex_timer_drift_seconds",
			Help:    "Delay between timer scheduled fire time and actual execution.",
			Buckets: prometheus.DefBuckets,
		}),
		LoopCapHits: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alex_loop_cap_hits_total",
			Help: "Total unattended loop cap escalations by loop kind.",
		}, []string{"kind"}),
		AlertDedupMerged: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "alex_alert_dedup_merged_total",
			Help: "Total duplicate inbound alerts folded into an active incident matter.",
		}),

		NodeOnline: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "alex_node_online",
			Help: "Whether a node is online (1) or not (0).",
		}, []string{"node"}),
		NodeSlotsUsed: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "alex_node_slots_used",
			Help: "Active execution slots currently used on a node.",
		}, []string{"node"}),
		NodeSlotsCapacity: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "alex_node_slots_capacity",
			Help: "Total execution slot capacity reported by a node.",
		}, []string{"node"}),
		NodeReconcileSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "alex_node_reconcile_duration_seconds",
			Help:    "Duration of node reconnect journal reconciliation.",
			Buckets: prometheus.DefBuckets,
		}),
		WSReconnects: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alex_ws_reconnects_total",
			Help: "Total Hub<->Node WebSocket reconnect events.",
		}, []string{"node"}),
		RunOutcomeUnknown: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "alex_run_outcome_unknown_total",
			Help: "Total runs marked outcome_unknown awaiting node journal reconciliation.",
		}),

		HarnessTurnSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "alex_harness_turn_duration_seconds",
			Help:    "Duration of harness execution turns.",
			Buckets: prometheus.DefBuckets,
		}, []string{"harness", "model"}),
		HarnessHandoffs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alex_harness_handoffs_total",
			Help: "Total cross-harness handoffs.",
		}, []string{"from", "to", "reason"}),
		TokensTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alex_tokens_total",
			Help: "Total tokens consumed across runs.",
		}, []string{"space", "harness", "model", "direction"}),
		CostUSDTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alex_cost_usd_total",
			Help: "Estimated USD cost consumed across runs.",
		}, []string{"space", "harness", "model"}),

		MCPToolCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alex_mcp_tool_calls_total",
			Help: "Total MCP tool invocations by tool, visibility, and status.",
		}, []string{"tool", "visibility", "status"}),
		MCPToolDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "alex_mcp_tool_duration_seconds",
			Help:    "Duration of MCP tool invocations by tool name.",
			Buckets: prometheus.DefBuckets,
		}, []string{"tool"}),
		SecurityDenials: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alex_security_denials_total",
			Help: "Total security and visibility denials.",
		}, []string{"reason"}),

		DBTxSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "alex_db_tx_duration_seconds",
			Help:    "Database transaction execution duration.",
			Buckets: prometheus.DefBuckets,
		}, []string{"op"}),
		SQLiteBusy: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "alex_sqlite_busy_total",
			Help: "Total SQLITE_BUSY contention events (objective trigger for PostgreSQL upgrade).",
		}),
		HTTPDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "alex_http_request_duration_seconds",
			Help:    "HTTP request latency by route and status code.",
			Buckets: prometheus.DefBuckets,
		}, []string{"route", "code"}),
		SSEClients: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "alex_sse_clients_active",
			Help: "Active SSE client connections.",
		}),
		SSEDroppedEvents: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "alex_sse_dropped_events_total",
			Help: "Total SSE frames dropped due to slow-consumer buffer overflow (triggering system.resync).",
		}),
	}

	reg.MustRegister(
		m.FSMTransitions,
		m.FSMConflicts,
		m.OutboxLagSeconds,
		m.OutboxDeadLetters,
		m.TimerDeadLetters,
		m.TimerDriftSeconds,
		m.LoopCapHits,
		m.AlertDedupMerged,
		m.NodeOnline,
		m.NodeSlotsUsed,
		m.NodeSlotsCapacity,
		m.NodeReconcileSeconds,
		m.WSReconnects,
		m.RunOutcomeUnknown,
		m.HarnessTurnSeconds,
		m.HarnessHandoffs,
		m.TokensTotal,
		m.CostUSDTotal,
		m.MCPToolCalls,
		m.MCPToolDuration,
		m.SecurityDenials,
		m.DBTxSeconds,
		m.SQLiteBusy,
		m.HTTPDuration,
		m.SSEClients,
		m.SSEDroppedEvents,
	)
	return m
}

// Handler returns the Prometheus HTTP handler bound to this Metrics registry.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})
}
