# Station contract (v1)

Transport: returned by request.get_station on the controller listener
(TCP, one JSON object per line, default 127.0.0.1:17001); the same
document is the station configuration file and the embedded default.

## Station document

| Field | Type | Meaning |
|---|---|---|
| station_id | id (string, 1 to 32) | station identifier |
| name | string, 1 to 64 | display name |
| currency | enum | IDR |
| products | array of product | grades of fuel |
| tanks | array of tank | physical tanks |
| fuelling_points | array of fuelling point | pumps |

Product: `id`, `name`, `unit_price_minor` (integer minor units, IDR).

Tank: `id`, `product_id`, `capacity_ml`, `opening_stock_ml`
(integer milli-litres).

Fuelling point: `id`, `label` (up to 8 characters), `nozzles` (array,
at least one). Nozzle: `id`, `product_id`.

Example: contracts/v1/examples/station.json (4 fuelling points, 3
tanks, 3 products; also the embedded default configuration).
