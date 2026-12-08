# Common contract (v1)

Transport: the shapes below apply on every JSON interface of the
simulator: controller, dispenser and payment over TCP, one JSON object
per line; control plane bodies over HTTP.

## Envelope

Every message is one envelope object.

| Field | Type | Meaning |
|---|---|---|
| v | integer, const 1 | contract version |
| type | string | `request.<name>`, `event.<name>` or `response` |
| id | string, 1 to 64 | client chosen request id, unique per connection; correlates request and response |
| seq | integer >= 1 | station wide sequence, assigned to every message the station sends |
| ts | string | virtual clock time, RFC 3339 UTC with a Z suffix, fractional seconds allowed |
| data | object | message specific payload |

Example:
`{"v":1,"type":"request.authorise","id":"r1","ts":"2027-01-01T00:00:01.500Z","seq":1,"data":{}}`

## Response data

Responses use `type: "response"` and carry:

| Field | Type | Meaning |
|---|---|---|
| ok | boolean | true when the request succeeded |
| result | object | the request specific result when ok |
| error | object | `{code, message}` when not ok |

## Error

| Field | Type | Meaning |
|---|---|---|
| code | string, 1 to 32 | machine readable code (for example `unknown_type`, `bad_request`, `unsupported_version`) |
| message | string | human readable detail |

Example: contracts/v1/examples/station.json (the station document that
request.get_station returns).
