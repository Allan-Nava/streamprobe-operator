// SPDX-License-Identifier: MIT

package controller

import (
	"context"
	"fmt"
	"slices"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	streamingv1alpha1 "github.com/Allan-Nava/streamprobe-operator/api/v1alpha1"
	"github.com/Allan-Nava/streamprobe-operator/internal/probe"
)

// EventRecorder is the part of the manager's event recorder the reconciler uses (the
// events.k8s.io API: regarding, related, type, reason, action, note).
type EventRecorder interface {
	Eventf(regarding runtime.Object, related runtime.Object, eventtype, reason, action, note string, args ...any)
}

// StreamProbeReconciler checks each StreamProbe's stream on its interval and writes what it
// found to the status, the Ready condition, events and metrics.
//
// It is level-based like any controller, with one twist: the work is periodic. A reconcile
// checks the stream only when the interval has passed since the last check (or the spec
// changed), and always asks to be called again when the next check is due. Status writes do
// not wake it up: the watch filters on generation, so only a spec change does.
type StreamProbeReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Prober   probe.Prober
	Recorder EventRecorder
	// APIReader reads headersFrom Secrets straight from the API server, not from the
	// manager's cache: a cached read would need list and watch on every Secret of the
	// cluster, and keep them all in memory. Nil means the Client.
	APIReader client.Reader
	// Now is the clock; tests set it. Nil means time.Now.
	Now func() time.Time
}

// +kubebuilder:rbac:groups=streaming.allan-nava.github.io,resources=streamprobes,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups=streaming.allan-nava.github.io,resources=streamprobes/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=batch,resources=cronjobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch

// Reconcile checks one stream if its check is due, and schedules the next one.
func (r *StreamProbeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var sp streamingv1alpha1.StreamProbe
	if err := r.Get(ctx, req.NamespacedName, &sp); err != nil {
		if apierrors.IsNotFound(err) {
			forgetMetrics(req.Namespace, req.Name)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// Deep checks first, on every reconcile: a finished deep-check Pod is what woke this one
	// up more often than not, and its verdict must not wait for the next HTTP check.
	deepBefore := slices.Clone(sp.Status.DeepChecks)
	if err := r.reconcileDeepChecks(ctx, &sp); err != nil {
		return ctrl.Result{}, err
	}

	now := r.now()
	every := interval(&sp)
	if last := sp.Status.LastCheckTime; last != nil && sp.Status.ObservedGeneration == sp.Generation {
		if wait := last.Add(every).Sub(now); wait > 0 {
			if deepCheckChanged(deepBefore, sp.Status.DeepChecks) {
				if err := r.Status().Update(ctx, &sp); err != nil {
					return ctrl.Result{}, client.IgnoreNotFound(err)
				}
				r.deepCheckReported(&sp, deepBefore)
			}
			return ctrl.Result{RequeueAfter: wait}, nil
		}
	}

	// One check: the URL (or its first variant), or every variant (spec.variants: All). With
	// All, the stream's own fields describe the first variant, and the verdict is the worst
	// variant's.
	all := sp.Spec.Variants == streamingv1alpha1.VariantsAll
	checkCtx, cancel := context.WithTimeout(ctx, timeout(&sp))
	var (
		res      *probe.Result
		checkErr error
		variants []probe.VariantResult
	)
	opts, cfgErr := r.options(checkCtx, &sp)
	switch {
	case cfgErr != nil:
		// The stream is not contacted: a probe without its token would only report a 401.
		checkErr = cfgErr
	case all:
		variants, checkErr = r.Prober.CheckAll(checkCtx, sp.Spec.URL, opts)
		if checkErr == nil && len(variants) > 0 {
			res, checkErr = variants[0].Result, variants[0].Err
		}
	default:
		res, checkErr = r.Prober.Check(checkCtx, sp.Spec.URL, opts)
	}
	cancel()
	if res == nil && checkErr == nil {
		checkErr = probe.ErrNoSegments
	}
	var good *probe.Result
	if checkErr == nil {
		good = res
	}

	prev := meta.FindStatusCondition(sp.Status.Conditions, streamingv1alpha1.ConditionReady)
	status, v := evaluate(&sp, good, checkErr, now)
	switch {
	case !all:
		status.Variants = nil
	case len(variants) > 0:
		lines, worst := evaluateVariants(&sp, variants, now)
		status.Variants = lines
		if severity[worst.reason] >= severity[v.reason] {
			v = worst
		}
	}
	sp.Status = status
	meta.SetStatusCondition(&sp.Status.Conditions, metav1.Condition{
		Type:               streamingv1alpha1.ConditionReady,
		Status:             v.status,
		Reason:             v.reason,
		Message:            v.message,
		ObservedGeneration: sp.Generation,
	})
	if err := r.Status().Update(ctx, &sp); err != nil {
		// A conflict means someone changed the object since the Get: the next reconcile
		// reads it again. The check is not lost, only its write.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// An event only when the verdict changes, not on every check: a stream stuck for a day
	// would otherwise fill the namespace's events.
	if prev == nil || prev.Reason != v.reason {
		kind := "Normal"
		if v.status != metav1.ConditionTrue {
			kind = "Warning"
		}
		if r.Recorder != nil {
			r.Recorder.Eventf(&sp, nil, kind, v.reason, "Check", "%s", v.message)
		}
		log.Info("stream state changed", "reason", v.reason, "message", v.message)
	}

	r.record(&sp, good, v, now)
	recordVariants(&sp)
	r.deepCheckReported(&sp, deepBefore)
	return ctrl.Result{RequeueAfter: every}, nil
}

// options builds the check's Options: checkSegment, and the headers of spec.headersFrom read
// from its Secret. An error is a configError: the probe cannot be made as configured.
func (r *StreamProbeReconciler) options(ctx context.Context, sp *streamingv1alpha1.StreamProbe) (probe.Options, error) {
	opts := probe.Options{CheckSegment: checkSegment(sp)}
	if sp.Spec.Variants == streamingv1alpha1.VariantsAll {
		sel, err := variantSelector(sp.Spec.VariantFilter)
		if err != nil {
			return opts, err
		}
		opts.Select = sel
	}
	hf := sp.Spec.HeadersFrom
	if hf == nil {
		return opts, nil
	}
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	var secret corev1.Secret
	if err := reader.Get(ctx, client.ObjectKey{Namespace: sp.Namespace, Name: hf.SecretName}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return opts, &configError{fmt.Sprintf("headersFrom: Secret %q not found in namespace %s", hf.SecretName, sp.Namespace)}
		}
		return opts, &configError{fmt.Sprintf("headersFrom: cannot read Secret %q: %v", hf.SecretName, err)}
	}
	headers, err := headersFromSecret(&secret)
	if err != nil {
		return opts, err
	}
	opts.Headers, opts.AllHosts = headers, hf.AllHosts
	return opts, nil
}

func (r *StreamProbeReconciler) record(sp *streamingv1alpha1.StreamProbe, res *probe.Result, v verdict, now time.Time) {
	ns, name := sp.Namespace, sp.Name
	ready := 0.0
	if v.status == metav1.ConditionTrue {
		ready = 1
	}
	readyGauge.WithLabelValues(ns, name).Set(ready)
	checksTotal.WithLabelValues(ns, name, v.reason).Inc()
	if res == nil {
		return
	}
	liveEdgeGauge.WithLabelValues(ns, name).Set(float64(ptr.Deref(sp.Status.LiveEdge, 0)))
	if sp.Status.LastAdvanceTime != nil {
		sinceAdvanceGauge.WithLabelValues(ns, name).Set(now.Sub(sp.Status.LastAdvanceTime.Time).Seconds())
	}
	playlistSeconds.WithLabelValues(ns, name).Observe(res.PlaylistLatency.Seconds())
}

func (r *StreamProbeReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// SetupWithManager sets up the controller with the Manager. The generation predicate keeps the
// controller's own status writes from waking it up again.
func (r *StreamProbeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&streamingv1alpha1.StreamProbe{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		// A CronJob it owns that changes or goes (a hand edit, a delete) is put back.
		Owns(&batchv1.CronJob{}).
		// A deep-check Pod is owned by a Job, owned by the CronJob: owner references do not
		// chain, so the Pod is mapped back to its probe by label. Only Pods with the label are
		// cached at all (cmd/main.go), and only a finished one carries a verdict.
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(podToProbe),
			builder.WithPredicates(predicate.NewPredicateFuncs(func(o client.Object) bool {
				_, ok := o.GetLabels()[labelProbe]
				return ok
			}))).
		Named("streamprobe").
		Complete(r)
}
