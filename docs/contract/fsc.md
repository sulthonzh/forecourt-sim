# Fleet controller command line contract (stage C)

The FSC3000 fleet controller simulator speaks the published command
line of the Petro Vend FSC3000 configuration guide and the computer
formatted (CF) transaction retrieval of its appendix A. It is an
opt-in TCP listener on the station process: `-fsc-addr` empty keeps
the listener off, `auto` binds 127.0.0.1:17050, an explicit address
wins. The listener serves one connection at a time, like the one
terminal a real controller serves per port. It reads the station core
and the virtual clock and never routes to the HTTP control plane;
device-port words never move the station state.

The profile is `profiles/opw-petrovend-fsc3000.json` with status
`partial`: the CF record framing, pacing and checksum follow the
documented bytes; the header is a behaviour model that omits the
published transaction count and quantity sum prefix, and the rest of
the surface is a behaviour model too. Vendor facts live in the
profile and the generated faithfulness matrix; no vendor text is
reproduced here.

## Session model

Connection paths follow the guide: `-fsc-path` selects ethernet,
modem or direct. The ethernet and modem paths open at the remote
password gate (`Password: `); the direct path is already logged in.
Prompts: `l>` ethernet, `r>` modem, `>` direct at the normal level,
and `L>`, `R>`, `P>` at the privileged level. Both password gates
default to the factory word `hello`, compared case sensitively;
`Options.FSCRemotePassword` and `Options.FSCMainPassword` override
them (fidelity, not a security boundary: the listener is opt-in and
loopback by default).

HELLO asks for the main password and lifts the session to the
privileged prompt. BYE logs out and closes the connection. The sixth
consecutive bad password entry answers `LOGIN SUSPENDED FOR 30
MINUTES` and refuses even the correct word until the suspension ends;
the suspension is device wide, so a fresh connection meets it too.
Ten minutes of keyboard inactivity drop a privileged session back to
the normal prompt. Both timers run on the virtual clock. Echo is on:
every typed line comes back before the answer.

## Commands

Commands are case insensitive. SHOW works at the normal prompt; every
other command, the computer format retrieval included, needs the
privileged prompt and answers `PRIVILEGED ACCESS REQUIRED` otherwise.
An unknown command or a refused SET answers one simulator worded line
plus the prompt. Documented abbreviations: SH for SHOW, TRANS for
TRANSACTIONS and TRANSACTION, WH for WHERE, DAT for DATE, TIM for
TIME.

- `SHOW SYSTEM`: the simulator version line, the virtual clock stamp
  with the System ON state, the enabled networks, the installed PCT
  and its positions, the tanks below their low level.
- `SHOW TANK`: one line per tank with product, quantity, capacity and
  low level (volumes rendered in units with one decimal digit).
- `SHOW PUMP n`: the position readout in the documented line order
  (position and pump, fuel type code and name, tank number, pulses
  per unit, absolute max quantity, pump activity, totals, totalizer,
  sentry state, the four pump timeouts).
- `SHOW TRANSACTION n` / `SH TRANS n`: the display form of one
  buffered transaction; an unknown number is refused.
- `SHOW TRANSACTIONS [WHERE field op value [AND ...]] [CF]`: the
  buffer listing, or the computer format stream with the CF suffix.
- `SHOW NETWORK`: the FSC owned host configuration.
- `SHOW IP`: the FSC owned LAN port configuration.
- `SET TANK n fuel quantity low`: writes the controller tank table
  row (fuel type code 1 to 32, quantity and low level as integer
  milli-litres). The station core is never written.
- `SET PUMP ON n`: authorises the fuelling point at the position
  through the same body the control plane authorise action runs, with
  a volume preset equal to the position max fuel and the manager user;
  the sale that follows carries the manager termination code.
- `SET NETWORK ip port` / `SET HOST ip port` (alias): writes the
  primary host address and port.
- `SET IP` bare: restores the DHCP default with port 10001.
  `SET IP addr port`: disables DHCP for a static address and port.
- `SET PASSWORD main [remote]`: rewrites the main gate and, with a
  second value, the remote gate.
- `CONFIGURE PCT 1 POS n maxfuel`: writes the position max fuel in
  litres (the SET PUMP ON preset volume; the fuel type and tank of a
  position stay core owned).

Every SET and CONFIGURE writes the FSC owned configuration only: the
tank table, the host and LAN values, the password gates and the
position max fuel live in memory per boot, outside the snapshot, and
never touch the station core or the control plane state.

## Computer format retrieval

`SHOW TRANSACTIONS ... CF` streams the buffer. The header line is the
field codes `bcfghijn`, a slash and the two digit checksum, closed by
CRLF; the codes stand for date and time (b), transaction number (c),
fuel type (f), pump and hose (g), quantity (h), price (i), total (j)
and receipt status (n). The first record rides the command answer;
every further record needs one bare CRLF from the computer; the
stream closes with `//` after the last record, and the computer's X
abort is answered with the backslash line.

Records are slash separated: transmission sequence number, Reason For
Termination code, then the coded fields in header order, then the
checksum. The termination code is I for a granted sale and Z for a
sale the manager pump-on command authorised. Integer fields are zero
padded to the documented widths: b MMDDYYYYHHMM, c 4 digits, f 2
digits, g pump 2 digits plus hose 1, h 7 digits, i 5 digits, j 9
digits, n 0 or 1; a value wider than its field is emitted in full.
The checksum is the sum of the ASCII codes of the line up to the
slash that introduces the checksum, truncated to the last two digits.

## Simulator conventions

The values the wire format demands but the extraction does not print
carry documented conventions:

- The checksum covers the line up to its own leading slash, and the
  header groups are slash separated like the guide's backup header
  example; the published checksum worked example ("/ABC" sums to 245
  and prints 45) pins the arithmetic. The extraction prints no
  checksum boundary and the appendix record example lost its space
  padding, so neither is a test vector.
- IDR unit prices overflow the documented five digit price field
  (10000 minor per litre encodes to eight digits): wider values are
  emitted in full rather than truncated.
- The transaction header carries the field codes and the checksum
  only; the guide's optional record count and quantity sum prefix is
  not transmitted.
- One hose per fuelling point: the pump field carries hose digit 1.
- The pump readout conventions: 100 pulses per unit, pump sentry
  disabled, max fuel 10 units and pump timeouts of 5/60/60/30, until
  CONFIGURE changes the max fuel. The companion manual's example site
  prints different timer values; the mainline dialogue defaults win.
- The host readout defaults: authorization timeout 15 seconds, max
  quantity when the host is down 500; the LAN readout defaults: DHCP
  on, port 10001. No host is simulated, so nothing is sent outbound.
- The controller tank table starts from the core stock with the tank
  row's fuel type from the station document; SET TANK rewrites the
  row, never the core stock the ledger keeps as truth.
- Card, vehicle and account query fields are accepted by the parser
  and never match: the simulator's records do not carry card data.
- Denied or unauthorised fuelings are not recorded: the buffer
  carries granted sales only.

## Citations

- Session model, prompts, password gates, lockout and idle drop:
  M00-051 Rev 17, security levels section 2 and connection methods
  section 1.2.
- Computer format envelope, pacing, field table and checksum:
  M00-051 Rev 17, appendix A, pp. 162-165.
- Pump position dialogue values and SHOW PUMP line order: M00-051
  Rev 17 section 6.1.2 p. 37; M1700-SUN Rev 1.1 section 6.2-6.4,
  pp. 22-25.
- Tank setup dialogue: M00-051 Rev 17, section 5.2, p. 35.
- SET HOST defaults and SET IP DHCP default: M1700-SUN Rev 1.1,
  section 12.1, pp. 41-42, 48.
- The full URLs live in the profile and the faithfulness matrix.
