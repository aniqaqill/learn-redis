package observability

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type Metrics struct {
	Registry        *prometheus.Registry
	cacheRequests   *prometheus.CounterVec
	backendDuration *prometheus.HistogramVec
	bookings        *prometheus.CounterVec
	transport       *prometheus.HistogramVec
	inventory       prometheus.Gauge
}

func New() *Metrics {
	registry := prometheus.NewRegistry()
	metrics := &Metrics{
		Registry: registry,
		cacheRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "booking", Name: "cache_requests_total",
			Help: "Cache-aside reads partitioned by hit or miss.",
		}, []string{"result"}),
		backendDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "booking", Name: "backend_duration_seconds",
			Help:    "Latency observed while calling Redis or PostgreSQL.",
			Buckets: []float64{0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25},
		}, []string{"operation", "backend", "result"}),
		bookings: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "booking", Name: "attempts_total",
			Help: "Booking attempts grouped by transport and bounded outcome.",
		}, []string{"transport", "result"}),
		transport: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "booking", Name: "transport_duration_seconds",
			Help:    "End-to-end request latency by transport and fixed operation.",
			Buckets: prometheus.DefBuckets,
		}, []string{"transport", "operation", "result"}),
		inventory: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "booking", Name: "inventory_remaining",
			Help: "Remaining Redis-guarded seats for the demo event.",
		}),
	}
	registry.MustRegister(
		prometheus.NewGoCollector(), prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}),
		metrics.cacheRequests, metrics.backendDuration, metrics.bookings,
		metrics.transport, metrics.inventory,
	)
	return metrics
}

func (m *Metrics) ObserveCache(result string) {
	m.cacheRequests.WithLabelValues(result).Inc()
}

func (m *Metrics) ObserveBackend(operation, backend, result string, elapsed time.Duration) {
	m.backendDuration.WithLabelValues(operation, backend, result).Observe(elapsed.Seconds())
}

func (m *Metrics) ObserveBooking(transport, result string) {
	m.bookings.WithLabelValues(transport, result).Inc()
}

func (m *Metrics) ObserveTransport(transport, operation, result string, elapsed time.Duration) {
	m.transport.WithLabelValues(transport, operation, result).Observe(elapsed.Seconds())
}

func (m *Metrics) SetInventory(remaining int32) {
	m.inventory.Set(float64(remaining))
}
