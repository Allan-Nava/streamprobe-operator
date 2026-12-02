// SPDX-License-Identifier: MIT

package probe

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Allan-Nava/streamprobe-operator/internal/hls"
)

func server(t *testing.T, routes map[string]func(w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h, ok := routes[r.URL.Path]; ok {
			h(w)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func body(s string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) { _, _ = w.Write([]byte(s)) }
}

const (
	indexPath    = "/index.m3u8"
	masterPath   = "/live/master.m3u8"
	lowIndexPath = "/live/low/index.m3u8"
)

const media = "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:7\n#EXTINF:6,\nseg7.ts\n#EXTINF:6,\nseg8.ts\n"

func TestCheckFollowsTheFirstVariantAndAsksForTheLiveEdge(t *testing.T) {
	srv := server(t, map[string]func(http.ResponseWriter){
		masterPath:          body("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nlow/index.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=2\nhigh/index.m3u8\n"),
		lowIndexPath:        body(media),
		"/live/low/seg8.ts": body("segment"),
	})
	r, err := (&HTTPProber{}).Check(context.Background(), srv.URL+masterPath, Options{CheckSegment: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.PlaylistURL != srv.URL+"/live/low/index.m3u8" {
		t.Errorf("PlaylistURL = %s", r.PlaylistURL)
	}
	if r.MediaSequence != 7 || r.TargetDuration != 6 || r.Segments != 2 {
		t.Errorf("got sequence %d target %d segments %d", r.MediaSequence, r.TargetDuration, r.Segments)
	}
	if r.SegmentURL != srv.URL+"/live/low/seg8.ts" || r.SegmentStatus != http.StatusOK {
		t.Errorf("segment %s status %d", r.SegmentURL, r.SegmentStatus)
	}
}

func TestCheckReportsAMissingSegmentWithoutFailing(t *testing.T) {
	srv := server(t, map[string]func(http.ResponseWriter){indexPath: body(media)})
	r, err := (&HTTPProber{}).Check(context.Background(), srv.URL+indexPath, Options{CheckSegment: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.SegmentStatus != http.StatusNotFound {
		t.Errorf("SegmentStatus = %d, want 404", r.SegmentStatus)
	}
}

func TestCheckWithoutTheSegment(t *testing.T) {
	srv := server(t, map[string]func(http.ResponseWriter){indexPath: body(media)})
	r, err := (&HTTPProber{}).Check(context.Background(), srv.URL+indexPath, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r.SegmentURL != "" || r.SegmentStatus != 0 {
		t.Errorf("the segment was checked: %s %d", r.SegmentURL, r.SegmentStatus)
	}
}

func TestCheckFailures(t *testing.T) {
	srv := server(t, map[string]func(http.ResponseWriter){
		"/html.m3u8":  body("<html>"),
		"/empty.m3u8": body("#EXTM3U\n#EXT-X-TARGETDURATION:6\n"),
		"/boom.m3u8":  func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
	})
	for _, path := range []string{"/html.m3u8", "/empty.m3u8", "/boom.m3u8", "/missing.m3u8"} {
		t.Run(path, func(t *testing.T) {
			_, err := (&HTTPProber{}).Check(context.Background(), srv.URL+path, Options{CheckSegment: true})
			if _, ok := errors.AsType[*FetchError](err); !ok {
				t.Fatalf("want a FetchError, got %v", err)
			}
		})
	}
}

func TestCheckAllReadsEveryVariantAndReportsTheBrokenOne(t *testing.T) {
	srv := server(t, map[string]func(http.ResponseWriter){
		masterPath: body("#EXTM3U\n" +
			"#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=640x360\nlow/index.m3u8\n" +
			"#EXT-X-STREAM-INF:BANDWIDTH=2400000,RESOLUTION=1280x720\nhigh/index.m3u8\n"),
		lowIndexPath:        body(media),
		"/live/low/seg8.ts": body("segment"),
		// high/index.m3u8 is missing: that variant must fail on its own.
	})
	vs, err := (&HTTPProber{}).CheckAll(context.Background(), srv.URL+masterPath, Options{CheckSegment: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 {
		t.Fatalf("got %d variants", len(vs))
	}
	if vs[0].Err != nil || vs[0].Result.MediaSequence != 7 || vs[0].Variant.Bandwidth != 800000 {
		t.Errorf("low: %+v %v", vs[0].Variant, vs[0].Err)
	}
	if _, ok := errors.AsType[*FetchError](vs[1].Err); !ok || vs[1].Variant.Resolution != "1280x720" {
		t.Errorf("high: want a FetchError, got %+v %v", vs[1].Variant, vs[1].Err)
	}
}

func TestCheckAllOnAMediaPlaylistIsOneVariant(t *testing.T) {
	srv := server(t, map[string]func(http.ResponseWriter){indexPath: body(media)})
	vs, err := (&HTTPProber{}).CheckAll(context.Background(), srv.URL+indexPath, Options{})
	if err != nil || len(vs) != 1 || vs[0].Variant.URI != srv.URL+indexPath || vs[0].Err != nil {
		t.Fatalf("got %+v, %v", vs, err)
	}
}

func TestHeadersGoToTheURLsHostOnly(t *testing.T) {
	var seen []string
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "cdn:"+r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("segment"))
	}))
	t.Cleanup(cdn.Close)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "origin:"+r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:6,\n" + cdn.URL + "/seg1.ts\n"))
	}))
	t.Cleanup(origin.Close)
	headers := http.Header{"Authorization": {"Bearer s3cret"}}

	seen = nil
	if _, err := (&HTTPProber{}).Check(context.Background(), origin.URL+"/live.m3u8", Options{CheckSegment: true, Headers: headers}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"origin:Bearer s3cret", "cdn:"}; fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v: the token must not reach the CDN", seen, want)
	}

	seen = nil
	if _, err := (&HTTPProber{}).Check(context.Background(), origin.URL+"/live.m3u8", Options{CheckSegment: true, Headers: headers, AllHosts: true}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"origin:Bearer s3cret", "cdn:Bearer s3cret"}; fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Errorf("with AllHosts got %v, want %v", seen, want)
	}
}

func TestCheckAllReadsOnlyTheSelectedVariants(t *testing.T) {
	asked := map[string]int{}
	count := func(path string, h func(http.ResponseWriter)) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { asked[path]++; h(w) }
	}
	srv := server(t, map[string]func(http.ResponseWriter){
		masterPath: body("#EXTM3U\n" +
			"#EXT-X-STREAM-INF:BANDWIDTH=800000\nlow/index.m3u8\n" +
			"#EXT-X-STREAM-INF:BANDWIDTH=2400000\nhigh/index.m3u8\n"),
		lowIndexPath:            count("low", body(media)),
		"/live/high/index.m3u8": count("high", body(media)),
	})
	opts := Options{Select: func(v hls.Variant) bool { return v.Bandwidth > 1000000 }}
	vs, err := (&HTTPProber{}).CheckAll(context.Background(), srv.URL+masterPath, opts)
	if err != nil || len(vs) != 1 || vs[0].Variant.URI != "high/index.m3u8" {
		t.Fatalf("got %+v, %v", vs, err)
	}
	if asked["low"] != 0 || asked["high"] != 1 {
		t.Errorf("a variant left out must not be fetched: %v", asked)
	}

	// None selected: an error for the playlist, saying how many there were.
	opts.Select = func(hls.Variant) bool { return false }
	_, err = (&HTTPProber{}).CheckAll(context.Background(), srv.URL+masterPath, opts)
	if !errors.Is(err, ErrNoVariantSelected) {
		t.Fatalf("want ErrNoVariantSelected, got %v", err)
	}
	if want := "none of the 2 variants"; !strings.Contains(err.Error(), want) {
		t.Errorf("%q does not say %q", err, want)
	}
}

const mpd = `<?xml version="1.0"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="dynamic">
  <Period><AdaptationSet contentType="video">
    <SegmentTemplate media="v/$Number$.m4s" timescale="1000" startNumber="40">
      <SegmentTimeline><S t="0" d="4000" r="2"/></SegmentTimeline>
    </SegmentTemplate>
    <Representation id="v" bandwidth="1000000"/>
  </AdaptationSet></Period>
</MPD>`

func TestCheckReadsADashManifest(t *testing.T) {
	srv := server(t, map[string]func(http.ResponseWriter){
		"/live/stream.mpd": body(mpd),
		"/live/v/42.m4s":   body("segment"),
	})
	for _, all := range []bool{false, true} {
		p := &HTTPProber{}
		var r *Result
		var err error
		if all {
			// With variants: All an MPD is one variant: its URL.
			var vs []VariantResult
			vs, err = p.CheckAll(context.Background(), srv.URL+"/live/stream.mpd", Options{CheckSegment: true})
			if err == nil && len(vs) != 1 {
				t.Fatalf("all: got %d variants", len(vs))
			}
			if err == nil {
				r, err = vs[0].Result, vs[0].Err
			}
		} else {
			r, err = p.Check(context.Background(), srv.URL+"/live/stream.mpd", Options{CheckSegment: true})
		}
		if err != nil {
			t.Fatalf("all=%v: %v", all, err)
		}
		// Segments 40, 41, 42: the same window as an HLS playlist with media sequence 40.
		if !r.DASH || r.MediaSequence != 40 || r.Segments != 3 || r.TargetDuration != 4 || r.Ended {
			t.Errorf("all=%v: got %+v", all, r)
		}
		if r.SegmentURL != srv.URL+"/live/v/42.m4s" || r.SegmentStatus != 200 {
			t.Errorf("all=%v: segment %s %d", all, r.SegmentURL, r.SegmentStatus)
		}
	}
}

func TestCheckReportsABrokenManifest(t *testing.T) {
	srv := server(t, map[string]func(http.ResponseWriter){
		"/bad.mpd": body(`<?xml version="1.0"?><MPD type="dynamic"></MPD>`),
	})
	_, err := (&HTTPProber{}).Check(context.Background(), srv.URL+"/bad.mpd", Options{})
	if _, ok := errors.AsType[*FetchError](err); !ok {
		t.Fatalf("want a FetchError, got %v", err)
	}
}
