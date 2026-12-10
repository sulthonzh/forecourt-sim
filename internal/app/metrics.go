package app

import (
	"github.com/sulthonzh/forecourt-sim/internal/metrics"
)

// stationMetrics holds the station's metric series: counters that
// increment at the event sites and gauges read at scrape time. The
// metrics are operational telemetry: they never touch the virtual
// clock, and the /metrics scrape is excluded from transcripts.
type stationMetrics struct {
	// shed counts the connections closed at the per-listener cap.
	shed *metrics.CounterVec
}

// newStationMetrics builds the series with their names and help
// texts; the labels follow the plan's families.
func newStationMetrics() *stationMetrics {
	return &stationMetrics{
		shed: metrics.NewCounterVec(
			"forecourt_sim_connections_shed_total",
			"connections accepted then closed at the per-listener cap, no bytes sent",
			"listener"),
	}
}

// shedConn counts one shed connection of a listener.
func (m *stationMetrics) shedConn(listener string) {
	m.shed.With(listener).Inc()
}

// shedCount is the shed count of one listener (the tests).
func (m *stationMetrics) shedCount(listener string) int64 {
	return m.shed.With(listener).Value()
}
