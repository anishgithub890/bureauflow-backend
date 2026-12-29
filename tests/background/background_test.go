// Package background_test checks the loops that the worker runs.
package background_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"bureauflow/internal/platform/background"
)

func TestEveryStartsAtOnceAndSurvivesFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		ctx, stop := context.WithCancel(context.Background())
		var runs atomic.Int32

		go background.Every(ctx, slog.New(slog.NewTextHandler(&logs, nil)), "send reminders", time.Minute, func(context.Context) error {
			runs.Add(1)
			return errors.New("boom")
		})
		synctest.Wait()
		assert.EqualValues(t, 1, runs.Load())
		time.Sleep(2*time.Minute + time.Second)
		assert.EqualValues(t, 3, runs.Load())
		stop()
		synctest.Wait()

		assert.Contains(t, logs.String(), `msg="send reminders" error=boom`)
		assert.EqualValues(t, 3, runs.Load())
	})
}

func TestDrainStopsWhenNothingIsLeft(t *testing.T) {
	left := 3
	next := func(context.Context) (bool, error) {
		left--
		return left >= 0, nil
	}
	assert.NoError(t, background.Drain(context.Background(), next))
	assert.Equal(t, -1, left)

	failed := errors.New("failed")
	assert.ErrorIs(t, background.Drain(context.Background(), func(context.Context) (bool, error) { return true, failed }), failed)
}
