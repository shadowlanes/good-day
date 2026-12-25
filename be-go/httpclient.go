package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

var httpClient = &http.Client{Timeout: 30 * time.Second}

// getBody fetches a URL. Errors never contain the URL, because its query holds an API key.
func getBody(ctx context.Context, base string, params url.Values) ([]byte, error) {
	if len(params) > 0 {
		base += "?" + params.Encode()
	}
	for attempt := 1; ; attempt++ {
		body, wait, err := getOnce(ctx, base)
		if err == nil || wait <= 0 || wait > time.Minute || attempt == 3 {
			return body, err
		}
		if err := sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// getOnce also returns how long the server asked to wait, if it did.
func getOnce(ctx context.Context, address string) (body []byte, wait time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, 0, errors.New("invalid request URL")
	}
	req.Header.Set("User-Agent", "world-news-reader/1.0") // Wikipedia and some feeds reject Go's default
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, 0, withoutURL(err)
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, withoutURL(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return nil, time.Duration(seconds) * time.Second, fmt.Errorf("Request failed with status code %d", resp.StatusCode)
	}
	return body, 0, nil
}

func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
