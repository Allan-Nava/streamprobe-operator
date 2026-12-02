// SPDX-License-Identifier: MIT

package controller

import (
	"errors"
	"testing"

	streamingv1alpha1 "github.com/Allan-Nava/streamprobe-operator/api/v1alpha1"
	"github.com/Allan-Nava/streamprobe-operator/internal/hls"
)

const (
	highURI = "high/index.m3u8"
	audio   = "audio"
)

func TestVariantSelector(t *testing.T) {
	low := hls.Variant{URI: "low/index.m3u8", Bandwidth: 800_000}
	mid := hls.Variant{URI: "mid/index.m3u8", Bandwidth: 1_600_000}
	high := hls.Variant{URI: highURI, Bandwidth: 2_400_000}
	audioV := hls.Variant{URI: audio + "/index.m3u8"} // no BANDWIDTH
	all := []hls.Variant{low, mid, high, audioV}
	i64 := func(v int64) *int64 { return &v }

	cases := []struct {
		name   string
		filter *streamingv1alpha1.VariantFilter
		want   []string
	}{
		{"no filter: every variant", nil, []string{"low", "mid", "high", audio}},
		{"from a bandwidth", &streamingv1alpha1.VariantFilter{MinBandwidth: i64(1_000_000)}, []string{"mid", "high"}},
		{"up to a bandwidth, bounds included", &streamingv1alpha1.VariantFilter{MaxBandwidth: i64(1_600_000)}, []string{"low", "mid"}},
		{"a range", &streamingv1alpha1.VariantFilter{MinBandwidth: i64(1_000_000), MaxBandwidth: i64(2_000_000)}, []string{"mid"}},
		{"a URI pattern", &streamingv1alpha1.VariantFilter{URIPattern: "^(low|high)/"}, []string{"low", "high"}},
		{"a pattern and a range, both must hold", &streamingv1alpha1.VariantFilter{URIPattern: "^(low|high)/", MinBandwidth: i64(1_000_000)}, []string{"high"}},
		{"a pattern alone keeps a variant without bandwidth", &streamingv1alpha1.VariantFilter{URIPattern: audio}, []string{audio}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sel, err := variantSelector(c.filter)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, v := range all {
				if sel == nil || sel(v) {
					got = append(got, v.URI[:len(v.URI)-len("/index.m3u8")])
				}
			}
			if len(got) != len(c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("got %v, want %v", got, c.want)
				}
			}
		})
	}
}

func TestVariantSelectorRefusesABadPattern(t *testing.T) {
	_, err := variantSelector(&streamingv1alpha1.VariantFilter{URIPattern: "(unclosed"})
	if _, ok := errors.AsType[*configError](err); !ok {
		t.Fatalf("want a configError, got %v", err)
	}
}
