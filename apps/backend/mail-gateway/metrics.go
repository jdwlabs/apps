package main

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics owns its registry so tests can build as many as they need.
type Metrics struct {
	registry *prometheus.Registry

	sent, retried, failed, unknown prometheus.Counter
	deferred                       *prometheus.CounterVec

	outbox                  *prometheus.GaugeVec
	waiting                 prometheus.Gauge
	budgetUsed, budgetLimit *prometheus.GaugeVec
}

func NewMetrics(limits Limits) *Metrics {
	counter := func(name, help string) prometheus.Counter {
		return prometheus.NewCounter(prometheus.CounterOpts{Name: name, Help: help})
	}
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		sent:     counter("mail_gateway_sent_total", "Messages the provider accepted."),
		retried:  counter("mail_gateway_retried_total", "Attempts the provider did not accept that will be retried."),
		failed:   counter("mail_gateway_failed_total", "Messages given up on; they stay in the outbox."),
		unknown:  counter("mail_gateway_unknown_total", "Messages parked because delivery could not be confirmed."),
		deferred: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "mail_gateway_deferred_total", Help: "Messages held back because a send budget was used up.",
		}, []string{"window"}),
		outbox: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "mail_gateway_outbox_messages", Help: "Messages in the outbox.",
		}, []string{"status"}),
		waiting: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "mail_gateway_deferred_messages", Help: "Messages waiting for a budget window to reset.",
		}),
		budgetUsed: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "mail_gateway_budget_used", Help: "Sends counted against the current window.",
		}, []string{"window"}),
		budgetLimit: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "mail_gateway_budget_limit", Help: "Sends allowed per window.",
		}, []string{"window"}),
	}
	m.registry.MustRegister(m.sent, m.retried, m.failed, m.unknown, m.deferred,
		m.outbox, m.waiting, m.budgetUsed, m.budgetLimit,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	for _, window := range []string{windowDay, windowMonth} {
		m.deferred.WithLabelValues(window)
	}
	m.budgetLimit.WithLabelValues(windowDay).Set(float64(limits.Daily))
	m.budgetLimit.WithLabelValues(windowMonth).Set(float64(limits.Monthly))
	return m
}

func (m *Metrics) observe(state snapshot) {
	for _, status := range statuses {
		m.outbox.WithLabelValues(status).Set(float64(state.byStatus[status]))
	}
	m.waiting.Set(float64(state.deferred))
	for window, used := range state.used {
		m.budgetUsed.WithLabelValues(window).Set(float64(used))
	}
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}
