// SPDX-License-Identifier: MIT

package controller

import (
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	streamingv1alpha1 "github.com/Allan-Nava/streamprobe-operator/api/v1alpha1"
)

const deepURL = "https://o.test/live.m3u8"

func probeWith(checks ...streamingv1alpha1.DeepCheck) *streamingv1alpha1.StreamProbe {
	return &streamingv1alpha1.StreamProbe{
		ObjectMeta: metav1.ObjectMeta{Name: "live", Namespace: "streams"},
		Spec:       streamingv1alpha1.StreamProbeSpec{URL: deepURL, DeepChecks: checks},
	}
}

func TestCronJobForEachTool(t *testing.T) {
	sp := probeWith()
	for _, c := range []struct {
		dc   streamingv1alpha1.DeepCheck
		args []string
	}{
		{streamingv1alpha1.DeepCheck{Tool: streamingv1alpha1.ToolSegcheck, Schedule: "*/15 * * * *", Args: []string{"--segments=4"}},
			[]string{"check", deepURL, "--summary-file=/dev/termination-log", "--segments=4"}},
		// latencyprobe takes its flags before the URL.
		{streamingv1alpha1.DeepCheck{Tool: streamingv1alpha1.ToolLatencyprobe, Schedule: "0 * * * *", Args: []string{"--duration=1m"}},
			[]string{"--summary-file=/dev/termination-log", "--duration=1m", deepURL}},
	} {
		cj := &batchv1.CronJob{}
		cronJobFor(sp, c.dc, cj)
		if cj.Name != "live-"+c.dc.Tool || cj.Namespace != "streams" {
			t.Errorf("%s: name %s/%s", c.dc.Tool, cj.Namespace, cj.Name)
		}
		if cj.Spec.Schedule != c.dc.Schedule || cj.Spec.ConcurrencyPolicy != batchv1.ForbidConcurrent {
			t.Errorf("%s: schedule %q, policy %s", c.dc.Tool, cj.Spec.Schedule, cj.Spec.ConcurrencyPolicy)
		}
		pod := cj.Spec.JobTemplate.Spec.Template
		if pod.Labels[labelProbe] != "live" || pod.Labels[labelTool] != c.dc.Tool {
			t.Errorf("%s: the Pod must carry the labels the watch selects on: %v", c.dc.Tool, pod.Labels)
		}
		ctr := pod.Spec.Containers[0]
		if strings.Join(ctr.Args, " ") != strings.Join(c.args, " ") {
			t.Errorf("%s: args %q, want %q", c.dc.Tool, ctr.Args, c.args)
		}
		if ctr.Image != defaultImages[c.dc.Tool] || pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
			t.Errorf("%s: image %s, restart %s", c.dc.Tool, ctr.Image, pod.Spec.RestartPolicy)
		}
		if ctr.SecurityContext == nil || ctr.SecurityContext.ReadOnlyRootFilesystem == nil || !*ctr.SecurityContext.ReadOnlyRootFilesystem {
			t.Errorf("%s: the container must run read-only and unprivileged", c.dc.Tool)
		}
		if sc := pod.Spec.SecurityContext; sc == nil || sc.RunAsUser == nil || *sc.RunAsUser != 65532 {
			t.Errorf("%s: the Pod runs as the images' non-root UID", c.dc.Tool)
		}
		if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
			t.Errorf("%s: the Pod has no business with the API: no token", c.dc.Tool)
		}
	}

	cj := &batchv1.CronJob{}
	cronJobFor(sp, streamingv1alpha1.DeepCheck{Tool: streamingv1alpha1.ToolSegcheck, Image: "registry.test/segcheck:dev"}, cj)
	if cj.Spec.JobTemplate.Spec.Template.Spec.Containers[0].Image != "registry.test/segcheck:dev" {
		t.Error("spec image must win")
	}
}

func TestCronJobNameFitsTheLimit(t *testing.T) {
	sp := probeWith()
	sp.Name = strings.Repeat("a-very-long-probe-name-", 4) // 92 characters
	cj := &batchv1.CronJob{}
	cronJobFor(sp, streamingv1alpha1.DeepCheck{Tool: streamingv1alpha1.ToolLatencyprobe}, cj)
	if len(cj.Name) > 52 || !strings.HasSuffix(cj.Name, "-latencyprobe") {
		t.Fatalf("name %q (%d)", cj.Name, len(cj.Name))
	}
	// Labels have a 63-character limit too: the probe label is a hash when the name is long.
	if l := cj.Spec.JobTemplate.Spec.Template.Labels[labelProbe]; len(l) > 63 {
		t.Fatalf("label %q", l)
	}
}

func terminated(code int32, message string, at time.Time) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "live-segcheck-29000-abcde"},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: code, Message: message, FinishedAt: metav1.NewTime(at)}},
		}}},
	}
}

func TestVerdictFromThePod(t *testing.T) {
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	summary := `{"tool":"segcheck","worst":"BAD","counts":{"OK":9,"WARN":1,"BAD":2,"ERROR":0},` +
		`"problems":[{"check":"continuity","target":"720p seg 41","status":"BAD","message":"gap of +512ms"}],"omitted":2}`

	line, ok := verdictFromPod(terminated(0, summary, at))
	if !ok || line.Worst != "BAD" || line.Problems != 3 || !line.LastRunTime.Time.Equal(at) {
		t.Fatalf("got %+v %v", line, ok)
	}
	if line.Message != "continuity 720p seg 41: gap of +512ms (and 2 more)" {
		t.Errorf("message %q", line.Message)
	}

	clean, _ := verdictFromPod(terminated(0, `{"tool":"latencyprobe","worst":"OK","counts":{"OK":7},"problems":[]}`, at))
	if clean.Worst != "OK" || clean.Problems != 0 || clean.Message != "no problems" {
		t.Errorf("clean %+v", clean)
	}

	// A run that crashed or could not start left no verdict: ERROR, with what is known.
	failed, ok := verdictFromPod(terminated(2, "", at))
	if !ok || failed.Worst != "ERROR" || !strings.Contains(failed.Message, "exit code 2") {
		t.Errorf("failed %+v", failed)
	}
	garbled, _ := verdictFromPod(terminated(0, "panic: runtime error", at))
	if garbled.Worst != "ERROR" || !strings.Contains(garbled.Message, "no verdict") {
		t.Errorf("garbled %+v", garbled)
	}

	// Still running: no verdict yet, the previous line stays.
	running := &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
		State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}}
	if _, ok := verdictFromPod(running); ok {
		t.Error("a running Pod has no verdict")
	}
}
