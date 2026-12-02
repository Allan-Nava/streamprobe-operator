// SPDX-License-Identifier: MIT

// Package dash reads the few things of a DASH manifest (MPD) that tell whether a live stream
// is moving, the way package hls does for a playlist (SP-15): whether the MPD is dynamic, and
// where its live edge is. It is not a full parser. The live edge is read from the last Period,
// its first video AdaptationSet (the first one when none says video), and that set's first
// Representation, through its SegmentTemplate:
//
//   - with a SegmentTimeline, the last segment listed: by number with $Number$, by its start
//     time over its duration with $Time$ (so the edge moves as the window slides even when
//     startNumber stays);
//   - with only a duration, the number is computed from availabilityStartTime and the clock:
//     it always moves, and only the segment check tells a dead encoder.
//
// SegmentBase and SegmentList (on-demand profiles) are ErrUnsupported.
package dash

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrUnsupported is an MPD whose segments are not addressed by a SegmentTemplate.
var ErrUnsupported = errors.New("only SegmentTemplate addressing is supported (no SegmentBase or SegmentList)")

// maxTimelineSegments bounds how far an open-ended repeat (r="-1") is counted, so a wrong
// availabilityStartTime cannot make the check count for ever.
const maxTimelineSegments = 10_000_000

type mpdXML struct {
	Type                  string      `xml:"type,attr"`
	AvailabilityStartTime string      `xml:"availabilityStartTime,attr"`
	BaseURL               []string    `xml:"BaseURL"`
	Periods               []periodXML `xml:"Period"`
}

type periodXML struct {
	Start          string   `xml:"start,attr"`
	BaseURL        []string `xml:"BaseURL"`
	AdaptationSets []setXML `xml:"AdaptationSet"`
}

type setXML struct {
	ContentType     string       `xml:"contentType,attr"`
	MimeType        string       `xml:"mimeType,attr"`
	BaseURL         []string     `xml:"BaseURL"`
	SegmentTemplate *templateXML `xml:"SegmentTemplate"`
	Representations []reprXML    `xml:"Representation"`
	SegmentBase     *struct{}    `xml:"SegmentBase"`
	SegmentList     *struct{}    `xml:"SegmentList"`
}

type reprXML struct {
	ID              string       `xml:"id,attr"`
	Bandwidth       int64        `xml:"bandwidth,attr"`
	MimeType        string       `xml:"mimeType,attr"`
	BaseURL         []string     `xml:"BaseURL"`
	SegmentTemplate *templateXML `xml:"SegmentTemplate"`
	SegmentBase     *struct{}    `xml:"SegmentBase"`
	SegmentList     *struct{}    `xml:"SegmentList"`
}

type templateXML struct {
	Media                  string       `xml:"media,attr"`
	Timescale              *int64       `xml:"timescale,attr"`
	StartNumber            *int64       `xml:"startNumber,attr"`
	Duration               *int64       `xml:"duration,attr"`
	PresentationTimeOffset *int64       `xml:"presentationTimeOffset,attr"`
	Timeline               *timelineXML `xml:"SegmentTimeline"`
}

type timelineXML struct {
	S []struct {
		T *int64 `xml:"t,attr"`
		D int64  `xml:"d,attr"`
		R int64  `xml:"r,attr"`
	} `xml:"S"`
}

// MPD is a parsed manifest.
type MPD struct{ m mpdXML }

// Edge is where the live edge of an MPD is, in the terms a probe uses for HLS: the first and
// last segment numbers of the window, and the URL of the last one.
type Edge struct {
	// Ended is true for a static MPD: the stream is over, or the URL is on-demand.
	Ended bool
	// First and Number are the first and last segment of the window; Count is how many.
	First, Number int64
	Count         int
	// SegmentURL is the live-edge segment.
	SegmentURL string
	// SegmentDuration is the live-edge segment's duration.
	SegmentDuration time.Duration
	// FromClock is true when the edge was computed from the clock (a template with only a
	// duration), not read from a timeline.
	FromClock bool
}

// LooksLikeMPD tells an MPD from an HLS playlist by its first bytes: XML with an MPD element.
func LooksLikeMPD(body []byte) bool {
	head := bytes.TrimPrefix(body[:min(len(body), 4096)], []byte("\xef\xbb\xbf"))
	head = bytes.TrimSpace(head)
	return bytes.HasPrefix(head, []byte("<")) && bytes.Contains(head, []byte("<MPD"))
}

// Parse reads an MPD.
func Parse(r io.Reader) (*MPD, error) {
	var m mpdXML
	if err := xml.NewDecoder(r).Decode(&m); err != nil {
		return nil, fmt.Errorf("not a DASH manifest: %w", err)
	}
	if len(m.Periods) == 0 {
		return nil, errors.New("the MPD has no Period")
	}
	return &MPD{m}, nil
}

// LiveEdge finds the live edge, resolving the segment URL against the MPD's own URL and its
// BaseURLs. now is the probe's clock, used only by open-ended timelines and duration templates.
func (d *MPD) LiveEdge(mpdURL string, now time.Time) (*Edge, error) {
	s, err := d.selectStream(mpdURL)
	if err != nil {
		return nil, err
	}
	s.now = now
	e := &Edge{Ended: d.m.Type == "static"}

	var lastTime, lastDur int64
	switch {
	case s.tmpl.Timeline != nil && len(s.tmpl.Timeline.S) > 0:
		lastTime, lastDur, err = s.timeline(e)
	case s.tmpl.Duration != nil && *s.tmpl.Duration > 0:
		lastTime, lastDur, err = s.fromClock(e)
	default:
		err = errors.New("the SegmentTemplate has neither a SegmentTimeline nor a duration")
	}
	if err != nil {
		return nil, err
	}

	e.SegmentDuration = time.Duration(float64(lastDur) / float64(s.timescale) * float64(time.Second))
	media, err := expand(s.tmpl.Media, s.rep, e.Number, lastTime)
	if err != nil {
		return nil, err
	}
	if e.SegmentURL, err = resolve(s.base, media); err != nil {
		return nil, err
	}
	return e, nil
}

// stream is the Representation the edge is read from, with what it inherits.
type stream struct {
	mpd         *mpdXML
	period      periodXML
	rep         reprXML
	tmpl        *templateXML
	base        string
	timescale   int64
	startNumber int64
	now         time.Time
}

// selectStream picks the last Period, its first video AdaptationSet (else the first one), and
// that set's first Representation, and resolves its template and BaseURL chain.
func (d *MPD) selectStream(mpdURL string) (*stream, error) {
	m := &d.m
	p := m.Periods[len(m.Periods)-1]
	if len(p.AdaptationSets) == 0 {
		return nil, errors.New("the last Period has no AdaptationSet")
	}
	set := p.AdaptationSets[0]
	for _, s := range p.AdaptationSets {
		if isVideo(s) {
			set = s
			break
		}
	}
	if len(set.Representations) == 0 {
		return nil, errors.New("the AdaptationSet has no Representation")
	}
	rep := set.Representations[0]
	tmpl := merge(set.SegmentTemplate, rep.SegmentTemplate)
	if tmpl == nil {
		return nil, ErrUnsupported
	}
	if tmpl.Media == "" {
		return nil, errors.New("the SegmentTemplate has no media attribute")
	}

	base := mpdURL
	for _, b := range [][]string{m.BaseURL, p.BaseURL, set.BaseURL, rep.BaseURL} {
		if len(b) > 0 && strings.TrimSpace(b[0]) != "" {
			var err error
			if base, err = resolve(base, strings.TrimSpace(b[0])); err != nil {
				return nil, err
			}
		}
	}

	s := &stream{mpd: m, period: p, rep: rep, tmpl: tmpl, base: base, timescale: 1, startNumber: 1}
	if tmpl.Timescale != nil && *tmpl.Timescale > 0 {
		s.timescale = *tmpl.Timescale
	}
	if tmpl.StartNumber != nil {
		s.startNumber = *tmpl.StartNumber
	}
	return s, nil
}

// elapsed is how long the Period has been available, in timescale units: what an open-ended
// timeline and a duration template need the clock for.
func (s *stream) elapsed() (int64, error) {
	ast, err := time.Parse(time.RFC3339, s.mpd.AvailabilityStartTime)
	if err != nil {
		return 0, fmt.Errorf("availabilityStartTime %q: %w", s.mpd.AvailabilityStartTime, err)
	}
	start := time.Duration(0)
	if s.period.Start != "" {
		if start, err = parseDuration(s.period.Start); err != nil {
			return 0, fmt.Errorf("the Period's start %q: %w", s.period.Start, err)
		}
	}
	since := s.now.Sub(ast.Add(start))
	pto := int64(0)
	if s.tmpl.PresentationTimeOffset != nil {
		pto = *s.tmpl.PresentationTimeOffset
	}
	return int64(since.Seconds()*float64(s.timescale)) + pto, nil
}

// timeline fills the edge from a SegmentTimeline and returns the last segment's start and
// duration.
func (s *stream) timeline(e *Edge) (lastTime, lastDur int64, err error) {
	var t, count int64
	ss := s.tmpl.Timeline.S
	for i, entry := range ss {
		if entry.D <= 0 {
			return 0, 0, errors.New("a SegmentTimeline entry has no duration")
		}
		if entry.T != nil {
			t = *entry.T
		}
		n := entry.R + 1
		if entry.R < 0 {
			// Repeat until the next entry's start, or until now for the last one.
			var until int64
			if i+1 < len(ss) && ss[i+1].T != nil {
				until = *ss[i+1].T
			} else if until, err = s.elapsed(); err != nil {
				return 0, 0, err
			}
			n = max((until-t)/entry.D, 1)
		}
		if count+n > maxTimelineSegments {
			return 0, 0, errors.New("the SegmentTimeline runs past ten million segments")
		}
		lastTime, lastDur = t+(n-1)*entry.D, entry.D
		t += n * entry.D
		count += n
	}
	e.Count = int(count)
	if strings.Contains(s.tmpl.Media, "$Time$") || strings.Contains(s.tmpl.Media, "$Time%") {
		e.Number = lastTime / lastDur
	} else {
		e.Number = s.startNumber + count - 1
	}
	e.First = e.Number - count + 1
	return lastTime, lastDur, nil
}

// fromClock fills the edge of a template with only a duration: the number comes from the
// availability start and the clock.
func (s *stream) fromClock(e *Edge) (lastTime, lastDur int64, err error) {
	lastDur = *s.tmpl.Duration
	e.FromClock = true
	e.Count = 1
	e.Number = s.startNumber
	if !e.Ended {
		since, err := s.elapsed()
		if err != nil {
			return 0, 0, err
		}
		// since/duration segments are complete; the last of them is the edge (the one being
		// written may not be on the origin yet).
		e.Number = max(s.startNumber+since/lastDur-1, s.startNumber)
	}
	e.First = e.Number
	return (e.Number - s.startNumber) * lastDur, lastDur, nil
}

func isVideo(s setXML) bool {
	if s.ContentType == "video" || strings.HasPrefix(s.MimeType, "video/") {
		return true
	}
	return len(s.Representations) > 0 && strings.HasPrefix(s.Representations[0].MimeType, "video/")
}

// merge is the SegmentTemplate a Representation uses: its own attributes over its set's.
func merge(set, rep *templateXML) *templateXML {
	switch {
	case set == nil:
		return rep
	case rep == nil:
		return set
	}
	out := *set
	if rep.Media != "" {
		out.Media = rep.Media
	}
	if rep.Timescale != nil {
		out.Timescale = rep.Timescale
	}
	if rep.StartNumber != nil {
		out.StartNumber = rep.StartNumber
	}
	if rep.Duration != nil {
		out.Duration = rep.Duration
	}
	if rep.PresentationTimeOffset != nil {
		out.PresentationTimeOffset = rep.PresentationTimeOffset
	}
	if rep.Timeline != nil {
		out.Timeline = rep.Timeline
	}
	return &out
}

var identifier = regexp.MustCompile(`\$(RepresentationID|Number|Time|Bandwidth)(%0(\d+)d)?\$|\$\$`)

// expand fills a media template: $RepresentationID$, $Number$, $Time$, $Bandwidth$, each with
// an optional %0Nd width, and $$ for a dollar sign.
func expand(tmpl string, rep reprXML, number, t int64) (string, error) {
	var bad error
	out := identifier.ReplaceAllStringFunc(tmpl, func(s string) string {
		if s == "$$" {
			return "$"
		}
		m := identifier.FindStringSubmatch(s)
		width := 0
		if m[3] != "" {
			width, _ = strconv.Atoi(m[3])
		}
		var v int64
		switch m[1] {
		case "RepresentationID":
			if width > 0 {
				bad = errors.New("$RepresentationID$ takes no width")
			}
			return rep.ID
		case "Number":
			v = number
		case "Time":
			v = t
		case "Bandwidth":
			v = rep.Bandwidth
		}
		return fmt.Sprintf("%0*d", width, v)
	})
	return out, bad
}

func resolve(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	r, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(r).String(), nil
}

var isoDuration = regexp.MustCompile(`^P(?:(\d+(?:\.\d+)?)D)?(?:T(?:(\d+(?:\.\d+)?)H)?(?:(\d+(?:\.\d+)?)M)?(?:(\d+(?:\.\d+)?)S)?)?$`)

// parseDuration reads the ISO 8601 durations an MPD uses (PnDTnHnMnS; years and months are
// not used for Period starts and are refused).
func parseDuration(s string) (time.Duration, error) {
	m := isoDuration.FindStringSubmatch(s)
	if m == nil || s == "P" || s == "PT" {
		return 0, fmt.Errorf("not an ISO 8601 duration: %q", s)
	}
	var total float64
	for i, unit := range []float64{24 * 3600, 3600, 60, 1} {
		if m[i+1] != "" {
			v, err := strconv.ParseFloat(m[i+1], 64)
			if err != nil {
				return 0, err
			}
			total += v * unit
		}
	}
	return time.Duration(math.Round(total * float64(time.Second))), nil
}
