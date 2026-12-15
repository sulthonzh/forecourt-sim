// SPDX-License-Identifier: Apache-2.0
package contract

// Dispatch maps a message type to the $defs entry (with its file)
// that its data payload validates against; empty means an absent or
// empty data object.
var Dispatch = map[string]string{
	"request.authorise":     "controller.json#/$defs/authoriseData",
	"request.preset":        "controller.json#/$defs/presetData",
	"request.stop":          "controller.json#/$defs/fpRef",
	"request.lock":          "controller.json#/$defs/fpRef",
	"request.unlock":        "controller.json#/$defs/fpRef",
	"request.clear":         "controller.json#/$defs/fpRef",
	"request.get_fp":        "controller.json#/$defs/fpRef",
	"request.set_price":     "controller.json#/$defs/priceData",
	"request.get_totals":    "controller.json#/$defs/totalsQuery",
	"request.get_station":   "",
	"request.nozzle_up":     "controller.json#/$defs/fpRef",
	"request.nozzle_down":   "controller.json#/$defs/fpRef",
	"request.get_price":     "dispenser.json#/$defs/nozzleRef",
	"request.get_status":    "dispenser.json#/$defs/dispenserRef",
	"event.dispenser_state": "dispenser.json#/$defs/dispenserStatus",
	"response":              "common.json#/$defs/responseData",
	"event.fp_state":        "controller.json#/$defs/fpStatus",
	"event.transaction":     "controller.json#/$defs/transactionData",
	"event.price_changed":   "controller.json#/$defs/priceChangedData",
	"event.device_status":   "controller.json#/$defs/deviceStatusData",
	"event.alarm":           "controller.json#/$defs/alarmData",
	"request.sale":          "payment.json#/$defs/saleData",
	"request.status":        "payment.json#/$defs/referenceQuery",
	"request.reversal":      "payment.json#/$defs/referenceQuery",
	"request.qr_present":    "payment.json#/$defs/qrPresentData",
	"event.payment_result":  "payment.json#/$defs/paymentResultData",
	"event.reversal_result": "payment.json#/$defs/reversalResultData",
	"event.qris_status":     "payment.json#/$defs/qrisStatusData",
}

// ResultTable pairs a request type with the $defs entry its response
// result validates against.
var ResultTable = map[string]string{
	"request.get_station": "station.json#/$defs/station",
	"request.get_fp":      "controller.json#/$defs/fpStatus",
	"request.authorise":   "controller.json#/$defs/acceptedResult",
	"request.preset":      "controller.json#/$defs/acceptedResult",
	"request.stop":        "controller.json#/$defs/acceptedResult",
	"request.lock":        "controller.json#/$defs/acceptedResult",
	"request.unlock":      "controller.json#/$defs/acceptedResult",
	"request.clear":       "controller.json#/$defs/acceptedResult",
	"request.nozzle_up":   "controller.json#/$defs/acceptedResult",
	"request.nozzle_down": "controller.json#/$defs/acceptedResult",
	"request.set_price":   "controller.json#/$defs/acceptedResult",
	"request.get_totals":  "dispenser.json#/$defs/totalsResult",
	"request.get_status":  "dispenser.json#/$defs/dispenserStatus",
	"request.get_price":   "dispenser.json#/$defs/priceResult",
	"request.sale":        "payment.json#/$defs/saleAccepted",
	"request.qr_present":  "payment.json#/$defs/qrPresentResult",
	"request.status":      "payment.json#/$defs/statusResult",
	"request.reversal":    "payment.json#/$defs/reversalResultData",
}
