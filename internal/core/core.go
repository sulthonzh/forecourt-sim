// SPDX-License-Identifier: Apache-2.0
// Package core holds the station's internal truth: products, live
// prices, per-tank stock in integer milli-litres, per-nozzle
// totalisers, the transaction counter, alarms and the ledger. It never
// appears on a POS-facing interface directly; the fuelling-point and
// device machines read from it.
package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
)

// maxLedgerBytes is the ledger file byte ceiling: past it, the file
// stops growing at a record boundary (never a partial record) and
// one ledger_capped line signals the stop. The in-memory ledger (the
// snapshots) keeps recording; the ceiling bounds the disk file.
// Package var so tests can shorten it.
var maxLedgerBytes int64 = 256 << 20

// Error is a core failure carrying the wire error code the services
// map onto a response.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Amount prices a volume: (price * ml + 500) / 1000, integer division,
// round half up. The formula appears here and nowhere else.
func Amount(price contract.MinorUnits, ml contract.VolumeML) contract.MinorUnits {
	return (price*contract.MinorUnits(ml) + 500) / 1000
}

// Station is the core state of one station. The fuelling-point
// machines, the fcc and dispenser surfaces and the control plane all
// touch it from different goroutines, so every exported method that
// reads or writes live state takes mu. Lock order: machine, then
// core, then clock. The config-derived maps (doc, capacity, product
// and tank lookup) never change after Load and need no lock.
type Station struct {
	mu sync.Mutex

	doc       contract.StationDocument
	prices    map[string]contract.MinorUnits
	stock     map[string]contract.VolumeML
	capacity  map[string]contract.VolumeML
	productOf map[string]string // nozzle id -> product id
	tankOf    map[string]string // nozzle id -> tank id
	totals    map[string]contract.TotalsResult
	txnSeq    int64
	ledger    []contract.LedgerRecord
	alarms    []contract.AlarmData
	lowSeen   map[string]bool
	openSale  map[string]contract.VolumeML // tank id -> delivered of open sales
	dataDir   string
	clkRef    *clock.Clock

	// Log is the operation log for the ledger file errors and the
	// ceiling crossing (nil stays silent; the station wires it).
	Log *oplog.Logger

	// ledgerBytes and ledgerCapped track the ledger file: bytes
	// written and whether the ceiling already stopped it.
	ledgerBytes  int64
	ledgerCapped bool
}

// Load builds the core from a station document. With a dataDir set,
// ledger records append to <dataDir>/ledger.ndjson.
func Load(doc contract.StationDocument, dataDir string) (*Station, error) {
	s := &Station{
		doc:       doc,
		prices:    map[string]contract.MinorUnits{},
		stock:     map[string]contract.VolumeML{},
		capacity:  map[string]contract.VolumeML{},
		productOf: map[string]string{},
		tankOf:    map[string]string{},
		totals:    map[string]contract.TotalsResult{},
		lowSeen:   map[string]bool{},
		openSale:  map[string]contract.VolumeML{},
		dataDir:   dataDir,
	}
	productTanks := map[string]string{}
	for _, p := range doc.Products {
		if p.ID == "" {
			return nil, errf("bad_config", "product with empty id")
		}
		if _, dup := s.prices[p.ID]; dup {
			return nil, errf("bad_config", "duplicate product %s", p.ID)
		}
		s.prices[p.ID] = p.UnitPriceMinor
	}
	for _, t := range doc.Tanks {
		if _, dup := s.stock[t.ID]; dup {
			return nil, errf("bad_config", "duplicate tank %s", t.ID)
		}
		if _, known := s.prices[t.ProductID]; !known {
			return nil, errf("bad_config", "tank %s names unknown product %s", t.ID, t.ProductID)
		}
		s.stock[t.ID] = t.OpeningStockML
		s.capacity[t.ID] = t.CapacityML
		if _, dup := productTanks[t.ProductID]; !dup {
			productTanks[t.ProductID] = t.ID
		}
	}
	for _, fp := range doc.FuellingPoints {
		if len(fp.Nozzles) == 0 {
			return nil, errf("bad_config", "fuelling point %s has no nozzles", fp.ID)
		}
		for _, n := range fp.Nozzles {
			if _, dup := s.productOf[n.ID]; dup {
				return nil, errf("bad_config", "duplicate nozzle %s", n.ID)
			}
			if _, known := s.prices[n.ProductID]; !known {
				return nil, errf("bad_config", "nozzle %s names unknown product %s", n.ID, n.ProductID)
			}
			s.productOf[n.ID] = n.ProductID
			s.tankOf[n.ID] = productTanks[n.ProductID]
		}
	}
	for _, t := range doc.Tanks {
		s.appendLedger(contract.LedgerRecord{Kind: "opening", Tank: t.ID, VolumeML: t.OpeningStockML, Ts: ""})
	}
	return s, nil
}

// Doc returns the station document the core was built from.
func (s *Station) Doc() contract.StationDocument { return s.doc }

// Price is the live unit price of a product.
func (s *Station) Price(productID string) contract.MinorUnits {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prices[productID]
}

// SetPrice changes the live price of a product.
func (s *Station) SetPrice(productID string, price contract.MinorUnits) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if price < 0 {
		return errf(contract.CodeBadRequest, "price must not be negative, got %d", price)
	}
	if _, known := s.prices[productID]; !known {
		return errf(contract.CodeNotFound, "unknown product %s", productID)
	}
	s.prices[productID] = price
	return nil
}

// Stock is the current stock of one tank in mL.
func (s *Station) Stock(tankID string) contract.VolumeML {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stock[tankID]
}

// Capacity is the capacity of one tank in mL (fixed after Load).
func (s *Station) Capacity(tankID string) contract.VolumeML { return s.capacity[tankID] }

// Totals returns the cumulative totalisers of one nozzle.
func (s *Station) Totals(nozzleID string) contract.TotalsResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totals[nozzleID]
}

// Ledger returns a copy of the ledger records.
func (s *Station) Ledger() []contract.LedgerRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ledgerCopy()
}

func (s *Station) ledgerCopy() []contract.LedgerRecord {
	out := make([]contract.LedgerRecord, len(s.ledger))
	copy(out, s.ledger)
	return out
}

// TankOf is the tank a nozzle draws from.
func (s *Station) TankOf(nozzleID string) string { return s.tankOf[nozzleID] }

// ProductOf is the product a nozzle dispenses.
func (s *Station) ProductOf(nozzleID string) string { return s.productOf[nozzleID] }

// Available is stock minus what open sales have already drawn.
func (s *Station) Available(tankID string) contract.VolumeML {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.available(tankID)
}

// TakeAlarms returns and clears pending alarm records.
func (s *Station) TakeAlarms() []contract.AlarmData {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.alarms
	s.alarms = nil
	return out
}

// SetOpenDelivered sets the absolute open-sale volume of a tank.
func (s *Station) SetOpenDelivered(tankID string, ml contract.VolumeML) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, known := s.stock[tankID]; known {
		s.openSale[tankID] = ml
	}
}

// AddOpenDelivered adds a delta to the open-sale volume of a tank
// (several fuelling points can draw the same tank).
func (s *Station) AddOpenDelivered(tankID string, delta contract.VolumeML) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, known := s.stock[tankID]; known {
		s.openSale[tankID] += delta
	}
}

// available is the stock minus what open sales have already drawn.
func (s *Station) available(tankID string) contract.VolumeML {
	return s.stock[tankID] - s.openSale[tankID]
}

// Authorise validates a fuelling request and returns the price
// snapshot the whole transaction will use.
func (s *Station) Authorise(fuellingPoint, nozzleID string, preset contract.Preset) (contract.MinorUnits, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nozzleKnown := false
	for _, fp := range s.doc.FuellingPoints {
		if fp.ID != fuellingPoint {
			continue
		}
		for _, n := range fp.Nozzles {
			if n.ID == nozzleID {
				nozzleKnown = true
				break
			}
		}
		break
	}
	if !nozzleKnown {
		return 0, errf(contract.CodeNotFound, "unknown fuelling point or nozzle %s/%s", fuellingPoint, nozzleID)
	}
	productID := s.productOf[nozzleID]
	price := s.prices[productID]
	tankID := s.tankOf[nozzleID]
	avail := s.available(tankID)
	if avail <= 0 {
		return 0, errf(contract.CodeStockShortage, "tank %s has no available stock", tankID)
	}
	if preset.Kind == "volume" && preset.VolumeML != nil && *preset.VolumeML > avail {
		return 0, errf(contract.CodeStockShortage, "preset %d exceeds available stock %d of tank %s", *preset.VolumeML, avail, tankID)
	}
	if preset.Kind == "amount" && preset.AmountMinor != nil && price > 0 {
		volume := impliedVolume(*preset.AmountMinor, price)
		if volume > avail {
			return 0, errf(contract.CodeStockShortage, "preset %d exceeds available stock %d of tank %s", *preset.AmountMinor, avail, tankID)
		}
	}
	return price, nil
}

// impliedVolume mirrors the amount preset cut-off clamp: the volume
// that lands exactly on the amount (integer division, round to
// nearest).
func impliedVolume(amount contract.MinorUnits, price contract.MinorUnits) contract.VolumeML {
	return contract.VolumeML((amount*1000 + price/2) / price)
}

// ImpliedVolume is the exported form used by the preset clamp.
func ImpliedVolume(amount contract.MinorUnits, price contract.MinorUnits) contract.VolumeML {
	return impliedVolume(amount, price)
}

// NextTransactionID allocates the next transaction number.
func (s *Station) NextTransactionID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextTransactionID()
}

func (s *Station) nextTransactionID() int64 {
	s.txnSeq++
	return s.txnSeq
}

// RecordSale closes one transaction: the volume clamps to the stock
// that remained at close, the tank decrements, totalisers grow, a sale
// ledger record lands and a tank-low alarm crosses when stock falls
// below 10 percent of capacity.
func (s *Station) RecordSale(txn *contract.Transaction) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tankID := s.tankOf[txn.Nozzle]
	if tankID == "" {
		return errf(contract.CodeNotFound, "unknown nozzle %s", txn.Nozzle)
	}
	stock := s.stock[tankID]
	if stock <= 0 {
		return errf(contract.CodeStockShortage, "tank %s reads zero", tankID)
	}
	if txn.TransactionID == 0 {
		txn.TransactionID = s.nextTransactionID()
	}
	if txn.VolumeML > stock {
		txn.VolumeML = stock
	}
	s.stock[tankID] = stock - txn.VolumeML
	tot := s.totals[txn.Nozzle]
	tot.Nozzle = txn.Nozzle
	tot.VolumeTotalML += txn.VolumeML
	tot.AmountTotalMinor += txn.AmountMinor
	s.totals[txn.Nozzle] = tot
	s.appendLedger(contract.LedgerRecord{Kind: "sale", Tank: tankID, VolumeML: txn.VolumeML, Ts: txn.Ts, Reference: txn.FuellingPoint})
	s.checkTankLow(tankID)
	return nil
}

// Deliver adds volume to a tank (a refuelling lorry) with a ledger
// record; it refuses to overflow capacity and rejects non-positive
// volumes.
func (s *Station) Deliver(tankID string, ml contract.VolumeML) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ml <= 0 {
		return errf(contract.CodeBadRequest, "delivery must be positive, got %d", ml)
	}
	if _, known := s.stock[tankID]; !known {
		return errf(contract.CodeNotFound, "unknown tank %s", tankID)
	}
	if s.stock[tankID]+ml > s.capacity[tankID] {
		return errf(contract.CodeTankCapacity, "delivery of %d overflows tank %s (capacity %d)", ml, tankID, s.capacity[tankID])
	}
	s.stock[tankID] += ml
	s.appendLedger(contract.LedgerRecord{Kind: "delivery", Tank: tankID, VolumeML: ml})
	s.checkTankLow(tankID)
	return nil
}

func (s *Station) checkTankLow(tankID string) {
	threshold := s.capacity[tankID] / 10
	if s.stock[tankID] < threshold && !s.lowSeen[tankID] {
		s.lowSeen[tankID] = true
		s.alarms = append(s.alarms, contract.AlarmData{
			Code: "tank_low", Device: tankID, Severity: "warning",
			Detail: fmt.Sprintf("tank %s below 10 percent of capacity", tankID),
		})
	}
	if s.stock[tankID] >= threshold {
		s.lowSeen[tankID] = false
	}
}

// Restore replaces the ledger with the restored records and rewrites
// the file (a reset truncates the ledger to the restored state).
func (s *Station) Restore(records []contract.LedgerRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.restore(records)
}

func (s *Station) restore(records []contract.LedgerRecord) {
	s.ledger = append([]contract.LedgerRecord(nil), records...)
	if s.dataDir != "" {
		s.writeLedgerFile()
	}
}

// CoreState is the live state of the core for snapshots.
type CoreState struct {
	Prices   map[string]int64                 `json:"prices"`
	Stock    map[string]int64                 `json:"stock"`
	OpenSale map[string]int64                 `json:"open_sale"`
	Totals   map[string]contract.TotalsResult `json:"totals"`
	TxnSeq   int64                            `json:"txn_seq"`
	Ledger   []contract.LedgerRecord          `json:"ledger"`
	LowSeen  map[string]bool                  `json:"low_seen"`
	Alarms   []contract.AlarmData             `json:"alarms"`
}

// State captures the live core state.
func (s *Station) State() CoreState {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs := CoreState{
		Prices:   map[string]int64{},
		Stock:    map[string]int64{},
		OpenSale: map[string]int64{},
		Totals:   map[string]contract.TotalsResult{},
		TxnSeq:   s.txnSeq,
		Ledger:   s.ledgerCopy(),
	}
	for id, p := range s.prices {
		cs.Prices[id] = int64(p)
	}
	for id, v := range s.stock {
		cs.Stock[id] = int64(v)
	}
	for id, v := range s.openSale {
		cs.OpenSale[id] = int64(v)
	}
	for id, t := range s.totals {
		cs.Totals[id] = t
	}
	cs.LowSeen = map[string]bool{}
	for id, v := range s.lowSeen {
		cs.LowSeen[id] = v
	}
	cs.Alarms = append([]contract.AlarmData(nil), s.alarms...)
	return cs
}

// SetState replaces the live core state (snapshot restore).
func (s *Station) SetState(cs CoreState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range cs.Prices {
		if _, known := s.prices[id]; known {
			s.prices[id] = contract.MinorUnits(p)
		}
	}
	for id, v := range cs.Stock {
		if _, known := s.stock[id]; known {
			s.stock[id] = contract.VolumeML(v)
		}
	}
	s.openSale = map[string]contract.VolumeML{}
	for id, v := range cs.OpenSale {
		if _, known := s.stock[id]; known {
			s.openSale[id] = contract.VolumeML(v)
		}
	}
	s.totals = map[string]contract.TotalsResult{}
	for id, t := range cs.Totals {
		s.totals[id] = t
	}
	s.txnSeq = cs.TxnSeq
	s.lowSeen = map[string]bool{}
	for id, v := range cs.LowSeen {
		if _, known := s.stock[id]; known {
			s.lowSeen[id] = v
		}
	}
	s.alarms = append([]contract.AlarmData(nil), cs.Alarms...)
	s.restore(cs.Ledger)
}

// AttachClock lets the core stamp ledger records with virtual time.
func (s *Station) AttachClock(clk *clock.Clock) { s.clkRef = clk }

func (s *Station) appendLedger(rec contract.LedgerRecord) {
	if rec.Ts == "" && s.clkRef != nil {
		rec.Ts = s.clkRef.Now().UTC().Format(contract.TsLayout)
	}
	s.ledger = append(s.ledger, rec)
	if s.dataDir == "" {
		return
	}
	if s.ledgerCapped {
		return
	}
	b, err := json.Marshal(rec)
	if err != nil {
		// a record that cannot render surfaces, never vanishes
		s.Log.Log("error", "ledger_marshal_error", map[string]any{"error": err.Error()})
		return
	}
	if s.ledgerBytes+int64(len(b))+1 > maxLedgerBytes {
		// the ceiling: the file stops at this record boundary and
		// one line signals the stop
		s.ledgerCapped = true
		s.Log.Log("warn", "ledger_capped", map[string]any{"ceiling_bytes": maxLedgerBytes})
		return
	}
	f, err := os.OpenFile(filepath.Join(s.dataDir, "ledger.ndjson"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		s.Log.Log("error", "ledger_open_error", map[string]any{"error": err.Error()})
		return
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		s.Log.Log("error", "ledger_write_error", map[string]any{"error": err.Error()})
		return
	}
	s.ledgerBytes += int64(len(b)) + 1
}

func (s *Station) writeLedgerFile() {
	f, err := os.Create(filepath.Join(s.dataDir, "ledger.ndjson"))
	if err != nil {
		s.Log.Log("error", "ledger_open_error", map[string]any{"error": err.Error()})
		return
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	var bytes int64
	for _, rec := range s.ledger {
		b, err := json.Marshal(rec)
		if err != nil {
			continue
		}
		w.Write(b)
		w.WriteByte('\n')
		bytes += int64(len(b)) + 1
	}
	if err := w.Flush(); err != nil {
		s.Log.Log("error", "ledger_write_error", map[string]any{"error": err.Error()})
	}
	// the rewrite is the restore's fresh start: the ceiling re-arms
	s.ledgerBytes = bytes
	s.ledgerCapped = false
}
