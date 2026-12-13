# Common contract (v1)

Transport: the shapes below apply on every JSON interface of the
simulator: controller, dispenser and payment over TCP, one JSON object
per line; control plane bodies over HTTP.

## Envelope

Every message is one envelope object. What a message carries depends
on its kind: a request carries an id and never a seq, an event
carries a seq and never an id, a response carries both (it answers a
request by id and occupies the station sequence).

| Field | Type | Meaning |
|---|---|---|
| v | integer, const 1 | contract version |
| type | string | `request.<name>`, `event.<name>` or `response` |
| id | string, 1 to 64 | client chosen request id, unique per connection; correlates request and response; requests and responses carry it, events never do |
| seq | integer >= 1 | station wide sequence, assigned to every message the station sends; events and responses carry it, requests never do |
| ts | string | virtual clock time, RFC 3339 UTC with a Z suffix, fractional seconds allowed |
| data | object | message specific payload |

Example (a request carries no seq):
`{"v":1,"type":"request.authorise","id":"r1","ts":"2027-01-01T00:00:01.500Z","data":{}}`

## Null policy

No field is ever null. Every field is typed integer, string, boolean,
array or object, and none of them accepts null. An optional field is
omitted from the object, never sent as null.

## Closed vocabulary and changes

The vocabularies are closed sets, pinned by the drift tests in
internal/contract: each surface's requestTypes and eventTypes enum
(contracts/v1/controller.json, dispenser.json and payment.json) and
the error-code list below. Adding a member to an enum is a minor
change. Removing a member, narrowing a type, or making a previously
absent field required is a major change. The per-surface message
tables live in controller.md, dispenser.md and payment.md.

## Schema files

Every file in contracts/v1 carries `$id` equal to its own file name,
and the names are unique across the directory; cross-file refs use
the file name as the key (`common.json#/$defs/...`).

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
| code | string, closed list | machine readable code, one of the closed list below |
| message | string | human readable detail |

The error codes, closed:

| Code | Meaning |
|---|---|
| bad_request | malformed data or an unknown fuelling point, dispenser or nozzle in an otherwise valid request |
| not_found | a named thing does not exist: an endpoint, fuelling point, nozzle, dispenser, product, tank, scenario or snapshot |
| unknown_type | the request type is not in the surface's vocabulary |
| unsupported_version | the envelope v is not 1 |
| internal_error | the station hit an unexpected error serving a valid request |
| rate_limited | control plane only: the HTTP rate limit rejected the call |
| stock_shortage | the preset or fill exceeds the tank's available stock |
| tank_capacity | control plane only: a delivery would overflow the tank |

Example: contracts/v1/examples/station.json (the station document that
request.get_station returns).
