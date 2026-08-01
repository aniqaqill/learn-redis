package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

type response struct {
	Booking struct {
		ID string `json:"id"`
	} `json:"booking"`
	Replayed bool `json:"replayed"`
}

type outcome struct {
	status  int
	booking response
	body    string
	err     error
}

func main() {
	baseURL := flag.String("url", "http://localhost:8080", "booking service base URL")
	eventID := flag.String("event", "", "temporary event ID with capacity three")
	flag.Parse()
	if *eventID == "" {
		fail(errors.New("event is required"))
	}

	client := &http.Client{Timeout: 5 * time.Second}
	duplicates := concurrent(client, *baseURL, *eventID, 20, func(int) string { return "duplicate-" + *eventID })
	firstID := ""
	created := 0
	for _, result := range duplicates {
		if result.err != nil || result.status < 200 || result.status >= 300 {
			fail(fmt.Errorf("duplicate request failed: status=%d body=%s error=%v", result.status, result.body, result.err))
		}
		if firstID == "" {
			firstID = result.booking.Booking.ID
		}
		if result.booking.Booking.ID != firstID {
			fail(fmt.Errorf("duplicate returned booking %s, want %s", result.booking.Booking.ID, firstID))
		}
		if !result.booking.Replayed {
			created++
		}
	}
	if created != 1 {
		fail(fmt.Errorf("duplicate race created %d bookings, want 1", created))
	}

	racers := concurrent(client, *baseURL, *eventID, 12, func(index int) string {
		return fmt.Sprintf("racer-%s-%02d", *eventID, index)
	})
	successes, soldOut := 0, 0
	for _, result := range racers {
		switch {
		case result.err != nil:
			fail(result.err)
		case result.status == http.StatusCreated:
			successes++
		case result.status == http.StatusConflict:
			soldOut++
		default:
			fail(fmt.Errorf("racer returned status=%d body=%s", result.status, result.body))
		}
	}
	if successes != 2 || soldOut != 10 {
		fail(fmt.Errorf("inventory race: successes=%d sold_out=%d, want 2 and 10", successes, soldOut))
	}

	fmt.Printf("PASS duplicate_callers=20 booking_id=%s durable_rows=1\n", firstID)
	fmt.Printf("PASS capacity=3 total_confirmed=3 competing_successes=%d sold_out=%d\n", successes, soldOut)
}

func concurrent(client *http.Client, baseURL, eventID string, callers int, key func(int) string) []outcome {
	results := make([]outcome, callers)
	var group sync.WaitGroup
	group.Add(callers)
	for index := 0; index < callers; index++ {
		index := index
		go func() {
			defer group.Done()
			results[index] = create(client, baseURL, eventID, key(index))
		}()
	}
	group.Wait()
	return results
}

func create(client *http.Client, baseURL, eventID, key string) outcome {
	body, err := json.Marshal(map[string]any{
		"event_id": eventID, "customer_id": "integration-learner", "seats": 1,
	})
	if err != nil {
		return outcome{err: err}
	}
	request, err := http.NewRequest(http.MethodPost, baseURL+"/v1/bookings", bytes.NewReader(body))
	if err != nil {
		return outcome{err: err}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", key)
	httpResponse, err := client.Do(request)
	if err != nil {
		return outcome{err: err}
	}
	defer httpResponse.Body.Close()
	responseBody, err := io.ReadAll(httpResponse.Body)
	if err != nil {
		return outcome{status: httpResponse.StatusCode, err: err}
	}
	result := outcome{status: httpResponse.StatusCode, body: string(responseBody)}
	if httpResponse.StatusCode >= 200 && httpResponse.StatusCode < 300 {
		result.err = json.Unmarshal(responseBody, &result.booking)
	}
	return result
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
