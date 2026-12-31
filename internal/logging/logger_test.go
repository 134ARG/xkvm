package logging

import (
	"io"
	"sync"
	"testing"

	"github.com/rs/zerolog"
)

func TestConcurrentLoggerCreation(t *testing.T) {
	logger := NewLogger(zerolog.New(io.Discard))

	const goroutines = 8

	var wg sync.WaitGroup
	start := make(chan struct{})

	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start

			if logger.getLogger("ice") == nil {
				t.Error("missing shared logger")
			}
		}()
	}

	close(start)
	wg.Wait()
}
