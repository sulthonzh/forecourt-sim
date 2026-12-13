# Controller contract (v1)

Transport: TCP, one JSON object per line, on the fcc listener (default
127.0.0.1:17001). Device interface only; the control plane is a separate
listener and no control operation is answerable here.

State machine states: IDLE, NOZZLE, FILLING, OFFLINE (PTS-2 technical guide
R12 page 43, public and reproducible; behaviour model, not a protocol copy).

| Message | Direction | Data schema (controller.json) | Meaning |
|---|---|---|---|
| request.get_station | POS to controller | (empty) | station document, products and prices |
| request.get_fp | POS to controller | fpRef | fuelling-point status (widget fields) |
| request.authorise | POS to controller | authoriseData | authorise with preset by volume, amount, full tank or none |
| request.preset | POS to controller | presetData | change the preset of an authorised point |
| request.stop | POS to controller | fpRef | suspend dispensing |
| request.lock / unlock | POS to controller | fpRef | OFFLINE and back |
| request.clear | POS to controller | fpRef | acknowledge a delivered transaction |
| request.nozzle_up / nozzle_down | POS to controller | fpRef | simulate the nozzle switch |
| request.set_price | POS to controller | priceData | set product price |
| request.get_totals | POS to controller | totalsQuery | per-nozzle volume and amount totalisers |
| response | controller to POS | common.json responseData | carries result or error |
| event.fp_state | controller to POS | fpStatus | state, flags, live volume, amount, price, grade, nozzle, last user |
| event.transaction | controller to POS | transactionData | delivered transaction (columns per PTS-2 R12 page 67) |
| event.price_changed | controller to POS | priceChangedData | price change took effect |
| event.alarm | controller to POS | alarmData | alarms (tank low, device offline) |

Semantics: money is integer IDR minor units; volumes are integer mL;
amount = (unit_price_minor * volume_ml + 500) / 1000 integer division
(round half up). A running transaction keeps the price captured at
authorise. Duplicate request ids are idempotent: the stored original
response is re-sent verbatim, and a request whose contract version is
not 1 answers error code unsupported_version even when its id is
stored. Unknown types answer error code unknown_type.
Example: contracts/v1/examples/controller-messages.json.
