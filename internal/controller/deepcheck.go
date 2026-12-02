// SPDX-License-Identifier: MIT

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	streamingv1alpha1 "github.com/Allan-Nava/streamprobe-operator/api/v1alpha1"
)

// Deep checks (SP-16): a tool that needs more than an HTTP GET runs as a CronJob the
// StreamProbe owns. Why a CronJob and not a Deployment: segcheck and latencyprobe are one-shot
// commands (check, print, exit), and running one on a schedule is exactly what a CronJob is.
// The owner reference makes the garbage collector delete it with the probe: no finalizer.
//
// The verdict comes back through the Pod's termination message: each tool writes a summary of
// at most 4096 bytes to /dev/termination-log (--summary-file), the kubelet copies it into the
// Pod's status, and the controller reads it there. So the operator needs only get/list/watch
// on Pods (no pods/log), and the Pod needs no API access at all (no token is mounted).

// LabelProbe is on every object a deep check creates; cmd/main.go caches only the Pods with it.
const LabelProbe = "streaming.allan-nava.github.io/probe"

// The labels on a deep check's CronJob, Jobs and Pods: the Pod watch selects on them, and the
// manager caches only the Pods that carry labelProbe (see cmd/main.go).
const (
	labelProbe = LabelProbe
	labelTool  = "streaming.allan-nava.github.io/tool"
	// annotationProbe is the probe's full name, for the Pod watch to map back: a label value
	// is cut to 63 characters, an annotation is not.
	annotationProbe = "streaming.allan-nava.github.io/probe-name"
)

// defaultImages are pinned to the first releases with --summary-file: a scheduled check whose
// tool changes underneath it produces verdicts nobody can compare. spec.deepChecks[].image
// overrides them.
var defaultImages = map[string]string{
	streamingv1alpha1.ToolSegcheck:     "ghcr.io/allan-nava/segcheck:0.5.0",
	streamingv1alpha1.ToolLatencyprobe: "ghcr.io/allan-nava/latencyprobe:0.3.0",
}

const terminationLog = "/dev/termination-log"

// The worst statuses the tools report, in their own order.
const (
	worstOK    = "OK"
	worstERROR = "ERROR"
)

// Kubernetes limits: a CronJob name is at most 52 characters (its Jobs append 11), a label
// value 63.
const (
	maxCronJobName = 52
	maxLabelValue  = 63
)

func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])[:8]
}

// fit shortens s to n characters, keeping it unique with a hash of the whole.
func fit(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.TrimRight(s[:n-9], "-.") + "-" + shortHash(s)
}

func cronJobName(sp *streamingv1alpha1.StreamProbe, tool string) string {
	return fit(sp.Name, maxCronJobName-len(tool)-1) + "-" + tool
}

func probeLabel(sp *streamingv1alpha1.StreamProbe) string { return fit(sp.Name, maxLabelValue) }

// cronJobFor writes the desired state of one deep check into cj: called on a new CronJob and,
// through CreateOrUpdate, on the existing one, so a changed spec is applied and a hand edit
// reverted. Only the fields the operator decides are set; the API server's defaults stay.
func cronJobFor(sp *streamingv1alpha1.StreamProbe, dc streamingv1alpha1.DeepCheck, cj *batchv1.CronJob) {
	cj.Name = cronJobName(sp, dc.Tool)
	cj.Namespace = sp.Namespace
	labels := map[string]string{labelProbe: probeLabel(sp), labelTool: dc.Tool}
	cj.Labels = labels

	image := dc.Image
	if image == "" {
		image = defaultImages[dc.Tool]
	}
	summary := "--summary-file=" + terminationLog
	var args []string
	switch dc.Tool {
	case streamingv1alpha1.ToolSegcheck:
		args = append([]string{"check", sp.Spec.URL, summary}, dc.Args...)
	default: // latencyprobe takes its flags before the URL
		args = append(append([]string{summary}, dc.Args...), sp.Spec.URL)
	}

	cj.Spec.Schedule = dc.Schedule
	// One run at a time: a slow run is not stacked on by the next.
	cj.Spec.ConcurrencyPolicy = batchv1.ForbidConcurrent
	cj.Spec.SuccessfulJobsHistoryLimit = new(int32(1))
	cj.Spec.FailedJobsHistoryLimit = new(int32(1))
	cj.Spec.JobTemplate.Labels = labels
	job := &cj.Spec.JobTemplate.Spec
	// The tools exit 0 whenever they ran, findings or not: a failure is the run itself, and
	// retrying it at once rarely helps. The next schedule is the retry.
	job.BackoffLimit = new(int32(0))
	job.ActiveDeadlineSeconds = new(int64(600))
	job.Template.Labels = labels
	job.Template.Annotations = map[string]string{annotationProbe: sp.Name}
	pod := &job.Template.Spec
	pod.RestartPolicy = corev1.RestartPolicyNever
	pod.AutomountServiceAccountToken = new(false)
	// The tools' images are distroless:nonroot (UID 65532). The UID is stated, not left to the
	// image: with runAsNonRoot the kubelet refuses an image whose user is a name it cannot check.
	pod.SecurityContext = &corev1.PodSecurityContext{
		RunAsNonRoot:   new(true),
		RunAsUser:      new(int64(65532)),
		RunAsGroup:     new(int64(65532)),
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
	pod.Containers = []corev1.Container{{
		Name:                     dc.Tool,
		Image:                    image,
		Args:                     args,
		TerminationMessagePath:   terminationLog,
		TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		},
	}}
}

// summary is the part of a tool's --summary-file the status uses; segcheck and latencyprobe
// write the same shape.
type summary struct {
	Worst    string         `json:"worst"`
	Counts   map[string]int `json:"counts"`
	Problems []struct {
		Check   string `json:"check"`
		Target  string `json:"target"`
		Message string `json:"message"`
	} `json:"problems"`
	Omitted int `json:"omitted"`
}

// verdictFromPod reads a finished deep-check Pod. false when it has not finished.
func verdictFromPod(pod *corev1.Pod) (streamingv1alpha1.DeepCheckStatus, bool) {
	var term *corev1.ContainerStateTerminated
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Terminated != nil {
			term = cs.State.Terminated
		}
	}
	if term == nil {
		return streamingv1alpha1.DeepCheckStatus{}, false
	}
	line := streamingv1alpha1.DeepCheckStatus{LastRunTime: new(term.FinishedAt)}
	var s summary
	if err := json.Unmarshal([]byte(term.Message), &s); err != nil || s.Worst == "" {
		line.Worst = worstERROR
		if term.ExitCode != 0 {
			line.Message = fmt.Sprintf("the run failed with exit code %d (%s)", term.ExitCode, term.Reason)
		} else {
			line.Message = "the run left no verdict in its termination message"
		}
		return line, true
	}
	line.Worst = s.Worst
	for status, n := range s.Counts {
		if status != worstOK {
			line.Problems += int32(n)
		}
	}
	switch {
	case len(s.Problems) == 0:
		line.Message = "no problems"
	default:
		p := s.Problems[0]
		line.Message = strings.TrimSpace(p.Check+" "+p.Target) + ": " + p.Message
		if more := len(s.Problems) - 1 + s.Omitted; more > 0 {
			line.Message += fmt.Sprintf(" (and %d more)", more)
		}
	}
	return line, true
}

// reconcileDeepChecks makes the probe's CronJobs match spec.deepChecks, deletes the ones no
// longer listed, and writes status.deepChecks from the newest finished Pod of each. It changes
// sp.Status in memory only; the caller writes it.
func (r *StreamProbeReconciler) reconcileDeepChecks(ctx context.Context, sp *streamingv1alpha1.StreamProbe) error {
	var owned batchv1.CronJobList
	if err := r.List(ctx, &owned, client.InNamespace(sp.Namespace), client.MatchingLabels{labelProbe: probeLabel(sp)}); err != nil {
		return err
	}
	wanted := map[string]bool{}
	for _, dc := range sp.Spec.DeepChecks {
		wanted[cronJobName(sp, dc.Tool)] = true
	}
	for i := range owned.Items {
		cj := &owned.Items[i]
		if !wanted[cj.Name] && metav1.IsControlledBy(cj, sp) {
			// Background propagation: the garbage collector takes its Jobs and Pods after it.
			if err := r.Delete(ctx, cj, client.PropagationPolicy(metav1.DeletePropagationBackground)); client.IgnoreNotFound(err) != nil {
				return err
			}
		}
	}

	prev := map[string]streamingv1alpha1.DeepCheckStatus{}
	for _, l := range sp.Status.DeepChecks {
		prev[l.Tool] = l
	}
	lines := make([]streamingv1alpha1.DeepCheckStatus, 0, len(sp.Spec.DeepChecks))
	for _, dc := range sp.Spec.DeepChecks {
		line := prev[dc.Tool]
		line.Tool = dc.Tool
		cj := &batchv1.CronJob{}
		cj.Name, cj.Namespace = cronJobName(sp, dc.Tool), sp.Namespace
		_, err := controllerutil.CreateOrUpdate(ctx, r.Client, cj, func() error {
			cronJobFor(sp, dc, cj)
			return controllerutil.SetControllerReference(sp, cj, r.Scheme)
		})
		switch {
		case apierrors.IsInvalid(err):
			// A schedule the API server refuses: said on the line, not retried in a loop.
			line.CronJob, line.Worst = "", worstERROR
			line.Message = "the CronJob was refused: " + err.Error()
			lines = append(lines, line)
			continue
		case err != nil:
			return err
		}
		line.CronJob = cj.Name
		if v, ok, err := r.newestVerdict(ctx, sp, dc.Tool); err != nil {
			return err
		} else if ok {
			v.Tool, v.CronJob = line.Tool, line.CronJob
			line = v
		}
		lines = append(lines, line)
	}
	sp.Status.DeepChecks = lines
	return nil
}

// newestVerdict is the verdict of the deep check's most recently finished Pod.
func (r *StreamProbeReconciler) newestVerdict(ctx context.Context, sp *streamingv1alpha1.StreamProbe, tool string) (streamingv1alpha1.DeepCheckStatus, bool, error) {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(sp.Namespace),
		client.MatchingLabels{labelProbe: probeLabel(sp), labelTool: tool}); err != nil {
		return streamingv1alpha1.DeepCheckStatus{}, false, err
	}
	var best streamingv1alpha1.DeepCheckStatus
	found := false
	for i := range pods.Items {
		v, ok := verdictFromPod(&pods.Items[i])
		if ok && (!found || v.LastRunTime.After(best.LastRunTime.Time)) {
			best, found = v, true
		}
	}
	return best, found, nil
}

// deepCheckEvents is one event per deep check whose verdict changed, never one per run.
type deepCheckEvent struct{ kind, reason string }

func deepCheckEvents(before, after []streamingv1alpha1.DeepCheckStatus) []deepCheckEvent {
	old := map[string]string{}
	for _, l := range before {
		old[l.Tool] = l.Worst
	}
	var out []deepCheckEvent
	for _, l := range after {
		if l.Worst == "" || old[l.Tool] == l.Worst {
			continue
		}
		kind := "Warning"
		if l.Worst == worstOK {
			kind = "Normal"
		}
		out = append(out, deepCheckEvent{kind, "DeepCheck" + l.Worst})
	}
	return out
}

// deepCheckReported emits the events of the lines that changed and rewrites their series.
func (r *StreamProbeReconciler) deepCheckReported(sp *streamingv1alpha1.StreamProbe, before []streamingv1alpha1.DeepCheckStatus) {
	if r.Recorder != nil {
		for _, e := range deepCheckEvents(before, sp.Status.DeepChecks) {
			r.Recorder.Eventf(sp, nil, e.kind, e.reason, "DeepCheck", "%s", deepCheckMessage(sp, e.reason))
		}
	}
	recordDeepChecks(sp)
}

func deepCheckMessage(sp *streamingv1alpha1.StreamProbe, reason string) string {
	for _, l := range sp.Status.DeepChecks {
		if "DeepCheck"+l.Worst == reason {
			return l.Tool + ": " + l.Message
		}
	}
	return reason
}

// deepCheckChanged tells whether the lines differ, to skip a status write that changes nothing.
func deepCheckChanged(a, b []streamingv1alpha1.DeepCheckStatus) bool {
	return !slices.EqualFunc(a, b, func(x, y streamingv1alpha1.DeepCheckStatus) bool {
		return x.Tool == y.Tool && x.CronJob == y.CronJob && x.Worst == y.Worst && x.Problems == y.Problems &&
			x.Message == y.Message && x.LastRunTime.Equal(y.LastRunTime)
	})
}

// podToProbe maps a deep-check Pod to its StreamProbe, by the annotation with its full name.
func podToProbe(_ context.Context, o client.Object) []reconcile.Request {
	name := o.GetAnnotations()[annotationProbe]
	if name == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: name}}}
}
