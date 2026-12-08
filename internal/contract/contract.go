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
