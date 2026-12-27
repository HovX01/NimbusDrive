package telegram

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// uploadTelemetryMiddleware surfaces what gotd's pooled uploader otherwise
// hides: part-level FLOOD_WAIT is slept off inside uploader workers and never
// returned as an error to Nimbus, and dead/slow pool connections retry inside
// the pool. Rate-limited logs keep 32 concurrent workers from spamming.
func uploadTelemetryMiddleware(next tg.Invoker) telegram.InvokeFunc {
	var inFlight atomic.Int64
	var mu sync.Mutex
	var lastFloodLog, lastSlowLog, lastErrLog time.Time

	return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
		method := telegram.MethodName(input)
		isPart := method == "upload.saveBigFilePart" || method == "upload.saveFilePart"
		if isPart {
			inFlight.Add(1)
			defer inFlight.Add(-1)
		}
		started := time.Now()
		err := next.Invoke(ctx, input, output)
		elapsed := time.Since(started)
		now := time.Now()

		mu.Lock()
		defer mu.Unlock()
		switch {
		case err != nil:
			if d, ok := tgerr.AsFloodWait(err); ok {
				if now.Sub(lastFloodLog) >= 5*time.Second {
					lastFloodLog = now
					log.Print(floodWaitLogMessage(method, d, err, inFlight.Load()))
				}
			} else if isPart && ctx.Err() == nil && now.Sub(lastErrLog) >= 5*time.Second {
				lastErrLog = now
				log.Printf("telegram RPC %s failed after %s: %v (in_flight=%d)", method, elapsed.Round(time.Millisecond), err, inFlight.Load())
			}
		case isPart && elapsed >= 20*time.Second:
			if now.Sub(lastSlowLog) >= 10*time.Second {
				lastSlowLog = now
				log.Printf("telegram part RPC slow: %s in %s (in_flight=%d)", method, elapsed.Round(time.Millisecond), inFlight.Load())
			}
		}
		return err
	}
}

// floodWaitLogMessage distinguishes Telegram's non-Premium upload throttle
// (FLOOD_PREMIUM_WAIT) from ordinary transient FLOOD_WAIT errors.
func floodWaitLogMessage(method string, delay time.Duration, err error, inFlight int64) string {
	if _, ok := tgerr.AsType(err, tgerr.ErrPremiumFloodWait); ok {
		return fmt.Sprintf("telegram RPC %s: FLOOD_PREMIUM_WAIT %s (Telegram caps upload speed for non-Premium accounts after heavy upload volume; gotd retries inside uploader worker; in_flight=%d)", method, delay, inFlight)
	}
	return fmt.Sprintf("telegram RPC %s: FLOOD_WAIT %s (gotd sleeps inside uploader worker; in_flight=%d)", method, delay, inFlight)
}
