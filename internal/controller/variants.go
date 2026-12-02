// SPDX-License-Identifier: MIT

package controller

import (
	"fmt"
	"regexp"

	streamingv1alpha1 "github.com/Allan-Nava/streamprobe-operator/api/v1alpha1"
	"github.com/Allan-Nava/streamprobe-operator/internal/hls"
)

// variantSelector turns spec.variantFilter into the prober's Select (SP-18): nil without a
// filter (every variant). A variant passes when it meets every bound given; one without
// BANDWIDTH never meets a bandwidth bound, since nothing says where it stands. The API server
// checks the range (CEL) but cannot compile an RE2 pattern, so a bad one is a configError here:
// InvalidConfig, and the stream is not contacted.
func variantSelector(f *streamingv1alpha1.VariantFilter) (func(hls.Variant) bool, error) {
	if f == nil {
		return nil, nil
	}
	var re *regexp.Regexp
	if f.URIPattern != "" {
		var err error
		if re, err = regexp.Compile(f.URIPattern); err != nil {
			return nil, &configError{fmt.Sprintf("variantFilter.uriPattern: %v", err)}
		}
	}
	return func(v hls.Variant) bool {
		if f.MinBandwidth != nil && (v.Bandwidth == 0 || v.Bandwidth < *f.MinBandwidth) {
			return false
		}
		if f.MaxBandwidth != nil && (v.Bandwidth == 0 || v.Bandwidth > *f.MaxBandwidth) {
			return false
		}
		return re == nil || re.MatchString(v.URI)
	}, nil
}
