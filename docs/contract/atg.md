# Tank gauge contract (stage B)

Transport: the Veeder-Root serial format as published for the TLS2
generation of consoles, carried over TCP on the station's tank gauge
listener. The default port is 127.0.0.1:17040; the Franklin profile
defaults to 8001, the Veeder-Root compatible port documented for that
device. The listener serves one connection at a time, like the one
serial host a real console serves.

Profiles: `-atg-profile tls2` (default), `tls-250`, `franklin` and
`tls-hld`. The first three share the implemented surface in stage B;
they differ in the diagnostic code ranges (not implemented) and in
the Franklin default port. The console models this generation answer
on RS-232; the simulators expose the same byte format over TCP, which
is the shape the consoles with a TCP module use. The `tls-hld`
profile speaks the TLS-HLD liquid distribution system's documented
command subset in its own text layout (below).

## Envelope

Request: SOH (0x01), an optional six character security code, a six
character function code, optional data, ETX (0x03). Requests carry no
checksum. A payload of twelve or more characters is read as security
code plus command (the implemented codes are at most eight
characters), with the one documented exception: S50400 carries its
own data, never a security prefix. A frame the parser cannot read is
answered with silence. The escape character (0x1B) discards whatever
came before it. The tls2, tls-250 and franklin profiles ignore the
security code; the tls-hld profile enforces it when armed.

Response, computer format (the request's function letter lower case):
SOH, the echoed function code, packed data, the "&&" tag, a four
character hexadecimal checksum, ETX. The checksum is the 16 bit two's
complement of the sum of all preceding bytes including SOH; message
plus checksum adds to zero mod 65536.

Response, display format (the function letter upper case): SOH, the
echoed function code, formatted text, ETX, no checksum. Every line
ends with a carriage return, a line feed and six null characters; the
message starts and ends with a blank line.

An unrecognized function code gets the fixed frame
`SOH 9999 FF1B ETX`, whose checksum covers its own error string.

Numbers are packed without separators and keep their leading zeroes.
Floating point fields are eight ASCII hex nibbles of an IEEE 754
single precision value (nibble 1 through 8 in order; 461C4000 is
10000; the all zero field is 0.0 by convention). Single precision
narrows the gauge wire: volumes above 16,777,216 mL round in 2 mL
steps, and the step widens as the value grows; the station ledger
stays exact in integer milli-litres, only the wire narrows. Dates are
packed YYMMDDHHmm. Tank selectors TT are two decimal digits, 00 for
all tanks. A selector past the configured tanks gets the question-mark
fill from I201 and I231 only; I202 answers the unknown tank with its
number, a question-mark product code and a zero delivery count; I204,
I205 and I206 return the date alone.

## Implemented function codes

| Code | Report | Computer format body |
|---|---|---|
| I10100 | system status | date, then one AANNTT group per active alarm |
| I10300 | system identification | date, then the four 20 character station header lines |
| I11100 | priority alarm history | date, then AAccNNTTSS + date per priority record |
| I11200 | non priority alarm history | date, then AAccNNTTSS + date per non priority record |
| I11300 | active alarm report | date, the 80 header characters, then AAccNNTT + date per active alarm |
| I11400 | cleared alarm report | date, the 80 header characters, then AAccNNTTSS + date per cleared record |
| I201TT | in-tank inventory | date, then per tank: TT, product code, status bits, field count 07, seven floats |
| I202TT | in-tank delivery | date, then per tank: TT, product code, delivery count, per delivery the start and end dates, field count 0A, ten floats |
| I204TT | in-tank shift inventory | date, then per tank: TT, product code, shift, field count 0D, thirteen floats |
| I205TT | in-tank status | date, then per tank: TT, active alarm count in hex, then the alarm types |
| I206TT | in-tank alarm history | date, then per tank: TT, occurrence count in decimal, per occurrence the date and the alarm type in four hex digits |
| I231TT | in-tank full inventory | date, then per tank: TT, product code, status bits, field count 0D, thirteen floats |
| I406RR | relay status | date (the simulator has no relays, so no relay groups follow) |
| S00100 | cold start | resets the gauge to its power-up state, answers with the date |
| S00300 | remote alarm reset | clears the active alarms, answers with the date |

Alarm groups: AA is the alarm category (02 tank alarm), cc the sensor
category (00 unused), NN the alarm type (05 tank low product), TT the
tank number, SS the state (01 cleared, 02 occurred). The gauge
derives its alarms from the station core with the same rule the core
applies: a tank under ten percent of capacity is in a tank low
condition, classified non priority (a warning). A reset alarm stays
off while the condition holds; it fires again only after the stock
recovers and drops once more. A cold start wipes the alarm list and
history: a condition that still holds alarms again on the next scan.
The station core itself is never reset by a gauge command.

## Simulator conventions

The fields the wire format demands but the simulator does not model
carry documented values:

- Volumes travel in the station's milli-litre units; the TC volume
  mirrors the volume (no temperature compensation is modelled).
- Ullage is capacity minus volume.
- Height is linear over a 300 full scale probe (centimetres at full
  capacity); water height and water volume are 0.
- The product temperature is a fixed 25.
- The I231 full volume is the capacity, net volume mirrors the
  volume, and mass, density and TC density are 0.
- Product codes are single characters assigned in document order (the
  first product is A, the second B).
- Tank numbers come from the digits at the end of the tank id (T1 is
  tank 01), falling back to document order.
- The station header lines are the station name sanitized and clamped
  to 20 characters, followed by three blank lines.
- Deliveries come from the core ledger; the start and end stamps of a
  delivery match (the ledger records one instant) and the delivery
  count is 00 until a control-plane delivery lands.
- The shift report runs shift 01 with starting values mirroring the
  current reading and a zero total value (no shift rollover).
- Status bits read 0000: delivery in progress and leak test in
  progress are not modelled in stage B.
- Display dates read MM-DD-YY HH:MM.

None of these values is a regulated measurement; see the metrology
disclaimer in NOTICE.

## Faithfulness

The envelope, the checksum rule, the float format and the fifteen
function codes above follow the published TLS2 serial interface
manual byte for byte (577013-767 Rev H). The verification scope is
exact: the package tests check the float format table and the error
frame against the manual's worked examples; the report layouts are
checked against the offsets this repository defines; the
display-format text is a re-creation that is never compared with the
manual. The remaining function codes of that manual (setup,
diagnostics, the leak detect family and the rest) are not
implemented. The TLS-250
code map differs and is deferred. The sales feed (BIR, EDIM, TDIM)
and the IFSF node stay out: their message layouts are not public.
Snapshot restore carries the gauge's alarm state: the active alarms,
the full history and the low latches ride the snapshot, so a restore
answers the alarm history reports with the original records instead
of re-deriving the alarm state from the tank stock.

## The tls-hld profile (stage C)

The `tls-hld` profile answers three documented commands of the
TLS-HLD console in its text layout: I201TT (the in-tank inventory
report), I205TT (the in-tank status report) and S50400 (the serial
security code change). Every other code answers the bare 9999 error
frame, SOH 9999 ETX, with no checksum.

Layout: SOH, CRLF, the echoed function code in upper case, CRLF, one
line per report row (a column header line first), a final CRLF, ETX.
There is no checksum anywhere in the HLD layout. The commands are
case insensitive and the echo is always upper case.

Conventions the manual leaves open, fixed here and pinned by tests:
the line terminator is CRLF (the manual prints the layout as a
proportional-font figure with no explicit control characters), the
column spacing follows the extraction, TEMP prints two decimals and
HEIGHT and WATER one, an unknown tank selector answers the 9999
frame, and a station without tanks answers I205 with the documented
NO TANKS CONFIGURED line.

Serial security: `-atg-security <6 digits>` arms the switch with an
initial code (the documented default is 000000); an empty flag
leaves the switch open. With the switch armed, every request must
carry the correct six digit code and a wrong or missing code is
answered with silence. S50400 carries the old and new codes as its
data: with the switch armed the old code must match (or the console
stays silent); with the switch open the request carries the new code
alone. The answer echoes the Inquire-style code I50400 and the new
code, and the new code takes effect immediately on the wire.

The switch-off default keeps every stage B byte identical: the tls2,
tls-250 and franklin profiles parse and answer exactly as before.
