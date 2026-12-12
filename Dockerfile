FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/forecourt-sim ./cmd/forecourt-sim \
    && mkdir -p /out/data && chown -R 65534:65534 /out

FROM scratch
COPY --from=build /out/forecourt-sim /forecourt-sim
COPY --from=build --chown=65534:65534 /out/data /data
USER 65534:65534
ENTRYPOINT ["/forecourt-sim"]
CMD ["station", "--fcc-addr", "0.0.0.0:17001", "--dispenser-addr", "0.0.0.0:17010", "--payment-addr", "0.0.0.0:17020", "--printer-addr", "0.0.0.0:17030", "--control-addr", "0.0.0.0:17100", "--scenario", "golden", "--record", "/data/transcript.ndjson", "--data", "/data"]
