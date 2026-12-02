// SPDX-License-Identifier: MIT

package dash

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const mpdURL = "https://origin.test/live/stream.mpd"

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func edge(t *testing.T, body string) *Edge {
	t.Helper()
	m, err := Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	e, err := m.LiveEdge(mpdURL, now)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestTimelineByNumber(t *testing.T) {
	// 3 + 1 segments from startNumber 100: the edge is 103. The template sits on the
	// AdaptationSet, the Representation inherits it; the audio set comes first and is skipped.
	e := edge(t, `<?xml version="1.0"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="dynamic" availabilityStartTime="2026-12-02T11:00:00Z">
  <Period id="p0" start="PT0S">
    <AdaptationSet contentType="audio"><Representation id="a" bandwidth="128000"/></AdaptationSet>
    <AdaptationSet mimeType="video/mp4">
      <SegmentTemplate media="video/$RepresentationID$/seg-$Number%05d$.m4s" timescale="90000" startNumber="100">
        <SegmentTimeline><S t="0" d="540000" r="2"/><S d="540000"/></SegmentTimeline>
      </SegmentTemplate>
      <Representation id="720p" bandwidth="2400000" width="1280" height="720"/>
    </AdaptationSet>
  </Period>
</MPD>`)
	if e.First != 100 || e.Count != 4 || e.Number != 103 || e.Ended {
		t.Fatalf("got %+v", e)
	}
	if e.SegmentURL != "https://origin.test/live/video/720p/seg-00103.m4s" {
		t.Errorf("segment %s", e.SegmentURL)
	}
	if e.SegmentDuration != 6*time.Second {
		t.Errorf("duration %s", e.SegmentDuration)
	}
}

func TestTimelineByTime(t *testing.T) {
	// $Time$: the edge is the last segment's start over its duration, so it moves as the
	// window slides even when startNumber does not.
	e := edge(t, `<MPD type="dynamic"><Period>
  <AdaptationSet contentType="video"><Representation id="v" bandwidth="1">
    <SegmentTemplate media="chunk-$Time$.m4s" timescale="1000">
      <SegmentTimeline><S t="60000" d="2000" r="4"/></SegmentTimeline>
    </SegmentTemplate>
  </Representation></AdaptationSet></Period></MPD>`)
	// segments at 60000, 62000, 64000, 66000, 68000: the last is 68000/2000 = 34.
	if e.Number != 34 || e.Count != 5 || e.First != 30 {
		t.Fatalf("got %+v", e)
	}
	if e.SegmentURL != "https://origin.test/live/chunk-68000.m4s" {
		t.Errorf("segment %s", e.SegmentURL)
	}
}

func TestOpenEndedRepeatRunsUntilNow(t *testing.T) {
	// r="-1" on the last S: segments until now. 3599 s since the start, 2-second segments:
	// 1799 are complete, numbered from 1, so the last complete one is 1799.
	e := edge(t, `<MPD type="dynamic" availabilityStartTime="2026-12-02T11:00:01Z"><Period start="PT0S">
  <AdaptationSet contentType="video"><SegmentTemplate media="$Number$.m4s" timescale="1" startNumber="1">
    <SegmentTimeline><S t="0" d="2" r="-1"/></SegmentTimeline></SegmentTemplate>
    <Representation id="v" bandwidth="1"/></AdaptationSet></Period></MPD>`)
	if e.Number != 1799 {
		t.Fatalf("got %+v", e)
	}
}

func TestDurationTemplateCountsFromTheAvailabilityStart(t *testing.T) {
	// No timeline: the number comes from the clock, so only the segment check can tell a dead
	// encoder (the edge always moves).
	e := edge(t, `<MPD type="dynamic" availabilityStartTime="2026-12-02T11:59:01Z"><Period start="PT0S">
  <AdaptationSet mimeType="video/mp4"><SegmentTemplate media="s$Number$.m4s" duration="4" timescale="1" startNumber="0"/>
  <Representation id="v" bandwidth="1"/></AdaptationSet></Period></MPD>`)
	// 59 s since the start, 4-second segments: 14 complete (the 15th ends at 60 s), numbered
	// from 0, so the last complete one is 13.
	if e.Number != 13 || e.SegmentURL != "https://origin.test/live/s13.m4s" || !e.FromClock {
		t.Fatalf("got %+v", e)
	}
}

func TestStaticIsEnded(t *testing.T) {
	e := edge(t, `<MPD type="static" mediaPresentationDuration="PT1M"><Period>
  <AdaptationSet contentType="video"><SegmentTemplate media="$Number$.m4s" duration="6" startNumber="1"/>
  <Representation id="v" bandwidth="1"/></AdaptationSet></Period></MPD>`)
	if !e.Ended {
		t.Fatalf("got %+v", e)
	}
}

func TestBaseURLsChain(t *testing.T) {
	e := edge(t, `<MPD type="dynamic"><BaseURL>https://cdn.test/a/</BaseURL><Period><BaseURL>p1/</BaseURL>
  <AdaptationSet contentType="video"><BaseURL>video/</BaseURL><Representation id="v" bandwidth="1">
  <SegmentTemplate media="$Number$.m4s" startNumber="5"><SegmentTimeline><S t="0" d="1"/></SegmentTimeline></SegmentTemplate>
  </Representation></AdaptationSet></Period></MPD>`)
	if e.SegmentURL != "https://cdn.test/a/p1/video/5.m4s" {
		t.Fatalf("segment %s", e.SegmentURL)
	}
}

func TestTheLastPeriodHoldsTheEdge(t *testing.T) {
	e := edge(t, `<MPD type="dynamic">
  <Period id="ad"><AdaptationSet contentType="video"><Representation id="v" bandwidth="1">
    <SegmentTemplate media="ad-$Number$.m4s"><SegmentTimeline><S t="0" d="1"/></SegmentTimeline></SegmentTemplate></Representation></AdaptationSet></Period>
  <Period id="main"><AdaptationSet contentType="video"><Representation id="v" bandwidth="1">
    <SegmentTemplate media="main-$Number$.m4s" startNumber="7"><SegmentTimeline><S t="0" d="1"/></SegmentTimeline></SegmentTemplate></Representation></AdaptationSet></Period>
</MPD>`)
	if e.SegmentURL != "https://origin.test/live/main-7.m4s" {
		t.Fatalf("segment %s", e.SegmentURL)
	}
}

func TestUnsupported(t *testing.T) {
	m, err := Parse(strings.NewReader(`<MPD type="dynamic"><Period><AdaptationSet contentType="video">
  <Representation id="v" bandwidth="1"><SegmentBase indexRange="0-100"/></Representation></AdaptationSet></Period></MPD>`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.LiveEdge(mpdURL, now); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("want ErrUnsupported, got %v", err)
	}
	if _, err := Parse(strings.NewReader(`<MPD type="dynamic"></MPD>`)); err == nil {
		t.Error("an MPD without a Period must be an error")
	}
}

func TestLooksLikeMPD(t *testing.T) {
	for body, want := range map[string]bool{
		"\xef\xbb\xbf<?xml version=\"1.0\"?>\n<MPD>":      true,
		"  <MPD xmlns=\"urn:mpeg:dash:schema:mpd:2011\">": true,
		"#EXTM3U\n#EXT-X-VERSION:3":                       false,
		"<html><body>404</body></html>":                   false,
	} {
		if got := LooksLikeMPD([]byte(body)); got != want {
			t.Errorf("%q: got %v", body, got)
		}
	}
}

func TestISODuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"PT0S": 0, "PT6S": 6 * time.Second, "PT1M30.5S": 90500 * time.Millisecond,
		"PT2H": 2 * time.Hour, "P1DT1H": 25 * time.Hour,
	} {
		got, err := parseDuration(in)
		if err != nil || got != want {
			t.Errorf("%s: got %s, %v", in, got, err)
		}
	}
	if _, err := parseDuration("6s"); err == nil {
		t.Error("not ISO 8601: want an error")
	}
}
