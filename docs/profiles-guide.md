# Profile selection guide

Which profile should I pick? One section per device class: what the
class holds, which profiles exist, and what actually discriminates
them. The corpus is 51 profiles (an earlier count of 54 was a
miscount, corrected on record). The generated table is
docs/faithfulness-matrix.md; the file format is docs/profiles.md.

## What discriminates profiles

- status: `implemented` and `partial` mean this repository speaks
  some wire of the device; `data-only` means cited facts only;
  `blocked` means an agreement is needed first (the file says what
  unblocks it).
- faithfulness: per claim. `byte-faithful` marks exactly four
  surfaces: the ESC/POS printer subset (escpos), the Franklin TS550
  serving the TLS-2 gauge wire on TCP port 8001 (franklin-ts550),
  the FSC3000 computer-format transaction retrieval
  (opw-petrovend-fsc3000), and the TLS2 serial gauge format
  (veeder-root-tls2). `behaviour-model` claims restate a published
  document; `transport-parameters` claims carry published data.
- vendor twins: changlong (Wenzhou Changlong) and langfeng (Zhejiang
  LanFeng) carry identical transport data and cite the same table of
  the same manual; the profiles differ only in their identity
  fields, so pick by vendor badge.
- the matrix carries a device column (each profile's one-line
  description) and its sources column aggregates claim and transport
  citations.

## dispenser (19)

The largest and least discriminating class: 12 of the 19 are
one-claim entries in a converter's pump or protocol table, so the
make name is the discriminator. All 19 are data-only; no dispenser
wire is implemented.

- beijing-sanki: RS-485 9600 under the protocol name SANKI NG
  (Technotrade guide).
- bennett: current loop, rate not published (CommVerter table).
- blue-sky: RS-485 4800 (CommVerter table).
- cetil: own Cetil board, rate not published (CommVerter pump
  table).
- changlong: RS-485 9600 (CommVerter table); the langfeng twin.
- donghwa-prime: RS-485 9600 for the 5000, 6000 and 8000 series
  (Technotrade guide plus the vendor's own product page).
- gilbarco-two-wire: the one dispenser link with published current
  loop levels, 45 mA / 1.8 mA at 5787 bit/s (MDE-4318D), plus the
  Invenco board-levels cross-reference (MDE-5843A).
- hongyang: RS-232, rate not published (CommVerter pump table).
- korea-ene: RS-485 9600 direct (Technotrade guide), plus company
  history.
- langfeng: RS-485 9600 (CommVerter table); the changlong twin.
- midco: the one recorded source disagreement: the Orpak based table
  says 19200 8N, the Technotrade guide says 9600, and both are
  carried as written.
- nuovo-pignone: RS-485 2400 8 odd; some models answer Wayne DART
  (CommVerter table).
- schlumberger: RS-422, rate not published (CommVerter pump table).
- tatsuno: RS-485 19200 8 even to the POS joint box (the official
  IN040-EN installation manual), alternative line types, and the
  IFSF certificate TAT0001.
- tokheim-dispenser: Kaisen L1+ over RS-485 9600 on modern sites,
  the legacy Model 67 Box otherwise (MDE-4318D).
- tominaga: listed as protocol 141, rate not captured (Technotrade
  guide).
- wayne-dart: RS-485 9600 8 odd 1 stop, direct (CommVerter table and
  Technotrade guide).
- wayne-us-cl: US current loop 30 mA / 1.8 mA at 9600 (MDE-5843A)
  plus the Technotrade listing.
- zhengcheng: RS-485 9600 (CommVerter table, listed as Zcheng).

## controller (16)

One implemented controller (the FSC3000), two kit-gated ones, and a
spread of blocked or brochure-grade entries. Discriminate by what is
actually public: the FSC3000 has a full command-line guide; the
DOMS, Epsilon, iNFX, SiteOmat360 and Fuel POS entries have no public
protocol at all.

- dover-fusion: blocked; product pages only; the Wayne Fusion
  brochure (dealer-hosted) carries port counts.
- gasboy-orpak-commverter: data-only; the converter manual itself,
  device-side serial and controller-side Ethernet.
- gilbarco-doms-pss5000: blocked; the POS protocol ships only with
  the Integrators Development Kit.
- gilbarco-epsilon: blocked; the IFSF FDC standard text is
  member-only.
- gilbarco-passport-dbox: data-only; D-Box distribution guides with
  page-precise locators.
- invenco-icf-p2828: data-only; the software-controller flyer plus
  FlexPay 6 board notes.
- invenco-infx: blocked; the architecture flyer names no protocol.
- itl-enabler: data-only; the support page's pump connection table.
- opw-petrovend-fsc3000: partial; the implemented controller: the
  documented terminal session (behaviour-model) and the
  byte-faithful CF transaction retrieval.
- orpak-sitemat360: blocked; the manual is confidential.
- petrotec-pcc4: data-only; the brochure and the IFSF certificate
  PET0001.
- rohe-box69: data-only; the Box69 brochure (dealer-hosted).
- station-controller: data-only; product-page claims only.
- technotrade-pts1: blocked; the UniPump specification ships with
  kit PTS1-SDK-001.
- technotrade-pts2: blocked; the jsonPTS and UniPump vocabularies
  ship only with the sold kit.
- tokheim-fuel-pos: blocked; no interface documentation is public.

## tank_gauge (7)

The most discriminating class: four of the seven speak a wire this
repository serves, and the profiles say exactly which.

- franklin-ts550: partial; serves the TLS-2 gauge wire on its
  documented TCP port 8001 (byte-faithful); the Modbus surface stays
  unimplemented on a dead vendor link, mirrors refused.
- opw-integra: data-only; seven documented TCP listener ports (in
  the transport block), none of the mapped protocols publishes its
  message format.
- opw-sitesentinel-nano: data-only; the configuration guide
  (dealer-hosted).
- veeder-root-tls-hld: partial; the implemented HLD command subset
  (I201TT, I205TT, S50400) in its own text layout, byte-exact under
  repo-owned conventions.
- veeder-root-tls2: partial; the byte-faithful TLS2 serial format
  over TCP, the deepest attestation in the corpus.
- veeder-root-tls3xx: data-only; the operator manual publishes no
  command set (the setup manual that would carry it is separate).
- veeder-root-tls450plus: partial; its documented inventory-polling
  envelope is the shape the gauge listener serves, while this
  console's own function-code list is not public (the profile says
  so).

## payment_terminal (5)

All data-only; the discriminators are which integration surface is
documented.

- castles: user manuals only; no integration specification is public.
- ingenico-axium: the NMI article plus the Ingenico developer docs
  (the payment-module protocol is unpublished).
- nicepay: the EDC URL-scheme handoff flow.
- pax: the PAXSTORE developer programme material.
- verifone: semi-integrated, POS Cloud and Commander forecourt docs.

## payment_gateway (3)

All data-only REST/QRIS documentation.

- midtrans: the QRIS charge API and the settlement rule.
- qris: the national standard; the payload specification itself is
  request-form only.
- xendit: the QR codes API.

## printer (1)

- escpos: implemented; the byte-faithful ESC/POS subset and the only
  printer-class profile. Its code-verified claim carries the
  parameter edges (the cut parameter, bold values, alignment
  values, feeds, blank lines).

## integrator (0)

The class exists in the vocabulary (docs/profiles.md and the
loader's closed set) and holds no profile today: no device in the
corpus is pure protocol mediation with nothing published about its
own wires.

## The single-citation risk list

Eight implemented details rest on one in-repo source each: lose that
source and an integrator building from this repository alone has
nothing else to read. Each names its home.

1. The TLS2 packed record layouts (field counts, alarm groups,
   question-mark fills, product codes, header lines): the only home
   is docs/contract/atg.md's function-code table and simulator
   conventions, with the package tests pinning offsets; no profile
   citation enumerates them (the veeder-root-tls2 claim scopes them
   as repository conventions and points there).
2. The TLS2 9999 + FF1B error frame: docs/contract/atg.md names the
   frame and internal/atg/protocol_test.go pins the checksum to the
   manual's worked example; the veeder-root-tls2 claim carries the
   sentence.
3. The display line tail (carriage return, line feed, six NUL
   characters per line): docs/contract/atg.md only, pinned at the
   response-builder level in the protocol tests.
4. The security-code presence rule (the payload length heuristic: a
   payload of twelve or more characters reads as security code plus
   command): the envelope section of docs/contract/atg.md, restated
   in the veeder-root-tls2 claim; the parse tests pin the behavior.
5. The CF header field-code subset bcfghijn and the record field
   widths: docs/contract/fsc.md and the cf package tests; the
   profile claims type only the manual's sixteen codes and the
   header omission.
6. The HLD CRLF layout conventions (line terminator, column spacing,
   decimal places): docs/contract/atg.md's tls-hld section, pinned
   by the full-frame hld test fixtures.
7. The ESC/POS exact byte values: the escpos profile names commands
   only; the bytes live in docs/contract/printer.md's command table
   and the printer test literals.
8. The FSC prompt strings per connection path: the fsc3000 profile
   types a distinct prompt per path; the strings are pinned by the
   session tests and docs/contract/fsc.md cites the manual section.
