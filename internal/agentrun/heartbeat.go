package agentrun

import (
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// heartbeat gives progress a line at each interval until stop, which returns once
// no more can come.
func heartbeat(interval time.Duration, progress func(line string)) (stop func()) {
	// Once the harness that reads the output is gone, writing a line would end mh
	// in mid-run. Ignoring the signal instead would pass that on to the children.
	pipe := make(chan os.Signal, 1)
	signal.Notify(pipe, syscall.SIGPIPE)
	begin, ticker := time.Now(), time.NewTicker(interval)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-quit:
				return
			case <-ticker.C:
				progress("still running after " + minutes(time.Since(begin)))
			}
		}
	}()
	return func() {
		ticker.Stop()
		close(quit)
		<-done
		signal.Stop(pipe)
	}
}

// minutes formats d as in 5m or 1h5m.
func minutes(d time.Duration) string {
	return strings.TrimSuffix(d.Round(time.Minute).String(), "0s")
}
