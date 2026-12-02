//go:build e2e
// +build e2e

/*
Copyright 2026 Allan Nava.

SPDX-License-Identifier: MIT
*/

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Allan-Nava/streamprobe-operator/test/utils"
)

// namespace where the project is deployed in
const namespace = "streamprobe-operator-system"

// serviceAccountName created for the project
const serviceAccountName = "streamprobe-operator-controller-manager"

// metricsServiceName is the name of the metrics service of the project
const metricsServiceName = "streamprobe-operator-controller-manager-metrics-service"

// metricsRoleBindingName is the name of the RBAC that will be created to allow get the metrics data
const metricsRoleBindingName = "streamprobe-operator-metrics-binding"

var _ = Describe("Manager", Ordered, func() {
	var controllerPodName string

	// Before running the tests, set up the environment by creating the namespace,
	// enforce the restricted security policy to the namespace, installing CRDs,
	// and deploying the controller.
	BeforeAll(func() {
		By("creating manager namespace")
		cmd := exec.Command("kubectl", "create", "ns", namespace)
		_, err := utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred(), "Failed to create namespace")

		By("labeling the namespace to enforce the restricted security policy")
		cmd = exec.Command("kubectl", "label", "--overwrite", "ns", namespace,
			"pod-security.kubernetes.io/enforce=restricted")
		_, err = utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred(), "Failed to label namespace with restricted policy")

		By("installing CRDs")
		cmd = exec.Command("make", "install")
		_, err = utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred(), "Failed to install CRDs")

		By("deploying the controller-manager")
		cmd = exec.Command("make", "deploy", fmt.Sprintf("IMG=%s", managerImage))
		_, err = utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred(), "Failed to deploy the controller-manager")
	})

	// After all tests have been executed, clean up by undeploying the controller, uninstalling CRDs,
	// and deleting the namespace.
	AfterAll(func() {
		By("cleaning up the curl pod for metrics")
		cmd := exec.Command("kubectl", "delete", "pod", "curl-metrics", "-n", namespace)
		_, _ = utils.Run(cmd)

		By("undeploying the controller-manager")
		cmd = exec.Command("make", "undeploy")
		_, _ = utils.Run(cmd)

		By("uninstalling CRDs")
		cmd = exec.Command("make", "uninstall")
		_, _ = utils.Run(cmd)

		By("removing manager namespace")
		cmd = exec.Command("kubectl", "delete", "ns", namespace)
		_, _ = utils.Run(cmd)
	})

	// After each test, check for failures and collect logs, events,
	// and pod descriptions for debugging.
	AfterEach(func() {
		specReport := CurrentSpecReport()
		if specReport.Failed() {
			By("Fetching controller manager pod logs")
			cmd := exec.Command("kubectl", "logs", controllerPodName, "-n", namespace)
			controllerLogs, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(GinkgoWriter, "Controller logs:\n %s", controllerLogs)
			} else {
				_, _ = fmt.Fprintf(GinkgoWriter, "Failed to get Controller logs: %s", err)
			}

			By("Fetching Kubernetes events")
			cmd = exec.Command("kubectl", "get", "events", "-n", namespace, "--sort-by=.lastTimestamp")
			eventsOutput, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(GinkgoWriter, "Kubernetes events:\n%s", eventsOutput)
			} else {
				_, _ = fmt.Fprintf(GinkgoWriter, "Failed to get Kubernetes events: %s", err)
			}

			By("Fetching curl-metrics logs")
			cmd = exec.Command("kubectl", "logs", "curl-metrics", "-n", namespace)
			metricsOutput, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(GinkgoWriter, "Metrics logs:\n %s", metricsOutput)
			} else {
				_, _ = fmt.Fprintf(GinkgoWriter, "Failed to get curl-metrics logs: %s", err)
			}

			By("Fetching controller manager pod description")
			cmd = exec.Command("kubectl", "describe", "pod", controllerPodName, "-n", namespace)
			podDescription, err := utils.Run(cmd)
			if err == nil {
				fmt.Println("Pod description:\n", podDescription)
			} else {
				fmt.Println("Failed to describe controller pod")
			}
		}
	})

	SetDefaultEventuallyTimeout(2 * time.Minute)
	SetDefaultEventuallyPollingInterval(time.Second)

	Context("Manager", func() {
		It("should run successfully", func() {
			By("validating that the controller-manager pod is running as expected")
			verifyControllerUp := func(g Gomega) {
				By("getting the name of the controller-manager pod")
				cmd := exec.Command("kubectl", "get",
					"pods", "-l", "control-plane=controller-manager",
					"-o", "go-template={{ range .items }}"+
						"{{ if not .metadata.deletionTimestamp }}"+
						"{{ .metadata.name }}"+
						"{{ \"\\n\" }}{{ end }}{{ end }}",
					"-n", namespace,
				)

				podOutput, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred(), "Failed to retrieve controller-manager pod information")
				podNames := utils.GetNonEmptyLines(podOutput)
				g.Expect(podNames).To(HaveLen(1), "expected 1 controller pod running")
				controllerPodName = podNames[0]
				g.Expect(controllerPodName).To(ContainSubstring("controller-manager"))

				By("validating the pod's status")
				cmd = exec.Command("kubectl", "get",
					"pods", controllerPodName, "-o", "jsonpath={.status.phase}",
					"-n", namespace,
				)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("Running"), "Incorrect controller-manager pod status")
			}
			Eventually(verifyControllerUp).Should(Succeed())
		})

		It("should ensure the metrics endpoint is serving metrics", func() {
			By("creating a ClusterRoleBinding for the service account to allow access to metrics")
			cmd := exec.Command("kubectl", "create", "clusterrolebinding", metricsRoleBindingName,
				"--clusterrole=streamprobe-operator-metrics-reader",
				fmt.Sprintf("--serviceaccount=%s:%s", namespace, serviceAccountName),
			)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create ClusterRoleBinding")

			By("validating that the metrics service is available")
			cmd = exec.Command("kubectl", "get", "service", metricsServiceName, "-n", namespace)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Metrics service should exist")

			By("getting the service account token")
			token, err := serviceAccountToken()
			Expect(err).NotTo(HaveOccurred())
			Expect(token).NotTo(BeEmpty())

			By("ensuring the controller pod is ready")
			verifyControllerPodReady := func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "pod", controllerPodName, "-n", namespace,
					"-o", "jsonpath={.status.conditions[?(@.type=='Ready')].status}")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("True"), "Controller pod not ready")
			}
			Eventually(verifyControllerPodReady, 3*time.Minute, time.Second).Should(Succeed())

			By("verifying that the controller manager is serving the metrics server")
			verifyMetricsServerStarted := func(g Gomega) {
				cmd := exec.Command("kubectl", "logs", controllerPodName, "-n", namespace)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(ContainSubstring("Serving metrics server"),
					"Metrics server not yet started")
			}
			Eventually(verifyMetricsServerStarted, 3*time.Minute, time.Second).Should(Succeed())

			// +kubebuilder:scaffold:e2e-metrics-webhooks-readiness

			By("creating the curl-metrics pod to access the metrics endpoint")
			cmd = curlMetricsPod("curl-metrics", token)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create curl-metrics pod")

			By("waiting for the curl-metrics pod to complete.")
			verifyCurlUp := func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "pods", "curl-metrics",
					"-o", "jsonpath={.status.phase}",
					"-n", namespace)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("Succeeded"), "curl pod in wrong status")
			}
			Eventually(verifyCurlUp, 5*time.Minute).Should(Succeed())

			By("getting the metrics by checking curl-metrics logs")
			verifyMetricsAvailable := func(g Gomega) {
				metricsOutput, err := getMetricsOutput()
				g.Expect(err).NotTo(HaveOccurred(), "Failed to retrieve logs from curl pod")
				g.Expect(metricsOutput).NotTo(BeEmpty())
				g.Expect(metricsOutput).To(ContainSubstring("< HTTP/1.1 200 OK"))
			}
			Eventually(verifyMetricsAvailable, 2*time.Minute).Should(Succeed())
		})

		// +kubebuilder:scaffold:e2e-webhooks-checks

		It("runs a deep check as an owned CronJob and reads its verdict from the Pod (SP-16)", func() {
			const ns, probe = "deep-check", "deep"
			By("starting a fake live HLS origin in the cluster")
			_, err := utils.Run(exec.Command("kubectl", "create", "ns", ns))
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { _, _ = utils.Run(exec.Command("kubectl", "delete", "ns", ns, "--wait=false")) })
			_, err = utils.Run(exec.Command("kubectl", "apply", "-n", ns, "-f", "test/e2e/testdata/fake-hls.yaml"))
			Expect(err).NotTo(HaveOccurred())
			_, err = utils.Run(exec.Command("kubectl", "rollout", "status", "-n", ns, "deploy/fake-hls", "--timeout=3m"))
			Expect(err).NotTo(HaveOccurred(), "the fake origin did not start")

			By("creating a StreamProbe with a segcheck deep check every minute")
			cmd := exec.Command("kubectl", "apply", "-n", ns, "-f", "-")
			cmd.Stdin = strings.NewReader(fmt.Sprintf(`apiVersion: streaming.allan-nava.github.io/v1alpha1
kind: StreamProbe
metadata:
  name: %s
spec:
  url: http://fake-hls.%s.svc.cluster.local:8080/live.m3u8
  deepChecks:
    - tool: segcheck
      schedule: "* * * * *"
      args: ["--segments=2"]
`, probe, ns))
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("waiting for the owned CronJob")
			Eventually(func(g Gomega) {
				out, err := utils.Run(exec.Command("kubectl", "get", "cronjob", probe+"-segcheck", "-n", ns,
					"-o", "jsonpath={.metadata.ownerReferences[0].kind}"))
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(out).To(Equal("StreamProbe"))
			}).Should(Succeed())

			By("waiting for a run's verdict in status.deepChecks")
			// The fake origin's segments are not real media, so the verdict is whatever segcheck
			// finds there; what is under test is that one comes back through the Pod.
			Eventually(func(g Gomega) {
				out, err := utils.Run(exec.Command("kubectl", "get", "streamprobe", probe, "-n", ns,
					"-o", "jsonpath={.status.deepChecks[0].worst}"))
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(out).To(BeElementOf("OK", "WARN", "BAD", "ERROR"))
			}, 4*time.Minute, 5*time.Second).Should(Succeed())
			out, err := utils.Run(exec.Command("kubectl", "get", "streamprobe", probe, "-n", ns,
				"-o", "jsonpath={.status.deepChecks[0].message}"))
			Expect(err).NotTo(HaveOccurred())
			Expect(out).NotTo(ContainSubstring("left no verdict"), "the summary must reach the termination message")

			By("deleting the probe: the garbage collector takes the CronJob")
			_, err = utils.Run(exec.Command("kubectl", "delete", "streamprobe", probe, "-n", ns))
			Expect(err).NotTo(HaveOccurred())
			Eventually(func(g Gomega) {
				_, err := utils.Run(exec.Command("kubectl", "get", "cronjob", probe+"-segcheck", "-n", ns))
				g.Expect(err).To(HaveOccurred())
			}).Should(Succeed())
		})

		It("watches a live stream: Live while it moves, Stale when it stops", func() {
			const ns = "streamprobe-e2e"
			const probe = "fake-live"

			By("starting a fake live HLS origin in the cluster")
			_, err := utils.Run(exec.Command("kubectl", "create", "ns", ns))
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { _, _ = utils.Run(exec.Command("kubectl", "delete", "ns", ns, "--wait=false")) })
			_, err = utils.Run(exec.Command("kubectl", "apply", "-n", ns, "-f", "test/e2e/testdata/fake-hls.yaml"))
			Expect(err).NotTo(HaveOccurred())
			_, err = utils.Run(exec.Command("kubectl", "rollout", "status", "-n", ns, "deploy/fake-hls", "--timeout=3m"))
			Expect(err).NotTo(HaveOccurred(), "the fake origin did not start")

			By("creating a StreamProbe for it, checked every 5 seconds")
			cmd := exec.Command("kubectl", "apply", "-n", ns, "-f", "-")
			cmd.Stdin = strings.NewReader(fmt.Sprintf(`apiVersion: streaming.allan-nava.github.io/v1alpha1
kind: StreamProbe
metadata:
  name: %s
spec:
  url: http://fake-hls.%s.svc.cluster.local:8080/live.m3u8
  interval: 5s
`, probe, ns))
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			reason := func(g Gomega) string {
				out, err := utils.Run(exec.Command("kubectl", "get", "streamprobe", probe, "-n", ns,
					"-o", `jsonpath={.status.conditions[?(@.type=="Ready")].reason}`))
				g.Expect(err).NotTo(HaveOccurred())
				return out
			}

			By("waiting for Ready=True, reason Live")
			Eventually(reason).Should(Equal("Live"))
			out, err := utils.Run(exec.Command("kubectl", "get", "streamprobe", probe, "-n", ns,
				"-o", "jsonpath={.status.liveEdge}"))
			Expect(err).NotTo(HaveOccurred())
			Expect(out).NotTo(BeEmpty())

			By("freezing the stream: the playlist keeps answering, the live edge stops")
			_, err = utils.Run(exec.Command("kubectl", "exec", "-n", ns, "deploy/fake-hls", "--",
				"python", "-c", "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8080/stop').read()"))
			Expect(err).NotTo(HaveOccurred())

			By("waiting for Ready=False, reason Stale")
			Eventually(reason).Should(Equal("Stale"))

			By("checking one event per change of verdict, not one per check")
			Eventually(func(g Gomega) {
				out, err := utils.Run(exec.Command("kubectl", "get", "events", "-n", ns,
					"--field-selector", "involvedObject.name="+probe, "-o", "jsonpath={.items[*].reason}"))
				g.Expect(err).NotTo(HaveOccurred())
				// A first check can land before the Service answers and record FetchFailed: that is
				// a real change of verdict, so it is allowed. What is not allowed is a reason twice:
				// with a check every 5 seconds, an event per check would repeat Live.
				reasons := strings.Fields(out)
				g.Expect(reasons).To(ContainElements("Live", "Stale"))
				seen := map[string]int{}
				for _, r := range reasons {
					seen[r]++
				}
				for r, n := range seen {
					g.Expect(n).To(Equal(1), "event %s recorded %d times", r, n)
				}
			}).Should(Succeed())

			By("reading the probe's metrics from the manager")
			token, err := serviceAccountToken()
			Expect(err).NotTo(HaveOccurred())
			_, err = utils.Run(curlMetricsPod("curl-streamprobe", token))
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() {
				_, _ = utils.Run(exec.Command("kubectl", "delete", "pod", "curl-streamprobe", "-n", namespace))
			})
			Eventually(func(g Gomega) {
				out, err := utils.Run(exec.Command("kubectl", "get", "pod", "curl-streamprobe", "-n", namespace,
					"-o", "jsonpath={.status.phase}"))
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(out).To(Equal("Succeeded"))
			}, 3*time.Minute).Should(Succeed())
			metrics, err := utils.Run(exec.Command("kubectl", "logs", "curl-streamprobe", "-n", namespace))
			Expect(err).NotTo(HaveOccurred())
			labels := fmt.Sprintf(`name="%s",namespace="%s"`, probe, ns)
			Expect(metrics).To(ContainSubstring("streamprobe_ready{" + labels + "} 0"))
			Expect(metrics).To(MatchRegexp(`streamprobe_checks_total\{` + labels + `,reason="Live"\} [1-9]`))
			Expect(metrics).To(MatchRegexp(`streamprobe_checks_total\{` + labels + `,reason="Stale"\} [1-9]`))
		})
	})
})

// serviceAccountToken returns a token for the specified service account in the given namespace.
// It uses the Kubernetes TokenRequest API to generate a token by directly sending a request
// and parsing the resulting token from the API response.
func serviceAccountToken() (string, error) {
	const tokenRequestRawString = `{
		"apiVersion": "authentication.k8s.io/v1",
		"kind": "TokenRequest"
	}`

	By("creating temporary file to store the token request")
	secretName := fmt.Sprintf("%s-token-request", serviceAccountName)
	tokenRequestFile := filepath.Join("/tmp", secretName)
	err := os.WriteFile(tokenRequestFile, []byte(tokenRequestRawString), os.FileMode(0o644))
	if err != nil {
		return "", err
	}

	var out string
	verifyTokenCreation := func(g Gomega) {
		By("executing kubectl command to create the token")
		cmd := exec.Command("kubectl", "create", "--raw", fmt.Sprintf(
			"/api/v1/namespaces/%s/serviceaccounts/%s/token",
			namespace,
			serviceAccountName,
		), "-f", tokenRequestFile)

		output, err := cmd.CombinedOutput()
		g.Expect(err).NotTo(HaveOccurred())

		By("parsing the JSON output to extract the token")
		var token tokenRequest
		err = json.Unmarshal(output, &token)
		g.Expect(err).NotTo(HaveOccurred())

		out = token.Status.Token
	}
	Eventually(verifyTokenCreation).Should(Succeed())

	return out, err
}

// getMetricsOutput retrieves and returns the logs from the curl pod used to access the metrics endpoint.
func getMetricsOutput() (string, error) {
	By("getting the curl-metrics logs")
	cmd := exec.Command("kubectl", "logs", "curl-metrics", "-n", namespace)
	return utils.Run(cmd)
}

// tokenRequest is a simplified representation of the Kubernetes TokenRequest API response,
// containing only the token field that we need to extract.
type tokenRequest struct {
	Status struct {
		Token string `json:"token"`
	} `json:"status"`
}

// curlMetricsPod is the command that starts a pod which reads the manager's metrics endpoint once,
// with the service account's token, and prints them to its log.
func curlMetricsPod(name, token string) *exec.Cmd {
	return exec.Command("kubectl", "run", name, "--restart=Never",
		"--namespace", namespace,
		"--image=curlimages/curl:latest",
		"--overrides",
		fmt.Sprintf(`{
			"spec": {
				"containers": [{
					"name": "curl",
					"image": "curlimages/curl:latest",
					"command": ["/bin/sh", "-c"],
					"args": [
						"for i in $(seq 1 30); do curl -v -k -H 'Authorization: Bearer %s' https://%s.%s.svc.cluster.local:8443/metrics && exit 0 || sleep 2; done; exit 1"
					],
					"securityContext": {
						"readOnlyRootFilesystem": true,
						"allowPrivilegeEscalation": false,
						"capabilities": {
							"drop": ["ALL"]
						},
						"runAsNonRoot": true,
						"runAsUser": 1000,
						"seccompProfile": {
							"type": "RuntimeDefault"
						}
					}
				}],
				"serviceAccountName": "%s"
			}
		}`, token, metricsServiceName, namespace, serviceAccountName))
}
