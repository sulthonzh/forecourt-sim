# Dispenser contract (v1)

Transport: TCP, one JSON object per line, on the dispenser listener
(default 127.0.0.1:17010). A dedicated channel per device mirrors one
serial channel per dispenser. Device interface only; the control plane
is a separate listener.

In the embedded default station each fuelling point is one single-nozzle
dispenser and the dispenser id equals the fuelling point id (FP1 and
so on). The dispenser reuses the controller schema definitions:
authoriseData, presetData, fpRef, priceData, totalsQuery, acceptedResult,
transactionData, fpStatus, deviceStatusData, alarmData.

| Message | Direction | Data schema | Meaning |
|---|---|---|---|
| request.get_status | host to dispenser | dispenserRef | device status with per-nozzle widget fields |
| request.authorise | host to dispenser | controller.json authoriseData | authorise with preset |
| request.preset | host to dispenser | controller.json presetData | change the preset |
| request.stop | host to dispenser | controller.json fpRef | suspend dispensing |
| request.lock / unlock | host to dispenser | controller.json fpRef | OFFLINE and back |
| request.clear | host to dispenser | controller.json fpRef | acknowledge a delivered transaction |
| request.nozzle_up / nozzle_down | host to dispenser | controller.json fpRef | simulate the nozzle switch |
| request.set_price | host to dispenser | controller.json priceData | set product price (page 63) |
| request.get_price | host to dispenser | nozzleRef | read the price of a nozzle's product back (page 63) |
| request.get_totals | host to dispenser | controller.json totalsQuery | totalsResult: volume and amount totalisers per nozzle |
| response | dispenser to host | common.json responseData | carries result or error |
| event.dispenser_state | dispenser to host | dispenserStatus | device level state and nozzles |
| event.transaction | dispenser to host | controller.json transactionData | delivered transaction |
| event.device_status | dispenser to host | controller.json deviceStatusData | device state changes |
| event.alarm | dispenser to host | controller.json alarmData | alarms |

Semantics: the same flow engine as the controller's fuelling points
(volume and amount presets clamp exactly; instant mode fills at once;
totals are monotonic). Duplicate request ids are idempotent: the
stored original response is re-sent verbatim, and a request whose
contract version is not 1 answers error code unsupported_version even
when its id is stored. Example:
contracts/v1/examples/dispenser-messages.json.
