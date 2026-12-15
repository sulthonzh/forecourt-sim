// SPDX-License-Identifier: Apache-2.0
package app

import (
	"encoding/json"
	"strconv"
	"sync/atomic"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/metrics"
)

// stationMetrics holds the station's metric series: counters that
// increment at the event sites and gauges read at scrape time. The
// metrics are operational telemetry: they never touch the virtual
// clock, and the /metrics scrape is answered before the router's
// dispatch, so it writes no transcript record and consumes no
// station sequence number.
type stationMetrics struct {
	// messages counts wire frames per surface and direction.
	messages *metrics.CounterVec
	// unknownCommands counts unknown_type responses on the NDJSON
	// surfaces and the anomaly observer events of the fsc and atg.
	unknownCommands *metrics.CounterVec
	// oversizedDropped counts dropped over-length frames: the NDJSON
	// frame cap, the fsc line cap, the atg receive buffer.
	oversizedDropped *metrics.CounterVec
	// broadcasts counts event deliveries to subscribers.
	broadcasts *metrics.CounterVec
	// shed counts the connections closed at the per-listener cap.
	shed *metrics.CounterVec
	// writeDrops counts connections closed because a device write
	// failed: a stalled reader past the write deadline.
	writeDrops *metrics.CounterVec
	// controlRequests counts answered control plane requests.
	controlRequests *metrics.CounterVec
	// printerDroppedReceipts counts receipt cuts past the per-run
	// ceiling (no file minted).
	printerDroppedReceipts *metrics.CounterVec
	// controlDeadlineDrops counts control connections a read
	// deadline closed (the slowloris defense firing).
	controlDeadlineDrops *metrics.CounterVec
	// transcriptRecords/Bytes/Dropped count the transcript write
	// path: records and bytes written, records refused past the
	// ceiling.
	transcriptRecords *metrics.CounterVec
	transcriptBytes   *metrics.CounterVec
	transcriptDropped *metrics.CounterVec
	// fccMuteDropped counts frames dropped at the mute queue cap.
	fccMuteDropped *metrics.CounterVec

	// deviceConnections reads the live device connection counts.
	deviceConnections *metrics.GaugeFamily
	// controlInflight reads the control requests executing endpoint
	// logic.
	controlInflight *metrics.GaugeFamily
	// fccMuteQueueDepth reads the deepest subscriber mute queue.
	fccMuteQueueDepth *metrics.GaugeFamily
	// fccMuted reads the fcc_mute fault state.
	fccMuted *metrics.GaugeFamily
	// printerUnknownCommands reads the printer's unknown command
	// count (a gauge: a reset restores the printer counters).
	printerUnknownCommands *metrics.GaugeFamily
	// lastActivity reads the wall-clock second of the last
	// completed read per single-session listener.
	lastActivity *metrics.GaugeFamily

	inflight atomic.Int64
}

// newStationMetrics builds the series with their names and help
// texts.
func newStationMetrics() *stationMetrics {
	return &stationMetrics{
		messages: metrics.NewCounterVec("forecourt_sim_messages_total",
			"wire frames per surface and direction", "surface", "dir"),
		unknownCommands: metrics.NewCounterVec("forecourt_sim_unknown_commands_total",
			"unknown commands per surface", "surface"),
		oversizedDropped: metrics.NewCounterVec("forecourt_sim_oversized_dropped_total",
			"frames dropped for passing a length cap, per surface", "surface"),
		broadcasts: metrics.NewCounterVec("forecourt_sim_events_broadcast_total",
			"event deliveries to subscribers per surface", "surface"),
		shed: metrics.NewCounterVec("forecourt_sim_connections_shed_total",
			"connections accepted then closed at the per-listener cap, no bytes sent", "listener"),
		writeDrops: metrics.NewCounterVec("forecourt_sim_write_timeouts_total",
			"connections closed after a device write timed out, per listener", "listener"),
		controlRequests: metrics.NewCounterVec("forecourt_sim_control_requests_total",
			"answered control plane requests", "endpoint", "method", "status"),
		printerDroppedReceipts: metrics.NewCounterVec("forecourt_sim_printer_dropped_receipts_total",
			"receipt cuts past the per-run ceiling, no file minted"),
		controlDeadlineDrops: metrics.NewCounterVec("forecourt_sim_control_read_deadline_drops_total",
			"control connections closed by the read deadline"),
		transcriptRecords: metrics.NewCounterVec("forecourt_sim_transcript_records_total",
			"transcript records written"),
		transcriptBytes: metrics.NewCounterVec("forecourt_sim_transcript_bytes_total",
			"transcript bytes written, line breaks included"),
		transcriptDropped: metrics.NewCounterVec("forecourt_sim_transcript_dropped_total",
			"transcript records refused past the byte ceiling"),
		fccMuteDropped: metrics.NewCounterVec("forecourt_sim_fcc_mute_dropped_total",
			"frames dropped at the mute queue cap, oldest dropped"),
		deviceConnections: metrics.NewGaugeFamily("forecourt_sim_device_connections",
			"live device connections per listener", "listener"),
		controlInflight: metrics.NewGaugeFamily("forecourt_sim_control_inflight",
			"control requests executing endpoint logic"),
		fccMuteQueueDepth: metrics.NewGaugeFamily("forecourt_sim_fcc_mute_queue_depth",
			"deepest subscriber mute queue while the fcc_mute fault is on"),
		fccMuted: metrics.NewGaugeFamily("forecourt_sim_fcc_muted",
			"the fcc_mute fault state (1 on, 0 off)"),
		printerUnknownCommands: metrics.NewGaugeFamily("forecourt_sim_printer_unknown_commands",
			"unknown printer commands counted by the parser"),
		lastActivity: metrics.NewGaugeFamily("forecourt_sim_last_activity_seconds",
			"wall-clock unix seconds of the last completed read per listener", "listener"),
	}
}

// registerGauges wires the live gauge readers; LoadWithDoc calls it
// once every component is assembled.
func (s *Station) registerGauges() {
	m := s.m
	m.deviceConnections.Observe([]string{"fcc"}, func() int64 {
		return int64(s.fccSvc.SubscriberCount())
	})
	m.deviceConnections.Observe([]string{"dispenser"}, func() int64 {
		return int64(s.dispConns.count())
	})
	m.deviceConnections.Observe([]string{"payment"}, func() int64 {
		return int64(s.payConns.count())
	})
	m.deviceConnections.Observe([]string{"printer"}, func() int64 {
		return int64(s.printConns.count())
	})
	m.deviceConnections.Observe([]string{"fsc"}, func() int64 {
		return int64(s.fscCtrl.Connections())
	})
	m.deviceConnections.Observe([]string{"atg"}, func() int64 {
		return int64(s.atg.Connections())
	})
	m.controlInflight.Observe(nil, func() int64 { return m.inflight.Load() })
	m.fccMuteQueueDepth.Observe(nil, func() int64 { return int64(s.fccSvc.MuteQueueDepth()) })
	m.fccMuted.Observe(nil, func() int64 {
		if s.fccSvc.Muted() {
			return 1
		}
		return 0
	})
	m.printerUnknownCommands.Observe(nil, func() int64 {
		return s.printer.Status().UnknownCommands
	})
	m.lastActivity.Observe([]string{"fsc"}, func() int64 {
		return s.fscCtrl.LastActivityUnix()
	})
	m.lastActivity.Observe([]string{"atg"}, func() int64 {
		return s.atg.LastActivityUnix()
	})
}

// metricsText renders every metric family of the station (the
// /metrics scrape).
func (s *Station) metricsText() []byte {
	return metrics.Render([]metrics.Family{
		s.m.messages.Family(),
		s.m.unknownCommands.Family(),
		s.m.oversizedDropped.Family(),
		s.m.broadcasts.Family(),
		s.m.shed.Family(),
		s.m.writeDrops.Family(),
		s.m.controlRequests.Family(),
		s.m.printerDroppedReceipts.Family(),
		s.m.controlDeadlineDrops.Family(),
		s.m.transcriptRecords.Family(),
		s.m.transcriptBytes.Family(),
		s.m.transcriptDropped.Family(),
		s.m.fccMuteDropped.Family(),
		s.m.deviceConnections.Family(),
		s.m.controlInflight.Family(),
		s.m.fccMuteQueueDepth.Family(),
		s.m.fccMuted.Family(),
		s.m.printerUnknownCommands.Family(),
		s.m.lastActivity.Family(),
	})
}

func (m *stationMetrics) msgIn(surface string)  { m.messages.With(surface, "in").Inc() }
func (m *stationMetrics) msgOut(surface string) { m.messages.With(surface, "out").Inc() }

func (m *stationMetrics) unknownCmd(surface string) { m.unknownCommands.With(surface).Inc() }
func (m *stationMetrics) oversized(surface string)  { m.oversizedDropped.With(surface).Inc() }
func (m *stationMetrics) broadcast(surface string)  { m.broadcasts.With(surface).Inc() }

// shedConn counts one shed connection of a listener.
func (m *stationMetrics) shedConn(listener string) {
	m.shed.With(listener).Inc()
}

// writeDrop counts one connection dropped for a failed write.
func (m *stationMetrics) writeDrop(listener string) {
	m.writeDrops.With(listener).Inc()
}

// shedCount is the shed count of one listener (the tests).
func (m *stationMetrics) shedCount(listener string) int64 {
	return m.shed.With(listener).Value()
}

// muteDropped counts one frame dropped at the mute queue cap.
func (m *stationMetrics) muteDropped() { m.fccMuteDropped.With().Inc() }

// transcriptRecord counts one transcript record written.
func (m *stationMetrics) transcriptRecord() { m.transcriptRecords.With().Inc() }

// transcriptBytesN counts transcript bytes written.
func (m *stationMetrics) transcriptBytesN(n int64) { m.transcriptBytes.With().Add(n) }

// transcriptDrop counts one transcript record refused past the
// ceiling.
func (m *stationMetrics) transcriptDrop() { m.transcriptDropped.With().Inc() }

// controlDeadlineDrop counts one control connection a read deadline
// closed.
func (m *stationMetrics) controlDeadlineDrop() {
	m.controlDeadlineDrops.With().Inc()
}

// printerReceiptDrop counts one receipt cut past the per-run
// ceiling.
func (m *stationMetrics) printerReceiptDrop() {
	m.printerDroppedReceipts.With().Inc()
}

// controlReq counts one answered control plane request.
func (m *stationMetrics) controlReq(endpoint, method string, status int) {
	m.controlRequests.With(endpoint, method, strconv.Itoa(status)).Inc()
}

// inflightEnter and inflightLeave bracket one control request's
// endpoint logic.
func (m *stationMetrics) inflightEnter() { m.inflight.Add(1) }
func (m *stationMetrics) inflightLeave() { m.inflight.Add(-1) }

// respErrorCode reads a response frame's error code ("" when the
// frame is not a response or carries no error).
func respErrorCode(env contract.Envelope) string {
	if env.Type != "response" {
		return ""
	}
	var rd contract.ResponseData
	if json.Unmarshal(env.Data, &rd) != nil || rd.Error == nil {
		return ""
	}
	return rd.Error.Code
}
