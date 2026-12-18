package httpapi

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var latencyBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// GaugeCollector supplies a single gauge series at scrape time. Name must be a
// valid Prometheus metric name; Value is evaluated outside the registry lock.
type GaugeCollector struct {
	Name  string
	Help  string
	Value func() float64
}

// CounterSample is a single labeled counter series value.
type CounterSample struct {
	Labels map[string]string
	Value  uint64
}

// CounterCollector supplies a custom counter family at scrape time. Samples is
// evaluated outside the registry lock.
type CounterCollector struct {
	Name    string
	Help    string
	Samples func() []CounterSample
}

type httpRequestKey struct {
	method string
	route  string
	status int
}

type httpLatencyKey struct {
	method string
	route  string
}

type latencyHistogram struct {
	bucketCounts []uint64
	count        uint64
	sumSeconds   float64
}

// Metrics is the in-process Prometheus registry used by the HTTP pipeline. It
// is safe for concurrent use and keeps label cardinality bounded by normalizing
// methods and using ServeMux route patterns instead of raw request paths.
type Metrics struct {
	mu                  sync.Mutex
	requests            map[httpRequestKey]uint64
	latency             map[httpLatencyKey]*latencyHistogram
	rateLimitRejections uint64
	gauges              []GaugeCollector
	counters            []CounterCollector
}

// NewMetrics returns an empty metrics registry.
func NewMetrics() *Metrics {
	return &Metrics{
		requests: make(map[httpRequestKey]uint64),
		latency:  make(map[httpLatencyKey]*latencyHistogram),
	}
}

func (m *Metrics) addGaugeCollector(c GaugeCollector) {
	if m == nil || c.Name == "" {
		return
	}
	m.mu.Lock()
	m.gauges = append(m.gauges, c)
	m.mu.Unlock()
}

func (m *Metrics) addCounterCollector(c CounterCollector) {
	if m == nil || c.Name == "" || c.Samples == nil {
		return
	}
	m.mu.Lock()
	m.counters = append(m.counters, c)
	m.mu.Unlock()
}

func (m *Metrics) recordRateLimitRejected() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.rateLimitRejections++
	m.mu.Unlock()
}

func (m *Metrics) observeHTTP(method, route string, status int, duration time.Duration) {
	if m == nil {
		return
	}
	method = normalizeMethod(method)
	if route == "" {
		route = "unmatched"
	}
	seconds := duration.Seconds()
	if seconds < 0 {
		seconds = 0
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.requests == nil {
		m.requests = make(map[httpRequestKey]uint64)
	}
	if m.latency == nil {
		m.latency = make(map[httpLatencyKey]*latencyHistogram)
	}
	m.requests[httpRequestKey{method: method, route: route, status: status}]++

	lk := httpLatencyKey{method: method, route: route}
	h := m.latency[lk]
	if h == nil {
		h = &latencyHistogram{bucketCounts: make([]uint64, len(latencyBuckets))}
		m.latency[lk] = h
	}
	h.count++
	h.sumSeconds += seconds
	for i, bound := range latencyBuckets {
		if seconds <= bound {
			h.bucketCounts[i]++
		}
	}
}

func normalizeMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions,
		http.MethodConnect, http.MethodTrace:
		return method
	default:
		return "OTHER"
	}
}

func (s *server) metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		route := r.Pattern
		if route == "" {
			if status == http.StatusTooManyRequests {
				route = "rate_limited"
			} else {
				route = "unmatched"
			}
		}
		s.metrics.observeHTTP(r.Method, route, status, time.Since(start))
	})
}

type requestSample struct {
	key   httpRequestKey
	value uint64
}

type latencySample struct {
	key       httpLatencyKey
	buckets   []uint64
	count     uint64
	sumSecond float64
}

type gaugeSample struct {
	name  string
	help  string
	value float64
}

type counterSeriesSample struct {
	labels string
	value  uint64
}

type counterFamilySample struct {
	name    string
	help    string
	samples []counterSeriesSample
}

// WritePrometheus renders the registry in Prometheus text exposition format.
// A snapshot is taken under lock and health/collector values are evaluated
// afterwards so slow collectors never block request accounting.
func (m *Metrics) WritePrometheus(w io.Writer) {
	requests := make([]requestSample, 0)
	latencies := make([]latencySample, 0)
	var rejections uint64
	var gaugeCollectors []GaugeCollector
	var counterCollectors []CounterCollector
	if m != nil {
		m.mu.Lock()
		for key, value := range m.requests {
			requests = append(requests, requestSample{key: key, value: value})
		}
		for key, h := range m.latency {
			counts := make([]uint64, len(h.bucketCounts))
			copy(counts, h.bucketCounts)
			latencies = append(latencies, latencySample{
				key:       key,
				buckets:   counts,
				count:     h.count,
				sumSecond: h.sumSeconds,
			})
		}
		rejections = m.rateLimitRejections
		gaugeCollectors = append(gaugeCollectors, m.gauges...)
		counterCollectors = append(counterCollectors, m.counters...)
		m.mu.Unlock()
	}
	sort.Slice(requests, func(i, j int) bool {
		a, b := requests[i].key, requests[j].key
		if a.method != b.method {
			return a.method < b.method
		}
		if a.route != b.route {
			return a.route < b.route
		}
		return a.status < b.status
	})
	sort.Slice(latencies, func(i, j int) bool {
		a, b := latencies[i].key, latencies[j].key
		if a.method != b.method {
			return a.method < b.method
		}
		return a.route < b.route
	})

	gauges := []gaugeSample{
		{
			name:  "corvo_runtime_goroutines",
			help:  "Current number of goroutines.",
			value: float64(runtime.NumGoroutine()),
		},
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	gauges = append(gauges,
		gaugeSample{
			name:  "corvo_runtime_heap_alloc_bytes",
			help:  "Bytes of allocated heap objects.",
			value: float64(mem.HeapAlloc),
		},
		gaugeSample{
			name:  "corvo_runtime_heap_sys_bytes",
			help:  "Bytes of heap memory obtained from the OS.",
			value: float64(mem.HeapSys),
		},
		gaugeSample{
			name:  "corvo_runtime_heap_objects",
			help:  "Number of allocated heap objects.",
			value: float64(mem.HeapObjects),
		},
	)
	for _, c := range gaugeCollectors {
		if c.Name == "" || c.Value == nil {
			continue
		}
		gauges = append(gauges, gaugeSample{name: c.Name, help: c.Help, value: c.Value()})
	}
	sort.Slice(gauges, func(i, j int) bool { return gauges[i].name < gauges[j].name })

	var buf bytes.Buffer
	buf.WriteString("# HELP corvo_http_requests_total Total HTTP requests handled.\n")
	buf.WriteString("# TYPE corvo_http_requests_total counter\n")
	for _, sample := range requests {
		fmt.Fprintf(&buf, "corvo_http_requests_total{method=\"%s\",route=\"%s\",status=\"%s\"} %d\n",
			promEscapeLabel(sample.key.method),
			promEscapeLabel(sample.key.route),
			strconv.Itoa(sample.key.status),
			sample.value,
		)
	}

	buf.WriteString("# HELP corvo_http_request_duration_seconds HTTP request latency in seconds.\n")
	buf.WriteString("# TYPE corvo_http_request_duration_seconds histogram\n")
	for _, sample := range latencies {
		labels := fmt.Sprintf("method=\"%s\",route=\"%s\"",
			promEscapeLabel(sample.key.method),
			promEscapeLabel(sample.key.route),
		)
		for i, bound := range latencyBuckets {
			fmt.Fprintf(&buf, "corvo_http_request_duration_seconds_bucket{%s,le=\"%s\"} %d\n",
				labels, strconv.FormatFloat(bound, 'g', -1, 64), sample.buckets[i])
		}
		fmt.Fprintf(&buf, "corvo_http_request_duration_seconds_bucket{%s,le=\"+Inf\"} %d\n", labels, sample.count)
		fmt.Fprintf(&buf, "corvo_http_request_duration_seconds_sum{%s} %s\n",
			labels, strconv.FormatFloat(sample.sumSecond, 'g', -1, 64))
		fmt.Fprintf(&buf, "corvo_http_request_duration_seconds_count{%s} %d\n", labels, sample.count)
	}

	buf.WriteString("# HELP corvo_rate_limit_rejections_total HTTP requests rejected by the rate limiter.\n")
	buf.WriteString("# TYPE corvo_rate_limit_rejections_total counter\n")
	fmt.Fprintf(&buf, "corvo_rate_limit_rejections_total %d\n", rejections)

	counterFamilies := make([]counterFamilySample, 0, len(counterCollectors))
	for _, c := range counterCollectors {
		rawSamples := c.Samples()
		family := counterFamilySample{name: c.Name, help: c.Help, samples: make([]counterSeriesSample, 0, len(rawSamples))}
		for _, sample := range rawSamples {
			labels := make([]string, 0, len(sample.Labels))
			for key := range sample.Labels {
				labels = append(labels, key)
			}
			sort.Strings(labels)
			parts := make([]string, 0, len(labels))
			for _, key := range labels {
				parts = append(parts, fmt.Sprintf(`%s="%s"`, key, promEscapeLabel(sample.Labels[key])))
			}
			sortedLabels := ""
			if len(parts) > 0 {
				sortedLabels = "{" + strings.Join(parts, ",") + "}"
			}
			family.samples = append(family.samples, counterSeriesSample{labels: sortedLabels, value: sample.Value})
		}
		sort.Slice(family.samples, func(i, j int) bool { return family.samples[i].labels < family.samples[j].labels })
		counterFamilies = append(counterFamilies, family)
	}
	sort.Slice(counterFamilies, func(i, j int) bool { return counterFamilies[i].name < counterFamilies[j].name })

	for _, family := range counterFamilies {
		fmt.Fprintf(&buf, "# HELP %s %s\n", family.name, promEscapeHelp(family.help))
		fmt.Fprintf(&buf, "# TYPE %s counter\n", family.name)
		for _, sample := range family.samples {
			fmt.Fprintf(&buf, "%s%s %d\n", family.name, sample.labels, sample.value)
		}
	}

	for _, gauge := range gauges {
		fmt.Fprintf(&buf, "# HELP %s %s\n", gauge.name, promEscapeHelp(gauge.help))
		fmt.Fprintf(&buf, "# TYPE %s gauge\n", gauge.name)
		fmt.Fprintf(&buf, "%s %s\n", gauge.name, strconv.FormatFloat(gauge.value, 'g', -1, 64))
	}

	_, _ = w.Write(buf.Bytes())
}

func promEscapeLabel(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(value[i])
		}
	}
	return b.String()
}

func promEscapeHelp(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(value[i])
		}
	}
	return b.String()
}
