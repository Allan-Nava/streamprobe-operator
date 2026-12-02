// SPDX-License-Identifier: MIT

package controller

import (
	streamingv1alpha1 "github.com/Allan-Nava/streamprobe-operator/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

// The probe's metrics, on the manager's /metrics endpoint next to controller-runtime's own.
// One series per StreamProbe (namespace, name); they are dropped when the probe is deleted, so
// a removed stream does not stay on a dashboard as a flat line. No finalizer is needed for
// that: the series live in this process, and the reconcile that finds the object gone forgets
// them.
const (
	labelNamespace = "namespace"
	labelName      = "name"
)

var (
	probeLabels = []string{labelNamespace, labelName}

	readyGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "streamprobe_ready",
		Help: "1 when the stream is live (condition Ready=True), 0 otherwise.",
	}, probeLabels)

	liveEdgeGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "streamprobe_live_edge",
		Help: "Sequence number of the last segment in the playlist.",
	}, probeLabels)

	sinceAdvanceGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "streamprobe_seconds_since_advance",
		Help: "Seconds since the live edge last moved, at the last check.",
	}, probeLabels)

	playlistSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "streamprobe_playlist_fetch_seconds",
		Help:    "Time to fetch the media playlist.",
		Buckets: []float64{.025, .05, .1, .25, .5, 1, 2.5, 5, 10},
	}, probeLabels)

	variantReadyGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "streamprobe_variant_ready",
		Help: "1 when the variant is live, 0 otherwise; only for StreamProbes with spec.variants: All.",
	}, []string{labelNamespace, labelName, "variant"})

	deepCheckWorstGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "streamprobe_deep_check_worst",
		Help: "The worst finding of the last deep-check run (spec.deepChecks): 0 OK, 1 WARN, 2 BAD, 3 ERROR, with a tool label.",
	}, []string{labelNamespace, labelName, "tool"})

	checksTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "streamprobe_checks_total",
		Help: "Checks made, by the reason of the Ready condition they led to.",
	}, []string{labelNamespace, labelName, "reason"})
)

func init() {
	metrics.Registry.MustRegister(readyGauge, liveEdgeGauge, sinceAdvanceGauge, playlistSeconds, checksTotal, variantReadyGauge,
		deepCheckWorstGauge)
}

func forgetMetrics(namespace, name string) {
	l := prometheus.Labels{labelNamespace: namespace, labelName: name}
	readyGauge.Delete(l)
	liveEdgeGauge.Delete(l)
	sinceAdvanceGauge.Delete(l)
	playlistSeconds.Delete(l)
	checksTotal.DeletePartialMatch(l)
	variantReadyGauge.DeletePartialMatch(l)
	deepCheckWorstGauge.DeletePartialMatch(l)
}

// deepCheckSeverity is a deep check's worst finding as a number, the tools' own order.
var deepCheckSeverity = map[string]float64{worstOK: 0, "WARN": 1, "BAD": 2, worstERROR: 3}

// recordDeepChecks rewrites the probe's deep-check series from status.deepChecks: a removed
// check, or one with no finished run yet, has no series.
func recordDeepChecks(sp *streamingv1alpha1.StreamProbe) {
	deepCheckWorstGauge.DeletePartialMatch(prometheus.Labels{labelNamespace: sp.Namespace, labelName: sp.Name})
	for _, l := range sp.Status.DeepChecks {
		if v, ok := deepCheckSeverity[l.Worst]; ok {
			deepCheckWorstGauge.WithLabelValues(sp.Namespace, sp.Name, l.Tool).Set(v)
		}
	}
}

// recordVariants rewrites the probe's variant series from status.variants: a variant that left
// the playlist, or a probe switched back to First, leaves no series behind.
func recordVariants(sp *streamingv1alpha1.StreamProbe) {
	variantReadyGauge.DeletePartialMatch(prometheus.Labels{labelNamespace: sp.Namespace, labelName: sp.Name})
	for _, v := range sp.Status.Variants {
		ready := 0.0
		if v.Reason == streamingv1alpha1.ReasonLive {
			ready = 1
		}
		variantReadyGauge.WithLabelValues(sp.Namespace, sp.Name, v.URI).Set(ready)
	}
}
