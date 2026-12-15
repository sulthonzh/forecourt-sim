# Runbook

Every task: the exact command and the output to expect. Two audiences
read this file: a human on a fresh clone, and an AI agent with a
shell. Every command below was executed against this tree; every
output is a real capture, cut where marked with `...`.

Where the commands run: the make targets pipe the tree through your
docker engine (ENGINE is optional: unset, the targets use your
current docker context; set `ENGINE=<context>` to pin a different
one). The station binary the container builds is linux: run it on a
linux host or inside a container, never expect `./bin/forecourt-sim`
to execute on a mac. The captures below were taken with the station
and the probes in one container on the engine. `make compose-up`
publishes five of the seven listeners (controller 17001, dispensers
17010, payment 17020, printer 17030, control 17100) on the engine
host's loopback and runs the REAL clock: the manual-clock tasks
(advance_ms, Tasks 3-5) and the gauge and FSC ports (17040/17050,
Tasks 7-8) run on the one-container station from the one-container
pattern below, not the compose station.

The one-container pattern, spelled out (a remote engine needs
exactly this, because compose publishes on the engine host's
loopback, not yours):

The bare `docker` commands below run on your CURRENT docker
context while `make build ENGINE=<context>` runs on the ENGINE
context: when those differ, the build lands on one engine and the
copy and exec lines hit another. Keep one engine: pass
`--context <context>` on every bare docker line here too, or make
the engine your current context.

<!-- doccheck: integration-only -->

    docker run -d --name fssim python:3.15-bookworm sleep 3600
    make build ENGINE=<context>
    docker cp bin/forecourt-sim fssim:/bin/forecourt-sim
    docker cp clients/python fssim:/clients
    docker exec -d fssim sh -c '/bin/forecourt-sim station \
      --clock-mode manual --record /tmp/t.ndjson -fsc-addr auto \
      > /tmp/station.log 2>&1'
    docker exec fssim curl -s http://127.0.0.1:17100/healthz
    {"ok":true}
    docker rm -f fssim

Every probe below then runs through `docker exec fssim ...` with the
paths adjusted (/bin/forecourt-sim, /clients), and the quoting
reworked: a single-quoted heredoc script wrapped in
`docker exec fssim bash -c '...'` breaks on the script's own single
quotes and the failure reads like a Python NameError. Pipe the
heredoc into a fixed command instead:
`docker exec -i fssim bash -c 'cd /clients && PYTHONPATH=. python3 -'`.
The detached station start above writes its log inside the
container: `docker exec fssim cat /tmp/station.log`. The detached exec
runs under the container's runtime, not the host shell: closing the
terminal that started it changes nothing, and the station survives
until the container stops (the pkill below is the clean stop). Stop
the station with
`docker exec fssim pkill -TERM -x forecourt-sim`: the exact-name
match matters, `pkill -f` would match the exec shell's own command
line. To observe the station's exit code, supervise it: `docker
exec fssim bash -c '/bin/forecourt-sim station ... & pid=$!; kill
-TERM $pid; wait $pid; echo exit:$?'` - the wait is what makes the
exit code observable.

## Ground rules

- Every listener binds 127.0.0.1 unless a flag says otherwise. The
  control plane has NO authentication: never expose it beyond the
  host. The rate limit is an abuse bound, not access control.
- The bounds policy: docs/bounds.md lists every resource bound with
  its shipped default and its past-bound behavior.
- The station clock: `-clock-mode manual` stands still and advances
  only through the control plane; `real` (the default) follows wall
  time at `-clock-speed` and answers `advance_ms` with 400
  bad_request (only `speed` is accepted in real mode).
- Money is integer IDR minor units; volumes are integer
  milli-litres. No floats anywhere on the money path.
- The same seed produces a byte-identical transcript on the same
  binary; across binaries, prove it with Task 17.
- SIGINT and SIGTERM stop the station and the recorder proxy
  cleanly; kill -9 or a crash leaves the transcript without its end
  record and replay refuses the file.

## The default ports

| Port | Listener |
|---|---|
| 17001 | controller, NDJSON over TCP |
| 17010 | dispenser, NDJSON over TCP |
| 17020 | payment terminal, NDJSON over TCP |
| 17030 | printer, raw ESC/POS bytes |
| 17040 | tank gauge, Veeder-Root serial over TCP (8001 with the franklin profile) |
| 17050 | fleet controller command line, opt-in: `-fsc-addr auto` |
| 17100 | control plane, HTTP |

## Task 1: build and check

    make build ENGINE=<context>
    make check ENGINE=<context>

`make build` writes the binary to `bin/forecourt-sim`. `make check`
runs gofmt, vet, the suite, the race suite, the faithfulness matrix
diff and the build, and prints `CHECK-OK` on success. The client
suites run with `make clients` (Python and TypeScript, both in
containers). Nothing needs a host toolchain.

One distinction to keep straight: `make test`, `make fmt`, `make
matrix` and `make clients` run against the working tree, while `make
check`, `make vet` and `make build` pipe `git archive HEAD` and verify
the last commit. An uncommitted change is invisible to `make check`;
commit it first, or use `make test` for the tree as it stands. The
same split has a build twin: `make build` and `make check` compile
the committed HEAD, while `compose up --build` builds the image from
the working tree on purpose (compose.yaml `build: .`); that is the
dev semantic, and a dirty tree silently builds and runs uncommitted
code, so run `make check` before trusting what a compose station
tells you.

## Task 2: run the station

Compose (one station, four pumps, three tanks; five of the seven
listeners published on the engine host's loopback only):

    make compose-up
    curl -s http://127.0.0.1:17100/healthz
    {"ok":true}
    make compose-down

The binary, manual clock, a transcript and receipt files:

    ./bin/forecourt-sim station --clock-mode manual \
      --record run.ndjson --data rundir -fsc-addr auto

The station writes JSON operation-log lines to stderr (first and
last of a run, and fatal_error when a boot fails):

    {"level":"info","listeners":["atg","control","dispenser","fcc","fsc","payment","printer"],"msg":"station_listening",...}
    {"level":"info","msg":"station_stopped",...}
    {"level":"error","error":"control plane: listen tcp 127.0.0.1:17100: bind: address already in use","msg":"fatal_error","subcommand":"station",...}

Stop it with Ctrl+C or `kill -TERM <pid>`: the exit code is 0 and
the transcript closes with its end record (a supervised stop makes
the exit code observable: `kill -TERM <pid>; wait <pid>; echo $?`<!-- doccheck: integration-only -->).

The fleet controller password gates (the library Options'
FSCRemotePassword and FSCMainPassword) are environment-only in the
binary: FORECOURT_SIM_FSC_REMOTE_PASSWORD and
FORECOURT_SIM_FSC_MAIN_PASSWORD, read before the station loads. No
flag exists for either, by design: no secret ever lands on a
process command line. Empty or unset keeps the factory default.

One device without the rest: `forecourt-sim fcc|dispenser|payment|printer -addr ...`
(see Task 13).

## Task 3: tour the control plane

<!-- doccheck: integration-only -->

    curl -s http://127.0.0.1:17100/healthz
    {"ok":true}
    curl -s http://127.0.0.1:17100/clock
    {"now":"2027-01-01T00:00:00.000Z","nanos":0,"mode":"manual","speed":1,"seed":2027}
    curl -s http://127.0.0.1:17100/scenarios
    {"scenarios":["golden"]}
    curl -s http://127.0.0.1:17100/faults
    {"faults":{"fcc_mute":false,"gauge_stale":false,"printer_offline":false}}
    curl -s http://127.0.0.1:17100/metrics | head -6
    # HELP forecourt_sim_connections_shed_total connections accepted then closed at the per-listener cap, no bytes sent
    # TYPE forecourt_sim_connections_shed_total counter
    # HELP forecourt_sim_control_inflight control requests executing endpoint logic
    # TYPE forecourt_sim_control_inflight gauge
    forecourt_sim_control_inflight 0
    # HELP forecourt_sim_control_requests_total answered control plane requests

Advance the manual clock:

<!-- doccheck: integration-only -->

    curl -s -X POST http://127.0.0.1:17100/clock -d '{"advance_ms":20000}'
    {"now":"2027-01-01T00:00:20.000Z","nanos":20000000000,"mode":"manual",...}

The full endpoint table is docs/contract/control.md. A scrape of
/metrics never appears in a transcript and never consumes a station
sequence number.

## Task 4: sell fuel (the Python client)

<!-- doccheck: integration-only -->

    cd clients/python
    PYTHONPATH=. python3 - << 'EOF'
    from forecourt_sim import ControllerClient, ControlClient

    control = ControlClient("http://127.0.0.1:17100")
    with ControllerClient("127.0.0.1", 17001) as pos:
        print("station:", pos.get_station()["name"])
        print("authorise:", pos.authorise("FP1", user_id="cashier-1",
              preset={"kind": "volume", "volume_ml": 10000}, nozzle="FP1.1"))
        print("nozzle_up:", control.action(type="nozzle_up", fuelling_point="FP1"))
        control.advance(20000)
        while True:
            ev = pos.next_event()
            if ev.type == "event.transaction":
                print(f"transaction: {ev.data['volume_ml']} mL "
                      f"for {ev.data['amount_minor']} IDR")
                break
        print("clear:", pos.clear("FP1"))
    EOF

    station: Forecourt Sim Station One
    authorise: {'accepted': True, 'unit_price_minor': 10000}
    nozzle_up: {'accepted': True}
    transaction: 10000 mL for 100000 IDR
    clear: {'accepted': True}

Rules the flow encodes: a second sale on the same fuelling point
needs the `clear` between them; `next_event()` is the
synchronisation point (events are delivered asynchronously, so read
the socket to know the fill finished). Between the authorise and
the transaction the client also receives `event.fp_state`
envelopes (every state change reaches every connection); the loop
above consumes them silently, so they do not appear in the printed
output. A preset of kind `none`
fills until the preset runs out, the tank runs dry or you stop: for
quick tests pick a volume preset. The full wire shape of this
exchange, envelope by envelope including the fp_state broadcasts
and the transaction record, is
`contracts/v1/examples/controller-messages.json`.

## Task 5: take a card payment

<!-- doccheck: integration-only -->

    PYTHONPATH=clients/python python3 - << 'EOF'
    import json, socket, urllib.request

    def post(path, body):
        req = urllib.request.Request("http://127.0.0.1:17100" + path,
            data=json.dumps(body).encode(),
            headers={"Content-Type": "application/json"}, method="POST")
        with urllib.request.urlopen(req, timeout=5) as r:
            return json.load(r)

    s = socket.create_connection(("127.0.0.1", 17020), timeout=5)
    f = s.makefile("r")
    s.sendall((json.dumps({"v": 1, "type": "request.sale", "id": "p1",
        "ts": "2027-01-01T00:00:00Z", "data": {"reference": "pay-1",
        "amount_minor": 50000, "currency": "IDR", "method": "card"}}) + "\n").encode())
    print("sale accepted:", json.loads(f.readline())["data"]["result"]["accepted"])
    print("card_inserted:", post("/actions",
          {"type": "card_inserted", "reference": "pay-1"})["accepted"])
    post("/clock", {"advance_ms": 3100})
    while True:
        env = json.loads(f.readline())
        if env["type"] == "event.payment_result":
            print("payment_result:", env["data"]["outcome"],
                  env["data"]["amount_minor"], "IDR")
            break
    EOF

    sale accepted: True
    card_inserted: True
    payment_result: approved 50000 IDR

The card dialog resolves approved 3000 ms of virtual time after
`card_inserted`; without it the dialog sits in awaiting_card until
the 30 s result timeout, then resolves timeout_unknown and a
`request.reversal` answers reversed. The full message table is
docs/contract/payment.md.

## Task 6: print a receipt

<!-- doccheck: integration-only -->

    bash -c '
    exec 3<>/dev/tcp/127.0.0.1/17030
    printf "\x1b@FORECOURT SIM\n\x1ba\x01RECEIPT 0001\n\x1dV\x00" >&3
    exec 3>&-'

ESC/POS is one-way bytes: there is no response on the wire. The cut
closes the receipt; with `--data rundir` the files land there:

<!-- doccheck: integration-only -->

    cat rundir/receipt-1.txt
    L FORECOURT SIM
    C RECEIPT 0001
    cat rundir/receipt-1.json
    {"receipt_id":1,"lines":["FORECOURT SIM","RECEIPT 0001"],"cuts":1,"bytes":35}

The L, C, R prefixes record the alignment of each line. The command
subset is docs/contract/printer.md.

## Task 7: read the tank gauge

<!-- doccheck: integration-only -->

    bash -c '
    exec 3<>/dev/tcp/127.0.0.1/17040
    printf "\x01i10100\x03" >&3
    timeout 1 cat <&3 | od -An -tx1
    exec 3>&-'

     01 69 31 30 31 30 30 32 37 30 31 30 31 30 30 30
     30 26 26 46 43 36 44 03

Decoded: SOH, `i10100` (the echoed function code, computer format
because the request letter was lower case), `2701010000` (the date,
YYMMDDHHmm), no alarm groups, then `&&`, the checksum `FC6D` and
ETX. The fifteen implemented function codes and the profile flags
(`-atg-profile tls2|tls-250|franklin|tls-hld`) are
docs/contract/atg.md. The listener serves one connection at a time.

The `timeout` helper in these probe commands is GNU timeout
(coreutils). Stock macOS ships no `timeout` and Homebrew's
coreutils installs it as `gtimeout` (the unprefixed name needs
coreutils' gnubin on PATH): install coreutils and use
`gtimeout`, or drop the `timeout 1` wrapper when probing by
hand.

## Task 8: drive the fleet controller

<!-- doccheck: integration-only -->

    bash -c '
    exec 3<>/dev/tcp/127.0.0.1/17050
    printf "hello\n" >&3
    timeout 1 cat <&3
    printf "SHOW TANK\n" >&3
    timeout 1 cat <&3
    exec 3>&-'

    Password: hello
    l>SHOW TANK
    TANK #1 GASOLINE 95 QUANTITY: 20000.0 CAPACITY: 30000.0 LOW LEVEL: 0.0
    TANK #2 GASOLINE 98 QUANTITY: 15000.0 CAPACITY: 25000.0 LOW LEVEL: 0.0
    TANK #3 DIESEL QUANTITY: 10000.0 CAPACITY: 20000.0 LOW LEVEL: 0.0
    l>

The ethernet path opens at the `Password:` gate (the factory word
is `hello`); the prompt `l>` is the normal level. SHOW works there;
everything else needs HELLO first for the privileged prompt. The
command set, the 30-minute lockout after six bad passwords and the
computer format retrieval are docs/contract/fsc.md. One session at a
time.

## Task 9: one envelope from bash

<!-- doccheck: integration-only -->

    bash -c '
    exec 3<>/dev/tcp/127.0.0.1/17001
    printf "{\"v\":1,\"type\":\"request.get_station\",\"id\":\"s1\",\"ts\":\"2027-01-01T00:00:00Z\",\"data\":{}}\n" >&3
    timeout 1 cat <&3 | head -c 120; echo
    exec 3>&-'

    {"v":1,"type":"response","id":"s1","seq":38,"ts":"2027-01-01T00:00:38.100Z","data":{"ok":true,"result":{"station_id":"stn-01",...

The `seq` value is session state: it depends on how many messages
the station already sent. Compare the shape, not the number.

Two traps live here: `/dev/tcp` is bash, not zsh (run it through
`bash -c` or a script with a bash shebang), and the address form is
`/dev/tcp/host/port` with a slash, never `host:port`.

## Task 10: snapshot, restore, oracle

<!-- doccheck: integration-only -->

    curl -s -X POST http://127.0.0.1:17100/snapshots -d '{"name":"before"}'
    {"id":"snap-1","name":"before","ts":"2027-01-01T00:00:38.100Z","clock_nanos":38100000000}
    curl -s http://127.0.0.1:17100/oracle | head -c 260
    {"tanks":[{"tank_id":"T1","opening_ml":20000000,"delivered_ml":0,"sold_ml":15000,"expected_ml":19985000,"gauge_ml":19985000,"variance_ml":0,"gauge_ts":"2027-01-01T00:00:35.000Z","stale":false},...
    curl -s -X POST http://127.0.0.1:17100/reset -d '{}'
    {"clock_nanos":0,"restored":true}

`/reset` without a snapshot_id restores the boot state; with one it
restores that snapshot. The oracle verifies the ledger against the
gauge sample: `expected_ml` must equal `gauge_ml` and
`variance_ml` must be 0, or something is wrong.

## Task 11: record and replay

Record a run (`-record run.ndjson`, Task 2), stop the station
cleanly, then replay the transcript against a fresh in-process
station:

<!-- doccheck: integration-only -->

    ./bin/forecourt-sim replay -transcript run.ndjson
    replay: 23 inputs, 57 outputs, 57 matched, 0 mismatched

Zero mismatched is the pass condition; the counts differ per
transcript. The transcript must start with the header and close with
the end record: Ctrl+C and SIGTERM both close it, kill -9 does not,
and replay refuses an unterminated file with `transcript must start
with a header and end with an end record`.

Transcripts recorded with an older binary that carried more than one
controller connection hold one `fcc_out` record per connection and
are not replay-comparable: the replay engine produces one record per
emitted output, so the pairwise comparison counts the extra copies as
mismatches (the structural artifact the 20-connection soak proved:
137551 false mismatches, not nondeterminism). Re-record such runs
with the current binary. Single-connection transcripts stay
replay-compatible across the change: the record count, order and
message payloads are identical in both shapes, so the replay
comparison still matches. They are not byte-identical: `fcc_out`
records carry the emission's own ordinal (the recorder assigns
ordinals per distinct connID, and the emission's connID 0 is distinct
from the client connection's), so the ordinal on the sole
connection's `fcc_out` records differs from older transcripts.

Growth duties on long runs: the transcript stops at 256 MiB (one
`transcript_capped` oplog line; the file stays replayable and the
end record still lands) and the ledger file stops at 256 MiB (one
`ledger_capped` line; the in-memory ledger, and so the snapshots,
keep every record). External rotation is the operator duty: archive
and delete, or start a new run; the ceilings are the safety net, not
a backup policy. The data directory also collects the printer
receipt files, bounded at 10000 receipts per run (docs/bounds.md).

## Task 12: the recording proxy

The recorder sits between a client and a target and writes the
exchanges:

<!-- doccheck: integration-only -->

    ./bin/forecourt-sim recorder -listen 127.0.0.1:17501 \
      -target 127.0.0.1:17001 -out proxy.ndjson -endpoint fcc

Send one envelope to the proxy's port and the transcript carries it
(the proxy's records always use connection ordinal 1):

<!-- doccheck: integration-only -->

    head -2 proxy.ndjson
    {"kind":"header","ts":"2026-12-11T00:13:27.633Z","seq":1}
    {"kind":"fcc_in","conn":1,"ts":"2026-12-11T00:13:28.133Z","seq":2,"msg":{"v":1,"type":"request.get_station","id":"px1",...}}

A dead target never exits the proxy: the dial deadline (5 s) and the
idle deadline (5 m) bound every exchange, and the breaker opens
after five consecutive failures and sheds clients at once
(`-breaker-threshold`, `-breaker-cooldown`). SIGTERM closes it
cleanly with an end record.

## Task 13: boot a single device

    ./bin/forecourt-sim dispenser -addr 127.0.0.1:18010 \
      -control-addr 127.0.0.1:18100

The same shape as the station's dispenser surface, alone with its
own control plane. The fcc, payment and printer subcommands work the
same way. A status probe:

<!-- doccheck: integration-only -->

    bash -c '
    exec 3<>/dev/tcp/127.0.0.1/18010
    printf "{\"v\":1,\"type\":\"request.get_status\",\"id\":\"d1\",\"ts\":\"2027-01-01T00:00:00Z\",\"data\":{\"dispenser\":\"FP1\"}}\n" >&3
    timeout 1 cat <&3 | head -c 120; echo
    exec 3>&-'

    {"v":1,"type":"response","id":"d1","seq":1,"ts":"2027-01-01T00:00:00.000Z","data":{"ok":true,"result":{"dispenser":"FP1","state":"IDLE",...

## Task 14: hit the rate limit on purpose

<!-- doccheck: integration-only -->

    PYTHONPATH=clients/python python3 - << 'EOF'
    import http.client
    conn = http.client.HTTPConnection("127.0.0.1", 17100, timeout=10)
    codes = {}
    for _ in range(220):
        conn.request("GET", "/healthz")
        r = conn.getresponse(); r.read()
        codes[r.status] = codes.get(r.status, 0) + 1
    print("codes:", codes)
    EOF

    codes: {200: 107, 429: 113}

Past the per-connection bucket (100 requests per second, burst 100)
the answer is 429 with `Retry-After: 1` and the error body
`{"error":{"code":"rate_limited",...}}`. The exact split between
200 and 429 varies with the refill timing during your loop; the
invariant is: the first burst answers 200, then 429s with
Retry-After appear. This is the abuse bound working, not a fault.
`-control-rate-limit N` tunes it, 0 disables.

## Task 15: the clients

Python: `clients/python`, standard library only, Python 3.10+, copy
the `forecourt_sim` package into your project; the README documents
the deadlines (5 s default; the `timeout` constructor argument tunes
both clients) and the test command.
TypeScript:
`clients/typescript`, node >= 22, `npm ci && npm run build`, the
README documents the TypeScript deadlines (5 s on every
request by default; `timeoutMs` tunes it). Both suites run in
containers with `make clients`.

## Task 16: contribute

1. Write the failing test first; watch it fail (a compile failure
   counts).
2. Minimal fix; `make check ENGINE=<context>` must print CHECK-OK.
3. One commit per verified increment, lowercase conventional prefix
   (`fix:`, `feat:`, `docs:`, `test:`, `chore:`), a body that states
   the reason, pushed when green.
4. Hard rules (AGENTS.md): standard library only, no vendor text, no
   em dash, en dash or section sign anywhere (the style guard in
   `go test ./...` fails the build on them), money in integer minor
   units, volumes in integer milli-litres, the device plane and the
   control plane never share a listener.

## Task 17: prove a binary change kept transcript identity

The same-seed identity holds per binary. When a change touches
recording or the transcript format, prove the old and new binaries
agree before shipping it: build both, run each with the same seed and
the same graceful stop (SIGTERM; it keeps the end record and the
transcript replayable - the docs wave proved the seed-2027 case with
kill -9 on both, whose symmetric truncation also matched, but the
graceful stop is the procedure to teach), and diff the transcripts
byte for byte. Use the Task 2 station command shape with `-record`
to two output files.

## Troubleshooting (every entry below bit someone)

- `/dev/tcp` fails in zsh: it is a bash feature. Run `bash -c '...'`.
- `/dev/tcp/127.0.0.1:17001` fails with "No such file or directory":
  the separator is a slash: `/dev/tcp/127.0.0.1/17001`.
- `authorise` answered but no transaction ever arrives: check that
  the nozzle went up (`POST /actions {"type":"nozzle_up",...}`) and
  that the clock advances; in manual mode nothing moves until you
  advance it.
- A second sale on the same point never fills: the second authorise
  is accepted (a mid-fill re-authorise is intended behavior), the
  fill after the second nozzle_up silently never starts, and the
  Python client surfaces it as
  `ForecourtError: timeout: no event within the socket timeout`
  after 5 s. The previous transaction was never cleared.
  `request.clear` between sales.
- The payment dialog never resolves: `card_inserted` was never sent;
  without it the dialog waits out the 30 s result timeout.
- `head -c N` hangs on the gauge: frames can be shorter than N
  bytes. Read with `timeout 1 cat <&3` instead.
- Replay answers "must start with a header and end with an end
  record": the station was killed with kill -9 (or crashed). Replay
  needs the clean end record.
- 429 answers: the rate limit, by design. Slow down or raise
  `-control-rate-limit`.
- A second gauge or FSC client seems stuck: both listeners serve
  one session at a time; the second client waits in the backlog.
- A wedged gauge or FSC session (a client connected and went
  silent): the wall-clock idle deadline closes it after 15 minutes
  and the port frees. Read the signs in /metrics:
  `forecourt_sim_last_activity_seconds{listener="fsc"|"atg"}`
  stops moving while `forecourt_sim_messages_total` for the
  surface stays flat, and the oplog carries one `idle_timeout`
  line at the drop. No restart needed.
- `./bin/forecourt-sim` will not execute on your mac: the container
  built a linux binary. Run it on linux or inside a container.
- 22 rejected device connections: the NDJSON listeners cap at 64
  live connections and shed the rest, by design.
- A determinism test failure reports its own evidence now (the
  first differing record of the two runs); if `make check` ever
  fails on it, keep the failure text and re-run once to separate a
  real divergence from a scheduling artifact, then report it.
- `make check` is green but your change is not being tested: `make
  check` verifies the commit, not the working tree. Commit first, or
  run `make test`.
- macOS: `timeout: command not found`: the /dev/tcp probes wrap
  their reads in GNU `timeout` (coreutils), which stock macOS
  lacks. Homebrew's coreutils installs it as `gtimeout`; install
  coreutils or drop the wrapper: the probe itself is the
  `cat <&3` read (Task 7).
- docker stats grows and it is not a leak: during the 20-minute
  soak the container memory read from `docker stats` grew from
  about 15 MiB to 89.5 MiB while the station process RSS stayed
  under 18 MB: the container figure tracks the transcript file's
  page cache (58 MB written during the soak), not heap. After
  SIGTERM it fell to 32.3 MiB, then 18.8 MiB. The growth is
  bounded by design: the transcript write path stops at the
  maxTranscriptBytes cap (256 MiB, docs/bounds.md) with a
  transcript_capped oplog line and the transcript_dropped_total
  counter, so the page cache can never grow past the cap. The
  honest process vantage is /proc/<pid>/status VmRSS - the method
  the soak itself used - not the container aggregate.
