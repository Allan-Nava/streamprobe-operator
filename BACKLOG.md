# Backlog — streamprobe-operator

Single source of truth for planned work. Items keep a stable `SP-n` id; ROADMAP.md is
generated from this file (`npx backlogsync roadmap`) and the GitHub issues and milestones
follow it on push to main.

```
## v0.2.0 — Title <!-- ms: phase=next -->

- [ ] **SP-99 — Short name**: what it is, why, what it touches. <!-- sp: prio=high size=M labels=controller -->
```

## v0.1.0 — A probe that reconciles <!-- ms: phase=shipped -->

The smallest operator that is useful: one custom resource per stream, checked on an interval
by the controller itself, the result in the status, events and metrics.

- [x] **SP-1 — The StreamProbe API**: `streaming.allan-nava.github.io/v1alpha1`, spec `url`,
  `interval`, `timeout`, `staleAfter`, `checkSegment`, with CRD defaults and validation (http(s)
  only); status with the Ready condition, the live edge, latencies and failures; printer columns
  and the short name `sp`. <!-- sp: prio=high size=M labels=api ver=main -->
- [x] **SP-2 — The HLS check**: a minimal playlist parser (target duration, media sequence,
  segments, end list, variants) and a prober that follows the first variant and asks the origin
  for the live-edge segment, reading only its first bytes. <!-- sp: prio=high size=M labels=probe ver=main -->
- [x] **SP-3 — The reconcile loop**: periodic work in a level-based controller: check when the
  interval has passed or the spec changed, requeue for the next check, ignore its own status
  writes (generation predicate). Ready is Live, Stale, Ended, FetchFailed or SegmentFailed, from a
  pure `evaluate` function; "moving" is measured on the live edge, so EVENT playlists count. One
  event per change of verdict, not per check. <!-- sp: prio=high size=M labels=controller ver=main -->
- [x] **SP-4 — Metrics**: `streamprobe_ready`, `streamprobe_live_edge`,
  `streamprobe_seconds_since_advance`, `streamprobe_playlist_fetch_seconds`,
  `streamprobe_checks_total`, dropped when a probe is deleted. <!-- sp: prio=med size=S labels=observability ver=main -->
- [x] **SP-5 — Tests**: table tests of every rule of `evaluate`, the parser and the prober
  against `httptest`, and an envtest suite (a real kube-apiserver and etcd, no cluster) for the
  CRD defaults and validation and the reconcile loop with a fake prober and clock. <!-- sp: prio=high size=M labels=ci ver=main -->

## v0.2.0 — On a real cluster <!-- ms: phase=shipped -->

From envtest to a cluster: the image, the install, and a test that runs the operator for real.

- [x] **SP-6 — End-to-end on kind**: the kubebuilder e2e suite green in CI on a kind cluster,
  plus a test that applies a StreamProbe against a stream served inside the cluster and waits
  for Ready=True, then stops the stream and waits for Stale. Done: a fake live origin
  (`test/e2e/testdata/fake-hls.yaml`, stdlib Python in a ConfigMap, 1-second segments, `GET
  /stop` freezes it); the test waits for Live, freezes it, waits for Stale, and checks the two
  events and the probe's series on the manager's metrics endpoint. <!-- sp: prio=high size=M labels=ci ver=main -->
- [x] **SP-7 — Image and releases**: multi-arch image (amd64, arm64) on GHCR from a tag, the
  CRD and the install manifest (`make build-installer`) attached to the GitHub release. Done in
  `image.yml`: `:main` and `:sha-<commit>` on every push to main, `:X.Y.Z`, `:X.Y`, `:latest` and
  a release with `install.yaml` on a tag; the builder cross-compiles instead of running under
  QEMU. <!-- sp: prio=high size=M labels=deploy,ci ver=main -->
- [x] **SP-8 — Helm chart**: a chart for the operator (CRD, RBAC, Deployment, metrics Service),
  linted and installed on kind in CI, published as an OCI artifact on GHCR. Done: `dist/chart/`
  generated from `config/` by kubebuilder's helm plugin; `test-chart.yml` lints it, installs it on
  kind and waits for a StreamProbe on the fake origin to be Live; a tag pushes it to
  `oci://ghcr.io/allan-nava/charts/streamprobe-operator` with the release's version, and the empty
  image tag makes it install the image of that version. <!-- sp: prio=med size=M labels=deploy ver=main -->
- [x] **SP-19 — nava-ui follows the kit's releases**: the documentation pages load nava-ui
  from jsDelivr at a fixed tag, which nothing updated (Dependabot sees no manifest). Done: the
  pages on v0.11.0 (its table fix applies to `reference.html` on phones), and
  `nava-ui-update.yml`, weekly, puts a newer release on a branch `nava-ui/<tag>` and opens a pull
  request, or an issue with the link when Actions may not open pull requests. <!-- sp: prio=low size=S labels=docs,ci ver=main -->
- [x] **SP-20 — Dependency alerts**: 8 Dependabot alerts, all indirect modules pulled in by the
  Kubernetes libraries: gRPC (two high: an xDS crash, HTTP/2 memory exhaustion) and
  OpenTelemetry. Done: gRPC 1.83.2 and OpenTelemetry 1.47.0, the first versions that fix them
  all, with what they pull along; `make test` and `make lint` green. `.github/dependabot.yml`
  proposes Go modules (Kubernetes ones grouped), actions and the Docker base images weekly, so
  they do not pile up again. <!-- sp: prio=high size=S labels=deps,ci ver=main -->
- [x] **SP-21 — A live edge of 0 vanished from the status**: `liveEdge` and `mediaSequence` were
  `int64` with `omitempty`, so a probe whose first check saw segment 0 (a stream that has just
  started) had no edge in its status nor in the Edge column. The e2e test caught it on main
  after #22, when the operator checked the fake origin within its first second. Done: both are
  `*int64` (nil is "never measured"), `evaluate` reads the previous edge with `ptr.Deref(…, 0)`,
  which also reads right a status written before the change, and a table row covers a first
  check at segment 0. <!-- sp: prio=high size=S labels=api,controller ver=main -->

## v0.3.0 — Seen from Grafana <!-- ms: phase=shipped -->

- [x] **SP-10 — ServiceMonitor and alerts**: a ServiceMonitor for the Prometheus Operator and a
  PrometheusRule: a stream not Ready for N minutes, a playlist slower than its target duration.
  Done: the chart's ServiceMonitor (kubebuilder's) plus a PrometheusRule from
  `dist/chart/files/streamprobe.rules.yaml`: StreamNotLive (5m), StreamPlaylistSlow (p95 over
  1 s for 10m; a fixed second, since the target duration is not a metric), StreamprobeDown.
  `promtool test rules` in CI, and the chart installed with them on kind against the Prometheus
  Operator's CRDs. <!-- sp: prio=med size=S labels=observability ver=main -->
- [x] **SP-11 — Dashboard**: a Grafana dashboard as JSON in the repository (and the chart):
  live/not live per stream, the live edge over time, playlist latency percentiles. Done:
  `dist/chart/files/streamprobe-dashboard.json`, nine panels with namespace and stream filters,
  a ConfigMap for Grafana's sidecar behind `grafana.dashboard.enabled`; CI parses every query
  with promtool (`test/grafana/dashboard_queries.py`) and installs the ConfigMap on kind. Not yet
  looked at in a real Grafana. <!-- sp: prio=low size=S labels=observability ver=main -->

## v0.3.1 — On the Raspberry Pi <!-- ms: phase=next -->

v0.2.0 and v0.3.0 ship together as the v0.3.0 release, without this item: everything it needs
is in the repository, what is left is running it on the Pi, and the fixes that turns up.

- [ ] **SP-9 — Running on the Raspberry Pi**: k3s on the Pi 4, the operator installed by
  ArgoCD from this repository, a few public live streams probed around the clock; the steps in
  `docs/`. Ready in the repository, not yet run on the Pi: `deploy/argocd/` (the operator from
  `dist/chart`, the streams from `deploy/probes/`), three test streams, and the guide
  `docs/raspberry-pi.html` (k3s without Traefik next to Docker, Argo CD core, metrics). Done
  when the probes are Live on the Pi. <!-- sp: prio=med size=M labels=deploy,docs -->

## v0.4.0 — Probes that know more <!-- ms: phase=shipped -->

- [x] **SP-12 — Every variant**: check all the variants of a multivariant playlist, or the ones
  chosen by bandwidth or name, each with its own status line; a variant that stalls while the
  others move is the classic encoder fault. Done for all of them: `spec.variants: All` (default
  `First`), a line per variant in `status.variants` with bandwidth and resolution, Ready as the
  worst variant naming it, `streamprobe_variant_ready`; checked on the Unified Streaming demo
  (two variants, both live). Choosing some variants is SP-18. <!-- sp: prio=med size=M labels=probe,api ver=main -->
- [x] **SP-13 — Headers from a Secret**: `spec.headersFrom` (a Secret's keys as request
  headers) for origins behind a token, never the token in the spec. Done: `headersFrom.secretName`
  in the probe's namespace, read uncached with `mgr.GetAPIReader()` so RBAC is only `get` on
  Secrets (a cached read needs list and watch on all of them) and a rotated token is used at
  the next check; headers go to the URL's host only unless `allHosts`; a missing or invalid
  Secret (bad key, line break in a value) is `InvalidConfig` and the stream is not contacted;
  values never in the status, events or logs. <!-- sp: prio=med size=S labels=api,probe ver=main -->
- [x] **SP-14 — CEL validation**: `x-kubernetes-validations` on the spec (interval at least 5s,
  timeout shorter than interval, staleAfter longer than interval), so a bad value is refused by
  the API server instead of corrected in code. Done: an interval under 5s and a `staleAfter` not
  longer than the interval are refused with their message, tested in envtest; the code keeps its
  floor for objects stored before (validation ratcheting). No rule on timeout: the default 10s is
  longer than the smallest interval, and a long check only means back-to-back checks. <!-- sp: prio=low size=S labels=api ver=main -->
- [x] **SP-18 — Choose the variants**: with `variants: All`, a filter by bandwidth range or by URI
  pattern, so a stream with twelve renditions can watch the three that matter. Done:
  `spec.variantFilter` (`minBandwidth`, `maxBandwidth`, `uriPattern`), every bound given must
  hold; CEL refuses it without `variants: All` and a range upside down; the controller compiles
  the RE2 pattern (InvalidConfig when it cannot) and hands the prober a `Select`, which skips the
  other variants before fetching them; none passing is FetchFailed. <!-- sp: prio=low size=S labels=probe,api ver=main -->
- [x] **SP-15 — DASH**: the same checks on an MPD: `availabilityStartTime`, the segment
  timeline's last entry as the live edge. Done: `internal/dash` (stdlib XML), recognised by the
  response's content, the last Period's first video Representation through its
  SegmentTemplate: a SegmentTimeline's last segment by `$Number$` or by `$Time$` over its
  duration (open-ended `r="-1"` counted up to now), or with only a `duration` the number from
  `availabilityStartTime` and the clock; BaseURLs at every level, `%0Nd` widths, `static` is
  Ended with its own message; SegmentBase and SegmentList refused. Mapped onto the HLS terms,
  so `evaluate` keeps its rules. Not yet: a DASH origin in the e2e suite, and the other
  Representations as variants. <!-- sp: prio=low size=L labels=probe ver=main -->

## v0.5.0 — Probes as workloads <!-- ms: phase=shipped -->

- [x] **SP-16 — A probe Pod per stream**: for checks that need more than an HTTP GET (low-latency
  HLS with latencyprobe, segment contents with segcheck), the controller owns a Deployment per
  StreamProbe (owner references, garbage collection, rollout on spec change) and reads its
  results back. Done as `spec.deepChecks`: a CronJob per tool rather than a Deployment, since
  both tools are one-shot commands; created with CreateOrUpdate and an owner reference (garbage
  collected with the probe, put back if deleted by hand); the verdict read from the Pod's
  termination message, which each tool now writes with `--summary-file` (segcheck SC-107,
  latencyprobe); Pods watched by label and cached only when labelled, no `pods/log`, no token in
  the Pod; `status.deepChecks`, `DeepCheck<WORST>` events, `streamprobe_deep_check_worst` and a
  dashboard panel. The e2e suite runs a segcheck deep check on kind against the fake
  origin and waits for its verdict and for the garbage collector. Not yet: `headersFrom` passed
  to the tools. <!-- sp: prio=low size=L labels=controller ver=main -->

## v0.5.1 — Written up <!-- ms: phase=later -->

v0.4.0 and v0.5.0 ship together as the v0.5.0 release, without this item: it is a post on the
site, not code.

- [ ] **SP-17 — Write-up**: a post on allan-nava.github.io: how a periodic check fits a
  level-based reconcile loop, and what Nomad did differently. <!-- sp: prio=low size=S labels=docs -->
