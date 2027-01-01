package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalLLMSlotSerializesCalls(t *testing.T) {
	var active, maxActive atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		for {
			m := maxActive.Load()
			if n <= m || maxActive.CompareAndSwap(m, n) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(120 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"content": "ok"},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()
	base := srv.URL + "/v1"
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := chatCompleteLLMOpts(context.Background(), base, "k", "m", "prompt", 16, 0.2, nil)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("вызов: %v", err)
		}
	}
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("параллельных локальных вызовов: %d, ожидался 1", got)
	}
}

func TestLocalLLMSlotWaitCancelled(t *testing.T) {
	// Занимаем слот вручную и проверяем, что ожидающий вызов отменяется по контексту.
	release, err := llmWaitLocalSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := llmWaitLocalSlot(ctx); err == nil {
		t.Fatal("ожидание слота должно прерываться отменой контекста")
	}
}

func TestForecastAcquireSharedSlotWaitsBusy(t *testing.T) {
	oldDelay := forecastSlotRetryDelay
	forecastSlotRetryDelay = 10 * time.Millisecond
	defer func() { forecastSlotRetryDelay = oldDelay }()
	var acquires, releases atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/llm-slot/acquire":
			n := acquires.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"ok":false,"error":"слот занят"}`))
				return
			}
			w.Header().Set("X-LLM-Slot", "slot-1")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/internal/llm-slot/release":
			releases.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "test-key")
	release, err := forecastAcquireSharedSlot(context.Background())
	if err != nil {
		t.Fatalf("ожидание свободного слота: %v", err)
	}
	release()
	if acquires.Load() < 2 {
		t.Fatalf("должны были повторить acquire после 409, попыток %d", acquires.Load())
	}
	if releases.Load() != 1 {
		t.Fatalf("release не вызван: %d", releases.Load())
	}
}

func TestForecastAcquireSharedSlotTimeout(t *testing.T) {
	oldDelay, oldTimeout := forecastSlotRetryDelay, forecastSlotWaitTimeout
	forecastSlotRetryDelay = 5 * time.Millisecond
	forecastSlotWaitTimeout = 40 * time.Millisecond
	defer func() {
		forecastSlotRetryDelay, forecastSlotWaitTimeout = oldDelay, oldTimeout
	}()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"ok":false,"error":"слот занят"}`))
	}))
	defer srv.Close()
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "test-key")
	start := time.Now()
	_, err := forecastAcquireSharedSlot(context.Background())
	if err == nil || !strings.Contains(err.Error(), "не дождались слота") {
		t.Fatalf("ожидали ошибку дедлайна ожидания слота, получили %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("ожидание слота не ограничено дедлайном: %s", time.Since(start))
	}
}

func TestForecastAcquireSharedSlotFailsFastOnAuth(t *testing.T) {
	oldDelay, oldTimeout := forecastSlotRetryDelay, forecastSlotWaitTimeout
	forecastSlotRetryDelay = 5 * time.Millisecond
	forecastSlotWaitTimeout = time.Second
	defer func() {
		forecastSlotRetryDelay, forecastSlotWaitTimeout = oldDelay, oldTimeout
	}()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "test-key")
	_, err := forecastAcquireSharedSlot(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("ожидали фатальную ошибку 403, получили %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("403 не должен ретраиться: вызовов %d", calls.Load())
	}
}

func TestForecastAcquireSharedSlotRetries5xx(t *testing.T) {
	oldDelay, oldTimeout := forecastSlotRetryDelay, forecastSlotWaitTimeout
	forecastSlotRetryDelay = 5 * time.Millisecond
	forecastSlotWaitTimeout = time.Second
	defer func() {
		forecastSlotRetryDelay, forecastSlotWaitTimeout = oldDelay, oldTimeout
	}()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/llm-slot/acquire" {
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("X-LLM-Slot", "slot-2")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "test-key")
	release, err := forecastAcquireSharedSlot(context.Background())
	if err != nil {
		t.Fatalf("5xx должна ретраиться до успеха: %v", err)
	}
	release()
	if calls.Load() < 2 {
		t.Fatalf("не было повтора после 500: %d", calls.Load())
	}
}
