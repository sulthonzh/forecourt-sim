// SPDX-License-Identifier: Apache-2.0
//go:build integration

// The odoo integration proof: one real Odoo Community server completes
// one simulated fuel sale end to end. The station boots in process like
// the other e2e tests; odoo_docker_test.go boots Odoo and postgres on
// the docker engine when FORECOURT_SIM_ODOO_URL is not given. Only the
// Go standard library talks to Odoo: net/http and encoding/xml carry
// the XML-RPC calls (version, authenticate, execute_kw).
//
// Scope: the sale is booked through the order model (sale.order plus
// its line, payment and receipt attachment). The point_of_sale screens
// are not driven; a POS session, the touchscreen order flow and the
// on-screen payment are unproven. Unblocking them needs a browser
// driver container plus a stdlib WebDriver client, or a Playwright MCP
// evidence run, budgeted as its own work item.
package e2e_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

const (
	// odooGateEnv is the explicit invocation switch. Without it the
	// test skips, because it needs a real Odoo server.
	odooGateEnv = "FORECOURT_SIM_ODOO_TEST"
	// odooURLEnv points at an already running Odoo base URL. Unset, the
	// test boots its own containers on the docker engine.
	odooURLEnv = "FORECOURT_SIM_ODOO_URL"
	// odooDBName is the throwaway Odoo database the bootstrap creates.
	odooDBName = "forecourt"
	// odooLogin and odooAdminPassword are the first user credentials of
	// a freshly initialised Odoo database.
	odooLogin         = "admin"
	odooAdminPassword = "admin"
	// fuelProductSKU is the Odoo product code of the simulated fuel.
	fuelProductSKU = "FUEL-DIESEL"
	// simUnitPriceMinor is the station product price: 10000 IDR per
	// litre, matching the simulator's fixed price list.
	simUnitPriceMinor = 10000
)

// odooClient speaks the small slice of Odoo XML-RPC the test needs.
type odooClient struct {
	commonURL string
	objectURL string
	hc        *http.Client
	db        string
	password  string
	uid       int64
}

// newOdooClient checks the server version and authenticates the admin
// user of the throwaway database.
func newOdooClient(t *testing.T, base string) *odooClient {
	t.Helper()
	base = strings.TrimRight(base, "/")
	c := &odooClient{
		commonURL: base + "/xmlrpc/2/common",
		objectURL: base + "/xmlrpc/2/object",
		hc:        &http.Client{Timeout: 90 * time.Second},
		db:        odooDBName,
		password:  odooAdminPassword,
	}
	version, err := c.call(c.commonURL, "version")
	if err != nil {
		t.Fatalf("odoo version: %v", err)
	}
	vs, _ := version.(map[string]any)
	t.Logf("odoo server version %v (serial %v)", vs["server_version"], vs["serial"])
	uid, err := c.call(c.commonURL, "authenticate", c.db, odooLogin, c.password, map[string]any{})
	if err != nil {
		t.Fatalf("odoo authenticate: %v", err)
	}
	c.uid = xrInt(t, uid)
	if c.uid <= 0 {
		t.Fatalf("odoo rejected %s/%s for database %s", odooLogin, c.password, c.db)
	}
	return c
}

// execute runs one execute_kw call against the object endpoint.
func (c *odooClient) execute(t *testing.T, model, method string, args []any, kwargs map[string]any) any {
	t.Helper()
	if kwargs == nil {
		kwargs = map[string]any{}
	}
	res, err := c.call(c.objectURL, "execute_kw", c.db, c.uid, c.password, model, method, args, kwargs)
	if err != nil {
		t.Fatalf("odoo %s.%s: %v", model, method, err)
	}
	return res
}

// call posts one XML-RPC method call and returns the first return
// value, or an error carrying the server fault.
func (c *odooClient) call(endpoint, method string, args ...any) (any, error) {
	var b bytes.Buffer
	b.WriteString("<?xml version='1.0'?><methodCall><methodName>")
	if err := xml.EscapeText(&b, []byte(method)); err != nil {
		return nil, err
	}
	b.WriteString("</methodName><params>")
	for _, a := range args {
		b.WriteString("<param>")
		if err := writeXRValue(&b, a); err != nil {
			return nil, err
		}
		b.WriteString("</param>")
	}
	b.WriteString("</params></methodCall>")
	req, err := http.NewRequest(http.MethodPost, endpoint, &b)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "text/xml")
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http %d: %.400s", resp.StatusCode, raw)
	}
	var mr methodResponse
	if err := xml.Unmarshal(raw, &mr); err != nil {
		return nil, fmt.Errorf("bad xmlrpc response: %v: %.200s", err, raw)
	}
	if mr.Fault != nil {
		code, text := "unknown", ""
		if m, ok := mr.Fault.Value.Val.(map[string]any); ok {
			if cv, ok := m["faultCode"]; ok {
				code = fmt.Sprintf("%v", cv)
			}
			if sv, ok := m["faultString"]; ok {
				text = fmt.Sprintf("%v", sv)
			}
		}
		return nil, fmt.Errorf("server fault %s: %s", code, text)
	}
	if len(mr.Params) == 0 {
		return nil, fmt.Errorf("no return value")
	}
	return mr.Params[0].Value.Val, nil
}

// writeXRValue renders one XML-RPC value. Only the types the test
// sends are supported: strings, integers, booleans, doubles, arrays
// and structs.
func writeXRValue(w io.Writer, v any) error {
	switch x := v.(type) {
	case string:
		if _, err := io.WriteString(w, "<value><string>"); err != nil {
			return err
		}
		if err := xml.EscapeText(w, []byte(x)); err != nil {
			return err
		}
		_, err := io.WriteString(w, "</string></value>")
		return err
	case int:
		return writeXRValue(w, int64(x))
	case int64:
		_, err := fmt.Fprintf(w, "<value><int>%d</int></value>", x)
		return err
	case bool:
		flag := "0"
		if x {
			flag = "1"
		}
		_, err := fmt.Fprintf(w, "<value><boolean>%s</boolean></value>", flag)
		return err
	case float64:
		_, err := fmt.Fprintf(w, "<value><double>%s</double></value>",
			strconv.FormatFloat(x, 'f', -1, 64))
		return err
	case []int:
		anySlice := make([]any, len(x))
		for i, e := range x {
			anySlice[i] = int64(e)
		}
		return writeXRValue(w, anySlice)
	case []any:
		if _, err := io.WriteString(w, "<value><array><data>"); err != nil {
			return err
		}
		for _, e := range x {
			if err := writeXRValue(w, e); err != nil {
				return err
			}
		}
		_, err := io.WriteString(w, "</data></array></value>")
		return err
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if _, err := io.WriteString(w, "<value><struct>"); err != nil {
			return err
		}
		for _, k := range keys {
			if _, err := io.WriteString(w, "<member><name>"); err != nil {
				return err
			}
			if err := xml.EscapeText(w, []byte(k)); err != nil {
				return err
			}
			if _, err := io.WriteString(w, "</name>"); err != nil {
				return err
			}
			if err := writeXRValue(w, x[k]); err != nil {
				return err
			}
			if _, err := io.WriteString(w, "</member>"); err != nil {
				return err
			}
		}
		_, err := io.WriteString(w, "</struct></value>")
		return err
	default:
		return fmt.Errorf("cannot encode %T as an xmlrpc value", v)
	}
}

// xrValue decodes one XML-RPC value into a plain Go value: string,
// int64, float64, bool, []any or map[string]any.
type xrValue struct{ Val any }

// UnmarshalXML decodes one <value> element: the first child element
// names the type; a value with only character data is a string. It
// leaves the decoder after the value's closing tag.
func (v *xrValue) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	text := strings.Builder{}
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			val, err := decodeXRType(d, t.Name.Local)
			if err != nil {
				return err
			}
			v.Val = val
			// consume the closing tag of this value element
			return skipXREnd(d, start)
		case xml.CharData:
			// <value>text</value> is a string by default
			text.Write(t)
		case xml.EndElement:
			v.Val = text.String()
			return nil
		}
	}
}

// skipXREnd consumes tokens until the end tag named like start.
func skipXREnd(d *xml.Decoder, start xml.StartElement) error {
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		if e, ok := tok.(xml.EndElement); ok && e.Name.Local == start.Name.Local {
			return nil
		}
	}
}

// decodeXRType decodes the typed child of a <value> element: kind is
// the child's element name. It consumes through the child's end tag.
func decodeXRType(d *xml.Decoder, kind string) (any, error) {
	switch kind {
	case "struct":
		return decodeXRStruct(d)
	case "array":
		return decodeXRArray(d)
	case "nil":
		if _, err := decodeXRText(d); err != nil {
			return nil, err
		}
		return nil, nil
	default:
		s, err := decodeXRText(d)
		if err != nil {
			return nil, err
		}
		return convertXRScalar(kind, s)
	}
}

// decodeXRText reads character data up to the matching end tag.
func decodeXRText(d *xml.Decoder) (string, error) {
	text := strings.Builder{}
	for {
		tok, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			return text.String(), nil
		}
	}
}

// convertXRScalar turns the text of one scalar type element into a Go
// value.
func convertXRScalar(kind, s string) (any, error) {
	s = strings.TrimSpace(s)
	switch kind {
	case "int", "i4":
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("xmlrpc int %q: %v", s, err)
		}
		return n, nil
	case "boolean":
		return s == "1", nil
	case "double":
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("xmlrpc double %q: %v", s, err)
		}
		return f, nil
	default:
		return s, nil
	}
}

// decodeXRStruct decodes <struct> members and consumes the closing
// </struct>.
func decodeXRStruct(d *xml.Decoder) (any, error) {
	m := map[string]any{}
	member := ""
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "name":
				s, err := decodeXRText(d)
				if err != nil {
					return nil, err
				}
				member = s
			case "value":
				var v xrValue
				if err := v.UnmarshalXML(d, t); err != nil {
					return nil, err
				}
				m[member] = v.Val
			}
		case xml.EndElement:
			if t.Name.Local == "struct" {
				return m, nil
			}
		}
	}
}

// decodeXRArray decodes <array><data> values and consumes the closing
// </array>.
func decodeXRArray(d *xml.Decoder) (any, error) {
	arr := []any{}
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "value" {
				var v xrValue
				if err := v.UnmarshalXML(d, t); err != nil {
					return nil, err
				}
				arr = append(arr, v.Val)
			}
		case xml.EndElement:
			if t.Name.Local == "array" {
				return arr, nil
			}
		}
	}
}

// methodResponse mirrors the two shapes the XML-RPC spec allows.
type methodResponse struct {
	Params []struct {
		Value xrValue `xml:"value"`
	} `xml:"params>param"`
	Fault *struct {
		Value xrValue `xml:"value"`
	} `xml:"fault"`
}

func xrInt(t *testing.T, v any) int64 {
	t.Helper()
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	default:
		t.Fatalf("expected an xmlrpc int, got %T (%v)", v, v)
		return 0
	}
}

func xrFloat(t *testing.T, v any) float64 {
	t.Helper()
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("expected an xmlrpc double, got %T (%v)", v, v)
	}
	return f
}

func xrStr(t *testing.T, v any) string {
	t.Helper()
	s, ok := v.(string)
	if !ok {
		t.Fatalf("expected an xmlrpc string, got %T (%v)", v, v)
	}
	return s
}

func xrMap(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("expected an xmlrpc struct, got %T (%v)", v, v)
	}
	return m
}

func xrSlice(t *testing.T, v any) []any {
	t.Helper()
	s, ok := v.([]any)
	if !ok {
		t.Fatalf("expected an xmlrpc array, got %T (%v)", v, v)
	}
	return s
}

// xrMoney converts an odoo monetary double into integer minor units,
// refusing fractional amounts.
func xrMoney(t *testing.T, v any) int64 {
	t.Helper()
	f := xrFloat(t, v)
	r := math.Round(f)
	if math.Abs(f-r) > 0.001 {
		t.Fatalf("amount %v is not whole minor units", f)
	}
	return int64(r)
}

// odooEndpoint resolves the odoo XML-RPC base URL: FORECOURT_SIM_ODOO_URL
// points at an already running server; otherwise the container
// bootstrap starts one on the docker engine.
func odooEndpoint(t *testing.T) string {
	t.Helper()
	if u := os.Getenv(odooURLEnv); u != "" {
		return strings.TrimRight(u, "/")
	}
	return bootOdooContainers(t)
}

// odooIDR returns the id of the IDR currency, activating or creating
// it when the minimal database ships it inactive.
func odooIDR(t *testing.T, c *odooClient) int64 {
	t.Helper()
	found := xrSlice(t, c.execute(t, "res.currency", "search",
		[]any{[]any{[]any{"name", "=", "IDR"}}},
		// inactive records are invisible to search by default
		map[string]any{"limit": 1, "context": map[string]any{"active_test": false}}))
	if len(found) == 1 {
		id := xrInt(t, found[0])
		c.execute(t, "res.currency", "write",
			[]any{[]any{id}, map[string]any{"active": true}}, nil)
		return id
	}
	return xrInt(t, c.execute(t, "res.currency", "create",
		[]any{map[string]any{"name": "IDR", "symbol": "Rp", "position": "after"}}, nil))
}

// odooCompanyCurrency points the first company at IDR so the sale
// order reconciliation reads rupiah.
func odooCompanyCurrency(t *testing.T, c *odooClient, idr int64) {
	t.Helper()
	found := xrSlice(t, c.execute(t, "res.company", "search",
		[]any{[]any{}}, map[string]any{"limit": 1}))
	if len(found) != 1 {
		t.Fatalf("no company in odoo database %s", c.db)
	}
	c.execute(t, "res.company", "write",
		[]any{[]any{xrInt(t, found[0])}, map[string]any{"currency_id": idr}}, nil)
}

// odooPricelist returns a pricelist in IDR, creating one when the
// installed sale module only carries the default currency list.
func odooPricelist(t *testing.T, c *odooClient, idr int64) int64 {
	t.Helper()
	found := xrSlice(t, c.execute(t, "product.pricelist", "search",
		[]any{[]any{[]any{"currency_id", "=", idr}}}, map[string]any{"limit": 1}))
	if len(found) == 1 {
		return xrInt(t, found[0])
	}
	return xrInt(t, c.execute(t, "product.pricelist", "create",
		[]any{map[string]any{"name": "IDR list", "currency_id": idr}}, nil))
}

// odooLitreUom returns the litre unit of measure, or 0 when the
// database names it differently; the order line then uses the product
// default.
func odooLitreUom(t *testing.T, c *odooClient) int64 {
	t.Helper()
	found := xrSlice(t, c.execute(t, "uom.uom", "search",
		[]any{[]any{"|", []any{"name", "ilike", "liter"}, []any{"name", "ilike", "litre"}}},
		map[string]any{"limit": 1}))
	if len(found) == 1 {
		return xrInt(t, found[0])
	}
	return 0
}

// odooFuelProduct creates the fuel product priced like the simulator
// product and reads the price back.
func odooFuelProduct(t *testing.T, c *odooClient, unitPriceMinor int64) int64 {
	t.Helper()
	vals := map[string]any{
		"name":           "Diesel (forecourt sim)",
		"default_code":   fuelProductSKU,
		"list_price":     float64(unitPriceMinor),
		"standard_price": float64(unitPriceMinor) * 7 / 10,
	}
	if uom := odooLitreUom(t, c); uom != 0 {
		vals["uom_id"] = uom
		vals["uom_po_id"] = uom
	}
	id := xrInt(t, c.execute(t, "product.product", "create", []any{vals}, nil))
	back := xrSlice(t, c.execute(t, "product.product", "read",
		[]any{[]any{id}}, map[string]any{"fields": []any{"list_price"}}))
	if len(back) != 1 {
		t.Fatalf("odoo product read back: %v", back)
	}
	price := xrMoney(t, xrMap(t, back[0])["list_price"])
	if price != unitPriceMinor {
		t.Fatalf("odoo product price %d does not match the simulator price %d",
			price, unitPriceMinor)
	}
	return id
}

// odooPartner creates the customer of the proof sale.
func odooPartner(t *testing.T, c *odooClient) int64 {
	t.Helper()
	return xrInt(t, c.execute(t, "res.partner", "create",
		[]any{map[string]any{"name": "Forecourt Odoo Integration Customer"}}, nil))
}

// odooCreateSaleOrder books the simulator transaction as one sale
// order line with the exact volume and amount, then reads the order
// back and asserts the reconciliation.
func odooCreateSaleOrder(t *testing.T, c *odooClient, partner, pricelist, product int64, txn contract.Transaction) int64 {
	t.Helper()
	line := map[string]any{
		"product_id":      product,
		"product_uom_qty": float64(txn.VolumeML) / 1000, // odoo counts litres
		"price_unit":      float64(txn.UnitPriceMinor),
		"name": fmt.Sprintf("Diesel %d mL, forecourt transaction %d",
			txn.VolumeML, txn.TransactionID),
		// odoo 20 precomputes line taxes from the company default; an
		// empty list keeps the order total at the pump amount
		"tax_ids": []any{},
	}
	if uom := odooLitreUom(t, c); uom != 0 {
		line["product_uom"] = uom
	}
	orderID := xrInt(t, c.execute(t, "sale.order", "create", []any{map[string]any{
		"partner_id":   partner,
		"pricelist_id": pricelist,
		"order_line":   []any{[]any{int64(0), int64(0), line}},
	}}, nil))

	back := xrSlice(t, c.execute(t, "sale.order", "read",
		[]any{[]any{orderID}},
		map[string]any{"fields": []any{"amount_total", "amount_untaxed", "currency_id", "state", "order_line"}}))
	if len(back) != 1 {
		t.Fatalf("odoo sale order read back: %v", back)
	}
	o := xrMap(t, back[0])
	total := xrMoney(t, o["amount_total"])
	untaxed := xrMoney(t, o["amount_untaxed"])
	if total != int64(txn.AmountMinor) || untaxed != int64(txn.AmountMinor) {
		t.Fatalf("odoo sale order %d totals %d/%d do not reconcile with the transaction amount %d",
			orderID, untaxed, total, txn.AmountMinor)
	}
	if cur := xrSlice(t, o["currency_id"]); len(cur) == 2 && xrStr(t, cur[1]) != "IDR" {
		t.Fatalf("odoo sale order currency is %v, want IDR", cur[1])
	}
	lines := xrSlice(t, o["order_line"])
	if len(lines) != 1 {
		t.Fatalf("odoo sale order must carry one line, got %d", len(lines))
	}
	lback := xrSlice(t, c.execute(t, "sale.order.line", "read",
		[]any{[]any{xrInt(t, lines[0])}},
		map[string]any{"fields": []any{"product_uom_qty", "price_unit"}}))
	if len(lback) != 1 {
		t.Fatalf("odoo sale order line read back: %v", lback)
	}
	l := xrMap(t, lback[0])
	qty := xrFloat(t, l["product_uom_qty"])
	if int64(math.Round(qty*1000)) != int64(txn.VolumeML) {
		t.Fatalf("odoo line quantity %v L does not match the transaction volume %d mL",
			qty, txn.VolumeML)
	}
	if pu := xrMoney(t, l["price_unit"]); pu != int64(txn.UnitPriceMinor) {
		t.Fatalf("odoo line price %d does not match the transaction unit price %d",
			pu, txn.UnitPriceMinor)
	}
	return orderID
}

// waitForFile blocks until the path exists or the limit passes.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// quarterWindow maps an odoo datetime stamp ("YYYY-MM-DD HH:MM:SS",
// stored in UTC) onto the bounds of the calendar quarter holding it.
func quarterWindow(stamp string) (string, string) {
	const layout = "2006-01-02 15:04:05"
	ts, err := time.Parse(layout, stamp)
	if err != nil {
		panic("odoo date_order " + stamp + ": " + err.Error())
	}
	start := time.Date(ts.Year(), time.Month(((int(ts.Month())-1)/3)*3+1), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 3, 0)
	return start.Format(layout), end.Format(layout)
}

// TestOdooSaleReconciles proves one simulated sale against a real
// Odoo Community server: the tank stock moves by the sold volume and
// the odoo sale order carries the exact simulator amount.
func TestOdooSaleReconciles(t *testing.T) {
	if os.Getenv(odooGateEnv) != "1" {
		t.Skipf("set %s=1 to run the odoo integration proof", odooGateEnv)
	}
	st, simDir, stop := bootATG(t)
	defer stop()
	addrs := st.Addresses()

	oc := newOdooClient(t, odooEndpoint(t))

	// tank stock before any sale: T1 at its opening stock
	gauge := dial(t, addrs["atg"]).conn
	defer func() { _ = gauge.Close() }()
	before := tankVolume(t, atgExchange(t, gauge, "\x01i20101\x03"))
	if before != 20000000 {
		t.Fatalf("T1 must open at 20000000 mL, the gauge reads %v", before)
	}

	// odoo master data: rupiah, a pricelist, the fuel product, a customer
	idr := odooIDR(t, oc)
	odooCompanyCurrency(t, oc, idr)
	pricelist := odooPricelist(t, oc, idr)
	product := odooFuelProduct(t, oc, simUnitPriceMinor)
	partner := odooPartner(t, oc)

	// the sale through the controller contract: authorise, nozzle up on
	// the control plane, clock advance, transaction event
	pos := dialSub(t, st, addrs["fcc"])
	auth := contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "odoo-e2e",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}
	resp := pos.request("o1", "request.authorise", auth)
	var rd contract.ResponseData
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("authorise: %+v", rd.Error)
	}
	var fs contract.FpStatus
	decodeData(t, pos.readEvent("event.fp_state"), &fs)
	if fs.State != "IDLE" || !fs.Authorised {
		t.Fatalf("fp_state after authorise: %+v", fs)
	}
	control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	decodeData(t, pos.readEvent("event.fp_state"), &fs)
	if fs.State != "FILLING" {
		t.Fatalf("fp_state after nozzle up: %+v", fs)
	}
	advance := int64(20000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	var txn contract.Transaction
	for {
		env := pos.readEventAny()
		if env.Type == "event.transaction" {
			decodeData(t, env, &txn)
			break
		}
	}
	if txn.VolumeML != 10000 || txn.AmountMinor != 100000 || txn.UnitPriceMinor != simUnitPriceMinor {
		t.Fatalf("simulator transaction: %+v", txn)
	}

	// the gauge sees the sold volume leave the tank
	after := tankVolume(t, atgExchange(t, gauge, "\x01i20101\x03"))
	if after != before-float64(txn.VolumeML) {
		t.Fatalf("tank stock must drop by %d mL: %v minus %v", txn.VolumeML, before, after)
	}

	// the odoo sale order carries the exact volume and amount
	orderID := odooCreateSaleOrder(t, oc, partner, pricelist, product, txn)

	// the payment leg: the same amount goes through the payment
	// terminal simulator and the terminal's final reported amount must
	// equal the odoo order total
	pay := dial(t, addrs["payment"])
	resp = pay.request("o2", "request.sale", contract.SaleData{
		Reference: "odoo-pay-1", AmountMinor: txn.AmountMinor, Currency: "IDR", Method: "card",
	})
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("payment sale: %+v", rd.Error)
	}
	control(t, st, "POST", "/actions", contract.Action{Type: "card_inserted", Reference: "odoo-pay-1"})
	advance = int64(3500) // the default approval fires at 3000 ms
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	var pr contract.PaymentResultData
	decodeData(t, pay.readEvent("event.payment_result"), &pr)
	if pr.Outcome != "approved" || pr.AmountMinor != txn.AmountMinor {
		t.Fatalf("payment result must approve the order amount: %+v", pr)
	}
	resp = pay.request("o3", "request.status", contract.ReferenceQuery{Reference: "odoo-pay-1"})
	decodeData(t, resp, &rd)
	var sr contract.StatusResult
	if err := json.Unmarshal(rd.Result, &sr); err != nil {
		t.Fatal(err)
	}
	if sr.State != "approved" {
		t.Fatalf("terminal status after approval: %+v", sr)
	}
	oback := xrSlice(t, oc.execute(t, "sale.order", "read",
		[]any{[]any{orderID}}, map[string]any{"fields": []any{"amount_total"}}))
	if len(oback) != 1 {
		t.Fatalf("odoo sale order read back: %v", oback)
	}
	orderTotal := xrMoney(t, xrMap(t, oback[0])["amount_total"])
	if orderTotal != int64(pr.AmountMinor) {
		t.Fatalf("odoo order total %d does not equal the approved payment %d", orderTotal, pr.AmountMinor)
	}
	t.Logf("RECONCILIATION: payment odoo-pay-1 approved for %d IDR equals the odoo sale.order %d total",
		pr.AmountMinor, orderID)
	pay.conn.Close()

	// the receipt leg: the POS prints the transaction on the printer
	// simulator, the cut closes receipt-1.txt in the data directory,
	// the text carries the volume and the amount, and the receipt is
	// attached to the odoo sale order
	printer := dial(t, addrs["printer"])
	receipt := []byte{0x1B, 0x40}
	receipt = append(receipt, []byte("FORECOURT SIM\n")...)
	receipt = append(receipt, []byte(fmt.Sprintf("DIESEL %d mL\n", txn.VolumeML))...)
	receipt = append(receipt, []byte(fmt.Sprintf("AMOUNT %d IDR\n", txn.AmountMinor))...)
	receipt = append(receipt, 0x1D, 0x56, 0x00)
	if _, err := printer.conn.Write(receipt); err != nil {
		t.Fatal(err)
	}
	// the write must land before the read of the receipt file
	_ = printer.conn.(*net.TCPConn).CloseWrite()
	waitForFile(t, filepath.Join(simDir, "receipt-1.txt"))
	receiptText, err := os.ReadFile(filepath.Join(simDir, "receipt-1.txt"))
	if err != nil {
		t.Fatal(err)
	}
	volumeText := fmt.Sprintf("DIESEL %d mL", txn.VolumeML)
	amountText := fmt.Sprintf("AMOUNT %d IDR", txn.AmountMinor)
	if !strings.Contains(string(receiptText), volumeText) || !strings.Contains(string(receiptText), amountText) {
		t.Fatalf("the receipt must carry the volume and the amount: %q", receiptText)
	}
	encoded := base64.StdEncoding.EncodeToString(receiptText)
	// odoo 20 takes attachment content through the raw field on create
	// (datas does not survive _check_contents); binary fields carry
	// base64 over xmlrpc
	attachID := xrInt(t, oc.execute(t, "ir.attachment", "create", []any{map[string]any{
		"name":      "receipt-1.txt",
		"res_model": "sale.order",
		"res_id":    orderID,
		"raw":       encoded,
	}}, nil))
	aback := xrSlice(t, oc.execute(t, "ir.attachment", "read",
		[]any{[]any{attachID}}, map[string]any{"fields": []any{"raw", "res_model", "res_id"}}))
	if len(aback) != 1 {
		t.Fatalf("odoo attachment read back: %v", aback)
	}
	a := xrMap(t, aback[0])
	// odoo 20 reads the raw field back as a struct with the base64 in
	// content; older shapes return the base64 string directly
	rawField := a["raw"]
	if m, ok := rawField.(map[string]any); ok {
		rawField = m["content"]
	}
	decoded, err := base64.StdEncoding.DecodeString(xrStr(t, rawField))
	if err != nil {
		t.Fatal(err)
	}
	if string(decoded) != string(receiptText) {
		t.Fatalf("the odoo attachment must carry the receipt text: %q", decoded)
	}
	t.Logf("RECONCILIATION: receipt for transaction %d carries %q and %q and rides sale.order %d as ir.attachment %d",
		txn.TransactionID, volumeText, amountText, orderID, attachID)
	printer.conn.Close()

	// the quarterly report leg: the sale order lines of the quarter
	// holding this sale aggregate to exactly what request.get_totals
	// reports for the fuelling point
	oback = xrSlice(t, oc.execute(t, "sale.order", "read",
		[]any{[]any{orderID}}, map[string]any{"fields": []any{"date_order"}}))
	if len(oback) != 1 {
		t.Fatalf("odoo sale order read back: %v", oback)
	}
	dateOrder := xrStr(t, xrMap(t, oback[0])["date_order"])
	quarterStart, quarterEnd := quarterWindow(dateOrder)
	lback := xrSlice(t, oc.execute(t, "sale.order.line", "search_read", []any{[]any{
		[]any{"product_id", "=", product},
		[]any{"order_id.date_order", ">=", quarterStart},
		[]any{"order_id.date_order", "<", quarterEnd},
	}}, map[string]any{"fields": []any{"product_uom_qty", "price_subtotal"}}))
	if len(lback) != 1 {
		t.Fatalf("the quarter must hold exactly one sale order line, got %d", len(lback))
	}
	var quarterML int64
	var quarterMinor int64
	for _, row := range lback {
		m := xrMap(t, row)
		quarterML += int64(math.Round(xrFloat(t, m["product_uom_qty"]) * 1000))
		quarterMinor += xrMoney(t, m["price_subtotal"])
	}
	// the closed transaction emits its fp_state after the event.transaction
	// the loop above consumed; drop the queued frames before the totals read
	pos.drain()
	resp = pos.request("o4", "request.get_totals", contract.TotalsQuery{Nozzle: "FP1.1"})
	decodeData(t, resp, &rd)
	var tot contract.TotalsResult
	if err := json.Unmarshal(rd.Result, &tot); err != nil {
		t.Fatal(err)
	}
	if quarterML != int64(tot.VolumeTotalML) || quarterMinor != int64(tot.AmountTotalMinor) {
		t.Fatalf("quarter totals %d mL / %d IDR do not reconcile with the gauge totals %d mL / %d IDR",
			quarterML, quarterMinor, tot.VolumeTotalML, tot.AmountTotalMinor)
	}
	t.Logf("RECONCILIATION: quarter %s to %s aggregates %d mL and %d IDR, equal to request.get_totals FP1.1",
		quarterStart, quarterEnd, quarterML, quarterMinor)

	t.Logf("RECONCILIATION: sold %d mL for %d IDR at %d IDR per litre",
		txn.VolumeML, txn.AmountMinor, txn.UnitPriceMinor)
	t.Logf("RECONCILIATION: tank T1 %.0f mL before, %.0f mL after (delta %.0f mL)",
		before, after, before-after)
	t.Logf("RECONCILIATION: odoo sale.order %d amount %d IDR reconciles with the pump",
		orderID, txn.AmountMinor)
	pos.conn.Close()
}
