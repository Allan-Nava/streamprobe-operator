/*
Copyright 2026 Allan Nava.

SPDX-License-Identifier: MIT
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Condition types and reasons of a StreamProbe.
const (
	// ConditionReady is True while the stream is live: the playlist answers, its media sequence
	// moves, and the live-edge segment is served.
	ConditionReady = "Ready"

	ReasonLive          = "Live"
	ReasonStale         = "Stale"
	ReasonEnded         = "Ended"
	ReasonFetchFailed   = "FetchFailed"
	ReasonSegmentFailed = "SegmentFailed"
	ReasonPending       = "Pending"
	// ReasonInvalidConfig: the probe cannot be made as configured (its headersFrom Secret
	// is missing or unreadable); the stream is not contacted.
	ReasonInvalidConfig = "InvalidConfig"
)

// Which variants of a multivariant playlist are checked (spec.variants).
const (
	VariantsFirst = "First"
	VariantsAll   = "All"
)

// StreamProbeSpec is the stream to watch and how often.
//
// The rules below are CEL (x-kubernetes-validations): the API server evaluates them on create
// and update, so a bad spec is refused with its message by kubectl apply instead of accepted and
// then silently corrected by the controller. They run after defaulting, so interval is always
// set; staleAfter is optional, hence has(). On an update, an unchanged field that broke a rule
// added later is let through (validation ratcheting), which is why evaluate keeps its own floor.
// There is no rule on timeout against interval: the default timeout (10s) is longer than the
// smallest interval (5s), and a check longer than its interval only means back-to-back checks.
// +kubebuilder:validation:XValidation:rule="!has(self.staleAfter) || duration(self.staleAfter) > duration(self.interval)",message="staleAfter must be longer than interval: with less, every check finds the stream Stale"
// +kubebuilder:validation:XValidation:rule="!has(self.variantFilter) || self.variants == 'All'",message="variantFilter needs variants: All"
type StreamProbeSpec struct {
	// url is the stream: an HLS playlist (a media playlist, or a multivariant one, in which case
	// the first variant is followed) or a DASH manifest (MPD), told apart by the content.
	// +kubebuilder:validation:Pattern=`^https?://`
	// +kubebuilder:validation:MaxLength=2048
	// +required
	URL string `json:"url"`

	// interval is how often the stream is checked. At least 5s.
	// +kubebuilder:default="30s"
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('5s')",message="interval must be at least 5s"
	// +optional
	Interval metav1.Duration `json:"interval,omitzero"`

	// timeout bounds one check: the playlist fetch, the variant's, and the segment's.
	// +kubebuilder:default="10s"
	// +optional
	Timeout metav1.Duration `json:"timeout,omitzero"`

	// staleAfter is how long the live edge may stand still before the stream is Stale.
	// Unset, it is three target durations, read from the playlist.
	// +optional
	StaleAfter *metav1.Duration `json:"staleAfter,omitempty"`

	// checkSegment asks the origin for the live-edge segment on every check. A playlist can
	// keep moving while the segments it lists return errors.
	// +kubebuilder:default=true
	// +optional
	CheckSegment *bool `json:"checkSegment,omitempty"`

	// variants is which variants of a multivariant playlist are checked. First: the first one
	// listed (one variant stands for the stream). All: every variant, each with its line in
	// status.variants, and Ready is the worst of them: a variant that stalls while the others
	// move is the classic encoder fault. On a media playlist both mean the URL itself.
	// +kubebuilder:validation:Enum=First;All
	// +kubebuilder:default=First
	// +optional
	Variants string `json:"variants,omitempty"`

	// variantFilter keeps some of the variants with variants: All: a bandwidth range and a URI
	// pattern, both optional; a variant is checked when it passes every one given. Variants left
	// out are not fetched at all, and the stream is as bad as the worst kept one.
	// +optional
	VariantFilter *VariantFilter `json:"variantFilter,omitempty"`

	// headersFrom sends request headers taken from a Secret, for an origin behind a token:
	// never the token in the spec.
	// +optional
	HeadersFrom *HeadersFrom `json:"headersFrom,omitempty"`

	// deepChecks run checks that need more than an HTTP GET (SP-16), each as a CronJob the
	// probe owns: segcheck reads what the segments contain, latencyprobe how the origin
	// answers a low-latency player. Their verdicts are in status.deepChecks; Ready stays the
	// HTTP check's.
	// +listType=map
	// +listMapKey=tool
	// +kubebuilder:validation:MaxItems=2
	// +optional
	DeepChecks []DeepCheck `json:"deepChecks,omitempty"`
}

// The tools a deep check can run.
const (
	ToolSegcheck     = "segcheck"
	ToolLatencyprobe = "latencyprobe"
)

// DeepCheck is one tool run on a schedule against the probe's url.
type DeepCheck struct {
	// tool is what runs: segcheck or latencyprobe.
	// +kubebuilder:validation:Enum=segcheck;latencyprobe
	// +required
	Tool string `json:"tool"`

	// schedule is when, in cron syntax (the CronJob's). Each run downloads media, so the
	// default is every fifteen minutes, not every interval.
	// +kubebuilder:default="*/15 * * * *"
	// +kubebuilder:validation:MinLength=9
	// +kubebuilder:validation:MaxLength=64
	// +optional
	Schedule string `json:"schedule,omitempty"`

	// args are extra flags for the tool (for segcheck after `check <url>`, for latencyprobe
	// before the url), e.g. ["--segments=4", "--renditions=2"]. The url and --summary-file
	// are the operator's.
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:MaxLength=256
	// +optional
	Args []string `json:"args,omitempty"`

	// image overrides the tool's image, pinned by the operator to a release that has
	// --summary-file.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Image string `json:"image,omitempty"`
}

// DeepCheckStatus is the last verdict of one deep check, read from its Pod's termination
// message.
type DeepCheckStatus struct {
	Tool string `json:"tool"`

	// cronJob is the name of the CronJob that runs it.
	// +optional
	CronJob string `json:"cronJob,omitempty"`

	// worst is the run's worst finding: OK, WARN, BAD or ERROR (ERROR also when the run itself
	// failed or left no verdict). Empty until a run has finished.
	// +optional
	Worst string `json:"worst,omitempty"`

	// problems counts the findings above OK.
	// +optional
	Problems int32 `json:"problems,omitempty"`

	// message is the worst problem, or what went wrong with the run.
	// +optional
	Message string `json:"message,omitempty"`

	// lastRunTime is when the run the verdict comes from finished.
	// +optional
	LastRunTime *metav1.Time `json:"lastRunTime,omitempty"`
}

// VariantFilter chooses the variants of a multivariant playlist that are checked (SP-18).
// +kubebuilder:validation:XValidation:rule="!has(self.minBandwidth) || !has(self.maxBandwidth) || self.minBandwidth <= self.maxBandwidth",message="minBandwidth must not be over maxBandwidth"
type VariantFilter struct {
	// minBandwidth keeps the variants whose BANDWIDTH is at least this, in bits per second. A
	// variant without BANDWIDTH never passes a bandwidth bound.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MinBandwidth *int64 `json:"minBandwidth,omitempty"`

	// maxBandwidth keeps the variants whose BANDWIDTH is at most this, in bits per second.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxBandwidth *int64 `json:"maxBandwidth,omitempty"`

	// uriPattern keeps the variants whose URI, as written in the multivariant playlist, matches
	// this regular expression (RE2, unanchored: use ^ and $ for the whole URI). A pattern that
	// does not compile makes the probe InvalidConfig.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	URIPattern string `json:"uriPattern,omitempty"`
}

// HeadersFrom names the Secret whose keys are header names and whose values are their
// values, e.g. a key "Authorization" with the value "Bearer …".
type HeadersFrom struct {
	// secretName is a Secret in the StreamProbe's own namespace. The operator reads it at
	// every check (a rotated token is used from the next one) and needs only get on Secrets.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required
	SecretName string `json:"secretName"`

	// allHosts sends the headers to every host the check reaches. Off (the default), they go
	// only to the url's host, so a token for the origin does not leak to a CDN that serves
	// the variants or the segments.
	// +optional
	AllHosts bool `json:"allHosts,omitempty"`
}

// VariantStatus is one variant, as the last check found it (spec.variants: All).
type VariantStatus struct {
	// uri is the variant's media playlist, as listed in the multivariant playlist.
	URI string `json:"uri"`

	// bandwidth is the variant's BANDWIDTH, in bits per second.
	// +optional
	Bandwidth int64 `json:"bandwidth,omitempty"`

	// resolution is the variant's RESOLUTION, e.g. 1280x720.
	// +optional
	Resolution string `json:"resolution,omitempty"`

	// reason is this variant's verdict: Live, Stale, Ended, FetchFailed or SegmentFailed.
	Reason string `json:"reason"`

	// message says why, in words.
	// +optional
	Message string `json:"message,omitempty"`

	// A pointer, here and in StreamProbeStatus: 0 is a real edge, and an int64 with omitempty
	// would drop it from the status (see liveEdge there).

	// liveEdge is the sequence number of the variant's last segment; 0 for a stream that has
	// just started.
	// +optional
	LiveEdge *int64 `json:"liveEdge,omitempty"`

	// lastAdvanceTime is when the variant's live edge was last seen moving.
	// +optional
	LastAdvanceTime *metav1.Time `json:"lastAdvanceTime,omitempty"`
}

// StreamProbeStatus is what the last checks found.
type StreamProbeStatus struct {
	// observedGeneration is the spec generation the status was written for.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// conditions: Ready, with reason Live, Stale, Ended, FetchFailed, SegmentFailed or Pending.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// lastCheckTime is when the stream was last checked.
	// +optional
	LastCheckTime *metav1.Time `json:"lastCheckTime,omitempty"`

	// lastAdvanceTime is when the live edge was last seen moving.
	// +optional
	LastAdvanceTime *metav1.Time `json:"lastAdvanceTime,omitempty"`

	// A pointer, like liveEdge below: 0 is the usual value of a stream that just started.

	// mediaSequence is #EXT-X-MEDIA-SEQUENCE at the last successful check.
	// +optional
	MediaSequence *int64 `json:"mediaSequence,omitempty"`

	// A pointer: nil is "never measured", 0 is segment 0. As an int64 with omitempty, a probe
	// whose first check saw segment 0 showed no edge at all, in the status and in the Edge
	// column (found by the e2e test, whose fake origin starts at 0).

	// liveEdge is the sequence number of the last segment listed: mediaSequence plus the
	// segments minus one. It is what "the stream moves" is measured on, because an EVENT
	// playlist keeps its media sequence and only appends segments. Absent until the first
	// successful check; 0 for a stream that has just started.
	// +optional
	LiveEdge *int64 `json:"liveEdge,omitempty"`

	// targetDurationSeconds is #EXT-X-TARGETDURATION at the last successful check.
	// +optional
	TargetDurationSeconds int32 `json:"targetDurationSeconds,omitempty"`

	// playlistURL is the media playlist read: the url, or its first variant.
	// +optional
	PlaylistURL string `json:"playlistURL,omitempty"`

	// playlistLatencyMilliseconds is the time to fetch the media playlist.
	// +optional
	PlaylistLatencyMilliseconds int64 `json:"playlistLatencyMilliseconds,omitempty"`

	// segmentStatus is the HTTP status of the live-edge segment; 0 when it was not checked or
	// the request failed.
	// +optional
	SegmentStatus int32 `json:"segmentStatus,omitempty"`

	// consecutiveFailures counts the checks in a row that could not read the playlist.
	// +optional
	ConsecutiveFailures int32 `json:"consecutiveFailures,omitempty"`

	// variants has one line per variant when spec.variants is All; empty otherwise.
	// +listType=map
	// +listMapKey=uri
	// +optional
	Variants []VariantStatus `json:"variants,omitempty"`

	// lastError is the error of the last failed check, empty after a good one.
	// +optional
	LastError string `json:"lastError,omitempty"`

	// deepChecks is one line per spec.deepChecks entry (SP-16).
	// +listType=map
	// +listMapKey=tool
	// +optional
	DeepChecks []DeepCheckStatus `json:"deepChecks,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=sp
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.spec.url`,priority=1
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Edge",type=integer,JSONPath=`.status.liveEdge`
// +kubebuilder:printcolumn:name="Advanced",type=date,JSONPath=`.status.lastAdvanceTime`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// StreamProbe watches one live HLS or DASH stream: is its playlist (or MPD) moving, and does
// the origin serve its live edge.
type StreamProbe struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of StreamProbe
	// +required
	Spec StreamProbeSpec `json:"spec"`

	// status defines the observed state of StreamProbe
	// +optional
	Status StreamProbeStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// StreamProbeList contains a list of StreamProbe
type StreamProbeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []StreamProbe `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &StreamProbe{}, &StreamProbeList{})
		return nil
	})
}
