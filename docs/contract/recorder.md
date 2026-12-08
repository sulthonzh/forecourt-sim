# Recorder contract (v1)

Transport: none on its own; the recorder wraps every listener and
writes one transcript record per wire message, one JSON object per
line, to the -record path. The `recorder` subcommand runs a TCP
recording proxy between a client and a target.

## Record kinds

| kind | carries | meaning |
|---|---|---|
| header | seed, epoch, scenario, fill_mode, config | first line; the station configuration and determinism inputs |
| fcc_in / fcc_out | conn, msg | controller wire messages (msg is the envelope) |
| disp_in / disp_out | conn, msg | dispenser wire messages |
| pay_in / pay_out | conn, msg | payment wire messages |
| printer_in | conn, raw | ESC/POS bytes, base64 in raw |
| printer_out | conn, msg | the rendered receipt record |
| ctl_req / ctl_res | conn, msg | control plane request {"method","path","body"} and response {"status","body"} |
| end | ts | last line; the final virtual time |

Every record carries ts (virtual time) and seq (station wide, ordered).
Each listener assigns connection ordinals in accept order (conn, 1
upward); no peer addresses are recorded, so transcripts stay byte
comparable across runs.

## Replay

The replay engine parses the header, builds a fresh in-process station
with the same seed, epoch, scenario, fill mode and config, delivers the
input records (fcc_in, disp_in, pay_in, printer_in, ctl_req) in (ts,
seq) order, advancing the virtual clock to each record's ts first, and
compares every collected output with the recorded one by canonical
JSON equality. The report: {inputs, outputs, matched, mismatched}.

Example: contracts/v1/examples/recorder-transcript.json.
