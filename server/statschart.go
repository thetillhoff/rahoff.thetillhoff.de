package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // the distroless image has no time zone database
)

// visitGap is the pause after which the next view of the same visitor starts a new visit.
const visitGap = 30 * 60

var siteZone = func() *time.Location {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		return time.UTC
	}
	return loc
}()

type viewRow struct {
	TS   int64
	Hash string // empty when the address was unknown
	Kind string // person, ai or bot
}

// KindRow counts one kind of client: page views, visits and (about) different visitors.
type KindRow struct {
	Label                   string
	Views, Visits, Visitors int
}

// Bucket is one point of the chart: the views and visits of persons in one hour or one day.
type Bucket struct {
	Label, Short       string
	Views, Visits      int
	X, YViews, YVisits float64
}

type Chart struct {
	Buckets                       []Bucket
	Ticks                         []Tick
	XLabels                       []XLabel
	ViewsLine, VisitsLine         string
	Markers                       bool
	W, H, Left, PlotRight, LabelY float64
}

type Tick struct {
	Label string
	Y     float64
}

type XLabel struct {
	Text string
	X    float64
	End  string // "start", "middle" or "end": where the text hangs on its x
}

// countViews turns the views of a period into the table per client kind and the chart of persons.
// period is "24h" or a number of days. A visit is a run of views of one visitor with no pause above visitGap.
func countViews(rows []viewRow, now time.Time, days int) ([]KindRow, Chart) {
	hourly := days == 1
	n := days
	step := 24 * time.Hour
	if hourly {
		n, step = 24, time.Hour
	}
	// The last bucket holds the current hour or day.
	last := now.In(siteZone)
	if hourly {
		last = last.Truncate(time.Hour)
	} else {
		last = time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, siteZone)
	}
	starts := make([]time.Time, n)
	for i := range starts {
		if hourly {
			starts[i] = last.Add(-time.Duration(n-1-i) * step)
		} else {
			starts[i] = last.AddDate(0, 0, -(n - 1 - i)) // a calendar step: a day can have 23 or 25 hours
		}
	}
	bucketOf := func(ts int64) int {
		t := time.Unix(ts, 0)
		i := sort.Search(n, func(i int) bool { return starts[i].After(t) }) - 1
		if i < 0 {
			return 0
		}
		return i
	}

	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Hash != b.Hash {
			return a.Hash < b.Hash
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.TS < b.TS
	})
	totals := map[string]*KindRow{"person": {Label: "Personen"}, "ai": {Label: "KI-Dienste"}, "bot": {Label: "Roboter"}}
	seen := map[string]map[string]bool{"person": {}, "ai": {}, "bot": {}}
	buckets := make([]Bucket, n)
	var prev viewRow
	for i, r := range rows {
		t, ok := totals[r.Kind]
		if !ok {
			continue
		}
		t.Views++
		newVisit := r.Hash == "" || i == 0 || prev.Hash != r.Hash || prev.Kind != r.Kind || r.TS-prev.TS > visitGap
		if newVisit {
			t.Visits++
		}
		if r.Hash != "" && !seen[r.Kind][r.Hash] {
			seen[r.Kind][r.Hash] = true
			t.Visitors++
		}
		if r.Kind == "person" {
			b := bucketOf(r.TS)
			buckets[b].Views++
			if newVisit {
				buckets[b].Visits++
			}
		}
		prev = r
	}
	out := []KindRow{*totals["person"], *totals["ai"], *totals["bot"]}
	all := KindRow{Label: "Alle zusammen"}
	for _, k := range out {
		all.Views += k.Views
		all.Visits += k.Visits
	}
	out = append(out, all)

	for i := range buckets {
		if hourly {
			buckets[i].Label = starts[i].Format("02.01. 15") + " Uhr"
			buckets[i].Short = starts[i].Format("15") + " Uhr"
		} else {
			buckets[i].Label = weekday(starts[i]) + " " + starts[i].Format("02.01.")
			buckets[i].Short = starts[i].Format("02.01.")
		}
	}
	return out, layoutChart(buckets)
}

func weekday(t time.Time) string {
	return [...]string{"So", "Mo", "Di", "Mi", "Do", "Fr", "Sa"}[t.Weekday()]
}

// niceMax rounds up to 1, 2, 5 or 10 times a power of ten, so that the axis ends on a round number.
func niceMax(v int) int {
	if v <= 4 {
		return 4
	}
	p := math.Pow(10, math.Floor(math.Log10(float64(v))))
	for _, m := range []float64{1, 2, 4, 5, 10} {
		if m*p >= float64(v) {
			return int(m * p)
		}
	}
	return int(10 * p)
}

func layoutChart(buckets []Bucket) Chart {
	const right, top0, bottom = 16.0, 12.0, 28.0
	c := Chart{W: 640, H: 260, Left: 40, Markers: len(buckets) <= 31}
	c.PlotRight, c.LabelY = c.W-right, c.H-6
	peak := 0
	for _, b := range buckets {
		peak = max(peak, b.Views, b.Visits)
	}
	top := niceMax(peak)
	plotW, plotH := c.W-c.Left-right, c.H-top0-bottom
	y := func(v int) float64 { return top0 + plotH - plotH*float64(v)/float64(top) }
	var views, visits []string
	for i := range buckets {
		x := c.Left + plotW/2
		if len(buckets) > 1 {
			x = c.Left + plotW*float64(i)/float64(len(buckets)-1)
		}
		buckets[i].X, buckets[i].YViews, buckets[i].YVisits = x, y(buckets[i].Views), y(buckets[i].Visits)
		views = append(views, fmt.Sprintf("%.1f,%.1f", x, buckets[i].YViews))
		visits = append(visits, fmt.Sprintf("%.1f,%.1f", x, buckets[i].YVisits))
	}
	c.Buckets = buckets
	c.ViewsLine, c.VisitsLine = strings.Join(views, " "), strings.Join(visits, " ")
	for _, v := range []int{0, top / 4, top / 2, top * 3 / 4, top} {
		c.Ticks = append(c.Ticks, Tick{Label: fmt.Sprint(v), Y: y(v)})
	}
	if len(buckets) > 0 {
		mid := len(buckets) / 2
		c.XLabels = []XLabel{{buckets[0].Short, buckets[0].X, "start"}, {buckets[mid].Short, buckets[mid].X, "middle"}, {buckets[len(buckets)-1].Short, buckets[len(buckets)-1].X, "end"}}
	}
	return c
}
