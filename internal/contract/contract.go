// SPDX-License-Identifier: Apache-2.0
// Package contract holds the Go types that mirror the contracts/v1
// JSON Schemas one to one. Volumes are integer milli-litres; money is
// integer minor units (IDR, exponent 0). Never floats for amounts.
package contract

import "encoding/json"

// VolumeML is a volume in integer milli-litres.
type VolumeML int64

// MinorUnits is money in integer minor units (IDR, exponent 0).
type MinorUnits int64

// Envelope wraps every message on every JSON interface.
type Envelope struct {
	V    int             `json:"v"`
	Type string          `json:"type"`
	ID   string          `json:"id,omitempty"`
	Seq  int64           `json:"seq,omitempty"`
	Ts   string          `json:"ts"`
	Data json.RawMessage `json:"data,omitempty"`
}

// ResponseData is the data payload of a response envelope.
type ResponseData struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error carries a machine readable code and a human message.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// TsLayout is the wire timestamp layout: RFC 3339 UTC with mandatory
// milliseconds and a Z suffix (a superset of the schema pattern).
const TsLayout = "2006-01-02T15:04:05.000Z"

// StationDocument is the station configuration: products, tanks and
// fuelling points. It is returned by request.get_station.
type StationDocument struct {
	StationID      string          `json:"station_id"`
	Name           string          `json:"name"`
	Currency       string          `json:"currency"`
	Products       []Product       `json:"products"`
	Tanks          []Tank          `json:"tanks"`
	FuellingPoints []FuellingPoint `json:"fuelling_points"`
}

// Product is a grade of fuel with its current unit price.
type Product struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	UnitPriceMinor MinorUnits `json:"unit_price_minor"`
}

// Tank stores one product with integer milli-litre quantities.
type Tank struct {
	ID             string   `json:"id"`
	ProductID      string   `json:"product_id"`
	CapacityML     VolumeML `json:"capacity_ml"`
	OpeningStockML VolumeML `json:"opening_stock_ml"`
}

// FuellingPoint is one pump with one or more nozzles.
type FuellingPoint struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Nozzles []Nozzle `json:"nozzles"`
}

// Nozzle dispenses one product.
type Nozzle struct {
	ID        string `json:"id"`
	ProductID string `json:"product_id"`
}

// Preset is a dispense limit: by volume, by amount, up to a full tank
// or none (PTS-2 R12 page 43).
type Preset struct {
	Kind        string      `json:"kind"`
	VolumeML    *VolumeML   `json:"volume_ml,omitempty"`
	AmountMinor *MinorUnits `json:"amount_minor,omitempty"`
}

// AuthoriseData also serves preset updates (Preset set) and, with only
// FuellingPoint set, stop/lock/unlock/clear/get_fp requests.
type AuthoriseData struct {
	FuellingPoint string  `json:"fuelling_point"`
	Nozzle        string  `json:"nozzle,omitempty"`
	UserID        string  `json:"user_id,omitempty"`
	Preset        *Preset `json:"preset,omitempty"`
}

// PresetData is the payload of request.preset: a fuelling point and
// the new dispense limit.
type PresetData struct {
	FuellingPoint string  `json:"fuelling_point"`
	Preset        *Preset `json:"preset"`
}

// PriceData sets a product price.
type PriceData struct {
	ProductID      string     `json:"product_id"`
	UnitPriceMinor MinorUnits `json:"unit_price_minor"`
}

// FpRef names one fuelling point.
type FpRef struct {
	FuellingPoint string `json:"fuelling_point"`
}

// TotalsResult carries per-nozzle totalisers.
type TotalsResult struct {
	Nozzle           string     `json:"nozzle"`
	VolumeTotalML    VolumeML   `json:"volume_total_ml"`
	AmountTotalMinor MinorUnits `json:"amount_total_minor"`
}

// NozzleRef names one nozzle.
type NozzleRef struct {
	Nozzle string `json:"nozzle"`
}

// PriceResult answers get_price.
type PriceResult struct {
	ProductID      string     `json:"product_id"`
	UnitPriceMinor MinorUnits `json:"unit_price_minor"`
}

// TotalsQuery asks for one nozzle's totals.
type TotalsQuery struct {
	Nozzle string `json:"nozzle"`
}

// AcceptedResult answers the fuelling-point operations.
type AcceptedResult struct {
	Accepted       bool       `json:"accepted"`
	UnitPriceMinor MinorUnits `json:"unit_price_minor,omitempty"`
}

// FpStatus is the fuelling-point widget (state, flags, live values).
type FpStatus struct {
	FuellingPoint      string     `json:"fuelling_point"`
	State              string     `json:"state"`
	Authorised         bool       `json:"authorised"`
	Suspended          bool       `json:"suspended"`
	TransactionPending bool       `json:"transaction_pending"`
	Nozzle             string     `json:"nozzle,omitempty"`
	ProductID          string     `json:"product_id,omitempty"`
	DeliveredML        VolumeML   `json:"delivered_ml"`
	AmountMinor        MinorUnits `json:"amount_minor"`
	UnitPriceMinor     MinorUnits `json:"unit_price_minor,omitempty"`
	UserID             string     `json:"user_id,omitempty"`
	TransactionID      int64      `json:"transaction_id,omitempty"`
}

// Transaction carries the delivered transaction (columns per PTS-2 R12
// page 67).
type Transaction struct {
	TransactionID    int64      `json:"transaction_id"`
	FuellingPoint    string     `json:"fuelling_point"`
	Nozzle           string     `json:"nozzle"`
	UserID           string     `json:"user_id"`
	VolumeML         VolumeML   `json:"volume_ml"`
	AmountMinor      MinorUnits `json:"amount_minor"`
	UnitPriceMinor   MinorUnits `json:"unit_price_minor"`
	VolumeTotalML    VolumeML   `json:"volume_total_ml"`
	AmountTotalMinor MinorUnits `json:"amount_total_minor"`
	Ts               string     `json:"ts"`
	TsStart          string     `json:"ts_start"`
	TCVolumeML       VolumeML   `json:"tc_volume_ml"`
	TagLength        int        `json:"tag_length"`
	Tag              string     `json:"tag"`
}

// PriceChangedData announces that a price change took effect.
type PriceChangedData struct {
	ProductID      string     `json:"product_id"`
	UnitPriceMinor MinorUnits `json:"unit_price_minor"`
}

// DeviceStatusData announces a device state change.
type DeviceStatusData struct {
	Device string `json:"device"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// AlarmData announces an alarm (tank low, device offline).
type AlarmData struct {
	Code     string `json:"code"`
	Device   string `json:"device,omitempty"`
	Severity string `json:"severity"`
	Detail   string `json:"detail,omitempty"`
}

// DispenserRef names one dispenser.
type DispenserRef struct {
	Dispenser string `json:"dispenser"`
}

// DispenserStatus is the device level status of one dispenser.
type DispenserStatus struct {
	Dispenser        string     `json:"dispenser"`
	State            string     `json:"state"`
	Nozzles          []FpStatus `json:"nozzles"`
	VolumeTotalML    VolumeML   `json:"volume_total_ml,omitempty"`
	AmountTotalMinor MinorUnits `json:"amount_total_minor,omitempty"`
}

// SaleData opens a payment dialog.
type SaleData struct {
	Reference   string     `json:"reference"`
	AmountMinor MinorUnits `json:"amount_minor"`
	Currency    string     `json:"currency"`
	Method      string     `json:"method"`
}

// ReferenceQuery names a payment reference.
type ReferenceQuery struct {
	Reference string `json:"reference"`
}

// SaleAccepted answers request.sale.
type SaleAccepted struct {
	Accepted        bool   `json:"accepted"`
	TerminalID      string `json:"terminal_id"`
	ResultTimeoutMS int64  `json:"result_timeout_ms"`
}

// QRPresentData opens a QRIS merchant-presented dialog.
type QRPresentData struct {
	Reference   string     `json:"reference"`
	AmountMinor MinorUnits `json:"amount_minor"`
	Currency    string     `json:"currency"`
}

// QRPresentResult answers request.qr_present.
type QRPresentResult struct {
	Accepted  bool   `json:"accepted"`
	QRString  string `json:"qr_string"`
	ExpiresAt string `json:"expires_at"`
}

// StatusResult answers request.status.
type StatusResult struct {
	Reference string `json:"reference"`
	State     string `json:"state"`
}

// PaymentResultData is the terminal's final word on a sale.
type PaymentResultData struct {
	Reference   string     `json:"reference"`
	Outcome     string     `json:"outcome"`
	AmountMinor MinorUnits `json:"amount_minor"`
	Method      string     `json:"method"`
}

// ReversalResultData is the final word on a reversal.
type ReversalResultData struct {
	Reference string `json:"reference"`
	Outcome   string `json:"outcome"`
}

// QRISStatusData tracks a QRIS dialog.
type QRISStatusData struct {
	Reference   string     `json:"reference"`
	State       string     `json:"state"`
	AmountMinor MinorUnits `json:"amount_minor"`
}

// Receipt is the rendered record of one closed receipt.
type Receipt struct {
	ReceiptID int64    `json:"receipt_id"`
	Lines     []string `json:"lines"`
	Cuts      int      `json:"cuts"`
	Bytes     int      `json:"bytes"`
}

// PrinterStatus is the printer device state.
type PrinterStatus struct {
	State           string `json:"state"`
	Receipts        int64  `json:"receipts"`
	Lines           int64  `json:"lines"`
	Cuts            int64  `json:"cuts"`
	UnknownCommands int64  `json:"unknown_commands"`
}

// ClockState is the control plane's view of the virtual clock.
type ClockState struct {
	Now   string  `json:"now"`
	Nanos int64   `json:"nanos"`
	Mode  string  `json:"mode"`
	Speed float64 `json:"speed"`
	Seed  int64   `json:"seed"`
}

// ClockInput advances the clock or changes the speed (manual mode).
type ClockInput struct {
	AdvanceMS *int64   `json:"advance_ms,omitempty"`
	Speed     *float64 `json:"speed,omitempty"`
}

// Fault turns a fault model on or off.
type Fault struct {
	Type string `json:"type"`
	On   bool   `json:"on"`
}

// Action is one control-plane stimulus to the station.
type Action struct {
	Type           string      `json:"type"`
	FuellingPoint  string      `json:"fuelling_point,omitempty"`
	Nozzle         string      `json:"nozzle,omitempty"`
	UserID         string      `json:"user_id,omitempty"`
	ProductID      string      `json:"product_id,omitempty"`
	Tank           string      `json:"tank,omitempty"`
	Reference      string      `json:"reference,omitempty"`
	Tag            string      `json:"tag,omitempty"`
	Outcome        string      `json:"outcome,omitempty"`
	Mode           string      `json:"mode,omitempty"`
	VolumeML       *VolumeML   `json:"volume_ml,omitempty"`
	AmountMinor    *MinorUnits `json:"amount_minor,omitempty"`
	UnitPriceMinor *MinorUnits `json:"unit_price_minor,omitempty"`
	Preset         *Preset     `json:"preset,omitempty"`
}

// Scenario is a timed action script for the scenario engine.
type Scenario struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Steps       []ScenarioStep `json:"steps"`
}

// ScenarioStep fires one action at a virtual time offset.
type ScenarioStep struct {
	AtMS   int64  `json:"at_ms"`
	Action Action `json:"action"`
}

// Snapshot names a captured station state.
type Snapshot struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Ts         string `json:"ts"`
	ClockNanos int64  `json:"clock_nanos"`
}

// ResetInput restores a snapshot or, without an id, the initial state.
type ResetInput struct {
	SnapshotID string `json:"snapshot_id,omitempty"`
}

// OracleTank is the oracle's reconciliation row for one tank.
type OracleTank struct {
	TankID      string   `json:"tank_id"`
	OpeningML   VolumeML `json:"opening_ml"`
	DeliveredML VolumeML `json:"delivered_ml"`
	SoldML      VolumeML `json:"sold_ml"`
	ExpectedML  VolumeML `json:"expected_ml"`
	GaugeML     VolumeML `json:"gauge_ml"`
	VarianceML  int64    `json:"variance_ml"`
	GaugeTs     string   `json:"gauge_ts"`
	Stale       bool     `json:"stale"`
}

// OracleReport carries one row per tank.
type OracleReport struct {
	Tanks []OracleTank `json:"tanks"`
}

// LedgerRecord is one stock movement in the ledger.
type LedgerRecord struct {
	Kind      string   `json:"kind"`
	Tank      string   `json:"tank"`
	VolumeML  VolumeML `json:"volume_ml"`
	Ts        string   `json:"ts"`
	Reference string   `json:"reference,omitempty"`
}

// TranscriptRecord is one line of a recorded transcript.
type TranscriptRecord struct {
	Kind     string           `json:"kind"`
	Conn     int64            `json:"conn,omitempty"`
	Ts       string           `json:"ts"`
	Seq      int64            `json:"seq"`
	Msg      json.RawMessage  `json:"msg,omitempty"`
	Raw      string           `json:"raw,omitempty"`
	Rid      string           `json:"rid,omitempty"`
	Seed     *int64           `json:"seed,omitempty"`
	Epoch    string           `json:"epoch,omitempty"`
	Scenario string           `json:"scenario,omitempty"`
	FillMode string           `json:"fill_mode,omitempty"`
	Config   *StationDocument `json:"config,omitempty"`
}
