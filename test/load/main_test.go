// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package main

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakealertmanager"
)

// delivered is a delivery latency histogram on the buckets of muster_delivery_latency_seconds: 1000 observations, 80 %
// of them within 5 s and 99 % within 8 s.
func delivered() histogram {
	return histogram{0.25: 0, 0.5: 0, 1: 100, 2: 300, 3: 500, 4: 650, 5: 800, 6: 900, 8: 990, 10: 1000, 15: 1000,
		20: 1000, 30: 1000, 60: 1000, 300: 1000, 900: 1000, math.Inf(1): 1000}
}

func TestHistogramQuantileAndWithin(t *testing.T) {
	tests := []struct {
		name     string
		got      float64
		low, top float64
	}{
		{name: "within a bucket bound", got: delivered().within(5), low: 0.8, top: 0.8},
		{name: "within the last finite bound", got: delivered().within(900), low: 1, top: 1},
		{name: "p95 between the bounds that hold it", got: delivered().quantile(0.95), low: 6, top: 8},
		{name: "p50 on a bound", got: delivered().quantile(0.5), low: 3, top: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got < tt.low || tt.got > tt.top {
				t.Errorf("got %v, want between %v and %v", tt.got, tt.low, tt.top)
			}
		})
	}

	nan := []struct {
		name string
		got  float64
	}{
		{name: "within a value that is not a bound", got: delivered().within(4.5)},
		{name: "within on an empty histogram", got: histogram{}.within(5)},
		{name: "within on a histogram that counted nothing", got: histogram{5: 0, math.Inf(1): 0}.within(5)},
		{name: "quantile on an empty histogram", got: histogram{}.quantile(0.95)},
	}
	for _, tt := range nan {
		t.Run(tt.name, func(t *testing.T) {
			if !math.IsNaN(tt.got) {
				t.Errorf("got %v, want NaN", tt.got)
			}
		})
	}
}

func TestDeliveryWithinBetweenScrapes(t *testing.T) {
	series := func(le string) string {
		return deliveryHistogram + `_bucket{destination="DS1",le="` + le + `"}`
	}
	ingest := func(le string) string {
		return ingestHistogram + `_bucket{le="` + le + `"}`
	}
	before := metrics{series("4"): 5, series("5"): 10, series("6"): 15, series("+Inf"): 20,
		ingest("1"): 0, ingest("+Inf"): 0, deliveryHistogram + `_bucket{destination="DS2",le="5"}`: 7}
	after := metrics{series("4"): 50, series("5"): 90, series("6"): 105, series("+Inf"): 120,
		ingest("1"): 1, ingest("+Inf"): 1, deliveryHistogram + `_bucket{destination="DS2",le="5"}`: 70}

	delivery := deltaOf(before.buckets(deliveryHistogram, `destination="DS1"`),
		after.buckets(deliveryHistogram, `destination="DS1"`))
	if got := delivery.within(deliveryP95Max.Seconds()); got != 0.8 {
		t.Errorf("within(5) = %v, want 0.8", got)
	}
	if got := delivery.count(); got != 100 {
		t.Errorf("count = %v, want 100", got)
	}

	var out bytes.Buffer
	o := options{rate: 1, duration: time.Second, groups: 1, alerts: 1}
	code := verdict(&out, o, fakealertmanager.LoadReport{Sent: 1, Accepted: 1}, outcome{open: 1, firing: 1}, before,
		after, "DS1")
	if code != 1 {
		t.Errorf("verdict returned %d, want 1 for a p95 above 5 s", code)
	}
	for _, want := range []string{"80.0 % within 5s, 100 root message changes",
		"FAIL: the delivery latency's 95th percentile is above 5s"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("verdict printed %q, want it to contain %q", out.String(), want)
		}
	}
}
