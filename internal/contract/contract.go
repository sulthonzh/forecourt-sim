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
