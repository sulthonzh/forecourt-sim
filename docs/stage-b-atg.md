# Stage B: the tank gauge listener

Status: planned later, not in stage A. This file marks the place.

## What stage A ships

Stage A reserves the tank gauge listener. The `--atg-addr` flag exists
on the `station` subcommand, prints a notice, and starts nothing. Port
17040 is reserved for it and port 17002 stays reserved for a future
WebSocket transport of the controller contract.

## What stage B will speak

The one device interface that is public at byte level: the Veeder-Root
serial format for the older consoles, over TCP. The envelope is
published in the manuals of those consoles:

- command: start-of-header (Control-A), an optional six-digit security
  code, a six-character function code, optional data
- response: start-of-header, function code, data, then "&&", a four
  character hexadecimal checksum, end-of-text (Control-C)
- escape (ASCII 27) halts a response
- the complete function-code list exists for the TLS2 and TLS-250
  consoles only; the current consoles (TLS-450, TLS-450PLUS, TLS4) do
  not publish theirs
- TCP port 10001 on TLS-3XX consoles with the TCP/IP module

Sources (read at, cited per the profile rule):
- Serial Interface Manual for TLS2, 577013-767 Rev H:
  https://docs.veeder.com/gold/download.cfm?doc_id=4623
- TLS-250 Serial Interface Manual:
  https://docs.veeder.com/gold/download.cfm?doc_id=6227
- TCP/IP Interface Module guide, 577013-776 Rev F:
  https://docs.veeder.com/gold/download.cfm?doc_id=9829
- TCP/IP DIM guide, 577013-858 Rev A:
  https://docs.veeder.com/gold/download.cfm?doc_id=6128
- Profiles: profiles/veeder-root-tls2.json and
  profiles/veeder-root-tls450plus.json

## What stage B will do

A virtual gauge that answers a subset of the published function codes
in that exact byte format, pollable by software written for
Veeder-Root gauges. The sales feed (EDIM, TDIM) and the IFSF node stay
out: their message layouts are not public. Nothing in this repository
implements any of it today.
