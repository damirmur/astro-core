package main

// llm_queue.go — сериализация локальных LLM-вызовов astro-core.
//
// Локальный llama-server работает с --parallel 1 и --models-max 1: одновременные
// запросы из прогноза, ежедневного календаря, гороскопов и админских
// генераций встают в очередь внутри llama-server, а таймаут клиента при этом
// уже тикает. Поэтому все локальные вызовы внутри процесса проходят через
// общий семафор на один слот, а таймаут HTTP-клиента отсчитывается только
// после его получения. Кросс-процессная координация со статьями/Вики
// site-cloud (owner=daily) — через dailyLLMAcquire.

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"
)

// Пауза между попытками взять общий слот у site-cloud (занят или ошибка 5xx)
// и общий дедлайн ожидания слота на один юнит (в тестах уменьшаются).
var (
	forecastSlotRetryDelay  = 2 * time.Second
	forecastSlotWaitTimeout = 5 * time.Minute
)

// localLLMSlot — один слот локальной модели на процесс astro-core.
var localLLMSlot = make(chan struct{}, 1)

// llmIsLocalBase — адрес модели локальный/приватный (llama-server).
func llmIsLocalBase(baseURL string) bool {
	return dailyLocalLLMBase(baseURL) || forecastIsLocalURL(baseURL)
}

// llmWaitLocalSlot ждёт свободный слот локального вызова. Возвращает функцию
// освобождения; при отмене ctx возвращает ошибку контекста.
func llmWaitLocalSlot(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	select {
	case localLLMSlot <- struct{}{}:
		if d := time.Since(start); d > 5*time.Second {
			log.Printf("Прогноз LLM: ожидание слота локальной модели %.1f с", d.Seconds())
		}
		return func() { <-localLLMSlot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// forecastAcquireSharedSlot — взять общий слот локальной модели у site-cloud
// (owner=daily) на время юнита прогноза. Если слот занят статьями/Вики или
// другим daily-вызовом (409), ждём освобождения как очередь; ошибки 5xx и
// сети тоже повторяем с паузой; 4xx (кроме 429) — фатальная ошибка. Ожидание
// ограничено forecastSlotWaitTimeout, чтобы фоновый раннер не завис навсегда;
// при недоступности site-cloud dailyLLMAcquire возвращает no-op.
func forecastAcquireSharedSlot(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	wctx := ctx
	if forecastSlotWaitTimeout > 0 {
		var cancel context.CancelFunc
		wctx, cancel = context.WithTimeout(ctx, forecastSlotWaitTimeout)
		defer cancel()
	}
	start := time.Now()
	loggedErr := false
	var lastErr error
	for {
		release, err := dailyLLMAcquire("daily")
		if err == nil {
			if d := time.Since(start); d > 5*time.Second {
				log.Printf("Прогноз LLM: ожидание слота локальной модели %.1f с", d.Seconds())
			}
			return release, nil
		}
		lastErr = err
		if err != errDailySlotBusy {
			msg := err.Error()
			if strings.Contains(msg, "HTTP 4") && !strings.Contains(msg, "HTTP 429") {
				return nil, fmt.Errorf("слот локальной модели недоступен: %w", err)
			}
			if !loggedErr {
				loggedErr = true
				log.Printf("Прогноз LLM: ошибка получения слота локальной модели: %v (повторяем)", err)
			}
		} else if d := time.Since(start); d > 30*time.Second && !loggedErr {
			loggedErr = true
			log.Printf("Прогноз LLM: ждём слот локальной модели %.0f с (занят)", d.Seconds())
		}
		t := time.NewTimer(forecastSlotRetryDelay)
		select {
		case <-wctx.Done():
			t.Stop()
			if wctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
				return nil, fmt.Errorf("не дождались слота локальной модели за %s: %v", forecastSlotWaitTimeout, lastErr)
			}
			return nil, fmt.Errorf("ожидание слота локальной модели прервано: %w", wctx.Err())
		case <-t.C:
		}
	}
}
