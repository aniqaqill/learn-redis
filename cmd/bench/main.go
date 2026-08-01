package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"
)

type report struct {
	GeneratedAt time.Time `json:"generated_at"`
	BaseURL     string    `json:"base_url"`
	Machine     machine   `json:"machine"`
	Requests    int       `json:"requests_per_run"`
	Concurrency int       `json:"concurrency"`
	Repeats     int       `json:"repeats"`
	Runs        []run     `json:"runs"`
}

type machine struct {
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	CPUs      int    `json:"cpus"`
}

type run struct {
	Strategy    string    `json:"strategy"`
	Repeat      int       `json:"repeat"`
	ElapsedMS   float64   `json:"elapsed_ms"`
	RequestsSec float64   `json:"requests_per_second"`
	Successes   int       `json:"successes"`
	Errors      int       `json:"errors"`
	CacheHits   int       `json:"cache_hits"`
	CacheMisses int       `json:"cache_misses"`
	P50MS       float64   `json:"p50_ms"`
	P95MS       float64   `json:"p95_ms"`
	P99MS       float64   `json:"p99_ms"`
	SamplesMS   []float64 `json:"samples_ms"`
	FirstError  string    `json:"first_error,omitempty"`
}

type sample struct {
	duration time.Duration
	cache    string
	err      error
}

func main() {
	baseURL := flag.String("url", "http://localhost:8080", "booking service base URL")
	requests := flag.Int("requests", 1000, "requests per strategy and repeat")
	concurrency := flag.Int("concurrency", 20, "parallel workers")
	repeats := flag.Int("repeats", 5, "number of paired repeats")
	out := flag.String("out", "evidence/latest.json", "JSON evidence output path")
	flag.Parse()
	if *requests < 1 || *concurrency < 1 || *repeats < 1 {
		fmt.Fprintln(os.Stderr, "requests, concurrency, and repeats must be positive")
		os.Exit(2)
	}

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{MaxIdleConns: *concurrency * 2, MaxIdleConnsPerHost: *concurrency},
	}
	result := report{
		GeneratedAt: time.Now().UTC(), BaseURL: *baseURL, Requests: *requests,
		Concurrency: *concurrency, Repeats: *repeats,
		Machine: machine{GoVersion: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()},
	}

	for repeat := 1; repeat <= *repeats; repeat++ {
		for _, strategy := range []string{"postgres", "cache"} {
			warm(client, *baseURL, strategy)
			measured := measure(client, *baseURL, strategy, repeat, *requests, *concurrency)
			result.Runs = append(result.Runs, measured)
			fmt.Printf("%-8s run=%d p50=%7.3fms p95=%7.3fms p99=%7.3fms rps=%8.1f errors=%d\n",
				strategy, repeat, measured.P50MS, measured.P95MS, measured.P99MS, measured.RequestsSec, measured.Errors)
		}
	}

	if err := writeReport(*out, result); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("evidence written to %s\n", *out)
}

func warm(client *http.Client, baseURL, strategy string) {
	for index := 0; index < 25; index++ {
		response, err := client.Get(eventURL(baseURL, strategy))
		if err == nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
	}
}

func measure(client *http.Client, baseURL, strategy string, repeat, requests, concurrency int) run {
	jobs := make(chan struct{})
	samples := make(chan sample, requests)
	var workers sync.WaitGroup
	workers.Add(concurrency)
	for worker := 0; worker < concurrency; worker++ {
		go func() {
			defer workers.Done()
			for range jobs {
				started := time.Now()
				response, err := client.Get(eventURL(baseURL, strategy))
				value := sample{duration: time.Since(started), err: err}
				if err == nil {
					value.cache = response.Header.Get("X-Cache")
					_, _ = io.Copy(io.Discard, response.Body)
					if closeErr := response.Body.Close(); closeErr != nil {
						value.err = closeErr
					} else if response.StatusCode != http.StatusOK {
						value.err = fmt.Errorf("HTTP %d", response.StatusCode)
					}
				}
				samples <- value
			}
		}()
	}

	started := time.Now()
	go func() {
		for index := 0; index < requests; index++ {
			jobs <- struct{}{}
		}
		close(jobs)
		workers.Wait()
		close(samples)
	}()

	result := run{Strategy: strategy, Repeat: repeat, SamplesMS: make([]float64, 0, requests)}
	for value := range samples {
		result.SamplesMS = append(result.SamplesMS, float64(value.duration.Microseconds())/1000)
		if value.err != nil {
			result.Errors++
			if result.FirstError == "" {
				result.FirstError = value.err.Error()
			}
		} else {
			result.Successes++
		}
		switch value.cache {
		case "HIT":
			result.CacheHits++
		case "MISS":
			result.CacheMisses++
		}
	}
	elapsed := time.Since(started)
	result.ElapsedMS = float64(elapsed.Microseconds()) / 1000
	result.RequestsSec = float64(requests) / elapsed.Seconds()
	sort.Float64s(result.SamplesMS)
	result.P50MS = percentile(result.SamplesMS, 0.50)
	result.P95MS = percentile(result.SamplesMS, 0.95)
	result.P99MS = percentile(result.SamplesMS, 0.99)
	return result
}

func eventURL(baseURL, strategy string) string {
	return baseURL + "/v1/events/event-001?source=" + strategy
}

func percentile(sorted []float64, quantile float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	index := int(float64(len(sorted)-1) * quantile)
	return sorted[index]
}

func writeReport(path string, value report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create evidence directory: %w", err)
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode evidence: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write evidence: %w", err)
	}
	return nil
}
