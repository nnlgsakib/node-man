package ui

import (
	"context"
	"crypto/tls"
	"net/http"
	"testing"
	"time"
)

// The IP listener serves HTTPS and drops a client's X-Forwarded-For (it would fake clientIP).
func TestServeIP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 1)
	go serveIP(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got <- r.Header.Get("X-Forwarded-For") }))
	c := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	var err error
	for range 20 {
		req, _ := http.NewRequest("GET", "https://127.0.0.1:8443/", nil)
		req.Header.Set("X-Forwarded-For", "1.2.3.4")
		var resp *http.Response
		if resp, err = c.Do(req); err == nil {
			resp.Body.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	if xff := <-got; xff != "" {
		t.Fatalf("X-Forwarded-For kept: %q", xff)
	}
}
