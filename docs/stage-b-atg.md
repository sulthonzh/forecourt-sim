# Stage B: the tank gauge listener

Status: implemented. The gauge lives in internal/atg and speaks the
Veeder-Root serial format byte for byte on the reserved port 17040
(Franklin profile: 8001). The wire contract, the implemented function
codes and the simulator conventions are documented in
docs/contract/atg.md. Port 17002 stays reserved for a future
WebSocket transport of the controller contract.

## What is implemented

Fifteen function codes: the system status, identification and alarm
reports (101, 103, 111, 112, 113, 114), the in-tank reports (201,
202, 204, 205, 206, 231), the relay status report (406) and the two
control functions (001 cold start, 003 remote alarm reset). Requests
and responses follow the published envelope: computer format
responses close with the "&&" tag and the four character checksum,
display format responses carry the formatted text, an unknown
function code gets the fixed 9999FF1B frame. The listener serves one
connection at a time. Profiles: tls2 (default), tls-250 and franklin.

## What stays out

The remaining function codes of the TLS2 manual (setup, diagnostics,
the leak detect family), the TLS-250 code map, the sales feed (BIR,
EDIM, TDIM) and the IFSF node: their layouts are not public or are
out of scope for stage B.

Sources (read at, cited per the profile rule):
- Serial Interface Manual for TLS2, 577013-767 Rev H:
  https://docs.veeder.com/gold/download.cfm?doc_id=4623
- TLS-250 Serial Interface Manual:
  https://docs.veeder.com/gold/download.cfm?doc_id=6227
- TCP/IP Interface Module guide, 577013-776 Rev F:
  https://docs.veeder.com/gold/download.cfm?doc_id=9829
- TCP/IP DIM guide, 577013-858 Rev A:
  https://docs.veeder.com/gold/download.cfm?doc_id=6128
- Profiles: profiles/veeder-root-tls2.json,
  profiles/veeder-root-tls450plus.json and
  profiles/franklin-ts550.json
