# Payment terminal contract (v1)

Transport: TCP, one JSON object per line, on the payment listener
(default 127.0.0.1:17020). Semi-integration: a synchronous dialog plus
final-state events. Device interface only; the control plane is a
separate listener.

Card machine states: idle, awaiting_card, processing, approved,
declined, unknown, reversed. QRIS machine states: presented, scanned,
pending, settled, expired, failed.

| Message | Direction | Data schema (payment.json) | Meaning |
|---|---|---|---|
| request.sale | POS to terminal | saleData | open a card dialog (amount, currency, method) |
| request.status | POS to terminal | referenceQuery | statusResult: the state of a reference |
| request.reversal | POS to terminal | referenceQuery | reversalResultData: reverse an unknown outcome |
| request.qr_present | POS to terminal | qrPresentData | open a QRIS merchant-presented dialog |
| response | terminal to POS | common.json responseData | saleAccepted, qrPresentResult, statusResult, reversalResultData |
| event.payment_result | terminal to POS | paymentResultData | approved, declined or timeout_unknown |
| event.reversal_result | terminal to POS | reversalResultData | reversed or unknown |
| event.qris_status | terminal to POS | qrisStatusData | presented, scanned, pending, settled, expired, failed |

Semantics: a card sale with no scenario outcome resolves approved after
3000 ms of virtual time; the result_timeout_ms timer (default 30000)
without an outcome resolves timeout_unknown, and a reversal then
resolves reversed. A QRIS dialog carries the placeholder string
"QRIS-SIM-<reference>" (the QRIS payload specification is not public)
and expires after 300000 ms of virtual time. Every event carries the
amount in minor units. Duplicate request ids are idempotent: the
stored original response is re-sent verbatim, and a request whose
contract version is not 1 answers error code unsupported_version even
when its id is stored. Example:
contracts/v1/examples/payment-messages.json.
