# Printer contract (v1)

Transport: raw TCP bytes on the printer listener (default
127.0.0.1:17030), an ESC/POS subset. ESC/POS is byte oriented with no
responses; a real printer behaves the same on port 9100. The schemas in
printer.json cover the rendered receipt record and the printer device
state (recorder output and control-plane device state), not the wire
input.

## Stage A subset

| Bytes | Command |
|---|---|
| 1B 40 | initialize |
| 32 to 126 | printable bytes accumulate the line (other bytes are ignored and counted) |
| 0A | line feed, ends the line |
| 1B 64 n | end the line and feed n blank lines |
| 1B 45 n | bold on (1) or off (0) |
| 1B 61 n | align: 0 left, 1 center, 2 right |
| 1D 56 m | full (m 0) or partial (m 1) cut |

Unknown two-byte commands are skipped and counted in
unknown_commands. A cut closes the receipt: it is written as
receipt-<n>.json (the receipt object: id, lines, cuts, byte count) and
as receipt-<n>.txt (one line per rendered line, prefixed L, C or R for
left, center or right). No image is rendered in stage A.

## Device state

printerStatus: state online or offline, receipts, lines, cuts,
unknown_commands counters.

Example: contracts/v1/examples/printer-receipt.json.
